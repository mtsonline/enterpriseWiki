package perm

import (
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// TestCeiling (security review T1): a capped principal has a global
// permission only if its ceiling has it too, and is an administrator only
// if both are – also when someone sets the ceiling without Capped.
func TestCeiling(t *testing.T) {
	admin := &identity.Principal{UserID: 1, IsAdmin: true, InstanceAdmin: true, Via: "workflow"}
	editor := &identity.Principal{UserID: 2, Perms: []string{"core.groups.list_all"}, Via: "workflow"}
	plain := &identity.Principal{UserID: 3, Via: "workflow"}

	c := identity.Capped(admin, editor)
	if c.IsAdmin || c.InstanceAdmin || c.Admin() || c.Instance() {
		t.Fatalf("an administrator capped by an editor is still an administrator: %+v", c)
	}
	if !HasP(c, "core.groups.list_all") || HasP(c, "core.users.manage") {
		t.Fatalf("permissions of the capped administrator: %v", c.Perms)
	}
	if c.UserID != admin.UserID || c.Ceiling != editor {
		t.Fatalf("the capped principal is no longer the administrator: %+v", c)
	}
	if c = identity.Capped(editor, plain); HasP(c, "core.groups.list_all") || len(c.Perms) != 0 {
		t.Fatalf("an editor capped by a person without the permission: %v", c.Perms)
	}
	if c = identity.Capped(editor, admin); !HasP(c, "core.groups.list_all") || HasP(c, "core.users.manage") || c.Admin() {
		t.Fatalf("an editor capped by an administrator has more than its own: %+v", c)
	}
	// the ceiling counts in the checks themselves, not only through Capped
	raw := &identity.Principal{UserID: 1, IsAdmin: true, Perms: []string{"core.groups.list_all"}, Ceiling: plain}
	if raw.Admin() || HasP(raw, "core.groups.list_all") {
		t.Fatal("a ceiling set by hand is ignored")
	}
}
