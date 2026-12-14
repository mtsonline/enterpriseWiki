package server_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKResources: what a plugin's manifest asks for (resources) is
// enforced on the real process: it runs with the memory it asked for,
// less than the wiki's limit, and requests larger than it accepts are
// refused by the wiki before they reach it (sdk/examples/hello: 512 MB,
// requests up to 4 KB).
func TestSDKResources(t *testing.T) {
	program := filepath.Join(t.TempDir(), "hello")
	build := exec.Command("go", "build", "-o", program, "./examples/hello")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	manifest, err := filepath.Abs("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)

	// a small request reaches the plugin (and is checked by its schema);
	// one larger than 4 KB never does
	admin.must("POST", "/api/v1/x/example.hello/echo", map[string]string{"text": "hi"}, nil, 200)
	admin.must("POST", "/api/v1/x/example.hello/echo", map[string]string{"text": strings.Repeat("x", 101)}, nil, 400)
	admin.must("POST", "/api/v1/x/example.hello/echo", map[string]string{"text": strings.Repeat("x", 5000)}, nil, 413)

	// the process runs with the memory the manifest asked for
	var list struct {
		Plugins []struct {
			ID     string `json:"id"`
			Status *struct {
				PID int `json:"pid"`
			} `json:"status"`
		} `json:"plugins"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk", nil, &list, 200)
	if len(list.Plugins) != 1 || list.Plugins[0].Status == nil || list.Plugins[0].Status.PID == 0 {
		t.Fatalf("the running plugin: %+v", list.Plugins)
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/limits", list.Plugins[0].Status.PID))
	if err != nil {
		t.Skipf("the limits of a process cannot be read here: %v", err)
	}
	want := fmt.Sprint(512 << 20)
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "Max data size") {
			if f := strings.Fields(line); len(f) < 5 || f[3] != want {
				t.Fatalf("memory of the plugin: %q, want %s bytes", line, want)
			}
			return
		}
	}
	t.Fatalf("no limit of the data size in %s", raw)
}
