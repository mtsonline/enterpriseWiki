// Package s3client is a small client for S3-compatible object storage,
// built on the Go standard library (signature AWS SigV4, path-style
// addresses). It covers what the wiki needs to lay down records that
// nobody may change: writing an object with object lock, reading it and
// its retention, the object lock setting of a bucket, and deleting a
// version (which the storage must refuse while it is locked).
//
// Every answer comes from outside: bodies are read with a size limit, and
// errors carry the S3 error code but never the request's signature.
package s3client

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// MaxBody is the largest answer body read from the storage.
const MaxBody = 16 << 20

// Client talks to one bucket of an S3-compatible storage.
type Client struct {
	Endpoint  string // e.g. https://s3.example.com (path-style: Endpoint/Bucket/Key)
	Region    string // e.g. us-east-1
	Bucket    string
	AccessKey string
	SecretKey string
	HTTP      *http.Client
	// Now gives the time for signatures (nil: time.Now).
	Now func() time.Time
}

// Error is an error answer of the storage.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("s3: status %d", e.Status)
	}
	return fmt.Sprintf("s3: %s (%d): %s", e.Code, e.Status, e.Message)
}

// IsCode reports whether err is a storage error with code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// Request is one call to the storage.
type Request struct {
	Method string
	Key    string // empty: the bucket itself
	Query  url.Values
	Header http.Header
	Body   []byte
}

