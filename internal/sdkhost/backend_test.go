//go:build linux

package sdkhost

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// fakeBackend allows a permission when the person (or, for the plugin
// account, "plugin") is named in the key's last part, and records whom it
// was asked for.
type fakeBackend struct {
	mu    sync.Mutex
	asked []string
	err   error
	short bool
}

func (f *fakeBackend) CheckPermissions(_ context.Context, q PermissionQuery) ([]bool, error) {
	who := "plugin"
	if q.Caller != nil {
		who = q.Caller.Principal.GetPerson().GetUsername()
		if q.Caller.Identity != "identity of ada" {
			return nil, errors.New("the identity of the request did not come back")
		}
	}
	f.mu.Lock()
	f.asked = append(f.asked, q.PluginID+"/"+who)
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	var out []bool
	for _, c := range q.Checks {
		out = append(out, strings.HasSuffix(c.GetKey(), "."+who))
	}
	if f.short {
		out = out[:len(out)-1]
	}
	return out, nil
}

func (f *fakeBackend) Settings(_ context.Context, pluginID, instance, _ string) (string, map[string]int64, error) {
	return `{"plugin":"` + pluginID + `","instance":"` + instance + `"}`, nil, nil
}

func (f *fakeBackend) License(context.Context, string) (*pluginv1.GetLicenseResponse, error) {
	return &pluginv1.GetLicenseResponse{Licensee: "Example Ltd"}, nil
}

func (f *fakeBackend) Status(context.Context) (*pluginv1.StatusResponse, error) {
	return &pluginv1.StatusResponse{Ready: []string{"mail"}}, nil
}

func (f *fakeBackend) Translate(_ context.Context, _, _, lang string, keys []*pluginv1.TranslateKey) ([]string, error) {
	var out []string
	for _, k := range keys {
		out = append(out, lang+":"+k.GetKey())
	}
	return out, nil
}

// TestHostBasics: a real plugin process calls the Host service during a
// request, once for the person of the call token and once for its own
// account; the host keeps it to its own namespace, its limits and valid
// tokens, and never shows it the wiki's internal errors.
func TestHostBasics(t *testing.T) {
	bin, sum := badPlugin(t, "http")
	back := &fakeBackend{}
	p, err := Start(Spec{Sandbox: sandbox(), ID: "test.bad", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: filepath.Join(t.TempDir(), "p"),
		Limits: fast(), Backend: back}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	waitState(t, p, StateRunning)
	ask := func(query string) (any, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		if err := p.ForwardHTTP(rec, httptest.NewRequest("GET", "/api/v1/x/test.bad/host?"+query, nil),
			Call{Principal: person("ada"), Identity: "identity of ada", Path: "host", MaxBody: 1, MaxResponse: 1 << 20}); err != nil {
			t.Fatal(err)
		}
		var out struct {
			Result any
			Code   string
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %s", query, rec.Body)
		}
		return out.Result, out.Code
	}
	expect := func(query, want string) {
		t.Helper()
		res, code := ask(query)
		got, _ := json.Marshal(res)
		if code != "OK" || string(got) != want {
			t.Fatalf("%s: %s %s, want %s", query, code, got, want)
		}
	}
	refused := func(query, want string) {
		t.Helper()
		if _, code := ask(query); code != want {
			t.Fatalf("%s: %s, want %s", query, code, want)
		}
	}

	// for the person of the call token, and without it for the plugin account
	expect("op=check&token=call&key=core.read.ada&key=test.bad.use.plugin", "[true,false]")
	expect("op=check&key=core.read.ada&key=test.bad.use.plugin", "[false,true]")
	if strings.Join(back.asked, ",") != "test.bad/ada,test.bad/plugin" {
		t.Fatalf("asked: %v", back.asked)
	}
	// a made-up token never falls back to the plugin account
	refused("op=check&token=fake&key=core.read.plugin", "Unauthenticated")
	refused("op=settings&token=fake", "Unauthenticated")
	// only the core's and the plugin's own permissions, within limits
	refused("op=check&key=other.plugin.use", "InvalidArgument")
	refused("op=check&key=core.READ", "InvalidArgument")
	refused("op=check", "InvalidArgument")
	refused("op=check&key="+strings.Repeat("core.x&key=", maxChecks)+"core.x", "InvalidArgument")
	if len(back.asked) != 2 {
		t.Fatalf("the backend was asked for refused calls: %v", back.asked)
	}
	// a wrong count of answers is refused as a whole
	back.short = true
	refused("op=check&key=core.a&key=core.b", "Internal")
	back.short = false
	// internal errors stay inside the wiki
	back.err = errors.New("pq: password authentication failed for user wiki")
	refused("op=check&key=core.a", "Internal")
	back.err = nil

	expect("op=settings&instance=corp", `"{\"plugin\":\"test.bad\",\"instance\":\"corp\"}"`)
	refused("op=settings&instance=../other", "InvalidArgument")
	expect("op=translate&lang=de&key=common.save&token=call", `["de:common.save"]`)
	refused("op=translate&lang=de%0A&key=common.save", "InvalidArgument")
	refused("op=translate&lang=de&key=Bad%20Key", "InvalidArgument")
	expect("op=status", `["mail"]`)
	expect("op=license", `"Example Ltd"`)
}

// TestHostBasicsWithoutBackend: a wiki without a backend answers
// "unimplemented", never a made-up value.
func TestHostBasicsWithoutBackend(t *testing.T) {
	bin, sum := badPlugin(t, "http")
	p, err := Start(Spec{Sandbox: sandbox(), ID: "test.bad", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: filepath.Join(t.TempDir(), "p"), Limits: fast()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	waitState(t, p, StateRunning)
	for _, op := range []string{"check&key=core.a", "settings", "translate&lang=de&key=a", "status", "license"} {
		rec := httptest.NewRecorder()
		if err := p.ForwardHTTP(rec, httptest.NewRequest("GET", "/x?op="+op, nil), Call{Path: "host", MaxBody: 1, MaxResponse: 1 << 20}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rec.Body.String(), `"code":"Unimplemented"`) {
			t.Fatalf("%s: %s", op, rec.Body)
		}
	}
}
