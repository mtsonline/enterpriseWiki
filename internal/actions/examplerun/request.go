package examplerun

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/actions"
)

// Request is an example filled in: the path with its parameters, the
// query, a body (JSON, or another text with Upload.RawType) and an upload.
type Request struct {
	Path   string
	Query  map[string]string
	Body   string
	Upload *Upload
}

// Upload is the multipart body of an example, or with RawType only the
// type of a body that is not JSON (body_type).
type Upload struct {
	Form    [][2]string
	Files   []File
	RawType string
}

// File is one file of an upload.
type File struct {
	Field, Name, ContentType string
	Data                     []byte
}

// Encode builds the multipart body (text fields first, then files) and
// its content type.
func (u *Upload) Encode() ([]byte, string) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, f := range u.Form {
		_ = w.WriteField(f[0], f[1])
	}
	for _, f := range u.Files {
		hdr := textproto.MIMEHeader{}
		hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, f.Field, f.Name))
		ct := f.ContentType
		if ct == "" {
			ct = "application/octet-stream"
		}
		hdr.Set("Content-Type", ct)
		part, _ := w.CreatePart(hdr)
		_, _ = part.Write(f.Data)
	}
	_ = w.Close()
	return buf.Bytes(), w.FormDataContentType()
}

// Build fills in the request of example ex of action a; fill replaces the
// placeholders in each value.
func Build(a actions.Action, ex actions.Example, fill func(string) (string, error)) (Request, error) {
	req := Request{Path: a.FullPath(), Query: map[string]string{}}
	if ex.PathParamsJSON != "" {
		s, err := fill(ex.PathParamsJSON)
		if err != nil {
			return req, err
		}
		var pp map[string]any
		if err := json.Unmarshal([]byte(s), &pp); err != nil {
			return req, fmt.Errorf("path_params_json: %w", err)
		}
		for k, v := range pp {
			req.Path = strings.Replace(req.Path, "{"+k+"}", fmt.Sprint(v), 1)
			req.Path = strings.Replace(req.Path, "{"+k+"...}", fmt.Sprint(v), 1) // a wildcard of the rest of the path
		}
	}
	if strings.Contains(req.Path, "{") {
		return req, fmt.Errorf("path %s: a path parameter has no value", req.Path)
	}
	if ex.QueryJSON != "" {
		s, err := fill(ex.QueryJSON)
		if err != nil {
			return req, err
		}
		var q map[string]any
		if err := json.Unmarshal([]byte(s), &q); err != nil {
			return req, fmt.Errorf("query_json: %w", err)
		}
		for k, v := range q {
			req.Query[k] = fmt.Sprint(v)
		}
	}
	if ex.BodyJSON != "" {
		s, err := fill(ex.BodyJSON)
		if err != nil {
			return req, err
		}
		if !json.Valid([]byte(s)) {
			return req, fmt.Errorf("body_json is not valid JSON after filling in: %s", s)
		}
		req.Body = s
	}
	if ex.BodyText != "" { // not JSON (e.g. JSON Lines of an export)
		s, err := fill(ex.BodyText)
		if err != nil {
			return req, err
		}
		req.Body = s
		if ex.BodyType != "" {
			req.Upload = &Upload{RawType: ex.BodyType}
		}
	}
	if len(ex.Form) > 0 || len(ex.Files) > 0 {
		up := &Upload{}
		for _, f := range ex.Form {
			v, err := fill(f.Value)
			if err != nil {
				return req, err
			}
			up.Form = append(up.Form, [2]string{f.Name, v})
		}
		for _, f := range ex.Files {
			data := []byte(f.Text)
			if f.Base64 != "" {
				b, err := base64.StdEncoding.DecodeString(f.Base64)
				if err != nil {
					return req, fmt.Errorf("file %s: base64: %w", f.Name, err)
				}
				data = b
			}
			up.Files = append(up.Files, File{Field: f.Field, Name: f.Name, ContentType: f.ContentType, Data: data})
		}
		req.Upload = up
	}
	return req, nil
}

// PathValue reads the value of parameter name from path, filled in from
// the template tmpl.
func PathValue(tmpl, path, name string) string {
	ts, ps := strings.Split(tmpl, "/"), strings.Split(path, "/")
	for i, s := range ts {
		if s == "{"+name+"}" && i < len(ps) {
			return ps[i]
		}
		if s == "{"+name+"...}" && i < len(ps) { // the rest of the path
			return strings.Join(ps[i:], "/")
		}
	}
	return ""
}

// CategoryValue is the value of the parameter a category-scoped permission
// is checked on (category_param; "element:NAME" names an element, whose
// category counts): from the path, the query or the body.
func CategoryValue(a actions.Action, req Request) (value string, element bool, err error) {
	param := ""
	if a.Permission != nil {
		param = a.Permission.CategoryParam
	}
	name, element := strings.CutPrefix(param, "element:")
	v := PathValue(a.FullPath(), req.Path, name)
	if v == "" {
		v = req.Query[name]
	}
	if v == "" && req.Body != "" {
		var b map[string]any
		_ = json.Unmarshal([]byte(req.Body), &b)
		if x, ok := b[name]; ok {
			v = fmt.Sprint(x)
		}
	}
	if v == "" {
		return "", element, fmt.Errorf("%s: no value for the category parameter %s", a.ID, param)
	}
	return v, element, nil
}

// CLIArgs are the arguments of the command generated for a (path
// parameters, query, body, upload). Bodies that are not JSON and files go
// through files below dir.
func CLIArgs(a actions.Action, req Request, dir string) ([]string, error) {
	var args []string
	for _, name := range a.PathParamNames() {
		args = append(args, "--"+name, PathValue(a.FullPath(), req.Path, name))
	}
	for k, v := range req.Query {
		if a.Query == nil {
			args = append(args, "--query", k+"="+v)
		} else {
			args = append(args, "--"+k, v)
		}
	}
	if req.Body != "" {
		if json.Valid([]byte(req.Body)) {
			args = append(args, "--json", req.Body)
		} else { // the command line takes other bodies from a file
			p := filepath.Join(dir, "body")
			if err := os.WriteFile(p, []byte(req.Body), 0o600); err != nil {
				return nil, err
			}
			args = append(args, "--json", "@"+p)
		}
	}
	if up := req.Upload; up != nil && up.RawType == "" {
		for _, f := range up.Form {
			args = append(args, "--form", f[0]+"="+f[1])
		}
		for i, f := range up.Files {
			sub := filepath.Join(dir, fmt.Sprint(i))
			if err := os.MkdirAll(sub, 0o700); err != nil {
				return nil, err
			}
			p := filepath.Join(sub, filepath.Base(f.Name))
			if err := os.WriteFile(p, f.Data, 0o600); err != nil {
				return nil, err
			}
			args = append(args, "--file", f.Field+"=@"+p)
		}
	}
	return args, nil
}
