// Command hello is the smallest SDK plugin of Enterprise Wiki: it answers
// the handshake, starts, stops, reports that it lives (Ping) and has one
// action, GET greeting, served by an ordinary http.Handler. It is the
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
