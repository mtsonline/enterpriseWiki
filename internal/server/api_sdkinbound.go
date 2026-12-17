package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Inbound endpoints of SDK plugins (plan-sdk-eingehende-endpunkte-technik.md):
// another system calls /api/v1/x/<plugin>/<path> of an action with
// category PROTOCOL. No session, key or CSRF token counts here: the
// request is the other system's, and only its signature decides
// (sdkplugins.VerifyInbound) with the secret from the plugin's settings.
// The host limits the rate per endpoint, refuses a signature it has seen
// before (table sdk_inbound_seen), and audits every request. The plugin
// is called as KIND_SYSTEM; its call token carries no person, so calls
// back to the wiki have only the rights of the plugin's own account.

// sdkInbound reports a request to an inbound endpoint of an SDK plugin
// (before the router: the path is /api/v1/x/<plugin>/<path>).
func (s *Server) sdkInbound(r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, "/api/v1/x/")
	if !ok || s.app.Instance == nil || (r.Method != http.MethodPost && r.Method != http.MethodPut) {
		return false
	}
	// only where the router hands the request to the SDK plugins (a route
	// of the core or a core plugin below /api/v1/x/ wins and keeps its checks)
	if _, pattern := s.app.Mux.Handler(r); pattern != r.Method+" /api/v1/x/{plugin}/{path...}" {
		return false
	}
	pluginID, path, _ := strings.Cut(rest, "/")
	return s.app.Instance.SDK.IsInbound(pluginID, r.Method, path)
}

// errInboundRefused is the only answer a refused caller gets: it does not
// tell which check failed (the audit log does).
var errInboundRefused = &apperr.Error{Status: http.StatusUnauthorized, Code: "unauthorized", Msg: "the request is not signed as this endpoint requires"}

func (s *Server) forwardInbound(w http.ResponseWriter, r *http.Request, m *sdkplugins.Manager, mt *sdkplugins.Match) error {
	ctx := r.Context()
	pluginID, a := r.PathValue("plugin"), mt.Action
	c := s.app.Config.Get()
	perMinute := float64(limits.Value(c, limits.SDKInboundPerMinute))
	if ok, wait := s.inbound.take(pluginID+"\x00"+a.GetId(), perMinute/60, int(perMinute), time.Now()); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
		return &apperr.Error{Status: http.StatusTooManyRequests, Code: "rate_limited", Msg: "too many requests to this endpoint"}
	}
	maxBody := m.MaxRequest(pluginID, limits.Bytes(c, limits.SDKCallBody))
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return apperr.BadRequest("the request could not be read")
	}
	if int64(len(body)) > maxBody {
		return &apperr.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Msg: "request body too large"}
	}
	secret, _ := c.Settings[pluginID][a.GetInbound().GetKeySetting()].(string)
	replayKeep := time.Duration(limits.Value(c, limits.SDKInboundReplayHours)) * time.Hour
	v, err := sdkplugins.VerifyInbound(a.GetInbound(), secret, r.Header, body, time.Now(), replayKeep)
	if err != nil {
		return s.refuseInbound(ctx, pluginID, a.GetId(), err)
	}
	if v.Seen != nil {
		fresh, err := s.rememberInbound(ctx, pluginID, a.GetId(), v)
		if err != nil {
			return err
		}
		if !fresh {
			return s.refuseInbound(ctx, pluginID, a.GetId(), sdkplugins.ErrInbound{Reason: "replay"})
		}
	}
	if err := mt.Check(r.URL.Query(), body); err != nil {
		s.forgetInbound(ctx, pluginID, a.GetId(), v)
		return apperr.BadRequest("invalid request: %v", err)
	}
	if err := audit.Log(ctx, s.app.DB, "plugin.inbound", "plugin", 0, nil, map[string]string{"plugin": pluginID, "action": a.GetId()}); err != nil {
		s.forgetInbound(ctx, pluginID, a.GetId(), v)
		return err
	}
	s.inboundState(ctx, `INSERT INTO sdk_inbound_stats (plugin, action, ok_at) VALUES ($1, $2, now())
		ON CONFLICT (plugin, action) DO UPDATE SET ok_at = now()`, pluginID, a.GetId())
	r.Body = io.NopCloser(bytes.NewReader(body))
	params, _ := json.Marshal(mt.PathParams)
	call := sdkhost.Call{
		RequestID: newRequestID(), Principal: &pluginv1.Principal{Kind: pluginv1.Principal_KIND_SYSTEM, System: a.GetId()},
		Site: s.app.Site, ActionID: a.GetId(), Path: r.PathValue("path"), PathParamsJSON: string(params),
		MaxBody: maxBody, MaxResponse: limits.Bytes(c, limits.SDKCallAnswer), PassHeaders: mt.PassHeaders(),
	}
	err = m.Forward(mt, w, r, call)
	switch {
	case err == nil:
		return nil
	case sdkhost.AnswerStarted(err):
		s.app.Log.Warn("SDK plugin answer broken off", "plugin", pluginID, "action", a.GetId(), "err", err)
		return nil
	}
	// the plugin did not take the request: the other system may send the
	// same one again, so its signature must not count as seen
	s.forgetInbound(ctx, pluginID, a.GetId(), v)
	if sdkhost.IsTooLarge(err) {
		return &apperr.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Msg: "request body too large"}
	}
	s.app.Log.Warn("SDK plugin did not answer", "plugin", pluginID, "action", a.GetId(), "err", err)
	return &apperr.Error{Status: http.StatusBadGateway, Code: "plugin_unavailable", Msg: "the plugin did not answer"}
}

