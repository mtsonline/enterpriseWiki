package app

// The report of an import to download (decision of the project owner of
// 22.12.2026, evening): everything the result shows – what the file holds,
// the problems of its check, what was written, refused, left out and
// should be looked at, with links – as CSV and as PDF, in the language the
// person asks for. Titles and details come from the import file: in the
// CSV they never become formulas (csvsafe), in the PDF they are text.

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/csvsafe"
	"github.com/mtsonline/enterprisewiki/internal/importer"
	"github.com/mtsonline/enterprisewiki/internal/notify"
	"github.com/mtsonline/enterprisewiki/internal/pdfdoc"
)

// reportRow is one row of the report: its section, the kind or code in
// words, a number, the line and ref in the file, title, detail and link.
type reportRow struct {
	section, what, count, line, ref, title, detail, link string
}

// ImportReportFile is the report of a run as a file to download.
type ImportReportFile struct {
	Name, ContentType string
	Data              []byte
}

// ImportReport returns the report of a run as "csv" or "pdf" in lang (a
// language of the wiki; else its default language).
func (a *App) ImportReport(ctx context.Context, id int64, format, lang string) (*ImportReportFile, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	if format != "csv" && format != "pdf" {
		return nil, apperr.BadRequest("format is csv or pdf")
	}
	if !a.Content.ValidLang(lang) {
		lang = a.Content.DefaultLanguage()
	}
	run, err := a.importRun(ctx, id)
	if err != nil {
		return nil, err
	}
	head, rows := a.reportRows(ctx, run, lang)
	name := fmt.Sprintf("import-%d-report.%s", run.ID, format)
	if format == "csv" {
		var b bytes.Buffer
		b.WriteString("\xef\xbb\xbf") // BOM for spreadsheet programs
		w := csv.NewWriter(&b)
		t := func(k string) string { return a.I18n.T(ctx, lang, "import.report_doc."+k, nil) }
		_ = w.Write([]string{t("section"), t("what"), t("count"), t("line"), t("ref"), t("title_col"), t("detail"), t("link")})
		for _, h := range head {
			_ = w.Write(csvsafe.Row([]string{t("about"), h[0], "", "", "", h[1], "", ""}))
		}
		for _, r := range rows {
			_ = w.Write(csvsafe.Row([]string{r.section, r.what, r.count, r.line, r.ref, r.title, r.detail, r.link}))
		}
		w.Flush()
		if err := w.Error(); err != nil {
			return nil, err
		}
		return &ImportReportFile{Name: name, ContentType: "text/csv; charset=utf-8", Data: b.Bytes()}, nil
	}
	title := a.I18n.T(ctx, lang, "import.report_doc.title", map[string]string{"name": run.FileName})
	lines := []pdfdoc.Line{{Text: title, Bold: true, Size: 16}}
	for _, h := range head {
		lines = append(lines, pdfdoc.Line{Text: h[0] + ": " + h[1]})
	}
	section := ""
	for _, r := range rows {
		if r.section != section {
			section = r.section
			lines = append(lines, pdfdoc.Line{Text: section, Bold: true, Size: 13, Space: 10})
		}
		var parts []string
		if r.line != "" {
			parts = append(parts, a.I18n.T(ctx, lang, "import.report_doc.at_line", map[string]string{"line": r.line}))
		}
		for _, p := range []string{r.what, r.count, r.title, r.ref, r.detail, r.link} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		lines = append(lines, pdfdoc.Line{Text: strings.Join(parts, " · ")})
	}
	return &ImportReportFile{Name: name, ContentType: "application/pdf", Data: pdfdoc.Write(title, lang, lines)}, nil
}

