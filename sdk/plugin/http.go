package plugin

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// CallTokenHeader is the metadata key of the call token.
const CallTokenHeader = "ewiki-call-token" // #nosec G101 -- the name of a metadata key, not a credential

// MaxBody is the largest request body ServeHTTP takes: the most the host
// can allow for an action (expert setting core.plugins.sdk_body_max_kb at
// its highest); the host limits each action before.
const MaxBody = 64 << 20

type callKey struct{}

// Call returns the context of the request a handler serves (nil outside
// ServeHTTP): who asked, the site, the language and the call token.
func Call(ctx context.Context) *pluginv1.CallContext {
	c, _ := ctx.Value(callKey{}).(*pluginv1.CallContext)
	return c
}

// WithCall returns ctx carrying c as the context of a request, as
// ServeHTTP does: for the tests of a plugin's handlers (see the tests made
// by ewiki-plugin new).
func WithCall(ctx context.Context, c *pluginv1.CallContext) context.Context {
	return context.WithValue(ctx, callKey{}, c)
}

// ForCall makes ctx carry the call token of the request: calls to the host
// with it act for the person who asked (with the intersection of the
// person's and the plugin's rights). Without it, the plugin acts with its
// own account.
func ForCall(ctx context.Context) context.Context {
	if c := Call(ctx); c != nil && c.GetCallToken() != "" {
		return metadata.AppendToOutgoingContext(ctx, CallTokenHeader, c.GetCallToken())
	}
	return ctx
}

// ServeHTTP answers Plugin.HandleHTTP with an ordinary http.Handler: the
// request arrives as an *http.Request (path relative to the plugin, the
// call context in its context, see Call), the answer goes back in chunks.
//
//	func (p *myPlugin) HandleHTTP(s grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart]) error {
//		return plugin.ServeHTTP(s, p.mux)
//	}
func ServeHTTP(s grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart], h http.Handler) error {
	first, err := s.Recv()
	if err != nil {
		return err
	}
	head := first.GetHead()
	if head == nil {
		return errors.New("plugin: the request begins without its head")
	}
	var body bytes.Buffer
	for {
		part, err := s.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if part.GetBody() == nil {
			return errors.New("plugin: a second head")
		}
		if body.Len()+len(part.GetBody().GetData()) > MaxBody {
			return errors.New("plugin: request body too large")
		}
		body.Write(part.GetBody().GetData())
	}
	ctx := context.WithValue(s.Context(), callKey{}, head.GetContext())
	u := &url.URL{Path: "/" + head.GetPath(), RawQuery: head.GetQuery()}
	req, err := http.NewRequestWithContext(ctx, head.GetMethod(), u.String(), &body)
	if err != nil {
		return err
	}
	for k, v := range head.GetHeaders() {
		req.Header.Set(k, v)
	}
	req.ContentLength = int64(body.Len())
	w := &streamWriter{s: s, header: http.Header{}}
	h.ServeHTTP(w, req)
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.err
}

// streamWriter sends an answer as the head and body chunks of the stream.
type streamWriter struct {
	s      grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart]
	header http.Header
	wrote  bool
	err    error
}

func (w *streamWriter) Header() http.Header { return w.header }

func (w *streamWriter) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	h := map[string]string{}
	for k := range w.header {
		h[k] = w.header.Get(k)
	}
	// #nosec G115 -- an HTTP status
	w.err = w.s.Send(&pluginv1.HttpResponsePart{Part: &pluginv1.HttpResponsePart_Head{Head: &pluginv1.HttpResponseHead{Status: int32(status), Headers: h}}})
}

func (w *streamWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		if w.header.Get("Content-Type") == "" {
			w.header.Set("Content-Type", http.DetectContentType(b))
		}
		w.WriteHeader(http.StatusOK)
	}
	if w.err != nil {
		return 0, w.err
	}
	for off := 0; off < len(b); off += 64 << 10 {
		end := min(off+64<<10, len(b))
		if err := w.s.Send(&pluginv1.HttpResponsePart{Part: &pluginv1.HttpResponsePart_Body{Body: &pluginv1.Chunk{Data: b[off:end]}}}); err != nil {
			w.err = err
			return off, err
		}
	}
	return len(b), nil
}
