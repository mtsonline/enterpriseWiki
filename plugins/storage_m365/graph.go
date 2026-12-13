package storage_m365

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The parts of Microsoft Graph used here, always with the delegated token
// of the person (so Microsoft applies the person's own rights):
//
//   - /me: who signed in;
//   - /me/drive, /me/followedSites, /sites/{id}/drives: where files are;
//   - /drives/{id}/items/{id}/children: the content of a folder;
//   - the download address of a file (a short-lived address of SharePoint
//     that needs no token);
//   - uploads that never replace a file (conflictBehavior=fail), small ones
//     in one request, larger ones in an upload session.

// graph talks to Microsoft Graph.
type graph struct {
	base     string // https://graph.microsoft.com/v1.0
	insecure bool   // http:// allowed (test systems only)
	http     *http.Client
}

var (
	errDenied   = errors.New("Microsoft refused the sign-in of the wiki")
	errMissing  = errors.New("not found in OneDrive or SharePoint")
	errExists   = errors.New("a file with this name exists")
	errNotAFile = errors.New("this is a folder, not a file")
)

// reID is what IDs of Graph look like (sites: "host,guid,guid"; drives:
// "b!…"; items: letters, digits and "!"). Anything else is refused before
// it becomes part of an address.
var reID = regexp.MustCompile(`^[A-Za-z0-9!_\-.,]{1,400}$`)

func validID(s string) bool { return reID.MatchString(s) }

// graphError reads the error answer of Graph.
func graphError(res *http.Response) error {
	var e struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&e)
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return errDenied
	case res.StatusCode == http.StatusNotFound:
		return errMissing
	case res.StatusCode == http.StatusConflict || e.Error.Code == "nameAlreadyExists":
		return errExists
	case res.StatusCode == http.StatusForbidden:
		return fmt.Errorf("Microsoft denied access (%s)", e.Error.Code)
	}
	return fmt.Errorf("Microsoft Graph answered %d %s", res.StatusCode, e.Error.Code)
}

// do sends a request to Graph with the token; out (if not nil) gets the
// JSON answer.
func (g *graph) do(ctx context.Context, token, method, path string, body io.Reader, contentType string, out any) error {
	u := path
	if !strings.HasPrefix(path, g.base+"/") {
		u = g.base + path
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body) // #nosec G704 -- always below the Graph address the administration set (see above)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := g.http.Do(req) // #nosec G704 -- Microsoft Graph at the address the administration set
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return graphError(res)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(out)
}

// me is the signed-in Microsoft account.
type me struct {
	ID          string `json:"id"`
	UPN         string `json:"userPrincipalName"`
	DisplayName string `json:"displayName"`
}

func (g *graph) me(ctx context.Context, token string) (*me, error) {
	var m me
	if err := g.do(ctx, token, http.MethodGet, "/me?$select=id,userPrincipalName,displayName", nil, "", &m); err != nil {
		return nil, err
	}
	if m.ID == "" || m.UPN == "" {
		return nil, errors.New("Microsoft Graph did not name the account")
	}
	return &m, nil
}

// Entry is a place, a folder or a file. Places (the own OneDrive, a site,
// a library of a site) and folders have a location to open; files have a
// location to take.
type Entry struct {
	Name     string     `json:"name"`
	Kind     string     `json:"kind"` // drive, site, folder, file
	Location string     `json:"location"`
	Size     int64      `json:"size,omitempty"`
	Mime     string     `json:"mime,omitempty"`
	Modified *time.Time `json:"modified,omitempty"`
}

// A location names what to list or take:
//
//	""                  the start: the own OneDrive and the followed sites
//	site:SITE           the libraries of a site
//	drive:DRIVE         the top folder of a library
//	drive:DRIVE:ITEM    a folder or a file of a library
type location struct {
	site, drive, item string
}

func parseLocation(s string) (location, error) {
	if s == "" {
		return location{}, nil
	}
	parts := strings.Split(s, ":")
	switch {
	case len(parts) == 2 && parts[0] == "site" && validID(parts[1]):
		return location{site: parts[1]}, nil
	case len(parts) == 2 && parts[0] == "drive" && validID(parts[1]):
		return location{drive: parts[1]}, nil
	case len(parts) == 3 && parts[0] == "drive" && validID(parts[1]) && validID(parts[2]):
		return location{drive: parts[1], item: parts[2]}, nil
	}
	return location{}, errors.New("invalid location")
}

