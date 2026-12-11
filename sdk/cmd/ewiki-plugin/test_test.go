package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newScaffold makes a new plugin with the local SDK, ready to build.
func newScaffold(t *testing.T) string {
	t.Helper()
	sdk, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "sheet")
	if err := run([]string{"new", "--sdk", sdk, "acme.time-sheet", dir}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	goIn(t, dir, "mod", "tidy")
	return dir
}

// edit replaces a text in a file of the plugin; the text must be there.
func edit(t *testing.T, file, old, repl string) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil || !bytes.Contains(b, []byte(old)) {
		t.Fatalf("%s: %q not found (%v)", file, old, err)
	}
	if err := os.WriteFile(file, bytes.Replace(b, []byte(old), []byte(repl), 1), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestTestCommand: a new plugin passes the test as it is; a wrong
// status, an answer outside the response schema, a Ping that is not OK
// and a program built with another plugin.yaml are each found.
func TestTestCommand(t *testing.T) {
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOFLAGS", "-mod=mod")
	dir := newScaffold(t)
	var log bytes.Buffer
	if err := run([]string{"test", dir}, &log); err != nil {
		t.Fatalf("a new plugin: %v\n%s", err, log.String())
	}
	for _, want := range []string{"ok   handshake (acme.time-sheet", "ok   Ping", "ok   GET hello", "ok   Stop", "ok   end on closed standard input"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("missing %q in:\n%s", want, log.String())
		}
	}

	// a program built before plugin.yaml changed is refused at the handshake
	old := filepath.Join(t.TempDir(), "old")
	goIn(t, dir, "build", "-o", old, ".")
	main := filepath.Join(dir, "main.go")
	yaml := filepath.Join(dir, "plugin.yaml")
	edit(t, yaml, "success_status: 200", "success_status: 201")
	log.Reset()
	if err := run([]string{"test", "--program", old, dir}, &log); err == nil || !strings.Contains(err.Error(), "another plugin.yaml") {
		t.Errorf("an old program: %v\n%s", err, log.String())
	}

	edit(t, yaml, "success_status: 201", "success_status: 200")

	for _, c := range []struct{ name, file, old, repl, want string }{
		{"status", yaml, "success_status: 200", "success_status: 201", "status 200, the manifest promises 201"},
		{"schema", main, `map[string]string{"hello": name}`, `map[string]int{"hello": len(name)}`, "does not match the response schema"},
		{"ping", main, "State: pluginv1.PingResponse_STATE_OK}", "State: pluginv1.PingResponse_STATE_DEGRADED}", "FAIL Ping: state STATE_DEGRADED"},
	} {
		edit(t, c.file, c.old, c.repl)
		log.Reset()
		if err := run([]string{"test", dir}, &log); err == nil || !strings.Contains(log.String(), c.want) {
			t.Errorf("%s: %v\n%s", c.name, err, log.String())
		}
		edit(t, c.file, c.repl, c.old)
	}
}
