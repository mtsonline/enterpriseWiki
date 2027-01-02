// Command notes is an SDK plugin with its own database schema: it keeps
// short notes in a table of its own (GET notes, POST notes, DELETE
// notes/{note}). The host makes the plugin's role and schema, runs the
// migrations in migrations/ before the start and gives the plugin a
// connection string (Host.DatabaseURL) to a socket of the host: the
// plugin never sees a password of the database and reaches nothing but
// its own database. Each added or deleted note goes into the wiki's
// audit log through the outbox, in the same transaction as the note (grant
// audit.write). It also counts how often each page of the wiki changed,
// from the events it subscribed to, each exactly once (GET
// changes/{element}). Any PostgreSQL driver works; this one uses pgx with
// database/sql.
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // the driver "pgx"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

//go:embed plugin.yaml
var manifest []byte

type notes struct {
	pluginv1.UnimplementedPluginServer
	host *plugin.Host
	mu   sync.Mutex
	db   *sql.DB
	// stop ends the subscription to the wiki's events
	stop context.CancelFunc
	// paused: events are not counted for now but asked for again later
	// (to see retries and failed events in the administration)
	paused atomic.Bool
}

// Start opens the database. The host has prepared the schema before the
// process started; the connections are made when they are needed.
func (n *notes) Start(context.Context, *pluginv1.StartRequest) (*pluginv1.StartResponse, error) {
	url := n.host.DatabaseURL()
	if url == "" {
		return nil, errors.New("no database: the manifest asks for one (database: true)")
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		return nil, err
	}
	// below the host's limit of connections per plugin
	db.SetMaxOpenConns(4)
	// the events (manifest: events), each handled exactly once
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		err := n.host.Subscribe(ctx, 10, plugin.ExactlyOnce(db, n.handleEvent))
		if err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "events:", err)
		}
	}()
	n.mu.Lock()
	n.db, n.stop = db, stop
	n.mu.Unlock()
	return &pluginv1.StartResponse{}, nil
}

// handleEvent handles one event of the wiki, in the transaction in which
// the SDK records it as handled: a subscriber of the circular who left,
// or a change of a page.
func (n *notes) handleEvent(ctx context.Context, tx *sql.Tx, ev *pluginv1.Event) error {
	if ev.GetType() == "core.mail.unsubscribed" {
		id, err := strconv.ParseInt(ev.GetObject().GetId(), 10, 64)
		if err != nil {
			return nil // not a subscription of ours
		}
		_, err = tx.ExecContext(ctx, `UPDATE subscribers SET left_at = now() WHERE id = $1 AND left_at IS NULL`, id)
		return err
	}
	return n.countChange(ctx, tx, ev)
}

