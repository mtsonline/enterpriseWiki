package server

import (
	"fmt"
	"net/http"
	"slices"
)

// The third area of the demo: the intranet of a fictional university in the
// template of data "Wiki / University" (decision of the project owner,
// 10.12.2026): a portal start page with announcements, quick links, events
// and changes; an organisation handbook whose topics are cards; a guide
// with a table of contents. Its headings are bars, its menu a bar in the
// main colour – what the template brings. All names are made up; the
// university has no addresses of its own (the rules of the demo allow only
// those of the demo company).

// universityTemplate is the shipped template of data of the area.
const universityTemplate = "core.template/example-university"

// universityFrame are the positions of the frame of the template that get
// the blocks of the site (menu, search, user menu, page tree, footer), so
// the area looks complete with a template that has no placements yet.
var universityFrame = []string{"top-bar", "header-nav", "header-tools", "sidebar", "sidebar-bottom", "footer"}

func buildUniversity(d *demoRun, r *demoRefs) {
	r.university = d.category(r.root, "University (example)", "Hochschule (Beispiel)",
		"Area 3: the staff portal of a fictional university – announcements, an organisation handbook as cards and guides, in the template “Wiki / University”.",
		"Bereich 3: das Beschäftigten-Portal einer erfundenen Hochschule – Mitteilungen, ein Organisationshandbuch als Karten und Anleitungen, im Template „Wiki / Hochschule“.",
		map[string]any{"position": 3})
	if d.err != nil || r.university == 0 {
		return
	}
	universityLook(d, r)
	r.uniNews = d.category(r.university, "Announcements", "Mitteilungen",
		"Announcements of the university for its staff.", "Mitteilungen der Hochschule an ihre Beschäftigten.", map[string]any{"position": 1})
	r.uniHandbook = d.category(r.university, "Organisation handbook", "Organisationshandbuch",
		"Rules, processes and guides of the university, topic by topic.", "Regeln, Abläufe und Anleitungen der Hochschule, Thema für Thema.", map[string]any{"position": 2})
	universityNews(d, r)
	universityHandbook(d, r)
	universityPortal(d, r)
}

// universityLook gives the area its template and, for that template, the
// blocks of the frame the site and the demo area place (only at the
// positions of the frame; as placements of the category, so removing the
// demo removes them too).
func universityLook(d *demoRun, r *demoRefs) {
	d.optional("university-template", func() {
		tpl := universityTemplate
		d.call(http.MethodPut, fmt.Sprintf("/api/v1/categories/%d", r.university), map[string]any{"template": &tpl}, nil)
		if d.err != nil {
			return
		}
		type placed struct {
			Block    string         `json:"block"`
			Position string         `json:"position"`
			Sort     int            `json:"sort"`
			Options  map[string]any `json:"options,omitempty"`
		}
		// what the site and the demo area place for their template (the
		// blocks the area would show with it; the defaults of the blocks
		// apply without placements anyway)
		out := []map[string]any{}
		for _, level := range []string{"site", fmt.Sprintf("category?target=%d", r.root)} {
			var got struct {
				Placements []placed `json:"placements"`
			}
			d.call(http.MethodGet, "/api/v1/placements/"+level, nil, &got)
			if d.err != nil {
				return
			}
			for _, p := range got.Placements {
				if !slices.Contains(universityFrame, p.Position) {
					continue
				}
				pl := map[string]any{"block": p.Block, "position": p.Position, "sort": p.Sort, "include_pages": true, "include_subcategories": true}
				if len(p.Options) > 0 {
					pl["options"] = p.Options
				}
				out = append(out, pl)
			}
		}
		if len(out) > 0 {
			d.call(http.MethodPut, fmt.Sprintf("/api/v1/placements/category?target=%d&template=%s", r.university, universityTemplate), map[string]any{"placements": out}, nil)
		}
	})
}

