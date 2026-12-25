package wordpress

import (
	"regexp"
	"sort"
	"strings"
)

// Widgets of add-ons for the page builder.
//
// Collections of widgets (boxes, headings, accordions, team members) are
// installed on many sites. Each names its settings in its own way, and
// there are thousands of widgets; a list of them would never be complete.
// What they have in common: the texts a reader sees are settings whose
// names say so (…title, …content, …description). For a widget of a known
// collection that the mapping does not name, these texts are written into
// the page in the order of the names, so that readers keep them; the whole
// widget with all its settings stays beside them in a marked block only
// editors see, as for every unknown widget.
//
// Security: a setting can hold what only editors saw (who gets the mail of
// a form, what members see). So this reading is limited three times: to
// collections whose widgets are content, never to a widget whose name says
// it is a form, a sign-in, a list of posts or something for members, and
// never to a setting whose name says it is an address, a recipient, a
// message of a form or a secret.

// addonPrefixes are the names widgets of the collections start with.
var addonPrefixes = []string{"eael-", "elementskit-", "ha-", "premium-addon-", "premium-", "jet-", "uael-", "pp-", "pa-", "tp-", "the7-", "wpr-", "ekit-", "happy-", "ma-el-", "bdt-", "ee-", "lae-", "exad-", "htmega-", "qi_addons_", "raven-", "stratum-", "uc_", "ue_", "piotnetforms-", "dce-", "aux_", "oew-", "ele-", "skt-", "sina_", "void-", "rt-", "tx-"}

var (
	// a widget this reading never touches
	addonNever = regexp.MustCompile(`form|login|log-in|signin|sign-in|register|signup|sign-up|subscri|mail|chimp|newsletter|contact|comment|protect|restrict|membership|members-|user|account|profile|password|woo|product|cart|checkout|order|payment|paypal|stripe|donat|query|post|blog|archive|loop|search|menu|nav|breadcrumb|feed|twitter|facebook|instagram|map|code|html|script|iframe|embed|video|audio|template|popup|modal|offcanvas|cookie|table|chart|calendar|event|booking`)
	// a setting that is text for readers, and how early it comes
	addonHeading = regexp.MustCompile(`(^|_)(title|heading|headline|name|question)(_text|_txt)?$`)
	addonSub     = regexp.MustCompile(`(^|_)(sub_?title|sub_?heading|designation|job|job_title|position|company|role)(_text)?$`)
	addonBody    = regexp.MustCompile(`(^|_)(content|description|desc|text|editor|answer|quote|excerpt|caption|details|info|body|paragraph)(_text|_content)?$`)
	// a setting this reading never shows
	addonSecret = regexp.MustCompile(`mail|recipient|redirect|webhook|url|link|href|src|token|secret|pass|api|_key|key_|_id$|^id$|css|class|color|colour|typography|font|size|align|icon|anim|style|hover_anim|tag$|_type$|^_`)
	plainToken  = regexp.MustCompile(`^[a-z0-9_#.%-]{0,24}$`)
)

func isAddonWidget(name string) bool {
	for _, p := range addonPrefixes {
		if strings.HasPrefix(name, p) {
			return !addonNever.MatchString(name)
		}
	}
	return false
}

// addonRank says whether a setting is text for readers: 0 a heading, 1 a
// line below it, 2 running text; -1 no text for readers.
func addonRank(key string) int {
	k := strings.ToLower(key)
	if addonSecret.MatchString(k) {
		return -1
	}
	switch {
	case addonSub.MatchString(k):
		return 1
	case addonHeading.MatchString(k):
		return 0
	case addonBody.MatchString(k):
		return 2
	}
	return -1
}

// maxAddonTexts limits the texts read from one widget.
const maxAddonTexts = 200

// addonTexts returns the texts of a widget of a collection as content, or
// "" when the widget is not one of them or holds no such text.
func (c *converter) addonTexts(name string, set layoutSettings) string {
	if !isAddonWidget(name) {
		return ""
	}
	var b strings.Builder
	n := 0
	var write func(s layoutSettings, level string)
	write = func(s layoutSettings, level string) {
		keys := make([]string, 0, len(s))
		for k := range s {
			keys = append(keys, k)
		}
		sort.SliceStable(keys, func(i, j int) bool {
			ri, rj := addonRank(keys[i]), addonRank(keys[j])
			if ri != rj {
				return ri < rj
			}
			return keys[i] < keys[j]
		})
		for _, k := range keys {
			v, ok := s[k].(string)
			rank := addonRank(k)
			if !ok || rank < 0 || n >= maxAddonTexts {
				continue
			}
			v = strings.TrimSpace(v)
			// a switch or a choice ("yes", "left", "#fff") is no text
			if v == "" || len(v) > maxFieldBytes || (plainToken.MatchString(v) && rank == 2) || v == "yes" || v == "no" {
				continue
			}
			n++
			switch rank {
			case 0:
				b.WriteString("<" + level + ">" + esc(v) + "</" + level + ">")
			case 1:
				b.WriteString("<p><em>" + esc(v) + "</em></p>")
			default:
				b.WriteString(c.convert(v))
			}
		}
		// lists of entries (the items of an accordion, of a list of features)
		for _, k := range keys {
			if addonSecret.MatchString(strings.ToLower(k)) && !strings.Contains(strings.ToLower(k), "list") {
				continue
			}
			for _, item := range s.list(k) {
				if n < maxAddonTexts && level == "h3" {
					write(item, "h4")
				}
			}
		}
	}
	// the lists are found by their content, whatever their name is
	write(set, "h3")
	return b.String()
}
