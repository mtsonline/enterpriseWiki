package main

// An importer (serves Importer): it "reads" a source of greetings and
// delivers an import file with sdk/importfile.StreamWriter: a space with
// a page of the greeting and a text file on it. The wiki builds the file,
// checks it and imports it like an uploaded one. A greeting containing
// "BROKEN" makes the plugin send a file whose checksum is wrong, so that
// the wiki's refusal can be seen.

import (
	"context"
	"encoding/json"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/sdk/importfile"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// importForm is the form of the importer greetings.
const importForm = `{"type": "object", "additionalProperties": false, "required": ["greeting"],
  "properties": {"greeting": {"type": "string", "minLength": 1, "maxLength": 200, "title": "Greeting",
    "x-ewiki-i18n": {"de": {"title": "Gruß"}}}}}`

// Describe gives the form and the honest list of the importer.
func (h *hello) Describe(_ context.Context, req *pluginv1.ImportDescribeRequest) (*pluginv1.ImportDescribeResponse, error) {
	if req.GetImporter() != "greetings" {
		return nil, status.Error(codes.NotFound, "no such importer")
	}
	return &pluginv1.ImportDescribeResponse{Form: &pluginv1.Schema{Json: importForm},
		Covered: []string{"a space with one page of the greeting", "a text file on the page"}, NotCovered: []string{"people, comments and rights"}}, nil
}

// Import delivers the import file of the greeting.
func (h *hello) Import(req *pluginv1.ImportRequest, stream grpc.ServerStreamingServer[pluginv1.ImportItem]) error {
	if req.GetImporter() != "greetings" {
		return status.Error(codes.NotFound, "no such importer")
	}
	var in struct {
		Greeting string `json:"greeting"`
	}
	if err := json.Unmarshal([]byte(req.GetAnswersJson()), &in); err != nil || in.Greeting == "" {
		return status.Error(codes.InvalidArgument, "the answers have no greeting")
	}
	w := importfile.NewStreamWriter(stream)
	if strings.Contains(in.Greeting, "BROKEN") {
		// a file whose named checksum is not the one of its content
		return stream.Send(&pluginv1.ImportItem{Item: &pluginv1.ImportItem_Blob{Blob: &pluginv1.ImportBlob{Data: []byte("x"), Last: true, Sha256: strings.Repeat("0", 64)}}})
	}
	sum, size, err := w.AddFile(strings.NewReader(in.Greeting + "\n"))
	if err != nil {
		return err
	}
	page := &importfile.Body{Format: importfile.FormatMarkdown, Source: in.Greeting + "\n"}
	for _, l := range []importfile.Line{
		{Kind: "category", Ref: "c-1", Title: "Greetings"},
		{Kind: "element", Ref: "e-1", Category: "c-1", Type: "core.html", StartPage: true, CreatedAt: "2026-01-01T00:00:00Z"},
		{Kind: "revision", Element: "e-1", Number: 1, Lang: "en", Title: "Greeting", Body: page, At: "2026-01-01T00:00:00Z"},
		{Kind: "file", Ref: "f-1", Element: "e-1", Name: "greeting.txt", MediaType: "text/plain", Versions: []importfile.FileVersion{{Number: 1, SHA256: sum, Bytes: size}}},
	} {
		if err := w.Add(&l); err != nil {
			return err
		}
	}
	if err := w.Progress(1, 1, "done"); err != nil {
		return err
	}
	if err := w.Warn("greeting-rights", "the rights of the source are not delivered (example)"); err != nil {
		return err
	}
	return w.Close(&importfile.Manifest{Tool: importfile.Tool{Name: "example.hello", Version: "1"}, Source: map[string]string{"system": "hello-greetings"},
		Needs: []string{"type:core.html"}}, []byte(`{}`))
}