// universityNews: two announcements (the portal shows the newest).
func universityNews(d *demoRun, r *demoRefs) {
	d.pageF(r.uniNews, "Library opening hours over the holidays", "Öffnungszeiten der Bibliothek in den Feiertagen", func(tr trf) string {
		return `<p>` + tr("Between the holidays the library is open from 9 to 13 o’clock. Books can be returned at the box at the entrance at any time.",
			"Zwischen den Feiertagen hat die Bibliothek von 9 bis 13 Uhr geöffnet. Bücher können jederzeit am Rückgabekasten beim Eingang abgegeben werden.") + `</p>`
	}, map[string]any{"position": 1})
	d.pageF(r.uniNews, "Sign in with a passkey", "Anmelden mit Passkey", func(tr trf) string {
		return `<p>` + tr("From now on all staff can sign in with a passkey instead of a password: faster and safe against phishing. Set it up in your profile under Security.",
			"Ab sofort können sich alle Beschäftigten mit einem Passkey statt mit einem Passwort anmelden: schneller und sicher vor Phishing. Eingerichtet wird er im Profil unter Sicherheit.") + `</p>`
	}, map[string]any{"position": 2})
}

// universityHandbook: the topics of the organisation handbook as cards (the
// overview below the start page) and a start page with a search in the
// handbook.
func universityHandbook(d *demoRun, r *demoRefs) {
	topic := func(pos int, en, de, introEN, introDE string, sections ...[4]string) int64 {
		return d.pageF(r.uniHandbook, en, de, func(tr trf) string {
			s := `<p>` + tr(introEN, introDE) + `</p>`
			for _, x := range sections {
				s += `<h2>` + tr(x[0], x[1]) + `</h2><p>` + tr(x[2], x[3]) + `</p>`
			}
			return s
		}, map[string]any{"position": pos})
	}
	r.uniGuide = d.pageF(r.uniHandbook, "Guides and help", "Anleitungen und Hilfe", func(tr trf) string {
		return `<p>` + tr("How to write documents everybody can read – with a screen reader, on the phone, printed.",
			"So schreiben Sie Dokumente, die alle lesen können – mit Screenreader, am Handy, ausgedruckt.") + `</p>` +
			`<h2>` + tr("Contents", "Inhalt") + `</h2>` + macro("toc", map[string]string{"levels": "3"}, "") +
			`<h2>` + tr("Use the headings of the editor", "Die Überschriften des Editors verwenden") + `</h2><p>` +
			tr("Headings give a page its structure. Screen readers jump from heading to heading, and the table of contents builds itself from them.",
				"Überschriften geben einer Seite ihre Gliederung. Screenreader springen von Überschrift zu Überschrift, und das Inhaltsverzeichnis entsteht von selbst daraus.") + `</p>` +
			`<h2>` + tr("Describe pictures", "Bilder beschreiben") + `</h2><p>` +
			tr("Every picture that says something gets a short alternative text. Pictures that only decorate get none.",
				"Jedes Bild, das etwas aussagt, bekommt einen kurzen Alternativtext. Bilder, die nur schmücken, bekommen keinen.") + `</p>` +
			`<h2>` + tr("Links that say where they lead", "Links, die sagen, wohin sie führen") + `</h2><p>` +
			tr("Write “Form for business trips” instead of “here”. Then a link makes sense on its own too.",
				"Schreiben Sie „Formular für Dienstreisen“ statt „hier“. Dann ergibt ein Link auch für sich allein Sinn.") + `</p>` +
			macro("panel", map[string]string{"type": "tip", "title": tr("Questions?", "Fragen?")},
				`<p>`+tr("The central IT services help you, phone +43 00 234 56 00.", "Die zentralen IT-Services helfen Ihnen, Telefon +43 00 234 56 00.")+`</p>`)
	}, map[string]any{"position": 1})
	topic(2, "Studies and teaching", "Studium und Lehre", "Courses, exams and the academic calendar.", "Lehrveranstaltungen, Prüfungen und der Studienkalender.",
		[4]string{"Planning courses", "Lehrveranstaltungen planen", "Courses for the next term are entered by the end of May.", "Lehrveranstaltungen für das nächste Semester werden bis Ende Mai eingetragen."},
		[4]string{"Exams", "Prüfungen", "Dates of exams are announced at least four weeks ahead.", "Prüfungstermine werden mindestens vier Wochen vorher bekannt gegeben."})
	topic(3, "Research", "Forschung", "Projects, funding and research data.", "Projekte, Förderungen und Forschungsdaten.",
		[4]string{"Applying for funding", "Förderung beantragen", "The research service checks applications before they are sent.", "Der Forschungsservice prüft Anträge, bevor sie eingereicht werden."})
	r.uniStaff = topic(4, "Staff", "Personal", "Employment, holidays and further training.", "Anstellung, Urlaub und Weiterbildung.",
		[4]string{"Holidays", "Urlaub", "Holidays are requested in the portal and decided by the head of the unit.", "Urlaub wird im Portal beantragt und von der Leitung der Einheit entschieden."},
		[4]string{"Further training", "Weiterbildung", "Every member of staff has five days of further training a year.", "Alle Beschäftigten haben fünf Tage Weiterbildung im Jahr."})
	r.uniIT = topic(5, "IT services", "IT-Services", "Accounts, devices and help with IT.", "Konten, Geräte und Hilfe bei der IT.",
		[4]string{"Your account", "Ihr Konto", "One account for the portal, e-mail and the learning platform.", "Ein Konto für Portal, E-Mail und Lernplattform."})
	// the topics as compact cards: title and date (the beginning of the text
	// would run into the headings of the pages)
	d.display(r.uniHandbook, map[string]any{"view": "cards", "excerpt": false})
	start := d.pageF(r.uniHandbook, "Organisation handbook", "Organisationshandbuch", func(tr trf) string {
		return macro("panel", map[string]string{"type": "info", "title": tr("Welcome!", "Herzlich willkommen!")},
			`<p>`+tr("Find the rules, processes and guides of the university here.", "Hier finden Sie die Regeln, Abläufe und Anleitungen der Hochschule.")+`</p>`+
				macro("searchbox", map[string]string{"category": itoa(r.uniHandbook), "label": tr("Search in the handbook", "Im Handbuch suchen")}, ""))
	}, map[string]any{"position": 0})
	if start != 0 {
		// hidden from the list of topics: it is the start page above them
		d.call(http.MethodPatch, fmt.Sprintf("/api/v1/elements/%d", start), map[string]any{"hidden": true}, nil)
		d.startPage(r.uniHandbook, start)
	}
}