// countChange counts a change of a page, in the transaction in which the
// SDK records the event as handled.
func (n *notes) countChange(ctx context.Context, tx *sql.Tx, ev *pluginv1.Event) error {
	if n.paused.Load() {
		return plugin.RetryAfter(time.Second, "counting is paused")
	}
	id, err := strconv.ParseInt(ev.GetObject().GetId(), 10, 64)
	if err != nil || ev.GetObject().GetKind() != "element" {
		return nil // nothing to count
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO page_changes (element_id, changes, last_event) VALUES ($1, 1, $2)
		ON CONFLICT (element_id) DO UPDATE SET changes = page_changes.changes + 1, last_event = EXCLUDED.last_event`, id, ev.GetType())
	return err
}

func (n *notes) Stop(context.Context, *pluginv1.StopRequest) (*pluginv1.StopResponse, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stop != nil {
		n.stop()
	}
	if n.db != nil {
		_ = n.db.Close()
		n.db = nil
	}
	return &pluginv1.StopResponse{}, nil
}

// Ping reports whether the database answers.
func (n *notes) Ping(ctx context.Context, _ *pluginv1.PingRequest) (*pluginv1.PingResponse, error) {
	db := n.database()
	if db == nil {
		return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_DEGRADED, Message: "not started"}, nil
	}
	if err := db.PingContext(ctx); err != nil {
		return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_DEGRADED, Message: "the database does not answer"}, nil
	}
	return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_OK}, nil
}

func (n *notes) database() *sql.DB {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.db
}

func (n *notes) HandleHTTP(s grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart]) error {
	return plugin.ServeHTTP(s, n.mux())
}

// mux serves the actions. The host has checked the permission and the
// body against plugin.yaml before a request arrives.
func (n *notes) mux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /notes", func(w http.ResponseWriter, r *http.Request) {
		db := n.database()
		if db == nil {
			http.Error(w, "not started", http.StatusServiceUnavailable)
			return
		}
		rows, err := db.QueryContext(r.Context(), `SELECT id, text, author FROM notes ORDER BY id LIMIT 100`)
		if err != nil {
			http.Error(w, "the database did not answer", http.StatusBadGateway)
			return
		}
		defer rows.Close()
		type note struct {
			ID     int64  `json:"id"`
			Text   string `json:"text"`
			Author string `json:"author"`
		}
		out := []note{}
		for rows.Next() {
			var x note
			if err := rows.Scan(&x.ID, &x.Text, &x.Author); err != nil {
				http.Error(w, "the database did not answer", http.StatusBadGateway)
				return
			}
			out = append(out, x)
		}
		if rows.Err() != nil {
			http.Error(w, "the database did not answer", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"notes": out})
	})
	// people to write a note for (People service): the host answers with
	// exactly what the person who asks may see of them
	mux.HandleFunc("GET /people", func(w http.ResponseWriter, r *http.Request) {
		res, err := n.host.People.ListPeople(plugin.ForCall(r.Context()), &pluginv1.ListPeopleRequest{
			Query: r.URL.Query().Get("q"), Page: &pluginv1.PageRequest{Size: 20}})
		if err != nil {
			peopleError(w, err)
			return
		}
		type person struct {
			ID     int64  `json:"id"`
			Handle string `json:"handle"`
			Name   string `json:"name"`
		}
		out := []person{}
		for _, p := range res.GetPeople() {
			out = append(out, person{p.GetRef().GetId(), p.GetRef().GetUsername(), p.GetRef().GetDisplayName()})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"people": out})
	})
	mux.HandleFunc("GET /people/{who}", func(w http.ResponseWriter, r *http.Request) {
		p, err := n.host.People.Resolve(plugin.ForCall(r.Context()), &pluginv1.ResolveRequest{Identifier: r.PathValue("who")})
		if err != nil {
			peopleError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": p.GetRef().GetId(), "handle": p.GetRef().GetUsername(),
			"name": p.GetRef().GetDisplayName(), "email": p.GetRef().GetEmail(), "language": p.GetLanguage(), "time_zone": p.GetTimeZone(), "card": json.RawMessage(cardOrEmpty(p.GetProfileJson()))})
	})
	// roles of the wiki and the people with one (People service, grant
	// roles.read): the people only for who manages roles
	mux.HandleFunc("GET /roles", func(w http.ResponseWriter, r *http.Request) {
		res, err := n.host.People.ListRoles(plugin.ForCall(r.Context()), &pluginv1.ListRolesRequest{
			Query: r.URL.Query().Get("q"), Page: &pluginv1.PageRequest{Size: 50}})
		if err != nil {
			peopleError(w, err)
			return
		}
		type role struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		}
		out := []role{}
		for _, x := range res.GetRoles() {
			out = append(out, role{x.GetRef().GetId(), x.GetRef().GetName()})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"roles": out})
	})
	mux.HandleFunc("GET /roles/{role}/members", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("role"), 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "invalid role", http.StatusBadRequest)
			return
		}
		res, err := n.host.People.ListRoleMembers(plugin.ForCall(r.Context()), &pluginv1.ListRoleMembersRequest{
			Role: &pluginv1.RoleRef{Id: id}, Page: &pluginv1.PageRequest{Size: 100}})
		if err != nil {
			peopleError(w, err)
			return
		}
		handles := []string{}
		for _, p := range res.GetPeople() {
			handles = append(handles, p.GetRef().GetUsername())
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"members": handles})
	})
	// pages to write a note about (Content service): the host answers with
	// exactly the pages the person who asks may see
	mux.HandleFunc("GET /categories/{category}/pages", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		req := &pluginv1.ListElementsRequest{Category: &pluginv1.ObjectRef{Kind: "category", Id: r.PathValue("category")},
			Recursive: q.Get("sub") == "true", Page: &pluginv1.PageRequest{Size: 20, Cursor: q.Get("cursor")}}
		if t := q.Get("type"); t != "" {
			req.Types = []string{t}
		}
		// only what changed after a moment (?since=RFC 3339), newest first
		if v := q.Get("since"); v != "" {
			since, err := time.Parse(time.RFC3339, v)
			if err != nil {
				http.Error(w, "since: a moment in RFC 3339", http.StatusBadRequest)
				return
			}
			req.UpdatedSince = timestamppb.New(since)
		}
		res, err := n.host.Content.ListElements(plugin.ForCall(r.Context()), req)
		if err != nil {
			contentError(w, err)
			return
		}
		type page struct {
			ID      string `json:"id"`
			Title   string `json:"title"`
			Type    string `json:"type"`
			Summary string `json:"summary"`
		}
		out := []page{}
		for _, e := range res.GetElements() {
			out = append(out, page{e.GetRef().GetId(), e.GetTitle().GetText()[e.GetLanguage()], e.GetType(), e.GetSummary()})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"pages": out, "next": res.GetPage().GetNextCursor()})
	})
	// a page in a language (?lang=de): without a translation in it, the
	// host shows the original language and says so
	mux.HandleFunc("GET /pages/{page}", func(w http.ResponseWriter, r *http.Request) {
		e, err := n.host.Content.GetElement(plugin.ForCall(r.Context()), &pluginv1.GetElementRequest{
			Ref: &pluginv1.ObjectRef{Kind: "element", Id: r.PathValue("page")}, Language: r.URL.Query().Get("lang")})
		if err != nil {
			contentError(w, err)
			return
		}
		id, _ := strconv.ParseInt(e.GetRef().GetId(), 10, 64)
		cat, _ := strconv.ParseInt(e.GetCategory().GetId(), 10, 64)
		versions := map[string]string{}
		for _, t := range e.GetTranslations() {
			versions[t.GetLanguage()] = t.GetStatus()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "title": e.GetTitle().GetText()[e.GetLanguage()], "type": e.GetType(),
			"category": cat, "path": e.GetPath(), "html": e.GetHtml(), "language": e.GetLanguage(), "versions": versions,
			"properties":  json.RawMessage(cardOrEmpty(e.GetPropertiesJson())),
			"type_fields": e.GetTypeFieldsJson()}) // always empty: the notes plugin has no types of its own
	})
	// a page from a note (Content service): created, changed and trashed
	// with the rights of the person who asks; a repeated key returns the
	// page created first
	mux.HandleFunc("POST /pages", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Category int64  `json:"category"`
			Title    string `json:"title"`
			Text     string `json:"text"`
			Key      string `json:"key"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		e, err := n.host.Content.CreateElement(plugin.ForCall(r.Context()), &pluginv1.CreateElementRequest{
			Type: "core.html", Category: &pluginv1.ObjectRef{Kind: "category", Id: strconv.FormatInt(in.Category, 10)},
			Title: &pluginv1.LocalizedText{Text: map[string]string{"en": in.Title}}, BodyJson: htmlBody(in.Text), IdempotencyKey: in.Key})
		if err != nil {
			contentError(w, err)
			return
		}
		writePage(w, http.StatusCreated, e)
	})
	mux.HandleFunc("PUT /pages/{page}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Base int64  `json:"base"`
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		body := htmlBody(in.Text)
		e, err := n.host.Content.UpdateElement(plugin.ForCall(r.Context()), &pluginv1.UpdateElementRequest{
			Ref: &pluginv1.ObjectRef{Kind: "element", Id: r.PathValue("page")}, BaseRevision: in.Base, BodyJson: &body,
			Comment: "from a note"})
		if err != nil {
			contentError(w, err)
			return
		}
		writePage(w, http.StatusOK, e)
	})
	mux.HandleFunc("DELETE /pages/{page}", func(w http.ResponseWriter, r *http.Request) {
		_, err := n.host.Content.TrashElement(plugin.ForCall(r.Context()), &pluginv1.TrashElementRequest{
			Ref: &pluginv1.ObjectRef{Kind: "element", Id: r.PathValue("page")}})
		if err != nil {
			contentError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	// the review mark of a page (element_data "review"): kept by the wiki
	// on the page, read with the right to view it and written with the
	// right to edit it; base_version 0 creates it, otherwise it must be the
	// version read (a conflict answers 409)
	review := func(w http.ResponseWriter, d *pluginv1.ElementData) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"review": json.RawMessage(d.GetValueJson()), "version": d.GetVersion()})
	}
	pageRef := func(r *http.Request) *pluginv1.ObjectRef {
		return &pluginv1.ObjectRef{Kind: "element", Id: r.PathValue("page")}
	}
	mux.HandleFunc("GET /pages/{page}/review", func(w http.ResponseWriter, r *http.Request) {
		d, err := n.host.Content.GetElementData(plugin.ForCall(r.Context()), &pluginv1.GetElementDataRequest{Element: pageRef(r), Key: "review"})
		if err != nil {
			contentError(w, err)
			return
		}
		review(w, d)
	})
	mux.HandleFunc("PUT /pages/{page}/review", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Review      json.RawMessage `json:"review"`
			BaseVersion int64           `json:"base_version"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		d, err := n.host.Content.PutElementData(plugin.ForCall(r.Context()), &pluginv1.PutElementDataRequest{
			Element: pageRef(r), Key: "review", ValueJson: string(in.Review), BaseVersion: in.BaseVersion})
		if err != nil {
			contentError(w, err)
			return
		}
		review(w, d)
	})
	mux.HandleFunc("DELETE /pages/{page}/review", func(w http.ResponseWriter, r *http.Request) {
		if _, err := n.host.Content.DeleteElementData(plugin.ForCall(r.Context()), &pluginv1.DeleteElementDataRequest{Element: pageRef(r), Key: "review"}); err != nil {
			contentError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	// subscribers of the circular: who is added gets list mail until they
	// leave (the address to leave is in every message, made by the wiki)
	mux.HandleFunc("POST /subscribers", func(w http.ResponseWriter, r *http.Request) {
		db := n.database()
		if db == nil {
			http.Error(w, "not started", http.StatusServiceUnavailable)
			return
		}
		var in struct {
			Address string `json:"address"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		var id int64
		err := db.QueryRowContext(r.Context(), `INSERT INTO subscribers (address) VALUES ($1)
			ON CONFLICT (lower(address)) WHERE left_at IS NULL DO UPDATE SET address = EXCLUDED.address RETURNING id`, in.Address).Scan(&id)
		if err != nil {
			http.Error(w, "the database did not answer", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id})
	})
	mux.HandleFunc("POST /circular", func(w http.ResponseWriter, r *http.Request) {
		db := n.database()
		if db == nil {
			http.Error(w, "not started", http.StatusServiceUnavailable)
			return
		}
		var in struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		sent, err := circular(r.Context(), db, plugin.Call(r.Context()).GetSite(), in.Text)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42501" {
			// the administrator did not allow list mail for the plugin
			http.Error(w, pgErr.Message, http.StatusForbidden)
			return
		}
		if err != nil {
			http.Error(w, "the database did not answer", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"sent": sent})
	})
	mux.HandleFunc("PUT /changes/paused", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Paused bool `json:"paused"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		n.paused.Store(in.Paused)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /changes/{element}", func(w http.ResponseWriter, r *http.Request) {
		db := n.database()
		if db == nil {
			http.Error(w, "not started", http.StatusServiceUnavailable)
			return
		}
		var changes int
		var last string
		err := db.QueryRowContext(r.Context(), `SELECT changes, last_event FROM page_changes WHERE element_id = $1`, r.PathValue("element")).Scan(&changes, &last)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "the database did not answer", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"changes": changes, "last_event": last})
	})
	mux.HandleFunc("POST /notes", func(w http.ResponseWriter, r *http.Request) {
		db := n.database()
		if db == nil {
			http.Error(w, "not started", http.StatusServiceUnavailable)
			return
		}
		var in struct {
			Text string  `json:"text"`
			For  []int64 `json:"for"`  // people to notify (optional)
			Mail bool    `json:"mail"` // also by e-mail
			// for the e-mail: other addresses, an HTML part and the note as a
			// file, each only if the administrator allowed it for the plugin
			MailTo      []string `json:"mail_to"`
			MailHTML    bool     `json:"mail_html"`
			MailAttach  bool     `json:"mail_attach"`
			MailPicture bool     `json:"mail_picture"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		call := plugin.Call(r.Context())
		author := call.GetPrincipal().GetPerson().GetUsername()
		// the note and its audit entry in one transaction: both or neither
		var id int64
		err := inTx(r.Context(), db, func(tx *sql.Tx) error {
			if err := tx.QueryRowContext(r.Context(), `INSERT INTO notes (text, author) VALUES ($1, $2) RETURNING id`, in.Text, author).Scan(&id); err != nil {
				return err
			}
			if err := audit(r.Context(), tx, call.GetSite(), "example.notes.note.add", id, map[string]any{"author": author}); err != nil {
				return err
			}
			if err := emitAdded(r.Context(), tx, call.GetSite(), id, len(in.For)); err != nil {
				return err
			}
			if len(in.For) > 0 {
				if err := notifyFor(r.Context(), tx, call.GetSite(), in.For, in.Text); err != nil {
					return err
				}
			}
			if in.Mail && len(in.For)+len(in.MailTo) > 0 {
				return mailTo(r.Context(), tx, call.GetSite(), in.For, in.MailTo, in.Text, mailParts{html: in.MailHTML, attach: in.MailAttach, picture: in.MailPicture})
			}
			return nil
		})
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42501" {
			// the outbox refused what the administrator did not allow
			http.Error(w, pgErr.Message, http.StatusForbidden)
			return
		}
		if err != nil {
			http.Error(w, "the database did not answer", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id})
	})
	mux.HandleFunc("DELETE /notes/{note}", func(w http.ResponseWriter, r *http.Request) {
		db := n.database()
		if db == nil {
			http.Error(w, "not started", http.StatusServiceUnavailable)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("note"), 10, 64)
		if err != nil {
			http.Error(w, "invalid note", http.StatusBadRequest)
			return
		}
		found := false
		err = inTx(r.Context(), db, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(r.Context(), `DELETE FROM notes WHERE id = $1`, id)
			if err != nil {
				return err
			}
			if k, _ := res.RowsAffected(); k == 0 {
				return nil
			}
			found = true
			return audit(r.Context(), tx, plugin.Call(r.Context()).GetSite(), "example.notes.note.delete", id, map[string]any{})
		})
		if err != nil {
			http.Error(w, "the database did not answer", http.StatusBadGateway)
			return
		}
		if !found {
			http.Error(w, "no such note", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

// inTx runs fn in a transaction: committed if fn succeeds, else rolled
// back.
func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// audit records an event in the wiki's audit log through the outbox of
// the plugin's database, in the plugin's transaction tx (grant
// audit.write): it is written exactly when the transaction commits.
func audit(ctx context.Context, tx *sql.Tx, site, action string, id int64, detail map[string]any) error {
	if site == "" {
		site = "main"
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `SELECT ewiki_outbox.audit($1, $2, 'note', $3, $4::jsonb)`, site, action, id, string(b))
	return err
}

// emitAdded emits the plugin's event example.notes.note.added (manifest:
// emits) through the outbox, in the plugin's transaction tx: other
// plugins and webhooks that chose it learn of the note when it commits.
// It passes on only what its schema says: the note's id and how many
// people it is for, never the text.
func emitAdded(ctx context.Context, tx *sql.Tx, site string, id int64, forPeople int) error {
	if site == "" {
		site = "main"
	}
	b, err := json.Marshal(map[string]any{"id": id, "for_people": forPeople})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `SELECT ewiki_outbox.event($1, 'example.notes.note.added', 'example.notes.note', $2, $3::jsonb)`, site, id, string(b))
	return err
}

// notifyFor tells people about a note for them, through the outbox in the
// plugin's transaction tx (grant notify.send, kind from the manifest).
func notifyFor(ctx context.Context, tx *sql.Tx, site string, people []int64, text string) error {
	if site == "" {
		site = "main"
	}
	title, err := json.Marshal(map[string]string{"en": "A note for you", "de": "Eine Notiz für Sie"})
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"en": text})
	if err != nil {
		return err
	}
	ids, err := json.Marshal(people)
	if err != nil {
		return err
	}
	// the ids as a JSON array: any driver can pass that as text
	_, err = tx.ExecContext(ctx, `SELECT ewiki_outbox.notify($1, 'example.notes.for_you', ARRAY(SELECT jsonb_array_elements_text($2::jsonb)::bigint), NULL, $3::jsonb, $4::jsonb)`,
		site, string(ids), string(title), string(body))
	return err
}

