package app

import (
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestRunnerCheckMark: the check's mark for the runner comes only from the
// instance of a check, never from config.yaml (the check writes its
// configuration to a file and reads it again, which drops the mark).
func TestRunnerCheckMark(t *testing.T) {
	var r config.PluginRunner
	if err := yaml.Unmarshal([]byte("socket: /run/r.sock\ncheck: true\n"), &r); err != nil {
		t.Fatal(err)
	}
	if r.Check {
		t.Fatal("config.yaml set the check's mark")
	}
	c := &config.Config{}
	c.Plugins.Runner = r
	if runnerOf(c, false).Check {
		t.Error("an ordinary instance starts plugins with the check's mark")
	}
	if !runnerOf(c, true).Check {
		t.Error("the instance of a check starts plugins without the check's mark")
	}
	c.Plugins.Runner = config.PluginRunner{}
	if runnerOf(c, true).Check {
		t.Error("the mark without a runner")
	}
}
