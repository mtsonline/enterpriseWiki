// Command hello is the smallest SDK plugin of Enterprise Wiki: it answers
// the handshake, starts, stops, reports that it lives (Ping) and serves its
// actions with an ordinary http.Handler: GET greeting (for everyone signed
// in), POST echo (with its own permission and a checked body), a note to
// show the other methods (PUT, PATCH, DELETE), summaries checked on a
// category or an element, and POST forget as a critical action. It is the
// example of the SDK and the plugin the tests of the host run as a real
// process.
package main

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	htmlpkg "html"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg" // pictures the wiki scaled down (JPEG)
	"image/png"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

//go:embed plugin.yaml
var manifest []byte

// hello is the plugin's side of the contract; what it does not answer is
// left to UnimplementedPluginServer (the host gets "unimplemented").
type hello struct {
	pluginv1.UnimplementedPluginServer
	pluginv1.UnimplementedMacrosServer
	pluginv1.UnimplementedElementTypesServer
	pluginv1.UnimplementedPrivacyServer
	pluginv1.UnimplementedLinkPreviewsServer
	pluginv1.UnimplementedPropertyTypesServer
	pluginv1.UnimplementedEditorCommandsServer
	pluginv1.UnimplementedContentPolicyServer
	pluginv1.UnimplementedNotificationChannelServer
	pluginv1.UnimplementedFormFieldsServer
	pluginv1.UnimplementedWorkflowStepsServer
	pluginv1.UnimplementedWorkflowConditionsServer
	pluginv1.UnimplementedWorkflowTriggersServer
	pluginv1.UnimplementedTemplatesServer
	pluginv1.UnimplementedUploadScannerServer
	pluginv1.UnimplementedViewsServer
	pluginv1.UnimplementedThumbnailsServer
	pluginv1.UnimplementedSourceResolversServer
	pluginv1.UnimplementedFileSourcesServer
	pluginv1.UnimplementedImporterServer
	pluginv1.UnimplementedAuditSinkServer
	pluginv1.UnimplementedAnalyticsServer
	pluginv1.UnimplementedExporterServer
	pluginv1.UnimplementedFileHandlersServer
	pluginv1.UnimplementedInboundMailServer
	pluginv1.UnimplementedCalendarProviderServer
	pluginv1.UnimplementedMailSignerServer
	// the hits of the analytics (serves: Analytics): views per page, named
	// hits, searches; the first batch is refused once (the wiki sends it
	// again)
	statsMu       sync.Mutex
	statsViews    map[string]int64
	statsNamed    int64
	statsSearches int64
	statsRefused  atomic.Bool

	host    *plugin.Host
	started atomic.Bool
	mu      sync.Mutex
	note    string
	noteBy  int64 // the person who wrote the note last: personal data (manifest: personal_data)
	// greetAt: when each person wants the next greeting (a datetime field
	// of the view), by the person's number, as a moment in UTC
	greetAt map[int64]string
	changes atomic.Int64
	// notes added in the example plugin example.notes (its event
	// example.notes.note.added, manifest: events), and the last one's id
	notesAdded atomic.Int64
	lastNote   atomic.Int64
	// greetings chosen when a page was published (publish option
	// greet-readers, event core.element.published) and the last one
	greetings    atomic.Int64
	lastGreeting atomic.Value
	// the pages of the last greetings, newest last (the source "greetings")
	greeted []greeted
	// entries of the audit log received (audit_sink), the last id and action
	auditEntries atomic.Int64
	auditLast    atomic.Int64
	auditAction  atomic.Value
	auditRefused atomic.Int64 // the id of the entry refused once
	// notifications delivered through the channel "log" and the last title
	delivered     atomic.Int64
	lastDelivered atomic.Value
	// e-mails received (inbound_mail) and the last one: address, sender
	// (the person, if the wiki checked one) and subject
	mails    atomic.Int64
	lastMail atomic.Value
	// e-mails signed (mail_signer, mailsigner.go)
	signed atomic.Int64
	// the calendar of the example service: events per person (only in
	// the memory of this process)
	calMu    sync.Mutex
	calendar map[string]map[string]string
	// when the events of each person are (for FreeBusy)
	calTimes map[string]map[string][2]time.Time
	stop     context.CancelFunc
	// the wish box: a public form and a confirmation page (wishes.go)
	wishes wishBox
}

// Start starts the plugin and its stream of events (manifest: events).
func (h *hello) Start(context.Context, *pluginv1.StartRequest) (*pluginv1.StartResponse, error) {
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		if err := h.host.Subscribe(ctx, 10, h.handleEvent); err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "events:", err)
		}
	}()
	h.mu.Lock()
	h.stop = stop
	h.mu.Unlock()
	h.started.Store(true)
	return &pluginv1.StartResponse{}, nil
}

// handleEvent counts the greetings chosen when publishing (the value the
// wiki checked against the option's config) and the notes added in
// example.notes. The payload of a note is what that plugin declared (its
// id and for how many people); the host checked it against the schema of
// the emitter's manifest.
func (h *hello) handleEvent(_ context.Context, ev *pluginv1.Event) error {
	if ev.GetType() == "core.element.published" {
		// the publish option greet-readers was chosen for a page
		var p struct {
			Option string `json:"option"`
			Value  struct {
				Text string `json:"text"`
			} `json:"value"`
		}
		if json.Unmarshal([]byte(ev.GetPayloadJson()), &p) == nil && p.Option == "greet-readers" {
			n := h.greetings.Add(1)
			h.lastGreeting.Store(p.Value.Text)
			h.mu.Lock()
			h.greeted = append(h.greeted, greeted{number: n, element: ev.GetObject().GetId(), text: p.Value.Text})
			if len(h.greeted) > greetedMax {
				h.greeted = h.greeted[len(h.greeted)-greetedMax:]
			}
			h.mu.Unlock()
		}
		return nil
	}
	if ev.GetType() != "example.notes.note.added" {
		return nil
	}
	var p struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(ev.GetPayloadJson()), &p); err != nil {
		return nil // not one we understand: acknowledged, never repeated forever
	}
	h.notesAdded.Add(1)
	h.lastNote.Store(p.ID)
	return nil
}

func (h *hello) Stop(context.Context, *pluginv1.StopRequest) (*pluginv1.StopResponse, error) {
	h.mu.Lock()
	if h.stop != nil {
		h.stop()
	}
	h.mu.Unlock()
	h.started.Store(false)
	return &pluginv1.StopResponse{}, nil
}

func (h *hello) Ping(context.Context, *pluginv1.PingRequest) (*pluginv1.PingResponse, error) {
	if !h.started.Load() {
		return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_DEGRADED, Message: "not started"}, nil
	}
	return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_OK}, nil
}

// HandleHTTP answers the plugin's actions with an ordinary http.Handler:
// GET greeting says hello to the person who asked.
// ValidateSettings: the host checked the schema; the plugin adds its own
// rule (a greeting is plain text, no markup).
func (h *hello) ValidateSettings(_ context.Context, req *pluginv1.ValidateSettingsRequest) (*pluginv1.ValidateSettingsResponse, error) {
	var s struct {
		Greeting string `json:"greeting"`
	}
	if err := json.Unmarshal([]byte(req.GetSettingsJson()), &s); err != nil {
		return nil, err
	}
	if strings.ContainsAny(s.Greeting, "<>") {
		return &pluginv1.ValidateSettingsResponse{Problems: []*pluginv1.ErrorInfo{{Code: "markup", Field: "greeting", Message: "a greeting is plain text, without < and >"}}}, nil
	}
	return &pluginv1.ValidateSettingsResponse{}, nil
}

// SettingsChanged counts the changes the host told about.
func (h *hello) SettingsChanged(context.Context, *pluginv1.SettingsChangedRequest) (*pluginv1.SettingsChangedResponse, error) {
	h.changes.Add(1)
	return &pluginv1.SettingsChangedResponse{}, nil
}

func (h *hello) HandleHTTP(s grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart]) error {
	return plugin.ServeHTTP(s, h.mux())
}

