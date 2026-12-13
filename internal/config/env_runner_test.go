package config

import "testing"

// TestRunnerFromEnv: Docker Compose names the runner in the environment;
// config.yaml wins, and relative paths are ignored.
func TestRunnerFromEnv(t *testing.T) {
	t.Setenv("EWIKI_PLUGIN_RUNNER_SOCKET", "/plugins/run/runner.sock")
	t.Setenv("EWIKI_PLUGIN_RUNNER_SECRET_FILE", "/plugins/runner.secret")
	t.Setenv("EWIKI_PLUGIN_RUNNER_DATA", "/plugins/data")
	c := &Config{}
	applyEnv(c)
	if c.Plugins.Runner != (PluginRunner{Socket: "/plugins/run/runner.sock", SecretFile: "/plugins/runner.secret", Data: "/plugins/data"}) {
		t.Fatalf("runner %+v", c.Plugins.Runner)
	}
	fixed := PluginRunner{Socket: "/a", SecretFile: "/b", Data: "/c"}
	c = &Config{}
	c.Plugins.Runner = fixed
	applyEnv(c)
	if c.Plugins.Runner != fixed {
		t.Fatalf("config.yaml lost: %+v", c.Plugins.Runner)
	}
	t.Setenv("EWIKI_PLUGIN_RUNNER_DATA", "data")
	c = &Config{}
	applyEnv(c)
	if c.Plugins.Runner != (PluginRunner{}) {
		t.Fatalf("a relative path was taken: %+v", c.Plugins.Runner)
	}
}
