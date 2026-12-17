package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Lists from sources of SDK plugins (plan-sdk-quellenarten-technik.md,
// step 1). Every source kind a plugin declares is a block of its own; the
// author sets it up with the form of the kind's configuration. The page
// keeps only a placeholder: when a signed-in reader opens it, the browser
// asks for the block alone (GET /api/v1/elements/{id}/macro/{index},
// web/src/core/sourcelists.ts) and only then the wiki asks the plugin, with
// a call token of that reader. So the plugin's connection acts for that
// person only, and nothing one person may see reaches another. The wiki
// checks the answer:
//   - at most sourceItemsMax entries, of which it shows sourcePageSize;
//   - elements of the wiki only as far as the reader may view them, with
//     their title from the wiki, whatever the plugin says;
//   - other objects as text: a title, an address (http or https only), an
//     excerpt and simple properties, cut to a length, never as HTML;
//   - an answer that is late, fails or breaks a rule shows a note that the
//     source is not reachable, never a part of it.
//
// A kind with shared_connection_ok may also be set to the connection of
// the wiki (the plugin's connection of the instance): then every reader
// sees the list, guests too, the plugin is asked with no person, and only
// who has core.plugins.connections.shared.use may put such a block on a
// page. Guests count against limits per guest and for all guests per day
// (sdksourceguests.go). Without it, guests see a note.

// Limits of lists from sources.
const (
	sourcePageSize    = 50 // entries the wiki asks for and shows
	sourceItemsMax    = 200
	sourcePropsMax    = 16 << 10 // bytes of the properties of one entry
	sourcePropsShown  = 10
	sourceRateMinute  = 60 // lists one person may ask for in a minute
	maxSourceTitle    = 200
	maxSourceExcerpt  = 500
	maxSourcePropName = 60
	maxSourcePropText = 200
	maxSourceURL      = 2048
)

// sourceRate counts the lists each person asked for in the current minute.
var sourceRate = &minuteRate{limit: sourceRateMinute, n: map[string]int{}}

// sourceBlock is a source kind of an SDK plugin as a block of the pages.
type sourceBlock struct {
	a *App
	k sdkplugins.SourceKind
}

func (x *sourceBlock) Name() string { return x.k.Block() }

func (x *sourceBlock) Labels() map[string]string { return x.k.Def.GetLabel().GetText() }

func (x *sourceBlock) Description() map[string]string { return x.k.Def.GetDescription().GetText() }

func (x *sourceBlock) HasBody() bool { return false }

// Group implements content.GroupedMacro: a list.
func (x *sourceBlock) Group() string { return "lists" }

// Params are the settings of the kind's configuration, for the dialog of
// the editor (in the order of the schema); a kind that may run with the
// connection of the wiki adds the wiki's own question who uses which
// connection.
func (x *sourceBlock) Params() []content.MacroParam {
	ps := schemaParams(x.k.Def.GetConfig().GetJson())
	if x.k.Shared {
		ps = append(ps, content.MacroParam{Name: content.SharedConnectionParam, Type: "select",
			Labels:  map[string]string{"en": "Who uses which connection?", "de": "Wer nutzt welche Verbindung?"},
			Options: []string{"own", content.SharedConnectionWiki}, Default: "own",
			OptionLabels: map[string]map[string]string{
				"own":                        {"en": "Each reader their own (guests see nothing)", "de": "Jede Person ihre eigene (Gäste sehen nichts)"},
				content.SharedConnectionWiki: {"en": "The connection of the wiki, for every reader, guests too", "de": "Die Verbindung für das Wiki, für alle Lesenden, auch Gäste"},
			}})
	}
	return ps
}

// GuardKey: a list read through the connection of the wiki shows the same
// to every reader, guests too, so only who has the permission
// core.plugins.connections.shared.use may put one on a page (checked when
// it is saved, internal/content/guardedmacros.go).
func (x *sourceBlock) GuardKey(params map[string]string) string {
	if params[content.SharedConnectionParam] == content.SharedConnectionWiki {
		return content.SharedConnectionUse
	}
	return ""
}

// config checks the settings of the block against the configuration of
// the kind and returns them as JSON, and which connection it is read
// through: "own" (the reader's) or "wiki" (only for a kind that allows
// it).
func (x *sourceBlock) config(params map[string]string) ([]byte, string, error) {
	conn := cmpOr(params[content.SharedConnectionParam], "own")
	switch {
	case conn != "own" && conn != content.SharedConnectionWiki:
		return nil, "", apperr.BadRequest("the settings of this block are not valid: connection is own or wiki")
	case conn == content.SharedConnectionWiki && !x.k.Shared:
		return nil, "", apperr.BadRequest("this list cannot be read through the connection of the wiki")
	}
	own := make(map[string]string, len(params))
	for k, v := range params {
		if k != content.SharedConnectionParam || !x.k.Shared {
			own[k] = v
		}
	}
	raw, err := paramsJSON(x.k.Def.GetConfig().GetJson(), own)
	if err != nil {
		return nil, "", apperr.BadRequest("the settings of this block are not valid: %s", err.Error())
	}
	if x.k.Config != nil {
		var v any
		if json.Unmarshal(raw, &v) != nil || x.k.Config.Validate(v) != nil {
			return nil, "", apperr.BadRequest("the settings of this block are not valid")
		}
	} else if string(raw) != "{}" {
		return nil, "", apperr.BadRequest("this block has no settings")
	}
	return raw, conn, nil
}

// Render shows a placeholder in the page and the list only when the
// browser of a reader asks for this block alone (mc.Single): of a
// signed-in reader with their own connection, or of any reader, guests
// too, with the connection of the wiki.
func (x *sourceBlock) Render(ctx context.Context, mc content.MacroContext) (string, error) {
	raw, conn, err := x.config(mc.Params)
	if err != nil {
		return "", err
	}
	wiki := conn == content.SharedConnectionWiki
	p := mc.Principal
	signedIn := p != nil && p.UserID > 0
	switch {
	case !signedIn && !wiki:
		return sourceNote(byLang(mc.Lang, "Sign in to see this list.", "Melden Sie sich an, um diese Liste zu sehen."), "guest"), nil
	case mc.ElementID <= 0:
		return sourceNote(byLang(mc.Lang, "The list appears when the page is read.", "Die Liste erscheint, wenn die Seite gelesen wird."), "preview"), nil
	case !mc.Single:
		// the browser of the reader asks for the list; elsewhere (an
		// export, a printout) the note stays
		return fmt.Sprintf(`<div class="ew-source-list" data-source-list data-element="%d"><p class="ew-muted">%s</p></div>`, mc.ElementID,
			html.EscapeString(byLang(mc.Lang, "This list is shown when the page is open in the wiki.", "Diese Liste erscheint, wenn die Seite im Wiki geöffnet ist."))), nil
	}
	if wiki && !x.a.instanceConnected(ctx, x.k.Plugin) {
		return sourceNote(byLang(mc.Lang, "The connection of the wiki is not set up.", "Die Verbindung für das Wiki ist nicht eingerichtet."), "unconnected"), nil
	}
	// whose list: the person, or the session of a guest (none: nothing
	// is kept, and only the limit of all guests applies)
	v := visitor{}
	if signedIn {
		v.user = p.UserID
	} else {
		v.guest = content.GuestKey(ctx)
	}
	// kept for this visitor (sdksourcekept.go): shown at once; with
	// keeping "until new data" the browser asks again for the list read anew
	keep := x.a.Config.Get().Plugins.SDKSourceKeep[x.k.Plugin]
	key := sourceKey(x.k.Def.GetName(), conn, raw)
	canKeep := keep.On && (v.user > 0 || v.guest != "")
	var kept *keptList
	if canKeep {
		if kept, err = x.a.keptSource(ctx, v, x.k.Plugin, x.k.Def.GetName(), key); err != nil {
			return "", err
		}
		if kept != nil && !content.SourceRefresh(ctx) {
			return x.a.sourceList(ctx, mc.Lang, kept.res, listShown{asOf: kept.at, refresh: keep.Seconds == 0})
		}
	}
	if signedIn {
		if !sourceRate.allow(x.a.Site + "\x00" + strconv.FormatInt(p.UserID, 10)) {
			return "", apperr.TooMany("too many lists from sources; try again in a minute")
		}
	} else {
		ok, err := x.a.countGuestSource(ctx, v.guest)
		if err != nil {
			return "", err
		}
		if !ok {
			return sourceNote(byLang(mc.Lang, "This list is not available to guests right now. Please try again later.",
				"Diese Liste ist gerade für Gäste nicht verfügbar. Bitte versuchen Sie es später noch einmal."), "guest-limit"), nil
		}
	}
	res, err := x.resolve(ctx, p, wiki, mc.Lang, raw)
	if err != nil {
		x.a.Log.Info("SDK plugin: list from a source not shown", "plugin", x.k.Plugin, "source", x.k.Def.GetName(), "err", err)
		if kept != nil { // the kept list, honestly marked
			return x.a.sourceList(ctx, mc.Lang, kept.res, listShown{asOf: kept.at, unreachable: true})
		}
		return sourceNote(byLang(mc.Lang, "The source is not reachable right now. Please try again later.",
			"Die Quelle ist gerade nicht erreichbar. Bitte versuchen Sie es später noch einmal."), "unreachable"), nil
	}
	if canKeep {
		if err := x.a.keepSource(ctx, v, x.k.Plugin, x.k.Def.GetName(), key, keep, res); err != nil {
			return "", err
		}
	}
	return x.a.sourceList(ctx, mc.Lang, res, listShown{})
}

// listShown says how a list is shown: kept (with its date), whether the
// browser reads it again, and whether the source did not answer now.
type listShown struct {
	asOf        time.Time
	refresh     bool
	unreachable bool
}

// resolve asks the plugin for the first page of the source, within the
// time limit, and checks the size of the answer: for the reader p with a
// call token of that person, or, through the connection of the wiki, with
// no person at all (the plugin learns nothing of the reader; decision of
// 16.12.2026) and its connection of the instance.
func (x *sourceBlock) resolve(ctx context.Context, p *identity.Principal, wiki bool, lang string, raw []byte) (*pluginv1.SourceResolveResponse, error) {
	tctx, cancel := context.WithTimeout(ctx, time.Duration(limits.Value(x.a.Config.Get(), limits.SDKSourceSeconds))*time.Second)
	defer cancel()
	call := sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: x.a.Site, Language: lang, Identity: p}
	if wiki {
		call = sdkhost.Call{RequestID: newCallID(), Site: x.a.Site, Language: lang}
	}
	res, err := x.a.Instance.SDK.ResolveSource(tctx, x.k.Plugin, &pluginv1.SourceResolveRequest{
		Kind: x.k.Def.GetName(), SourceJson: string(raw), Page: &pluginv1.PageRequest{Size: sourcePageSize}}, call)
	if err != nil {
		return nil, err
	}
	return res, checkSourceAnswer(res)
}

