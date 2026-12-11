package storage_nextcloud

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The parts of Nextcloud used here: Login Flow v2 (a person signs in in
// Nextcloud and the wiki gets an app password only for itself), WebDAV for
// the files of that person, and the removal of the app password.

// nc is one Nextcloud server.
type nc struct {
	base string // https://cloud.example.com (no trailing slash)
	http *http.Client
}

// flow is the start of Login Flow v2.
type flow struct {
	Login string `json:"login"`
	Poll  struct {
		Token    string `json:"token"`
		Endpoint string `json:"endpoint"`
	} `json:"poll"`
}

// startFlow asks Nextcloud for a sign-in in the browser of the person.
func (c *nc) startFlow(ctx context.Context) (*flow, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/index.php/login/v2", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Enterprise Wiki")
	res, err := c.http.Do(req) // #nosec G704 -- the Nextcloud server the administration set
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var f flow
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&f) != nil || f.Poll.Token == "" {
		return nil, fmt.Errorf("Nextcloud did not start a sign-in (%d)", res.StatusCode)
	}
	// both addresses must belong to this Nextcloud
	if !strings.HasPrefix(f.Login, c.base+"/") || !strings.HasPrefix(f.Poll.Endpoint, c.base+"/") {
		return nil, errors.New("Nextcloud answered with addresses of another server")
	}
	return &f, nil
}

// credentials are the result of a finished sign-in.
type credentials struct {
	Server      string `json:"server"`
	LoginName   string `json:"loginName"`
	AppPassword string `json:"appPassword"`
}

// errPending: the person has not finished the sign-in yet.
var errPending = errors.New("sign-in not finished")

// poll asks once whether the sign-in is finished.
func (c *nc) poll(ctx context.Context, endpoint, token string) (*credentials, error) {
	if !strings.HasPrefix(endpoint, c.base+"/") {
		return nil, errors.New("the address to ask is not of this Nextcloud")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(url.Values{"token": {token}}.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.http.Do(req) // #nosec G704 -- an address of the configured Nextcloud (checked above)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, errPending
	}
	var cr credentials
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&cr) != nil || cr.LoginName == "" || cr.AppPassword == "" {
		return nil, fmt.Errorf("Nextcloud answered %d", res.StatusCode)
	}
	if strings.TrimRight(cr.Server, "/") != c.base {
		return nil, errForeign
	}
	return &cr, nil
}

// revoke removes the app password in Nextcloud (best effort).
func (c *nc) revoke(ctx context.Context, login, password string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.base+"/ocs/v2.php/core/apppassword", nil)
	if err != nil {
		return
	}
	req.SetBasicAuth(login, password)
	req.Header.Set("OCS-APIRequest", "true")
	if res, err := c.http.Do(req); err == nil { // #nosec G704 -- the Nextcloud server the administration set
		_ = res.Body.Close()
	}
}

// cleanPath checks a path inside the files of a person: absolute, no
// "..", no control characters. It returns it in its clean form ("/" for
// the top).
func cleanPath(p string) (string, error) {
	if p == "" {
		p = "/"
	}
	if !strings.HasPrefix(p, "/") || len(p) > 1000 || strings.ContainsAny(p, "\x00\\") {
		return "", errors.New("invalid path")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." || seg == "." {
			return "", errors.New("invalid path")
		}
		for _, r := range seg {
			if r < 0x20 || r == 0x7f {
				return "", errors.New("invalid path")
			}
		}
	}
	return path.Clean(p), nil
}

// davURL returns the WebDAV address of p in the files of login.
func (c *nc) davURL(login, p string) string {
	var b strings.Builder
	b.WriteString(c.base + "/remote.php/dav/files/" + url.PathEscape(login))
	for _, seg := range strings.Split(strings.Trim(p, "/"), "/") {
		if seg != "" {
			b.WriteString("/" + url.PathEscape(seg))
		}
	}
	return b.String()
}

// Entry is a file or folder of a person's Nextcloud.
type Entry struct {
	Name     string     `json:"name"`
	Path     string     `json:"path"`
	Folder   bool       `json:"folder"`
	Size     int64      `json:"size"`
	Mime     string     `json:"mime,omitempty"`
	Modified *time.Time `json:"modified,omitempty"`
}