// refuseInbound audits why a request was refused and answers 401.
func (s *Server) refuseInbound(ctx context.Context, pluginID, action string, why error) error {
	var refusal sdkplugins.ErrInbound
	if !errors.As(why, &refusal) {
		return why
	}
	if err := audit.Log(ctx, s.app.DB, "plugin.inbound.refused", "plugin", 0, nil,
		map[string]string{"plugin": pluginID, "action": action, "reason": refusal.Reason}); err != nil {
		return err
	}
	s.inboundState(ctx, `INSERT INTO sdk_inbound_stats (plugin, action, refused_at, refused, reason) VALUES ($1, $2, now(), 1, $3)
		ON CONFLICT (plugin, action) DO UPDATE SET refused_at = now(), refused = sdk_inbound_stats.refused + 1, reason = $3`, pluginID, action, refusal.Reason)
	return errInboundRefused
}

// inboundState records the state of an endpoint for the administration
// (a failure is only logged: the audit log holds every request).
func (s *Server) inboundState(ctx context.Context, sql string, args ...any) {
	if _, err := s.app.DB.Exec(context.WithoutCancel(ctx), sql, args...); err != nil {
		s.app.Log.Warn("inbound endpoint: state not recorded", "err", err)
	}
}

// InboundEndpoint is an inbound endpoint of an SDK plugin as the
// administration sees it: the address to enter at the other system, how
// requests are checked, and what came lately.
type InboundEndpoint struct {
	Action       string     `json:"action"`
	URL          string     `json:"url"`
	Verification string     `json:"verification"`
	OKAt         *time.Time `json:"ok_at"`
	RefusedAt    *time.Time `json:"refused_at"`
	Refused      int64      `json:"refused"`
	Reason       string     `json:"reason"`
}

// inboundEndpoints lists the inbound endpoints of a plugin with their state.
func (s *Server) inboundEndpoints(r *http.Request, pluginID string) ([]InboundEndpoint, error) {
	out := []InboundEndpoint{}
	byAction := map[string]int{}
	base := strings.TrimRight(s.app.Config.Get().Server.BaseURL, "/")
	for _, p := range s.app.Instance.SDK.List() {
		if p.ID != pluginID {
			continue
		}
		for _, a := range p.Actions {
			if a.Inbound == "" {
				continue
			}
			byAction[a.ID] = len(out)
			out = append(out, InboundEndpoint{Action: a.ID, URL: base + "/api/v1/x/" + pluginID + "/" + a.Path, Verification: a.Inbound})
		}
	}
	rows, err := s.app.DB.Query(r.Context(), `SELECT action, ok_at, refused_at, refused, reason FROM sdk_inbound_stats WHERE plugin = $1`, pluginID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x InboundEndpoint
		if err := rows.Scan(&x.Action, &x.OKAt, &x.RefusedAt, &x.Refused, &x.Reason); err != nil {
			return nil, err
		}
		if i, ok := byAction[x.Action]; ok {
			out[i].OKAt, out[i].RefusedAt, out[i].Refused, out[i].Reason = x.OKAt, x.RefusedAt, x.Refused, x.Reason
		}
	}
	return out, rows.Err()
}

// rememberInbound records a signature until it expires; false: it is
// already there and not expired (a replay). An expired entry is taken over.
func (s *Server) rememberInbound(ctx context.Context, pluginID, action string, v sdkplugins.Verified) (bool, error) {
	var fresh bool
	err := s.app.DB.QueryRow(ctx, `INSERT INTO sdk_inbound_seen (plugin, action, digest, expires_at) VALUES ($1, $2, $3, now() + make_interval(secs => $4))
		ON CONFLICT (plugin, action, digest) DO UPDATE SET expires_at = EXCLUDED.expires_at WHERE sdk_inbound_seen.expires_at < now()
		RETURNING true`, pluginID, action, v.Seen, v.Keep.Seconds()).Scan(&fresh)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return fresh, err
}

// forgetInbound removes a signature recorded for a request the plugin did
// not take (best effort: the entry expires anyway).
func (s *Server) forgetInbound(ctx context.Context, pluginID, action string, v sdkplugins.Verified) {
	if v.Seen == nil {
		return
	}
	if _, err := s.app.DB.Exec(context.WithoutCancel(ctx), `DELETE FROM sdk_inbound_seen WHERE plugin = $1 AND action = $2 AND digest = $3`,
		pluginID, action, v.Seen); err != nil {
		s.app.Log.Warn("inbound endpoint: a signature not forgotten", "plugin", pluginID, "action", action, "err", err)
	}
}
