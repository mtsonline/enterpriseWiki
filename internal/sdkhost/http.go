//go:build linux

package sdkhost

// Calls from the browser to a plugin (phase P3b): the wiki has checked
// the request already (sign-in, CSRF, limits, the permission and the
// parameters of the action) when it hands it to ForwardHTTP. Here the
// request goes to the plugin as a stream (Plugin.HandleHTTP) and the
// answer back, under the rules of the contract:
//
//   - only harmless request headers reach the plugin – never cookies,
//     Authorization or the address of the caller;
//   - only a fixed list of answer headers of the plugin reaches the
//     browser (others, such as Set-Cookie, are dropped); Location only
//     inside the wiki; the host adds its own security headers (the answer
//     is sandboxed: a plugin brings no script into the wiki);
//   - bodies are limited both ways and sent in chunks of 64 KiB;
//   - every request gets a call token, bound to this request, this person
//     and this plugin, valid at most CallTokenTTL and only until the
//     request ends: with it the plugin acts for the person when it calls
//     the host back (the intersection of the person's and the plugin's
//     rights – checked where the host answers such calls).

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// CallTokenHeader is the metadata key of the call token (as the SDK names it).
const CallTokenHeader = plugin.CallTokenHeader

const chunkSize = 64 << 10

// requestHeaders may reach the plugin.
var requestHeaders = []string{"Accept", "Accept-Language", "Content-Type", "If-Match", "If-None-Match", "Range"}

// responseHeaders may come from the plugin.
var responseHeaders = map[string]bool{"Content-Type": true, "Content-Disposition": true, "Cache-Control": true,
	"Etag": true, "Last-Modified": true, "Location": true}

// Call is a request the wiki has checked and hands to the plugin.
type Call struct {
	RequestID string
	Principal *pluginv1.Principal
	Site      string
	Language  string
	ActionID  string
	// Path below /api/v1/x/<plugin-id>/ (without the leading slash).
	Path           string
	PathParamsJSON string
	MaxBody        int64 // bytes of the request body
	MaxResponse    int64 // bytes of the answer body
	// Identity is the wiki's own record of whom the request acts for. The
	// host keeps it with the call token and hands it back to the Backend
	// unchanged, so that a check for the person uses exactly the identity
	// of the request (an API key's limits, --as), not a new sign-in.
	Identity any
}

// ErrBadAnswer marks an answer of the plugin that breaks the contract.
var ErrBadAnswer = errors.New("the plugin's answer breaks the contract")

// caller is what a call token stands for.
type caller struct {
	Caller
	expires time.Time
}

// newCallToken registers a call token for c; the returned function
// withdraws it.
func (p *Plugin) newCallToken(c Call) (string, func(), error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	tok := hex.EncodeToString(raw)
	p.mu.Lock()
	if p.tokens == nil {
		p.tokens = map[string]caller{}
	}
	p.tokens[tok] = caller{Caller: Caller{Principal: c.Principal, Site: c.Site, Identity: c.Identity}, expires: time.Now().Add(p.spec.Limits.CallTokenTTL)}
	p.mu.Unlock()
	return tok, func() {
		p.mu.Lock()
		delete(p.tokens, tok)
		p.mu.Unlock()
	}, nil
}

// CallerOf returns whom a call of the plugin to the host acts for: the
// person of a valid call token in the metadata, or nil for the plugin's
// own account. A token that is unknown or expired is an error, never the
// plugin account.
func (p *Plugin) CallerOf(ctx context.Context) (*Caller, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	got := md.Get(CallTokenHeader)
	if len(got) == 0 {
		return nil, nil
	}
	if len(got) != 1 {
		return nil, errors.New("more than one call token")
	}
	p.mu.Lock()
	c, found := p.tokens[got[0]]
	p.mu.Unlock()
	if !found || time.Now().After(c.expires) {
		return nil, errors.New("unknown or expired call token")
	}
	out := c.Caller
	return &out, nil
}

