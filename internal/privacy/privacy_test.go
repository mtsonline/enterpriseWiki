package privacy

import (
	"slices"
	"testing"
)

// TestRegister: a kind carries the namespace of who declares it and has
// texts; each column belongs to one kind; the kinds of the core are there.
func TestRegister(t *testing.T) {
	r := NewRegistry()
	if r.Owner("sessions.user_id") != "core.signin" || r.Owner("users.id") != "core.account" {
		t.Fatalf("the kinds of the core: %q %q", r.Owner("sessions.user_id"), r.Owner("users.id"))
	}
	ok := Kind{Key: "acme.x.notes", Plugin: "acme.x", TextKey: "acme.x.privacy.notes", Columns: []string{"plugin_acme_notes.user_id"}}
	if err := r.Register(ok); err != nil {
		t.Fatal(err)
	}
	for what, k := range map[string]Kind{
		"twice":            ok,
		"column taken":     {Key: "acme.x.other", Plugin: "acme.x", TextKey: "t", Columns: []string{"sessions.user_id"}},
		"other namespace":  {Key: "other.notes", Plugin: "acme.x", TextKey: "t"},
		"core by a plugin": {Key: "core.more", Plugin: "acme.x", TextKey: "t"},
		"core namespace":   {Key: "acme.y.notes", TextKey: "t"},
		"no texts":         {Key: "acme.x.empty", Plugin: "acme.x"},
		"bad column":       {Key: "acme.x.bad", Plugin: "acme.x", TextKey: "t", Columns: []string{"sessions"}},
		"bad key":          {Key: "acme", Plugin: "acme", TextKey: "t"},
	} {
		if err := r.Register(k); err == nil {
			t.Errorf("%s: accepted", what)
		}
	}
	kinds := r.Kinds()
	if kinds[0].Plugin != "" || kinds[len(kinds)-1].Key != "acme.x.notes" {
		t.Fatalf("order: the core first: %v", kinds)
	}
}

// TestPersonColumns: references to users(id), person names and e-mail
// addresses are found; constraints and other columns are not.
func TestPersonColumns(t *testing.T) {
	sql := `CREATE TABLE notes (
    id        bigserial PRIMARY KEY,
    owner     bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_by bigint,
    email     text NOT NULL,
    title     text NOT NULL,
    UNIQUE (owner, title)
);
CREATE TABLE other (
    id bigint
);`
	got := PersonColumns(sql)
	if want := []string{"notes.created_by", "notes.email", "notes.owner"}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}
