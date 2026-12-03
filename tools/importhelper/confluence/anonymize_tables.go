package confluence

import (
	"archive/zip"
	"bufio"
	"compress/gzip"
	"encoding/csv"
	"io"
	"regexp"
	"strings"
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
		principal_id sourceuser creatoraaid lastmodifieraaid`)
	groupColumns     = setOf(`permgroupname groupname group_name lower_group_name`)
	emailColumns     = setOf(`email_address lower_email_address`)
	nameColumns      = setOf(`display_name first_name last_name templatename`)
	lowNameColumns   = setOf(`lower_display_name lower_first_name lower_last_name`)
	titleColumns     = setOf(`title spacename destpagetitle`)
	lowTitleColumns  = setOf(`lowertitle lowerdestpagetitle`)
	spaceKeyColumns  = setOf(`spacekey originspacekey destspacekey draftspacekey spacealias`)
	lowSpaceColumns  = setOf(`lowerspacekey lowerdestspacekey lowerspacealias`)
	tokenColumns     = setOf(`ownertype principal_type spacerole_type permalluserssubject cont_perm_type permission_id navigationtype key_type`)
	keptIntColumns   = setOf(`version hibernateversion child_position position draftpageversion`)
	mimeColumns      = setOf(`stringval mediatype`)
	pluginKeyColumns = setOf(`translation_tag`)
)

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
	switch {
	case enumColumns[column], tokenColumns[column]:
		if keepShape[kInt].MatchString(v) { // some enumerations are numbers
			return p.value(kInt, v)
		}
		return p.value(kToken, v)
	case keyColumns[column], pluginKeyColumns[column]:
		out := p.value(kPluginKey, v)
		if out == v && column != "propertyname" && column != "translation_tag" {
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