// reportRows lists the facts of the run (label, value) and the rows of
// its report.
func (a *App) reportRows(ctx context.Context, run *ImportRun, lang string) ([][2]string, []reportRow) {
	t := func(key string, params map[string]string) string { return a.I18n.T(ctx, lang, key, params) }
	base := strings.TrimRight(a.Config.Get().Server.BaseURL, "/")
	when := func(at time.Time) string { return at.UTC().Format("2006-01-02 15:04 UTC") }
	head := [][2]string{
		{t("import.file", nil), run.FileName},
		{t("import.sha256", nil), run.SHA256},
		{t("common.status", nil), t("import.state."+run.State, nil)},
		{t("import.started", nil), strings.TrimSpace(run.CreatedByName + ", " + when(run.CreatedAt))},
		{t("import.report_doc.made", nil), when(time.Now())},
	}
	var manifest struct {
		Source map[string]string `json:"source"`
	}
	if json.Unmarshal(run.Manifest, &manifest) == nil && manifest.Source["system"] != "" {
		head = append(head, [2]string{t("import.source", nil), manifest.Source["system"]})
	}
	if run.Error != "" {
		head = append(head, [2]string{t("import.report_doc.error", nil), run.Error})
	}
	var rows []reportRow
	counts := func(section string, m map[string]int) {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			rows = append(rows, reportRow{section: section, what: t("import.kind."+k, nil), count: strconv.Itoa(m[k])})
		}
	}
	var rep importer.Report
	if json.Unmarshal(run.Report, &rep) == nil {
		counts(t("import.report_doc.contents", nil), rep.Counts)
		for _, l := range rep.Losses {
			rows = append(rows, reportRow{section: t("import.losses", nil), what: l.What, count: strconv.Itoa(l.Count)})
		}
		for _, p := range rep.Problems {
			rows = append(rows, reportRow{section: t("import.report_doc.problems", nil), what: t("import.problem."+p.Code, nil),
				line: lineText(p.Line), ref: p.Ref, detail: p.Detail})
		}
	}
	var res ImportResult
	if len(run.Result) > 0 && json.Unmarshal(run.Result, &res) == nil {
		written := "import.report_doc.written"
		if res.Test {
			written = "import.report_doc.would_write"
		}
		counts(t(written, nil), res.Counts)
		counts(t("import.report_doc.later", nil), res.Later)
		left := make([]string, 0, len(res.Left))
		for k := range res.Left {
			left = append(left, k)
		}
		sort.Strings(left)
		for _, k := range left {
			kind, reason, _ := strings.Cut(k, ".")
			rows = append(rows, reportRow{section: t("import.report_doc.left", nil),
				what: t("import.left."+reason, map[string]string{"kind": t("import.kind."+kind, nil), "n": strconv.Itoa(res.Left[k])}), count: strconv.Itoa(res.Left[k])})
		}
		rows = append(rows, reportRow{section: t("import.report_doc.people", nil), what: t("import.report_doc.matched", nil), count: strconv.Itoa(res.People.Matched)})
		for _, n := range res.People.Unmatched {
			rows = append(rows, reportRow{section: t("import.report_doc.people", nil), what: t("import.report_doc.unmatched", nil), title: n})
		}
		items := func(section string, list []ImportItem) {
			for _, it := range list {
				link := ""
				if it.Target > 0 {
					link = base + "/e/" + strconv.FormatInt(it.Target, 10)
				}
				rows = append(rows, reportRow{section: section, what: t("import.item."+it.Code, nil), line: lineText(it.Line), ref: it.Ref,
					title: it.Title, detail: it.Detail, link: link})
			}
		}
		items(t("import.report_doc.refused", nil), res.Refused)
		items(t("import.report_doc.skipped", nil), res.Skipped)
		items(t("import.report_doc.review", nil), res.Review)
		if res.More > 0 {
			rows = append(rows, reportRow{section: t("import.report_doc.more", nil), count: strconv.Itoa(res.More)})
		}
	}
	return head, rows
}

// importDoneKind is the kind of the notice that a writing has ended.
const importDoneKind = "import_done"

func init() { notify.RegisterKind(importDoneKind, "") }

// noticeImportDone tells the person who started a writing that it ended
// (written or stopped), in the transaction that ends it, with the link to
// the report.
func (a *App) noticeImportDone(ctx context.Context, tx pgx.Tx, id int64, state string) error {
	if state != "written" && state != "write_failed" {
		return nil
	}
	var by *int64
	var name string
	if err := tx.QueryRow(ctx, `SELECT written_by, file_name FROM import_runs WHERE id = $1`, id).Scan(&by, &name); err != nil || by == nil {
		return err
	}
	params := map[string]string{"name": name}
	_, err := a.Notify.SendQ(ctx, tx, []int64{*by}, notify.Message{Kind: importDoneKind, EntityType: "import", EntityID: id,
		Link: "/app/admin/import?run=" + strconv.FormatInt(id, 10),
		Text: func(lang string) (string, string) {
			return a.I18n.T(ctx, lang, "import.notice."+state+"_title", params), a.I18n.T(ctx, lang, "import.notice."+state+"_body", params)
		}})
	return err
}

// lineText is a line of the file, empty for none.
func lineText(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}
