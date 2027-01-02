// Package plugin runs an SDK plugin of Enterprise Wiki written in Go: it
// reads the start message of the host, answers the handshake and serves
// the plugin's side of the contract ewiki.plugin.v1.
//
//	func main() {
//		err := plugin.Serve(plugin.Info{ID: "example.hello", Version: "1.0.0", Manifest: manifest},
//			func(h *plugin.Host) pluginv1.PluginServer { return &hello{host: h} })
//		if err != nil {
//			log.Fatal(err)
//		}
//	}
//
// The start: the host starts the plugin's program and writes one line of
// JSON to its standard input (StartMessage): the one-time start secret and
// the two Unix sockets – the host's, where the plugin calls the host, and
// the plugin's, where the host calls the plugin. The secret is never in
// the environment or on the command line. The plugin listens on its
// socket (only for its own user), proves the secret in Host.Hello and gets
// a session; every call in both directions then carries the session in the
// metadata "ewiki-session". The standard input stays open: when the host
// closes it (or dies), the plugin ends.
package plugin

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// SDKVersion is the version of this SDK, reported in the handshake.
const SDKVersion = "1.0.0-preview.1"

// Protocol and Transport are what this SDK speaks.
const (
	Protocol  = "v1"
	Transport = "grpc-unix/1"
)

// SessionHeader is the metadata key of the session token.
const SessionHeader = "ewiki-session"

// MaxMessage is the largest message this SDK sends or takes.
const MaxMessage = 4 << 20

// StartMessage is the line the host writes to the plugin's standard input.
type StartMessage struct {
	Version      int    `json:"version"`
	StartSecret  string `json:"start_secret"`
	HostSocket   string `json:"host_socket"`
	PluginSocket string `json:"plugin_socket"`
	// SocketGroup: the host runs as another user of the same group (the
	// plugin runs in a service of its own), so the plugin's socket is
	// made for the group too (0660) instead of only its user (0600).
	SocketGroup bool `json:"socket_group,omitempty"`
}

// Info describes the plugin to the host.
type Info struct {
	ID      string
	Version string
	// Manifest is the manifest the plugin was built with (its SHA-256 must
	// match the installed package).
	Manifest []byte
}

// Host is the connection to the host: the generated client of the Host
// service, with the session added to every call.
type Host struct {
	pluginv1.HostClient
	// People is the People service of the host (capability people@1):
	// people and groups as the person of the call may see them. Pass
	// ForCall(ctx) to act for that person; without it the plugin's
	// account finds nobody.
	People pluginv1.PeopleClient
	// Content is the Content service of the host (capability content@1):
	// elements and categories as the person of the call may see them.
	// Pass ForCall(ctx) to act for that person; without it the plugin's
	// account finds nothing. It answers the reading calls; the others
	// say "unimplemented" until the wiki offers them.
	Content pluginv1.ContentClient
	// Media reads files of the media library for the person of a call
	// (capability media@1, grant media.read).
	Media pluginv1.MediaClient
	// Mandates lets the plugin act later for a person, for exactly what
	// the person started in the plugin (capability mandates@1, grant
	// mandates.use): CreateMandate in a call of the person, UseMandate in
	// a job.
	Mandates pluginv1.MandatesClient
	// Files is the plugin's own file area (capability files@1, grants
	// files.read and files.write): one for the whole wiki, also without
	// a person. Every file is checked as an upload before it is stored.
	Files pluginv1.FilesClient
	// Connections is the Connections service of the host (capability
	// connections@1): the state of the plugin's connections to other
	// services, connecting and disconnecting; ConnectionClient sends
	// requests with one.
	Connections pluginv1.ConnectionsClient
	// Granted and Capabilities are the answer of the handshake.
	Granted      []string
	Capabilities []string
	// netProxy and netToken lead out of the sandbox (see HTTPClient).
	netProxy, netToken string
	// databaseURL is the plugin's own database (see DatabaseURL).
	databaseURL string
	// events is the Events service of the host (see Subscribe).
	events pluginv1.EventsClient
	// resynced: the next subscription tells the host the full sync is done
	resynced atomic.Bool
}

// DatabaseURL is the connection string of the plugin's own database
// (manifest: database: true), for any PostgreSQL driver (such as
// pgx with database/sql): a Unix socket of the host and a password valid
// for this process only. The host signs in with the plugin's own role;
// user and database in the string do not matter. Empty if the manifest
// asks for no database.
func (h *Host) DatabaseURL() string { return h.databaseURL }

// Serve runs the plugin until the host closes the standard input; newImpl
// makes the plugin's service once the handshake succeeded. If it also
// implements pluginv1.MacrosServer (RenderMacro), the plugin serves its
// macros (manifest: serves: [Macros], macros: …).
func Serve(info Info, newImpl func(*Host) pluginv1.PluginServer) error {
	return serve(context.Background(), os.Stdin, info, newImpl)
}

