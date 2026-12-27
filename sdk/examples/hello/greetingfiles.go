package main

// Greetings kept as text files in the plugin's own file area (capability
// files@1, grants files.read and files.write): stored, read, listed,
// deleted and offered to the browser through a short-lived link. The wiki
// checks every file as an upload before it stores it.

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// greetingName is the name of a greeting file (without folder and ending).
var greetingName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// greetingPath is where the greeting name lies in the file area.
func greetingPath(name string) string { return "greetings/" + name + ".txt" }

// fileJSON is a file of the area as the actions answer it.
func fileJSON(f *pluginv1.FileInfo) map[string]any {
	return map[string]any{"path": f.GetPath(), "size": f.GetSize(), "sha256": hex.EncodeToString(f.GetSha256()), "content_type": f.GetContentType()}
}

// hostError answers an error of the host: not found as 404, a missing
// grant as 403, a refused file or a full area as 400 with the reason,
// anything else as 502.
func hostError(w http.ResponseWriter, err error) {
	switch status.Code(err) {
	case codes.NotFound:
		http.Error(w, "no such greeting", http.StatusNotFound)
	case codes.PermissionDenied:
		http.Error(w, "the administrator did not allow the plugin its file area", http.StatusForbidden)
	case codes.InvalidArgument, codes.FailedPrecondition, codes.ResourceExhausted, codes.AlreadyExists, codes.Aborted:
		http.Error(w, status.Convert(err).Message(), http.StatusBadRequest)
	default:
		http.Error(w, "the host did not answer: "+status.Code(err).String(), http.StatusBadGateway)
	}
}

// routeGreetingFiles adds the actions of the greeting files.
func (h *hello) routeGreetingFiles(mux *http.ServeMux) {
	name := func(w http.ResponseWriter, r *http.Request) (string, bool) {
		n := r.PathValue("name")
		if !greetingName.MatchString(n) {
			http.Error(w, "invalid name", http.StatusBadRequest)
			return "", false
		}
		return n, true
	}
	mux.HandleFunc("PUT /files/{name}", func(w http.ResponseWriter, r *http.Request) {
		n, ok := name(w, r)
		if !ok {
			return
		}
		var in struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&in); err != nil || in.Text == "" {
			http.Error(w, "text is missing", http.StatusBadRequest)
			return
		}
		stream, err := h.host.Files.PutFile(r.Context())
		if err != nil {
			hostError(w, err)
			return
		}
		data := []byte(in.Text)
		head := &pluginv1.PutFileHead{Path: greetingPath(n), ContentType: "text/plain", Size: int64(len(data)), Scan: true}
		if err := stream.Send(&pluginv1.PutFilePart{Part: &pluginv1.PutFilePart_Head{Head: head}}); err != nil {
			hostError(w, err)
			return
		}
		if err := stream.Send(&pluginv1.PutFilePart{Part: &pluginv1.PutFilePart_Chunk{Chunk: &pluginv1.Chunk{Data: data}}}); err != nil && !errors.Is(err, io.EOF) {
			hostError(w, err)
			return
		}
		info, err := stream.CloseAndRecv()
		if err != nil {
			hostError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(fileJSON(info))
	})
	mux.HandleFunc("GET /files/{name}", func(w http.ResponseWriter, r *http.Request) {
		n, ok := name(w, r)
		if !ok {
			return
		}
		stream, err := h.host.Files.GetFile(r.Context(), &pluginv1.GetFileRequest{Path: greetingPath(n)})
		if err != nil {
			hostError(w, err)
			return
		}
		var info *pluginv1.FileInfo
		var text strings.Builder
		for {
			part, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				hostError(w, err)
				return
			}
			if i := part.GetInfo(); i != nil {
				info = i
			}
			text.Write(part.GetChunk().GetData())
		}
		out := fileJSON(info)
		out["text"] = text.String()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("DELETE /files/{name}", func(w http.ResponseWriter, r *http.Request) {
		n, ok := name(w, r)
		if !ok {
			return
		}
		if _, err := h.host.Files.DeleteFile(r.Context(), &pluginv1.DeleteFileRequest{Path: greetingPath(n)}); err != nil {
			hostError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /files", func(w http.ResponseWriter, r *http.Request) {
		res, err := h.host.Files.ListFiles(r.Context(), &pluginv1.ListFilesRequest{Prefix: "greetings/", Page: &pluginv1.PageRequest{Size: 100, Cursor: r.URL.Query().Get("cursor")}})
		if err != nil {
			hostError(w, err)
			return
		}
		files := []map[string]any{}
		for _, f := range res.GetFiles() {
			files = append(files, fileJSON(f))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"files": files, "next": res.GetPage().GetNextCursor()})
	})
	// a link for the browser of the person of the request (only theirs,
	// for a few minutes, only while the greeting stays the same)
	mux.HandleFunc("GET /files/{name}/link", func(w http.ResponseWriter, r *http.Request) {
		n, ok := name(w, r)
		if !ok {
			return
		}
		res, err := h.host.Files.FileLink(plugin.ForCall(r.Context()), &pluginv1.FileLinkRequest{Path: greetingPath(n), Download: r.URL.Query().Get("download") == "1"})
		if err != nil {
			hostError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"url": res.GetUrl(), "expires_at": res.GetExpiresAt().AsTime()})
	})
}
