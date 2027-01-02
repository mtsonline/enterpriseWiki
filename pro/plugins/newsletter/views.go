package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The block "Manage the newsletter" (macro pro.newsletter.manage) stands
// in the page of each newsletter. The wiki shows its HTML to everyone and,
// to a signed-in reader, its live view (ui: manage): the contacts and the
// issues with forms and buttons, each only to who has the permission on
// this newsletter. The forms and buttons name the newsletter (and the
// issue or contact) in their params; the wiki fills them into the path of
// the action and checks the permission there again, as on every call.

const (
	viewContacts = 50 // contacts shown, the newest
	viewDrafts   = 20 // drafts shown with their forms
	viewSent     = 20 // sent issues shown
)

// manageBlock is the block in Markdown, as the editor writes it.
const manageBlock = "::" + pluginID + ".manage\n"

type node = map[string]any

func tr(en, de string) map[string]string { return map[string]string{"en": en, "de": de} }

// RenderMacro gives the HTML of the block for everyone (print, search,
// readers without the live view): a short hint, never data of the
// newsletter.
func (n *newsletter) RenderMacro(_ context.Context, req *pluginv1.RenderMacroRequest) (*pluginv1.RenderMacroResponse, error) {
	if req.GetName() == preferencesView {
		// the page of one's subscriptions: the same for everyone, the view
		// shows the reader's own with the link of an e-mail
		text := "Your subscriptions to the newsletters of this site. Open this page with the link at the end of a newsletter e-mail."
		if req.GetContext().GetLanguage() == "de" {
			text = "Ihre Abos der Newsletter dieser Website. Öffnen Sie diese Seite mit dem Link am Ende einer Newsletter-E-Mail."
		}
		return &pluginv1.RenderMacroResponse{Html: `<p class="ew-help">` + text + `</p>`}, nil
	}
	if req.GetName() != "manage" {
		return nil, status.Error(codes.NotFound, "block")
	}
	text := "Who manages this newsletter sees its contacts and issues here."
	if req.GetContext().GetLanguage() == "de" {
		text = "Wer diesen Newsletter verwaltet, sieht hier seine Kontakte und Ausgaben."
	}
	return &pluginv1.RenderMacroResponse{Html: `<p class="ew-help">` + text + `</p>`}, nil
}

// DescribeView describes the live view of the block for the person who
// reads the page (the wiki checked that they may see it).
func (n *newsletter) DescribeView(ctx context.Context, req *pluginv1.DescribeViewRequest) (*pluginv1.DescribeViewResponse, error) {
	if req.GetView() == preferencesView {
		// public: guests too; the token of the page's address, if any
		var params struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal([]byte(req.GetParamsJson()), &params); err != nil {
			return nil, status.Error(codes.InvalidArgument, "parameters")
		}
		tree, err := n.preferencesTree(ctx, site(req.GetContext()), params.Token, req.GetContext().GetLanguage())
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(tree)
		return &pluginv1.DescribeViewResponse{TreeJson: string(b)}, nil
	}
	if req.GetView() != "manage" {
		return nil, status.Error(codes.NotFound, "view")
	}
	var params struct {
		Element int64 `json:"element"`
	}
	if err := json.Unmarshal([]byte(req.GetParamsJson()), &params); err != nil || params.Element <= 0 {
		return nil, status.Error(codes.InvalidArgument, "parameters")
	}
	db := n.database()
	if db == nil {
		return nil, status.Error(codes.Unavailable, "not started")
	}
	// the host answers for the person who reads (call token)
	ctx = plugin.ForCall(plugin.WithCall(ctx, req.GetContext()))
	may := map[string]bool{}
	for _, key := range []string{"pro.newsletter.manage", "pro.newsletter.contacts", "pro.newsletter.write", "pro.newsletter.send"} {
		res, err := n.host.CheckPermission(ctx, &pluginv1.CheckPermissionRequest{
			Key: key, Object: &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(params.Element, 10)}})
		if err != nil {
			return nil, status.Error(codes.Unavailable, "the host did not answer")
		}
		may[key] = res.GetAllowed()
	}
	st := site(req.GetContext())
	children := []node{}
	if may["pro.newsletter.manage"] {
		part, err := settingsPart(ctx, db, st, params.Element)
		if err != nil {
			return nil, err
		}
		children = append(children, part)
		d, err := readDigest(ctx, db, st, params.Element)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "database")
		}
		children = append(children, digestPart(params.Element, d))
	}
	if may["pro.newsletter.contacts"] {
		part, err := contactsPart(ctx, db, st, params.Element)
		if err != nil {
			return nil, err
		}
		children = append(children, part)
	}
	// the templates with their current titles, once for the form of a new
	// issue and their own part
	var templates []templateEntry
	if may["pro.newsletter.write"] {
		var err error
		if templates, err = templatesOf(ctx, db, st, params.Element); err != nil {
			return nil, status.Error(codes.Unavailable, "database")
		}
		n.withTitles(ctx, params.Element, templates)
	}
	if may["pro.newsletter.write"] || may["pro.newsletter.send"] {
		part, err := issuesPart(ctx, db, st, params.Element, may["pro.newsletter.write"], may["pro.newsletter.send"], func(element int64) pageState {
			return n.pageStateOf(ctx, element)
		}, templates)
		if err != nil {
			return nil, err
		}
		children = append(children, part)
	}
	if may["pro.newsletter.write"] {
		cur, err := readSettings(ctx, db, st, params.Element)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "database")
		}
		children = append(children, templatesPart(params.Element, templates, cur.TextOnly))
	}
	if len(children) == 0 {
		children = append(children, node{"kind": "text", "tone": "muted",
			"text": tr("Who manages this newsletter sees its contacts and issues here.", "Wer diesen Newsletter verwaltet, sieht hier seine Kontakte und Ausgaben.")})
	}
	tree, err := json.Marshal(node{"kind": "stack", "children": children})
	if err != nil {
		return nil, err
	}
	return &pluginv1.DescribeViewResponse{TreeJson: string(tree)}, nil
}