// mailParts are the parts of a note's e-mail besides its text: an HTML
// part, the note as a file, a picture in the HTML part.
type mailParts struct {
	html, attach, picture bool
}

// dotPNG is a picture of one pixel (the picture of the example).
const dotPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

// mailTo sends the note by e-mail to people of the wiki and, if the
// administrator allowed it for the plugin, to other addresses, with an HTML
// part (and a picture in it) and the note as a file; through the outbox in
// the plugin's transaction tx (grant mail.send). The wiki sends one message
// per recipient, with its own sender, in each person's language.
func mailTo(ctx context.Context, tx *sql.Tx, site string, people []int64, addresses []string, text string, parts mailParts) error {
	if site == "" {
		site = "main"
	}
	subject, err := json.Marshal(map[string]string{"en": "A note for you", "de": "Eine Notiz für Sie"})
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"en": text})
	if err != nil {
		return err
	}
	ids, err := json.Marshal(people)
	if err != nil {
		return err
	}
	var htmlPart, files, pictures, preheader any // NULL unless asked for
	if parts.html {
		// the preview text mail programs show next to the subject
		preheader = `{"en": "A note for you"}`
		page := "<p><b>A note:</b> " + html.EscapeString(text) + "</p>"
		if parts.picture {
			// the picture is a part of the message (kept once as a set,
			// named by its key; the same key again is a repetition)
			if _, err := tx.ExecContext(ctx, `SELECT ewiki_outbox.put_images('notes-dot', $1::jsonb)`,
				`[{"cid": "dot@notes.example.com", "content_type": "image/png", "data": "`+dotPNG+`"}]`); err != nil {
				return err
			}
			page += `<p><img src="cid:dot@notes.example.com" alt="A dot" width="1" height="1"></p>`
			pictures = "notes-dot"
		}
		b, err := json.Marshal(map[string]string{"en": page})
		if err != nil {
			return err
		}
		htmlPart = string(b)
	}
	if parts.attach {
		b, err := json.Marshal([]map[string]any{{"name": "note.txt", "content_type": "text/plain", "data": []byte(text)}})
		if err != nil {
			return err
		}
		files = string(b)
	}
	if addresses == nil {
		addresses = []string{}
	}
	_, err = tx.ExecContext(ctx, `SELECT ewiki_outbox.mail($1, ARRAY(SELECT jsonb_array_elements_text($2::jsonb)::bigint), NULL, $3::jsonb, $4::jsonb,
		addresses => NULLIF($5::text[], '{}'), html => $6::jsonb, attachments => $7::jsonb, images_key => $8::text, preheader => $9::jsonb)`,
		site, string(ids), string(subject), string(body), addresses, htmlPart, files, pictures, preheader)
	return err
}

