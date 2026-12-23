package pluginrunner

import (
	"os"
	"path/filepath"
	"testing"
)

// TestUIDMap: each plugin keeps its user id across restarts, no id is
// given twice, a full range and a changed file are refused, and only
// ranges above the ids of people are accepted.
func TestUIDMap(t *testing.T) {
	for _, bad := range []string{"", "200000", "1000-2000", "300000-200000", "200000-9999999", "a-b"} {
		if _, err := ParseUIDRange(bad); err == nil {
			t.Errorf("range %q accepted", bad)
		}
	}
	rng, err := ParseUIDRange("200000-200001")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "uids.json")
	m, err := loadUIDs(path, rng)
	if err != nil {
		t.Fatal(err)
	}
	a, err := m.uidOf("acme.board")
	if err != nil || a != 200000 {
		t.Fatalf("first: %d %v", a, err)
	}
	b, _ := m.uidOf("acme.notes")
	if again, _ := m.uidOf("acme.board"); b != 200001 || again != a {
		t.Fatalf("second %d, again %d", b, again)
	}
	if _, err := m.uidOf("acme.third"); err == nil {
		t.Fatal("a full range gave an id")
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("the state file: %v %v", st, err)
	}
	// after a restart: the same ids
	m2, err := loadUIDs(path, rng)
	if err != nil {
		t.Fatal(err)
	}
	if uid, _ := m2.uidOf("acme.notes"); uid != 200001 {
		t.Fatalf("after a restart: %d", uid)
	}
	// a narrowed range or an id given twice refuses the start
	if _, err := loadUIDs(path, UIDRange{First: 200000, Last: 200000}); err == nil {
		t.Error("an id outside the range was accepted")
	}
	if err := os.WriteFile(path, []byte(`{"acme.a": 200000, "acme.b": 200000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadUIDs(path, rng); err == nil {
		t.Error("an id given twice was accepted")
	}
}

// TestRunUID: the wiki accepts at a run's sockets only the user the
// runner may start it as.
func TestRunUID(t *testing.T) {
	shared := StatusResponse{UID: 5000}
	own := StatusResponse{UID: 5000, PluginUIDs: "200000-200009"}
	for _, c := range []struct {
		st   StatusResponse
		uid  int
		want int // 0: refused
	}{
		{shared, 5000, 5000},
		{shared, 0, 5000}, // a runner that does not name the user
		{shared, 200000, 0},
		{own, 200003, 200003},
		{own, 5000, 0},
		{own, 200010, 0},
		{own, 0, 0},
	} {
		got, err := runUID(c.st, SpawnResponse{UID: c.uid})
		if (c.want == 0) != (err != nil) || (err == nil && got != c.want) {
			t.Errorf("%+v, uid %d: %d %v", c.st, c.uid, got, err)
		}
	}
}

// TestRunDirectory: a plugin runs in its own directory or in the directory
// of a check of it, nowhere else.
func TestRunDirectory(t *testing.T) {
	s := &Server{cfg: Config{Data: "/var/lib/p/data"}}
	tok := "0123456789abcdef0123456789abcdef"
	for dir, want := range map[string][2]bool{
		"/var/lib/p/data/acme.board":                         {false, true},
		"/var/lib/p/data/.verify/" + tok + "/acme.board":     {true, true},
		"/var/lib/p/data/.verify/" + tok + "/acme.other":     {false, false},
		"/var/lib/p/data/.verify/short/acme.board":           {false, false},
		"/var/lib/p/data/.verify/" + tok + "/../acme.board":  {false, false}, // cleaned: .verify/acme.board
		"/var/lib/p/data/x/.verify/" + tok + "/acme.board":   {false, false},
		"/var/lib/p/data/.verify/" + tok + "/acme.board/sub": {false, false},
		"/var/lib/p/data/.verify/" + tok + "/../../etc":      {false, false},
	} {
		verify, ok := s.runDirectory("acme.board", dir)
		if verify != want[0] || ok != want[1] {
			t.Errorf("%s: verify %v ok %v, want %v", dir, verify, ok, want)
		}
	}
}
