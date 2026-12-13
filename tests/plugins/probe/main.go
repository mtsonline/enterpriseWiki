// Command probe is a test plugin that tries what its sandbox must forbid:
// reading files of others, the network, the runner's socket, signals. The
// test of the runner in Docker Compose (scripts/test-docker-runner.sh)
// calls it through the wiki and expects every attempt to fail.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"syscall"
	"time"

	"google.golang.org/grpc"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

//go:embed plugin.yaml
var manifest []byte

type probe struct {
	pluginv1.UnimplementedPluginServer
}

func (probe) Start(context.Context, *pluginv1.StartRequest) (*pluginv1.StartResponse, error) {
	return &pluginv1.StartResponse{}, nil
}

func (probe) Stop(context.Context, *pluginv1.StopRequest) (*pluginv1.StopResponse, error) {
	return &pluginv1.StopResponse{}, nil
}

func (probe) Ping(context.Context, *pluginv1.PingRequest) (*pluginv1.PingResponse, error) {
	return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_OK}, nil
}

func (probe) HandleHTTP(s grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart]) error {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /probe", func(w http.ResponseWriter, r *http.Request) {
		out, err := try(r.URL.Query().Get("op"), r.URL.Query().Get("target"))
		res := map[string]string{"out": out}
		if err != nil {
			res["err"] = err.Error()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	})
	return plugin.ServeHTTP(s, mux)
}

// try does one thing and reports its result or error.
func try(op, target string) (string, error) {
	switch op {
	case "whoami":
		return fmt.Sprintf("uid=%d gid=%d", os.Getuid(), os.Getgid()), nil
	case "read":
		b, err := os.ReadFile(target) // #nosec G304 G703 -- a test plugin that probes its sandbox: reading anywhere must fail
		return strconv.Itoa(len(b)), err
	case "tcp", "udp", "unix":
		c, err := net.DialTimeout(op, target, 3*time.Second) // #nosec G704 -- a test plugin that probes its sandbox: reaching out must fail
		if err != nil {
			return "", err
		}
		defer c.Close()
		if op == "udp" {
			_, err = c.Write([]byte("leak"))
		}
		return "connected", err
	case "runner":
		// the runner's socket: it must refuse a plugin (another user than the wiki)
		cl := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", target)
			}}}
		res, err := cl.Get("http://runner/v1/status")
		if err != nil {
			return "", err
		}
		_ = res.Body.Close()
		return strconv.Itoa(res.StatusCode), nil
	case "signal":
		pid, _ := strconv.Atoi(target)
		return "", syscall.Kill(pid, syscall.SIGCONT)
	}
	return "", fmt.Errorf("unknown op %q", op)
}

func main() {
	err := plugin.Serve(plugin.Info{ID: "test.probe", Version: "1.0.0", Manifest: manifest},
		func(*plugin.Host) pluginv1.PluginServer { return probe{} })
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
