package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/privacy"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// PrivacyKind is a kind of personal data as a person or the
// administration sees it: its texts in one language, and for the person
// how many entries of theirs it holds.
type PrivacyKind struct {
	Key     string        `json:"key"`
	Plugin  string        `json:"plugin,omitempty"`
	Texts   privacy.Texts `json:"texts"`
	Columns []string      `json:"columns,omitempty"`
	Entries *int64        `json:"entries,omitempty"`
	// BySite: the entries per site, when the person acts on several
	// sites with the same accounts (PrivacyOverview).
	BySite  map[string]int64 `json:"by_site,omitempty"`
	Enabled bool             `json:"enabled"`
	// SDK: a kind of an SDK plugin; the plugin keeps the data in its own
	// database, so the wiki shows no number of entries (it would be a
	// guess) and fetches the data for a copy from the plugin
	SDK bool `json:"sdk,omitempty"`
}

// privacyTexts returns the texts of a kind in lang (English where a
// translation is missing).
func (a *App) privacyTexts(ctx context.Context, k privacy.Kind, lang string) privacy.Texts {
	if k.TextKey == "" {
		if t, ok := k.Texts[lang]; ok {
			return t
		}
		return k.Texts["en"]
	}
	t := func(f string) string { return a.I18n.T(ctx, lang, k.TextKey+"."+f, nil) }
	return privacy.Texts{Name: t("name"), What: t("what"), Purpose: t("purpose"), Basis: t("basis"), Retention: t("retention"), Recipients: t("recipients")}
}

// PrivacyRegister lists the kinds of personal data in lang, for the
// record of processing activities: with their columns, and whether their
// plugin is switched on.
func (a *App) PrivacyRegister(ctx context.Context, lang string) []PrivacyKind {
	kinds := a.Privacy.Kinds()
	out := make([]PrivacyKind, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, PrivacyKind{Key: k.Key, Plugin: k.Plugin, Texts: a.privacyTexts(ctx, k, lang), Columns: k.Columns,
			Enabled: k.Plugin == "" || a.Kernel.Enabled(k.Plugin)})
	}
	return append(out, a.sdkPrivacyKinds(lang)...)
}

// sdkPrivacyKinds are the kinds of personal data the running SDK plugins
// declare (manifest: personal_data), in lang (English where a translation
// is missing). They come and go with their plugins, so they are read each
// time and never stored in the register.
func (a *App) sdkPrivacyKinds(lang string) []PrivacyKind {
	if a.Instance == nil {
		return nil
	}
	pick := func(t *pluginv1.LocalizedText) string {
		if v := t.GetText()[lang]; v != "" {
			return v
		}
		return t.GetText()["en"]
	}
	var out []PrivacyKind
	for _, pk := range a.Instance.SDK.PersonalData() {
		for _, d := range pk.Defs {
			out = append(out, PrivacyKind{Key: pk.Plugin + "." + d.GetName(), Plugin: pk.Plugin, Enabled: true, SDK: true,
				Texts: privacy.Texts{Name: pick(d.GetLabel()), What: pick(d.GetWhat()), Purpose: pick(d.GetPurpose()), Basis: pick(d.GetBasis()),
					Retention: pick(d.GetRetention()), Recipients: strings.Join(d.GetRecipients(), ", ")}})
		}
	}
	return out
}

// PrivacyOverview lists the kinds of personal data in lang with how many
// entries of the person uid each holds, on every site the person acts on
// (privacySiteList: with accounts of the instance, all sites sharing them,
// disabled ones too; the shared tables counted once), with the count per
// site; disabled names the disabled sites among them.
func (a *App) PrivacyOverview(ctx context.Context, uid int64, lang string) (kinds []PrivacyKind, disabled []string, err error) {
	sites, closeSites, err := a.privacySiteList(ctx)
	defer closeSites()
	if err != nil {
		return nil, nil, err
	}
	kinds, err = a.privacyCounts(ctx, uid, lang, nil)
	if err != nil {
		return nil, nil, err
	}
	if len(sites) == 1 {
		return kinds, nil, nil
	}
	at := map[string]int{}
	for i, k := range kinds {
		at[k.Key] = i
		if k.Entries != nil {
			kinds[i].BySite = map[string]int64{a.Site: *k.Entries}
		}
	}
	for _, ps := range sites[1:] {
		s := ps.app
		more, err := s.privacyCounts(ctx, uid, lang, ps.skip)
		if err != nil && a.siteGone(ctx, s) {
			continue // deleted meanwhile: its data went with it
		}
		if err != nil {
			return nil, nil, fmt.Errorf("site %s: %w", s.Site, err)
		}
		if ps.disabled {
			disabled = append(disabled, s.Site)
		}
		for _, k := range more {
			if k.Entries == nil || *k.Entries == 0 {
				continue
			}
			i, ok := at[k.Key]
			if !ok { // a kind of a plugin switched on there only
				k.BySite = map[string]int64{}
				var zero int64
				k.Entries = &zero
				kinds = append(kinds, k)
				i = len(kinds) - 1
				at[k.Key] = i
			}
			*kinds[i].Entries += *k.Entries
			kinds[i].BySite[s.Site] = *k.Entries
		}
	}
	return kinds, disabled, nil
}