func (h *hello) mux() http.Handler {
	mux := http.NewServeMux()
	// a mandate: created in the call of the person; used without the
	// person (the plugin's own account, as in a job), which gives a call
	// of the person whose rights the wiki checks as always
	mux.HandleFunc("POST /mandates", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Uses    int32 `json:"uses"`
			Minutes int   `json:"minutes"`
			// Own asks with the plugin's own account instead of the
			// person's call, which the wiki refuses (for the tests)
			Own bool `json:"own"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		if in.Minutes == 0 {
			in.Minutes = 60
		}
		ctx := plugin.ForCall(r.Context())
		if in.Own {
			ctx = r.Context()
		}
		m, err := h.host.Mandates.CreateMandate(ctx, &pluginv1.CreateMandateRequest{Purpose: "hello:greet",
			NotAfter: timestamppb.New(time.Now().Add(time.Duration(in.Minutes) * time.Minute)), Uses: in.Uses,
			Label: &pluginv1.LocalizedText{Text: map[string]string{"en": "Greet later in your name", "de": "Später in Ihrem Namen grüßen"}}})
		if err != nil {
			mandateError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": m.GetId(), "uses_left": m.GetUsesLeft()})
	})
	mux.HandleFunc("POST /mandates/{mandate}/use", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Purpose string `json:"purpose"`
			Site    string `json:"site"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.Purpose == "" {
			in.Purpose = "hello:greet"
		}
		if in.Site == "" {
			in.Site = plugin.Call(r.Context()).GetSite()
		}
		// without ForCall: the plugin's own account, as a job has it
		res, err := h.host.Mandates.UseMandate(r.Context(), &pluginv1.UseMandateRequest{Id: r.PathValue("mandate"), Purpose: in.Purpose, Site: in.Site})
		if err != nil {
			mandateError(w, err)
			return
		}
		// the call of the person: whom the wiki knows it as
		ctx := plugin.ForCall(plugin.WithCall(r.Context(), res.GetContext()))
		who := res.GetContext().GetPrincipal().GetPerson().GetUsername()
		if p, err := h.host.People.GetPerson(ctx, &pluginv1.GetPersonRequest{Ref: &pluginv1.PersonRef{Id: res.GetContext().GetPrincipal().GetPerson().GetId()}}); err == nil {
			who = p.GetRef().GetUsername()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"person": who, "uses_left": res.GetUsesLeft()})
	})
	mux.HandleFunc("DELETE /mandates/{mandate}", func(w http.ResponseWriter, r *http.Request) {
		if _, err := h.host.Mandates.RevokeMandate(r.Context(), &pluginv1.RevokeMandateRequest{Id: r.PathValue("mandate"), Site: plugin.Call(r.Context()).GetSite()}); err != nil {
			mandateError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /greeting", func(w http.ResponseWriter, r *http.Request) {
		name := "guest"
		if c := plugin.Call(r.Context()); c.GetPrincipal().GetPerson().GetUsername() != "" {
			name = c.GetPrincipal().GetPerson().GetUsername()
		}
		out := map[string]any{"hello": name}
		// the settings come from the host (Host.GetSettings), those of the
		// site of the request (settings_per_site); a host without settings
		// answers "unimplemented", then there are none
		site := plugin.Call(r.Context()).GetSite()
		if res, err := h.host.GetSettings(r.Context(), &pluginv1.GetSettingsRequest{Site: site}); err == nil {
			var s struct {
				Greeting string `json:"greeting"`
			}
			if json.Unmarshal([]byte(res.GetSettingsJson()), &s) == nil && s.Greeting != "" {
				out["greeting"] = s.Greeting
			}
		}
		// the name the person chose (person_data, kept by the wiki for
		// the person of the call only); none yet or a host without it:
		// the user name stays
		if d, err := h.host.People.GetPersonData(plugin.ForCall(r.Context()), &pluginv1.GetPersonDataRequest{Key: "greeting"}); err == nil {
			var v struct {
				Name string `json:"name"`
			}
			if json.Unmarshal([]byte(d.GetValueJson()), &v) == nil && v.Name != "" {
				out["hello"], out["name_version"] = v.Name, d.GetVersion()
			}
		}
		if n := h.changes.Load(); n > 0 {
			out["settings_changes"] = n
		}
		if n := h.notesAdded.Load(); n > 0 {
			out["notes_added"], out["last_note"] = n, h.lastNote.Load()
		}
		if n := h.greetings.Load(); n > 0 {
			out["greetings"], out["last_greeting"] = n, h.lastGreeting.Load()
		}
		if n := h.delivered.Load(); n > 0 {
			out["delivered"], out["last_delivered"] = n, h.lastDelivered.Load()
		}
		if n := h.mails.Load(); n > 0 {
			out["mails"], out["last_mail"] = n, h.lastMail.Load()
		}
		h.calMu.Lock()
		if len(h.calendar) > 0 {
			events := map[string][]string{}
			for who, evs := range h.calendar {
				for uid, title := range evs {
					events[who] = append(events[who], uid+" "+title)
				}
				sort.Strings(events[who])
			}
			out["calendar"] = events
		}
		h.calMu.Unlock()
		if n := h.auditEntries.Load(); n > 0 {
			out["audit_entries"], out["audit_last_id"], out["audit_last_action"] = n, h.auditLast.Load(), h.auditAction.Load()
		}
		// texts in the language of the request: its own (manifest:
		// languages) and one of the wiki's; a host without them answers
		// "unimplemented", then there are none
		keys := []*pluginv1.TranslateKey{{Key: "example.hello.welcome", Params: map[string]string{"name": name}}, {Key: "common.save"}}
		if n := h.notesAdded.Load(); n > 0 {
			keys = append(keys, &pluginv1.TranslateKey{Key: "example.hello.notes_added", Count: &n})
		}
		// (with the call token: the texts of the site of the request)
		if res, err := h.host.Translate(plugin.ForCall(r.Context()), &pluginv1.TranslateRequest{Language: plugin.Call(r.Context()).GetLanguage(), Keys: keys}); err == nil {
			for i, name := range []string{"welcome", "save", "notes_text"}[:len(res.GetTexts())] {
				out[name] = res.GetTexts()[i]
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	// GET categories/{category}/summary: the host has checked the category
	// permission example.hello.summary on that category; the plugin asks
	// the host whether the person may also edit it
	mux.HandleFunc("GET /categories/{category}/summary", func(w http.ResponseWriter, r *http.Request) {
		cat := r.PathValue("category")
		res, err := h.host.CheckPermission(plugin.ForCall(r.Context()), &pluginv1.CheckPermissionRequest{
			Key: "core.category.edit", Object: &pluginv1.ObjectRef{Kind: "category", Id: cat}})
		if err != nil {
			http.Error(w, "the host did not answer", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"category": cat, "may_edit": res.GetAllowed()})
	})
	// GET elements/{element}/summary: the host has checked the permission
	// on the element (its own rules, else those of its category)
	mux.HandleFunc("GET /elements/{element}/summary", func(w http.ResponseWriter, r *http.Request) {
		el := r.PathValue("element")
		res, err := h.host.CheckPermission(plugin.ForCall(r.Context()), &pluginv1.CheckPermissionRequest{
			Key: "core.category.edit", Object: &pluginv1.ObjectRef{Kind: "element", Id: el}})
		if err != nil {
			http.Error(w, "the host did not answer", http.StatusBadGateway)
			return
		}
		out := map[string]any{"element": el, "may_edit": res.GetAllowed()}
		// the fields of a card (the plugin's own type), with the right to
		// view it; with the grant content.read
		if e, err := h.host.Content.GetElement(plugin.ForCall(r.Context()), &pluginv1.GetElementRequest{
			Ref: &pluginv1.ObjectRef{Kind: "element", Id: el}}); err == nil && e.GetTypeFieldsJson() != "" {
			out["fields"] = json.RawMessage(e.GetTypeFieldsJson())
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	// POST echo: the host has checked the permission example.hello.use and
	// the body against the schema in plugin.yaml before the request arrives
	mux.HandleFunc("POST /echo", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"text": in.Text, "by": plugin.Call(r.Context()).GetPrincipal().GetPerson().GetUsername()})
	})
	// the inbound endpoint: the wiki checked the signature already; the
	// answer shows what reached the plugin (the caller is the other
	// system, and only the headers the endpoint passes on come along)
	mux.HandleFunc("POST /hook", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text        string `json:"text"`
			ChatAccount string `json:"chat_account"`
			Page        string `json:"page"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		headers := []string{}
		for k := range r.Header {
			headers = append(headers, k)
		}
		slices.Sort(headers)
		who := plugin.Call(r.Context()).GetPrincipal()
		out := map[string]any{"text": in.Text, "event": r.Header.Get("X-Hello-Event"),
			"caller": who.GetKind().String(), "system": who.GetSystem(), "headers": headers}
		if in.ChatAccount != "" {
			h.chatMessage(r.Context(), in.ChatAccount, in.Page, out)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	// the person of a chat account, asked in a call of a person: the wiki
	// answers only in a call of an inbound endpoint, so this is refused
	mux.HandleFunc("GET /chat-accounts/{account}", func(w http.ResponseWriter, r *http.Request) {
		_, err := h.host.Connections.ResolveAccount(plugin.ForCall(r.Context()), &pluginv1.ResolveAccountRequest{Name: "account", Account: r.PathValue("account")})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"chat": status.Code(err).String()})
	})
	// a greeting card is signed: the wiki checked the permission of exactly
	// this card (an instance of example.hello.card) before
	mux.HandleFunc("POST /cards/{card}/sign", func(w http.ResponseWriter, r *http.Request) {
		card := r.PathValue("card")
		// whether the person also manages this card (asked of the host, for
		// exactly this instance)
		res, err := h.host.CheckPermission(plugin.ForCall(r.Context()), &pluginv1.CheckPermissionRequest{
			Key: "example.hello.card.manage", Object: &pluginv1.ObjectRef{Kind: "element", Id: card}})
		if err != nil {
			http.Error(w, "the host did not answer", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"card": card, "by": plugin.Call(r.Context()).GetPrincipal().GetPerson().GetUsername(), "manages": res.GetAllowed()})
	})
	// a change asked for by the person of the call, confirmed in the wiki
	// (the same way as from chat, for a page of the browser test)
	mux.HandleFunc("POST /chat/ask/{page}", func(w http.ResponseWriter, r *http.Request) {
		res, err := h.host.Connections.RequestConfirmation(plugin.ForCall(r.Context()), &pluginv1.RequestConfirmationRequest{Action: "core.elements.delete",
			PathParams: map[string]string{"id": r.PathValue("page")}, Summary: "Move page " + r.PathValue("page") + " to the trash"})
		if err != nil {
			hostError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": res.GetId(), "url": res.GetUrl()})
	})
	h.routeGreetingFiles(mux)
	h.routeGreetingPublish(mux)
	// a file of the media library, read for the person of the request: the
	// wiki hands over only what that person may download
	mux.HandleFunc("GET /media/{medium}/lines", func(w http.ResponseWriter, r *http.Request) {
		name, data, err := h.readMedium(plugin.ForCall(r.Context()), r.PathValue("medium"))
		if err != nil {
			http.Error(w, "not available", http.StatusNotFound)
			return
		}
		lines := textLines(data)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"name": name, "lines": len(lines), "first": lines[0]})
	})
	// a picture scaled down by the wiki (max_width): its size, with the
	// rules of reading files for the person
	mux.HandleFunc("GET /media/{medium}/picture", func(w http.ResponseWriter, r *http.Request) {
		width, _ := strconv.Atoi(r.URL.Query().Get("width"))
		stream, err := h.host.Media.ReadMedium(plugin.ForCall(r.Context()), &pluginv1.ReadMediumRequest{
			Ref: &pluginv1.ObjectRef{Kind: "medium", Id: r.PathValue("medium")}, MaxWidth: int32(min(width, 100000))}) // #nosec G115 -- bounded
		if err != nil {
			http.Error(w, "not available", http.StatusNotFound)
			return
		}
		var data []byte
		for {
			c, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if status.Code(err) == codes.InvalidArgument {
				http.Error(w, status.Convert(err).Message(), http.StatusBadRequest)
				return
			}
			if err != nil {
				http.Error(w, "not available", http.StatusNotFound)
				return
			}
			data = append(data, c.GetData()...)
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			http.Error(w, "not a picture", http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"width": cfg.Width, "height": cfg.Height, "type": format})
	})
	// the note: PUT sets it, PATCH adds to it, DELETE clears it. It lives
	// in the memory of this process only (an example of the methods, not
	// of keeping data).
	note := func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text           string `json:"text"`
			AcceptWarnings bool   `json:"accept_warnings"`
			OverridePolicy string `json:"override_policy"`
		}
		if r.Method != http.MethodDelete {
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			// the content policies of the wiki check the note before it is
			// kept (manifest: content_kinds), with the decision the person
			// sent: a warning is accepted, a refusal overridden (admins)
			h.mu.Lock()
			next := in.Text
			if r.Method == http.MethodPatch {
				next = h.note + in.Text
			}
			h.mu.Unlock()
			res, err := h.host.Content.CheckPolicies(plugin.ForCall(r.Context()), &pluginv1.CheckPoliciesRequest{Kind: "note", Text: next,
				AcceptWarnings: in.AcceptWarnings, OverrideReason: in.OverridePolicy})
			if status.Code(err) == codes.InvalidArgument {
				http.Error(w, status.Convert(err).Message(), http.StatusBadRequest) // e.g. a reason too short
				return
			}
			if err != nil {
				http.Error(w, "the content policies could not be asked", http.StatusServiceUnavailable)
				return
			}
			if res.GetResult() != pluginv1.CheckPoliciesResponse_RESULT_ALLOW {
				code, st := "policy_warning", http.StatusConflict
				if res.GetResult() == pluginv1.CheckPoliciesResponse_RESULT_REFUSE {
					code, st = "policy_refused", http.StatusUnprocessableEntity
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(st)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "findings": res.GetFindings()})
				return
			}
		}
		h.mu.Lock()
		switch r.Method {
		case http.MethodPut:
			h.note = in.Text
		case http.MethodPatch:
			h.note += in.Text
		default:
			h.note = ""
		}
		h.noteBy = 0
		if h.note != "" {
			h.noteBy = plugin.Call(r.Context()).GetPrincipal().GetPerson().GetId()
		}
		text := h.note
		h.mu.Unlock()
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"note": text})
	}
	// POST forget: critical (safety.recent_sign_in); the host lets it
	// through only for a fresh browser sign-in or the command line on the
	// server, never for an API key
	// PUT greeting/name: the name the person wants to be greeted with,
	// kept by the wiki (person_data); base_version 0 creates it, otherwise
	// it must be the version read (a conflict answers 409)
	mux.HandleFunc("PUT /greeting/name", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name        string `json:"name"`
			BaseVersion int64  `json:"base_version"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		value, _ := json.Marshal(map[string]string{"name": in.Name})
		d, err := h.host.People.PutPersonData(plugin.ForCall(r.Context()), &pluginv1.PutPersonDataRequest{Key: "greeting", ValueJson: string(value), BaseVersion: in.BaseVersion})
		switch status.Code(err) {
		case codes.OK:
		case codes.Aborted:
			http.Error(w, "the name changed meanwhile", http.StatusConflict)
			return
		case codes.InvalidArgument:
			http.Error(w, "not a valid name", http.StatusBadRequest)
			return
		default:
			http.Error(w, "the host did not answer", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"name": in.Name, "version": d.GetVersion()})
	})
	// PUT greeting/later: when the person wants the next greeting; the
	// datetime field of the view sends a moment in UTC, "" clears it
	mux.HandleFunc("PUT /greeting/later", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			At string `json:"at"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		at := ""
		if in.At != "" {
			t, err := time.Parse(time.RFC3339, in.At)
			if err != nil {
				http.Error(w, "not a moment", http.StatusBadRequest)
				return
			}
			at = t.UTC().Format(time.RFC3339)
		}
		who := plugin.Call(r.Context()).GetPrincipal().GetPerson().GetId()
		h.mu.Lock()
		if h.greetAt == nil {
			h.greetAt = map[int64]string{}
		}
		if at == "" {
			delete(h.greetAt, who)
		} else {
			h.greetAt[who] = at
		}
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"at": at})
	})
	// GET account: the person's account at the sign-in service, read with
	// the person's connection; the wiki adds the access in its proxy, the
	// plugin never holds it
	mux.HandleFunc("GET /account", func(w http.ResponseWriter, r *http.Request) {
		cl := h.host.ConnectionClient(r.Context(), "account", false, 10*time.Second)
		res, err := cl.Get("http://localhost:8180/realms/ewiki-conn/protocol/openid-connect/userinfo")
		if err != nil {
			http.Error(w, "the service did not answer", http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		if st := res.Header.Get("Ewiki-Connection-Status"); st != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"connection": st})
			return
		}
		var info struct {
			Username string `json:"preferred_username"`
		}
		if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&info) != nil {
			http.Error(w, "the service refused", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"account": info.Username})
	})
	// POST account/connect: the address of the wiki's page where the person
	// agrees to connect the service
	mux.HandleFunc("POST /account/connect", func(w http.ResponseWriter, r *http.Request) {
		res, err := h.host.Connections.StartConnect(plugin.ForCall(r.Context()), &pluginv1.StartConnectRequest{Name: "account", ReturnPath: "/app/profile"})
		if err != nil {
			http.Error(w, "cannot connect now: "+status.Convert(err).Message(), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"url": res.GetUrl()})
	})
	mux.HandleFunc("POST /forget", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.note = ""
		h.mu.Unlock()
		h.changes.Store(0)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /note", note)
	mux.HandleFunc("PATCH /note", note)
	mux.HandleFunc("DELETE /note", note)
	h.wishes.routes(mux) // the public form and the confirmation page (wishes.go)
	return mux
}

// RenderMacro renders the block "greeting" (manifest: macros). The host
// asks without a person, so the result is the same for every reader; it
// checked the settings against the schema and cleans the HTML anyway.
func (h *hello) RenderMacro(_ context.Context, req *pluginv1.RenderMacroRequest) (*pluginv1.RenderMacroResponse, error) {
	if req.GetName() == "card-greeting" {
		// the card was chosen from those the person may sign; the wiki
		// checked that when the page was saved
		var p struct {
			Card int64 `json:"card"`
		}
		if err := json.Unmarshal([]byte(req.GetParamsJson()), &p); err != nil || p.Card <= 0 {
			return nil, status.Error(codes.InvalidArgument, "settings")
		}
		word := "A greeting for the card"
		if req.GetContext().GetLanguage() == "de" {
			word = "Ein Gruß für die Karte"
		}
		html := fmt.Sprintf(`<p class="example-hello">%s <a href="/e/%d">%d</a></p>`, word, p.Card, p.Card)
		return &pluginv1.RenderMacroResponse{Html: html, Text: fmt.Sprintf("%s %d", word, p.Card), MaxAgeSeconds: 3600}, nil
	}
	if req.GetName() == "wish-state" {
		// the HTML for everyone (print, search, without JavaScript); the
		// view (ui: wish-state) shows the state for the reader
		text := "The state of the wishes of the wish box."
		if req.GetContext().GetLanguage() == "de" {
			text = "Der Stand der Wünsche der Wunschbox."
		}
		return &pluginv1.RenderMacroResponse{Html: `<p class="example-hello">` + text + `</p>`, Text: text, MaxAgeSeconds: 3600}, nil
	}
	if req.GetName() != "greeting" && req.GetName() != "live-greeting" {
		return nil, status.Errorf(codes.NotFound, "no block %q", req.GetName())
	}
	var p struct {
		To string `json:"to"`
	}
	if err := json.Unmarshal([]byte(req.GetParamsJson()), &p); err != nil {
		return nil, status.Error(codes.InvalidArgument, "settings")
	}
	if p.To == "" {
		p.To = "world"
	}
	word := "Hello"
	if req.GetContext().GetLanguage() == "de" {
		word = "Hallo"
	}
	html := fmt.Sprintf(`<p class="example-hello">%s, <strong>%s</strong>!</p>`, word, htmlpkg.EscapeString(p.To))
	return &pluginv1.RenderMacroResponse{Html: html, Text: word + ", " + p.To + "!", MaxAgeSeconds: 3600}, nil
}

// card is the fields of the element type example.hello.card.
type card struct {
	To    string  `json:"to"`
	Mood  string  `json:"mood"`
	Stars float64 `json:"stars"`
}

func readCard(body string) (card, error) {
	var b struct {
		Fields card `json:"fields"`
	}
	err := json.Unmarshal([]byte(body), &b)
	return b.Fields, err
}

// ValidateElement checks a greeting card before it is saved: the host
// checked the fields against the schema already; the plugin adds its own
// rule (nobody greets "nobody").
func (h *hello) ValidateElement(_ context.Context, req *pluginv1.ValidateElementRequest) (*pluginv1.ValidateElementResponse, error) {
	c, err := readCard(req.GetBodyJson())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "body")
	}
	if strings.EqualFold(c.To, "nobody") {
		return &pluginv1.ValidateElementResponse{Problems: []*pluginv1.ErrorInfo{{Code: "nobody", Field: "to", Message: "a card needs somebody to greet"}}}, nil
	}
	return &pluginv1.ValidateElementResponse{}, nil
}

// RenderElement renders the card when it is saved (without a person; the
// host cleans the HTML and keeps it with the version, with the values of
// element_data it gives).
func (h *hello) RenderElement(_ context.Context, req *pluginv1.RenderElementRequest) (*pluginv1.RenderElementResponse, error) {
	c, err := readCard(req.GetBodyJson())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "body")
	}
	word := "Greetings to"
	if req.GetLanguage() == "de" {
		word = "Grüße an"
	}
	stars := strings.Repeat("★", int(c.Stars))
	// the script shows (and the tests of the wiki check) that the host
	// cleans what a plugin renders: it never reaches a reader
	html := fmt.Sprintf(`<p class="example-hello-card">%s <strong>%s</strong> %s</p><script>alert(1)</script>`, word, htmlpkg.EscapeString(c.To), stars)
	// what the card says, kept by the wiki with this version for reports
	// (element_data "card"; only the fields that are set)
	data := map[string]any{"to": c.To}
	if c.Mood != "" {
		data["mood"] = c.Mood
	}
	if c.Stars > 0 {
		data["stars"] = c.Stars
	}
	value, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return &pluginv1.RenderElementResponse{Html: html, Text: word + " " + c.To,
		Data: []*pluginv1.ElementDataEntry{{Key: "card", ValueJson: string(value)}}}, nil
}

// Preview says what is behind an address of the sign-in service (manifest:
// link_previews): the account of the person the wiki asks for, read with
// that person's connection "account". The wiki gives the call token of
// that person in the request's context; without a connection the wiki's
// proxy answers that, and there is no preview.
func (h *hello) Preview(ctx context.Context, req *pluginv1.PreviewRequest) (*pluginv1.PreviewResponse, error) {
	ctx = plugin.WithCall(ctx, req.GetContext())
	res, err := h.host.ConnectionClient(ctx, "account", false, 4*time.Second).Get("http://localhost:8180/realms/ewiki-conn/protocol/openid-connect/userinfo")
	if err != nil {
		return nil, status.Error(codes.Unavailable, "the service did not answer")
	}
	defer res.Body.Close()
	if res.Header.Get("Ewiki-Connection-Status") != "" || res.StatusCode != http.StatusOK {
		return nil, status.Error(codes.FailedPrecondition, "not connected")
	}
	var info struct {
		Username string `json:"preferred_username"`
		Email    string `json:"email"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&info) != nil {
		return nil, status.Error(codes.Unavailable, "the service answered something else")
	}
	return &pluginv1.PreviewResponse{
		Title:       &pluginv1.LocalizedText{Text: map[string]string{"en": "Account " + info.Username, "de": "Konto " + info.Username}},
		Description: "Signed in at the sign-in service (example).",
		Status:      "active", MaxAgeSeconds: 60}, nil
}

// ValidateValue checks a value of the property type isbn (manifest:
// property_types): an ISBN-13 (or ISBN-10) with a correct check digit; the
// wiki keeps the digits it answers.
func (h *hello) ValidateValue(_ context.Context, req *pluginv1.ValidateValueRequest) (*pluginv1.ValidateValueResponse, error) {
	if req.GetType() != "isbn" {
		return nil, status.Error(codes.InvalidArgument, "unknown type")
	}
	var s string
	if json.Unmarshal([]byte(req.GetValueJson()), &s) != nil {
		return &pluginv1.ValidateValueResponse{Problems: []*pluginv1.ErrorInfo{{Code: "text", Message: "an ISBN is written as text"}}}, nil
	}
	digits := isbnDigits(s)
	if !isbnValid(digits) {
		return &pluginv1.ValidateValueResponse{Problems: []*pluginv1.ErrorInfo{{Code: "isbn", Message: "not a valid ISBN (check digit)"}}}, nil
	}
	norm, _ := json.Marshal(digits)
	return &pluginv1.ValidateValueResponse{ValueJson: string(norm)}, nil
}

// FormatValue gives the text of an ISBN ("ISBN " and its digits, kept
// simple for an example) and its digits as the sort key.
func (h *hello) FormatValue(_ context.Context, req *pluginv1.FormatValueRequest) (*pluginv1.FormatValueResponse, error) {
	var s string
	if json.Unmarshal([]byte(req.GetValueJson()), &s) != nil {
		return nil, status.Error(codes.InvalidArgument, "value")
	}
	return &pluginv1.FormatValueResponse{Text: "ISBN " + s, SortKey: s}, nil
}

// RunCommand answers the commands of the "/" menu of the editor
// (manifest: editor_commands). "greeting" inserts Markdown, "greeting-block"
// the plugin's own block. The wiki checks the form before and the answer
// after; nothing is saved until the person saves the page.
func (h *hello) RunCommand(_ context.Context, req *pluginv1.RunCommandRequest) (*pluginv1.EditorInsert, error) {
	var form struct {
		To string `json:"to"`
	}
	if req.GetParamsJson() != "" && json.Unmarshal([]byte(req.GetParamsJson()), &form) != nil {
		return nil, status.Error(codes.InvalidArgument, "params")
	}
	switch req.GetCommand() {
	case "greeting":
		to := form.To
		if to == "" {
			to = req.GetSelection()
		}
		if to == "" {
			to = "world"
		}
		return &pluginv1.EditorInsert{Insert: &pluginv1.EditorInsert_Markdown{Markdown: "**Hello, " + markdownText(to) + "!**"}}, nil
	case "greeting-block":
		params, _ := json.Marshal(map[string]string{"to": form.To})
		return &pluginv1.EditorInsert{Insert: &pluginv1.EditorInsert_Macro{Macro: &pluginv1.MacroCall{Name: "greeting", ParamsJson: string(params)}}}, nil
	}
	return nil, status.Error(codes.InvalidArgument, "unknown command")
}

// Deliver is the notification channel "log" (manifest:
// notification_channels): the wiki hands over a notification of a person
// who switched the channel on, already in their language. The example
// counts it; "[unreachable]" in the title answers that the person cannot
// be reached (the wiki switches the channel off for them), "[retry]" asks
// the wiki to try again later.
func (h *hello) Deliver(_ context.Context, req *pluginv1.DeliverRequest) (*pluginv1.DeliverResponse, error) {
	switch {
	case req.GetChannel() != "log":
		return nil, status.Error(codes.InvalidArgument, "unknown channel")
	case strings.Contains(req.GetTitle(), "[unreachable]"):
		return &pluginv1.DeliverResponse{Result: pluginv1.DeliverResponse_RESULT_NOT_REACHABLE, Message: "no account at the example service"}, nil
	case strings.Contains(req.GetTitle(), "[retry]"):
		return &pluginv1.DeliverResponse{Result: pluginv1.DeliverResponse_RESULT_RETRY, Message: "busy"}, nil
	}
	h.delivered.Add(1)
	h.lastDelivered.Store(req.GetTitle())
	return &pluginv1.DeliverResponse{Result: pluginv1.DeliverResponse_RESULT_DELIVERED}, nil
}

// Receive takes an e-mail to the address example.hello+{page} (manifest:
// inbound_mail). It notes address, sender (and whether it may act for
// them) and subject and answers with a thank-you; the wiki sends the
// answer only to a checked sender. A subject
// with "[retry]" fails, so the wiki tries again later.
func (h *hello) Receive(_ context.Context, req *pluginv1.ReceiveMailRequest) (*pluginv1.ReceiveMailResponse, error) {
	if strings.Contains(req.GetSubject(), "[retry]") {
		return nil, status.Error(codes.Unavailable, "busy, try again later")
	}
	from := req.GetFromAddress()
	if p := req.GetFrom(); p.GetId() != 0 {
		from = fmt.Sprintf("person %d", p.GetId())
	}
	// the wiki lets the plugin act for the sender only when the person
	// allows it; then the call carries their token (here only noted)
	if c := req.GetContext(); c.GetCallToken() != "" {
		from += ", acting for " + c.GetPrincipal().GetPerson().GetUsername()
	}
	h.mails.Add(1)
	h.lastMail.Store(fmt.Sprintf("%s|%s|%s|%d attachments", req.GetTo(), from, req.GetSubject(), len(req.GetAttachments())))
	return &pluginv1.ReceiveMailResponse{Accepted: true, Reply: "Thank you, the example plugin received: " + req.GetSubject()}, nil
}

// PutEvent writes an event into the calendar of the example service
// (manifest: calendar_providers) for the person of the call; a real plugin
// would use the person's connection service-key. A title with "[fail]"
// fails, so the wiki tries again later.
func (h *hello) PutEvent(_ context.Context, req *pluginv1.PutEventRequest) (*pluginv1.PutEventResponse, error) {
	who := req.GetContext().GetPrincipal().GetPerson().GetUsername()
	switch {
	case who == "" || req.GetContext().GetCallToken() == "":
		return nil, status.Error(codes.PermissionDenied, "an event is written for a person")
	case strings.Contains(req.GetTitle(), "[fail]"):
		return nil, status.Error(codes.Unavailable, "the calendar is busy")
	}
	h.calMu.Lock()
	defer h.calMu.Unlock()
	if h.calendar == nil {
		h.calendar = map[string]map[string]string{}
	}
	if h.calendar[who] == nil {
		h.calendar[who] = map[string]string{}
	}
	h.calendar[who][req.GetUid()] = req.GetTitle()
	if h.calTimes == nil {
		h.calTimes = map[string]map[string][2]time.Time{}
	}
	if h.calTimes[who] == nil {
		h.calTimes[who] = map[string][2]time.Time{}
	}
	h.calTimes[who][req.GetUid()] = [2]time.Time{req.GetStart().AsTime(), req.GetEnd().AsTime()}
	return &pluginv1.PutEventResponse{ProviderId: "example-" + req.GetUid()}, nil
}

// DeleteEvent removes an event from the calendar of the person of the call.
func (h *hello) DeleteEvent(_ context.Context, req *pluginv1.DeleteEventRequest) (*pluginv1.DeleteEventResponse, error) {
	who := req.GetContext().GetPrincipal().GetPerson().GetUsername()
	if who == "" || req.GetContext().GetCallToken() == "" {
		return nil, status.Error(codes.PermissionDenied, "an event is removed for a person")
	}
	h.calMu.Lock()
	defer h.calMu.Unlock()
	delete(h.calendar[who], req.GetUid())
	delete(h.calTimes[who], req.GetUid())
	return &pluginv1.DeleteEventResponse{}, nil
}

// FreeBusy tells when the person of the call is busy: the times of the
// events the wiki wrote into the example calendar, nothing else about them.
func (h *hello) FreeBusy(_ context.Context, req *pluginv1.FreeBusyRequest) (*pluginv1.FreeBusyResponse, error) {
	who := req.GetContext().GetPrincipal().GetPerson().GetUsername()
	if who == "" || req.GetContext().GetCallToken() == "" {
		return nil, status.Error(codes.PermissionDenied, "a calendar is read for its person")
	}
	from, to := req.GetFrom().AsTime(), req.GetTo().AsTime()
	h.calMu.Lock()
	defer h.calMu.Unlock()
	out := &pluginv1.FreeBusyResponse{}
	for _, p := range req.GetPeople() {
		if p.GetUsername() != who && p.GetId() != req.GetContext().GetPrincipal().GetPerson().GetId() {
			// another person's calendar is not this person's to read
			out.Unknown = append(out.Unknown, p)
			continue
		}
		for _, t := range h.calTimes[who] {
			if t[1].After(from) && t[0].Before(to) {
				out.Busy = append(out.Busy, &pluginv1.FreeBusyResponse_Busy{Person: p, Start: timestamppb.New(t[0]), End: timestamppb.New(t[1])})
			}
		}
	}
	return out, nil
}

// chatMessage acts on a message of the example chat (chat_integrations)
// for the person of the chat account, if the wiki names one: it reads the
// page and tries to move it to the trash, which the wiki refuses (in chat
// the plugin may only read for the person). It notes what happened in out.
func (h *hello) chatMessage(ctx context.Context, account, page string, out map[string]any) {
	res, err := h.host.Connections.ResolveAccount(plugin.ForCall(ctx), &pluginv1.ResolveAccountRequest{Name: "account", Account: account})
	if err != nil {
		out["chat"] = status.Code(err).String()
		return
	}
	out["chat"], out["chat_person"] = "OK", res.GetPerson().GetUsername()
	if page == "" {
		return
	}
	pctx := plugin.ForCall(plugin.WithCall(ctx, res.GetContext()))
	ref := &pluginv1.ObjectRef{Kind: "element", Id: page}
	if el, err := h.host.Content.GetElement(pctx, &pluginv1.GetElementRequest{Ref: ref}); err == nil {
		out["read"] = el.GetTitle().GetText()["en"]
	} else {
		out["read"] = status.Code(err).String()
	}
	_, err = h.host.Content.TrashElement(pctx, &pluginv1.TrashElementRequest{Ref: ref})
	out["write"] = status.Code(err).String()
	// what the plugin cannot do itself it asks for: the person confirms
	// moving the page to the trash in the wiki (chat_actions)
	conf, err := h.host.Connections.RequestConfirmation(pctx, &pluginv1.RequestConfirmationRequest{Action: "core.elements.delete",
		PathParams: map[string]string{"id": page}, Summary: "Move the page \"" + markdownText(fmt.Sprint(out["read"])) + "\" to the trash"})
	if err != nil {
		out["confirm"] = status.Code(err).String()
		return
	}
	out["confirm"], out["confirm_url"], out["confirm_id"] = "OK", conf.GetUrl(), conf.GetId()
}

// ibanRe finds an IBAN written as usual in groups of four ("DE89 3704
// 0044 0532 0130 00"); kept narrow for an example.
var ibanRe = regexp.MustCompile(`\b[A-Z]{2}[0-9]{2}(?: [A-Z0-9]{4}){3,7}(?: [A-Z0-9]{1,4})?\b`)

// CheckContent is the content policy "no-secrets" (manifest:
// content_policies): asked before a page or a comment is saved, without
// the person who writes. It refuses "top secret" in the title or text and
// warns about an IBAN; the wiki shows the messages and keeps the text.
func (h *hello) CheckContent(_ context.Context, req *pluginv1.CheckContentRequest) (*pluginv1.CheckContentResponse, error) {
	if req.GetPolicy() != "no-secrets" {
		return nil, status.Error(codes.InvalidArgument, "unknown policy")
	}
	text := req.GetBodyJson()
	for _, t := range req.GetTitle().GetText() {
		text += "\n" + t
	}
	switch {
	case strings.Contains(text, "example-policy-silent"):
		// stands for a policy that fails (a service behind it is down), to
		// show how the wiki handles it
		return nil, status.Error(codes.Unavailable, "the example check is not available")
	case strings.Contains(strings.ToLower(text), "top secret"):
		return &pluginv1.CheckContentResponse{Verdict: pluginv1.CheckContentResponse_VERDICT_REFUSE,
			Problems: []*pluginv1.ErrorInfo{{Code: "secret", Message: "The text is marked top secret; it must not be saved here."}}}, nil
	case ibanRe.MatchString(text):
		// the page is classified confidential (the wiki takes the value only
		// where the administration lets the policy set the property)
		return &pluginv1.CheckContentResponse{Verdict: pluginv1.CheckContentResponse_VERDICT_WARN,
			Problems:          []*pluginv1.ErrorInfo{{Code: "iban", Message: "The text seems to contain a bank account number (IBAN)."}},
			SetPropertiesJson: `{"classification": "confidential"}`}, nil
	}
	return &pluginv1.CheckContentResponse{Verdict: pluginv1.CheckContentResponse_VERDICT_ALLOW}, nil
}

// markdownText escapes the characters that would make text Markdown, and
// keeps it in one line.
func markdownText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r':
			b.WriteRune(' ')
		case strings.ContainsRune("\\`*_{}[]()<>#+-.!|:~", r):
			b.WriteRune('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ValidateField is the form field type "isbn" (manifest:
// form_field_types): asked when a form is submitted, without the person,
// in the language of the context; it keeps the digits of a valid ISBN.
func (h *hello) ValidateField(_ context.Context, req *pluginv1.ValidateFieldRequest) (*pluginv1.ValidateFieldResponse, error) {
	if req.GetType() != "isbn" {
		return nil, status.Error(codes.InvalidArgument, "unknown type")
	}
	var s string
	if json.Unmarshal([]byte(req.GetValueJson()), &s) != nil {
		return nil, status.Error(codes.InvalidArgument, "value")
	}
	digits := isbnDigits(s)
	if !isbnValid(digits) {
		msg := "This is not a valid ISBN (check digit)."
		if req.GetContext().GetLanguage() == "de" {
			msg = "Das ist keine gültige ISBN (Prüfziffer)."
		}
		return &pluginv1.ValidateFieldResponse{Problems: []*pluginv1.ErrorInfo{{Code: "isbn", Message: msg}}}, nil
	}
	norm, _ := json.Marshal(digits)
	return &pluginv1.ValidateFieldResponse{ValueJson: string(norm)}, nil
}

// RunStep is the workflow step "stamp" (manifest: workflow_steps): it
// answers with a stamp for the case data, which the wiki keeps under the
// id of the step. The person it acts for comes with the call; the key is
// the same for every try of the same step, so the example uses it as the
// number of the stamp. With "fail" it fails for good.
func (h *hello) RunStep(_ context.Context, req *pluginv1.RunStepRequest) (*pluginv1.RunStepResponse, error) {
	if req.GetStep() != "stamp" {
		return nil, status.Error(codes.InvalidArgument, "unknown step")
	}
	var cfg struct {
		Text string `json:"text"`
		Fail bool   `json:"fail"`
	}
	if json.Unmarshal([]byte(req.GetConfigJson()), &cfg) != nil {
		return nil, status.Error(codes.InvalidArgument, "config")
	}
	if cfg.Fail {
		return &pluginv1.RunStepResponse{Result: pluginv1.RunStepResponse_RESULT_FAILED, Message: "asked to fail"}, nil
	}
	// the trigger that started the case, as the wiki kept it (a case
	// started by hand has none)
	var trigger map[string]string
	_ = json.Unmarshal([]byte(req.GetWorkflow().GetTriggerJson()), &trigger)
	out, _ := json.Marshal(map[string]string{"stamp": cfg.Text, "by": req.GetWorkflow().GetContext().GetPrincipal().GetPerson().GetUsername(), "key": req.GetIdempotencyKey(),
		"trigger_tag": trigger["trigger.data.tag"]})
	return &pluginv1.RunStepResponse{Result: pluginv1.RunStepResponse_RESULT_DONE, OutputJson: string(out)}, nil
}

// Evaluate is the workflow condition "isbn_valid" (manifest:
// workflow_conditions): true when the field of the case data named in the
// configuration holds a valid ISBN.
func (h *hello) Evaluate(_ context.Context, req *pluginv1.EvaluateRequest) (*pluginv1.EvaluateResponse, error) {
	if req.GetCondition() != "isbn_valid" {
		return nil, status.Error(codes.InvalidArgument, "unknown condition")
	}
	var cfg struct {
		Field string `json:"field"`
	}
	var data map[string]any
	if json.Unmarshal([]byte(req.GetConfigJson()), &cfg) != nil || json.Unmarshal([]byte(req.GetWorkflow().GetDataJson()), &data) != nil {
		return nil, status.Error(codes.InvalidArgument, "config or data")
	}
	v, _ := data[cfg.Field].(string)
	return &pluginv1.EvaluateResponse{Result: isbnValid(isbnDigits(v))}, nil
}

// Poll is the workflow trigger "greetings" (manifest: workflow_triggers):
// each greeting chosen when a page was published is one match, at most 100
// a time. The cursor is the number of the last greeting reported; the
// wiki starts one case per match id, even when a poll repeats one. The
// counter lives in memory: after a restart of the plugin it starts again
// at 0 and the cursor of the wiki is reset with it.
func (h *hello) Poll(_ context.Context, req *pluginv1.PollRequest) (*pluginv1.PollResponse, error) {
	if req.GetTrigger() != "greetings" {
		return nil, status.Errorf(codes.NotFound, "unknown trigger %q", req.GetTrigger())
	}
	var cfg struct {
		Tag string `json:"tag"`
	}
	_ = json.Unmarshal([]byte(req.GetConfigJson()), &cfg)
	from, _ := strconv.ParseInt(req.GetCursor(), 10, 64)
	n := h.greetings.Load()
	if from > n { // the plugin was restarted
		from = 0
	}
	last, _ := h.lastGreeting.Load().(string)
	res := &pluginv1.PollResponse{Cursor: strconv.FormatInt(from, 10)}
	for i := from + 1; i <= n && len(res.Matches) < 100; i++ {
		// the site and the workflow that ask (a plugin with data per site
		// gives only that site's matches, and may answer only to a workflow
		// chosen for it)
		d := map[string]any{"number": i, "tag": cfg.Tag, "site": req.GetSite(), "workflow": req.GetWorkflow().GetId()}
		if i == n {
			d["text"] = last
		}
		raw, _ := json.Marshal(d)
		res.Matches = append(res.Matches, &pluginv1.PollResponse_Match{Id: "greeting-" + strconv.FormatInt(i, 10), DataJson: string(raw)})
		res.Cursor = strconv.FormatInt(i, 10)
	}
	return res, nil
}

// Questions are the questions of the template "project" (manifest:
// templates): its name, and whether a first minutes page is made.
func (h *hello) Questions(_ context.Context, req *pluginv1.TemplateQuestionsRequest) (*pluginv1.TemplateQuestionsResponse, error) {
	if req.GetTemplate() != "project" {
		return nil, status.Errorf(codes.NotFound, "unknown template %q", req.GetTemplate())
	}
	return &pluginv1.TemplateQuestionsResponse{Form: &pluginv1.Schema{Json: `{"type": "object", "additionalProperties": false, "required": ["name"],
		"properties": {"name": {"type": "string", "minLength": 1, "maxLength": 80, "title": "Name of the project", "x-ewiki-i18n": {"de": {"title": "Name des Projekts"}}},
		"minutes": {"type": "boolean", "title": "With a first minutes page", "x-ewiki-i18n": {"de": {"title": "Mit einer ersten Protokollseite"}}}}}`}}, nil
}

// Instantiate makes the project: the category of the project with a
// category for minutes below it, an overview page with the greeting block
// in the project's category and, if asked, a minutes page. The wiki checks
// all of it with the rights of the person and creates it at once or not
// at all.
func (h *hello) Instantiate(_ context.Context, req *pluginv1.InstantiateRequest) (*pluginv1.InstantiateResponse, error) {
	if req.GetTemplate() != "project" {
		return nil, status.Errorf(codes.NotFound, "unknown template %q", req.GetTemplate())
	}
	var a struct {
		Name    string `json:"name"`
		Minutes bool   `json:"minutes"`
	}
	if err := json.Unmarshal([]byte(req.GetAnswersJson()), &a); err != nil || strings.TrimSpace(a.Name) == "" {
		return nil, status.Error(codes.InvalidArgument, "the name of the project is missing")
	}
	text := func(en, de string) *pluginv1.LocalizedText {
		return &pluginv1.LocalizedText{Text: map[string]string{"en": en, "de": de}}
	}
	page := func(src string) string {
		b, _ := json.Marshal(map[string]string{"format": "markdown", "source": src})
		return string(b)
	}
	res := &pluginv1.InstantiateResponse{
		Categories: []*pluginv1.InstantiateResponse_NewCategory{
			{Title: text(a.Name, a.Name), ParentIndex: -1},
			{Title: text("Minutes", "Protokolle"), ParentIndex: 0},
		},
		Elements: []*pluginv1.InstantiateResponse_NewElement{{Type: "core.html", Title: text("Overview", "Übersicht"), CategoryIndex: 0,
			BodyJson: page("What " + markdownText(a.Name) + " is about.\n\n::example.hello.greeting{to=\"the team\"}\n")}},
	}
	if a.Minutes {
		res.Elements = append(res.Elements, &pluginv1.InstantiateResponse_NewElement{Type: "core.html", Title: text("Kickoff", "Kickoff"), CategoryIndex: 1,
			BodyJson: page("Who was there, what was decided.\n")})
	}
	return res, nil
}

// isbnDigits keeps the digits of an ISBN (and a final X of an ISBN-10).
func isbnDigits(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= '0' && r <= '9') || r == 'X' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// isbnValid checks the check digit of an ISBN-13 or ISBN-10.
func isbnValid(d string) bool {
	switch len(d) {
	case 13:
		sum := 0
		for i, r := range d {
			if r == 'X' {
				return false
			}
			n := int(r - '0')
			if i%2 == 1 {
				n *= 3
			}
			sum += n
		}
		return sum%10 == 0
	case 10:
		sum := 0
		for i, r := range d {
			n := int(r - '0')
			if r == 'X' {
				if i != 9 {
					return false
				}
				n = 10
			}
			sum += n * (10 - i)
		}
		return sum%11 == 0
	}
	return false
}

// RunJob runs one of the plugin's jobs (manifest: jobs). The summary is
// what the administration shows in the history of the job.
func (h *hello) RunJob(_ context.Context, req *pluginv1.RunJobRequest) (*pluginv1.RunJobResponse, error) {
	who := "the schedule"
	if p := req.GetTriggeredBy().GetPerson(); p != nil {
		who = p.GetUsername()
	}
	switch req.GetName() {
	case "greet":
		if req.GetDryRun() {
			return &pluginv1.RunJobResponse{Summary: "would greet (a trial run), started by " + who}, nil
		}
		return &pluginv1.RunJobResponse{Summary: "greeted, started by " + who}, nil
	case "count":
		return &pluginv1.RunJobResponse{Summary: "counted for the site " + req.GetSite()}, nil
	}
	return nil, status.Error(codes.NotFound, "no such job")
}

func main() {
	err := plugin.Serve(plugin.Info{ID: "example.hello", Version: "1.0.0", Manifest: manifest},
		func(h *plugin.Host) pluginv1.PluginServer { return &hello{host: h} })
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// ExportPersonalData gives what the plugin keeps about a person (serves:
// Privacy): the note, if the person wrote it last. Nothing else is about
// a person; for anyone else the answer is empty.
func (h *hello) ExportPersonalData(req *pluginv1.PersonalDataRequest, s grpc.ServerStreamingServer[pluginv1.PersonalDataPart]) error {
	h.mu.Lock()
	note, by := h.note, h.noteBy
	h.mu.Unlock()
	if by == 0 || by != req.GetPerson().GetId() {
		return nil
	}
	data, err := json.Marshal(map[string]any{"note": note, "written_by_you": true})
	if err != nil {
		return err
	}
	if err := s.Send(&pluginv1.PersonalDataPart{Part: &pluginv1.PersonalDataPart_File{File: &pluginv1.ExportHead{Name: "note.json", ContentType: "application/json"}}}); err != nil {
		return err
	}
	return s.Send(&pluginv1.PersonalDataPart{Part: &pluginv1.PersonalDataPart_Chunk{Chunk: &pluginv1.Chunk{Data: data}}})
}

// ErasePersonalData forgets the note if the person wrote it last; asked
// again, nothing is left to do (the host repeats until it succeeds).
func (h *hello) ErasePersonalData(_ context.Context, req *pluginv1.ErasePersonalDataRequest) (*pluginv1.ErasePersonalDataResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.noteBy == 0 || h.noteBy != req.GetPerson().GetId() {
		return &pluginv1.ErasePersonalDataResponse{}, nil
	}
	h.note, h.noteBy = "", 0
	return &pluginv1.ErasePersonalDataResponse{Erased: 1}, nil
}

// Thumbnail makes the preview of a gzip file (manifest: thumbnails, with
// the confirmed grant files.inspect), a type the wiki does not show
// itself: the beginning of the unpacked content as search text, and a
// picture of how often each byte value occurs. Test markers in the
// content: "EXAMPLE-PREVIEW-FAIL" makes the call fail (the wiki tries
// again later), "EXAMPLE-PREVIEW-BROKEN" answers bytes that are no
// picture (the wiki refuses them).
func (h *hello) Thumbnail(stream grpc.ClientStreamingServer[pluginv1.FileStreamPart, pluginv1.ThumbnailResponse]) error {
	var packed bytes.Buffer
	for {
		part, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if packed.Len() < 1<<20 { // the beginning is enough for the example
			packed.Write(part.GetChunk().GetData())
		}
	}
	zr, err := gzip.NewReader(&packed)
	if err != nil {
		return status.Error(codes.InvalidArgument, "not a gzip file")
	}
	content, _ := io.ReadAll(io.LimitReader(zr, 64<<10))
	text := strings.ToValidUTF8(string(content), " ")
	switch {
	case strings.Contains(text, "EXAMPLE-PREVIEW-FAIL"):
		return status.Error(codes.Unavailable, "the example preview fails on purpose")
	case strings.Contains(text, "EXAMPLE-PREVIEW-BROKEN"):
		return stream.SendAndClose(&pluginv1.ThumbnailResponse{Picture: &pluginv1.FileData{ContentType: "image/png", Data: []byte("not a picture")}})
	}
	var counts [256]int
	most := 1
	for _, b := range content {
		counts[b]++
		most = max(most, counts[b])
	}
	img := image.NewRGBA(image.Rect(0, 0, 256, 128))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	bar := color.RGBA{R: 0x1f, G: 0x6f, B: 0xb2, A: 0xff}
	for x, n := range counts {
		for y := 128 - n*128/most; y < 128; y++ {
			img.Set(x, y, bar)
		}
	}
	var pic bytes.Buffer
	if err := png.Encode(&pic, img); err != nil {
		return err
	}
	return stream.SendAndClose(&pluginv1.ThumbnailResponse{Picture: &pluginv1.FileData{Name: "preview.png", ContentType: "image/png", Data: pic.Bytes()},
		Text: "Example preview: " + text, Pages: 1})
}

// DescribeView describes the plugin's views (manifest: ui, way 1) as a
// tree of building blocks (ewiki.ui.v1); the wiki checks it and draws it
// with its own components. "greetings" is a page for everyone: the
// greetings so far as a table and a form to choose the name one is
// greeted with (the action example.hello.greeting.name). "status" is a
// page of the administration with the counts of the plugin.
// readMedium reads a file of the media library with the call token in ctx
// (the person of the request): the wiki hands over only what that person
// may download.
func (h *hello) readMedium(ctx context.Context, id string) (string, []byte, error) {
	ref := &pluginv1.ObjectRef{Kind: "medium", Id: id}
	m, err := h.host.Media.GetMedium(ctx, &pluginv1.GetMediumRequest{Ref: ref})
	if err != nil {
		return "", nil, err
	}
	stream, err := h.host.Media.ReadMedium(ctx, &pluginv1.ReadMediumRequest{Ref: ref})
	if err != nil {
		return "", nil, err
	}
	var data []byte
	for {
		c, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return m.GetName(), data, nil
		}
		if err != nil {
			return "", nil, err
		}
		data = append(data, c.GetData()...)
	}
}

// mandateError answers a refusal of the Mandates service.
func mandateError(w http.ResponseWriter, err error) {
	switch status.Code(err) {
	case codes.NotFound:
		http.Error(w, "no such mandate", http.StatusNotFound)
	case codes.InvalidArgument, codes.FailedPrecondition:
		http.Error(w, status.Convert(err).Message(), http.StatusBadRequest)
	case codes.PermissionDenied:
		http.Error(w, status.Convert(err).Message(), http.StatusForbidden)
	case codes.ResourceExhausted:
		http.Error(w, status.Convert(err).Message(), http.StatusTooManyRequests)
	default:
		http.Error(w, "the wiki did not answer", http.StatusBadGateway)
	}
}

// textLines are the lines of a text file (at least one).
func textLines(data []byte) []string {
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
}

// View is the view of a text file on its page (file_handlers: lines),
// read for the person who looks.
func (h *hello) View(ctx context.Context, req *pluginv1.ViewFileRequest) (*pluginv1.ViewFileResponse, error) {
	_, data, err := h.readMedium(plugin.ForCall(plugin.WithCall(ctx, req.GetContext())), req.GetFile().GetId())
	if err != nil {
		return nil, status.Error(codes.NotFound, "the file cannot be read")
	}
	lines := textLines(data)
	t := func(en, de string) map[string]string { return map[string]string{"en": en, "de": de} }
	n := strconv.Itoa(len(lines))
	first := lines[:min(3, len(lines))]
	items := make([]map[string]string, len(first))
	for i, l := range first {
		items[i] = map[string]string{"en": l, "de": l}
	}
	tree, _ := json.Marshal(map[string]any{"kind": "section", "title": t("Lines of the text", "Zeilen des Texts"), "children": []map[string]any{
		{"kind": "text", "text": t("The file has "+n+" lines. The first ones:", "Die Datei hat "+n+" Zeilen. Die ersten:")},
		{"kind": "list", "items": items},
	}})
	return &pluginv1.ViewFileResponse{TreeJson: string(tree)}, nil
}

func (h *hello) DescribeView(_ context.Context, req *pluginv1.DescribeViewRequest) (*pluginv1.DescribeViewResponse, error) {
	type node = map[string]any
	t := func(en, de string) map[string]string { return map[string]string{"en": en, "de": de} }
	var tree node
	switch req.GetView() {
	case "greetings":
		h.mu.Lock()
		rows := []map[string]string{}
		var newest *greeted
		for i := len(h.greeted) - 1; i >= 0 && len(rows) < 50; i-- {
			g := h.greeted[i]
			if newest == nil {
				newest = &g
			}
			rows = append(rows, map[string]string{"number": strconv.FormatInt(g.number, 10), "text": g.text})
		}
		h.mu.Unlock()
		reader := req.GetContext().GetPrincipal().GetPerson().GetUsername()
		h.mu.Lock()
		later := h.greetAt[req.GetContext().GetPrincipal().GetPerson().GetId()]
		h.mu.Unlock()
		list := node{"kind": "notice", "tone": "info", "text": t("No greetings yet.", "Noch keine Grüße.")}
		if len(rows) > 0 {
			list = node{"kind": "table", "label": t("Greetings", "Grüße"), "rows": rows, "columns": []node{
				{"key": "number", "label": t("Number", "Nummer")}, {"key": "text", "label": t("Greeting", "Gruß")}}}
		}
		// Markdown of the plugin: the wiki renders and cleans it
		about := "Greetings are kept as **files** of the plugin. Read more in the [help](/app/help)."
		if req.GetContext().GetLanguage() == "de" {
			about = "Grüße werden als **Dateien** des Plugins behalten. Mehr dazu in der [Hilfe](/app/help)."
		}
		tree = node{"kind": "stack", "children": []node{
			{"kind": "text", "text": t("Hello "+reader+", these are the greetings of the example plugin.", "Hallo "+reader+", das sind die Grüße des Beispiel-Plugins.")},
			{"kind": "markdown", "source": about},
			list,
			{"kind": "form", "label": t("Your name for greetings", "Ihr Name für Grüße"), "action": "example.hello.greeting.name",
				"submit": t("Save", "Speichern"), "fields": []node{
					{"name": "name", "label": t("Name", "Name"), "type": "text", "required": true}}},
			// a moment, chosen in the reader's time zone
			{"kind": "form", "label": t("Next greeting", "Nächster Gruß"), "action": "example.hello.greeting.later",
				"submit": t("Save", "Speichern"), "fields": []node{
					{"name": "at", "label": t("Greet me again at", "Mich wieder grüßen am"), "type": "datetime", "value": later}}},
		}}
		if later != "" {
			tree["children"] = append(tree["children"].([]node), node{"kind": "text", "text": t("Next greeting (UTC): "+later, "Nächster Gruß (UTC): "+later)})
		}
		if newest != nil {
			// a form and a button for one greeting: their params fill the
			// {name} of the action's path (files/{name}), the wiki checks
			// that when it checks the tree and again when it is called
			file := "greeting-" + strconv.FormatInt(newest.number, 10)
			tree["children"] = append(tree["children"].([]node),
				node{"kind": "form", "label": t("Keep the newest greeting as a file", "Den neuesten Gruß als Datei behalten"),
					"action": "example.hello.files.put", "params": node{"name": file}, "submit": t("Keep", "Behalten"),
					// Markdown, written with the editor of the wiki
					"fields": []node{{"name": "text", "label": t("Text", "Text"), "type": "markdown", "value": newest.text, "required": true}}},
				// a file field: the wiki checks the file and scans it
				// before the plugin gets it (x-ewiki-file of the action)
				node{"kind": "form", "label": t("Upload a greeting from a text file", "Einen Gruß aus einer Textdatei hochladen"),
					"action": "example.hello.files.upload", "params": node{"name": file}, "submit": t("Upload", "Hochladen"),
					"fields": []node{{"name": "file", "label": t("Text file", "Textdatei"), "type": "file", "accept": []string{".txt", "text/plain"}, "required": true}}},
				node{"kind": "button", "label": t("Delete the file "+file, "Die Datei "+file+" löschen"),
					"action": "example.hello.files.delete", "params": node{"name": file}, "variant": "danger"})
		}
	case "status":
		tree = node{"kind": "section", "title": t("Counts", "Zahlen"), "children": []node{
			{"kind": "list", "items": []map[string]string{
				t("Notifications delivered: "+strconv.FormatInt(h.delivered.Load(), 10), "Zugestellte Benachrichtigungen: "+strconv.FormatInt(h.delivered.Load(), 10)),
			}},
			{"kind": "link", "text": t("Documentation of SDK plugins", "Dokumentation der SDK-Plugins"), "href": "/app/help"},
		}}
	case "tile":
		h.mu.Lock()
		n := len(h.greeted)
		h.mu.Unlock()
		tree = node{"kind": "stack", "children": []node{
			{"kind": "text", "text": t("Greetings so far: "+strconv.Itoa(n), "Grüße bisher: "+strconv.Itoa(n))},
			{"kind": "link", "text": t("All greetings", "Alle Grüße"), "href": "/app/p/example.hello/greetings"},
		}}
	case "greeting-editor":
		// the settings of the block as they stand in the page (checked by
		// the wiki against the schema); the form ends with ewiki.settings
		var params struct {
			Settings struct {
				To string `json:"to"`
			} `json:"settings"`
		}
		if err := json.Unmarshal([]byte(req.GetParamsJson()), &params); err != nil {
			return nil, status.Error(codes.InvalidArgument, "parameters")
		}
		tree = node{"kind": "stack", "children": []node{
			{"kind": "text", "text": t("Whom shall the page greet? Pick a friend or type a name.", "Wen soll die Seite grüßen? Wählen Sie oder schreiben Sie einen Namen.")},
			{"kind": "form", "label": t("Greeting", "Gruß"), "action": "ewiki.settings", "submit": t("Apply", "Übernehmen"), "fields": []node{
				{"name": "to", "label": t("To whom", "An wen"), "type": "text", "required": true, "value": params.Settings.To,
					"help": t("For example: friends, colleagues, the team.", "Zum Beispiel: Freunde, Kollegen, das Team.")}}},
		}}
	case "wish-state":
		// a public view: guests too; the token of the page's address, if any
		v, err := h.wishes.stateView(req.GetParamsJson(), t)
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, "parameters")
		}
		tree = v
	case "greeting-island":
		// the wiki read the block from the page the reader may see
		var params struct {
			Element int64 `json:"element"`
			Macro   struct {
				To string `json:"to"`
			} `json:"macro"`
		}
		if err := json.Unmarshal([]byte(req.GetParamsJson()), &params); err != nil {
			return nil, status.Error(codes.InvalidArgument, "parameters")
		}
		to := params.Macro.To
		if to == "" {
			to = "world"
		}
		tree = node{"kind": "stack", "children": []node{
			{"kind": "text", "text": t("Hello, "+to+"! (live)", "Hallo, "+to+"! (lebendig)")},
			{"kind": "button", "label": t("Greet back", "Zurückgrüßen"), "action": "example.hello.greeting", "variant": "secondary"},
		}}
	case "page-panel", "page-action", "space-panel":
		// the wiki checked the page or space: the person may see it
		var params struct {
			Element int64 `json:"element"`
			Space   int64 `json:"space"`
		}
		if err := json.Unmarshal([]byte(req.GetParamsJson()), &params); err != nil {
			return nil, status.Error(codes.InvalidArgument, "parameters")
		}
		if req.GetView() == "space-panel" {
			tree = node{"kind": "text", "text": t("Hello, space "+strconv.FormatInt(params.Space, 10)+"!", "Hallo, Bereich "+strconv.FormatInt(params.Space, 10)+"!")}
			break
		}
		tree = node{"kind": "text", "text": t("Hello, page "+strconv.FormatInt(params.Element, 10)+"!", "Hallo, Seite "+strconv.FormatInt(params.Element, 10)+"!")}
	case "admin-tile":
		tree = node{"kind": "text", "text": t("Notifications delivered: "+strconv.FormatInt(h.delivered.Load(), 10), "Zugestellte Benachrichtigungen: "+strconv.FormatInt(h.delivered.Load(), 10))}
	default:
		return nil, status.Error(codes.NotFound, "unknown view")
	}
	b, err := json.Marshal(tree)
	if err != nil {
		return nil, err
	}
	return &pluginv1.DescribeViewResponse{TreeJson: string(b)}, nil
}

// Scan is the upload scanner (manifest: upload_scanner, with the confirmed
// grant files.inspect): the wiki streams every file before it stores it.
// It stands for a virus scanner with test markers instead of signatures:
// a file containing "EXAMPLE-MALWARE-MARKER" is infected, one containing
// "EXAMPLE-SECRET-MARKER" breaks a rule, one whose name ends in ".locked"
// cannot be checked; everything else is clean. A marker may be split
// between two parts of the stream, so the end of each part is kept.
func (h *hello) Scan(stream grpc.ClientStreamingServer[pluginv1.FileStreamPart, pluginv1.ScanResponse]) error {
	const malware, secret = "EXAMPLE-MALWARE-MARKER", "EXAMPLE-SECRET-MARKER"
	var name string
	var tail []byte
	found := pluginv1.ScanResponse_VERDICT_CLEAN
	finding := ""
	for {
		part, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hd := part.GetHead(); hd != nil {
			name = hd.GetName()
			continue
		}
		data := append(append([]byte(nil), tail...), part.GetChunk().GetData()...)
		switch {
		case found == pluginv1.ScanResponse_VERDICT_CLEAN && strings.Contains(string(data), malware):
			found, finding = pluginv1.ScanResponse_VERDICT_INFECTED, "Example.Test.Marker"
		case found == pluginv1.ScanResponse_VERDICT_CLEAN && strings.Contains(string(data), secret):
			found, finding = pluginv1.ScanResponse_VERDICT_POLICY, "contains a secret marker"
		}
		tail = data[max(0, len(data)-len(malware)):]
	}
	if found == pluginv1.ScanResponse_VERDICT_CLEAN && strings.HasSuffix(name, ".locked") {
		found, finding = pluginv1.ScanResponse_VERDICT_UNKNOWN, "encrypted, cannot be read"
	}
	return stream.SendAndClose(&pluginv1.ScanResponse{Verdict: found, Finding: finding, Engine: "hello example scanner"})
}

// greeted is a greeting chosen when a page was published: its number, the
// page and the text.
type greeted struct {
	number  int64
	element string
	text    string
}

// greetedMax is the most greetings the source "greetings" keeps.
const greetedMax = 50

// Resolve is the source "greetings" (manifest: source_kinds): the pages
// greeted when they were published, newest first, as elements of the wiki
// (the wiki shows only those the reader may see, with their own title);
// with "texts" also each greeting as an entry of its own with the name of
// the reader who asked (the wiki asks with the call token of each
// reader), its number as a property and an address outside the wiki.
func (h *hello) Resolve(_ context.Context, req *pluginv1.SourceResolveRequest) (*pluginv1.SourceResolveResponse, error) {
	if req.GetKind() != "greetings" {
		return nil, status.Errorf(codes.NotFound, "unknown source kind %q", req.GetKind())
	}
	var cfg struct {
		Texts bool `json:"texts"`
	}
	if err := json.Unmarshal([]byte(req.GetSourceJson()), &cfg); err != nil {
		return nil, status.Error(codes.InvalidArgument, "the source is not valid JSON")
	}
	size := int(req.GetPage().GetSize())
	if size <= 0 || size > greetedMax {
		size = greetedMax
	}
	// with the connection of the wiki the wiki names no reader
	reader := req.GetContext().GetPrincipal().GetPerson().GetUsername()
	if req.GetContext().GetPrincipal() == nil {
		reader = "the wiki"
	}
	h.mu.Lock()
	list := slices.Clone(h.greeted)
	h.mu.Unlock()
	res := &pluginv1.SourceResolveResponse{}
	for i := len(list) - 1; i >= 0 && len(res.Items) < size; i-- {
		g := list[i]
		res.Items = append(res.Items, &pluginv1.SourceResolveResponse_Item{Ref: &pluginv1.ObjectRef{Kind: "element", Id: g.element}})
		if cfg.Texts && len(res.Items) < size {
			props, _ := json.Marshal(map[string]any{"number": g.number})
			res.Items = append(res.Items, &pluginv1.SourceResolveResponse_Item{
				Title:          &pluginv1.LocalizedText{Text: map[string]string{"en": "Greeting " + strconv.FormatInt(g.number, 10) + ": " + g.text}},
				Url:            "https://example.com/greetings/" + strconv.FormatInt(g.number, 10),
				Excerpt:        "Asked for " + reader + ".",
				PropertiesJson: string(props),
			})
		}
	}
	return res, nil
}

// Export makes a text file of pages (serves: Exporter, manifest:
// exporters, with the grant content.read). It reads every page with the
// call token of the person who asked, so it gets only what the person may
// see; a category gives its pages (and those of its subcategories with
// recursive). The option "titles_only" leaves out the text.
func (h *hello) Export(req *pluginv1.ExportRequest, stream grpc.ServerStreamingServer[pluginv1.ExportPart]) error {
	if req.GetFormat() != "text" {
		return status.Error(codes.NotFound, "unknown format")
	}
	var opts struct {
		TitlesOnly bool `json:"titles_only"`
	}
	if req.GetOptionsJson() != "" {
		if err := json.Unmarshal([]byte(req.GetOptionsJson()), &opts); err != nil {
			return status.Error(codes.InvalidArgument, "options")
		}
	}
	ctx := plugin.ForCall(plugin.WithCall(stream.Context(), req.GetContext()))
	var b strings.Builder
	write := func(e *pluginv1.Element) {
		title := e.GetTitle().GetText()[req.GetLanguage()]
		if title == "" {
			title = e.GetTitle().GetText()["en"]
		}
		b.WriteString("# " + title + "\n\n")
		if !opts.TitlesOnly {
			b.WriteString(strings.TrimSpace(tagsRe.ReplaceAllString(e.GetHtml(), " ")) + "\n\n")
		}
	}
	for _, o := range req.GetObjects() {
		switch o.GetKind() {
		case "element":
			e, err := h.host.Content.GetElement(ctx, &pluginv1.GetElementRequest{Ref: o})
			if err != nil {
				return err
			}
			write(e)
		case "category":
			res, err := h.host.Content.ListElements(ctx, &pluginv1.ListElementsRequest{Category: o, Recursive: req.GetRecursive()})
			if err != nil {
				return err
			}
			for _, e := range res.GetElements() {
				write(e)
			}
		}
	}
	if err := stream.Send(&pluginv1.ExportPart{Part: &pluginv1.ExportPart_Head{Head: &pluginv1.ExportHead{Name: "pages.txt", ContentType: "text/plain"}}}); err != nil {
		return err
	}
	return stream.Send(&pluginv1.ExportPart{Part: &pluginv1.ExportPart_Chunk{Chunk: &pluginv1.Chunk{Data: []byte(b.String())}}})
}

// tagsRe matches the tags of the HTML of a page (the text export keeps
// only the words).
var tagsRe = regexp.MustCompile(`<[^>]*>`)

// Record receives the page views, searches and downloads of the wiki
// (serves: Analytics, with the confirmed grant analytics.read). The first
// batch is refused once: the wiki keeps it and sends it again.
func (h *hello) Record(_ context.Context, b *pluginv1.AnalyticsBatch) (*pluginv1.AnalyticsBatchResponse, error) {
	if h.statsRefused.CompareAndSwap(false, true) {
		return nil, status.Error(codes.Unavailable, "not ready yet (example)")
	}
	h.statsMu.Lock()
	defer h.statsMu.Unlock()
	if h.statsViews == nil {
		h.statsViews = map[string]int64{}
	}
	for _, hit := range b.GetHits() {
		if hit.GetPerson().GetId() != 0 {
			h.statsNamed++
		}
		switch hit.GetKind() {
		case "view":
			h.statsViews[hit.GetObject().GetKind()+" "+hit.GetObject().GetId()]++
		case "search":
			h.statsSearches++
		}
	}
	return &pluginv1.AnalyticsBatchResponse{}, nil
}

// Report answers the reports of the manifest (analytics_reports): the
// pages seen most, and a summary.
func (h *hello) Report(_ context.Context, req *pluginv1.AnalyticsReportRequest) (*pluginv1.AnalyticsReportResponse, error) {
	h.statsMu.Lock()
	defer h.statsMu.Unlock()
	var rows []map[string]any
	switch req.GetReport() {
	case "most-seen":
		for page, n := range h.statsViews {
			rows = append(rows, map[string]any{"page": page, "views": n})
		}
		sort.Slice(rows, func(i, j int) bool {
			if rows[i]["views"].(int64) != rows[j]["views"].(int64) {
				return rows[i]["views"].(int64) > rows[j]["views"].(int64)
			}
			return rows[i]["page"].(string) < rows[j]["page"].(string)
		})
		if len(rows) > 10 {
			rows = rows[:10]
		}
	case "summary":
		var views int64
		for _, n := range h.statsViews {
			views += n
		}
		rows = []map[string]any{{"views": views, "named": h.statsNamed, "searches": h.statsSearches}}
	default:
		return nil, status.Error(codes.NotFound, "unknown report")
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	return &pluginv1.AnalyticsReportResponse{RowsJson: string(b)}, nil
}

// Write receives entries of the audit log (manifest: audit_sink, with the
// confirmed grant audit.export). It counts them and keeps the last one;
// the wiki sends an entry again only when it was not stored, so each is
// counted once. It answers the id of the last entry of the batch it
// stored. The first entry whose action is
// "example.refuse-audit" is not stored the first time, to show that the
// wiki sends it again.
func (h *hello) Write(_ context.Context, b *pluginv1.AuditBatch) (*pluginv1.AuditBatchResponse, error) {
	var stored int64
	for _, e := range b.GetEntries() {
		if e.GetAction() == "example.refuse-audit" && h.auditRefused.CompareAndSwap(0, e.GetId()) {
			break // this entry and the rest of the batch come again
		}
		h.auditEntries.Add(1)
		h.auditAction.Store(e.GetAction())
		h.auditLast.Store(e.GetId())
		stored = e.GetId()
	}
	return &pluginv1.AuditBatchResponse{StoredUpTo: stored}, nil
}
