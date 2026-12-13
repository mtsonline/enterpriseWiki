// Command badplugin is a plugin that misbehaves, for the tests of the host
// (the mode is set at build time: -ldflags "-X main.mode=…"):
//
//	good          behaves (as the plugin "test.bad", version 1.0.0)
//	wrongsecret   answers the handshake with another start secret
//	wrongid       says it is another plugin
//	wrongmanifest was built with another manifest
//	silent        never answers the handshake
//	crash         ends shortly after Start
//	hang          stops answering Ping
//	nostart       fails Start
//	http          answers HTTP calls; the path names the misbehaviour:
//	              setcookie, location, big, nohead, slow, echo
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// RLIMIT_NPROC and RLIMIT_NICE (the same on amd64 and arm64; the package
// syscall does not name them).
const (
	rlimitNproc = 6
	rlimitNice  = 13
)

var mode = "good"

// Manifest is what the tests give the host as the installed manifest.
const Manifest = "test manifest of test.bad"

type bad struct {
	pluginv1.UnimplementedPluginServer
	host *plugin.Host
	hung atomic.Bool
}

func (b *bad) Start(context.Context, *pluginv1.StartRequest) (*pluginv1.StartResponse, error) {
	switch mode {
	case "crash":
		go func() { time.Sleep(300 * time.Millisecond); os.Exit(3) }()
	case "nostart":
		return nil, errors.New("cannot start")
	case "hang":
		b.hung.Store(true)
	}
	return &pluginv1.StartResponse{}, nil
}

func (b *bad) Ping(ctx context.Context, _ *pluginv1.PingRequest) (*pluginv1.PingResponse, error) {
	if b.hung.Load() {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_OK}, nil
}

// HandleHTTP misbehaves as the path says (mode "http").
func (b *bad) HandleHTTP(s grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart]) error {
	first, err := s.Recv()
	if err != nil {
		return err
	}
	head := first.GetHead()
	var body []byte
	for {
		part, err := s.Recv()
		if err != nil {
			break
		}
		body = append(body, part.GetBody().GetData()...)
	}
	send := func(status int32, h map[string]string, data []byte) error {
		if err := s.Send(&pluginv1.HttpResponsePart{Part: &pluginv1.HttpResponsePart_Head{Head: &pluginv1.HttpResponseHead{Status: status, Headers: h}}}); err != nil {
			return err
		}
		if data != nil {
			return s.Send(&pluginv1.HttpResponsePart{Part: &pluginv1.HttpResponsePart_Body{Body: &pluginv1.Chunk{Data: data}}})
		}
		return nil
	}
	switch head.GetPath() {
	case "setcookie":
		return send(200, map[string]string{"Set-Cookie": "a=b"}, []byte("x"))
	case "location":
		return send(302, map[string]string{"Location": "https://evil.example.com/"}, nil)
	case "big":
		return send(200, map[string]string{"Content-Type": "text/plain"}, make([]byte, 200<<10))
	case "nohead":
		return s.Send(&pluginv1.HttpResponsePart{Part: &pluginv1.HttpResponsePart_Body{Body: &pluginv1.Chunk{Data: []byte("x")}}})
	case "slow":
		<-s.Context().Done()
		return s.Context().Err()
	case "fetch":
		q, _ := url.ParseQuery(head.GetQuery())
		res := map[string]string{}
		r, err := b.host.HTTPClient(5 * time.Second).Get(q.Get("url"))
		if err != nil {
			res["err"] = err.Error()
		} else {
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<10))
			_ = r.Body.Close()
			res["status"], res["body"] = strconv.Itoa(r.StatusCode), string(body)
		}
		out, _ := json.Marshal(res)
		return send(200, map[string]string{"Content-Type": "application/json"}, out)
	case "probe":
		out, _ := json.Marshal(map[string]string{"err": probe(head.GetQuery())})
		return send(200, map[string]string{"Content-Type": "application/json"}, out)
	case "host":
		out, _ := json.Marshal(b.callHost(s.Context(), head))
		return send(200, map[string]string{"Content-Type": "application/json"}, out)
	}
	// echo: what reached the plugin
	out, _ := json.Marshal(map[string]any{"headers": head.GetHeaders(), "body": string(body), "token": head.GetContext().GetCallToken() != "",
		"user": head.GetContext().GetPrincipal().GetPerson().GetUsername(), "query": head.GetQuery()})
	return send(200, map[string]string{"Content-Type": "application/json"}, out)
}

