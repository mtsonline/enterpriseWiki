package sdkplugins

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Files in requests to actions: a property of the body whose schema says
// "x-ewiki-file": {"accept": [".csv", "text/csv"]} takes one file, as the
// object {"name", "type", "data"} (data in Base64), for example from the
// file field of a form of a plugin view. The host checks it before the
// plugin sees it: the shape, the name, a type the action accepts, content
// that fits its type, and the upload scanners of the wiki (FileValue is
// what the server hands to them). Its size is bounded by the limit of the
// request (safety.body_limit).

// maxAccept bounds the entries of an accept list.
const maxAccept = 20

// maxFileName bounds the characters of the name of a file in a request.
const maxFileName = 255

var (
	acceptExtRe  = regexp.MustCompile(`^\.[a-z0-9]{1,16}$`)
	acceptMimeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9!#$&^_.+-]{0,63}/([a-z0-9][a-z0-9!#$&^_.+-]{0,99}|\*)$`)
)

// fileSpec is a property of the body of an action that takes a file.
type fileSpec struct {
	name   string
	accept []string // extensions (".csv") and types ("text/csv", "image/*"); empty: any
}

// compileFiles reads the file properties of a body schema (top level only).
func compileFiles(schema string) ([]fileSpec, error) {
	if strings.TrimSpace(schema) == "" {
		return nil, nil
	}
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal([]byte(schema), &doc); err != nil {
		return nil, err
	}
	var out []fileSpec
	for name, raw := range doc.Properties {
		var p struct {
			File *struct {
				Accept []string `json:"accept"`
			} `json:"x-ewiki-file"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || p.File == nil {
			continue
		}
		if len(p.File.Accept) > maxAccept {
			return nil, fmt.Errorf("the file %s accepts at most %d types", name, maxAccept)
		}
		for _, a := range p.File.Accept {
			if !acceptExtRe.MatchString(a) && !acceptMimeRe.MatchString(a) {
				return nil, fmt.Errorf("the file %s: %q is neither an extension (.csv) nor a type (text/csv) in lower case", name, a)
			}
		}
		out = append(out, fileSpec{name: name, accept: p.File.Accept})
	}
	slices.SortFunc(out, func(a, b fileSpec) int { return strings.Compare(a.name, b.name) })
	return out, nil
}

// FileValue is a file of a request, checked: the name of the property,
// the file's name and type, and its content.
type FileValue struct {
	Field string
	Name  string
	Type  string
	Data  []byte
}

// Files checks the files of a request body that passed Check and returns
// them for the upload scanners. An absent or null property is no file.
func (mt *Match) Files(body []byte) ([]FileValue, error) {
	if len(mt.act.files) == 0 {
		return nil, nil
	}
	var props map[string]json.RawMessage
	if err := json.Unmarshal(body, &props); err != nil {
		return nil, errors.New("body: not an object")
	}
	var out []FileValue
	for _, spec := range mt.act.files {
		raw, ok := props[spec.name]
		if !ok || string(bytes.TrimSpace(raw)) == "null" {
			continue
		}
		f, err := readFile(spec, raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", spec.name, err)
		}
		out = append(out, f)
	}
	return out, nil
}

// readFile checks one file value against its property.
func readFile(spec fileSpec, raw json.RawMessage) (FileValue, error) {
	var in struct {
		Name string `json:"name"`
		Type string `json:"type"`
		Data string `json:"data"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return FileValue{}, errors.New(`a file is {"name", "type", "data"}`)
	}
	if !fileNameOK(in.Name) {
		return FileValue{}, errors.New("the name of the file is not a plain name of a file")
	}
	typ, _, err := mime.ParseMediaType(in.Type)
	if err != nil || len(in.Type) > 100 {
		return FileValue{}, errors.New("the type of the file is not a media type")
	}
	data, err := base64.StdEncoding.DecodeString(in.Data)
	if err != nil || len(data) == 0 {
		return FileValue{}, errors.New("the file is empty or not in Base64")
	}
	ext := strings.ToLower(path.Ext(in.Name))
	if !accepted(spec.accept, ext, typ) {
		return FileValue{}, fmt.Errorf("the file is not of a type this action takes (%s)", strings.Join(spec.accept, ", "))
	}
	if !contentFits(typ, data) {
		return FileValue{}, errors.New("the content of the file does not fit its type")
	}
	return FileValue{Field: spec.name, Name: in.Name, Type: typ, Data: data}, nil
}

// fileNameOK: 1 to 255 characters, no directory, no control characters.
func fileNameOK(s string) bool {
	if s == "" || s == "." || s == ".." || !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxFileName {
		return false
	}
	for _, r := range s {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// accepted: the extension or the type is in the list (a type also as
// "image/*"); an empty list takes any file.
func accepted(accept []string, ext, typ string) bool {
	if len(accept) == 0 {
		return true
	}
	major, _, _ := strings.Cut(typ, "/")
	for _, a := range accept {
		if a == ext || a == typ || a == major+"/*" {
			return true
		}
	}
	return false
}

// contentFits compares the declared type with what the content looks like
// (http.DetectContentType, the WHATWG sniffing rules): a text must look
// like text, and content of a known other kind must have the same major
// type (an image is not sent as a document). Content that cannot be told
// apart (application/octet-stream) fits every type but text.
func contentFits(typ string, data []byte) bool {
	sniffed, _, _ := mime.ParseMediaType(http.DetectContentType(data))
	major, _, _ := strings.Cut(typ, "/")
	sMajor, _, _ := strings.Cut(sniffed, "/")
	switch {
	case major == "text":
		return sMajor == "text" && sniffed != "text/html" && sniffed != "text/xml" || typ == sniffed
	case sniffed == "application/octet-stream":
		return true
	case sMajor == "text":
		// plain text sent as a document type (a vCard as text/vcard is
		// text; JSON, CSV as application/…): text is harmless
		return true
	default:
		return sMajor == major
	}
}