// privacyCounts counts the entries of the person uid in each kind of this
// site's register, without the tables in skip, in one query: by the id
// of the account, the handle or the e-mail addresses, as each column holds
// the person.
func (a *App) privacyCounts(ctx context.Context, uid int64, lang string, skip map[string]bool) ([]PrivacyKind, error) {
	kinds := a.PrivacyRegister(ctx, lang)
	var parts []string
	type ref struct{ kind int }
	var refs []ref
	for i, k := range kinds {
		for _, c := range k.Columns {
			column, by := privacy.SplitColumn(c)
			table, col, _ := strings.Cut(column, ".")
			if skip[table] {
				continue // shared by the sites: counted once, on the site asked
			}
			// identifiers come from the register, checked against
			// table.column there; quoted all the same
			t, cl := pgx.Identifier{table}.Sanitize(), pgx.Identifier{col}.Sanitize()
			var q string
			switch {
			case by == privacy.ByAccount && column == dataPersonColumn:
				// the column, and the fields of the type person in the data
				q = "(SELECT count(*) FROM element_data x WHERE " + dataPersonMatch("$1", "$2") + ")"
			case by == privacy.ByAccount:
				q = fmt.Sprintf("(SELECT count(*) FROM %s WHERE %s = $1)", t, cl)
			case by == privacy.ByHandle:
				q = fmt.Sprintf("(SELECT count(*) FROM %s WHERE %s = (SELECT username || '@' || provider FROM users WHERE id = $1))", t, cl)
			case by == privacy.ByEmail:
				q = fmt.Sprintf("(SELECT count(*) FROM %s WHERE lower(%s) IN (SELECT lower(email) FROM users WHERE id = $1 UNION SELECT lower(email) FROM user_emails WHERE user_id = $1))", t, cl)
			default:
				continue // a name as written: counted by the account column of the entry
			}
			parts = append(parts, q)
			refs = append(refs, ref{kind: i})
		}
	}
	counts := make([]int64, len(parts))
	if len(parts) > 0 {
		dest := make([]any, len(counts))
		for i := range counts {
			dest[i] = &counts[i]
		}
		q := "SELECT " + strings.Join(parts, ", ")
		args := []any{uid}
		if strings.Contains(q, "$2") {
			args = append(args, a.dataPersonFields())
		}
		if err := a.DB.QueryRow(ctx, q, args...).Scan(dest...); err != nil {
			return nil, err
		}
	}
	for i := range kinds {
		kinds[i].Columns = nil
		if kinds[i].SDK {
			continue // counted by nobody: the plugin keeps its data
		}
		var zero int64
		kinds[i].Entries = &zero
	}
	for i, r := range refs {
		*kinds[r.kind].Entries += counts[i]
	}
	return kinds, nil
}

// dataPersonColumn is the column of a person in data of blocks; the same
// person can also be in the fields of the type person of the data (also
// values of SDK plugins without a column; decision of 14.12.2026: the
// overview, the copy and the erasure treat them alike).
const dataPersonColumn = "element_data.person"

// dataPersonMatch is the condition on the rows x of element_data that
// hold the person uid (a parameter): in the column or in a field of the
// type person; fields names a parameter with dataPersonFields.
func dataPersonMatch(uid, fields string) string {
	return "(x.person = " + uid + " OR EXISTS (SELECT 1 FROM jsonb_each(x.data) e WHERE x.kind || '#' || e.key = ANY(" + fields +
		"::text[]) AND e.value = to_jsonb(" + uid + "::bigint)))"
}

// dataPersonFields are the fields of the type person of every kind of
// data, as "kind#field" (# is in neither).
func (a *App) dataPersonFields() []string {
	if a.Content == nil {
		if a.privacyFields == nil {
			return []string{}
		}
		return a.privacyFields
	}
	kinds, keys := a.Content.PersonFields()
	out := make([]string, len(kinds))
	for i := range kinds {
		out[i] = kinds[i] + "#" + keys[i]
	}
	return out
}
