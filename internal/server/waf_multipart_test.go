package server_test

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/corazawaf/coraza/v3"

	"github.com/mtsonline/enterprisewiki/plugins/core_waf"
)

// TestWAFMultipartAndErrors (security review R7): the firewall checks the
// fields of a form with files (not the files), and a request it cannot
// check is refused unless the setting on_error lets it pass.
func TestWAFMultipartAndErrors(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/plugins/core.waf/enable", nil, nil, 204)
	settings := func(s map[string]any) {
		t.Helper()
		admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"core.waf": s}}, nil, 200)
	}
	post := func(field, file string) (int, string) {
		t.Helper()
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		_ = w.WriteField("title", field)
		fw, _ := w.CreateFormFile("file", "notes.txt")
		_, _ = fw.Write([]byte(file))
		_ = w.Close()
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/media", &buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		req.Header.Set("X-Requested-With", "ewiki")
		res, err := admin.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := post("<script>alert(document.cookie)</script>", "plain text"); code != 403 || !strings.Contains(body, "waf_blocked") {
		t.Fatalf("an attack in a field of a form with files: %d %s", code, body)
	}
	if code, body := post("Notes", "<script>alert(document.cookie)</script>"); strings.Contains(body, "waf_") {
		t.Fatalf("the firewall checked the content of a file: %d %s", code, body)
	}

	// the rules cannot load: refused by default, passed with on_error pass
	build := core_waf.BuildWAF
	t.Cleanup(func() { core_waf.BuildWAF = build })
	core_waf.BuildWAF = func(coraza.WAFConfig) (coraza.WAF, error) { return nil, errors.New("broken rules") }
	settings(map[string]any{"mode": "block", "paranoia": "2"}) // built again
	if res, body := admin.raw("/api/v1/auth/me", nil); res.StatusCode != 403 || !strings.Contains(body, "waf_unchecked") {
		t.Fatalf("a request the firewall could not check: %d %s", res.StatusCode, body)
	}
	// the administration is refused as well: the setting is changed on the
	// server (the command line passes no request filter)
	e.setPluginSettings(t, "core.waf", map[string]any{"mode": "block", "paranoia": "2", "on_error": "pass"})
	if res, body := admin.raw("/api/v1/auth/me", nil); res.StatusCode != 200 {
		t.Fatalf("with on_error pass: %d %s", res.StatusCode, body)
	}
	core_waf.BuildWAF = build
	settings(map[string]any{"mode": "block", "paranoia": "1"})
	if res, body := admin.raw("/api/v1/auth/me", nil); res.StatusCode != 200 {
		t.Fatalf("the rules load again: %d %s", res.StatusCode, body)
	}
}