// probe tries what the sandbox must forbid (op read, write, connect,
// signal, exec on target) and returns the error ("" when it worked).
func probe(query string) string {
	q, _ := url.ParseQuery(query)
	target := q.Get("target")
	var err error
	switch q.Get("op") {
	case "read":
		_, err = os.ReadFile(target) // #nosec G304 -- a test plugin that probes its sandbox
	case "write":
		err = os.WriteFile(target, []byte("x"), 0o600)
	case "connect":
		var c net.Conn
		if c, err = net.DialTimeout("tcp", target, 2*time.Second); err == nil {
			_ = c.Close()
		}
	case "udp":
		var c net.Conn
		if c, err = net.Dial("udp", target); err == nil {
			_, err = c.Write([]byte("leak"))
			_ = c.Close()
		}
	case "signal":
		pid, _ := strconv.Atoi(target)
		err = syscall.Kill(pid, syscall.SIGCONT) // harmless, but only allowed inside the sandbox
	case "limits":
		// not an error: the limits it runs with, for the test to compare
		var n, d, f, c, p, ni syscall.Rlimit
		_ = syscall.Getrlimit(syscall.RLIMIT_NOFILE, &n)
		_ = syscall.Getrlimit(syscall.RLIMIT_DATA, &d)
		_ = syscall.Getrlimit(syscall.RLIMIT_FSIZE, &f)
		_ = syscall.Getrlimit(syscall.RLIMIT_CORE, &c)
		_ = syscall.Getrlimit(rlimitNproc, &p)
		_ = syscall.Getrlimit(rlimitNice, &ni)
		// the kernel answers 20 minus the nice value
		prio, _ := syscall.Getpriority(syscall.PRIO_PROCESS, 0)
		err = fmt.Errorf("nofile=%d/%d data=%d/%d fsize=%d/%d core=%d/%d nproc=%d/%d nice=%d/%d prio=%d gomemlimit=%s", n.Cur, n.Max, d.Cur, d.Max,
			f.Cur, f.Max, c.Cur, c.Max, p.Cur, p.Max, ni.Cur, ni.Max, prio, os.Getenv("GOMEMLIMIT"))
	case "unnice":
		// a higher priority than the sandbox gave
		err = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 0)
	case "raise":
		// a limit cannot be raised again
		err = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &syscall.Rlimit{Cur: 1 << 20, Max: 1 << 20})
	case "bigfile":
		// one byte more than the file size limit in target (bytes)
		n, _ := strconv.Atoi(target)
		err = os.WriteFile("big", make([]byte, n+1), 0o600)
	case "selfsignal":
		err = syscall.Kill(os.Getpid(), syscall.SIGCONT)
	case "group":
		err = syscall.Kill(0, syscall.SIGCONT) // the process group, which may hold the wiki
	case "uring":
		// io_uring_setup(1, params): refused before the kernel looks at params
		var params [120]byte
		if _, _, e := syscall.Syscall(425, 1, uintptr(unsafe.Pointer(&params)), 0); e != 0 { // #nosec G103 -- a test plugin that probes its sandbox
			err = e
		}
	case "ptrace":
		pid, _ := strconv.Atoi(target)
		err = syscall.PtraceAttach(pid)
	case "exec":
		err = exec.Command(target).Run() // #nosec G204 -- a test plugin that probes its sandbox
	default:
		err = errors.New("unknown op")
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// callHost calls the host as the query says: op (check, settings,
// translate, status, license), token (call: the call token of the request,
// fake: a made-up one, else none) and key (repeated).
func (b *bad) callHost(ctx context.Context, head *pluginv1.HttpRequestHead) map[string]any {
	q, _ := url.ParseQuery(head.GetQuery())
	switch q.Get("token") {
	case "call":
		ctx = metadata.AppendToOutgoingContext(ctx, plugin.CallTokenHeader, head.GetContext().GetCallToken())
	case "fake":
		ctx = metadata.AppendToOutgoingContext(ctx, plugin.CallTokenHeader, "0123456789abcdef")
	}
	var res any
	var err error
	switch q.Get("op") {
	case "check":
		req := &pluginv1.CheckPermissionsRequest{}
		for _, k := range q["key"] {
			req.Checks = append(req.Checks, &pluginv1.CheckPermissionRequest{Key: k})
		}
		var r *pluginv1.CheckPermissionsResponse
		if r, err = b.host.CheckPermissions(ctx, req); err == nil {
			res = r.GetAllowed()
		}
	case "settings":
		var r *pluginv1.GetSettingsResponse
		if r, err = b.host.GetSettings(ctx, &pluginv1.GetSettingsRequest{Instance: q.Get("instance")}); err == nil {
			res = r.GetSettingsJson()
		}
	case "translate":
		req := &pluginv1.TranslateRequest{Language: q.Get("lang")}
		for _, k := range q["key"] {
			req.Keys = append(req.Keys, &pluginv1.TranslateKey{Key: k})
		}
		var r *pluginv1.TranslateResponse
		if r, err = b.host.Translate(ctx, req); err == nil {
			res = r.GetTexts()
		}
	case "status":
		var r *pluginv1.StatusResponse
		if r, err = b.host.Status(ctx, &pluginv1.StatusRequest{}); err == nil {
			res = r.GetReady()
		}
	case "license":
		var r *pluginv1.GetLicenseResponse
		if r, err = b.host.GetLicense(ctx, &pluginv1.GetLicenseRequest{}); err == nil {
			res = r.GetLicensee()
		}
	}
	return map[string]any{"result": res, "code": status.Code(err).String()}
}

