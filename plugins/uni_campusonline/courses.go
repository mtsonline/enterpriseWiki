package uni_campusonline

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
)

// TypeID is the element type "Courses".
const TypeID = "uni.campusonline.courses"

// pageSize is the size of one page asked from the Course API (its default).
const pageSize = 100

var (
	reUID      = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	reSemester = regexp.MustCompile(`^[A-Za-z0-9_-]{1,16}$`)
)

// Config is the body of an element "Courses": which courses it lists.
type Config struct {
	OrganisationUIDs []string `json:"organisation_uids"` // 1–20 organisations
	SemesterKey      string   `json:"semester_key"`      // e.g. 2026W
	Title            string   `json:"title"`             // part of the title (optional)
	TypeKeys         []string `json:"type_keys"`         // types of course (optional)
}

// check validates the filters: everything the wiki sends to CAMPUSonline.
func (c *Config) check() error {
	c.Title = strings.TrimSpace(c.Title)
	c.SemesterKey = strings.TrimSpace(c.SemesterKey)
	if len(c.OrganisationUIDs) == 0 || len(c.OrganisationUIDs) > 20 {
		return apperr.BadRequest("choose 1 to 20 organisations of CAMPUSonline")
	}
	if !reSemester.MatchString(c.SemesterKey) {
		return apperr.BadRequest("enter the semester key of CAMPUSonline (for example 2026W)")
	}
	if utf8.RuneCountInString(c.Title) > 100 || strings.ContainsAny(c.Title, "\r\n\x00") {
		return apperr.BadRequest("the title filter is too long (at most 100 characters)")
	}
	if len(c.TypeKeys) > 20 {
		return apperr.BadRequest("at most 20 types of course")
	}
	for _, list := range [][]string{c.OrganisationUIDs, c.TypeKeys} {
		for i, v := range list {
			list[i] = strings.TrimSpace(v)
			if !reUID.MatchString(list[i]) {
				return apperr.BadRequest("invalid key or UID of CAMPUSonline: %q", v)
			}
		}
	}
	if c.TypeKeys == nil {
		c.TypeKeys = []string{}
	}
	return nil
}

func decode(raw []byte) (*Config, error) {
	c := &Config{}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, apperr.BadRequest("invalid settings of the courses: %v", err)
	}
	if err := c.check(); err != nil {
		return nil, err
	}
	return c, nil
}

// Type implements content.ElementType.
type Type struct{ p *Plugin }

// TypeID implements content.ElementType.
func (Type) TypeID() string { return TypeID }

// Labels implements content.ElementType.
func (Type) Labels() map[string]string {
	return map[string]string{"en": "Courses (CAMPUSonline)", "de": "Lehrveranstaltungen (CAMPUSonline)"}
}

// EmptyBody implements content.ElementType (completed in the editor).
func (Type) EmptyBody() json.RawMessage {
	return json.RawMessage(`{"organisation_uids":[],"semester_key":"","title":"","type_keys":[]}`)
}

// Normalize implements content.ElementType.
func (Type) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	c, err := decode(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(c)
}

// Text implements content.ElementType (nothing of the list is searchable:
// it lives in CAMPUSonline).
func (Type) Text(json.RawMessage) string { return "" }

// Render implements content.ElementType: a place for the widget, which
// loads the list through the API (a slow CAMPUSonline never holds up the
// page); without JavaScript a note.
func (Type) Render(_ context.Context, rc content.RenderContext, _ json.RawMessage) (string, error) {
	note := map[string]string{"en": "The courses are loaded from CAMPUSonline.", "de": "Die Lehrveranstaltungen werden aus CAMPUSonline geladen."}
	n, ok := note[rc.Lang]
	if !ok {
		n = note["en"]
	}
	return fmt.Sprintf(`<div class="ewco" data-ew-widget="uni.campusonline.courses" data-element="%d"><p class="ewco-loading">%s</p></div>`,
		rc.ElementID, html.EscapeString(n)), nil
}

// Listed is a course as the list of an element shows it.
type Listed struct {
	UID      string  `json:"uid"`
	Code     string  `json:"code"`
	Title    string  `json:"title"`
	Type     string  `json:"type"`
	Hours    float64 `json:"semester_hours"`
	Credits  *string `json:"credits,omitempty"`
	Language string  `json:"language,omitempty"`
}

// List is the answer for the list of an element.
type List struct {
	Courses   []Listed `json:"courses"`
	Truncated bool     `json:"truncated"` // more courses than the limit
	Semester  string   `json:"semester"`
}

func (p *Plugin) ttl(host *coreplugin.Host) time.Duration {
	return time.Duration(host.Limit(id+".cache_seconds")) * time.Second
}