// universityPortal: the start page of the area, like the portal of a
// university: announcements, quick links, events and the latest changes.
func universityPortal(d *demoRun, r *demoRefs) {
	r.uniPortal = d.pageF(r.university, "Staff portal", "Beschäftigten-Portal", func(tr trf) string {
		return `<p>` + tr("Welcome to the staff portal of the Example University.", "Willkommen im Beschäftigten-Portal der Beispiel-Hochschule.") + ` ` +
			tr("This area shows the template “Wiki / University”.", "Dieser Bereich zeigt das Template „Wiki / Hochschule“.") + ` ` +
			tr("Its menu is a bar in the main colour, its headings are bars too.", "Sein Menü ist eine Leiste in der Hauptfarbe, seine Überschriften sind ebenfalls Balken.") + `</p>` +
			`<h2>` + tr("Announcements", "Mitteilungen") + `</h2>` +
			macro("news", map[string]string{"source": "category:" + itoa(r.uniNews), "layout": "cards", "limit": "3"}, "") +
			`<h2>` + tr("Organisation handbook", "Organisationshandbuch") + `</h2><p>` +
			`<a href="` + cURL(r.uniHandbook) + `">` + tr("All topics of the handbook", "Alle Themen des Handbuchs") + `</a> · ` +
			`<a href="` + eURLor(r.uniGuide, cURL(r.uniHandbook)) + `">` + tr("Guide: writing accessible documents", "Anleitung: barrierefreie Dokumente schreiben") + `</a></p>` +
			`<h2>` + tr("Quick access", "Schnellzugriff") + `</h2><ul>` +
			`<li><a href="` + eURLor(r.uniStaff, cURL(r.uniHandbook)) + `">` + tr("Request holidays", "Urlaub beantragen") + `</a></li>` +
			`<li><a href="` + eURLor(r.uniIT, cURL(r.uniHandbook)) + `">` + tr("Help with your account", "Hilfe zum Konto") + `</a></li></ul>` +
			`<h2>` + tr("Events", "Termine") + `</h2>` +
			macro("events", map[string]string{"limit": "3", "days": "60"}, "") +
			`<h2>` + tr("Recently changed", "Zuletzt geändert") + `</h2>` +
			macro("recent", map[string]string{"count": "5", "scope": "all"}, "")
	}, map[string]any{"position": 0})
	d.startPage(r.university, r.uniPortal)
}
