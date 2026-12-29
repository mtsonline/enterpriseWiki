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
		{Address{Pattern: "/pages/viewpage.action?pageId={id}", Kind: "element"}, true},
		{Address{Pattern: "/display/{space}/{title}", Kind: "element"}, true},
		{Address{Pattern: "/spaces/viewspace.action?key={space}&id={id}", Kind: "category"}, true},
		{Address{Pattern: "/display/{space}", Kind: "category"}, false},                        // names nothing
		{Address{Pattern: "/{id}", Kind: "element"}, false},                                    // every address would be asked
		{Address{Pattern: "pages/{id}", Kind: "element"}, false},                               // not from the root
		{Address{Pattern: "//evil.example.com/{id}", Kind: "element"}, false},                  // another host
		{Address{Pattern: "/pages/{id}/{id}", Kind: "element"}, false},                         // twice
		{Address{Pattern: "/pages/{id}", Kind: "file"}, false},                                 // no such kind
		{Address{Pattern: "/pages/x{id}", Kind: "element"}, false},                             // part of a segment
		{Address{Pattern: "/pages?{id}=1", Kind: "element"}, false},                            // placeholder as a name
		{Address{Pattern: "/pages?id", Kind: "element"}, false},                                // no value
		{Address{Pattern: "/pages/{name}", Kind: "element"}, false},                            // unknown placeholder
		{Address{Pattern: "/pages/a b/{id}", Kind: "element"}, false},                          // not a clean segment
		{Address{Pattern: "/p/" + string(make([]byte, 200)) + "{id}", Kind: "element"}, false}, // too long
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
	good := Address{Pattern: "/pages/viewpage.action?pageId={id}", Kind: "element"}
	if err := write([]Address{good}); err != nil {
		t.Fatalf("a good form: %v", err)
	}
	if err := write([]Address{good, {Pattern: "/{id}", Kind: "element"}}); err == nil {
		t.Fatal("a bad form was accepted")
	}
	many := make([]Address, MaxAddresses+1)
	for i := range many {
		many[i] = Address{Pattern: fmt.Sprintf("/p%d/{id}", i), Kind: "element"}
	}
	if err := write(many); err == nil {
		t.Fatal("too many forms were accepted")
	}
}