// courses reads the courses of c (all pages up to the limit max).
func (p *Plugin) courses(ctx context.Context, host *coreplugin.Host, cl *client, c *Config, max int) ([]Course, bool, error) {
	q := url.Values{"semester_key": {c.SemesterKey}, "organisation_uids": c.OrganisationUIDs, "limit": {fmt.Sprint(pageSize)}}
	if c.Title != "" {
		q.Set("title", c.Title)
	}
	if len(c.TypeKeys) > 0 {
		q["type_keys"] = c.TypeKeys
	}
	var out []Course
	for pages := 0; pages <= max/pageSize; pages++ {
		var page struct {
			Items      []Course `json:"items"`
			NextCursor string   `json:"nextCursor"`
		}
		if err := cl.get(ctx, "/courses", q, p.ttl(host), &page); err != nil {
			return nil, false, err
		}
		out = append(out, page.Items...)
		if len(out) >= max {
			return out[:max], len(out) > max || page.NextCursor != "", nil
		}
		if page.NextCursor == "" {
			return out, false, nil
		}
		q.Set("cursor", page.NextCursor)
	}
	return out, true, nil
}

// typeNames returns the names of the types of course in lang.
func (p *Plugin) typeNames(ctx context.Context, host *coreplugin.Host, cl *client, lang string) map[string]string {
	var list struct {
		Items []CourseType `json:"items"`
	}
	out := map[string]string{}
	// without the names the keys are shown: no reason to fail the list
	if cl.get(ctx, "/course-types", nil, p.ttl(host), &list) != nil {
		return out
	}
	for _, t := range list.Items {
		if n := t.Name.In(lang); n != "" {
			out[t.Key] = n
		}
	}
	return out
}

// listOf builds the list of element c for a reader in lang.
func (p *Plugin) listOf(ctx context.Context, host *coreplugin.Host, cl *client, c *Config, lang string) (*List, error) {
	found, more, err := p.courses(ctx, host, cl, c, int(host.Limit(id+".max_courses")))
	if err != nil {
		return nil, err
	}
	names := p.typeNames(ctx, host, cl, lang)
	out := &List{Courses: []Listed{}, Truncated: more, Semester: c.SemesterKey}
	for i := range found {
		x := &found[i]
		if !reUID.MatchString(x.UID) {
			continue // never passed on as a link
		}
		l := Listed{UID: x.UID, Code: x.Code(), Title: x.Title.In(lang), Type: x.CourseTypeKey, Hours: x.SemesterHours, Language: x.MainLanguage}
		if n := names[x.CourseTypeKey]; n != "" {
			l.Type = n
		}
		if x.Credits != nil {
			s := fmtNumber(*x.Credits)
			l.Credits = &s
		}
		out.Courses = append(out.Courses, l)
	}
	return out, nil
}

// Section is a part of the description of a course (sanitized HTML).
type Section struct {
	Key  string `json:"key"`
	HTML string `json:"html"`
}

// Details are the details of a course.
type Details struct {
	Course    Listed    `json:"course"`
	Sections  []Section `json:"sections"`
	Lecturers []string  `json:"lecturers"`
}

// details returns the details of course uid, only if it is in list.
func (p *Plugin) details(ctx context.Context, host *coreplugin.Host, cl *client, list *List, uid, lang string) (*Details, error) {
	var course *Listed
	for i := range list.Courses {
		if list.Courses[i].UID == uid {
			course = &list.Courses[i]
		}
	}
	if course == nil {
		// only courses of the list: the wiki is no open door to CAMPUSonline
		return nil, apperr.NotFound("course in this list")
	}
	var desc Description
	if err := cl.get(ctx, "/courses/"+url.PathEscape(uid)+"/description", nil, p.ttl(host), &desc); err != nil && !isNotFound(err) {
		return nil, err
	}
	out := &Details{Course: *course, Sections: []Section{}, Lecturers: []string{}}
	for _, s := range []struct {
		key  string
		text I18n
	}{{"content", desc.Content}, {"objective", desc.Objective}, {"previous_knowledge", desc.ExpectedPreviousKnowledge},
		{"assessment", desc.FormOfAssessment}, {"note", desc.Note}} {
		if src := s.text.In(lang); src != "" {
			// foreign HTML: sanitized like every page of the wiki
			out.Sections = append(out.Sections, Section{Key: s.key, HTML: core_html.ToHTML(&core_html.Body{Format: "html", Source: src})})
		}
	}
	var lects struct {
		Items []Lecturer `json:"items"`
	}
	q := url.Values{"course_uid": {uid}, "expand": {"personClaims"}, "claim": {"CO_CLAIM_NAME", "CO_CLAIM_TITLE"}}
	if err := cl.get(ctx, "/lectureships", q, p.ttl(host), &lects); err != nil && !isNotFound(err) {
		return nil, err
	}
	sortLecturers(lects.Items)
	for i := range lects.Items {
		if n := lects.Items[i].Name(); n != "" {
			out.Lecturers = append(out.Lecturers, n)
		}
	}
	return out, nil
}

// sortLecturers orders the lecturers as CAMPUSonline does (by sort).
func sortLecturers(l []Lecturer) {
	slices.SortStableFunc(l, func(a, b Lecturer) int { return cmp.Compare(a.Sort, b.Sort) })
}

func isNotFound(err error) bool {
	e, ok := err.(*apperr.Error)
	return ok && e.Status == 404
}