// list returns the entries of folder p (folders first, then by name).
func (c *nc) list(ctx context.Context, login, password, p string, max int) ([]Entry, error) {
	body := `<?xml version="1.0"?><d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/><d:getcontentlength/><d:getcontenttype/><d:getlastmodified/></d:prop></d:propfind>`
	req, err := http.NewRequestWithContext(ctx, "PROPFIND", c.davURL(login, p), strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(login, password)
	req.Header.Set("Depth", "1")
	req.Header.Set("Content-Type", "application/xml")
	res, err := c.http.Do(req) // #nosec G704 -- the Nextcloud server the administration set
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if err := davStatus(res.StatusCode, http.StatusMultiStatus); err != nil {
		return nil, err
	}
	var ms struct {
		Responses []struct {
			Href     string `xml:"href"`
			Propstat []struct {
				Status string `xml:"status"`
				Prop   struct {
					ResourceType struct {
						Collection *struct{} `xml:"collection"`
					} `xml:"resourcetype"`
					Length   string `xml:"getcontentlength"`
					Type     string `xml:"getcontenttype"`
					Modified string `xml:"getlastmodified"`
				} `xml:"prop"`
			} `xml:"propstat"`
		} `xml:"response"`
	}
	if err := xml.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&ms); err != nil {
		return nil, fmt.Errorf("the answer of Nextcloud is not valid: %w", err)
	}
	prefix, _ := url.Parse(c.davURL(login, "/"))
	var out []Entry
	for _, r := range ms.Responses {
		href, err := url.PathUnescape(r.Href)
		if err != nil {
			continue
		}
		rel, ok := strings.CutPrefix(href, prefix.Path)
		if !ok {
			continue
		}
		rel = "/" + strings.Trim(rel, "/")
		if rel == p || len(out) >= max {
			continue // the folder itself
		}
		e := Entry{Name: path.Base(rel), Path: rel}
		for _, ps := range r.Propstat {
			if !strings.Contains(ps.Status, " 200 ") {
				continue
			}
			e.Folder = ps.Prop.ResourceType.Collection != nil
			e.Size, _ = strconv.ParseInt(ps.Prop.Length, 10, 64)
			e.Mime = ps.Prop.Type
			if t, err := http.ParseTime(ps.Prop.Modified); err == nil {
				e.Modified = &t
			}
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Folder != out[j].Folder {
			return out[i].Folder
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// get opens file p (the caller closes it).
func (c *nc) get(ctx context.Context, login, password, p string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.davURL(login, p), nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(login, password)
	res, err := c.http.Do(req) // #nosec G704 -- the Nextcloud server the administration set
	if err != nil {
		return nil, err
	}
	if err := davStatus(res.StatusCode, http.StatusOK); err != nil {
		_ = res.Body.Close()
		return nil, err
	}
	return res.Body, nil
}

// put writes a new file p; an existing file is never overwritten.
func (c *nc) put(ctx context.Context, login, password, p string, data []byte, mime string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.davURL(login, p), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.SetBasicAuth(login, password)
	req.Header.Set("If-None-Match", "*")
	if mime != "" {
		req.Header.Set("Content-Type", mime)
	}
	res, err := c.http.Do(req) // #nosec G704 -- the Nextcloud server the administration set
	if err != nil {
		return err
	}
	_ = res.Body.Close()
	if res.StatusCode == http.StatusPreconditionFailed {
		return errExists
	}
	return davStatus(res.StatusCode, http.StatusCreated, http.StatusNoContent)
}

var (
	errExists  = errors.New("a file with this name exists")
	errDenied  = errors.New("Nextcloud refused the app password")
	errMissing = errors.New("not found in Nextcloud")
	// errForeign: the finished sign-in names another server than the
	// configured one (never taken: the app password would be of a server
	// the administration did not choose).
	errForeign = errors.New("the sign-in belongs to another server")
)

func davStatus(got int, want ...int) error {
	for _, w := range want {
		if got == w {
			return nil
		}
	}
	switch got {
	case http.StatusUnauthorized:
		return errDenied
	case http.StatusNotFound:
		return errMissing
	}
	return fmt.Errorf("Nextcloud answered %d", got)
}

// status checks that the address is a Nextcloud that is installed.
func (c *nc) status(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/status.php", nil)
	if err != nil {
		return "", err
	}
	res, err := c.http.Do(req) // #nosec G704 -- the Nextcloud server the administration set
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var s struct {
		Installed   bool   `json:"installed"`
		Maintenance bool   `json:"maintenance"`
		Version     string `json:"versionstring"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&s) != nil || !s.Installed || s.Maintenance {
		return "", fmt.Errorf("no ready Nextcloud at this address (%d)", res.StatusCode)
	}
	return s.Version, nil
}
