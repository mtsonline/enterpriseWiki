package server_test

import (
	"context"
	"testing"
)

// TestFilesKeptByDraftsAndTemplates: the clean-up of the file store keeps a
// file that only a draft or a template of an element refers to (an
// attachment saved as a draft must not be lost after a day), and still
// removes a file nothing refers to.
func TestFilesKeptByDraftsAndTemplates(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Files kept"}}, &c, 201)
	_, inDraft := admin.upload(t, "draft.txt", []byte("only in a draft"))
	_, inTemplate := admin.upload(t, "template.txt", []byte("only in a template"))
	_, nowhere := admin.upload(t, "nowhere.txt", []byte("referred to by nothing"))
	admin.must("POST", "/api/v1/drafts", map[string]any{"category_id": c.ID, "type": "core.attachment", "title": "Draft file",
		"body": map[string]any{"file": map[string]any{"hash": inDraft.Hash, "name": "draft.txt"}}}, nil, 201)
	admin.must("POST", "/api/v1/templates", map[string]any{"name": "File template", "type": "core.attachment", "global": true,
		"body": map[string]any{"file": map[string]any{"hash": inTemplate.Hash, "name": "template.txt"}}}, nil, 201)
	ctx := context.Background()
	hashes := []string{inDraft.Hash, inTemplate.Hash, nowhere.Hash}
	if _, err := e.app.DB.Exec(ctx, `UPDATE files SET created_at = now() - interval '2 days' WHERE hash = ANY($1)`, hashes); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Files.GC(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Files.Get(ctx, inDraft.Hash); err != nil {
		t.Fatalf("the file of a draft was cleaned up: %v", err)
	}
	if _, err := e.app.Files.Get(ctx, inTemplate.Hash); err != nil {
		t.Fatalf("the file of a template was cleaned up: %v", err)
	}
	if _, err := e.app.Files.Get(ctx, nowhere.Hash); err == nil {
		t.Fatal("the clean-up kept a file nothing refers to (the checks above prove nothing)")
	}
	// the clean-up of demo content keeps them as well
	if _, err := e.app.Files.RemoveUnreferenced(ctx, hashes[:2]); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Files.Get(ctx, inDraft.Hash); err != nil {
		t.Fatalf("the file of a draft was removed with demo content: %v", err)
	}
}
