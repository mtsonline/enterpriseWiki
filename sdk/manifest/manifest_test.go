package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestExamples: the manifests of the SDK's examples are valid.
func TestExamples(t *testing.T) {
	files, _ := filepath.Glob("../proto/examples/*.plugin.yaml")
	files = append(files, "../examples/hello/plugin.yaml")
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Load(raw); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// base is a small valid manifest the bad cases change.
const base = `manifest_version: "1"
id: acme.board
version: 1.2.0
name: {text: {en: Board}}
sdk: ">=1.0"
permissions:
  - key: acme.board.edit
grants:
  - key: net:api.example.com
    reason: {text: {en: Reads the board service.}}
actions:
  - id: acme.board.cards.list
    method: GET
    path: boards/{board}/cards
    permission: {key: acme.board.edit}
    examples:
      - name: one
        status: 200
        expect_json: '{"id": ${given.board}}'
`

// TestRefused: what the host must never accept.
func TestRefused(t *testing.T) {
	if _, err := Load([]byte(base)); err != nil {
		t.Fatalf("the base manifest: %v", err)
	}
	for name, change := range map[string][2]string{
		"unknown field":             {"sdk: \">=1.0\"", "sdk: \">=1.0\"\nsdks: x"},
		"core id":                   {"id: acme.board", "id: core.board"},
		"one-part id":               {"id: acme.board", "id: acme"},
		"version":                   {"version: 1.2.0", "version: 1.2"},
		"foreign permission":        {"- key: acme.board.edit", "- key: other.board.edit"},
		"foreign action":            {"id: acme.board.cards.list", "id: other.cards.list"},
		"path leaves":               {"path: boards/{board}/cards", "path: ../../admin/users"},
		"absolute path":             {"path: boards/{board}/cards", "path: /api/v1/admin"},
		"encoded dots":              {"path: boards/{board}/cards", "path: boards/%2e%2e/cards"},
		"method":                    {"method: GET", "method: TRACE"},
		"no permission":             {"    permission: {key: acme.board.edit}\n", ""},
		"core.admin":                {"permission: {key: acme.board.edit}", "permission: {key: core.admin}"},
		"foreign action permission": {"permission: {key: acme.board.edit}", "permission: {key: other.x.edit}"},
		"net with scheme":           {"net:api.example.com", "net:https://api.example.com"},
		"net with user":             {"net:api.example.com", "net:user@api.example.com"},
		"unknown grant":             {"- key: net:api.example.com", "- key: root"},
		"grant without reason":      {"    reason: {text: {en: Reads the board service.}}\n", ""},
		"invalid schema":            {"expect_json: '{\"id\": ${given.board}}'", "expect_json: '{\"id\": '"},
	} {
		raw := strings.Replace(base, change[0], change[1], 1)
		if raw == base {
			t.Fatalf("%s: the change does not apply", name)
		}
		if _, err := Load([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Load([]byte(strings.Repeat("#", MaxBytes+1))); err == nil {
		t.Error("an oversized manifest was accepted")
	}
}