// itemPath is the address of the item (or the top folder) of a library.
func (l location) itemPath() string {
	p := "/drives/" + url.PathEscape(l.drive)
	if l.item == "" {
		return p + "/root"
	}
	return p + "/items/" + url.PathEscape(l.item)
}

// driveItem is an item as Graph describes it.
type driveItem struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Size     int64      `json:"size"`
	Modified *time.Time `json:"lastModifiedDateTime"`
	Folder   *struct{}  `json:"folder"`
	File     *struct {
		MimeType string `json:"mimeType"`
	} `json:"file"`
	Download string `json:"@microsoft.graph.downloadUrl"`
}

// list returns what is at a location, at most max entries.
func (g *graph) list(ctx context.Context, token string, l location, max int) ([]Entry, error) {
	var out []Entry
	switch {
	case l.drive == "" && l.site == "":
		var d struct {
			ID string `json:"id"`
		}
		if err := g.do(ctx, token, http.MethodGet, "/me/drive?$select=id", nil, "", &d); err != nil && !errors.Is(err, errMissing) {
			return nil, err
		}
		if validID(d.ID) {
			out = append(out, Entry{Name: "OneDrive", Kind: "drive", Location: "drive:" + d.ID})
		}
		var sites []struct {
			ID   string `json:"id"`
			Name string `json:"displayName"`
		}
		if err := g.pages(ctx, token, "/me/followedSites?$select=id,displayName", max, func(raw json.RawMessage) error {
			var s struct {
				ID   string `json:"id"`
				Name string `json:"displayName"`
			}
			if err := json.Unmarshal(raw, &s); err != nil {
				return err
			}
			sites = append(sites, s)
			return nil
		}); err != nil {
			return nil, err
		}
		for _, s := range sites {
			if validID(s.ID) && len(out) < max {
				out = append(out, Entry{Name: s.Name, Kind: "site", Location: "site:" + s.ID})
			}
		}
		return out, nil
	case l.site != "":
		err := g.pages(ctx, token, "/sites/"+url.PathEscape(l.site)+"/drives?$select=id,name", max, func(raw json.RawMessage) error {
			var d struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			}
			if err := json.Unmarshal(raw, &d); err != nil {
				return err
			}
			if validID(d.ID) {
				out = append(out, Entry{Name: d.Name, Kind: "drive", Location: "drive:" + d.ID})
			}
			return nil
		})
		return out, err
	}
	err := g.pages(ctx, token, l.itemPath()+"/children?$select=id,name,size,file,folder,lastModifiedDateTime&$top=200", max, func(raw json.RawMessage) error {
		var it driveItem
		if err := json.Unmarshal(raw, &it); err != nil {
			return err
		}
		if !validID(it.ID) {
			return nil
		}
		e := Entry{Name: it.Name, Location: "drive:" + l.drive + ":" + it.ID, Modified: it.Modified}
		switch {
		case it.Folder != nil:
			e.Kind = "folder"
		case it.File != nil:
			e.Kind, e.Size, e.Mime = "file", it.Size, it.File.MimeType
		default:
			return nil // notebooks, packages: neither to open nor to take
		}
		out = append(out, e)
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Kind == "folder") != (out[j].Kind == "folder") {
			return out[i].Kind == "folder"
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, err
}

// pages reads a collection of Graph, following @odata.nextLink (only to
// Graph itself) until max values.
func (g *graph) pages(ctx context.Context, token, path string, max int, each func(json.RawMessage) error) error {
	n := 0
	for path != "" && n < max {
		var page struct {
			Value []json.RawMessage `json:"value"`
			Next  string            `json:"@odata.nextLink"`
		}
		if err := g.do(ctx, token, http.MethodGet, path, nil, "", &page); err != nil {
			return err
		}
		for _, v := range page.Value {
			if n >= max {
				break
			}
			if err := each(v); err != nil {
				return err
			}
			n++
		}
		path = ""
		if page.Next != "" && strings.HasPrefix(page.Next, g.base+"/") {
			path = page.Next
		}
	}
	return nil
}

// download opens a file (the caller closes it) and returns its name.
func (g *graph) download(ctx context.Context, token string, l location) (string, io.ReadCloser, error) {
	if l.item == "" {
		return "", nil, errNotAFile
	}
	var it driveItem
	if err := g.do(ctx, token, http.MethodGet, l.itemPath()+"?$select=id,name,size,file,@microsoft.graph.downloadUrl", nil, "", &it); err != nil {
		return "", nil, err
	}
	if it.File == nil || it.Download == "" {
		return "", nil, errNotAFile
	}
	low := strings.ToLower(it.Download)
	if !strings.HasPrefix(low, "https://") && !(g.insecure && strings.HasPrefix(low, "http://")) {
		return "", nil, errors.New("Microsoft Graph gave a download address without https")
	}
	// the download address carries its own short-lived authorization: the
	// token of the person is not sent there
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, it.Download, nil)
	if err != nil {
		return "", nil, err
	}
	res, err := g.http.Do(req) // #nosec G704 -- the download address Graph gave for the file
	if err != nil {
		return "", nil, err
	}
	if res.StatusCode != http.StatusOK {
		_ = res.Body.Close()
		return "", nil, fmt.Errorf("the download answered %d", res.StatusCode)
	}
	return it.Name, res.Body, nil
}

