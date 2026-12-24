package server

import (
	"net/http"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/mail"
)

// routesMail registers the administration of e-mail: settings check, test
// message and the outbox (retry, delete).
func (s *Server) routesMail() {
	// ---------------------------------------------------------------- e-mail (admin)
	// action: core.mail.status
	s.handle("GET /api/v1/admin/mail", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		return s.app.Mail.GetStatus(r.Context())
	})
	// POST /api/v1/admin/mail/test {"to": "..."} sends a test message right away.
	// action: core.mail.test
	s.handle("POST /api/v1/admin/mail/test", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		var in struct {
			To string `json:"to"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		site := s.app.Config.Get().UI.SiteName
		err := s.app.Mail.SendNow(r.Context(), mail.Message{To: []string{in.To}, Source: "test",
			Subject: site + ": test message", Text: "This is a test message from " + site + " (" + s.app.Config.Get().Server.BaseURL + ").\n\nOutgoing e-mail works."})
		if err != nil {
			var ae *apperr.Error
			if asAppErr(err, &ae) {
				return nil, err
			}
			return nil, apperr.BadRequest("sending failed: %s", err.Error())
		}
		s.auditSettings(r, "mail.test", in.To)
		return map[string]string{"status": "sent"}, nil
	})
	// action: core.mail.signer (the signer of outgoing e-mail and the SDK plugins that can sign)
	s.handle("GET /api/v1/admin/mail/signer", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		return s.app.MailSigner(), nil
	})
	// action: core.mail.signer.set (choose the signer: an SDK plugin or the S/MIME plugin of the wiki)
	s.handle("PUT /api/v1/admin/mail/signer", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		// the signer sees every outgoing message: only with a fresh sign-in
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		var in config.MailSignerChoice
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.SetMailSigner(r.Context(), in)
	})
	// action: core.mail.list
	s.handle("GET /api/v1/admin/mail/outbox", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		return s.app.Mail.Outbox(r.Context(), r.URL.Query().Get("status"), r.URL.Query().Get("q"), h.QueryInt(r, "limit", 100), h.QueryInt(r, "offset", 0))
	})
	// GET /api/v1/admin/mail/outbox/{id} returns a message with the delivery state of every recipient.
	// action: core.mail.get
	s.handle("GET /api/v1/admin/mail/outbox/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Mail.Get(r.Context(), id)
	})
	// action: core.mail.retry
	s.handle("POST /api/v1/admin/mail/outbox/{id}/retry", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		if err := s.app.Mail.Retry(r.Context(), id); err != nil {
			return nil, err
		}
		return h.NoContent{}, audit.Log(r.Context(), s.app.DB, "mail.retry", "mail", id, nil, nil)
	})
	// action: core.mail.delete
	s.handle("DELETE /api/v1/admin/mail/outbox/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		if err := s.app.Mail.Delete(r.Context(), id); err != nil {
			return nil, err
		}
		s.auditSettings(r, "mail.delete", strconv.FormatInt(id, 10))
		return h.NoContent{}, nil
	})
	s.routesMailLimits()
}

// routesMailLimits registers the limits of sending (internal/mail/limits.go).
// They belong to the instance (every site sends the same way): managed by
// people with core.mail.manage of the instance; changes need a fresh
// sign-in, as they can hold all e-mail back.
func (s *Server) routesMailLimits() {
	allowed := func(r *http.Request) error {
		if err := requireAdmin(r); err != nil {
			return err
		}
		if !s.limitsEditable(r) {
			return apperr.Forbidden("the limits of sending belong to the instance: they are managed on the main site")
		}
		return nil
	}
	change := func(r *http.Request) error {
		if err := allowed(r); err != nil {
			return err
		}
		return requireRecentSignIn(r)
	}
	// action: core.mail.limits.list
	s.handle("GET /api/v1/admin/mail/limits", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := allowed(r); err != nil {
			return nil, err
		}
		return s.app.Mail.Limits(r.Context())
	})
	// action: core.mail.limits.create
	s.handle("POST /api/v1/admin/mail/limits", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := change(r); err != nil {
			return nil, err
		}
		var in mail.LimitInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		var by *int64
		if p := identity.From(r.Context()); p != nil && p.UserID > 0 {
			by = &p.UserID
		}
		l, err := s.app.Mail.CreateLimit(r.Context(), in, by)
		if err != nil {
			return nil, err
		}
		if err := audit.Log(r.Context(), s.app.DB, "mail.limit.create", "mail_limit", l.ID, nil, l); err != nil {
			return nil, err
		}
		return h.Created{V: l}, nil
	})
	// action: core.mail.limits.update
	s.handle("PUT /api/v1/admin/mail/limits/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := change(r); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		before, err := s.app.Mail.Limit(r.Context(), id)
		if err != nil {
			return nil, err
		}
		var in mail.LimitInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		l, err := s.app.Mail.UpdateLimit(r.Context(), id, in)
		if err != nil {
			return nil, err
		}
		return l, audit.Log(r.Context(), s.app.DB, "mail.limit.update", "mail_limit", id, before, l)
	})
	// action: core.mail.limits.delete
	s.handle("DELETE /api/v1/admin/mail/limits/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := change(r); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		before, err := s.app.Mail.Limit(r.Context(), id)
		if err != nil {
			return nil, err
		}
		if err := s.app.Mail.DeleteLimit(r.Context(), id); err != nil {
			return nil, err
		}
		return h.NoContent{}, audit.Log(r.Context(), s.app.DB, "mail.limit.delete", "mail_limit", id, before, nil)
	})
}
