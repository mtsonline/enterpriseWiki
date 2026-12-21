package confluence

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/csv"
	"html"
	"io"
	"regexp"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/xmlscan"
)

// The anonymized copy of an export made of tables (the Cloud variant). The
// rule is the same as for the XML format: a value stays only when a rule
// names its column as structure; everything else is replaced. A replaced
// value keeps its shape (a number stays a number, a date a date), so that
// the copy gives the same report as the original.

// Columns of the tables by what they hold. Everything not listed is
// replaced by filler, a number by another number.
var (
	// ids and references: numbers stay, other notations (UUIDs) become a
	// pseudonym, the same for the same original
	idColumns = setOf(`contentid pageid spaceid parentid prevver permid labelid propertyid bodycontentid templateid
		notificationid parentcommentid parentccid draftpageid homepage spacedescid linkid relationid targetcontentid
		sourcecontentid bandanaid messageid externalgroupid`)
	// people: every notation of a person (key, account id) is replaced the
	// same way, so that references between tables still match
	userColumns = setOf(`user_key username lower_username aaid creator lastmodifier permusername owner ownerid
		principal_id sourceuser creatoraaid lastmodifieraaid organiser invitee_id assignee_user_key complete_user_key
		creator_user_key`)
	groupColumns     = setOf(`permgroupname groupname group_name lower_group_name`)
	emailColumns     = setOf(`email_address lower_email_address`)
	nameColumns      = setOf(`display_name first_name last_name templatename`)
	lowNameColumns   = setOf(`lower_display_name lower_first_name lower_last_name`)
	titleColumns     = setOf(`title spacename destpagetitle`)
	lowTitleColumns  = setOf(`lowertitle lowerdestpagetitle`)
	spaceKeyColumns  = setOf(`spacekey originspacekey destspacekey draftspacekey spacealias space_key`)
	lowSpaceColumns  = setOf(`lowerspacekey lowerdestspacekey lowerspacealias`)
	tokenColumns     = setOf(`ownertype principal_type spacerole_type permalluserssubject cont_perm_type permission_id navigationtype key_type`)
	keptIntColumns   = setOf(`version hibernateversion child_position position draftpageversion`)
	mimeColumns      = setOf(`stringval mediatype`)
	pluginKeyColumns = setOf(`translation_tag`)
)

// pluginColumns are columns of known plugin tables that are structure
// (table.column, lower case). The same column name in an unknown table
// can hold anything and is replaced.
var pluginColumns = map[string]kind{
	"ao_187ccc_sidebar_link.category": kToken, "ao_187ccc_sidebar_link.type": kToken, "ao_187ccc_sidebar_link.web_item_key": kPluginKey,
	"ao_950dc3_tc_subcals.store_key": kPluginKey, "ao_950dc3_tc_subcals.colour": kPluginKey, "ao_950dc3_tc_subcals.time_zone_id": kMime,
	"ao_950dc3_tc_subcals_props.key": kToken, "ao_950dc3_tc_subcals_priv_usr.type": kToken, "ao_950dc3_tc_subcals_priv_grp.type": kToken,
}

// recurrenceRule is a rule for a series of events in the notation of
// iCalendar (FREQ=WEEKLY;BYDAY=MO). It names no person and no content.
var recurrenceRule = regexp.MustCompile(`^[A-Z0-9=;,:+-]{1,500}$`)

// pluginTimes are columns of the calendar tables that hold a time as a
// number of milliseconds.
var pluginTimes = setOf(`start end utc_start utc_end created last_modified exclusion recurrence_id_timestamp`)

// fixedMillis is the day every date becomes, as milliseconds.
const fixedMillis = "946684800000"

