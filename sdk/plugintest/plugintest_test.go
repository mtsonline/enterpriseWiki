package plugintest

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// buildHello builds the example plugin hello into a directory of the test.
func buildHello(t *testing.T) (program string, manifestYAML []byte) {
	t.Helper()
	program = filepath.Join(t.TempDir(), "example.hello")
	cmd := exec.Command("go", "build", "-o", program, "../examples/hello")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, b)
	}
	raw, err := os.ReadFile("../examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return program, raw
}

// TestHelloRuns: the example plugin starts with the handshake, reports OK
// after Start, answers its actions for the person who asks and ends when
// its standard input is closed.
func TestHelloRuns(t *testing.T) {
	program, raw := buildHello(t)
	ctx := context.Background()
	p, err := Start(ctx, program, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.Client.Start(ctx, &pluginv1.StartRequest{}); err != nil {
		t.Fatal(err)
	}
	if res, err := p.Client.Ping(ctx, &pluginv1.PingRequest{}); err != nil || res.GetState() != pluginv1.PingResponse_STATE_OK {
		t.Fatalf("ping: %v %v", res, err)
	}
	res, err := p.Do(ctx, "GET", "greeting", "", nil, Person("anna"))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Hello string `json:"hello"`
	}
	if res.Status != 200 || json.Unmarshal(res.Body, &out) != nil || out.Hello != "anna" {
		t.Fatalf("GET greeting: %d %s", res.Status, res.Body)
	}
	// a body larger than one chunk arrives whole
	text := strings.Repeat("x", 100<<10)
	body, _ := json.Marshal(map[string]string{"text": text})
	if res, err := p.Do(ctx, "POST", "echo", "", body, Person("anna")); err != nil || res.Status != 200 || !strings.Contains(string(res.Body), text) {
		t.Fatalf("POST echo: %v %v", res, err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("the end: %v", err)
	}
}

// TestHandshakeRefused: a manifest other than the one the program was
// built with is refused, like the wiki refuses it.
func TestHandshakeRefused(t *testing.T) {
	program, raw := buildHello(t)
	other := []byte(strings.Replace(string(raw), "version: 1.0.0", "version: 1.0.1", 1))
	if p, err := Start(context.Background(), program, other); err == nil {
		_ = p.Close()
		t.Fatal("a plugin with another manifest was started")
	}
}

// TestCallsNeedTheSession: a call without the session of the handshake,
// or with another one, is refused by the plugin.
func TestCallsNeedTheSession(t *testing.T) {
	program, raw := buildHello(t)
	ctx := context.Background()
	p, err := Start(ctx, program, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	conn, err := grpc.NewClient("unix://"+filepath.Join(p.dir, "p"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := pluginv1.NewPluginClient(conn)
	for name, cctx := range map[string]context.Context{
		"no session":    ctx,
		"wrong session": metadata.AppendToOutgoingContext(ctx, plugin.SessionHeader, "wrong"),
	} {
		if _, err := c.Ping(cctx, &pluginv1.PingRequest{}); status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s: %v", name, err)
		}
	}
}
