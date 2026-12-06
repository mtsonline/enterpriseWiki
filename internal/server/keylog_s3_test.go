package server_test

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/s3client"
	"github.com/mtsonline/enterprisewiki/internal/signature"
)

// TestRealS3Lock (key management, concept 4.7): every checkpoint of the
// key log goes as a locked copy into real S3 storage with object lock
// (versitygw, tests/keystores/s3lock.sh). A bucket without object lock
// takes nothing; with it, the copy is locked in COMPLIANCE mode, the check
// of the log reads it back, and the storage refuses to delete it.
func TestRealS3Lock(t *testing.T) {
	endpoint := os.Getenv("EWIKI_TEST_S3_URL")
	if endpoint == "" {
		t.Skip("EWIKI_TEST_S3_URL not set (tests/keystores/s3lock.sh)")
	}
	access, secret := os.Getenv("EWIKI_TEST_S3_ACCESS"), os.Getenv("EWIKI_TEST_S3_SECRET")
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)

	// two buckets: one with object lock, one without
	name := "keylog-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	mk := func(bucket string, lock bool) {
		c := &s3client.Client{Endpoint: endpoint, Region: "us-east-1", Bucket: bucket, AccessKey: access, SecretKey: secret, HTTP: http.DefaultClient}
		h := http.Header{}
		if lock {
			h.Set("X-Amz-Bucket-Object-Lock-Enabled", "true")
		}
		if _, err := c.Do(ctx, s3client.Request{Method: http.MethodPut, Header: h}); err != nil {
			t.Fatal(err)
		}
	}
	mk(name, true)
	mk(name+"-plain", false)

	if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
		if err := keys.AppendLog(ctx, tx, "test", "core/test", map[string]any{"n": 1}); err != nil {
			return err
		}
		_, err := e.app.KeyStore.Checkpoint(ctx, tx, signature.SealKey)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	type s3State struct {
		Endpoint  string `json:"endpoint"`
		Secret    string `json:"secret_access_key"`
		SecretSet bool   `json:"secret_set"`
		Days      int    `json:"retain_days"`
		Stored    int    `json:"stored"`
		Open      int    `json:"open"`
		LastError string `json:"last_error"`
	}
	var st struct {
		S3 s3State `json:"s3"`
	}
	settings := map[string]any{"endpoint": endpoint, "bucket": name + "-plain", "prefix": "key-log/",
		"access_key_id": access, "secret_access_key": secret, "retain_days": 1}

	// refused: http elsewhere, a bad bucket name, a key without secret, too long
	for _, bad := range []map[string]any{
		{"endpoint": "http://s3.example.com", "bucket": name},
		{"endpoint": endpoint, "bucket": "Bad_Bucket"},
		{"endpoint": endpoint, "bucket": name, "access_key_id": access},
		{"endpoint": endpoint, "bucket": name, "retain_days": 40000},
		{"endpoint": endpoint, "bucket": name, "prefix": "/abs"},
	} {
		admin.must("PUT", "/api/v1/admin/keys/log/anchor/s3", bad, nil, 400)
	}

	// a bucket without object lock: nothing stored, the error shown
	admin.must("PUT", "/api/v1/admin/keys/log/anchor/s3", settings, &st, 200)
	if !st.S3.SecretSet || st.S3.Secret != "" || st.S3.Days != 1 || st.S3.Open == 0 {
		t.Fatalf("settings: %+v", st.S3)
	}
	admin.must("POST", "/api/v1/admin/keys/log/anchor/run", nil, &st, 200)
	if st.S3.Stored != 0 || !strings.Contains(st.S3.LastError, "object lock") {
		t.Fatalf("bucket without object lock: %+v", st.S3)
	}

	// the bucket with object lock ("********" keeps the secret)
	settings["bucket"] = name
	settings["secret_access_key"] = "********"
	admin.must("PUT", "/api/v1/admin/keys/log/anchor/s3", settings, &st, 200)
	if e.app.Config.Get().KeyLog.S3Lock.SecretAccessKey != secret {
		t.Fatal("the secret was not kept")
	}
	st.S3 = s3State{}
	admin.must("POST", "/api/v1/admin/keys/log/anchor/run", nil, &st, 200)
	if st.S3.Stored == 0 || st.S3.Open != 0 || st.S3.LastError != "" {
		t.Fatalf("with object lock: %+v", st.S3)
	}

	var check struct {
		OK      bool `json:"ok"`
		Anchors struct {
			Checked   int    `json:"checked"`
			Problem   string `json:"problem"`
			Unchecked int    `json:"unchecked"`
		} `json:"anchors"`
	}
	admin.must("GET", "/api/v1/admin/keys/log/verify", nil, &check, 200)
	if !check.OK || check.Anchors.Checked != st.S3.Stored || check.Anchors.Problem != "" {
		t.Fatalf("check of the copies: %+v", check)
	}

	// the copy: locked, cannot be deleted; a newer version under the same
	// name does not change what the anchor names
	var token []byte
	if err := e.app.DB.QueryRow(ctx, `SELECT token FROM key_log_anchors WHERE kind='s3lock' ORDER BY seq LIMIT 1`).Scan(&token); err != nil {
		t.Fatal(err)
	}
	var tok struct {
		Key     string    `json:"key"`
		Version string    `json:"version"`
		Until   time.Time `json:"until"`
	}
	if err := jsonUnmarshal(token, &tok); err != nil {
		t.Fatal(err)
	}
	c, err := e.app.S3Lock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.GetRetention(ctx, tok.Key, tok.Version)
	if err != nil || r.Mode != "COMPLIANCE" || r.Until.Before(time.Now().Add(23*time.Hour)) {
		t.Fatalf("lock of the copy: %v %+v", err, r)
	}
	if err := c.DeleteVersion(ctx, tok.Key, tok.Version); err == nil {
		t.Fatal("a locked copy was deleted")
	}
	if _, err := c.Do(ctx, s3client.Request{Method: http.MethodPut, Key: tok.Key, Body: []byte("forged")}); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", "/api/v1/admin/keys/log/verify", nil, &check, 200)
	if check.Anchors.Problem != "" {
		t.Fatalf("a newer version under the name: %+v", check)
	}
	// a copy is never changed in the database either
	if _, err := e.app.DB.Exec(ctx, `UPDATE key_log_anchors SET token='\x00' WHERE kind='s3lock'`); err == nil {
		t.Fatal("an anchor was changed")
	}
	// switched off: the copies stay and are counted as unchecked
	admin.must("PUT", "/api/v1/admin/keys/log/anchor/s3", map[string]any{"endpoint": ""}, &st, 200)
	admin.must("GET", "/api/v1/admin/keys/log/verify", nil, &check, 200)
	if check.Anchors.Unchecked == 0 || check.Anchors.Problem != "" {
		t.Fatalf("check without the storage: %+v", check)
	}
}
