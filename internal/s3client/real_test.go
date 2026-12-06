package s3client

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"
)

// TestRealObjectLock runs against a real S3 storage with object lock
// (tests/storage/s3lock.sh: versitygw): a bucket with object lock is
// created, an object is written locked in COMPLIANCE mode, read back with
// its retention, and deleting the version is refused.
func TestRealObjectLock(t *testing.T) {
	endpoint := os.Getenv("EWIKI_TEST_S3_URL")
	if endpoint == "" {
		t.Skip("EWIKI_TEST_S3_URL not set (tests/storage/s3lock.sh)")
	}
	ctx := context.Background()
	c := &Client{Endpoint: endpoint, Region: "us-east-1", Bucket: "lock-" + strconv.FormatInt(time.Now().UnixNano(), 36),
		AccessKey: os.Getenv("EWIKI_TEST_S3_ACCESS"), SecretKey: os.Getenv("EWIKI_TEST_S3_SECRET"), HTTP: http.DefaultClient}

	// a bucket without object lock says so
	if _, err := c.Do(ctx, Request{Method: http.MethodPut}); err != nil {
		t.Fatal(err)
	}
	if on, err := c.LockEnabled(ctx); err != nil || on {
		t.Fatalf("plain bucket: %v %v", on, err)
	}
	c.Bucket += "-l"
	h := http.Header{}
	h.Set("X-Amz-Bucket-Object-Lock-Enabled", "true")
	if _, err := c.Do(ctx, Request{Method: http.MethodPut, Header: h}); err != nil {
		t.Fatal(err)
	}
	if on, err := c.LockEnabled(ctx); err != nil || !on {
		t.Fatalf("locked bucket: %v %v", on, err)
	}

	body := []byte(`{"seq":1,"hash":"example"}`)
	until := time.Now().Add(2 * time.Minute).UTC().Truncate(time.Second)
	v, err := c.PutLocked(ctx, "key-log/checkpoint 1.json", body, "application/json", until)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Get(ctx, "key-log/checkpoint 1.json", v)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("read back: %v %q", err, got)
	}
	r, err := c.GetRetention(ctx, "key-log/checkpoint 1.json", v)
	if err != nil || r.Mode != "COMPLIANCE" || !r.Until.Equal(until) {
		t.Fatalf("retention: %v %+v (want %s)", err, r, until)
	}
	if err := c.DeleteVersion(ctx, "key-log/checkpoint 1.json", v); err == nil {
		t.Fatal("a locked version was deleted")
	}
	if got, err := c.Get(ctx, "key-log/checkpoint 1.json", v); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("after the refused delete: %v", err)
	}
	// a wrong secret is refused
	bad := *c
	bad.SecretKey = "wrong"
	if _, err := bad.Get(ctx, "key-log/checkpoint 1.json", v); err == nil {
		t.Fatal("a wrong secret was accepted")
	}
}
