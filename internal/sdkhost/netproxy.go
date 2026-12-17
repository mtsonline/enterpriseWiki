//go:build linux

package sdkhost

import (
	"bufio"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/netguard"
	"github.com/mtsonline/enterprisewiki/internal/safe"
)

// The plugin's way out. The sandbox forbids TCP, so a plugin reaches other
// servers only through this proxy of the host, on a Unix socket in its own
// directory:
//
//   - CONNECT host:port opens a tunnel (for HTTPS; the plugin speaks TLS
//     with the target, the host sees no content);
//   - a request in absolute form (GET http://host/path) is forwarded once
//     (for plain HTTP).
//
// Every request carries the token of the run (Proxy-Authorization, Basic,
// any user name). Only targets the administrator confirmed are reached
// (net:<host>[:<port>] in the manifest); the host resolves the name
// itself and connects to the checked address, so a plugin cannot reach
// internal addresses through a name that points there (also not by DNS
// rebinding), unless the administrator allowed internal addresses for it.

// Limits of the proxy.
const (
	maxTunnels       = 32               // open connections of one plugin at the same time
	proxyHeadTimeout = 10 * time.Second // to send the request head
	proxyDialTimeout = 10 * time.Second
	proxyIdleTimeout = 5 * time.Minute // a tunnel without traffic in either direction
	maxProxyHead     = 16 << 10
)

// netProxy serves one run of a plugin.
type netProxy struct {
	pluginID string
	policy   Net
	token    string
	log      *slog.Logger
	lis      net.Listener
	slots    chan struct{}
	wg       sync.WaitGroup
	// dial connects to a checked address (a variable for tests).
	dial func(ctx context.Context, network, address string) (net.Conn, error)
	// resolve looks up a name (a variable for tests).
	resolve func(ctx context.Context, host string) ([]net.IP, error)
	// credential finds the credential of a connection for a request
	// (nil: no connections; Plugin.credential).
	credential func(ctx context.Context, tok, name string, instance bool, host, port string) (*Credential, error)
}

// errNotAllowed is the answer for a target that was not confirmed.
var errNotAllowed = errors.New("the target is not confirmed for this plugin")

// startNetProxy listens on socket (in a directory private to the wiki's
// user until the plugin starts, see runOnce), gives it mode and serves
// until close.
func startNetProxy(socket string, mode os.FileMode, pluginID, token string, policy Net, log *slog.Logger,
	credential func(ctx context.Context, tok, name string, instance bool, host, port string) (*Credential, error)) (*netProxy, error) {
	lis, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, mode); err != nil {
		_ = lis.Close()
		return nil, err
	}
	d := &net.Dialer{Timeout: proxyDialTimeout}
	p := &netProxy{pluginID: pluginID, policy: policy, token: token, log: log, lis: lis, slots: make(chan struct{}, maxTunnels),
		dial: d.DialContext, credential: credential,
		resolve: func(ctx context.Context, host string) ([]net.IP, error) {
			return net.DefaultResolver.LookupIP(ctx, "ip", host)
		}}
	p.wg.Add(1)
	safe.Go(log, "plugin network: accepting", p.serve)
	return p, nil
}

// close ends the proxy and every open connection of the run.
func (p *netProxy) close() {
	_ = p.lis.Close()
	p.wg.Wait()
}

