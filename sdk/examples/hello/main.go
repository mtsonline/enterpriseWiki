// Command hello is the smallest SDK plugin of Enterprise Wiki: it answers
// the handshake, starts, stops, reports that it lives (Ping) and serves its
// actions with an ordinary http.Handler: GET greeting (for everyone signed
// in), POST echo (with its own permission and a checked body) and a note
// to show the other methods (PUT, PATCH, DELETE). It is the
// example of the SDK and the plugin the tests of the host run as a real
// process.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"sync/atomic"

	"google.golang.org/grpc"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

//go:embed plugin.yaml
var manifest []byte

// hello is the plugin's side of the contract; what it does not answer is
// left to UnimplementedPluginServer (the host gets "unimplemented").
type hello struct {
	pluginv1.UnimplementedPluginServer
	host    *plugin.Host
	started atomic.Bool
	mu      sync.Mutex
	note    string
}

func (h *hello) Start(context.Context, *pluginv1.StartRequest) (*pluginv1.StartResponse, error) {
	h.started.Store(true)
	return &pluginv1.StartResponse{}, nil
}

func (h *hello) Stop(context.Context, *pluginv1.StopRequest) (*pluginv1.StopResponse, error) {
	h.started.Store(false)
	return &pluginv1.StopResponse{}, nil
}

func (h *hello) Ping(context.Context, *pluginv1.PingRequest) (*pluginv1.PingResponse, error) {
	if !h.started.Load() {
		return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_DEGRADED, Message: "not started"}, nil
	}
	return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_OK}, nil
}

// HandleHTTP answers the plugin's actions with an ordinary http.Handler:
// GET greeting says hello to the person who asked.
func (h *hello) HandleHTTP(s grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart]) error {
	return plugin.ServeHTTP(s, h.mux())
}

func (h *hello) mux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /greeting", func(w http.ResponseWriter, r *http.Request) {
		name := "guest"
		if c := plugin.Call(r.Context()); c.GetPrincipal().GetPerson().GetUsername() != "" {
			name = c.GetPrincipal().GetPerson().GetUsername()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"hello": name})
	})
	// POST echo: the host has checked the permission example.hello.use and
	// the body against the schema in plugin.yaml before the request arrives
	mux.HandleFunc("POST /echo", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"text": in.Text, "by": plugin.Call(r.Context()).GetPrincipal().GetPerson().GetUsername()})
	})
	// the note: PUT sets it, PATCH adds to it, DELETE clears it. It lives
	// in the memory of this process only (an example of the methods, not
	// of keeping data).
	note := func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text string `json:"text"`
		}
		if r.Method != http.MethodDelete {
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
		}
		h.mu.Lock()
		switch r.Method {
		case http.MethodPut:
			h.note = in.Text
		case http.MethodPatch:
			h.note += in.Text
		default:
			h.note = ""
		}
		text := h.note
		h.mu.Unlock()
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"note": text})
	}
	mux.HandleFunc("PUT /note", note)
	mux.HandleFunc("PATCH /note", note)
	mux.HandleFunc("DELETE /note", note)
	return mux
}

func main() {
	err := plugin.Serve(plugin.Info{ID: "example.hello", Version: "1.0.0", Manifest: manifest},
		func(h *plugin.Host) pluginv1.PluginServer { return &hello{host: h} })
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
