package sdkplugins

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestFiles: a property with x-ewiki-file takes one file of an accepted
// type whose content fits the type; everything else is refused before the
// plugin sees it, and an accept list the host cannot check refuses the
// plugin.
func TestFiles(t *testing.T) {
	schema := `{"type": "object", "properties": {"upload": {"x-ewiki-file": {"accept": [".csv", "text/csv", "image/*"]}}, "note": {"type": "string"}}}`
	acts, err := compileActions(&pluginv1.Manifest{Actions: []*pluginv1.Action{{Id: "acme.x.import", Method: "POST", Path: "import", Body: &pluginv1.Schema{Json: schema}}}})
	if err != nil {
		t.Fatal(err)
	}
	mt := &Match{act: acts[0]}
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	body := func(name, typ string, data []byte) []byte {
		b, _ := json.Marshal(map[string]any{"note": "x", "upload": map[string]string{"name": name, "type": typ, "data": base64.StdEncoding.EncodeToString(data)}})
		return b
	}
	files, err := mt.Files(body("list.csv", "text/csv", []byte("email\nana@example.com\n")))
	if err != nil || len(files) != 1 || files[0].Field != "upload" || files[0].Name != "list.csv" || string(files[0].Data) != "email\nana@example.com\n" {
		t.Fatalf("a CSV: %v %+v", err, files)
	}
	if files, err := mt.Files(body("photo.png", "image/png", png)); err != nil || len(files) != 1 {
		t.Fatalf("an image: %v", err)
	}
	if files, err := mt.Files([]byte(`{"note": "x", "upload": null}`)); err != nil || len(files) != 0 {
		t.Fatalf("no file: %v %+v", err, files)
	}
	for name, c := range map[string]struct {
		body []byte
		want string
	}{
		"not accepted":      {body("run.sh", "application/x-sh", []byte("#!/bin/sh\n")), "not of a type"},
		"image as text":     {body("list.csv", "text/csv", png), "does not fit"},
		"html as text":      {body("list.csv", "text/csv", []byte("<html><script>alert(1)</script>")), "does not fit"},
		"path in the name":  {body("../etc/passwd.csv", "text/csv", []byte("x")), "plain name"},
		"control character": {body("a\nb.csv", "text/csv", []byte("x")), "plain name"},
		"empty":             {body("list.csv", "text/csv", nil), "empty"},
		"bad type":          {body("list.csv", "text csv", []byte("x")), "media type"},
		"not base64":        {[]byte(`{"upload": {"name": "a.csv", "type": "text/csv", "data": "%%%"}}`), "Base64"},
		"other fields":      {[]byte(`{"upload": {"name": "a.csv", "type": "text/csv", "data": "eA==", "path": "/tmp/x"}}`), `{"name", "type", "data"}`},
		"a string":          {[]byte(`{"upload": "eA=="}`), `{"name", "type", "data"}`},
	} {
		if _, err := mt.Files(c.body); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	for name, s := range map[string]string{
		"star":       `{"properties": {"f": {"x-ewiki-file": {"accept": ["*"]}}}}`,
		"upper case": `{"properties": {"f": {"x-ewiki-file": {"accept": [".CSV"]}}}}`,
		"too many":   `{"properties": {"f": {"x-ewiki-file": {"accept": [` + strings.TrimSuffix(strings.Repeat(`".a",`, 21), ",") + `]}}}}`,
	} {
		if _, err := compileFiles(s); err == nil {
			t.Errorf("accept %s: accepted", name)
		}
	}
}
