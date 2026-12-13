package keys

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/s3client"
)

// fakeStore serves one object version and its retention. Only for this
// unit test; TestRealS3Lock (internal/server) runs against real storage.
type fakeStore struct {
	body  []byte
	mode  string
	until time.Time
}

func (f *fakeStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, ok := r.URL.Query()["retention"]; ok {
		_, _ = w.Write([]byte("<Retention><Mode>" + f.mode + "</Mode><RetainUntilDate>" + f.until.Format(time.RFC3339) + "</RetainUntilDate></Retention>"))
		return
	}
	_, _ = w.Write(f.body)
}

// TestCheckS3Lock: a copy counts only while the storage keeps it in
// COMPLIANCE mode, not shorter than asked for, and unchanged.
func TestCheckS3Lock(t *testing.T) {
	ctx := context.Background()
	until := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	f := &fakeStore{body: []byte(`{"format":"x"}`), mode: "COMPLIANCE", until: until}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := &s3client.Client{Endpoint: srv.URL, Region: "us-east-1", Bucket: "bucket", HTTP: srv.Client()}

	if err := confirmS3Lock(ctx, c, "k", "v1", until); err != nil {
		t.Fatalf("COMPLIANCE until the date: %v", err)
	}
	f.mode = "GOVERNANCE"
	if err := confirmS3Lock(ctx, c, "k", "v1", until); err == nil {
		t.Fatal("GOVERNANCE counted")
	}
	f.mode = "COMPLIANCE"
	f.until = until.Add(-time.Hour)
	if err := confirmS3Lock(ctx, c, "k", "v1", until); err == nil {
		t.Fatal("a shortened lock counted")
	}
	f.until = until

	// a changed object is found before anything else is read
	sum := sha256.Sum256([]byte("what was written"))
	token, _ := json.Marshal(s3Token{Bucket: "bucket", Key: "k", Version: "v1", Until: until, SHA256: sum[:]})
	if err := checkS3Anchor(ctx, nil, c, 1, nil, token); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("a changed object: %v", err)
	}
	// the right object, but another checkpoint in it
	sum = sha256.Sum256(f.body)
	token, _ = json.Marshal(s3Token{Bucket: "bucket", Key: "k", Version: "v1", Until: until, SHA256: sum[:]})
	if err := checkS3Anchor(ctx, nil, c, 1, []byte("h"), token); err == nil || !strings.Contains(err.Error(), "does not hold") {
		t.Fatalf("an object of another checkpoint: %v", err)
	}
}
