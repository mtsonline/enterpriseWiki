package server_test

import (
	"fmt"
	"testing"
)

// onlyAdmins gives an element a rule of its own for the calling
// administrator alone: it replaces the rules of the category, so only
// administrators and managers of the category see it any more.
func onlyAdmins(t *testing.T, admin *client, elementID int64) {
	t.Helper()
	var me struct {
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	admin.must("GET", "/api/v1/auth/me", nil, &me, 200)
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", elementID), map[string]any{"subject_type": "user", "subject_id": me.User.ID, "permissions": 1}, nil, 201)
}

// closed gives a category a rule of its own for the calling administrator
// alone: it replaces the rules from above, so only administrators and
// managers of a category above see it.
func closed(t *testing.T, admin *client, categoryID int64) {
	t.Helper()
	var me struct {
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	admin.must("GET", "/api/v1/auth/me", nil, &me, 200)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", categoryID), map[string]any{"subject_type": "user", "subject_id": me.User.ID, "permissions": 1}, nil, 201)
}
