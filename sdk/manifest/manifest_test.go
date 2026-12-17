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
	files = append(files, "../examples/hello/plugin.yaml", "../examples/notes/plugin.yaml", "../../tests/plugins/probe/plugin.yaml")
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
requires: [host@1]
optional: [people@1]
notification_kinds:
  - kind: acme.board.assigned
    label: {text: {en: A card was assigned to you, de: Ihnen wurde eine Karte zugewiesen}}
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
		"unknown field":              {"sdk: \">=1.0\"", "sdk: \">=1.0\"\nsdks: x"},
		"core id":                    {"id: acme.board", "id: core.board"},
		"one-part id":                {"id: acme.board", "id: acme"},
		"version":                    {"version: 1.2.0", "version: 1.2"},
		"foreign permission":         {"- key: acme.board.edit", "- key: other.board.edit"},
		"foreign action":             {"id: acme.board.cards.list", "id: other.cards.list"},
		"path leaves":                {"path: boards/{board}/cards", "path: ../../admin/users"},
		"absolute path":              {"path: boards/{board}/cards", "path: /api/v1/admin"},
		"encoded dots":               {"path: boards/{board}/cards", "path: boards/%2e%2e/cards"},
		"method":                     {"method: GET", "method: TRACE"},
		"no permission":              {"    permission: {key: acme.board.edit}\n", ""},
		"core.admin":                 {"permission: {key: acme.board.edit}", "permission: {key: core.admin}"},
		"foreign action permission":  {"permission: {key: acme.board.edit}", "permission: {key: other.x.edit}"},
		"net with scheme":            {"net:api.example.com", "net:https://api.example.com"},
		"net with user":              {"net:api.example.com", "net:user@api.example.com"},
		"unknown grant":              {"- key: net:api.example.com", "- key: root"},
		"grant without reason":       {"    reason: {text: {en: Reads the board service.}}\n", ""},
		"invalid schema":             {"expect_json: '{\"id\": ${given.board}}'", "expect_json: '{\"id\": '"},
		"instance permission":        {"permission: {key: acme.board.edit}", "permission: {key: acme.board.edit, instance: true}"},
		"builtin command":            {"    examples:\n", "    cli: {command: [board], builtin: true}\n    examples:\n"},
		"changing GET":               {"    examples:\n", "    safety: {changes: true}\n    examples:\n"},
		"foreign notification kind":  {"kind: acme.board.assigned", "kind: other.assigned"},
		"capability without version": {"requires: [host@1]", "requires: [host]"},
		"capability version zero":    {"requires: [host@1]", "requires: [host@0]"},
		"capability upper case":      {"requires: [host@1]", "requires: [Host@1]"},
		"capability twice":           {"optional: [people@1]", "optional: [host@1]"},
		"capability repeated":        {"requires: [host@1]", "requires: [host@1, host@1]"},
		"service lower case":         {"optional: [people@1]", "optional: [people@1]\nserves: [elementTypes]"},
		"inbound with permission":    {"    examples:\n", "    category: CATEGORY_PROTOCOL\n    inbound: {verification: VERIFICATION_TOKEN, signature_header: X-Token, key_setting: hook_token}\n    examples:\n"},
		"notification kind no label": {"    label: {text: {en: A card was assigned to you, de: Ihnen wurde eine Karte zugewiesen}}\n", ""},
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

// TestCategoryParam: an action with a category permission names where the
// category (or element) comes from, and that parameter exists.
func TestCategoryParam(t *testing.T) {
	scoped := func(perm, query string) string {
		raw := strings.Replace(base, "permission: {key: acme.board.edit}", perm, 1)
		if query != "" {
			raw = strings.Replace(raw, "    examples:\n", "    query: {json: '"+query+"'}\n    examples:\n", 1)
		}
		return raw
	}
	const q = `{"type": "object", "properties": {"cat": {"type": "string"}}}`
	for name, raw := range map[string]string{
		"path":    scoped("permission: {key: acme.board.edit, scope: SCOPE_CATEGORY, category_param: board}", ""),
		"query":   scoped("permission: {key: acme.board.edit, scope: SCOPE_CATEGORY, category_param: cat}", q),
		"element": scoped("permission: {key: acme.board.edit, scope: SCOPE_CATEGORY, category_param: \"element:board\"}", ""),
	} {
		if _, err := Load([]byte(raw)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, raw := range map[string]string{
		"no parameter":      scoped("permission: {key: acme.board.edit, scope: SCOPE_CATEGORY}", ""),
		"unknown parameter": scoped("permission: {key: acme.board.edit, scope: SCOPE_CATEGORY, category_param: other}", ""),
		"unknown element":   scoped("permission: {key: acme.board.edit, scope: SCOPE_CATEGORY, category_param: \"element:other\"}", q),
		"bad name":          scoped("permission: {key: acme.board.edit, scope: SCOPE_CATEGORY, category_param: \"a b\"}", ""),
	} {
		if _, err := Load([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