// ForwardHTTP hands the checked request r to the plugin and writes its
// answer to w. An error before anything was written leaves the answer to
// the caller (502 for ErrBadAnswer and an unavailable plugin).
func (p *Plugin) ForwardHTTP(w http.ResponseWriter, r *http.Request, c Call) error {
	client := p.Client()
	if client == nil {
		return errors.New("the plugin is not running")
	}
	tok, withdraw, err := p.newCallToken(c)
	if err != nil {
		return err
	}
	defer withdraw()
	ctx, cancel := context.WithTimeout(r.Context(), p.spec.Limits.CallTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	stream, err := client.HandleHTTP(ctx)
	if err != nil {
		return err
	}
	head := &pluginv1.HttpRequestHead{
		Context: &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal, CallToken: tok, Site: c.Site,
			Language: c.Language, Deadline: timestamppb.New(deadline), ActionId: c.ActionID},
		Method: r.Method, Path: c.Path, Query: r.URL.RawQuery, PathParamsJson: c.PathParamsJSON, Headers: map[string]string{},
	}
	for _, h := range requestHeaders {
		if v := r.Header.Get(h); v != "" {
			head.Headers[h] = v
		}
	}
	if err := stream.Send(&pluginv1.HttpRequestPart{Part: &pluginv1.HttpRequestPart_Head{Head: head}}); err != nil {
		return err
	}
	// the body, limited, in chunks
	if r.Body != nil {
		body := io.LimitReader(r.Body, c.MaxBody+1)
		buf := make([]byte, chunkSize)
		var total int64
		for {
			n, rerr := body.Read(buf)
			total += int64(n)
			if total > c.MaxBody {
				return errTooLarge
			}
			if n > 0 {
				if err := stream.Send(&pluginv1.HttpRequestPart{Part: &pluginv1.HttpRequestPart_Body{Body: &pluginv1.Chunk{Data: append([]byte(nil), buf[:n]...)}}}); err != nil {
					return err
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				return rerr
			}
		}
	}
	if err := stream.CloseSend(); err != nil {
		return err
	}

	// the answer: first the head, then the body
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	rh := first.GetHead()
	if rh == nil || rh.GetStatus() < 200 || rh.GetStatus() > 599 {
		return fmt.Errorf("%w: no valid head", ErrBadAnswer)
	}
	// headers outside the list never reach the browser (Set-Cookie, own
	// security headers ...); a broken value or a Location outside the wiki
	// fails the answer
	keep := map[string]string{}
	for k, v := range rh.GetHeaders() {
		name := http.CanonicalHeaderKey(k)
		if !responseHeaders[name] {
			continue
		}
		if strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("%w: header %q", ErrBadAnswer, k)
		}
		if name == "Location" && (!strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") || strings.Contains(v, "\\")) {
			return fmt.Errorf("%w: Location outside the wiki", ErrBadAnswer)
		}
		keep[name] = v
	}
	for k, v := range keep {
		w.Header().Set(k, v)
	}
	// the host's security headers: no script, no sniffing, no framing
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(int(rh.GetStatus()))
	var sent int64
	for {
		part, err := stream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return errWritten{err}
		}
		chunk := part.GetBody()
		if chunk == nil {
			return errWritten{fmt.Errorf("%w: a second head", ErrBadAnswer)}
		}
		sent += int64(len(chunk.GetData()))
		if sent > c.MaxResponse {
			return errWritten{fmt.Errorf("%w: answer too large", ErrBadAnswer)}
		}
		if _, err := w.Write(chunk.GetData()); err != nil {
			return errWritten{err}
		}
	}
}

// errTooLarge: the request body is larger than the action allows.
var errTooLarge = errors.New("request body too large")

// IsTooLarge reports whether ForwardHTTP refused the request body.
func IsTooLarge(err error) bool { return errors.Is(err, errTooLarge) }

// errWritten wraps an error after the answer was begun: the caller can
// only log it (the client sees a cut answer).
type errWritten struct{ error }

func (e errWritten) Unwrap() error { return e.error }

// AnswerStarted reports whether ForwardHTTP had begun the answer when err
// happened.
func AnswerStarted(err error) bool {
	var w errWritten
	return errors.As(err, &w)
}