func (b *bad) Stop(context.Context, *pluginv1.StopRequest) (*pluginv1.StopResponse, error) {
	return &pluginv1.StopResponse{}, nil
}

func main() {
	info := plugin.Info{ID: "test.bad", Version: "1.0.0", Manifest: []byte(Manifest)}
	switch mode {
	case "good", "crash", "hang", "nostart", "http":
		if err := plugin.Serve(info, func(h *plugin.Host) pluginv1.PluginServer { return &bad{host: h} }); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	case "silent":
		time.Sleep(time.Hour)
		return
	}
	// a handshake with something wrong in it
	line, _ := bufio.NewReader(os.Stdin).ReadBytes('\n')
	var start plugin.StartMessage
	_ = json.Unmarshal(line, &start)
	sum := sha256.Sum256(info.Manifest)
	req := &pluginv1.HelloRequest{Protocols: []string{plugin.Protocol}, Transport: plugin.Transport, StartSecret: start.StartSecret,
		PluginId: info.ID, PluginVersion: info.Version, ManifestSha256: sum[:]}
	switch mode {
	case "wrongsecret":
		req.StartSecret = "0000"
	case "wrongid":
		req.PluginId = "test.other"
	case "wrongmanifest":
		other := sha256.Sum256([]byte("another manifest"))
		req.ManifestSha256 = other[:]
	}
	conn, err := grpc.NewClient("unix://"+start.HostSocket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		os.Exit(1)
	}
	_, err = pluginv1.NewHostClient(conn).Hello(context.Background(), req)
	fmt.Fprintln(os.Stderr, "hello:", err)
	time.Sleep(time.Hour)
}
