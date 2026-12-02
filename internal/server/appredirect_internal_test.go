package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

// TestAppRedirects: the addresses people know from other systems lead to
// the pages of the interface under /app, with their query (decision of the
// project owner, 02.12.2026); nothing else is redirected.
func TestAppRedirects(t *testing.T) {
	s := &Server{web: fstest.MapFS{"index.html": {Data: []byte(`<!doctype html><html><head><title>x</title></head><body><div id="app"></div></body></html>`)}}}
	for in, want := range map[string]string{
		"/admin":               "/app/admin",
		"/login":               "/app/login",
		"/login?next=%2Fe%2F1": "/app/login?next=%2Fe%2F1",
		"/logout":              "/app/logout",
		"/admin/?x=1":          "/app/admin?x=1",
	} {
		rec := httptest.NewRecorder()
		s.serveFrontend(rec, httptest.NewRequest(http.MethodGet, in, nil))
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != want {
			t.Errorf("%s: %d %q, want %q", in, rec.Code, rec.Header().Get("Location"), want)
		}
	}
	// a missing file of the interface is not found (a name with a dot)
	rec := httptest.NewRecorder()
	s.serveFrontend(rec, httptest.NewRequest(http.MethodGet, "/assets/missing-0123.js", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("a missing file: %d", rec.Code)
	}
}
