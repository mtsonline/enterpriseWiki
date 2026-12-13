package plugin

import (
	"context"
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