// checkSourceAnswer refuses an answer of more than sourceItemsMax entries
// (the wiki asked for sourcePageSize): such a plugin is not shown at all.
func checkSourceAnswer(res *pluginv1.SourceResolveResponse) error {
	if n := len(res.GetItems()); n > sourceItemsMax {
		return fmt.Errorf("%d entries, at most %d are allowed", n, sourceItemsMax)
	}
	return nil
}

// sourceEntry is one entry of a list as the reader sees it.
type sourceEntry struct {
	element int64 // an element of the wiki (title and summary from the wiki)
	title   string
	url     string
	excerpt string
	props   [][2]string
}

// sourceList checks the entries of an answer and renders them for the
// reader of ctx: elements of the wiki only if the reader may view them.
func (a *App) sourceList(ctx context.Context, lang string, res *pluginv1.SourceResolveResponse, how listShown) (string, error) {
	var entries []sourceEntry
	var ids []int64
	for _, it := range res.GetItems() {
		if ref := it.GetRef(); ref != nil {
			id, err := strconv.ParseInt(ref.GetId(), 10, 64)
			if ref.GetKind() != "element" || err != nil || id <= 0 {
				continue // only elements of the wiki are referenced
			}
			entries, ids = append(entries, sourceEntry{element: id}), append(ids, id)
			continue
		}
		e := sourceEntry{title: previewText(localized(it.GetTitle().GetText(), lang), maxSourceTitle),
			url: sourceURL(it.GetUrl()), excerpt: previewText(it.GetExcerpt(), maxSourceExcerpt), props: sourceProps(it.GetPropertiesJson(), lang)}
		if e.title == "" {
			continue
		}
		entries = append(entries, e)
	}
	// the elements the reader may view, in the reader's language
	seen := map[int64]content.ListedElement{}
	if len(ids) > 0 {
		set, err := a.Content.ResolveSources(ctx, []content.Source{{Kind: "elements", IDs: ids}})
		if err != nil {
			return "", err
		}
		list, _, err := a.Content.ListIn(ctx, content.ListOptions{Sources: set, Lang: lang, Limit: len(ids), SummaryLen: maxSourceExcerpt})
		if err != nil {
			return "", err
		}
		for _, e := range list {
			seen[e.ID] = e
		}
	}
	var b strings.Builder
	shown := 0
	for _, e := range entries {
		if shown == sourcePageSize {
			break
		}
		if e.element > 0 {
			el, ok := seen[e.element]
			if !ok {
				continue // not for this reader
			}
			e.title, e.url, e.excerpt = el.Title, "/e/"+strconv.FormatInt(el.ID, 10), el.Summary
		}
		shown++
		b.WriteString(`<li class="ew-source-item">`)
		switch {
		case e.element > 0:
			fmt.Fprintf(&b, `<a href="%s">%s</a>`, html.EscapeString(e.url), html.EscapeString(e.title))
		case e.url != "":
			fmt.Fprintf(&b, `<a href="%s" rel="noopener noreferrer" target="_blank">%s</a>`, html.EscapeString(e.url), html.EscapeString(e.title))
		default:
			b.WriteString(html.EscapeString(e.title))
		}
		if e.excerpt != "" {
			fmt.Fprintf(&b, `<p class="ew-source-excerpt">%s</p>`, html.EscapeString(e.excerpt))
		}
		if len(e.props) > 0 {
			b.WriteString(`<dl class="ew-source-props">`)
			for _, kv := range e.props {
				fmt.Fprintf(&b, `<dt>%s</dt><dd>%s</dd>`, html.EscapeString(kv[0]), html.EscapeString(kv[1]))
			}
			b.WriteString(`</dl>`)
		}
		b.WriteString(`</li>`)
	}
	// a kept list says how old it is, and whether the source answered now
	asOf, state, attrs := "", "loaded", ""
	if !how.asOf.IsZero() {
		at := how.asOf.UTC().Format(time.RFC3339)
		day := how.asOf.UTC().Format("2006-01-02 15:04") + " UTC"
		state = "kept"
		lead := byLang(lang, "As of", "Stand:")
		if how.unreachable {
			state = "stale"
			lead = byLang(lang, "The source is not reachable right now. As of", "Die Quelle ist gerade nicht erreichbar. Stand:")
		}
		asOf = fmt.Sprintf(`<p class="ew-muted ew-source-asof">%s <time datetime="%s">%s</time></p>`, html.EscapeString(lead), at, day)
		if how.refresh {
			attrs = ` data-source-refresh="1"`
		}
	}
	if shown == 0 {
		return `<div class="ew-source-list" data-source-state="empty"` + attrs + `>` + asOf + `<p class="ew-muted" role="note">` +
			html.EscapeString(byLang(lang, "The source has no entries for you.", "Die Quelle hat keine Einträge für Sie.")) + `</p></div>`, nil
	}
	more := ""
	if len(entries) > shown || res.GetPage().GetNextCursor() != "" {
		more = `<p class="ew-muted">` + html.EscapeString(byLang(lang, fmt.Sprintf("The first %d entries of the source.", shown),
			fmt.Sprintf("Die ersten %d Einträge der Quelle.", shown))) + `</p>`
	}
	return fmt.Sprintf(`<div class="ew-source-list" data-source-state="%s" data-source-count="%d"%s>%s<ul class="ew-source-items">%s</ul>%s</div>`,
		state, shown, attrs, asOf, b.String(), more), nil
}

