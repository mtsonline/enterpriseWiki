package importfile

import (
	"regexp"
	"testing"
)

// wikiKey is the rule of the wiki for keys of properties
// (plugins/core_properties, keyRe).
var wikiKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

func TestPropertyKey(t *testing.T) {
	for name, want := range map[string]string{
		"Status":                           "status",
		"Zuständige Abteilung":             "zustaendige_abteilung",
		"  Owner (IT) ":                    "owner_it",
		"Größe/Maß":                        "groesse_mass",
		"Début – fin":                      "debut_fin",
		"2. Ansprechperson":                "p_2_ansprechperson",
		"Title":                            "p_title",
		"Type":                             "p_type",
		"created at":                       "p_created_at",
		"":                                 "p",
		"!!!":                              "p",
		"日本語":                              "p",
		"E-Mail":                           "e_mail",
		"İstanbul":                         "istanbul",
		"a__b":                             "a_b",
		"ŁÓDŹ":                             "lodz",
		"Straße № 5":                       "strasse_5",
		"x" + string(rune(0x301)):          "x",
		"de" + string(rune(0x301)) + "but": "debut",
	} {
		got := PropertyKey(name)
		if got != want {
			t.Errorf("PropertyKey(%q) = %q, want %q", name, got, want)
		}
		if !wikiKey.MatchString(got) {
			t.Errorf("PropertyKey(%q) = %q does not fit the rule of the wiki", name, got)
		}
	}
	long := PropertyKey("a very long name of a property that goes on and on and on and on and on and on")
	if len(long) > 63 || !wikiKey.MatchString(long) || long[len(long)-1] == '_' {
		t.Errorf("long key %q", long)
	}
}

func TestSetPropertyKeys(t *testing.T) {
	props := []Property{
		{Name: "Status"}, {Name: "status"}, {Group: "Phase 2", Name: "Status"}, {Group: "Phase 2", Name: "STATUS"},
		{Name: "Owner", Key: "kept"}, {Name: "Kept"}, {Name: "kept"},
	}
	SetPropertyKeys(props)
	want := []string{"status", "status_2", "phase_2_status", "phase_2_status_2", "kept", "kept_2", "kept_3"}
	seen := map[string]bool{}
	for i, p := range props {
		if p.Key != want[i] {
			t.Errorf("property %d: key %q, want %q", i, p.Key, want[i])
		}
		if seen[p.Key] || !wikiKey.MatchString(p.Key) {
			t.Errorf("property %d: key %q is taken or does not fit", i, p.Key)
		}
		seen[p.Key] = true
	}
	// a second call changes nothing
	SetPropertyKeys(props)
	for i, p := range props {
		if p.Key != want[i] {
			t.Errorf("second call changed property %d to %q", i, p.Key)
		}
	}
	// the number at the end still fits when the key is as long as allowed
	long := make([]Property, 3)
	for i := range long {
		long[i].Name = "abcdefghijklmnopqrstuvwxyz abcdefghijklmnopqrstuvwxyz abcdefghijklmnopqrstuvwxyz"
	}
	SetPropertyKeys(long)
	for _, p := range long {
		if !wikiKey.MatchString(p.Key) {
			t.Errorf("long key %q does not fit", p.Key)
		}
	}
	if long[0].Key == long[1].Key || long[1].Key == long[2].Key {
		t.Errorf("long keys are not distinct: %q %q %q", long[0].Key, long[1].Key, long[2].Key)
	}
}