// tableDate is a date the way the tables write it: with a time zone and
// more or fewer digits of the second.
var tableDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}(:\d{2}(\.\d{1,9})?)?(Z|[+-]\d{2}(:?\d{2})?)?$`)

// isGzip reports whether a file of the zip is compressed with gzip.
func isGzip(zf *zip.File) bool {
	rc, err := zf.Open()
	if err != nil {
		return false
	}
	defer rc.Close()
	magic := make([]byte, 2)
	_, err = io.ReadFull(rc, magic)
	return err == nil && magic[0] == 0x1f && magic[1] == 0x8b
}

// table writes the anonymized rows of one table, compressed like the
// original.
func (a *anonymizer) table(name string, zf *zip.File, w io.Writer) error {
	var gz *gzip.Writer
	if isGzip(zf) {
		gz = gzip.NewWriter(w)
		w = gz
	}
	bw := bufio.NewWriterSize(w, 1<<16)
	cw := csv.NewWriter(bw)
	header := false
	var out []string
	_, err := a.e.readTable(name, func(columns []string, rec map[string]string) error {
		if !header {
			header = true
			if err := cw.Write(columns); err != nil {
				return err
			}
		}
		a.res.Objects++
		out = out[:0]
		for _, c := range columns {
			out = append(out, a.cell(name, strings.ToLower(c), rec[c], rec))
		}
		return cw.Write(out)
	})
	if err != nil {
		return err
	}
	if !header { // a table without rows keeps its column names
		if err := a.tableHeader(zf, bw); err != nil {
			return err
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return err
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	if gz != nil {
		return gz.Close()
	}
	return nil
}

// cell decides the new value of one cell. rec is its row.
func (a *anonymizer) cell(table, column, v string, rec map[string]string) string {
	if blank(v) {
		return v
	}
	p := a.p
	// bodies
	if table == "bodycontent" && column == "body" || table == "pagetemplates" && column == "content" {
		if bt := rec["bodytypeid"]; bt == "2" || bt == "" && looksLikeStorage(v) || table == "pagetemplates" && looksLikeStorage(v) {
			facts := newBodyFacts()
			if out, err := walkBody(v, p, facts); err == nil {
				for m, u := range facts.Macros {
					a.names["macro "+m] = true
					for pn := range u.Params {
						a.names["parameter "+m+"/"+pn] = true
					}
				}
				if out != v {
					p.remember(stateReplaced, v)
				}
				return out
			}
		}
		// any other body is replaced like every unknown value
	}
	// columns that are structure
	if k, ok := pluginColumns[strings.ToLower(table)+"."+column]; ok {
		return p.value(k, v)
	}
	if strings.EqualFold(table, tableEvents) && column == "recurrence_rule" && recurrenceRule.MatchString(v) {
		p.remember(stateAllowed, v)
		return v
	}
	if strings.HasPrefix(strings.ToLower(table), "ao_950dc3_tc_") && pluginTimes[column] && keepShape[kInt].MatchString(v) {
		if p.keepDates {
			return p.value(kInt, v)
		}
		return p.shaped(v, fixedMillis)
	}
	switch {
	case enumColumns[column], tokenColumns[column]:
		if keepShape[kInt].MatchString(v) { // some enumerations are numbers
			return p.value(kInt, v)
		}
		return p.value(kToken, v)
	case keyColumns[column], pluginKeyColumns[column]:
		out := p.value(kPluginKey, v)
		if out == v && column != "propertyname" && column != "translation_tag" { // #nosec G409 -- compares the replacement with the value it replaces to see whether it was replaced; no secret is checked
			a.names["plugin "+v] = true
		}
		return out
	case keptIntColumns[column]:
		return p.value(kInt, v)
	case column == "id" || strings.HasSuffix(column, "_id") || idColumns[column]:
		if keepShape[kInt].MatchString(v) {
			return p.value(kInt, v)
		}
		return p.value(kUserKey, v)
	case column == "stringval" && rec["propertyname"] == "FILESTORE_ID":
		// the name of the file of an attachment: replaced like the name of
		// the file in the zip, so that both still match
		return p.value(kFile, v)
	case mimeColumns[column] && keepShape[kMime].MatchString(v):
		return p.value(kMime, v)
	}
	// everything else is replaced; the shape stays
	switch {
	case v == "t" || v == "f" || keepShape[kBool].MatchString(v):
		p.remember(stateAllowed, v)
		return v
	case keepShape[kNumber].MatchString(v):
		return p.shaped(v, p.digits(v))
	case tableDate.MatchString(v):
		if p.keepDates {
			p.remember(stateAllowed, v)
			return v
		}
		return p.shaped(v, fixedDate(v))
	}
	attachment := strings.EqualFold(rec["contenttype"], "ATTACHMENT")
	switch {
	case userColumns[column]:
		return p.value(kUserKey, v)
	case groupColumns[column]:
		return p.value(kGroup, v)
	case emailColumns[column]:
		return p.value(kEmail, v)
	case nameColumns[column]:
		return p.value(kName, v)
	case lowNameColumns[column]:
		return p.value(kLowerName, v)
	case titleColumns[column] && attachment:
		return p.value(kFile, v)
	case lowTitleColumns[column] && attachment:
		return p.value(kLowerFile, v)
	case titleColumns[column]:
		return p.value(kTitle, v)
	case lowTitleColumns[column]:
		return p.value(kLowerTitle, v)
	case spaceKeyColumns[column]:
		return p.value(kSpaceKey, v)
	case lowSpaceColumns[column]:
		return p.value(kLowerSpaceKey, v)
	case table == "label" && column == "name":
		if favouriteLabel(v, rec["namespace"]) {
			return p.value(kToken, v)
		}
		return p.value(kLabel, v)
	}
	return p.value(kFiller, v)
}

// shaped remembers a replacement that was not made by value.
func (p *pseudonymizer) shaped(v, out string) string {
	if out != v {
		p.remember(stateReplaced, v)
	}
	p.remember(stateAllowed, out)
	return out
}

// digits replaces every digit of a number by another one, the same for the
// same original. Signs and the decimal point stay.
func (p *pseudonymizer) digits(v string) string {
	h := p.hex("digits", v, 64)
	out := []byte(v)
	j, first := 0, true
	for i, c := range out {
		if c < '0' || c > '9' {
			continue
		}
		d := h[j%len(h)]
		j++
		if d >= 'a' {
			d = '0' + (d-'a'+10)%10
		}
		if first && d == '0' {
			d = '1' // no leading zero
		}
		first = false
		out[i] = d
	}
	return string(out)
}

// checkTables is the part of the final check for the tables: every cell
// of every table, also inside bodies.
func (e *Export) checkTables(check func(v string) error) error {
	for name := range e.tables {
		if _, err := e.readTable(name, func(columns []string, rec map[string]string) error {
			for _, c := range columns {
				if err := check(rec[c]); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// pluginData writes the anonymized backup of the plugin tables of an XML
// export: the structure stays (tables, columns, the type of every value),
// every value goes through the rules for cells of tables.
func (a *anonymizer) pluginData(w io.Writer) error {
	bw := bufio.NewWriterSize(w, 1<<16)
	other := func(tok xmlscan.Token) error {
		switch tok.Kind {
		case xmlscan.StartTag:
			attrs := make([]xmlscan.Attr, 0, len(tok.Attrs))
			for _, at := range tok.Attrs {
				v := html.UnescapeString(at.Value)
				switch {
				case strings.HasPrefix(at.Name, "xmlns"): // the namespaces of the format
					a.p.remember(stateAllowed, v)
				case tok.Name == "meta" && at.Name == "value": // database and driver
					v = a.p.value(kPluginKey, v)
				default: // names of tables and columns, their types and sizes
					v = a.p.value(kSchemaName, v)
				}
				attrs = append(attrs, xmlscan.Attr{Name: at.Name, Value: xmlscan.Escape(v)})
			}
			_, err := bw.Write(xmlscan.StartTagBytes(tok.Name, attrs, tok.SelfClosing))
			return err
		case xmlscan.EndTag:
			_, err := bw.Write(tok.Raw)
			return err
		case xmlscan.Other:
			if bytes.HasPrefix(tok.Raw, []byte("<?xml ")) {
				_, err := bw.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
				return err
			}
			return nil
		}
		v := string(tok.Raw)
		if tok.Kind == xmlscan.CDATA {
			v = string(tok.Data)
		}
		_, err := bw.WriteString(xmlscan.Escape(a.p.value(kFiller, html.UnescapeString(v))))
		return err
	}
	rec := map[string]string{}
	row := func(table string, columns []string, cells []pluginCell) error {
		a.res.Objects++
		clear(rec)
		for i, c := range columns {
			if i < len(cells) && !cells[i].Null {
				rec[strings.ToLower(c)] = cells[i].Value
			}
		}
		var out strings.Builder
		out.WriteString("<row>")
		for i, cell := range cells {
			typ := cell.Type
			if !keepShape[kToken].MatchString(typ) {
				typ = "string"
			}
			if cell.Null {
				out.WriteString("<" + typ + ` xsi:nil="true"/>`)
				continue
			}
			column := ""
			if i < len(columns) {
				column = strings.ToLower(columns[i])
			}
			out.WriteString("<" + typ + ">" + xmlscan.Escape(a.cell(table, column, cell.Value, rec)) + "</" + typ + ">")
		}
		out.WriteString("</row>")
		_, err := bw.WriteString(out.String())
		return err
	}
	if _, err := a.e.readPluginData(other, nil, row); err != nil {
		return err
	}
	return bw.Flush()
}