// circularPortion is how many subscribers one outbox entry of list mail
// names; the wiki's limit core.plugins.sdk_bulk_portion is 200 by default.
const circularPortion = 100

// circular sends text as list mail to every subscriber who did not leave,
// in portions, all in one transaction: every portion or none. Each message
// ends with the address to leave the list, which the wiki fills in.
func circular(ctx context.Context, db *sql.DB, site, text string) (int, error) {
	subject, _ := json.Marshal(map[string]string{"en": "Circular of the notes", "de": "Rundschreiben der Notizen"})
	body, _ := json.Marshal(map[string]string{
		"en": text + "\n\nTo receive no more circulars: {{unsubscribe_url}}",
		"de": text + "\n\nUm keine Rundschreiben mehr zu bekommen: {{unsubscribe_url}}"})
	sent := 0
	err := inTx(ctx, db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, address FROM subscribers WHERE left_at IS NULL ORDER BY id`)
		if err != nil {
			return err
		}
		var all []map[string]any
		for rows.Next() {
			var id int64
			var addr string
			if err := rows.Scan(&id, &addr); err != nil {
				_ = rows.Close()
				return err
			}
			all = append(all, map[string]any{"address": addr, "subscription": id})
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for start := 0; start < len(all); start += circularPortion {
			portion, err := json.Marshal(all[start:min(start+circularPortion, len(all))])
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `SELECT ewiki_outbox.bulk_mail($1, $2::jsonb, $3::jsonb, $4::jsonb)`,
				site, string(portion), string(subject), string(body)); err != nil {
				return err
			}
		}
		sent = len(all)
		return nil
	})
	return sent, err
}

// peopleError answers a refusal of the People service: nobody found is
// 404, too many cards in an hour 429, anything else 502.
func peopleError(w http.ResponseWriter, err error) {
	switch status.Code(err) {
	case codes.NotFound:
		http.Error(w, "nobody found", http.StatusNotFound)
	case codes.InvalidArgument:
		http.Error(w, status.Convert(err).Message(), http.StatusBadRequest)
	case codes.ResourceExhausted:
		http.Error(w, "too many people looked up", http.StatusTooManyRequests)
	default:
		http.Error(w, "the wiki did not answer", http.StatusBadGateway)
	}
}

// htmlBody is the body of a page of the type core.html with the text as
// one paragraph (escaped).
func htmlBody(text string) string {
	b, _ := json.Marshal(map[string]string{"format": "html", "source": "<p>" + html.EscapeString(text) + "</p>"})
	return string(b)
}

// writePage answers with the id and revision of a page.
func writePage(w http.ResponseWriter, code int, e *pluginv1.Element) {
	id, _ := strconv.ParseInt(e.GetRef().GetId(), 10, 64)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "revision": e.GetRevision()})
}

// contentError answers a refusal of the Content service: nothing found
// (or nothing the person may see) is 404, a change on an older revision
// 409, a grant the administrator did not confirm 403, anything else 502.
func contentError(w http.ResponseWriter, err error) {
	switch status.Code(err) {
	case codes.NotFound:
		http.Error(w, "not found", http.StatusNotFound)
	case codes.Aborted:
		http.Error(w, status.Convert(err).Message(), http.StatusConflict)
	case codes.PermissionDenied:
		http.Error(w, status.Convert(err).Message(), http.StatusForbidden)
	case codes.InvalidArgument:
		http.Error(w, status.Convert(err).Message(), http.StatusBadRequest)
	default:
		http.Error(w, "the wiki did not answer", http.StatusBadGateway)
	}
}

func cardOrEmpty(js string) string {
	if js == "" {
		return "{}"
	}
	return js
}

func main() {
	err := plugin.Serve(plugin.Info{ID: "example.notes", Version: "1.0.0", Manifest: manifest},
		func(h *plugin.Host) pluginv1.PluginServer { return &notes{host: h} })
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