func serve(ctx context.Context, stdin io.Reader, info Info, newImpl func(*Host) pluginv1.PluginServer) error {
	in := bufio.NewReaderSize(stdin, 4096)
	line, err := in.ReadSlice('\n')
	if err != nil {
		return fmt.Errorf("plugin: no start message on the standard input: %w", err)
	}
	var start StartMessage
	if err := json.Unmarshal(line, &start); err != nil || start.Version != 1 || start.StartSecret == "" ||
		!strings.HasPrefix(start.HostSocket, "/") || !strings.HasPrefix(start.PluginSocket, "/") {
		return errors.New("plugin: invalid start message")
	}

	// our socket, for our user only, or also our group if the host is
	// another user of it
	mode := os.FileMode(0o600)
	if start.SocketGroup {
		mode = 0o660
	}
	lis, err := listenPrivate(start.PluginSocket, mode)
	if err != nil {
		return fmt.Errorf("plugin: listen: %w", err)
	}
	defer lis.Close()

	// the session comes with the handshake; the host's calls must carry it
	var session string
	conn, err := grpc.NewClient("unix://"+start.HostSocket,
		grpc.WithTransportCredentials(insecure.NewCredentials()), // a Unix socket only the plugin's user and the host reach
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(MaxMessage), grpc.MaxCallSendMsgSize(MaxMessage)),
		grpc.WithUnaryInterceptor(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			if session != "" {
				ctx = metadata.AppendToOutgoingContext(ctx, SessionHeader, session)
			}
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
		grpc.WithStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			ctx = metadata.AppendToOutgoingContext(ctx, SessionHeader, session)
			return streamer(ctx, desc, cc, method, opts...)
		}))
	if err != nil {
		return fmt.Errorf("plugin: host: %w", err)
	}
	defer conn.Close()
	client := pluginv1.NewHostClient(conn)
	sum := sha256.Sum256(info.Manifest)
	hctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	hello, err := client.Hello(hctx, &pluginv1.HelloRequest{
		Protocols: []string{Protocol}, Transport: Transport, StartSecret: start.StartSecret,
		PluginId: info.ID, PluginVersion: info.Version, ManifestSha256: sum[:], SdkVersion: SDKVersion,
	})
	cancel()
	if err != nil {
		return fmt.Errorf("plugin: handshake refused: %w", err)
	}
	if hello.GetProtocol() != Protocol || hello.GetSession() == "" {
		return errors.New("plugin: the host answered the handshake with another protocol")
	}
	session = hello.GetSession()

	srv := grpc.NewServer(
		grpc.MaxRecvMsgSize(MaxMessage), grpc.MaxSendMsgSize(MaxMessage),
		grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
			if err := checkSession(ctx, session); err != nil {
				return nil, err
			}
			return h(ctx, req)
		}),
		grpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, h grpc.StreamHandler) error {
			if err := checkSession(ss.Context(), session); err != nil {
				return err
			}
			return h(srv, ss)
		}))
	impl := newImpl(&Host{HostClient: client, Granted: hello.GetGranted(), Capabilities: hello.GetCapabilities(),
		netProxy: hello.GetNetProxy(), netToken: hello.GetNetProxyToken(), databaseURL: hello.GetDatabaseUrl(),
		events: pluginv1.NewEventsClient(conn), People: pluginv1.NewPeopleClient(conn),
		Content: pluginv1.NewContentClient(conn), Media: pluginv1.NewMediaClient(conn), Mandates: pluginv1.NewMandatesClient(conn), Files: pluginv1.NewFilesClient(conn), Connections: pluginv1.NewConnectionsClient(conn)})
	pluginv1.RegisterPluginServer(srv, impl)
	// extension services the plugin implements (manifest: serves)
	if m, ok := impl.(pluginv1.MacrosServer); ok {
		pluginv1.RegisterMacrosServer(srv, m)
	}
	if t, ok := impl.(pluginv1.ElementTypesServer); ok {
		pluginv1.RegisterElementTypesServer(srv, t)
	}
	if p, ok := impl.(pluginv1.PrivacyServer); ok {
		pluginv1.RegisterPrivacyServer(srv, p)
	}
	if l, ok := impl.(pluginv1.LinkPreviewsServer); ok {
		pluginv1.RegisterLinkPreviewsServer(srv, l)
	}
	if t, ok := impl.(pluginv1.PropertyTypesServer); ok {
		pluginv1.RegisterPropertyTypesServer(srv, t)
	}
	if c, ok := impl.(pluginv1.EditorCommandsServer); ok {
		pluginv1.RegisterEditorCommandsServer(srv, c)
	}
	if c, ok := impl.(pluginv1.ContentPolicyServer); ok {
		pluginv1.RegisterContentPolicyServer(srv, c)
	}
	if c, ok := impl.(pluginv1.NotificationChannelServer); ok {
		pluginv1.RegisterNotificationChannelServer(srv, c)
	}
	if c, ok := impl.(pluginv1.FormFieldsServer); ok {
		pluginv1.RegisterFormFieldsServer(srv, c)
	}
	if c, ok := impl.(pluginv1.WorkflowStepsServer); ok {
		pluginv1.RegisterWorkflowStepsServer(srv, c)
	}
	if c, ok := impl.(pluginv1.WorkflowConditionsServer); ok {
		pluginv1.RegisterWorkflowConditionsServer(srv, c)
	}
	if c, ok := impl.(pluginv1.WorkflowTriggersServer); ok {
		pluginv1.RegisterWorkflowTriggersServer(srv, c)
	}
	if c, ok := impl.(pluginv1.TemplatesServer); ok {
		pluginv1.RegisterTemplatesServer(srv, c)
	}
	if c, ok := impl.(pluginv1.UploadScannerServer); ok {
		pluginv1.RegisterUploadScannerServer(srv, c)
	}
	if c, ok := impl.(pluginv1.ThumbnailsServer); ok {
		pluginv1.RegisterThumbnailsServer(srv, c)
	}
	if c, ok := impl.(pluginv1.SourceResolversServer); ok {
		pluginv1.RegisterSourceResolversServer(srv, c)
	}
	if c, ok := impl.(pluginv1.FileSourcesServer); ok {
		pluginv1.RegisterFileSourcesServer(srv, c)
	}
	if c, ok := impl.(pluginv1.ImporterServer); ok {
		pluginv1.RegisterImporterServer(srv, c)
	}
	if c, ok := impl.(pluginv1.ViewsServer); ok {
		pluginv1.RegisterViewsServer(srv, c)
	}
	if c, ok := impl.(pluginv1.AnalyticsServer); ok {
		pluginv1.RegisterAnalyticsServer(srv, c)
	}
	if c, ok := impl.(pluginv1.FileHandlersServer); ok {
		pluginv1.RegisterFileHandlersServer(srv, c)
	}
	if c, ok := impl.(pluginv1.InboundMailServer); ok {
		pluginv1.RegisterInboundMailServer(srv, c)
	}
	if c, ok := impl.(pluginv1.MailSignerServer); ok {
		pluginv1.RegisterMailSignerServer(srv, c)
	}
	if c, ok := impl.(pluginv1.CalendarProviderServer); ok {
		pluginv1.RegisterCalendarProviderServer(srv, c)
	}
	if c, ok := impl.(pluginv1.ExporterServer); ok {
		pluginv1.RegisterExporterServer(srv, c)
	}
	if c, ok := impl.(pluginv1.AuditSinkServer); ok {
		pluginv1.RegisterAuditSinkServer(srv, c)
	}

	// the end: the host closes the standard input (or dies)
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, in)
		close(done)
	}()
	served := make(chan error, 1)
	go func() { served <- srv.Serve(lis) }()
	select {
	case <-done:
		stopped := make(chan struct{})
		go func() { srv.GracefulStop(); close(stopped) }()
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			srv.Stop()
		}
		return nil
	case err := <-served:
		return err
	case <-ctx.Done():
		srv.Stop()
		return ctx.Err()
	}
}

