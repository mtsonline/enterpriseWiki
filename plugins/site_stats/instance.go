package site_stats

// Statistics are instances (decision of the project owner, 13.12.2026): an
// element of the type site.stats in a category counts that category and
// everything below it, with its own settings, until a lower category has
// an instance of its own (the nearest one applies, nothing is mixed). The
// instance in the category Website (0) counts the whole site, and only it
// counts what belongs to no category: search terms and downloads from
// the media library. Without an instance nothing is counted by the plugin
// (the core counts the views then). Creating, changing, moving or deleting
// an instance needs the global permission site.stats.manage besides the
// permissions of the element: what is counted about readers is a matter
// of data protection, not of managing a category.

import (
	"context"
	"encoding/json"
	"html"
	"slices"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// TypeID is the element type of the instances.
const TypeID = "site.stats"

// ManagePerm is needed to create, change, move or delete an instance.
const ManagePerm = "site.stats.manage"

// instSettings is the body of an instance: what it counts, for whom.
type instSettings struct {
	Guests string `json:"guests"` // count, consent or off
	Users  string `json:"users"`
	// Readers keeps who read a page (with consent, purpose site.stats.readers)
	Readers bool `json:"readers"`
	// RespectGPC: a browser that asks not to be tracked is not counted
	RespectGPC bool    `json:"respect_gpc"`
	CountBots  bool    `json:"count_bots"`
	Exclude    []int64 `json:"exclude_groups"`
	// what is counted besides the pages
	Downloads bool `json:"count_downloads"`
	Referrer  bool `json:"count_referrer"`
	Device    bool `json:"count_device"`
	Lang      bool `json:"count_lang"`
	Country   bool `json:"count_country"`
	ASN       bool `json:"count_asn"`
	Search    bool `json:"count_search"` // only the instance of the whole site
}

// defaultSettings are the settings of a new instance: anonymous sums for
// everybody, GPC respected, programs left out, the other counts on.
func defaultSettings() instSettings {
	return instSettings{Guests: modeCount, Users: modeCount, RespectGPC: true, Exclude: []int64{},
		Downloads: true, Referrer: true, Device: true, Lang: true, Country: true, ASN: true, Search: true}
}

// maxExclude is the most groups an instance leaves out.
const maxExclude = 100

// decodeInstance reads and checks a stored or sent body. Missing fields
// keep the defaults, unknown ones are refused.
func decodeInstance(raw json.RawMessage) (instSettings, error) {
	s := defaultSettings()
	if len(raw) > 0 {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&s); err != nil {
			return s, apperr.BadRequest("invalid statistics: %v", err)
		}
	}
	for _, m := range []string{s.Guests, s.Users} {
		if m != modeCount && m != modeConsent && m != modeOff {
			return s, apperr.BadRequest("a mode is count, consent or off")
		}
	}
	if len(s.Exclude) > maxExclude {
		return s, apperr.BadRequest("at most %d groups to leave out", maxExclude)
	}
	if s.Exclude == nil {
		s.Exclude = []int64{}
	}
	for _, g := range s.Exclude {
		if g <= 0 {
			return s, apperr.BadRequest("a group is a positive id")
		}
	}
	slices.Sort(s.Exclude)
	s.Exclude = slices.Compact(s.Exclude)
	return s, nil
}

// instanceType is the element type site.stats.
type instanceType struct{ s *site }

// TypeID implements content.ElementType.
func (t *instanceType) TypeID() string { return TypeID }

// Labels implements content.ElementType.
func (t *instanceType) Labels() map[string]string {
	return map[string]string{"en": "Statistics", "de": "Statistik"}
}

// Normalize implements content.ElementType: valid settings.
func (t *instanceType) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	s, err := decodeInstance(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(s)
}

// EmptyBody implements content.ElementType.
func (t *instanceType) EmptyBody() json.RawMessage {
	raw, _ := json.Marshal(defaultSettings())
	return raw
}

// Text implements content.ElementType: never in the search.
func (t *instanceType) Text(json.RawMessage) string { return "" }

// Unlisted implements content.Unlisted: never in listings, feeds or the
// search.
func (t *instanceType) Unlisted() bool { return true }

// Render implements content.ElementType: what the instance counts, in
// plain words, and whether it applies (another instance in the same
// category, created earlier, wins).
func (t *instanceType) Render(ctx context.Context, rc content.RenderContext, raw json.RawMessage) (string, error) {
	s, err := decodeInstance(raw)
	if err != nil {
		return "", err
	}
	tr := func(en, de string) string {
		if rc.Lang == "de" {
			return de
		}
		return en
	}
	mode := func(m string) string {
		switch m {
		case modeConsent:
			return tr("after consent", "nach Einwilligung")
		case modeOff:
			return tr("not counted", "nicht gezählt")
		}
		return tr("counted as anonymous sums", "als anonyme Summen gezählt")
	}
	var b strings.Builder
	where := tr("this category and everything below it, unless a category below has statistics of its own",
		"diese Kategorie und alles darunter, außer eine Kategorie darunter hat eine eigene Statistik")
	if rc.CategoryID == content.SiteCategory {
		where = tr("the whole site, unless a category has statistics of its own; also the search terms and the downloads from the media library",
			"die ganze Website, außer eine Kategorie hat eine eigene Statistik; dazu die Suchbegriffe und die Downloads aus der Medienbibliothek")
	}
	b.WriteString("<p>" + html.EscapeString(tr("These statistics count ", "Diese Statistik zählt ")+where+".") + "</p><ul>")
	b.WriteString("<li>" + html.EscapeString(tr("Guests: ", "Gäste: ")+mode(s.Guests)) + "</li>")
	b.WriteString("<li>" + html.EscapeString(tr("Signed-in people: ", "Angemeldete: ")+mode(s.Users)) + "</li>")
	if s.RespectGPC {
		b.WriteString("<li>" + html.EscapeString(tr("Browsers that ask not to be tracked are not counted.", "Browser, die nicht verfolgt werden wollen, werden nicht gezählt.")) + "</li>")
	}
	b.WriteString("</ul>")
	if active, err := t.s.scope.activeIn(ctx, rc.CategoryID, false); err == nil && active != 0 && active != rc.ElementID {
		b.WriteString(`<p role="note">` + html.EscapeString(tr("This category has other statistics, created earlier; those apply, these do not.",
			"Diese Kategorie hat eine andere, früher angelegte Statistik; diese gilt, die hier nicht.")) + "</p>")
	}
	return b.String(), nil
}

// CheckCreate implements content.Guard: site.stats.manage, and one
// instance per category.
func (t *instanceType) CheckCreate(ctx context.Context, _ *content.Service, categoryID int64) error {
	if err := perm.Require(ctx, ManagePerm); err != nil {
		return err
	}
	active, err := t.s.scope.activeIn(ctx, categoryID, true)
	if err != nil {
		return err
	}
	if active != 0 {
		return apperr.Conflict("this category has statistics already; change those")
	}
	return nil
}

// CheckChange implements content.Guard: changing, moving, deleting or
// restoring needs site.stats.manage. An instance has one language: its
// settings are no text.
func (t *instanceType) CheckChange(ctx context.Context, _ *content.Service, el *content.Element, oldBody, newBody json.RawMessage) error {
	if err := perm.Require(ctx, ManagePerm); err != nil {
		return err
	}
	if el.ID != 0 && oldBody == nil && newBody != nil {
		return apperr.BadRequest("statistics have one language: their settings are not translated")
	}
	return nil
}
