// Package plugintest runs an SDK plugin as a real process for tests,
// without a wiki: it starts the program, writes the start message, answers
// the handshake like the host (start secret, plugin id, SHA-256 of the
// manifest, a session for every call) and calls the plugin's side of the
// contract and its actions.
//
//	p, err := plugintest.Start(ctx, "./bin/acme.timesheet", manifestYAML)
//	defer p.Close()
//	res, err := p.Do(ctx, "GET", "hello", "", nil, plugintest.Person("anna"))
//
// It is the quick check for the authors of plugins (ewiki-plugin test uses
// it). The host it offers answers only the handshake; every other call of
// the plugin to the host gets "unimplemented". The full way through a wiki
// (permissions, sandbox, proxy, database) is tested by the wiki itself.
package plugintest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/sdk/manifest"
	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Timeouts of the start and the end of the process.
const (
	HandshakeTimeout = 30 * time.Second
	StopTimeout      = 15 * time.Second
)

// Plugin is a running plugin process with its connection.
type Plugin struct {
	// Manifest is the manifest the plugin was started with.
	Manifest *pluginv1.Manifest
	// Client calls the plugin's side of the contract (Start, Ping, …),
	// with the session of the handshake.
	Client pluginv1.PluginClient

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	conn   *grpc.ClientConn
	srv    *grpc.Server
	dir    string
	exited chan struct{}
	err    error // the end of the process
	once   sync.Once
}

// host answers the handshake like the wiki does.
type host struct {
	pluginv1.UnimplementedHostServer
	secret, id string
	sum        [32]byte
	session    string
	database   string
	hello      chan struct{}
	refused    chan error // the first refusal, for the report
	once       sync.Once
}

func (h *host) Hello(_ context.Context, req *pluginv1.HelloRequest) (*pluginv1.HelloResponse, error) {
	if err := h.check(req); err != nil {
		select {
		case h.refused <- err:
		default:
		}
		return nil, err
	}
	h.once.Do(func() { close(h.hello) })
	return &pluginv1.HelloResponse{Protocol: plugin.Protocol, Session: h.session, DatabaseUrl: h.database}, nil
}

// check refuses a handshake the wiki would refuse.
func (h *host) check(req *pluginv1.HelloRequest) error {
	switch {
	case subtle.ConstantTimeCompare([]byte(req.GetStartSecret()), []byte(h.secret)) != 1:
		return status.Error(codes.Unauthenticated, "wrong start secret")
	case req.GetPluginId() != h.id:
		return status.Errorf(codes.FailedPrecondition, "the program is plugin %q, the manifest %q", req.GetPluginId(), h.id)
	case !bytes.Equal(req.GetManifestSha256(), h.sum[:]):
		return status.Error(codes.FailedPrecondition, "the program was built with another plugin.yaml than the one given")
	case !slices.Contains(req.GetProtocols(), plugin.Protocol):
		return status.Errorf(codes.FailedPrecondition, "the plugin does not speak protocol %s", plugin.Protocol)
	}
	return nil
}

func token() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Options are the parts of the host's answer a test can choose.
type Options struct {
	// DatabaseURL is handed to a plugin whose manifest has a database. The
	// test prepares the schema (migrations applied); in a wiki the host
	// does that.
	DatabaseURL string
}

// Start starts the program with the manifest it was built with and waits
// for the handshake. Close ends it.
func Start(ctx context.Context, program string, manifestYAML []byte) (*Plugin, error) {
	return StartWith(ctx, program, manifestYAML, Options{})
}