// contactsPart: the number of active contacts, the newest with a button
// to remove each, and the form to add one.
func contactsPart(ctx context.Context, db *sql.DB, st string, nl int64) (node, error) {
	var total int64
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM contacts WHERE site = $2 AND newsletter = $1 AND state = 'active'`, nl, st).Scan(&total); err != nil {
		return nil, status.Error(codes.Unavailable, "database")
	}
	rows, err := db.QueryContext(ctx, `SELECT id, address, name, lang, to_char(added_at AT TIME ZONE 'UTC', 'YYYY-MM-DD')
		FROM contacts WHERE site = $3 AND newsletter = $1 AND state = 'active' ORDER BY id DESC LIMIT $2`, nl, viewContacts, st)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "database")
	}
	defer func() { _ = rows.Close() }()
	table := []map[string]string{}
	var remove []node
	for rows.Next() {
		var id int64
		var addr, name, lang, added string
		if err := rows.Scan(&id, &addr, &name, &lang, &added); err != nil {
			return nil, status.Error(codes.Unavailable, "database")
		}
		table = append(table, map[string]string{"address": addr, "name": name, "lang": lang, "added": added})
		remove = append(remove, node{"kind": "button", "variant": "danger", "action": "pro.newsletter.contacts.remove",
			"label":  tr("Remove "+addr, addr+" entfernen"),
			"params": node{"newsletter": strconv.FormatInt(nl, 10), "contact": strconv.FormatInt(id, 10)}})
	}
	if rows.Err() != nil {
		return nil, status.Error(codes.Unavailable, "database")
	}
	children := []node{}
	if len(table) == 0 {
		children = append(children, node{"kind": "notice", "tone": "info", "text": tr("No contacts yet.", "Noch keine Kontakte.")})
	} else {
		if total > int64(len(table)) {
			children = append(children, node{"kind": "text", "tone": "muted", "text": tr(
				fmt.Sprintf("The %d newest of %d contacts. All of them: API or command line (pro.newsletter.contacts.list).", len(table), total),
				fmt.Sprintf("Die %d neuesten von %d Kontakten. Alle: API oder Kommandozeile (pro.newsletter.contacts.list).", len(table), total))})
		}
		children = append(children, node{"kind": "table", "label": tr("Contacts", "Kontakte"), "rows": table, "columns": []node{
			{"key": "address", "label": tr("E-mail address", "E-Mail-Adresse")},
			{"key": "name", "label": tr("Name", "Name")},
			{"key": "lang", "label": tr("Language", "Sprache")},
			{"key": "added", "label": tr("Added", "Hinzugefügt")}}})
		children = append(children, node{"kind": "section", "title": tr("Remove a contact", "Einen Kontakt entfernen"), "children": remove})
	}
	audience, err := audienceOf(ctx, db, st, nl)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "database")
	}
	children = append(children, audiencePart(nl, audience))
	children = append(children, importPart(nl, total))
	children = append(children, node{"kind": "form", "label": tr("Add a contact", "Einen Kontakt hinzufügen"),
		"action": "pro.newsletter.contacts.add", "params": node{"newsletter": strconv.FormatInt(nl, 10)},
		"submit": tr("Add", "Hinzufügen"), "fields": []node{
			{"name": "address", "label": tr("E-mail address", "E-Mail-Adresse"), "type": "text", "required": true},
			{"name": "name", "label": tr("Name", "Name"), "type": "text"},
			{"name": "language", "label": tr("Language", "Sprache"), "type": "text",
				"help": tr("For example de or en. Issues come in this language where the page has a version in it. Empty: the default language of the wiki.",
					"Zum Beispiel de oder en. Ausgaben kommen in dieser Sprache, wo die Seite eine Fassung darin hat. Leer: die Standardsprache des Wikis.")},
			{"name": "consent", "label": tr("The contact agreed to receive this newsletter", "Der Kontakt hat dem Empfang dieses Newsletters zugestimmt"), "type": "bool", "required": true}}})
	return node{"kind": "section", "title": tr(fmt.Sprintf("Contacts (%d)", total), fmt.Sprintf("Kontakte (%d)", total)), "children": children}, nil
}

// importPart: the form to import contacts (CSV or vCards, pasted as
// text) and the link to the export as CSV.
func importPart(nl int64, total int64) node {
	id := strconv.FormatInt(nl, 10)
	children := []node{
		{"kind": "form", "label": tr("Import contacts", "Kontakte importieren"),
			"action": "pro.newsletter.contacts.import", "params": node{"newsletter": id},
			"submit": tr("Import", "Importieren"), "fields": []node{
				{"name": "format", "label": tr("Format", "Format"), "type": "select", "value": "csv", "required": true, "options": []node{
					{"value": "csv", "label": tr("CSV (first row: names of the columns)", "CSV (erste Zeile: Namen der Spalten)")},
					{"value": "vcard", "label": tr("vCards", "vCards")},
					{"value": "xlsx", "label": tr("Excel file (.xlsx, first sheet; first row: names of the columns)", "Excel-Datei (.xlsx, erstes Blatt; erste Zeile: Namen der Spalten)")}}},
				{"name": "file", "label": tr("File (CSV, vCards or Excel)", "Datei (CSV, vCards oder Excel)"), "type": "file", "required": true,
					"accept": []string{".csv", ".txt", ".vcf", ".xlsx", "text/csv", "text/vcard"},
					"help": tr("CSV: a column email (or name it below), optionally name; separated by comma, semicolon or tab; in UTF-8. Addresses that left the newsletter are not added again.",
						"CSV: eine Spalte email (oder unten benennen), dazu wahlweise name; getrennt durch Komma, Semikolon oder Tabulator; in UTF-8. Adressen, die sich abgemeldet haben, werden nicht wieder hinzugefügt.")},
				{"name": "address_column", "label": tr("Column of the e-mail addresses (optional)", "Spalte der E-Mail-Adressen (optional)"), "type": "text"},
				{"name": "name_column", "label": tr("Column of the names (optional)", "Spalte der Namen (optional)"), "type": "text"},
				{"name": "consent", "label": tr("Every contact agreed to receive this newsletter", "Jeder Kontakt hat dem Empfang dieses Newsletters zugestimmt"), "type": "bool", "required": true}}},
	}
	if total > 0 {
		children = append(children, node{"kind": "link", "href": "/api/v1/x/pro.newsletter/newsletters/" + id + "/contacts/export",
			"text": tr("Export the contacts as CSV (with the proof of consent)", "Kontakte als CSV exportieren (mit Nachweis der Einwilligung)")})
	}
	return node{"kind": "section", "title": tr("Import and export", "Import und Export"), "children": children}
}

// issuesPart: the drafts, each with its form (write) and the buttons for
// a test, sending (send) and deleting; the form for a new draft; the sent
// issues.
func issuesPart(ctx context.Context, db *sql.DB, st string, nl int64, write, send bool, stateOf func(element int64) pageState, templates []templateEntry) (node, error) {
	id := strconv.FormatInt(nl, 10)
	cur, err := readSettings(ctx, db, st, nl)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "database")
	}
	textOnly := cur.TextOnly
	children := []node{}
	drafts, err := db.QueryContext(ctx, `SELECT id, subject, body, COALESCE(element, 0), scheduled_at, scheduled_outdated, COALESCE(scheduled_revision, 0), COALESCE(schedule_error, ''),
		COALESCE(review_state, ''), COALESCE(review_note, ''), review_send
		FROM issues WHERE site = $3 AND newsletter = $1 AND state = 'draft' ORDER BY id DESC LIMIT $2`, nl, viewDrafts, st)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "database")
	}
	defer func() { _ = drafts.Close() }()
	for drafts.Next() {
		var issue, element, scheduledRevision int64
		var subject, body, scheduleError string
		var scheduled sql.NullTime
		var scheduledOutdated, reviewSend bool
		var reviewState, reviewNote string
		if err := drafts.Scan(&issue, &subject, &body, &element, &scheduled, &scheduledOutdated, &scheduledRevision, &scheduleError, &reviewState, &reviewNote, &reviewSend); err != nil {
			return nil, status.Error(codes.Unavailable, "database")
		}
		p := node{"newsletter": id, "issue": strconv.FormatInt(issue, 10)}
		part := []node{}
		if element != 0 {
			// written as a page: the editor of the wiki; the checks read the
			// page when a test or the sending is asked for (the subject here
			// is the title when the page was made)
			part = append(part, node{"kind": "text", "text": tr("This issue is a page. Its title is the subject; the checks run with each test and when sending.",
				"Diese Ausgabe ist eine Seite. Ihr Titel ist der Betreff; die Prüfungen laufen bei jedem Test und beim Verschicken.")})
			if write {
				part = append(part, node{"kind": "link", "text": tr("Edit the page "+subject, "Die Seite "+subject+" bearbeiten"), "href": "/e/" + strconv.FormatInt(element, 10) + "/edit"})
			}
		} else if found := checkText(subject, body); len(found) > 0 {
			part = append(part, problemsPart(found))
		}
		if write && element != 0 {
			part = append(part, testButtons(p, subject)...)
		} else if write {
			part = append(part, node{"kind": "form", "label": tr("Draft: "+subject, "Entwurf: "+subject),
				"action": "pro.newsletter.issues.update", "params": p, "submit": tr("Save the draft", "Entwurf speichern"),
				"fields": []node{
					{"name": "subject", "label": tr("Subject", "Betreff"), "type": "text", "value": subject, "required": true},
					{"name": "body", "label": tr("Text (Markdown)", "Text (Markdown)"), "type": "textarea", "value": body, "required": true, "help": placeholderHelp}}})
			part = append(part, testButtons(p, subject)...)
		} else {
			part = append(part, node{"kind": "text", "text": tr("Draft: "+subject, "Entwurf: "+subject)})
		}
		page := stateOf(element)
		// with an approval, sending and planning only once approved (the
		// server checks it again, also that nothing changed since)
		mayGo := send
		if cur.ApprovalWorkflow != 0 {
			part = append(part, reviewPart(p, subject, page, reviewState, reviewNote, reviewSend, write, send)...)
			mayGo = send && reviewState == "approved"
		}
		if mayGo || scheduled.Valid {
			part = append(part, schedulePart(p, subject, page, scheduled, scheduledOutdated, scheduledRevision, scheduleError)...)
		}
		if outdated := page.Outdated; mayGo && len(outdated) > 0 {
			// older translations: sending asks to confirm that they go out
			langs := strings.Join(outdated, ", ")
			part = append(part, node{"kind": "form", "label": tr("Send "+subject+" to all contacts", subject+" an alle Kontakte verschicken"),
				"action": "pro.newsletter.issues.send_outdated", "params": p, "submit": tr("Send", "Verschicken"),
				"fields": []node{{"name": "include_outdated", "type": "bool", "required": true,
					"label": tr("The translations "+langs+" are older than the original. Send them as they are.",
						"Die Übersetzungen "+langs+" sind älter als das Original. Sie so verschicken, wie sie sind."),
					"help": tr("Without this, update the translations first.", "Sonst aktualisieren Sie zuerst die Übersetzungen.")}}})
		} else if mayGo {
			part = append(part, node{"kind": "button", "label": tr("Send "+subject+" to all contacts", subject+" an alle Kontakte verschicken"),
				"action": "pro.newsletter.issues.send", "params": p, "variant": "primary"})
		}
		children = append(children, node{"kind": "section", "title": tr("Draft: "+subject, "Entwurf: "+subject), "children": part})
	}
	if drafts.Err() != nil {
		return nil, status.Error(codes.Unavailable, "database")
	}
	if write {
		children = append(children, newIssueForm(id, textOnly, templates))
	}
	sent, err := db.QueryContext(ctx, `SELECT subject, to_char(sent_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI "UTC"'), COALESCE(recipients, 0)
		FROM issues WHERE site = $3 AND newsletter = $1 AND state = 'sent' ORDER BY sent_at DESC, id DESC LIMIT $2`, nl, viewSent, st)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "database")
	}
	defer func() { _ = sent.Close() }()
	rows := []map[string]string{}
	for sent.Next() {
		var subject, at string
		var recipients int64
		if err := sent.Scan(&subject, &at, &recipients); err != nil {
			return nil, status.Error(codes.Unavailable, "database")
		}
		rows = append(rows, map[string]string{"subject": subject, "sent": at, "recipients": strconv.FormatInt(recipients, 10)})
	}
	if sent.Err() != nil {
		return nil, status.Error(codes.Unavailable, "database")
	}
	if len(rows) > 0 {
		children = append(children, node{"kind": "table", "label": tr("Sent issues", "Verschickte Ausgaben"), "rows": rows, "columns": []node{
			{"key": "subject", "label": tr("Subject", "Betreff")},
			{"key": "sent", "label": tr("Sent", "Verschickt")},
			{"key": "recipients", "label": tr("Recipients", "Empfänger")}}})
	}
	if len(children) == 0 {
		children = append(children, node{"kind": "notice", "tone": "info", "text": tr("No issues yet.", "Noch keine Ausgaben.")})
	}
	return node{"kind": "section", "title": tr("Issues", "Ausgaben"), "children": children}, nil
}

// reviewPart shows the approval of a draft where the newsletter asks for
// one: its state, the note of a rejection, and for who writes issues the
// request (optionally to send right after the approval, for who may send)
// or its withdrawal.
func reviewPart(p node, subject string, page pageState, state, note string, sendAfter, write, send bool) []node {
	var part []node
	switch state {
	case "pending":
		text := tr(subject+" waits for approval.", subject+" wartet auf die Freigabe.")
		if sendAfter {
			text = tr(subject+" waits for approval and goes out right after it.", subject+" wartet auf die Freigabe und geht gleich danach hinaus.")
		}
		part = append(part, node{"kind": "notice", "tone": "info", "text": text})
		if write {
			part = append(part, node{"kind": "button", "label": tr("Withdraw the request for approval of "+subject, "Anfrage zur Freigabe von "+subject+" zurückziehen"),
				"action": "pro.newsletter.issues.review_withdraw", "params": p, "variant": "secondary"})
		}
		return part
	case "approved":
		part = append(part, node{"kind": "notice", "tone": "success",
			"text": tr(subject+" is approved. A change of the issue needs a new approval.", subject+" ist freigegeben. Eine Änderung der Ausgabe braucht eine neue Freigabe.")})
	case "rejected":
		text := tr(subject+" was not approved.", subject+" wurde nicht freigegeben.")
		if note != "" {
			text = tr(subject+" was not approved: "+note, subject+" wurde nicht freigegeben: "+note)
		}
		part = append(part, node{"kind": "notice", "tone": "warning", "text": text})
	default:
		part = append(part, node{"kind": "notice", "tone": "info",
			"text": tr("This newsletter asks for an approval of each issue before it is sent.", "Dieser Newsletter verlangt vor dem Verschicken eine Freigabe jeder Ausgabe.")})
	}
	if !write {
		return part
	}
	var fields []node
	if send {
		fields = append(fields, node{"name": "send", "type": "bool", "value": "false",
			"label": tr("Send it to all contacts right after the approval", "Gleich nach der Freigabe an alle Kontakte verschicken"),
			"help": tr("In your name and with your permissions at that time; you give a mandate for it, which you see in your profile.",
				"In Ihrem Namen und mit Ihren Rechten zu diesem Zeitpunkt; Sie geben dafür eine Vollmacht, die Sie im Profil sehen.")})
		if len(page.Outdated) > 0 {
			langs := strings.Join(page.Outdated, ", ")
			fields = append(fields, node{"name": "include_outdated", "type": "bool", "value": "false",
				"label": tr("The translations "+langs+" are older than the original. Send them as they are.",
					"Die Übersetzungen "+langs+" sind älter als das Original. Sie so verschicken, wie sie sind.")})
		}
	}
	if len(fields) == 0 {
		return append(part, node{"kind": "button", "label": tr("Ask for the approval of "+subject, "Freigabe von "+subject+" anfragen"),
			"action": "pro.newsletter.issues.review", "params": p, "variant": "primary"})
	}
	return append(part, node{"kind": "form", "label": tr("Ask for the approval of "+subject, "Freigabe von "+subject+" anfragen"),
		"action": "pro.newsletter.issues.review", "params": p, "submit": tr("Ask for approval", "Freigabe anfragen"), "fields": fields})
}

// schedulePart shows the planned send of a draft and lets a person who
// may send plan it, change the moment or cancel it. The moment is chosen
// in the person's time zone (a datetime field) and shown in UTC as well.
func schedulePart(p node, subject string, page pageState, scheduled sql.NullTime, confirmedOutdated bool, revision int64, scheduleError string) []node {
	var part []node
	if scheduleError != "" {
		part = append(part, node{"kind": "notice", "tone": "error",
			"text": tr("The planned send of "+subject+" did not go out: "+scheduleError, "Das geplante Verschicken von "+subject+" ist nicht erfolgt: "+scheduleError)})
	}
	value := ""
	if scheduled.Valid {
		value = scheduled.Time.UTC().Format(time.RFC3339)
		when := scheduled.Time.UTC().Format("2006-01-02 15:04") + " UTC"
		part = append(part, node{"kind": "notice", "tone": "info",
			"text": tr(subject+" will be sent on "+when+", with the permissions of the person who planned it.",
				subject+" wird am "+when+" verschickt, mit den Rechten der Person, die es geplant hat.")})
		if revision != 0 && page.Revision != 0 && page.Revision != revision {
			part = append(part, node{"kind": "notice", "tone": "warning",
				"text": tr("The page changed after the send was planned. The version at the moment of the send goes out.",
					"Die Seite wurde nach dem Planen geändert. Es geht die Fassung zum Zeitpunkt des Verschickens hinaus.")})
		}
		part = append(part, node{"kind": "button", "label": tr("Cancel the planned send of "+subject, "Geplantes Verschicken von "+subject+" aufheben"),
			"action": "pro.newsletter.issues.unschedule", "params": p, "variant": "secondary"})
	}
	fields := []node{{"name": "at", "label": tr("Send on", "Verschicken am"), "type": "datetime", "value": value, "required": true,
		"help": tr("At this moment the issue goes to all contacts.", "Zu diesem Zeitpunkt geht die Ausgabe an alle Kontakte.")}}
	if len(page.Outdated) > 0 {
		langs := strings.Join(page.Outdated, ", ")
		on := "false"
		if confirmedOutdated {
			on = "true"
		}
		fields = append(fields, node{"name": "include_outdated", "type": "bool", "value": on,
			"label": tr("The translations "+langs+" are older than the original. Send them as they are.",
				"Die Übersetzungen "+langs+" sind älter als das Original. Sie so verschicken, wie sie sind."),
			"help": tr("Without this, update the translations first.", "Sonst aktualisieren Sie zuerst die Übersetzungen.")})
	}
	label := tr("Send "+subject+" later", subject+" später verschicken")
	if scheduled.Valid {
		label = tr("Change the moment to send "+subject, "Zeitpunkt für "+subject+" ändern")
	}
	return append(part, node{"kind": "form", "label": label, "action": "pro.newsletter.issues.schedule", "params": p,
		"submit": tr("Plan the send", "Verschicken planen"), "fields": fields})
}

// newIssueForm is the form "New issue": a page of the newsletter,
// optionally starting with a template, or for a newsletter of plain text
// a subject and a text.
func newIssueForm(id string, textOnly bool, templates []templateEntry) node {
	if textOnly {
		return node{"kind": "form", "label": tr("New issue", "Neue Ausgabe"),
			"action": "pro.newsletter.issues.add", "params": node{"newsletter": id}, "submit": tr("Save as draft", "Als Entwurf speichern"),
			"fields": []node{
				{"name": "subject", "label": tr("Subject", "Betreff"), "type": "text", "required": true},
				{"name": "body", "label": tr("Text (Markdown)", "Text (Markdown)"), "type": "textarea", "required": true, "help": placeholderHelp}}}
	}
	fields := []node{{"name": "title", "label": tr("Subject (the title of the page)", "Betreff (der Titel der Seite)"), "type": "text", "required": true,
		"help": tr("The issue is a page in the category of the newsletter. You write and design it there with the editor.",
			"Die Ausgabe ist eine Seite in der Kategorie des Newsletters. Dort schreiben und gestalten Sie sie mit dem Editor.")}}
	if len(templates) > 0 {
		options := []node{{"value": "", "label": tr("An empty page", "Eine leere Seite")}}
		for _, t := range templates {
			options = append(options, node{"value": strconv.FormatInt(t.Element, 10), "label": t.Title})
		}
		fields = append(fields, node{"name": "template", "label": tr("Start with the template", "Mit der Vorlage beginnen"), "type": "select", "options": options})
	}
	return node{"kind": "form", "label": tr("New issue", "Neue Ausgabe"),
		"action": "pro.newsletter.issues.page", "params": node{"newsletter": id}, "submit": tr("Create the issue", "Ausgabe anlegen"), "fields": fields}
}

// placeholderHelp explains the placeholders of an issue.
var placeholderHelp = tr("{{person.display_name}} is the name of each contact, {{person.email}} their address.",
	"{{person.display_name}} ist der Name jedes Kontakts, {{person.email}} seine Adresse.")

// problemsPart shows the findings of the checks before sending.
func problemsPart(found []problem) node {
	what := map[string][2]string{
		"placeholder":      {"Unknown placeholder, it arrives as typed: ", "Unbekannter Platzhalter, er kommt so an, wie er geschrieben ist: "},
		"link-text":        {"Link without a text: ", "Link ohne Text: "},
		"link-scheme":      {"Link that is not a web link: ", "Link, der kein Weblink ist: "},
		"link-http":        {"Link without https (not encrypted): ", "Link ohne https (nicht verschlüsselt): "},
		"image":            {"Image: an e-mail as text shows only its address: ", "Bild: Eine E-Mail als Text zeigt nur seine Adresse: "},
		"no-html":          {"HTML in e-mails is not allowed for this plugin (its settings in the administration). The e-mail goes out as text only.", "HTML in E-Mails ist für dieses Plugin nicht erlaubt (seine Einstellungen in der Administration). Die E-Mail geht nur als Text hinaus."},
		"page-image":       {"The page has images. Without HTML in e-mails the e-mail does not show them.", "Die Seite hat Bilder. Ohne HTML in E-Mails zeigt die E-Mail sie nicht."},
		"picture-left-out": {"This picture cannot go with the e-mail (not from the media library of the wiki, not visible to you, not a picture mail programs show, or beyond the size): ", "Dieses Bild kann nicht mit der E-Mail gehen (nicht aus der Medienbibliothek des Wikis, für Sie nicht sichtbar, kein Bild, das Mail-Programme zeigen, oder zu groß): "},
		"outdated":         {"This translation is older than the original. It goes out only when you confirm it when sending: ", "Diese Übersetzung ist älter als das Original. Sie geht nur hinaus, wenn Sie es beim Verschicken bestätigen: "},
		"interactive":      {"The page has blocks that work only on the page (for example tabs, sliders or forms). The e-mail shows them without their function.", "Die Seite hat Blöcke, die nur auf der Seite funktionieren (zum Beispiel Reiter, Schieberegler oder Formulare). Die E-Mail zeigt sie ohne ihre Funktion."},
	}
	items := make([]any, 0, len(found))
	for _, f := range found {
		label := what[f.Kind]
		items = append(items, tr(label[0]+f.Text, label[1]+f.Text))
	}
	return node{"kind": "section", "title": tr("Check before sending", "Prüfung vor dem Verschicken"), "children": []node{
		{"kind": "notice", "tone": "warning", "text": tr(fmt.Sprintf("Look at %d things before sending.", len(found)), fmt.Sprintf("Sehen Sie sich vor dem Verschicken %d Dinge an.", len(found)))},
		{"kind": "list", "items": items}}}
}

// settingsPart: the number of the newsletter (for its sign-up block) and
// the form of its settings (footer, name fallback, welcome e-mail), for
// who manages it.
// digestPart shows the issues from the content of the wiki (digest.go):
// what is set up, in whose name until when, why it stopped, and the form
// to set it up or renew it and the button to stop it.
func digestPart(nl int64, d digestState) node {
	id := strconv.FormatInt(nl, 10)
	children := []node{{"kind": "text", "text": tr(
		"Every few days a draft issue lists the new pages of a category of the wiki, as the person who sets it up may see them. It never goes out by itself.",
		"Alle paar Tage listet eine Entwurfs-Ausgabe die neuen Seiten einer Kategorie des Wikis, so wie die Person, die das einrichtet, sie sehen darf. Sie geht nie von selbst hinaus.")}}
	if d.Error != "" {
		children = append(children, node{"kind": "notice", "tone": "error", "text": tr("The issues from the wiki stopped: "+d.Error, "Die Ausgaben aus dem Wiki sind angehalten: "+d.Error)})
	} else if d.Category != 0 {
		until := strings.Replace(strings.TrimSuffix(d.Until, "Z"), "T", " ", 1) + " UTC"
		children = append(children, node{"kind": "notice", "tone": "info", "text": tr(
			"Set up for category "+strconv.FormatInt(d.Category, 10)+", every "+strconv.Itoa(d.Days)+" days, in the name of the person who set it up, until "+until+". Setting it up again renews it.",
			"Eingerichtet für Kategorie "+strconv.FormatInt(d.Category, 10)+", alle "+strconv.Itoa(d.Days)+" Tage, im Namen der Person, die es eingerichtet hat, bis "+until+". Erneutes Einrichten verlängert es.")})
	}
	category := ""
	if d.Category != 0 {
		category = strconv.FormatInt(d.Category, 10)
	}
	children = append(children, node{"kind": "form", "label": tr("Set up issues from the wiki", "Ausgaben aus dem Wiki einrichten"),
		"action": "pro.newsletter.digest.set", "params": node{"newsletter": id}, "submit": tr("Set up", "Einrichten"), "fields": []node{
			{"name": "category", "label": tr("Number of the category", "Nummer der Kategorie"), "type": "number", "value": category, "required": true,
				"help": tr("It is in the address of the category. You give a mandate for it, which you see in your profile.", "Sie steht in der Adresse der Kategorie. Sie geben dafür eine Vollmacht, die Sie im Profil sehen.")},
			{"name": "days", "label": tr("Every … days", "Alle … Tage"), "type": "number", "value": strconv.Itoa(d.Days), "required": true},
			{"name": "recursive", "label": tr("With the subcategories", "Mit den Unterkategorien"), "type": "bool", "value": strconv.FormatBool(d.Recursive)}}})
	if d.Category != 0 && d.Error == "" {
		children = append(children, node{"kind": "button", "label": tr("Make the issue now", "Ausgabe jetzt anlegen"),
			"action": "pro.newsletter.digest.run", "params": node{"newsletter": id}, "variant": "secondary"})
	}
	if d.Category != 0 {
		children = append(children, node{"kind": "button", "label": tr("Stop the issues from the wiki", "Ausgaben aus dem Wiki beenden"),
			"action": "pro.newsletter.digest.stop", "params": node{"newsletter": id}, "variant": "secondary"})
	}
	return node{"kind": "section", "title": tr("Issues from the wiki", "Ausgaben aus dem Wiki"), "children": children}
}

func settingsPart(ctx context.Context, db *sql.DB, st string, nl int64) (node, error) {
	cur, err := readSettings(ctx, db, st, nl)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "database")
	}
	id := strconv.FormatInt(nl, 10)
	return node{"kind": "section", "title": tr("Settings", "Einstellungen"), "children": []node{
		{"kind": "text", "text": tr("Number of this newsletter, for the block \"Newsletter sign-up\": "+id,
			"Nummer dieses Newsletters, für den Baustein „Newsletter-Anmeldung“: "+id)},
		{"kind": "form", "label": tr("Settings of the e-mails", "Einstellungen der E-Mails"), "action": "pro.newsletter.settings.put",
			"params": node{"newsletter": id}, "submit": tr("Save", "Speichern"), "fields": []node{
				{"name": "footer", "label": tr("Footer, for example the imprint", "Fußzeile, zum Beispiel das Impressum"), "type": "textarea", "value": cur.Footer,
					"help": tr("It ends every issue and every e-mail of a sign-up.", "Sie beendet jede Ausgabe und jede E-Mail einer Anmeldung.")},
				{"name": "name_fallback", "label": tr("Name for contacts without one", "Name für Kontakte ohne Namen"), "type": "text", "value": cur.NameFallback,
					"help": tr("Stands for {{person.display_name}}, for example \"reader\". Empty: {{person.display_name}} stays empty.", "Steht für {{person.display_name}}, zum Beispiel „Leserin und Leser“. Leer: {{person.display_name}} bleibt leer.")},
				{"name": "welcome_subject", "label": tr("Subject of the welcome e-mail", "Betreff der Willkommens-E-Mail"), "type": "text", "value": cur.WelcomeSubject},
				{"name": "welcome_body", "label": tr("Text of the welcome e-mail", "Text der Willkommens-E-Mail"), "type": "textarea", "value": cur.WelcomeBody,
					"help": tr("Goes to each contact who confirms the sign-up. Leave subject and text empty for none.",
						"Geht an jeden Kontakt, der die Anmeldung bestätigt. Betreff und Text leer lassen für keine.")},
				{"name": "text_only", "label": tr("Only text: issues are a subject and a text, not pages", "Nur Text: Ausgaben sind Betreff und Text, keine Seiten"), "type": "bool", "value": strconv.FormatBool(cur.TextOnly),
					"help": tr("\"New issue\" then makes a plain text issue; otherwise a page you design with the editor.",
						"„Neue Ausgabe“ legt dann eine Ausgabe als reinen Text an, sonst eine Seite, die Sie mit dem Editor gestalten.")},
				{"name": "web_link", "label": tr("Start each issue page with a link to the page", "Jede Ausgabe-Seite mit einem Link zur Seite beginnen"), "type": "bool", "value": strconv.FormatBool(cur.WebLink),
					"help": tr("Only useful if the recipients may view the page, for example in a public category. The link leads to the version in the language of the e-mail.",
						"Nur sinnvoll, wenn die Empfänger die Seite sehen dürfen, zum Beispiel in einer öffentlichen Kategorie. Der Link führt zur Fassung in der Sprache der E-Mail.")},
				{"name": "approval_workflow", "label": tr("Workflow that approves issues before they are sent", "Workflow, der Ausgaben vor dem Verschicken freigibt"), "type": "number",
					"value": strconv.FormatInt(cur.ApprovalWorkflow, 10), "required": true,
					"help": tr("The number of the workflow page (it is in the address of the page); 0: issues need no approval. The workflow starts with the trigger \"A newsletter issue is to be approved\" and decides with the step \"Approve or reject the newsletter issue\".",
						"Die Nummer der Workflow-Seite (sie steht in der Adresse der Seite); 0: Ausgaben brauchen keine Freigabe. Der Workflow beginnt mit dem Auslöser „Eine Newsletter-Ausgabe soll freigegeben werden“ und entscheidet mit dem Schritt „Die Newsletter-Ausgabe freigeben oder ablehnen“.")},
				{"name": "preferences_page", "label": tr("Page of one's subscriptions", "Seite der eigenen Abos"), "type": "number",
					"value": strconv.FormatInt(cur.PreferencesPage, 10), "required": true,
					"help": tr("The number of a page with the block \"My newsletter subscriptions\" that guests may see; each issue then ends with a link to it. 0: no link.",
						"Die Nummer einer Seite mit dem Baustein „Meine Newsletter-Abos“, die Gäste sehen dürfen; jede Ausgabe endet dann mit einem Link darauf. 0: kein Link.")}}},
	}}, nil
}

// audiencePart: the people, groups and roles of the wiki the newsletter goes to,
// each with a button to remove it, and the form to add one.
func audiencePart(nl int64, list []audienceEntry) node {
	id := strconv.FormatInt(nl, 10)
	children := []node{{"kind": "text", "tone": "muted", "text": tr(
		"When an issue is sent, the addresses of these people, of the members of these groups and of the people with these roles become contacts, as you may see them; who left the newsletter stays out.",
		"Beim Verschicken einer Ausgabe werden die Adressen dieser Personen, der Mitglieder dieser Gruppen und der Personen mit diesen Rollen Kontakte, so wie Sie sie sehen dürfen; wer sich abgemeldet hat, bleibt draußen.")}}
	for _, e := range list {
		kind := tr("person", "Person")
		switch e.Kind {
		case "group":
			kind = tr("group", "Gruppe")
		case "role":
			kind = tr("role", "Rolle")
		}
		children = append(children, node{"kind": "button", "variant": "danger", "action": "pro.newsletter.audience.remove",
			"label":  tr("Remove the "+kind["en"]+" "+e.Label, kind["de"]+" "+e.Label+" entfernen"),
			"params": node{"newsletter": id, "kind": e.Kind, "ref": strconv.FormatInt(e.ID, 10)}})
	}
	children = append(children, node{"kind": "form", "label": tr("Add a person, group or role of the wiki", "Eine Person, Gruppe oder Rolle des Wikis hinzufügen"),
		"action": "pro.newsletter.audience.add", "params": node{"newsletter": id}, "submit": tr("Add", "Hinzufügen"),
		"fields": []node{
			{"name": "kind", "label": tr("Kind", "Art"), "type": "select", "required": true, "value": "group", "options": []node{
				{"value": "group", "label": tr("Group (by its name)", "Gruppe (über ihren Namen)")},
				{"value": "role", "label": tr("Role (by its name)", "Rolle (über ihren Namen)")},
				{"value": "person", "label": tr("Person (by e-mail address or user name)", "Person (über E-Mail-Adresse oder Benutzernamen)")}}},
			{"name": "name", "label": tr("Name", "Name"), "type": "text", "required": true}}})
	return node{"kind": "section", "title": tr(fmt.Sprintf("People, groups and roles of the wiki (%d)", len(list)), fmt.Sprintf("Personen, Gruppen und Rollen des Wikis (%d)", len(list))), "children": children}
}

// testButtons are the buttons of a draft for a test to oneself and to
// people of the wiki, and to delete it.
func testButtons(p node, subject string) []node {
	return []node{
		{"kind": "button", "label": tr("Send a test to me", "Einen Test an mich schicken"), "action": "pro.newsletter.issues.test", "params": p, "variant": "secondary"},
		{"kind": "form", "label": tr("Send a test to people of the wiki", "Einen Test an Personen des Wikis schicken"),
			"action": "pro.newsletter.issues.test_people", "params": p, "submit": tr("Send the test", "Test schicken"), "fields": []node{
				{"name": "people", "label": tr("E-mail addresses or user names (up to 10, separated by commas)", "E-Mail-Adressen oder Benutzernamen (bis zu 10, durch Kommas getrennt)"),
					"type": "text", "required": true}}},
		{"kind": "button", "label": tr("Delete the draft "+subject, "Den Entwurf "+subject+" löschen"), "action": "pro.newsletter.issues.remove", "params": p, "variant": "danger"}}
}

// templatesPart: the templates of the newsletter, each with a link to edit
// its page, a form for a new issue that starts with it and a button to
// take it off; the form for a new template.
func templatesPart(nl int64, list []templateEntry, textOnly bool) node {
	id := strconv.FormatInt(nl, 10)
	children := []node{}
	if textOnly {
		children = append(children, node{"kind": "text", "tone": "muted", "text": tr(
			"The issues of this newsletter are plain text (setting \"Only text\"); templates are for issues as pages.",
			"Die Ausgaben dieses Newsletters sind reiner Text (Einstellung „Nur Text“); Vorlagen gelten für Ausgaben als Seite.")})
	}
	for _, t := range list {
		el := strconv.FormatInt(t.Element, 10)
		part := []node{{"kind": "link", "text": tr("Edit the template "+t.Title, "Die Vorlage "+t.Title+" bearbeiten"), "href": "/e/" + el + "/edit"}}
		if !textOnly {
			part = append(part, node{"kind": "form", "label": tr("New issue from the template "+t.Title, "Neue Ausgabe aus der Vorlage "+t.Title),
				"action": "pro.newsletter.issues.page", "params": node{"newsletter": id, "template": t.Element}, "submit": tr("Create the issue", "Ausgabe anlegen"),
				"fields": []node{{"name": "title", "label": tr("Subject (the title of the page)", "Betreff (der Titel der Seite)"), "type": "text", "required": true}}})
		}
		part = append(part, node{"kind": "button", "variant": "danger", "action": "pro.newsletter.templates.remove", "params": node{"newsletter": id, "template": el},
			"label": tr("Take the template "+t.Title+" off (its page stays)", "Die Vorlage "+t.Title+" entfernen (ihre Seite bleibt)")})
		children = append(children, node{"kind": "section", "title": tr("Template: "+t.Title, "Vorlage: "+t.Title), "children": part})
	}
	children = append(children, node{"kind": "form", "label": tr("New template", "Neue Vorlage"),
		"action": "pro.newsletter.templates.add", "params": node{"newsletter": id}, "submit": tr("Create the template", "Vorlage anlegen"),
		"fields": []node{{"name": "title", "label": tr("Title", "Titel"), "type": "text", "required": true,
			"help": tr("The template is a page in the category of the newsletter. New issues can start with its content.",
				"Die Vorlage ist eine Seite in der Kategorie des Newsletters. Neue Ausgaben können mit ihrem Inhalt beginnen.")}}})
	children = append(children, node{"kind": "form", "label": tr("New template from an e-mail", "Neue Vorlage aus einer E-Mail"),
		"action": "pro.newsletter.templates.import", "params": node{"newsletter": id}, "submit": tr("Import", "Importieren"),
		"fields": []node{{"name": "file", "label": tr("E-mail (.eml or .msg)", "E-Mail (.eml oder .msg)"), "type": "file", "required": true,
			"accept": []string{".eml", ".msg"},
			"help": tr("The subject becomes the title, the text the content. Attachments and pictures in the e-mail are left out.",
				"Der Betreff wird der Titel, der Text der Inhalt. Anhänge und Bilder der E-Mail werden ausgelassen.")}}})
	return node{"kind": "section", "title": tr(fmt.Sprintf("Templates (%d)", len(list)), fmt.Sprintf("Vorlagen (%d)", len(list))), "children": children}
}
