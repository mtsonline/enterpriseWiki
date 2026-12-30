package app

import (
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/internal/actions"
)

// TestChatActionRules: in chat only changing actions may be asked for,
// never those of the administration (a global permission or a path below
// /api/v1/admin/), of the rights of categories or of keys.
func TestChatActionRules(t *testing.T) {
	all, err := actions.All()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolveChatAction("example.hello", "core.elements.delete", nil); err != nil {
		t.Fatalf("moving a page to the trash: %v", err)
	}
	checked := map[string]bool{}
	for _, a := range all {
		if a.Plugin != "" || a.Safety == nil || !a.Safety.Changes || a.Public || len(a.Inbound) > 0 {
			continue
		}
		var kind string
		switch {
		case a.Permission != nil && a.Permission.Scope == "SCOPE_GLOBAL":
			kind = "global"
		case strings.HasPrefix(a.FullPath(), "/api/v1/admin/"):
			kind = "admin"
		case a.Permission != nil && a.Permission.Key == "core.category.manage":
			kind = "rights"
		case strings.HasPrefix(a.FullPath(), "/api/v1/keys/"):
			kind = "keys"
		default:
			continue
		}
		_, err := resolveChatAction("example.hello", a.ID, nil)
		if status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s (%s) may be asked for in chat: %v", a.ID, kind, err)
		}
		checked[kind] = true
	}
	for _, k := range []string{"global", "admin", "rights"} {
		if !checked[k] {
			t.Errorf("no action of the kind %s was checked", k)
		}
	}
	if _, err := resolveChatAction("example.hello", "core.elements.get", nil); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a reading action: %v", err)
	}
}