// checkSession refuses calls without the session of the handshake.
func checkSession(ctx context.Context, session string) error {
	md, _ := metadata.FromIncomingContext(ctx)
	got := md.Get(SessionHeader)
	if len(got) != 1 || subtle.ConstantTimeCompare([]byte(got[0]), []byte(session)) != 1 {
		return status.Error(codes.Unauthenticated, "no valid session")
	}
	return nil
}

// listenPrivate listens on a Unix socket at path with mode, never
// reachable with another mode: it is made in a new directory only this
// user may enter, given its mode there and then moved to path. The
// process-wide umask is not touched: changing it would also change the
// mode of files other goroutines of the plugin create at that moment.
func listenPrivate(path string, mode os.FileMode) (net.Listener, error) {
	dir, err := os.MkdirTemp(filepath.Dir(path), ".l")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "s")
	if len(tmp) >= 108 {
		return nil, fmt.Errorf("socket %s: the path is too long", path)
	}
	lis, err := net.Listen("unix", tmp)
	if err != nil {
		return nil, err
	}
	ul, ok := lis.(*net.UnixListener)
	if !ok {
		_ = lis.Close()
		return nil, errors.New("not a Unix socket")
	}
	// the name changes below; the host removes the run's directory
	ul.SetUnlinkOnClose(false)
	if err := os.Chmod(tmp, mode); err != nil {
		_ = lis.Close()
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = lis.Close()
		return nil, err
	}
	return lis, nil
}
