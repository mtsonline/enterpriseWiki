package importfile

import (
	"fmt"
	"path/filepath"
	"testing"
)

// TestCheckAddress: only forms that name something by a placeholder, from
// the root, with a literal first segment and each placeholder once.
func TestCheckAddress(t *testing.T) {
	for _, c := range []struct {
		a  Address
		ok bool
	}{
		{Address{"/pages/viewpage.action?pageId={id}", "element"}, true},
		{Address{"/display/{space}/{title}", "element"}, true},
		{Address{"/spaces/viewspace.action?key={space}&id={id}", "category"}, true},
		{Address{"/display/{space}", "category"}, false},                        // names nothing
		{Address{"/{id}", "element"}, false},                                    // every address would be asked
		{Address{"pages/{id}", "element"}, false},                               // not from the root
		{Address{"//evil.example.com/{id}", "element"}, false},                  // another host
		{Address{"/pages/{id}/{id}", "element"}, false},                         // twice
		{Address{"/pages/{id}", "file"}, false},                                 // no such kind
		{Address{"/pages/x{id}", "element"}, false},                             // part of a segment
		{Address{"/pages?{id}=1", "element"}, false},                            // placeholder as a name
		{Address{"/pages?id", "element"}, false},                                // no value
		{Address{"/pages/{name}", "element"}, false},                            // unknown placeholder
		{Address{"/pages/a b/{id}", "element"}, false},                          // not a clean segment
		{Address{"/p/" + string(make([]byte, 200)) + "{id}", "element"}, false}, // too long
	} {
		if err := CheckAddress(c.a); (err == nil) != c.ok {
			t.Errorf("%q: %v, want ok=%v", c.a.Pattern, err, c.ok)
		}
	}
}

// TestVerifyAddresses: a manifest with a form that CheckAddress refuses,
// or with too many forms, is no valid import file.
func TestVerifyAddresses(t *testing.T) {
	write := func(addrs []Address) error {
		t.Helper()
		path := filepath.Join(t.TempDir(), "test.ewikiimport")
		w, err := Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Add(&Line{Kind: "category", Ref: "c-1", Title: "Space"}); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(&Manifest{Tool: Tool{Name: "test"}, Addresses: addrs}, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		_, err = Verify(path, 1<<20)
		return err
	}
	good := Address{"/pages/viewpage.action?pageId={id}", "element"}
	if err := write([]Address{good}); err != nil {
		t.Fatalf("a good form: %v", err)
	}
	if err := write([]Address{good, {"/{id}", "element"}}); err == nil {
		t.Fatal("a bad form was accepted")
	}
	many := make([]Address, MaxAddresses+1)
	for i := range many {
		many[i] = Address{fmt.Sprintf("/p%d/{id}", i), "element"}
	}
	if err := write(many); err == nil {
		t.Fatal("too many forms were accepted")
	}
}
