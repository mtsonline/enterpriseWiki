package plugin

import (
	"bufio"
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

// HTTPClient returns a client that reaches other servers the way the
// sandbox allows: through the host's proxy, which lets through only the
// targets the administrator confirmed (net:<host>[:<port>] in the
// manifest). HTTPS goes through a tunnel, so the host never sees its
// content; plain HTTP is forwarded. Direct TCP connections are refused
// by the sandbox.
func (h *Host) HTTPClient(timeout time.Duration) *http.Client {
	proxy := &url.URL{Scheme: "http", Host: "ewiki-proxy", User: url.UserPassword("plugin", h.netToken)}
	socket := h.netProxy
	d := &net.Dialer{Timeout: 10 * time.Second}
	return &http.Client{Timeout: timeout, Transport: &http.Transport{
		Proxy: http.ProxyURL(proxy),
		// every connection goes to the proxy's Unix socket, whatever the
		// address the transport asks for
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return d.DialContext(ctx, "unix", socket)
		},
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConns:        8,
		IdleConnTimeout:     30 * time.Second,
	}}
}

// ConnectionClient sends requests with a connection of the plugin
// (manifest: connections) to one of its hosts. The plugin never holds the
// credential: each request goes in absolute form to the wiki's proxy,
// which speaks TLS with the service itself and adds the credential.
//
// For a connection of each person, pass the context of that person's call
// (the call token goes along); outside such a call there is none. For a
// connection of the instance, pass instance true. An answer 401 with the
// header Ewiki-Connection-Status (not_connected, expired) says the
// connection must be made first (Connections.StartConnect).
func (h *Host) ConnectionClient(ctx context.Context, name string, instance bool, timeout time.Duration) *http.Client {
	value := name
	if instance {
		value += "; instance"
	}
	tok := ""
	if c := Call(ctx); c != nil && !instance {
		tok = c.GetCallToken()
	}
	return &http.Client{Timeout: timeout, Transport: &connectionTransport{h: h, connection: value, call: tok},
		// a redirect is the plugin's to follow, checked again by the wiki
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// connectionTransport writes each request in proxy form to the socket.
type connectionTransport struct {
	h                *Host
	connection, call string
}

func (t *connectionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(req.Context(), "unix", t.h.netProxy)
	if err != nil {
		return nil, err
	}
	r := req.Clone(req.Context())
	r.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("plugin:"+t.h.netToken)))
	r.Header.Set("Ewiki-Connection", t.connection)
	if t.call != "" {
		r.Header.Set("Ewiki-Call", t.call)
	}
	if err := r.WriteProxy(c); err != nil {
		_ = c.Close()
		return nil, err
	}
	res, err := http.ReadResponse(bufio.NewReader(c), r)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	res.Body = &closeBoth{ReadCloser: res.Body, c: c}
	return res, nil
}

// closeBoth closes the answer and its connection (one request each).
type closeBoth struct {
	io.ReadCloser
	c net.Conn
}

func (b *closeBoth) Close() error {
	err := b.ReadCloser.Close()
	_ = b.c.Close()
	return err
}
