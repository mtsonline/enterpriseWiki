package call_bigbluebutton

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// The API of BigBlueButton (docs.bigbluebutton.org/development/api): every
// call is a GET with a query string and a checksum, the hash of call name,
// query string and the shared secret. The secret never leaves the server;
// a join address carries only its checksum and is given only to the person
// it is made for.

// client calls one BigBlueButton server.
type client struct {
	api    string // https://bbb.example.com/bigbluebutton/api (no trailing slash)
	secret string
	algo   string // sha256 (default) or sha512
	http   *http.Client
}

// checksum returns the checksum of a call.
func (c *client) checksum(call, query string) string {
	var h hash.Hash
	if c.algo == "sha512" {
		h = sha512.New()
	} else {
		h = sha256.New()
	}
	h.Write([]byte(call + query + c.secret))
	return hex.EncodeToString(h.Sum(nil))
}

// address returns the signed address of a call.
func (c *client) address(call string, q url.Values) string {
	query := q.Encode()
	sum := c.checksum(call, query)
	if query != "" {
		query += "&"
	}
	return c.api + "/" + call + "?" + query + "checksum=" + sum
}

// response is the XML answer of the API.
type response struct {
	ReturnCode string `xml:"returncode"`
	MessageKey string `xml:"messageKey"`
	Message    string `xml:"message"`
	CreateTime int64  `xml:"createTime"`
	Version    string `xml:"version"`    // the version of the API (2.0 also on BigBlueButton 3)
	BBBVersion string `xml:"bbbVersion"` // the version of the server, empty unless the server reveals it
}

// get calls the API and reads its answer.
func (c *client) get(ctx context.Context, call string, q url.Values) (*response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.address(call, q), nil)
	if err != nil {
		return nil, err
	}
	res, err := c.http.Do(req) // #nosec G704 -- the BigBlueButton server the administration set
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var r response
	if res.StatusCode != http.StatusOK || xml.NewDecoder(io.LimitReader(res.Body, 256<<10)).Decode(&r) != nil {
		return nil, fmt.Errorf("BigBlueButton answered %d", res.StatusCode)
	}
	if r.ReturnCode != "SUCCESS" {
		return &r, fmt.Errorf("BigBlueButton: %s (%s)", strings.TrimSpace(r.Message), r.MessageKey)
	}
	return &r, nil
}

// create opens a meeting and returns its create time (part of every join
// address, so addresses of an older meeting with the same id do not work).
func (c *client) create(ctx context.Context, meetingID, name, logout string) (int64, error) {
	q := url.Values{
		"meetingID": {meetingID}, "name": {name}, "record": {"false"},
		// without passwords (BigBlueButton 3): the role is given with each join.
		// Only the invited people get a join address, never as a guest;
		// ALWAYS_ACCEPT_AUTH lets them in and keeps any guest in the lobby
		// (ALWAYS_DENY would turn away everyone but the moderators).
		"guestPolicy": {"ALWAYS_ACCEPT_AUTH"},
	}
	if logout != "" {
		q.Set("logoutURL", logout)
	}
	r, err := c.get(ctx, "create", q)
	if err != nil {
		return 0, err
	}
	return r.CreateTime, nil
}

// join returns the signed address with which one person joins.
func (c *client) join(meetingID string, createTime int64, userID int64, name string, moderator bool) string {
	role := "VIEWER"
	if moderator {
		role = "MODERATOR"
	}
	return c.address("join", url.Values{
		"meetingID": {meetingID}, "fullName": {name}, "role": {role}, "guest": {"false"},
		"userID": {strconv.FormatInt(userID, 10)}, "createTime": {strconv.FormatInt(createTime, 10)}, "redirect": {"true"},
	})
}

// version checks the connection and the secret (getMeetings needs the
// checksum; the version comes from the root of the API): the version of the
// server where it is revealed, otherwise the version of the API.
func (c *client) version(ctx context.Context) (string, error) {
	if _, err := c.get(ctx, "getMeetings", url.Values{}); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.api, nil)
	if err != nil {
		return "", err
	}
	res, err := c.http.Do(req) // #nosec G704 -- the BigBlueButton server the administration set
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var r response
	_ = xml.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&r)
	if r.BBBVersion != "" {
		return r.BBBVersion, nil
	}
	if r.Version != "" {
		return "API " + r.Version, nil
	}
	return "", nil
}
