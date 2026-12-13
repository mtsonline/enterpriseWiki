package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/sdk/plugintest"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// callTimeout bounds every call of the test, so a hanging plugin ends the
// test instead of blocking it.
const callTimeout = 30 * time.Second

// testPlugin runs a plugin as the wiki does, without a wiki: it builds the
// program (or takes the one given), starts it with its plugin.yaml, checks
// the handshake, Start and Ping, calls every GET action that needs no
// parameters as a signed-in person, compares status and answer with the
// manifest, stops the plugin and checks that it ends when its standard
// input is closed. Actions with parameters and the ways that need a wiki
// (permissions, proxy, host services) are tested by the plugin's own
// tests and in a wiki.
func testPlugin(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(out)
	program := fs.String("program", "", "the built program (default: go build in DIR)")
	database := fs.String("database", "", "database URL for a plugin with a database (schema prepared, migrations applied)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: ewiki-plugin test [--program FILE] [--database URL] DIR")
	}
	dir := fs.Arg(0)
	raw, err := os.ReadFile(filepath.Join(dir, "plugin.yaml")) // #nosec G304 -- the plugin directory named by the developer
	if err != nil {
		return err
	}
	if *program == "" {
		tmp, err := os.MkdirTemp("", "ewiki-plugin-test")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		*program = filepath.Join(tmp, "plugin")
		build := exec.Command("go", "build", "-o", *program, ".") // #nosec G204 -- a fixed command in the developer's directory
		build.Dir = dir
		if b, err := build.CombinedOutput(); err != nil {
			return fmt.Errorf("go build: %v\n%s", err, b)
		}
	} else if *program, err = filepath.Abs(*program); err != nil {
		return err
	}

	ctx := context.Background()
	p, err := plugintest.StartWith(ctx, *program, raw, plugintest.Options{DatabaseURL: *database})
	if err != nil {
		return fmt.Errorf("start: %w", err)
	}
	defer p.Close()
	fmt.Fprintf(out, "ok   handshake (%s %s)\n", p.Manifest.GetId(), p.Manifest.GetVersion())
	if p.Manifest.GetDatabase() && *database == "" {
		fmt.Fprintln(out, "note the plugin has a database and no --database was given; actions that need it may fail")
	}

	var failed []string
	fail := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		failed = append(failed, msg)
		fmt.Fprintln(out, "FAIL", msg)
	}
	call := func() (context.Context, context.CancelFunc) { return context.WithTimeout(ctx, callTimeout) }

	c, cancel := call()
	_, err = p.Client.Start(c, &pluginv1.StartRequest{})
	cancel()
	if err != nil {
		return fmt.Errorf("Start: %w", err)
	}
	fmt.Fprintln(out, "ok   Start")
	c, cancel = call()
	ping, err := p.Client.Ping(c, &pluginv1.PingRequest{})
	cancel()
	switch {
	case err != nil:
		fail("Ping: %v", err)
	case ping.GetState() != pluginv1.PingResponse_STATE_OK:
		fail("Ping: state %s", ping.GetState())
	default:
		fmt.Fprintln(out, "ok   Ping")
	}

	for _, a := range p.Manifest.GetActions() {
		name := a.GetMethod() + " " + a.GetPath() + " (" + a.GetId() + ")"
		if why := untestable(a); why != "" {
			fmt.Fprintf(out, "skip %s: %s\n", name, why)
			continue
		}
		c, cancel := call()
		res, err := p.Do(c, "GET", a.GetPath(), "", nil, plugintest.Person("plugin-test"))
		cancel()
		if err != nil {
			fail("%s: %v", name, err)
			continue
		}
		if problem := checkAnswer(a, res); problem != "" {
			fail("%s: %s", name, problem)
			continue
		}
		fmt.Fprintf(out, "ok   %s\n", name)
	}

	c, cancel = call()
	_, err = p.Client.Stop(c, &pluginv1.StopRequest{Deadline: timestamppb.New(time.Now().Add(callTimeout))})
	cancel()
	if err != nil {
		fail("Stop: %v", err)
	} else {
		fmt.Fprintln(out, "ok   Stop")
	}
	if err := p.Close(); err != nil {
		fail("end: %v", err)
	} else {
		fmt.Fprintln(out, "ok   end on closed standard input")
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d check(s) failed", len(failed))
	}
	return nil
}

// untestable says why an action is not called without parameters; empty
// if it is.
func untestable(a *pluginv1.Action) string {
	switch {
	case a.GetMethod() != "GET":
		return "changes data; test it in the plugin's own tests"
	case a.GetInbound() != nil:
		return "called from outside the wiki"
	case strings.Contains(a.GetPath(), "{"), a.GetPathParams().GetJson() != "":
		return "needs path parameters"
	case requiresQuery(a.GetQuery().GetJson()):
		return "needs query parameters"
	}
	return ""
}

// requiresQuery reports whether a query schema names required parameters.
func requiresQuery(schema string) bool {
	if schema == "" {
		return false
	}
	var s struct {
		Required []string `json:"required"`
	}
	return json.Unmarshal([]byte(schema), &s) != nil || len(s.Required) > 0
}

// checkAnswer compares an answer with the action in the manifest: the
// status it promises and, for JSON, its response schema.
func checkAnswer(a *pluginv1.Action, res *plugintest.Response) string {
	want := int(a.GetSuccessStatus())
	if want == 0 {
		want = 200
	}
	if res.Status != want {
		return fmt.Sprintf("status %d, the manifest promises %d: %s", res.Status, want, shorten(res.Body))
	}
	text := a.GetResponse().GetJson()
	if text == "" {
		return ""
	}
	schema, err := compile(text)
	if err != nil {
		return "response schema: " + err.Error()
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(res.Body))
	if err != nil {
		return "the answer is not JSON: " + shorten(res.Body)
	}
	if err := schema.Validate(doc); err != nil {
		return "the answer does not match the response schema: " + err.Error()
	}
	return ""
}

// compile compiles a schema of the manifest; like the wiki, it loads
// nothing from outside.
func compile(text string) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{})
	if err := c.AddResource("plugin:response", doc); err != nil {
		return nil, err
	}
	return c.Compile("plugin:response")
}

type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, errors.New("schemas load nothing from outside: " + url)
}

func shorten(b []byte) string {
	if len(b) > 200 {
		return string(b[:200]) + "…"
	}
	return string(b)
}
