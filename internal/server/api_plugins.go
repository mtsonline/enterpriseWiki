package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/plugindb"
	"github.com/mtsonline/enterprisewiki/internal/pluginmgr"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/sdk/manifest"
)

// routesPlugins registers the routes of plugins: list, switch on and off, install, update, remove.
func (s *Server) routesPlugins() {
	// action: core.plugins.list
	s.handle("GET /api/v1/admin/plugins", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		return map[string]any{"installed": s.app.Kernel.List(), "origins": s.plugins.Origins(), "catalog": s.app.Config.Get().Plugins.Catalog,
			"pending": s.plugins.Pending(), "build": s.plugins.BuildStatus(), "can_build": s.plugins.CanBuild(),
			"build_unavailable": s.plugins.BuildUnavailable(), "mode": s.plugins.Mode(), "plugins_dir": s.plugins.PluginsDir(),
			"restart_pending": s.plugins.RestartPending(), "auto_restart_on_drop": s.app.Config.Get().Plugins.AutoRestartOnDrop,
			"cluster": s.app.Config.Get().Mode == "cluster", "removable": s.removablePlugins()}, nil
	})
	// action: core.plugins.sdk.list (SDK plugins of the development mode and their state)
	s.handle("GET /api/v1/admin/plugins/sdk", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		var m *sdkplugins.Manager
		if s.app.Instance != nil {
			m = s.app.Instance.SDK
		}
		return map[string]any{"plugins": m.List()}, nil
	})
	// action: core.plugins.sdk.verify (check an SDK plugin of the development mode: its examples on the API and the command line, against a wiki of their own)
	s.handle("POST /api/v1/admin/plugins/sdk/{id}/verify", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id := r.PathValue("id")
		res, err := s.app.VerifySDKDev(r.Context(), id)
		if err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "plugin.sdk.verify", "plugin", 0, nil,
			map[string]any{"plugin": id, "passed": res.Passed, "checks": len(res.Checks)})
		return res, nil
	})
	// action: core.plugins.sdk.outbox.list (waiting or failed entries of an SDK plugin's outbox)
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/outbox", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		state := r.URL.Query().Get("state")
		if state == "" {
			state = "failed"
		}
		if state != "open" && state != "failed" {
			return nil, apperr.BadRequest("state is open or failed")
		}
		if s.app.Instance == nil {
			return nil, apperr.NotFound("outbox")
		}
		v, err := s.app.Instance.Outbox(r.Context(), r.PathValue("id"), state)
		return v, outboxErr(err)
	})
	// action: core.plugins.sdk.files.area (use and first files of an SDK plugin's own file area)
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/files", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id := r.PathValue("id")
		if !manifest.ValidID(id) {
			return nil, apperr.BadRequest("%q is not a plugin id", id)
		}
		if s.app.Instance == nil {
			return nil, apperr.NotFound("file area")
		}
		return s.app.Instance.SDKFileArea(r.Context(), id, 200)
	})
	// action: core.plugins.sdk.outbox.retry (a failed entry waits again)
	s.handle("POST /api/v1/admin/plugins/sdk/{id}/outbox/{uid}/retry", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if s.app.Instance == nil {
			return nil, apperr.NotFound("outbox")
		}
		id := r.PathValue("id")
		e, err := s.app.Instance.OutboxRetry(r.Context(), id, r.PathValue("uid"), func(e plugindb.Entry) error {
			return audit.Log(r.Context(), s.app.DB, "plugin.outbox.retry", "plugin", 0, nil,
				map[string]any{"plugin": id, "uid": e.UID, "kind": e.Kind, "error": e.Error})
		})
		return e, outboxErr(err)
	})
	// action: core.plugins.sdk.outbox.discard (critical: deletes a failed entry; needs a recent sign-in)
	s.handle("DELETE /api/v1/admin/plugins/sdk/{id}/outbox/{uid}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		if s.app.Instance == nil {
			return nil, apperr.NotFound("outbox")
		}
		id := r.PathValue("id")
		// the audit entry keeps the entry's content: discarding loses nothing
		// the log does not still show
		_, err := s.app.Instance.OutboxDiscard(r.Context(), id, r.PathValue("uid"), func(e plugindb.Entry) error {
			return audit.Log(r.Context(), s.app.DB, "plugin.outbox.discard", "plugin", 0, nil,
				map[string]any{"plugin": id, "uid": e.UID, "kind": e.Kind, "error": e.Error, "attempts": e.Attempts, "body": e.Body})
		})
		if err != nil {
			return nil, outboxErr(err)
		}
		return h.NoContent{}, nil
	})
	// action: core.plugins.sdk.events.list (waiting or failed events of an SDK plugin)
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/events", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		state := r.URL.Query().Get("state")
		if state == "" {
			state = "failed"
		}
		if state != "open" && state != "failed" {
			return nil, apperr.BadRequest("state is open or failed")
		}
		if s.app.Instance == nil {
			return nil, apperr.NotFound("events")
		}
		return s.app.Instance.Events(r.Context(), r.PathValue("id"), state)
	})
	// action: core.plugins.sdk.events.retry (a failed event is delivered again)
	s.handle("POST /api/v1/admin/plugins/sdk/{id}/events/{event}/retry", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, ev, err := s.pluginEvent(r)
		if err != nil {
			return nil, err
		}
		err = s.app.Instance.EventRetry(r.Context(), s.app.DB, id, ev, func(e app.EventsViewEntry, tx pgx.Tx) error {
			return audit.Log(r.Context(), tx, "plugin.events.retry", "plugin", 0, nil, map[string]any{"plugin": id, "event": e.ID, "type": e.Type, "error": e.Error})
		})
		if errors.Is(err, app.ErrNoFailedEvent) {
			return nil, apperr.NotFound("failed event")
		}
		return h.NoContent{}, err
	})
	// action: core.plugins.sdk.events.discard (critical: deletes a failed event; needs a recent sign-in)
	s.handle("DELETE /api/v1/admin/plugins/sdk/{id}/events/{event}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		id, ev, err := s.pluginEvent(r)
		if err != nil {
			return nil, err
		}
		// the audit entry keeps the event: discarding loses nothing the log
		// does not still show
		err = s.app.Instance.EventDiscard(r.Context(), s.app.DB, id, ev, func(e app.EventsViewEntry, tx pgx.Tx) error {
			return audit.Log(r.Context(), tx, "plugin.events.discard", "plugin", 0, nil, map[string]any{"plugin": id, "event": e.ID, "type": e.Type,
				"site": e.Site, "object_kind": e.ObjectKind, "object_id": e.ObjectID, "occurred_at": e.Occurred, "attempts": e.Attempts, "error": e.Error})
		})
		if errors.Is(err, app.ErrNoFailedEvent) {
			return nil, apperr.NotFound("failed event")
		}
		return h.NoContent{}, err
	})
	// action: core.plugins.sdk.options.get (what the administrator allowed an SDK plugin beyond its grants)
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/options", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		return s.app.Config.Get().Plugins.SDKOptions[id], nil
	})
	// action: core.plugins.sdk.options.set (critical: e-mail to other addresses, HTML, attachments, protected files; needs a recent sign-in)
	s.handle("PUT /api/v1/admin/plugins/sdk/{id}/options", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		var in config.SDKPluginOptions
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.checkMailAddresses(id, in.MailAddresses); err != nil {
			return nil, err
		}
		if err := s.app.Instance.SetPluginOptions(r.Context(), id, in); err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "plugin.sdk.options", "plugin", 0, nil,
			map[string]any{"plugin": id, "mail_external": in.MailExternal, "mail_html": in.MailHTML, "mail_attachments": in.MailAttachments, "mail_bulk": in.MailBulk, "media_protected": in.MediaProtected,
				"mail_addresses": in.MailAddresses, "mail_trust": in.MailTrust, "chat_trust": in.ChatTrust})
		return in, nil
	})
	// action: core.plugins.sdk.inbound.list (the inbound endpoints of an SDK plugin: address, verification, last requests)
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/inbound", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		list, err := s.inboundEndpoints(r, id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"endpoints": list}, nil
	})
	// action: core.plugins.sdk.mail.list (the latest e-mails to an SDK plugin: address, sender, state; never the content)
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/mail", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		list, err := s.app.InboundMails(r.Context(), id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"mails": list}, nil
	})
	// action: core.plugins.sdk.mail.retry (a failed e-mail is handed to the SDK plugin again)
	s.handle("POST /api/v1/admin/plugins/sdk/{id}/mail/{mail}/retry", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, mid, err := s.pluginMail(r)
		if err != nil {
			return nil, err
		}
		if err := s.app.RetryInboundMail(r.Context(), id, mid); errors.Is(err, app.ErrNoFailedMail) {
			return nil, apperr.NotFound("failed e-mail")
		} else if err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
	// action: core.plugins.sdk.mail.discard (critical: deletes a failed e-mail to an SDK plugin with its content; needs a recent sign-in)
	s.handle("DELETE /api/v1/admin/plugins/sdk/{id}/mail/{mail}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		id, mid, err := s.pluginMail(r)
		if err != nil {
			return nil, err
		}
		if err := s.app.DiscardInboundMail(r.Context(), id, mid); errors.Is(err, app.ErrNoFailedMail) {
			return nil, apperr.NotFound("failed e-mail")
		} else if err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
	// action: core.plugins.sdk.policies.get (the content policies of an SDK plugin and the administration's choices)
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/policies", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		list, err := s.app.PluginPolicies(r.Context(), id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"policies": list}, nil
	})
	// action: core.plugins.sdk.policies.set (critical: allow changes when a policy does not answer, show who writes; needs a recent sign-in)
	s.handle("PUT /api/v1/admin/plugins/sdk/{id}/policies", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		var in struct {
			Policies map[string]config.PolicyOptions `json:"policies"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.app.SetPluginPolicies(r.Context(), id, in.Policies); err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "plugin.sdk.policies", "plugin", 0, nil, map[string]any{"plugin": id, "policies": in.Policies})
		list, err := s.app.PluginPolicies(r.Context(), id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"policies": list}, nil
	})
	// action: core.plugins.sdk.scanner.get (the upload scanner of an SDK plugin and the choices for it)
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/scanner", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		return s.app.ScannerOf(id)
	})
	// action: core.plugins.sdk.scanner.set (critical: files may be stored unchecked; needs a recent sign-in)
	s.handle("PUT /api/v1/admin/plugins/sdk/{id}/scanner", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		var in config.ScanOptions
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.app.SetScanner(id, in); err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "plugin.sdk.scanner", "plugin", 0, nil, map[string]any{"plugin": id, "allow_on_failure": in.AllowOnFailure, "allow_unknown": in.AllowUnknown})
		return s.app.ScannerOf(id)
	})
	// action: core.plugins.sdk.previews.get (how many preview pictures and search texts an SDK plugin made on this site)
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/previews", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		return s.app.PreviewCountsOf(r.Context(), id)
	})
	// action: core.plugins.sdk.source_keep.get (how the lists of the sources of an SDK plugin are kept for their readers)
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/source-keep", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		return s.app.SourceKeepOf(id)
	})
	// action: core.plugins.sdk.source_keep.set (keeping lists from sources for their readers: personal data; needs a recent sign-in)
	s.handle("PUT /api/v1/admin/plugins/sdk/{id}/source-keep", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		var in config.SourceKeep
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.app.SetSourceKeep(r.Context(), id, in); err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "plugin.sdk.source_keep", "plugin", 0, nil, map[string]any{"plugin": id, "on": in.On, "seconds": in.Seconds})
		return s.app.SourceKeepOf(id)
	})
	// action: core.plugins.sources.check (origin level of a source before installing)
	s.handle("POST /api/v1/admin/plugins/origin", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		var in struct {
			Source string `json:"source"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.plugins.CheckSource(in.Source)
	})
	// action: core.plugins.sources.list
	s.handle("GET /api/v1/admin/plugins/sources", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		c := s.app.Config.Get().Plugins
		list := c.TrustedSources
		if list == nil {
			list = []config.TrustedSource{}
		}
		return map[string]any{"sources": list, "allow_external": c.ExternalAllowed()}, nil
	})
	// action: core.plugins.sources.add (critical: needs a recent sign-in)
	s.handle("POST /api/v1/admin/plugins/sources", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		var in config.TrustedSource
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		norm, err := pluginmgr.NormalizeTrusted(in.Prefix)
		if err != nil {
			return nil, apperr.BadRequest("%s", err.Error())
		}
		if err := s.app.Config.Base().Update(func(c *config.Config) error {
			return pluginmgr.SetTrustedSources(c, append(slices.Clone(c.Plugins.TrustedSources), config.TrustedSource{Prefix: norm, Note: in.Note}))
		}); err != nil {
			return nil, err
		}
		s.auditSettings(r, "plugin.sources.add", norm)
		return h.Created{V: config.TrustedSource{Prefix: norm, Note: strings.TrimSpace(in.Note)}}, nil
	})
	// action: core.plugins.sources.remove
	s.handle("DELETE /api/v1/admin/plugins/sources", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		prefix := r.URL.Query().Get("prefix")
		found := false
		if err := s.app.Config.Base().Update(func(c *config.Config) error {
			c.Plugins.TrustedSources = slices.DeleteFunc(slices.Clone(c.Plugins.TrustedSources), func(t config.TrustedSource) bool {
				if t.Prefix == prefix {
					found = true
				}
				return t.Prefix == prefix
			})
			return nil
		}); err != nil {
			return nil, err
		}
		if !found {
			return nil, apperr.NotFound("trusted source")
		}
		s.auditSettings(r, "plugin.sources.remove", prefix)
		return h.NoContent{}, nil
	})
	// Access data of plugin sources (private repositories). The token is
	// written once and never shown again (neither API nor audit log).
	// action: core.plugins.credentials.list
	s.handle("GET /api/v1/admin/plugins/credentials", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		out := []pluginmgr.CredentialView{}
		for _, c := range s.app.Config.Base().Raw().Plugins.Credentials {
			out = append(out, pluginmgr.ViewCredential(c))
		}
		return map[string]any{"credentials": out}, nil
	})
	// action: core.plugins.credentials.set (critical: needs a recent sign-in)
	s.handle("PUT /api/v1/admin/plugins/credentials", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		var in struct {
			Prefix   string `json:"prefix"`
			Username string `json:"username"`
			Token    string `json:"token"`
			Note     string `json:"note"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		var saved config.SourceCredential
		if err := s.app.Config.Base().Update(func(c *config.Config) error {
			var err error
			saved, err = pluginmgr.SetCredential(c, config.SourceCredential{Prefix: in.Prefix, Username: in.Username, Token: in.Token, Note: in.Note})
			return err
		}); err != nil {
			return nil, err
		}
		s.auditSettings(r, "plugin.credentials.set", saved.Prefix)
		return pluginmgr.ViewCredential(saved), nil
	})
	// action: core.plugins.credentials.remove
	s.handle("DELETE /api/v1/admin/plugins/credentials", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		prefix := r.URL.Query().Get("prefix")
		found := false
		if err := s.app.Config.Base().Update(func(c *config.Config) error {
			c.Plugins.Credentials = slices.DeleteFunc(slices.Clone(c.Plugins.Credentials), func(x config.SourceCredential) bool {
				if x.Prefix == prefix {
					found = true
				}
				return x.Prefix == prefix
			})
			return nil
		}); err != nil {
			return nil, err
		}
		if !found {
			return nil, apperr.NotFound("access data")
		}
		s.auditSettings(r, "plugin.credentials.remove", prefix)
		return h.NoContent{}, nil
	})
	// action: core.plugins.sources.external (allow or forbid external core
	// plugins; allowing needs a recent sign-in)
	s.handle("PUT /api/v1/admin/plugins/sources/external", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		var in struct {
			Allow bool `json:"allow"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if in.Allow {
			if err := requireRecentSignIn(r); err != nil {
				return nil, err
			}
		}
		if err := s.app.Config.Base().Update(func(c *config.Config) error { c.Plugins.AllowExternal = &in.Allow; return nil }); err != nil {
			return nil, err
		}
		s.auditSettings(r, "plugin.sources.external", fmt.Sprintf("allow=%v", in.Allow))
		return in, nil
	})
	// action: core.plugins.options
	s.handle("PUT /api/v1/admin/plugins/options", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil { // installed plugins and the process are shared by all sites
			return nil, err
		}
		var in struct {
			AutoRestartOnDrop bool `json:"auto_restart_on_drop"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.app.Config.Base().Update(func(c *config.Config) error { c.Plugins.AutoRestartOnDrop = in.AutoRestartOnDrop; return nil }); err != nil {
			return nil, err
		}
		s.auditSettings(r, "plugin.options", fmt.Sprintf("auto_restart_on_drop=%v", in.AutoRestartOnDrop))
		return in, nil
	})
	// action: core.plugins.enable
	s.handle("POST /api/v1/admin/plugins/{id}/enable", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		err := s.app.Kernel.SetEnabled(r.Context(), r.PathValue("id"), true)
		s.auditSettings(r, "plugin.enable", r.PathValue("id"))
		return h.NoContent{}, err
	})
	// action: core.plugins.disable
	s.handle("POST /api/v1/admin/plugins/{id}/disable", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		err := s.app.Kernel.SetEnabled(r.Context(), r.PathValue("id"), false)
		s.auditSettings(r, "plugin.disable", r.PathValue("id"))
		return h.NoContent{}, err
	})
	// action: core.plugins.install
	s.handle("POST /api/v1/admin/plugins/install", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil { // installed plugins and the process are shared by all sites
			return nil, err
		}
		var in struct {
			Source string `json:"source"` // git URL, github.com/owner/repo, catalog id or local directory
			Ref    string `json:"ref"`
			// AcceptExternal confirms the warning for a source that is
			// neither official nor trusted (needed for every installation).
			AcceptExternal bool `json:"accept_external"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		res, err := s.plugins.Install(r.Context(), in.Source, in.Ref, pluginmgr.InstallOptions{AcceptExternal: in.AcceptExternal, By: handleOf(r)})
		if err != nil {
			return nil, err
		}
		s.auditSettings(r, "plugin.install", fmt.Sprintf("%s level=%s source=%s commit=%s accepted=%v",
			res.ID, res.Origin.Level, res.Origin.Source, res.Origin.Commit, res.Origin.Accepted))
		return s.buildAfterChange(r.Context(), res, "install"), nil
	})
	// action: core.plugins.remove
	s.handle("DELETE /api/v1/admin/plugins/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil { // installed plugins and the process are shared by all sites
			return nil, err
		}
		if err := s.plugins.Remove(r.Context(), r.PathValue("id")); err != nil {
			return nil, err
		}
		s.auditSettings(r, "plugin.remove", r.PathValue("id"))
		return s.buildAfterChange(r.Context(), nil, "remove"), nil
	})
	// action: core.plugins.build
	s.handle("POST /api/v1/admin/plugins/build", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil { // installed plugins and the process are shared by all sites
			return nil, err
		}
		st, err := s.plugins.StartBuild(r.Context(), "manual")
		return h.Accepted{V: st}, err
	})
	// action: core.plugins.restart
	s.handle("POST /api/v1/admin/restart", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil { // installed plugins and the process are shared by all sites
			return nil, err
		}
		if s.app.Config.Get().Mode != "cluster" {
			if err := s.plugins.ScheduleRestart(); err != nil {
				return nil, err
			}
		} else {
			s.plugins.RestartAll(r.Context()) // one node after the other
		}
		s.auditSettings(r, "system.restart", "")
		return h.Accepted{V: map[string]string{"status": "restarting"}}, nil
	})
}