// StartWith is Start with options.
func StartWith(ctx context.Context, program string, manifestYAML []byte, opt Options) (*Plugin, error) {
	m, err := manifest.Load(manifestYAML)
	if err != nil {
		return nil, err
	}
	// a short path: Unix sockets have a limit of about 100 bytes
	dir, err := os.MkdirTemp("", "ewpt")
	if err != nil {
		return nil, err
	}
	p := &Plugin{Manifest: m, dir: dir, exited: make(chan struct{})}
	h := &host{secret: token(), id: m.GetId(), sum: sha256.Sum256(manifestYAML), session: token(), hello: make(chan struct{}), refused: make(chan error, 1)}
	if m.GetDatabase() {
		h.database = opt.DatabaseURL
	}
	fail := func(err error) (*Plugin, error) {
		_ = p.Close()
		return nil, err
	}
	hostSock, pluginSock := filepath.Join(dir, "h"), filepath.Join(dir, "p")
	// the directory is the test's own (0700): only this user reaches the socket
	lis, err := net.Listen("unix", hostSock)
	if err != nil {
		return fail(err)
	}
	p.srv = grpc.NewServer()
	pluginv1.RegisterHostServer(p.srv, h)
	go func() { _ = p.srv.Serve(lis) }()

	p.cmd = exec.CommandContext(ctx, program) // #nosec G204 -- the program of the plugin under test, named by the developer
	p.cmd.Dir = filepath.Dir(program)
	p.cmd.Stdout, p.cmd.Stderr = os.Stderr, os.Stderr
	if p.stdin, err = p.cmd.StdinPipe(); err != nil {
		return fail(err)
	}
	if err := p.cmd.Start(); err != nil {
		return fail(err)
	}
	go func() { p.err = p.cmd.Wait(); close(p.exited) }()
	start, _ := json.Marshal(plugin.StartMessage{Version: 1, StartSecret: h.secret, HostSocket: hostSock, PluginSocket: pluginSock})
	if _, err := p.stdin.Write(append(start, '\n')); err != nil {
		return fail(fmt.Errorf("start message: %w", err))
	}
	select {
	case <-h.hello:
	case <-p.exited:
		select {
		case err := <-h.refused:
			return fail(fmt.Errorf("handshake refused: %s", status.Convert(err).Message()))
		default:
			return fail(fmt.Errorf("the plugin ended before the handshake: %v", p.err))
		}
	case <-time.After(HandshakeTimeout):
		return fail(errors.New("no handshake within " + HandshakeTimeout.String()))
	case <-ctx.Done():
		return fail(ctx.Err())
	}
	session := h.session
	p.conn, err = grpc.NewClient("unix://"+pluginSock,
		grpc.WithTransportCredentials(insecure.NewCredentials()), // a Unix socket in a directory of this test only
		grpc.WithUnaryInterceptor(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			return invoker(metadata.AppendToOutgoingContext(ctx, plugin.SessionHeader, session), method, req, reply, cc, opts...)
		}),
		grpc.WithStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			return streamer(metadata.AppendToOutgoingContext(ctx, plugin.SessionHeader, session), desc, cc, method, opts...)
		}))
	if err != nil {
		return fail(err)
	}
	p.Client = pluginv1.NewPluginClient(p.conn)
	return p, nil
}

// Person is the context of a request of a signed-in person.
func Person(username string) *pluginv1.CallContext {
	return &pluginv1.CallContext{RequestId: token()[:16], Language: "en",
		Principal: &pluginv1.Principal{Person: &pluginv1.PersonRef{Username: username}}}
}

// Response is the answer of an action.
type Response struct {
	Status  int
	Headers map[string]string
	Body    []byte
}

// Do calls an action of the plugin (path below the plugin's part of the
// API, without a leading slash) as the host does after its checks.
func (p *Plugin) Do(ctx context.Context, method, path, query string, body []byte, call *pluginv1.CallContext) (*Response, error) {
	s, err := p.Client.HandleHTTP(ctx)
	if err != nil {
		return nil, err
	}
	head := &pluginv1.HttpRequestHead{Context: call, Method: method, Path: path, Query: query, Headers: map[string]string{"Accept": "application/json"}}
	if body != nil {
		head.Headers["Content-Type"] = "application/json"
	}
	if err := s.Send(&pluginv1.HttpRequestPart{Part: &pluginv1.HttpRequestPart_Head{Head: head}}); err != nil {
		return nil, err
	}
	// the body in chunks of at most 64 KiB, as the host sends it
	for off := 0; off < len(body); off += 64 << 10 {
		chunk := body[off:min(off+64<<10, len(body))]
		if err := s.Send(&pluginv1.HttpRequestPart{Part: &pluginv1.HttpRequestPart_Body{Body: &pluginv1.Chunk{Data: chunk}}}); err != nil {
			return nil, err
		}
	}
	if err := s.CloseSend(); err != nil {
		return nil, err
	}
	res := &Response{}
	for {
		part, err := s.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if h := part.GetHead(); h != nil {
			res.Status, res.Headers = int(h.GetStatus()), h.GetHeaders()
		} else {
			res.Body = append(res.Body, part.GetBody().GetData()...)
		}
	}
	if res.Status == 0 {
		return nil, errors.New("the plugin answered without a status")
	}
	return res, nil
}

// Close closes the standard input (the end the host gives), waits for the
// process to end and removes the sockets; a process that does not end in
// time is killed and reported.
func (p *Plugin) Close() error {
	var err error
	p.once.Do(func() {
		if p.conn != nil {
			_ = p.conn.Close()
		}
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		if p.cmd != nil && p.cmd.Process != nil {
			select {
			case <-p.exited:
				if p.err != nil {
					err = fmt.Errorf("the plugin ended with an error: %w", p.err)
				}
			case <-time.After(StopTimeout):
				_ = p.cmd.Process.Kill()
				<-p.exited
				err = errors.New("the plugin did not end within " + StopTimeout.String() + " after its standard input was closed")
			}
		}
		if p.srv != nil {
			p.srv.Stop()
		}
		_ = os.RemoveAll(p.dir)
	})
	return err
}
