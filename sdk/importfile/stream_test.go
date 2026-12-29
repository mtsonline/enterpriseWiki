package importfile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

type collect []*pluginv1.ImportItem

func (c *collect) Send(i *pluginv1.ImportItem) error { *c = append(*c, i); return nil }

// TestStreamWriter: lines in the order of the kinds, a file in parts with
// the SHA-256 of the whole content on the last part (also an empty one
// and one of exactly a part), and the manifest last.
func TestStreamWriter(t *testing.T) {
	var got collect
	w := NewStreamWriter(&got)
	if err := w.Add(&Line{Kind: "category", Ref: "c-1", Title: "Space"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Add(&Line{Kind: "user", Ref: "u-1"}); err == nil {
		t.Fatal("a line out of order was sent")
	}
	for _, size := range []int{0, 10, blobPart, blobPart*2 + 7} {
		got = got[:0]
		content := bytes.Repeat([]byte("a"), size)
		sum, n, err := w.AddFile(bytes.NewReader(content))
		want := sha256.Sum256(content)
		if err != nil || sum != hex.EncodeToString(want[:]) || n != int64(size) {
			t.Fatalf("size %d: %s %d %v", size, sum, n, err)
		}
		var back []byte
		for i, it := range got {
			b := it.GetBlob()
			back = append(back, b.GetData()...)
			if b.GetLast() != (i == len(got)-1) || (b.GetLast() && b.GetSha256() != sum) {
				t.Fatalf("size %d: part %d of %d: last %v sum %q", size, i, len(got), b.GetLast(), b.GetSha256())
			}
		}
		if !bytes.Equal(back, content) {
			t.Fatalf("size %d: the parts are not the content", size)
		}
	}
	got = got[:0]
	if err := w.Close(&Manifest{Tool: Tool{Name: "t", Version: "1"}}, nil); err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if len(got) != 1 || json.Unmarshal([]byte(got[0].GetManifest().GetManifestJson()), &m) != nil || m.Format != Format || m.Version != Version {
		t.Fatalf("manifest: %+v", got)
	}
	if err := w.Add(&Line{Kind: "element"}); err == nil {
		t.Fatal("a line after the manifest was sent")
	}
}