// sourceNote is a list with only a note; state says why (for the
// announcement in the browser and for tests).
func sourceNote(text, state string) string {
	return `<div class="ew-source-list" data-source-state="` + state + `"><p class="ew-muted" role="note">` + html.EscapeString(text) + `</p></div>`
}

// sourceURL keeps an address of an entry if it is http or https with a
// host and without a user (else none: the entry is shown without a link).
func sourceURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxSourceURL {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

// sourceProps reads the properties of an entry: a JSON object of at most
// sourcePropsMax bytes; of its texts, numbers and yes/no values the first
// sourcePropsShown by name, as text. Anything else shows none.
func sourceProps(raw, lang string) [][2]string {
	if raw == "" || len(raw) > sourcePropsMax {
		return nil
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()
	if dec.Decode(&m) != nil {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out [][2]string
	for _, k := range keys {
		var v string
		switch t := m[k].(type) {
		case string:
			v = t
		case json.Number:
			v = t.String()
		case bool:
			v = byLang(lang, "no", "nein")
			if t {
				v = byLang(lang, "yes", "ja")
			}
		default:
			continue
		}
		name, text := previewText(k, maxSourcePropName), previewText(v, maxSourcePropText)
		if name == "" || text == "" {
			continue
		}
		out = append(out, [2]string{name, text})
		if len(out) == sourcePropsShown {
			break
		}
	}
	return out
}

// byLang is the German text for German readers, else the English one.
func byLang(lang, en, de string) string {
	if lang == "de" {
		return de
	}
	return en
}