func (p *netProxy) serve() {
	defer p.wg.Done()
	var conns sync.Map
	defer func() {
		conns.Range(func(c, _ any) bool { _ = c.(net.Conn).Close(); return true })
	}()
	for {
		c, err := p.lis.Accept()
		if err != nil {
			return
		}
		select {
		case p.slots <- struct{}{}:
		default:
			_, _ = io.WriteString(c, "HTTP/1.1 429 Too Many Requests\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
			_ = c.Close()
			continue
		}
		conns.Store(c, nil)
		p.wg.Add(1)
		// a request of the plugin: a panic ends only this connection
		safe.Go(p.log, "plugin network: connection", func() {
			defer p.wg.Done()
			defer func() { <-p.slots }()
			defer conns.Delete(c)
			defer c.Close()
			p.handle(c)
		})
	}
}

// handle answers one connection of the plugin: one request.
func (p *netProxy) handle(c net.Conn) {
	_ = c.SetReadDeadline(time.Now().Add(proxyHeadTimeout))
	// the limit holds for the head only; the body of a plain request is
	// passed on as it comes (security review N8: it was cut at 16 KB)
	head := &io.LimitedReader{R: c, N: maxProxyHead}
	br := bufio.NewReaderSize(head, 4096)
	req, err := http.ReadRequest(br)
	if err != nil {
		answer(c, http.StatusBadRequest)
		return
	}
	head.N = math.MaxInt64
	if !p.authorized(req) {
		_, _ = io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"ewiki\"\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), proxyDialTimeout)
	defer cancel()
	switch {
	case req.Method == http.MethodConnect:
		target, err := p.connect(ctx, req.Host)
		if err != nil {
			p.refused(c, req.Host, err)
			return
		}
		defer target.Close()
		_ = c.SetReadDeadline(time.Time{})
		if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		p.log.Info("plugin connection", "target", req.Host)
		// what the plugin sent after the head belongs to the tunnel
		if n := br.Buffered(); n > 0 {
			head, _ := br.Peek(n)
			if _, err := target.Write(head); err != nil {
				return
			}
		}
		tunnel(c, target)
	case req.URL.IsAbs() && req.Header.Get(connectionHeader) != "":
		p.forwardWithConnection(ctx, c, req)
	case req.URL.IsAbs() && req.URL.Scheme == "http":
		p.forward(ctx, c, req)
	default:
		answer(c, http.StatusBadRequest)
	}
}

// authorized checks the token of the run (Basic, the password counts).
func (p *netProxy) authorized(req *http.Request) bool {
	h := req.Header.Get("Proxy-Authorization")
	raw, ok := strings.CutPrefix(h, "Basic ")
	if !ok {
		return false
	}
	dec, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return false
	}
	_, pass, ok := strings.Cut(string(dec), ":")
	return ok && subtle.ConstantTimeCompare([]byte(pass), []byte(p.token)) == 1
}

// connect checks host:port against the confirmed targets, resolves it and
// connects to an address that passed the checks.
func (p *netProxy) connect(ctx context.Context, hostport string) (net.Conn, error) {
	host, port, err := splitTarget(hostport, "443")
	if err != nil {
		return nil, err
	}
	if !p.allowed(host, port) {
		return nil, errNotAllowed
	}
	ips := []net.IP{net.ParseIP(host)}
	if ips[0] == nil {
		if ips, err = p.resolve(ctx, host); err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("the name does not resolve: %w", err)
		}
	}
	var last error = errNotAllowed
	for _, ip := range ips {
		if !p.policy.AllowInternal && netguard.Internal(ip) {
			last = netguard.ErrBlocked
			continue
		}
		c, err := p.dial(ctx, "tcp", net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

// allowed reports whether host:port is a confirmed target.
func (p *netProxy) allowed(host, port string) bool {
	for _, t := range p.policy.Targets {
		th, tp, err := splitTarget(t, "443")
		if err == nil && strings.EqualFold(th, host) && tp == port {
			return true
		}
	}
	return false
}

// splitTarget splits "host[:port]" and checks both parts.
func splitTarget(s, defaultPort string) (string, string, error) {
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		host, port = s, defaultPort
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	n, err := strconv.Atoi(port)
	if host == "" || strings.ContainsAny(host, "/@ \t\r\n") || err != nil || n < 1 || n > 65535 {
		return "", "", fmt.Errorf("invalid target %q", s)
	}
	return host, strconv.Itoa(n), nil
}

// forward sends one plain HTTP request to a confirmed target and copies
// the answer back. The proxy's own headers stay with the proxy.
func (p *netProxy) forward(ctx context.Context, c net.Conn, req *http.Request) {
	port := req.URL.Port()
	if port == "" {
		port = "80"
	}
	target, err := p.connect(ctx, net.JoinHostPort(req.URL.Hostname(), port))
	if err != nil {
		p.refused(c, req.URL.Host, err)
		return
	}
	defer target.Close()
	_ = c.SetReadDeadline(time.Now().Add(proxyIdleTimeout))
	_ = target.SetDeadline(time.Now().Add(proxyIdleTimeout))
	req.Header.Del("Proxy-Authorization")
	req.Header.Del("Proxy-Connection")
	req.Close = true // one request per connection
	req.RequestURI = ""
	if err := req.Write(target); err != nil {
		answer(c, http.StatusBadGateway)
		return
	}
	p.log.Info("plugin request", "target", req.URL.Host)
	_, _ = io.Copy(c, target)
}

// refused answers a target the plugin may not reach, without details of
// the wiki's network.
func (p *netProxy) refused(c net.Conn, target string, err error) {
	p.log.Warn("plugin connection refused", "target", target, "err", err)
	switch {
	case errors.Is(err, errNotAllowed), errors.Is(err, netguard.ErrBlocked):
		answer(c, http.StatusForbidden)
	default:
		answer(c, http.StatusBadGateway)
	}
}

func answer(c net.Conn, code int) {
	_, _ = fmt.Fprintf(c, "HTTP/1.1 %d %s\r\nConnection: close\r\nContent-Length: 0\r\n\r\n", code, http.StatusText(code))
}

// tunnel copies both ways until one side ends or is idle too long.
func tunnel(a, b net.Conn) {
	// each direction reports its end, also after a panic (safe.GoErr)
	done := make(chan error, 2)
	cp := func(dst, src net.Conn) {
		buf := make([]byte, 32<<10)
		for {
			_ = src.SetReadDeadline(time.Now().Add(proxyIdleTimeout))
			n, err := src.Read(buf)
			if n > 0 {
				if _, werr := dst.Write(buf[:n]); werr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}
	safe.GoErr(nil, "plugin network: tunnel", done, func() error { cp(a, b); return nil })
	safe.GoErr(nil, "plugin network: tunnel", done, func() error { cp(b, a); return nil })
	<-done
	// the other direction gets until its next read to finish
	_ = a.SetReadDeadline(time.Now().Add(time.Second))
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	<-done
}

// The headers of a request with a connection (plan-sdk-verbindungen-
// technik.md, decision C of 14.12.2026): the plugin sends the request in
// absolute form (GET https://host/path) over its private socket, which
// never leaves the computer, and names the connection; for a connection
// of a person it sends the call token of that person's call along.
const (
	connectionHeader = "Ewiki-Connection" // "name", or "name; instance"
	callHeader       = "Ewiki-Call"
	// connectionStatusHeader tells the plugin why there was no credential.
	connectionStatusHeader = "Ewiki-Connection-Status"
)

// forwardWithConnection sends one request of the plugin with the
// credential of a connection. The wiki speaks TLS with the service itself
// (checked against the system certificates and the trust list of plugin
// connections), so it can add the credential; the plugin never sees it.
// The host must be a confirmed target and one of the connection's hosts;
// plain http only to this computer where internal addresses are allowed.
// Every header of the proxy and of the wiki is removed, a header the
// credential goes into is replaced, and redirects are not followed (the
// plugin gets them and asks again, checked again).
func (p *netProxy) forwardWithConnection(ctx context.Context, c net.Conn, req *http.Request) {
	name, instance := parseConnection(req.Header.Get(connectionHeader))
	tok := req.Header.Get(callHeader)
	host, port := strings.TrimSuffix(strings.ToLower(req.URL.Hostname()), "."), req.URL.Port()
	plain := req.URL.Scheme == "http"
	switch {
	case p.credential == nil || name == "":
		answer(c, http.StatusBadRequest)
		return
	case req.URL.Scheme != "https" && !(plain && p.policy.AllowInternal && loopbackName(host)):
		p.refused(c, req.URL.Host, errNotAllowed)
		return
	case req.URL.User != nil:
		answer(c, http.StatusBadRequest)
		return
	}
	if port == "" {
		port = "443"
		if plain {
			port = "80"
		}
	}
	if !p.allowed(host, port) {
		p.refused(c, req.URL.Host, errNotAllowed) // before any credential is looked for
		return
	}
	cred, err := p.credential(ctx, tok, name, instance, host, port)
	if err != nil {
		p.log.Warn("plugin connection without credential", "connection", name, "target", req.URL.Host, "err", err)
		state, code := "refused", http.StatusForbidden
		switch {
		case errors.Is(err, ErrNotConnected):
			state, code = "not_connected", http.StatusUnauthorized
		case errors.Is(err, ErrConnectionExpired):
			state, code = "expired", http.StatusUnauthorized
		case !errors.Is(err, ErrNotAllowedHere):
			state, code = "error", http.StatusBadGateway
		}
		_, _ = fmt.Fprintf(c, "HTTP/1.1 %d %s\r\n%s: %s\r\nConnection: close\r\nContent-Length: 0\r\n\r\n", code, http.StatusText(code), connectionStatusHeader, state)
		return
	}
	target, err := p.connect(ctx, net.JoinHostPort(host, port))
	if err != nil {
		p.refused(c, req.URL.Host, err)
		return
	}
	defer target.Close()
	if !plain {
		tc := tls.Client(target, &tls.Config{ServerName: host, RootCAs: cred.Roots, MinVersion: tls.VersionTLS12})
		if err := tc.HandshakeContext(ctx); err != nil {
			p.log.Warn("plugin connection: TLS", "target", req.URL.Host, "err", err)
			answer(c, http.StatusBadGateway)
			return
		}
		target = tc
	}
	_ = c.SetReadDeadline(time.Now().Add(proxyIdleTimeout))
	_ = target.SetDeadline(time.Now().Add(proxyIdleTimeout))
	for k := range req.Header {
		l := strings.ToLower(k)
		if strings.HasPrefix(l, "proxy-") || strings.HasPrefix(l, "ewiki-") {
			req.Header.Del(k)
		}
	}
	req.Header.Del(cred.Header)
	req.Header.Set(cred.Header, cred.Value)
	req.Host = req.URL.Host // the host checked, not another name on the same server
	req.Close = true        // one request per connection
	req.RequestURI = ""
	if err := req.Write(target); err != nil {
		answer(c, http.StatusBadGateway)
		return
	}
	p.log.Info("plugin request with a connection", "connection", name, "target", req.URL.Host)
	_, _ = io.Copy(c, target)
}

// parseConnection reads "name" or "name; instance".
func parseConnection(v string) (name string, instance bool) {
	name, rest, _ := strings.Cut(v, ";")
	name = strings.TrimSpace(name)
	switch strings.TrimSpace(rest) {
	case "":
		return name, false
	case "instance":
		return name, true
	}
	return "", false
}

// loopbackName reports whether host names this computer.
func loopbackName(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