// simpleUploadMax: files up to this size go in one request; larger ones
// in an upload session (Microsoft recommends sessions above 4 MiB).
const simpleUploadMax = 4 << 20

// chunkSize of an upload session: a multiple of 320 KiB, as Graph requires.
const chunkSize = 32 * 320 << 10

// safeName makes a file name that OneDrive and SharePoint accept.
func safeName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`"*:<>?/\|#%`, r) {
			return '_'
		}
		return r
	}, strings.TrimSpace(name))
	name = strings.Trim(name, ". ")
	if name == "" {
		name = "file"
	}
	if len(name) > 200 {
		name = name[:200]
	}
	return name
}

// upload writes a new file into the folder l; an existing file is never
// replaced (conflictBehavior=fail). It returns the name in OneDrive or
// SharePoint.
func (g *graph) upload(ctx context.Context, token string, l location, name string, data []byte, mime string) (string, error) {
	if l.drive == "" {
		return "", errors.New("choose a library or a folder")
	}
	name = safeName(name)
	target := l.itemPath() + ":/" + url.PathEscape(name) + ":"
	if len(data) <= simpleUploadMax {
		var it driveItem
		if mime == "" {
			mime = "application/octet-stream"
		}
		if err := g.do(ctx, token, http.MethodPut, target+"/content?@microsoft.graph.conflictBehavior=fail", bytes.NewReader(data), mime, &it); err != nil {
			return "", err
		}
		return it.Name, nil
	}
	var session struct {
		URL string `json:"uploadUrl"`
	}
	body := `{"item":{"@microsoft.graph.conflictBehavior":"fail"}}`
	if err := g.do(ctx, token, http.MethodPost, target+"/createUploadSession", strings.NewReader(body), "application/json", &session); err != nil {
		return "", err
	}
	low := strings.ToLower(session.URL)
	if !strings.HasPrefix(low, "https://") && !(g.insecure && strings.HasPrefix(low, "http://")) {
		return "", errors.New("Microsoft Graph gave an upload address without https")
	}
	for off := 0; off < len(data); off += chunkSize {
		end := min(off+chunkSize, len(data))
		// the upload address carries its own authorization: no token
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, session.URL, bytes.NewReader(data[off:end]))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, end-1, len(data)))
		res, err := g.http.Do(req) // #nosec G704 -- the upload address Graph gave for this session
		if err != nil {
			return "", err
		}
		if res.StatusCode >= 300 {
			err := graphError(res)
			_ = res.Body.Close()
			g.cancel(session.URL)
			return "", err
		}
		if end == len(data) {
			var it driveItem
			err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&it)
			_ = res.Body.Close()
			if err != nil {
				return "", err
			}
			return it.Name, nil
		}
		_ = res.Body.Close()
	}
	return "", errors.New("the upload did not finish")
}

// cancel ends an upload session that failed (best effort).
func (g *graph) cancel(sessionURL string) {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if req, err := http.NewRequestWithContext(ctx, http.MethodDelete, sessionURL, nil); err == nil {
		if res, err := g.http.Do(req); err == nil { // #nosec G704 -- the upload address Graph gave for this session
			_ = res.Body.Close()
		}
	}
}