// buildAfterChange starts the build after an installation or removal; the
// server restarts automatically when it succeeded.
func (s *Server) buildAfterChange(ctx context.Context, res *pluginmgr.InstallResult, trigger string) map[string]any {
	out := map[string]any{"building": false}
	if res != nil {
		out["id"], out["name"], out["version"], out["dir"], out["upgrade"] = res.ID, res.Name, res.Version, res.Dir, res.Upgrade
		out["origin"] = res.Origin
	}
	if !s.plugins.CanBuild() {
		out["rebuild_required"] = true
		return out
	}
	if _, err := s.plugins.StartBuild(ctx, trigger); err != nil {
		out["rebuild_required"], out["error"] = true, err.Error()
		return out
	}
	out["building"] = true
	return out
}

// removablePlugins lists plugins whose source can be removed (Docker images:
// only the additional ones in the data directory).
func (s *Server) removablePlugins() []string {
	out := []string{}
	disk, dirs, err := s.plugins.OnDisk()
	if err != nil {
		return out
	}
	for id := range dirs {
		if mf := disk[id]; mf != nil && !mf.Required {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// outboxErr turns errors of an SDK plugin's outbox into answers.
func outboxErr(err error) error {
	switch {
	case errors.Is(err, plugindb.ErrNoDatabase):
		return apperr.NotFound("plugin database")
	case errors.Is(err, plugindb.ErrNoEntry):
		return apperr.NotFound("failed entry")
	}
	return err
}

// pluginEvent reads the plugin and the event of a route about one event.
func (s *Server) pluginEvent(r *http.Request) (string, int64, error) {
	if s.app.Instance == nil {
		return "", 0, apperr.NotFound("failed event")
	}
	ev, err := strconv.ParseInt(r.PathValue("event"), 10, 64)
	if err != nil || ev <= 0 {
		return "", 0, apperr.NotFound("failed event")
	}
	return r.PathValue("id"), ev, nil
}

// pluginMail is the plugin and the e-mail of the route.
func (s *Server) pluginMail(r *http.Request) (string, int64, error) {
	id, err := s.sdkPluginID(r)
	if err != nil {
		return "", 0, err
	}
	mid, err := strconv.ParseInt(r.PathValue("mail"), 10, 64)
	if err != nil || mid <= 0 {
		return "", 0, apperr.NotFound("failed e-mail")
	}
	return id, mid, nil
}

// sdkPluginID is the id of a configured SDK plugin in the route.
func (s *Server) sdkPluginID(r *http.Request) (string, error) {
	id := r.PathValue("id")
	if s.app.Instance != nil {
		for _, p := range s.app.Instance.SDK.List() {
			if p.ID == id && id != "" {
				return id, nil
			}
		}
	}
	return "", apperr.NotFound("plugin")
}

// checkMailAddresses: only addresses of inbound_mail the plugin declares
// (with the grant mail.inbound confirmed) may be approved, each once.
func (s *Server) checkMailAddresses(pluginID string, approved []string) error {
	declared := map[string]bool{}
	for _, a := range s.app.Instance.SDK.MailAddresses() {
		if a.Plugin == pluginID {
			declared[a.Def.GetAddress()] = true
		}
	}
	seen := map[string]bool{}
	for _, a := range approved {
		if !declared[a] || seen[a] {
			return apperr.BadRequest("the plugin declares no address %q for e-mail (or it is named twice)", a)
		}
		seen[a] = true
	}
	return nil
}
