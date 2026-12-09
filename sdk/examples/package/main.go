// Command package is a small SDK plugin of Enterprise Wiki that is
// installed from a package (.ewp) instead of the development mode: GET
// status answers that it runs. The tests of the wiki pack it with
// ewiki-plugin and install it through the administration.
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

type pkgPlugin struct {
	pluginv1.UnimplementedPluginServer
	started atomic.Bool
}

func (p *pkgPlugin) Start(context.Context, *pluginv1.StartRequest) (*pluginv1.StartResponse, error) {
	p.started.Store(true)
	return &pluginv1.StartResponse{}, nil
}

func (p *pkgPlugin) Stop(context.Context, *pluginv1.StopRequest) (*pluginv1.StopResponse, error) {
	p.started.Store(false)
	return &pluginv1.StopResponse{}, nil
}

func (p *pkgPlugin) Ping(context.Context, *pluginv1.PingRequest) (*pluginv1.PingResponse, error) {
	if !p.started.Load() {
		return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_DEGRADED, Message: "not started"}, nil
	}
	return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_OK}, nil
}

// HandleHTTP answers GET status with an ordinary http.Handler.
func (p *pkgPlugin) HandleHTTP(s grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart]) error {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"installed": true, "version": "1.0.0"})
	})
	return plugin.ServeHTTP(s, mux)
}

func main() {
	err := plugin.Serve(plugin.Info{ID: "example.package", Version: "1.0.0", Manifest: manifest},
		func(*plugin.Host) pluginv1.PluginServer { return &pkgPlugin{} })
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
