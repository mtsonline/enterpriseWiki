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
    id bigint,
    person bigint,
    taken_by bigint NOT NULL,
    sort_by text,
    reviewer_person_id bigint
);`
	got := PersonColumns(sql)
	// numbers named like a person count without a reference; a text named
	// like one (sort_by) does not
	if want := []string{"notes.created_by", "notes.email", "notes.owner", "other.person", "other.reviewer_person_id", "other.taken_by"}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

// TestWithheld: secrets stay out of a copy of one's data, by their name
// or as listed; ordinary columns stay in.
func TestWithheld(t *testing.T) {
	for _, c := range [][2]string{{"users", "password_hash"}, {"sessions", "token_hash"}, {"plugin_x", "access_token"}, {"plugin_x", "totp_secret"},
		{"element_secrets", "value"}, {"mfa_enroll", "state"}, {"mail_outbox", "body_html"}, {"plugin_x", "api_key"}} {
		if !Withheld(c[0], c[1]) {
			t.Errorf("%s.%s is withheld", c[0], c[1])
		}
	}
	for _, c := range [][2]string{{"users", "email"}, {"users", "display_name"}, {"sessions", "ip"}, {"mfa_pending", "state"}, {"plugin_x", "keyword"}} {
		if Withheld(c[0], c[1]) {
			t.Errorf("%s.%s stays in", c[0], c[1])
		}
	}
}

// TestOwnRows: ":own" marks the column through which rows are the
// person's own; it is not part of the column or of how it holds the person.
func TestOwnRows(t *testing.T) {
	for c, want := range map[string][3]string{
		"a.b":           {"a.b", "", ""},
		"a.b:own":       {"a.b", "", "own"},
		"a.b:email:own": {"a.b", "email", "own"},
		"a.b:handle":    {"a.b", "handle", ""},
	} {
		col, by := SplitColumn(c)
		own := ""
		if OwnRows(c) {
			own = "own"
		}
		if [3]string{col, by, own} != want {
			t.Errorf("%s: %s %s %s", c, col, by, own)
		}
	}
	r := NewRegistry()
	if err := r.Register(Kind{Key: "core.x", TextKey: "x", Columns: []string{"a.b:own", "a.c:email:own"}}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(Kind{Key: "core.y", TextKey: "y", Columns: []string{"a.d:mine"}}); err == nil {
		t.Fatal("an unknown suffix is refused")
	}
}