// Response is the storage's answer to a successful call.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Do signs and sends a request. Answers outside 2xx become *Error.
func (c *Client) Do(ctx context.Context, r Request) (*Response, error) {
	u, err := url.Parse(c.Endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, errors.New("s3: invalid endpoint")
	}
	if c.Bucket == "" || strings.ContainsAny(c.Bucket, "/?#") {
		return nil, errors.New("s3: invalid bucket")
	}
	path := "/" + c.Bucket
	if r.Key != "" {
		path += "/" + r.Key
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + path
	u.RawPath = escapePath(u.Path)
	u.RawQuery = canonicalQuery(r.Query)
	req, err := http.NewRequestWithContext(ctx, r.Method, u.String(), bytes.NewReader(r.Body))
	if err != nil {
		return nil, err
	}
	for k, vs := range r.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	c.sign(req, u, r.Body)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("s3: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, MaxBody+1))
	if err != nil {
		return nil, fmt.Errorf("s3: %w", err)
	}
	if len(body) > MaxBody {
		return nil, errors.New("s3: answer too large")
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		e := &Error{Status: res.StatusCode}
		var x struct {
			Code    string `xml:"Code"`
			Message string `xml:"Message"`
		}
		if xml.Unmarshal(body, &x) == nil {
			e.Code, e.Message = x.Code, clip(x.Message)
		}
		return nil, e
	}
	return &Response{Status: res.StatusCode, Header: res.Header, Body: body}, nil
}

// sign adds the headers of AWS Signature Version 4 (service s3).
func (c *Client) sign(req *http.Request, u *url.URL, body []byte) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	t := now().UTC()
	stamp := t.Format("20060102T150405Z")
	day := t.Format("20060102")
	sum := sha256.Sum256(body)
	payload := hex.EncodeToString(sum[:])
	req.Header.Set("X-Amz-Date", stamp)
	req.Header.Set("X-Amz-Content-Sha256", payload)

	// Signed: host and every x-amz-* and content-* header.
	headers := map[string]string{"host": u.Host}
	for k, vs := range req.Header {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-amz-") || lk == "content-type" || lk == "content-md5" {
			headers[lk] = strings.TrimSpace(strings.Join(vs, ","))
		}
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var canon strings.Builder
	for _, k := range names {
		canon.WriteString(k + ":" + headers[k] + "\n")
	}
	signed := strings.Join(names, ";")
	creq := strings.Join([]string{req.Method, u.EscapedPath(), u.RawQuery, canon.String(), signed, payload}, "\n")
	scope := day + "/" + c.Region + "/s3/aws4_request"
	h := sha256.Sum256([]byte(creq))
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(h[:])
	key := mac([]byte("AWS4"+c.SecretKey), day)
	key = mac(key, c.Region)
	key = mac(key, "s3")
	key = mac(key, "aws4_request")
	sig := hex.EncodeToString(mac(key, toSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.AccessKey+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
}

func mac(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

// escapePath encodes a path as SigV4 wants it: every byte but the
// unreserved ones and "/" is percent-encoded.
func escapePath(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c == '/' || unreserved(c) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func unreserved(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~'
}

func escapeQuery(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if unreserved(s[i]) {
			b.WriteByte(s[i])
		} else {
			fmt.Fprintf(&b, "%%%02X", s[i])
		}
	}
	return b.String()
}

// canonicalQuery sorts and encodes the query (a key without value is
// written as "key=").
func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vs := append([]string(nil), q[k]...)
		sort.Strings(vs)
		if len(vs) == 0 {
			vs = []string{""}
		}
		for _, v := range vs {
			parts = append(parts, escapeQuery(k)+"="+escapeQuery(v))
		}
	}
	return strings.Join(parts, "&")
}

// Retention is the object lock of one object version.
type Retention struct {
	Mode  string    `xml:"Mode"` // COMPLIANCE or GOVERNANCE
	Until time.Time `xml:"RetainUntilDate"`
}

// PutLocked writes an object locked in COMPLIANCE mode until until and
// returns its version. The storage checks the SHA-256 of the body.
func (c *Client) PutLocked(ctx context.Context, key string, body []byte, contentType string, until time.Time) (string, error) {
	sum := sha256.Sum256(body)
	h := http.Header{}
	h.Set("Content-Type", contentType)
	// Object lock needs an integrity header: SHA-256, not MD5.
	h.Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(sum[:]))
	h.Set("X-Amz-Object-Lock-Mode", "COMPLIANCE")
	h.Set("X-Amz-Object-Lock-Retain-Until-Date", until.UTC().Format("2006-01-02T15:04:05.000Z"))
	res, err := c.Do(ctx, Request{Method: http.MethodPut, Key: key, Header: h, Body: body})
	if err != nil {
		return "", err
	}
	v := res.Header.Get("X-Amz-Version-Id")
	if v == "" || v == "null" {
		return "", errors.New("s3: the bucket keeps no versions (object lock needs versioning)")
	}
	return v, nil
}

// Get reads one version of an object.
func (c *Client) Get(ctx context.Context, key, version string) ([]byte, error) {
	res, err := c.Do(ctx, Request{Method: http.MethodGet, Key: key, Query: url.Values{"versionId": {version}}})
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// GetRetention reads the object lock of one version.
func (c *Client) GetRetention(ctx context.Context, key, version string) (Retention, error) {
	var r Retention
	res, err := c.Do(ctx, Request{Method: http.MethodGet, Key: key, Query: url.Values{"retention": {""}, "versionId": {version}}})
	if err != nil {
		return r, err
	}
	if err := xml.Unmarshal(res.Body, &r); err != nil {
		return r, errors.New("s3: unreadable retention")
	}
	return r, nil
}

// LockEnabled reports whether object lock is switched on for the bucket.
func (c *Client) LockEnabled(ctx context.Context) (bool, error) {
	res, err := c.Do(ctx, Request{Method: http.MethodGet, Query: url.Values{"object-lock": {""}}})
	if IsCode(err, "ObjectLockConfigurationNotFoundError") {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var x struct {
		Enabled string `xml:"ObjectLockEnabled"`
	}
	if err := xml.Unmarshal(res.Body, &x); err != nil {
		return false, errors.New("s3: unreadable object lock configuration")
	}
	return x.Enabled == "Enabled", nil
}

// DeleteVersion deletes one version (refused by the storage while locked).
func (c *Client) DeleteVersion(ctx context.Context, key, version string) error {
	_, err := c.Do(ctx, Request{Method: http.MethodDelete, Key: key, Query: url.Values{"versionId": {version}}})
	return err
}

func clip(s string) string {
	if len(s) > 300 {
		s = s[:300]
	}
	return strings.ToValidUTF8(s, "")
}
