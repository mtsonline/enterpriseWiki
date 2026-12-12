package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeCampusOnline is a stand-in for the Course API of CAMPUSonline,
// built after its OpenAPI description (course API 6.x): the token address
// (client credentials), /courses with cursor pages, /course-types,
// /courses/{uid}/description and /lectureships with person claims.
type fakeCampusOnline struct {
	srv      *httptest.Server
	mu       sync.Mutex
	tokens   int
	queries  []string // the queries of /courses
	paths    []string // every path asked with a token
	pageSize int
}

const coClient, coSecret = "wiki-client", "secret-of-the-test-client"

func newFakeCampusOnline(t *testing.T) *fakeCampusOnline {
	f := &fakeCampusOnline{pageSize: 2}
	i18n := func(de, en string) map[string]any {
		return map[string]any{"value": map[string]string{"DE": de, "EN": en}}
	}
	courses := []map[string]any{
		{"uid": "C1", "title": i18n("Einführung in die Informatik", "Introduction to Computer Science"), "semesterKey": "2026W", "courseTypeKey": "VO",
			"courseClassificationKey": "X", "organisationUid": "ORG1", "semesterHours": 2, "credits": 3.0, "formattedCourseCode": "621.100", "mainLanguageOfInstruction": "DE"},
		{"uid": "C2", "title": i18n("Programmieren", "Programming"), "semesterKey": "2026W", "courseTypeKey": "UE",
			"courseClassificationKey": "X", "organisationUid": "ORG1", "semesterHours": 3, "credits": 4.5, "courseCode": "621101", "mainLanguageOfInstruction": "EN"},
		{"uid": "C3", "title": i18n("Datenbanken", "Databases"), "semesterKey": "2026W", "courseTypeKey": "VO",
			"courseClassificationKey": "X", "organisationUid": "ORG2", "semesterHours": 2, "formattedCourseCode": "621.200"},
		{"uid": "C9", "title": i18n("Altes Semester", "Old semester"), "semesterKey": "2025S", "courseTypeKey": "VO",
			"courseClassificationKey": "X", "organisationUid": "ORG1", "semesterHours": 2},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("grant_type") != "client_credentials" || r.PostForm.Get("client_id") != coClient || r.PostForm.Get("client_secret") != coSecret {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		f.tokens++
		n := f.tokens
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": fmt.Sprintf("tok-%d", n), "token_type": "Bearer", "expires_in": 300})
	})
	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer tok-") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			f.mu.Lock()
			f.paths = append(f.paths, r.URL.Path)
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			next(w, r)
		}
	}
	api := "/co/co-tm-core/course/api"
	mux.HandleFunc("GET "+api+"/courses", auth(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f.mu.Lock()
		f.queries = append(f.queries, q.Encode())
		f.mu.Unlock()
		var hits []map[string]any
		for _, c := range courses {
			if c["semesterKey"] == q.Get("semester_key") && slices.Contains(q["organisation_uids"], c["organisationUid"].(string)) &&
				(q.Get("title") == "" || strings.Contains(strings.ToLower(fmt.Sprint(c["title"])), strings.ToLower(q.Get("title")))) {
				hits = append(hits, c)
			}
		}
		start := 0
		if cur := q.Get("cursor"); cur != "" {
			_, _ = fmt.Sscanf(cur, "page-%d", &start)
		}
		end := min(start+f.pageSize, len(hits))
		page := map[string]any{"limit": f.pageSize, "items": hits[start:end]}
		if end < len(hits) {
			page["nextCursor"] = fmt.Sprintf("page-%d", end)
		}
		_ = json.NewEncoder(w).Encode(page)
	}))
	mux.HandleFunc("GET "+api+"/course-types", auth(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
			{"key": "VO", "name": i18n("Vorlesung", "Lecture"), "shortName": i18n("VO", "VO"), "active": true, "continuousAssessment": false},
			{"key": "UE", "name": i18n("Übung", "Exercise"), "shortName": i18n("UE", "UE"), "active": true, "continuousAssessment": true}}})
	}))
	mux.HandleFunc("GET "+api+"/courses/{uid}/description", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("uid") != "C1" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"uid": "C1",
			"content":   i18n(`<p>Grundlagen <script>alert(1)</script><b>der Informatik</b></p>`, `<p>Basics <img src=x onerror=alert(1)>of computing</p>`),
			"objective": i18n("Verstehen, wie Rechner arbeiten.", "Understand how computers work.")})
	}))
	mux.HandleFunc("GET "+api+"/lectureships", auth(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("expand") != "personClaims" || q.Get("course_uid") != "C1" {
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
			return
		}
		person := func(given, sur, pre string) map[string]any {
			// the API returns more of a person; the wiki reads only the name
			return map[string]any{"uid": "P-" + sur, "givenName": given, "surname": sur, "titlePrefix": pre, "dateOfBirth": "01.01.1970", "matriculationNumber": "00000001"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
			{"uid": "L2", "functionKey": "V", "personUid": "P-Bauer", "courseUid": "C1", "sort": 2, "personClaims": person("Bea", "Bauer", "")},
			{"uid": "L1", "functionKey": "V", "personUid": "P-Adam", "courseUid": "C1", "sort": 1, "personClaims": person("Anna", "Adam", "Dr.")}}})
	}))
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// TestCampusOnline: the element "Courses" lists the courses of its
// organisations and semester from CAMPUSonline (all cursor pages, types by
// name, the language of the reader), details only of listed courses with
// the description sanitized and only the names of lecturers; readers of
// the element see it, others not; answers are kept for a while.
func TestCampusOnline(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	f := newFakeCampusOnline(t)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Teaching"}}, &c, 201)
	var el elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "uni.campusonline.courses", "title": "Courses",
		"body": map[string]any{"organisation_uids": []string{"ORG1", "ORG2"}, "semester_key": "2026W"}}, &el, 201)
	// invalid filters never reach CAMPUSonline
	for _, body := range []map[string]any{
		{"organisation_uids": []string{}, "semester_key": "2026W"},
		{"organisation_uids": []string{"ORG1"}, "semester_key": ""},
		{"organisation_uids": []string{"ORG1&limit=99999"}, "semester_key": "2026W"},
		{"organisation_uids": []string{"ORG1"}, "semester_key": "2026W/../x"},
	} {
		if code := admin.do("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "uni.campusonline.courses", "title": "Bad", "body": body}, nil); code != 400 {
			t.Fatalf("invalid filters %v: %d", body, code)
		}
	}
	list := fmt.Sprintf("/api/v1/x/uni.campusonline/elements/%d/courses", el.ID)
	// not set up yet
	admin.must("GET", list, nil, nil, 409)
	admin.must("GET", "/api/v1/x/uni.campusonline/status", nil, nil, 200)
	settings := map[string]any{"course_api": f.srv.URL + "/co/co-tm-core/course/api", "token_url": f.srv.URL + "/token", "client_id": coClient, "client_secret": "wrong"}
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"uni.campusonline": settings}}, nil, 200)
	admin.must("POST", "/api/v1/x/uni.campusonline/test", nil, nil, 400) // http only on purpose
	settings["insecure_http"] = true
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"uni.campusonline": settings}}, nil, 200)
	admin.must("POST", "/api/v1/x/uni.campusonline/test", nil, nil, 409) // wrong secret
	settings["client_secret"] = coSecret
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"uni.campusonline": settings}}, nil, 200)
	var test struct {
		Types int `json:"course_types"`
	}
	admin.must("POST", "/api/v1/x/uni.campusonline/test", nil, &test, 200)
	if test.Types != 2 {
		t.Fatalf("test: %+v", test)
	}

	type course struct {
		UID     string  `json:"uid"`
		Code    string  `json:"code"`
		Title   string  `json:"title"`
		Type    string  `json:"type"`
		Hours   float64 `json:"semester_hours"`
		Credits *string `json:"credits"`
	}
	var got struct {
		Courses   []course `json:"courses"`
		Truncated bool     `json:"truncated"`
	}
	admin.must("GET", list+"?lang=de", nil, &got, 200)
	var titles []string
	for _, x := range got.Courses {
		titles = append(titles, x.Code+" "+x.Title+" ("+x.Type+")")
	}
	// three courses over two pages; the old semester is left out
	if want := []string{"621.100 Einführung in die Informatik (Vorlesung)", "621101 Programmieren (Übung)", "621.200 Datenbanken (Vorlesung)"}; !slices.Equal(titles, want) || got.Truncated {
		t.Fatalf("courses: %v truncated=%v", titles, got.Truncated)
	}
	if got.Courses[1].Credits == nil || *got.Courses[1].Credits != "4.5" || got.Courses[2].Credits != nil {
		t.Fatalf("credits: %+v", got.Courses)
	}
	admin.must("GET", list+"?lang=en", nil, &got, 200)
	if got.Courses[0].Title != "Introduction to Computer Science" || got.Courses[1].Type != "Exercise" {
		t.Fatalf("in English: %+v", got.Courses)
	}
	// asked with the filters of the element only
	f.mu.Lock()
	q0 := f.queries[0]
	f.mu.Unlock()
	if !strings.Contains(q0, "organisation_uids=ORG1&organisation_uids=ORG2") || !strings.Contains(q0, "semester_key=2026W") {
		t.Fatalf("query: %s", q0)
	}
	// answers are kept: the same list again asks nothing
	f.mu.Lock()
	asked := len(f.queries)
	f.mu.Unlock()
	admin.must("GET", list+"?lang=en", nil, nil, 200)
	f.mu.Lock()
	again := len(f.queries)
	f.mu.Unlock()
	if again != asked {
		t.Fatalf("asked CAMPUSonline again: %d → %d", asked, again)
	}

	// details: sanitized description, the lecturers in their order with titles
	var d struct {
		Sections []struct {
			Key  string `json:"key"`
			HTML string `json:"html"`
		} `json:"sections"`
		Lecturers []string `json:"lecturers"`
	}
	admin.must("GET", list+"/C1?lang=de", nil, &d, 200)
	if len(d.Sections) != 2 || d.Sections[0].Key != "content" || strings.Contains(d.Sections[0].HTML, "script") || !strings.Contains(d.Sections[0].HTML, "<b>der Informatik</b>") {
		t.Fatalf("description: %+v", d.Sections)
	}
	if !slices.Equal(d.Lecturers, []string{"Dr. Anna Adam", "Bea Bauer"}) {
		t.Fatalf("lecturers: %v", d.Lecturers)
	}
	_, raw := admin.raw(list+"/C1?lang=en", nil)
	if strings.Contains(raw, "onerror") || strings.Contains(raw, "1970") || strings.Contains(raw, "00000001") {
		t.Fatalf("unsafe or personal data passed on: %s", raw)
	}
	// a course without description: only what there is
	admin.must("GET", list+"/C2?lang=de", nil, &d, 200)
	if len(d.Sections) != 0 || len(d.Lecturers) != 0 {
		t.Fatalf("C2: %+v", d)
	}
	// courses outside the list of the element are not passed on
	admin.must("GET", list+"/C9", nil, nil, 404)
	admin.must("GET", list+"/..%2Fcourse-types", nil, nil, 404)
	f.mu.Lock()
	for _, p := range f.paths {
		if strings.Contains(p, "C9") {
			t.Fatalf("asked CAMPUSonline about a course outside the list: %v", f.paths)
		}
	}
	f.mu.Unlock()

	// readers of the element see it, others not
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "stu", "password": "Passw0rd!Passw0rd"}, &u, 201)
	stu := e.client()
	stu.login("stu", "Passw0rd!Passw0rd")
	if code := stu.do("GET", list, nil, nil); code != 404 {
		t.Fatalf("list without reading the category: %d", code)
	}
	if code := stu.do("GET", list+"/C1", nil, nil); code != 404 {
		t.Fatalf("details without reading the category: %d", code)
	}
	stu.must("POST", "/api/v1/x/uni.campusonline/test", nil, nil, 403)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1}, nil, 201)
	stu.must("GET", list, nil, &got, 200)
	if len(got.Courses) != 3 {
		t.Fatalf("reader: %+v", got)
	}
}
