//go:build linux

package sdkhost

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/safe"
	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// errRefused marks a start that must not be repeated (the plugin is not
// the one installed, or it broke the handshake): restarting cannot help.
var errRefused = errors.New("refused")

// Plugin is a running (or supervised) plugin.
type Plugin struct {
	spec Spec
	log  *slog.Logger

	mu      sync.Mutex
	status  Status
	client  pluginv1.PluginClient
	macros  pluginv1.MacrosClient              // the plugin's Macros service (serves: Macros)
	types   pluginv1.ElementTypesClient        // the plugin's ElementTypes service (serves: ElementTypes)
	privacy pluginv1.PrivacyClient             // the plugin's Privacy service (serves: Privacy)
	links   pluginv1.LinkPreviewsClient        // the plugin's LinkPreviews service (serves: LinkPreviews)
	props   pluginv1.PropertyTypesClient       // the plugin's PropertyTypes service (serves: PropertyTypes)
	editor  pluginv1.EditorCommandsClient      // the plugin's EditorCommands service (serves: EditorCommands)
	policy  pluginv1.ContentPolicyClient       // the plugin's ContentPolicy service (serves: ContentPolicy)
	channel pluginv1.NotificationChannelClient // the plugin's NotificationChannel service (serves: NotificationChannel)
	fields  pluginv1.FormFieldsClient          // the plugin's FormFields service (serves: FormFields)
	steps   pluginv1.WorkflowStepsClient       // the plugin's WorkflowSteps service (serves: WorkflowSteps)
	conds   pluginv1.WorkflowConditionsClient  // the plugin's WorkflowConditions service (serves: WorkflowConditions)
	trigs   pluginv1.WorkflowTriggersClient    // the plugin's WorkflowTriggers service (serves: WorkflowTriggers)
	tmpls   pluginv1.TemplatesClient           // the plugin's Templates service (serves: Templates)
	scanner pluginv1.UploadScannerClient       // the plugin's UploadScanner service (serves: UploadScanner)
	views   pluginv1.ViewsClient               // the plugin's Views service (serves: Views)
	thumbs  pluginv1.ThumbnailsClient          // the plugin's Thumbnails service (serves: Thumbnails)
	sources pluginv1.SourceResolversClient     // the plugin's SourceResolvers service (serves: SourceResolvers)
	pubs    pluginv1.FileSourcesClient         // the plugin's FileSources service (serves: FileSources)
	imports pluginv1.ImporterClient            // the plugin's Importer service (serves: Importer)
	audit   pluginv1.AuditSinkClient           // the plugin's AuditSink service (serves: AuditSink)
	stats   pluginv1.AnalyticsClient           // the plugin's Analytics service (serves: Analytics)
	export  pluginv1.ExporterClient            // the plugin's Exporter service (serves: Exporter)
	files   pluginv1.FileHandlersClient        // the plugin's FileHandlers service (serves: FileHandlers)
	inmail  pluginv1.InboundMailClient         // the plugin's InboundMail service (serves: InboundMail)
	cal     pluginv1.CalendarProviderClient    // the plugin's CalendarProvider service (serves: CalendarProvider)
	signer  pluginv1.MailSignerClient          // the plugin's MailSigner service (serves: MailSigner)
	crashes []time.Time
	tokens  map[string]caller // call tokens of running requests (http.go)

	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}
}

// Start begins to supervise the plugin: it is started now and again after
// every crash, until Stop or until it is switched off.
func Start(spec Spec, log *slog.Logger) (*Plugin, error) {
	if spec.ID == "" || !filepath.IsAbs(spec.Binary) || !filepath.IsAbs(spec.Dir) || len(spec.ManifestSHA256) != 32 {
		return nil, errors.New("sdkhost: incomplete specification of the plugin")
	}
	if spec.Limits == (Limits{}) {
		spec.Limits = DefaultLimits()
	}
	if spec.Spawner == nil {
		spec.Spawner = LocalSpawner{}
	}
	sandbox, err := spec.Spawner.Sandbox(spec.Sandbox)
	if err != nil {
		return nil, fmt.Errorf("sdkhost: %w", err)
	}
	if log == nil {
		log = slog.Default()
	}
	p := &Plugin{spec: spec, log: log.With("plugin", spec.ID), stop: make(chan struct{}), done: make(chan struct{}),
		status: Status{State: StateStarting, Since: time.Now(), Sandbox: sandbox}}
	safe.Go(log, "plugin supervision", p.supervise)
	return p, nil
}

// Status returns the state of the plugin.
func (p *Plugin) Status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.status
	st.LastLines = slices.Clone(st.LastLines)
	return st
}

// Client returns the client of the plugin's service while it runs (nil
// otherwise). Calls get the limits of the plugin.
func (p *Plugin) Client() pluginv1.PluginClient {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.client
}

// RenderMacro asks the plugin to render one of its macros (manifest:
// serves Macros). The caller sets the deadline and cleans the answer: it
// comes from a confined, untrusted process.
func (p *Plugin) RenderMacro(ctx context.Context, req *pluginv1.RenderMacroRequest) (*pluginv1.RenderMacroResponse, error) {
	p.mu.Lock()
	m := p.macros
	p.mu.Unlock()
	if m == nil {
		return nil, errors.New("the plugin is not running")
	}
	return m.RenderMacro(ctx, req)
}

// ValidateElement asks the plugin to check an element of one of its types
// before it is saved (manifest: element_types with validate).
func (p *Plugin) ValidateElement(ctx context.Context, req *pluginv1.ValidateElementRequest) (*pluginv1.ValidateElementResponse, error) {
	p.mu.Lock()
	c := p.types
	p.mu.Unlock()
	if c == nil {
		return nil, errors.New("the plugin is not running")
	}
	return c.ValidateElement(ctx, req)
}

// RenderElement asks the plugin to render an element of one of its types
// when it is saved (manifest: element_types with render).
func (p *Plugin) RenderElement(ctx context.Context, req *pluginv1.RenderElementRequest) (*pluginv1.RenderElementResponse, error) {
	p.mu.Lock()
	c := p.types
	p.mu.Unlock()
	if c == nil {
		return nil, errors.New("the plugin is not running")
	}
	return c.RenderElement(ctx, req)
}

// Preview asks the plugin for the preview of an address (serves:
// LinkPreviews) for the person of c: the call carries a call token of that
// person, withdrawn when the answer is there, so the plugin's connection
// acts for that person only, and only during this call.
func (p *Plugin) Preview(ctx context.Context, req *pluginv1.PreviewRequest, c Call) (*pluginv1.PreviewResponse, error) {
	p.mu.Lock()
	l := p.links
	p.mu.Unlock()
	if l == nil {
		return nil, errors.New("the plugin is not running")
	}
	tok, withdraw, err := p.newCallToken(c)
	if err != nil {
		return nil, err
	}
	defer withdraw()
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	req.Context = &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal, CallToken: tok, Site: c.Site,
		Language: c.Language, Deadline: timestamppb.New(deadline)}
	return l.Preview(ctx, req)
}

// RunCommand asks the plugin what an editor command inserts (serves:
// EditorCommands), for the person of c: with a call token of that person,
// withdrawn when the answer is there.
func (p *Plugin) RunCommand(ctx context.Context, req *pluginv1.RunCommandRequest, c Call) (*pluginv1.EditorInsert, error) {
	p.mu.Lock()
	e := p.editor
	p.mu.Unlock()
	if e == nil {
		return nil, errors.New("the plugin is not running")
	}
	tok, withdraw, err := p.newCallToken(c)
	if err != nil {
		return nil, err
	}
	defer withdraw()
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	req.Context = &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal, CallToken: tok, Site: c.Site,
		Language: c.Language, Deadline: timestamppb.New(deadline)}
	return e.RunCommand(ctx, req)
}

// TemplateQuestions asks the plugin for the questions of one of its
// templates (serves: Templates), with a call token of the person of c.
func (p *Plugin) TemplateQuestions(ctx context.Context, req *pluginv1.TemplateQuestionsRequest, c Call) (*pluginv1.TemplateQuestionsResponse, error) {
	cc, withdraw, cancel, err := p.templateCall(ctx, c)
	if err != nil {
		return nil, err
	}
	defer withdraw()
	defer cancel()
	req.Context = cc.context
	return cc.client.Questions(cc.ctx, req)
}

// Instantiate asks the plugin what one of its templates makes from the
// answers (serves: Templates), with a call token of the person of c; the
// wiki checks and creates it.
func (p *Plugin) Instantiate(ctx context.Context, req *pluginv1.InstantiateRequest, c Call) (*pluginv1.InstantiateResponse, error) {
	cc, withdraw, cancel, err := p.templateCall(ctx, c)
	if err != nil {
		return nil, err
	}
	defer withdraw()
	defer cancel()
	req.Context = cc.context
	return cc.client.Instantiate(cc.ctx, req)
}

// scanChunk is the size of the parts a file is streamed in.
const scanChunk = 64 << 10

// ScanFile streams a file to the plugin (serves: UploadScanner): first
// its head (name, type, size, who uploads), then its content in parts;
// the answer is the verdict. The deadline of ctx applies.
func (p *Plugin) ScanFile(ctx context.Context, head *pluginv1.FileHead, r io.Reader) (*pluginv1.ScanResponse, error) {
	p.mu.Lock()
	sc := p.scanner
	p.mu.Unlock()
	if sc == nil {
		return nil, errors.New("the plugin is not running")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := sc.Scan(ctx)
	if err != nil {
		return nil, err
	}
	if err := sendFile(stream, head, r); err != nil {
		return nil, err
	}
	return stream.CloseAndRecv()
}

// Thumbnail streams a file to the plugin (serves: Thumbnails) like
// ScanFile; the answer is a preview picture and text for the search.
// The deadline of ctx applies.
func (p *Plugin) Thumbnail(ctx context.Context, head *pluginv1.FileHead, r io.Reader) (*pluginv1.ThumbnailResponse, error) {
	p.mu.Lock()
	tc := p.thumbs
	p.mu.Unlock()
	if tc == nil {
		return nil, errors.New("the plugin is not running")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := tc.Thumbnail(ctx)
	if err != nil {
		return nil, err
	}
	if err := sendFile(stream, head, r); err != nil {
		return nil, err
	}
	return stream.CloseAndRecv()
}

// sendFile sends the head of a file and then its content in parts of
// scanChunk bytes.
func sendFile(stream interface {
	Send(*pluginv1.FileStreamPart) error
}, head *pluginv1.FileHead, r io.Reader) error {
	if err := stream.Send(&pluginv1.FileStreamPart{Part: &pluginv1.FileStreamPart_Head{Head: head}}); err != nil {
		return err
	}
	buf := make([]byte, scanChunk)
	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			if err := stream.Send(&pluginv1.FileStreamPart{Part: &pluginv1.FileStreamPart_Chunk{Chunk: &pluginv1.Chunk{Data: chunk}}}); err != nil {
				return err
			}
		}
		if errors.Is(rerr, io.EOF) {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

// ResolveSource asks the plugin for one page of a source of one of its
// source kinds (serves: SourceResolvers), for the reader of c: with a call
// token of that person, withdrawn when the answer is there; without a
// person in c (the connection of the wiki) with none. The deadline
// of ctx applies, at most the call timeout of the plugin.
func (p *Plugin) ResolveSource(ctx context.Context, req *pluginv1.SourceResolveRequest, c Call) (*pluginv1.SourceResolveResponse, error) {
	p.mu.Lock()
	sc := p.sources
	p.mu.Unlock()
	if sc == nil {
		return nil, errors.New("the plugin is not running")
	}
	// with no person (a list read through the connection of the wiki) no
	// call token: the plugin acts with its own account
	tok := ""
	if c.Principal != nil {
		t, withdraw, err := p.newCallToken(c)
		if err != nil {
			return nil, err
		}
		defer withdraw()
		tok = t
	}
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	req.Context = &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal, CallToken: tok, Site: c.Site,
		Language: c.Language, Deadline: timestamppb.New(deadline)}
	return sc.Resolve(ctx, req)
}

// VisibleFiles asks the plugin which of its published files (paths) the
// reader of c may see in the media library (serves: FileSources), with a
// call token of that person, withdrawn when the answer is there. The
// deadline of ctx applies, at most the call timeout of the plugin.
func (p *Plugin) VisibleFiles(ctx context.Context, paths []string, c Call) (*pluginv1.FileSourcesVisibleResponse, error) {
	p.mu.Lock()
	fc := p.pubs
	p.mu.Unlock()
	if fc == nil {
		return nil, errors.New("the plugin is not running")
	}
	if c.Principal == nil {
		return nil, errors.New("published files are shown to people only")
	}
	tok, withdraw, err := p.newCallToken(c)
	if err != nil {
		return nil, err
	}
	defer withdraw()
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	return fc.Visible(ctx, &pluginv1.FileSourcesVisibleRequest{Paths: paths, Context: &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal,
		CallToken: tok, Site: c.Site, Language: c.Language, Deadline: timestamppb.New(deadline)}})
}

// DescribeImport asks the plugin for the form and the coverage of one of
// its importers (serves: Importer), for the person of c with a call token
// of that person. The deadline of ctx applies, at most the call timeout.
func (p *Plugin) DescribeImport(ctx context.Context, importer string, c Call) (*pluginv1.ImportDescribeResponse, error) {
	p.mu.Lock()
	ic := p.imports
	p.mu.Unlock()
	if ic == nil {
		return nil, errors.New("the plugin is not running")
	}
	if c.Principal == nil {
		return nil, errors.New("an import acts for a person")
	}
	tok, withdraw, err := p.newCallToken(c)
	if err != nil {
		return nil, err
	}
	defer withdraw()
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	return ic.Describe(ctx, &pluginv1.ImportDescribeRequest{Importer: importer, Context: &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal,
		CallToken: tok, Site: c.Site, Language: c.Language, Deadline: timestamppb.New(deadline)}})
}

// Import asks the plugin to deliver an import file (serves: Importer) for
// the person of c and hands every part to recv. The deadline of ctx
// applies (a delivery may take long), and the call token of the person
// lasts until it.
func (p *Plugin) Import(ctx context.Context, req *pluginv1.ImportRequest, c Call, recv func(*pluginv1.ImportItem) error) error {
	p.mu.Lock()
	ic := p.imports
	p.mu.Unlock()
	if ic == nil {
		return errors.New("the plugin is not running")
	}
	if c.Principal == nil {
		return errors.New("an import acts for a person")
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("an import needs a deadline")
	}
	tok, withdraw, err := p.newCallTokenUntil(c, deadline)
	if err != nil {
		return err
	}
	defer withdraw()
	req.Context = &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal, CallToken: tok, Site: c.Site,
		Language: c.Language, Deadline: timestamppb.New(deadline)}
	stream, err := ic.Import(ctx, req)
	if err != nil {
		return err
	}
	for {
		item, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := recv(item); err != nil {
			return err
		}
	}
}

// DescribeView asks the plugin for the tree of building blocks of one of
// its views (serves: Views), for the person of c with a call token of
// that person, or with no token for its own account (c without a person).
// The deadline of ctx applies, at most the call timeout of the plugin.
func (p *Plugin) DescribeView(ctx context.Context, req *pluginv1.DescribeViewRequest, c Call) (*pluginv1.DescribeViewResponse, error) {
	p.mu.Lock()
	vc := p.views
	p.mu.Unlock()
	if vc == nil {
		return nil, errors.New("the plugin is not running")
	}
	tok := ""
	if c.Principal != nil {
		t, withdraw, err := p.newCallToken(c)
		if err != nil {
			return nil, err
		}
		defer withdraw()
		tok = t
	}
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	req.Context = &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal, CallToken: tok, Site: c.Site,
		Language: c.Language, Deadline: timestamppb.New(deadline)}
	return vc.DescribeView(ctx, req)
}

// ViewFile asks the plugin for its view of a file (serves: FileHandlers)
// for the person of c, who must be one: the plugin reads the file with
// that person's call token (Media), never with its own rights.
func (p *Plugin) ViewFile(ctx context.Context, req *pluginv1.ViewFileRequest, c Call) (*pluginv1.ViewFileResponse, error) {
	p.mu.Lock()
	fc := p.files
	p.mu.Unlock()
	if fc == nil {
		return nil, errors.New("the plugin is not running")
	}
	if c.Principal == nil {
		return nil, errors.New("a view of a file acts for a person")
	}
	tok, withdraw, err := p.newCallToken(c)
	if err != nil {
		return nil, err
	}
	defer withdraw()
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	req.Context = &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal, CallToken: tok, Site: c.Site,
		Language: c.Language, Deadline: timestamppb.New(deadline)}
	return fc.View(ctx, req)
}

// Export asks the plugin to export for the person of c (serves:
// Exporter) and hands every part of the answer to recv. The call token
// of the person lasts until the deadline of ctx (an export can take
// longer than a call), at most until the end of the export.
func (p *Plugin) Export(ctx context.Context, req *pluginv1.ExportRequest, c Call, recv func(*pluginv1.ExportPart) error) error {
	p.mu.Lock()
	ex := p.export
	p.mu.Unlock()
	if ex == nil {
		return errors.New("the plugin is not running")
	}
	if c.Principal == nil {
		return errors.New("an export acts for a person")
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("an export needs a deadline")
	}
	tok, withdraw, err := p.newCallTokenUntil(c, deadline)
	if err != nil {
		return err
	}
	defer withdraw()
	req.Context = &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal, CallToken: tok, Site: c.Site,
		Language: c.Language, Deadline: timestamppb.New(deadline)}
	stream, err := ex.Export(ctx, req)
	if err != nil {
		return err
	}
	for {
		part, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := recv(part); err != nil {
			return err
		}
	}
}

// RecordAnalytics hands a batch of hits to the plugin (serves:
// Analytics). It acts for no one: no principal, no call token. The
// deadline of ctx applies, at most the call timeout of the plugin.
func (p *Plugin) RecordAnalytics(ctx context.Context, batch *pluginv1.AnalyticsBatch) error {
	p.mu.Lock()
	a := p.stats
	p.mu.Unlock()
	if a == nil {
		return errors.New("the plugin is not running")
	}
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	_, err := a.Record(ctx, batch)
	return err
}

// SignMail asks the plugin (serves: MailSigner) for a detached signature
// over the MIME entity of an outgoing message. The deadline of ctx applies;
// the host checks the answer (internal/app/sdkmailsigner.go).
func (p *Plugin) SignMail(ctx context.Context, req *pluginv1.SignMailRequest) (*pluginv1.SignMailResponse, error) {
	p.mu.Lock()
	sc := p.signer
	p.mu.Unlock()
	if sc == nil {
		return nil, errors.New("the plugin is not running")
	}
	return sc.SignMail(ctx, req)
}

// ReceiveMail hands an e-mail to one of the plugin's addresses to it
// (serves: InboundMail). Without c it acts for no one: the plugin acts
// with its own rights. With c (the checked sender, who lets the plugin act
// for them) the request carries a call token of that person, withdrawn
// after the call. The deadline of ctx applies, at most the call timeout of
// the plugin.
func (p *Plugin) ReceiveMail(ctx context.Context, req *pluginv1.ReceiveMailRequest, c *Call) (*pluginv1.ReceiveMailResponse, error) {
	p.mu.Lock()
	mc := p.inmail
	p.mu.Unlock()
	if mc == nil {
		return nil, errors.New("the plugin is not running")
	}
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	req.Context = nil
	if c != nil {
		if c.Principal == nil {
			return nil, errors.New("acting for a sender needs the person")
		}
		tok, withdraw, err := p.newCallToken(*c)
		if err != nil {
			return nil, err
		}
		defer withdraw()
		deadline, _ := ctx.Deadline()
		req.Context = &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal, CallToken: tok, Site: c.Site,
			Language: c.Language, Deadline: timestamppb.New(deadline)}
	}
	return mc.Receive(ctx, req)
}

// PutEvent writes an event into the calendar of the person of c (serves:
// CalendarProvider), with that person's call token: the plugin writes
// with the person's own account at the service (a connection). The
// deadline of ctx applies, at most the call timeout of the plugin.
func (p *Plugin) PutEvent(ctx context.Context, req *pluginv1.PutEventRequest, c Call) (*pluginv1.PutEventResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	cl, cc, release, err := p.calendarCall(ctx, c)
	if err != nil {
		return nil, err
	}
	defer release()
	req.Context = cc
	return cl.PutEvent(ctx, req)
}

// FreeBusy asks the calendar of the person of c (serves:
// CalendarProvider) when that person is busy in a span of time, as PutEvent:
// with the call token of the person. The answer carries only spans of time.
func (p *Plugin) FreeBusy(ctx context.Context, req *pluginv1.FreeBusyRequest, c Call) (*pluginv1.FreeBusyResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	cl, cc, release, err := p.calendarCall(ctx, c)
	if err != nil {
		return nil, err
	}
	defer release()
	req.Context = cc
	return cl.FreeBusy(ctx, req)
}

// DeleteEvent removes an event from the calendar of the person of c
// (serves: CalendarProvider), as PutEvent.
func (p *Plugin) DeleteEvent(ctx context.Context, req *pluginv1.DeleteEventRequest, c Call) error {
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	cl, cc, release, err := p.calendarCall(ctx, c)
	if err != nil {
		return err
	}
	defer release()
	req.Context = cc
	_, err = cl.DeleteEvent(ctx, req)
	return err
}

// calendarCall is the client and the call context of a person for the
// calendar; release withdraws the token. A call to a calendar always acts
// for a person.
func (p *Plugin) calendarCall(ctx context.Context, c Call) (pluginv1.CalendarProviderClient, *pluginv1.CallContext, func(), error) {
	p.mu.Lock()
	cl := p.cal
	p.mu.Unlock()
	if cl == nil {
		return nil, nil, nil, errors.New("the plugin is not running")
	}
	if c.Principal == nil {
		return nil, nil, nil, errors.New("a calendar is written for a person")
	}
	tok, withdraw, err := p.newCallToken(c)
	if err != nil {
		return nil, nil, nil, err
	}
	deadline, _ := ctx.Deadline()
	return cl, &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal, CallToken: tok, Site: c.Site,
		Language: c.Language, Deadline: timestamppb.New(deadline)}, withdraw, nil
}

// AnalyticsReport asks the plugin for a report (serves: Analytics), for
// the administration; no person's call token (the report is about the
// wiki, not what one person may see). The deadline of ctx applies, at
// most the call timeout of the plugin.
func (p *Plugin) AnalyticsReport(ctx context.Context, req *pluginv1.AnalyticsReportRequest) (*pluginv1.AnalyticsReportResponse, error) {
	p.mu.Lock()
	a := p.stats
	p.mu.Unlock()
	if a == nil {
		return nil, errors.New("the plugin is not running")
	}
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	return a.Report(ctx, req)
}

// WriteAudit hands a batch of the audit log to the plugin (serves:
// AuditSink). It acts for no one: no principal, no call token. The
// deadline of ctx applies, at most the call timeout of the plugin.
func (p *Plugin) WriteAudit(ctx context.Context, batch *pluginv1.AuditBatch) (*pluginv1.AuditBatchResponse, error) {
	p.mu.Lock()
	a := p.audit
	p.mu.Unlock()
	if a == nil {
		return nil, errors.New("the plugin is not running")
	}
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	return a.Write(ctx, batch)
}

// templateCallParts are what a call of the Templates service needs: the
// client, the context with the deadline and the call context with the
// call token of the person.
type templateCallParts struct {
	client  pluginv1.TemplatesClient
	ctx     context.Context
	context *pluginv1.CallContext
}

// templateCall prepares a call of the Templates service; withdraw takes
// the call token back and cancel ends the deadline (both after the call).
func (p *Plugin) templateCall(ctx context.Context, c Call) (templateCallParts, func(), context.CancelFunc, error) {
	p.mu.Lock()
	t := p.tmpls
	p.mu.Unlock()
	if t == nil {
		return templateCallParts{}, nil, nil, errors.New("the plugin is not running")
	}
	tok, withdraw, err := p.newCallToken(c)
	if err != nil {
		return templateCallParts{}, nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	deadline, _ := ctx.Deadline()
	cc := &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal, CallToken: tok, Site: c.Site,
		Language: c.Language, Deadline: timestamppb.New(deadline)}
	return templateCallParts{client: t, ctx: ctx, context: cc}, withdraw, cancel, nil
}

// CheckContent asks one of the plugin's content policies about a change
// (serves: ContentPolicy). Without person the plugin sees only the site,
// the language and the request of c, never who writes (the rule); with
// person (a policy that needs the person, confirmed by the
// administration) it gets the principal and a call token of that person,
// withdrawn when the answer is there.
func (p *Plugin) CheckContent(ctx context.Context, req *pluginv1.CheckContentRequest, c Call, person bool) (*pluginv1.CheckContentResponse, error) {
	p.mu.Lock()
	pc := p.policy
	p.mu.Unlock()
	if pc == nil {
		return nil, errors.New("the plugin is not running")
	}
	deadline, _ := ctx.Deadline()
	req.Context = &pluginv1.CallContext{RequestId: c.RequestID, Site: c.Site, Language: c.Language, Deadline: timestamppb.New(deadline)}
	if !person {
		return pc.CheckContent(ctx, req)
	}
	tok, withdraw, err := p.newCallToken(c)
	if err != nil {
		return nil, err
	}
	defer withdraw()
	req.Context.Principal, req.Context.CallToken = c.Principal, tok
	return pc.CheckContent(ctx, req)
}

// Deliver asks the plugin to deliver a notification through one of its
// channels (serves: NotificationChannel), with a call token of the person
// who gets it (so it can use their connection), withdrawn when the answer
// is there.
func (p *Plugin) Deliver(ctx context.Context, req *pluginv1.DeliverRequest, c Call) (*pluginv1.DeliverResponse, error) {
	p.mu.Lock()
	ch := p.channel
	p.mu.Unlock()
	if ch == nil {
		return nil, errors.New("the plugin is not running")
	}
	tok, withdraw, err := p.newCallToken(c)
	if err != nil {
		return nil, err
	}
	defer withdraw()
	deadline, _ := ctx.Deadline()
	req.Context = &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal, CallToken: tok, Site: c.Site,
		Language: c.Language, Deadline: timestamppb.New(deadline)}
	return ch.Deliver(ctx, req)
}

// ValidateField asks the plugin to check and normalise a value of one of
// its form field types (serves: FormFields), without a person.
func (p *Plugin) ValidateField(ctx context.Context, req *pluginv1.ValidateFieldRequest) (*pluginv1.ValidateFieldResponse, error) {
	p.mu.Lock()
	c := p.fields
	p.mu.Unlock()
	if c == nil {
		return nil, errors.New("the plugin is not running")
	}
	return c.ValidateField(ctx, req)
}

// workflowContext is the context of a call for the person a workflow step
// acts for, with a call token withdrawn when the answer is there.
func (p *Plugin) workflowContext(ctx context.Context, c Call) (*pluginv1.CallContext, func(), error) {
	tok, withdraw, err := p.newCallToken(c)
	if err != nil {
		return nil, nil, err
	}
	deadline, _ := ctx.Deadline()
	return &pluginv1.CallContext{RequestId: c.RequestID, Principal: c.Principal, CallToken: tok, Site: c.Site,
		Language: c.Language, Deadline: timestamppb.New(deadline)}, withdraw, nil
}

// RunStep asks the plugin to carry out a workflow step (serves:
// WorkflowSteps) for the person of c.
func (p *Plugin) RunStep(ctx context.Context, req *pluginv1.RunStepRequest, c Call) (*pluginv1.RunStepResponse, error) {
	p.mu.Lock()
	ws := p.steps
	p.mu.Unlock()
	if ws == nil {
		return nil, errors.New("the plugin is not running")
	}
	cc, withdraw, err := p.workflowContext(ctx, c)
	if err != nil {
		return nil, err
	}
	defer withdraw()
	if req.Workflow == nil {
		req.Workflow = &pluginv1.WorkflowContext{}
	}
	req.Workflow.Context = cc
	return ws.RunStep(ctx, req)
}

// Evaluate asks the plugin about a workflow condition (serves:
// WorkflowConditions) for the person of c.
func (p *Plugin) Evaluate(ctx context.Context, req *pluginv1.EvaluateRequest, c Call) (*pluginv1.EvaluateResponse, error) {
	p.mu.Lock()
	wc := p.conds
	p.mu.Unlock()
	if wc == nil {
		return nil, errors.New("the plugin is not running")
	}
	cc, withdraw, err := p.workflowContext(ctx, c)
	if err != nil {
		return nil, err
	}
	defer withdraw()
	if req.Workflow == nil {
		req.Workflow = &pluginv1.WorkflowContext{}
	}
	req.Workflow.Context = cc
	return wc.Evaluate(ctx, req)
}

// Poll asks the plugin for new matches of one of its workflow triggers
// (serves: WorkflowTriggers). There is no person: the case a match starts
// has the rights of the workflow's definer, checked by the wiki.
func (p *Plugin) Poll(ctx context.Context, req *pluginv1.PollRequest) (*pluginv1.PollResponse, error) {
	p.mu.Lock()
	wt := p.trigs
	p.mu.Unlock()
	if wt == nil {
		return nil, errors.New("the plugin is not running")
	}
	return wt.Poll(ctx, req)
}

// ValidateValue asks the plugin to check and normalise a value of one of
// its property types (serves: PropertyTypes), without a person.
func (p *Plugin) ValidateValue(ctx context.Context, req *pluginv1.ValidateValueRequest) (*pluginv1.ValidateValueResponse, error) {
	p.mu.Lock()
	c := p.props
	p.mu.Unlock()
	if c == nil {
		return nil, errors.New("the plugin is not running")
	}
	return c.ValidateValue(ctx, req)
}

// FormatValue asks the plugin for the text and the sort key of a value of
// one of its property types, without a person.
func (p *Plugin) FormatValue(ctx context.Context, req *pluginv1.FormatValueRequest) (*pluginv1.FormatValueResponse, error) {
	p.mu.Lock()
	c := p.props
	p.mu.Unlock()
	if c == nil {
		return nil, errors.New("the plugin is not running")
	}
	return c.FormatValue(ctx, req)
}

// ExportPersonalData asks the plugin for its part of a copy of a person's
// data (serves: Privacy), as a stream of files. The caller sets the
// deadline and checks every file.
func (p *Plugin) ExportPersonalData(ctx context.Context, req *pluginv1.PersonalDataRequest) (pluginv1.Privacy_ExportPersonalDataClient, error) {
	p.mu.Lock()
	c := p.privacy
	p.mu.Unlock()
	if c == nil {
		return nil, errors.New("the plugin is not running")
	}
	return c.ExportPersonalData(ctx, req)
}

// ErasePersonalData asks the plugin to erase what it keeps about a person
// (serves: Privacy). The caller sets the deadline and asks again until the
// plugin confirms (the call must bear repeating).
func (p *Plugin) ErasePersonalData(ctx context.Context, req *pluginv1.ErasePersonalDataRequest) (*pluginv1.ErasePersonalDataResponse, error) {
	p.mu.Lock()
	c := p.privacy
	p.mu.Unlock()
	if c == nil {
		return nil, errors.New("the plugin is not running")
	}
	return c.ErasePersonalData(ctx, req)
}

// RunJob asks the plugin to run one of its jobs (manifest: jobs). The
// caller sets the deadline.
func (p *Plugin) RunJob(ctx context.Context, req *pluginv1.RunJobRequest) (*pluginv1.RunJobResponse, error) {
	c := p.Client()
	if c == nil {
		return nil, errors.New("the plugin is not running")
	}
	return c.RunJob(ctx, req)
}

// Stop ends the plugin (Stop with a deadline, then the end of the process)
// and the supervision.
func (p *Plugin) Stop() {
	p.stopOnce.Do(func() { close(p.stop) })
	<-p.done
}

func (p *Plugin) set(f func(*Status)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(&p.status)
}

func (p *Plugin) stopping() bool {
	select {
	case <-p.stop:
		return true
	default:
		return false
	}
}

// supervise runs the plugin again and again with growing waits.
func (p *Plugin) supervise() {
	defer close(p.done)
	backoff := p.spec.Limits.BackoffMin
	for {
		started := time.Now()
		// a panic in a run counts as a crash of the plugin
		err := safe.Do(p.log, "plugin run "+p.spec.ID, p.runOnce)
		if p.stopping() {
			p.set(func(s *Status) { s.State, s.Since, s.PID = StateStopped, time.Now(), 0 })
			return
		}
		reason := "the process ended"
		if err != nil {
			reason = err.Error()
		}
		if errors.Is(err, errRefused) {
			p.log.Error("plugin refused", "reason", reason)
			p.set(func(s *Status) { s.State, s.Reason, s.Since, s.PID = StateDisabled, reason, time.Now(), 0 })
			return
		}
		now := time.Now()
		p.mu.Lock()
		p.crashes = append(p.crashes, now)
		recent := p.crashes[:0]
		for _, c := range p.crashes {
			if now.Sub(c) <= p.spec.Limits.CrashWindow {
				recent = append(recent, c)
			}
		}
		p.crashes = recent
		p.status.Crashes++
		tooMany := len(recent) >= p.spec.Limits.MaxCrashes
		p.mu.Unlock()
		if tooMany {
			reason = fmt.Sprintf("switched off after %d crashes within %s; last: %s", len(recent), p.spec.Limits.CrashWindow, reason)
			p.log.Error("plugin switched off", "reason", reason)
			p.set(func(s *Status) { s.State, s.Reason, s.Since, s.PID = StateDisabled, reason, time.Now(), 0 })
			return
		}
		// a run that lasted long starts the waits again
		if time.Since(started) > p.spec.Limits.BackoffMax {
			backoff = p.spec.Limits.BackoffMin
		}
		p.log.Warn("plugin crashed, restart", "reason", reason, "wait", backoff)
		p.set(func(s *Status) { s.State, s.Reason, s.Since, s.PID = StateRestarting, reason, time.Now(), 0 })
		select {
		case <-p.stop:
			p.set(func(s *Status) { s.State, s.Since = StateStopped, time.Now() })
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, p.spec.Limits.BackoffMax)
	}
}

// helloResult is what the handshake gives the run.
type helloResult struct {
	session string
	sdk     string
}

// UserSpawner is a spawner that may start plugins as users of their own
// (the runner with --uid-range).
type UserSpawner interface {
	// PluginUser is the user plugin id will run as; nil: the spawner's.
	PluginUser(id string) (*ProcessUser, error)
}

// pluginUser asks the spawner for the plugin's own user, if it has one.
func (p *Plugin) pluginUser() (*ProcessUser, error) {
	us, ok := p.spec.Spawner.(UserSpawner)
	if !ok {
		return nil, nil
	}
	u, err := us.PluginUser(p.spec.ID)
	if err != nil {
		return nil, err // out of reach for a moment: try again
	}
	return u, nil
}

// openRunToUser opens every socket of the wiki in the run's directory,
// then the directory, to the plugin's user.
func openRunToUser(runDir string, u *ProcessUser) error {
	entries, err := os.ReadDir(runDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Type()&os.ModeSocket != 0 {
			if err := openToUser(filepath.Join(runDir, e.Name()), u, false); err != nil {
				return err
			}
		}
	}
	return openToUser(runDir, u, false)
}

// runOnce starts the process, does the handshake, starts the plugin and
// watches it until it ends or must be stopped.
func (p *Plugin) runOnce() error {
	lim := p.spec.Limits
	dirMode, sockMode := os.FileMode(0o700), os.FileMode(0o600)
	if p.spec.Group {
		// setgid: what is made inside keeps the group of the wiki and the runner
		dirMode, sockMode = 0o770|os.ModeSetgid, 0o660
	}
	// a plugin with a user of its own (a runner with --uid-range) gets
	// exactly its directory and its sockets, through access control lists
	// (acl.go), and no shared group
	user, err := p.pluginUser()
	if err != nil {
		return err
	}
	if user != nil {
		dirMode, sockMode = 0o700, 0o600
	}
	if err := checkSocketRoom(p.spec.Dir); err != nil {
		return fmt.Errorf("%w: %v", errRefused, err)
	}
	if err := os.MkdirAll(p.spec.Dir, 0o700); err != nil {
		return fmt.Errorf("%w: directory: %v", errRefused, err)
	}
	if err := os.Chmod(p.spec.Dir, dirMode); err != nil { // #nosec G302 -- a directory, only for the plugin (and the runner's group)
		return fmt.Errorf("%w: directory: %v", errRefused, err)
	}
	if user != nil {
		if err := openToUser(p.spec.Dir, user, true); err != nil {
			return fmt.Errorf("%w: directory: %v", errRefused, err)
		}
	}
	// the sockets of this run lie in a directory of their own: another
	// process of the wiki (a second node on shared storage, a command of
	// the CLI) may run the same plugin with the same data at the same time
	runDir, err := os.MkdirTemp(p.spec.Dir, "run-")
	if err != nil {
		return fmt.Errorf("%w: directory: %v", errRefused, err)
	}
	defer os.RemoveAll(runDir)
	// The run's directory stays private to the wiki's user (0700 from
	// MkdirTemp) until every socket of the wiki in it has its mode; only
	// then is it opened for the plugin (below, before the process starts).
	// So no socket is ever reachable with the mode it got at bind time, and
	// the process-wide umask is never touched: changing it would also
	// change the mode of files other goroutines create at that moment.
	hostSock, plugSock := filepath.Join(runDir, "host.sock"), filepath.Join(runDir, "plugin.sock")
	netSock := filepath.Join(runDir, "net.sock")
	secretRaw := make([]byte, 32)
	if _, err := rand.Read(secretRaw); err != nil {
		return err
	}
	secret := hex.EncodeToString(secretRaw)
	// the proxy of this run, with a token of its own
	if _, err := rand.Read(secretRaw); err != nil {
		return err
	}
	netToken := hex.EncodeToString(secretRaw)
	proxy, err := startNetProxy(netSock, sockMode, p.spec.ID, netToken, p.spec.Net, p.log, p.credential)
	if err != nil {
		return fmt.Errorf("%w: proxy socket: %v", errRefused, err)
	}
	defer proxy.close()

	// the host's socket, before the process can call it
	raw, err := net.Listen("unix", hostSock)
	if err != nil {
		return fmt.Errorf("%w: host socket: %v", errRefused, err)
	}
	if err := os.Chmod(hostSock, sockMode); err != nil {
		_ = raw.Close()
		return fmt.Errorf("%w: host socket: %v", errRefused, err)
	}
	lis := &peerListener{Listener: raw}
	defer lis.Close()
	sess := &sessionBox{}

	// the plugin's own database: ready before the process starts, served
	// on a socket of the run that only the process may use
	var dbLis *peerListener
	var dbURL string
	if p.spec.Database != nil {
		if err := p.prepareDatabase(); err != nil {
			return err
		}
		if dbLis, dbURL, err = p.databaseSocket(runDir, sockMode); err != nil {
			return err
		}
		defer dbLis.Close()
	}

	// every socket has its mode: open the run's directory for the plugin
	if err := os.Chmod(runDir, dirMode); err != nil { // #nosec G302 -- the run's sockets, for the plugin (and the runner's group)
		return fmt.Errorf("%w: directory: %v", errRefused, err)
	}
	if user != nil {
		// the sockets first, the directory last: until then it stays closed
		if err := openRunToUser(runDir, user); err != nil {
			return fmt.Errorf("%w: %v", errRefused, err)
		}
	}

	// the process, in its sandbox
	proc, err := p.spec.Spawner.Spawn(SpawnSpec{ID: p.spec.ID, Binary: p.spec.Binary, Dir: p.spec.Dir, Sandbox: p.spec.Sandbox, Limits: lim})
	switch {
	case errors.Is(err, ErrSpawnRefused):
		return fmt.Errorf("%w: %v", errRefused, err)
	case err != nil:
		return err // out of reach for a moment: try again
	}
	peer := proc.Peer()
	lis.peer.Store(&peer)
	if dbLis != nil {
		dbLis.peer.Store(&peer)
	}
	pid := peer.PID
	stdin, exited, kill := proc.Stdin(), proc.Exited(), proc.Kill
	uid := max(peer.UID, 0)
	p.set(func(s *Status) {
		s.State, s.Since, s.PID, s.Message, s.UID, s.OwnUser = StateStarting, time.Now(), pid, "", uid, user != nil
	})
	defer func() { p.set(func(s *Status) { s.LastLines = proc.LastLines() }) }()

	hello := make(chan helloResult, 1)
	refuse := make(chan error, 1)
	srv := grpc.NewServer(grpc.MaxRecvMsgSize(lim.MaxMessage), grpc.MaxSendMsgSize(lim.MaxMessage),
		grpc.ChainUnaryInterceptor(recoverUnary(p.log), p.hostAuth(sess)), grpc.ChainStreamInterceptor(recoverStream(p.log), hostStreamAuth(sess)))
	pluginv1.RegisterHostServer(srv, &hostService{p: p, secret: secret, hello: hello, refuse: refuse, session: sess,
		netSocket: netSock, netToken: netToken, databaseURL: dbURL})
	pluginv1.RegisterEventsServer(srv, &eventService{pluginID: p.spec.ID, store: p.spec.Events})
	pluginv1.RegisterPeopleServer(srv, &peopleService{p: p})
	pluginv1.RegisterContentServer(srv, &contentService{p: p})
	pluginv1.RegisterMediaServer(srv, &mediaService{p: p})
	pluginv1.RegisterMandatesServer(srv, &mandatesService{p: p})
	pluginv1.RegisterFilesServer(srv, &filesService{p: p})
	pluginv1.RegisterConnectionsServer(srv, &connectionsService{p: p})
	// gRPC runs each call in a goroutine of its own and does not recover
	// panics: recoverUnary and recoverStream do
	safe.Go(p.log, "plugin calls", func() { _ = srv.Serve(lis) })
	defer srv.Stop()

	// with a user of its own, the plugin's socket is for its group too:
	// that mode sets the mask of the run's list, which names the wiki
	start, _ := json.Marshal(plugin.StartMessage{Version: 1, StartSecret: secret, HostSocket: hostSock, PluginSocket: plugSock,
		SocketGroup: p.spec.Group || user != nil})
	if _, err := stdin.Write(append(start, '\n')); err != nil {
		kill()
		return fmt.Errorf("start message: %w", err)
	}
	defer stdin.Close()

	// the handshake
	var h helloResult
	timer := time.NewTimer(lim.StartTimeout)
	defer timer.Stop()
	select {
	case h = <-hello:
	case err := <-refuse:
		kill()
		return err
	case err := <-exited:
		return fmt.Errorf("the process ended before the handshake: %v", err)
	case <-timer.C:
		kill()
		return errors.New("no handshake in time")
	case <-p.stop:
		kill()
		return nil
	}

	// the plugin's socket: only the process we started may be at the other end
	conn, err := p.dial(plugSock, peer, h.session)
	if err != nil {
		kill()
		return err
	}
	defer conn.Close()
	client := pluginv1.NewPluginClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), lim.StartTimeout)
	_, err = client.Start(ctx, &pluginv1.StartRequest{SettingsJson: "{}", HostVersion: p.spec.HostVersion})
	cancel()
	if err != nil {
		kill()
		return fmt.Errorf("Start: %w", err)
	}
	p.mu.Lock()
	p.client = client
	p.macros = pluginv1.NewMacrosClient(conn)
	p.types = pluginv1.NewElementTypesClient(conn)
	p.privacy = pluginv1.NewPrivacyClient(conn)
	p.links = pluginv1.NewLinkPreviewsClient(conn)
	p.props = pluginv1.NewPropertyTypesClient(conn)
	p.editor = pluginv1.NewEditorCommandsClient(conn)
	p.policy = pluginv1.NewContentPolicyClient(conn)
	p.channel = pluginv1.NewNotificationChannelClient(conn)
	p.fields = pluginv1.NewFormFieldsClient(conn)
	p.steps = pluginv1.NewWorkflowStepsClient(conn)
	p.conds = pluginv1.NewWorkflowConditionsClient(conn)
	p.trigs = pluginv1.NewWorkflowTriggersClient(conn)
	p.tmpls = pluginv1.NewTemplatesClient(conn)
	p.scanner = pluginv1.NewUploadScannerClient(conn)
	p.views = pluginv1.NewViewsClient(conn)
	p.thumbs = pluginv1.NewThumbnailsClient(conn)
	p.sources = pluginv1.NewSourceResolversClient(conn)
	p.pubs = pluginv1.NewFileSourcesClient(conn)
	p.imports = pluginv1.NewImporterClient(conn)
	p.audit = pluginv1.NewAuditSinkClient(conn)
	p.stats = pluginv1.NewAnalyticsClient(conn)
	p.export = pluginv1.NewExporterClient(conn)
	p.files = pluginv1.NewFileHandlersClient(conn)
	p.inmail = pluginv1.NewInboundMailClient(conn)
	p.cal = pluginv1.NewCalendarProviderClient(conn)
	p.signer = pluginv1.NewMailSignerClient(conn)
	p.status.State, p.status.Since, p.status.SDK, p.status.Reason = StateRunning, time.Now(), h.sdk, ""
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.client, p.macros, p.types, p.privacy, p.links, p.props, p.editor, p.policy, p.channel, p.fields, p.steps, p.conds, p.trigs, p.tmpls, p.scanner, p.thumbs, p.sources, p.audit, p.views, p.stats, p.export = nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil
		p.files, p.inmail, p.cal, p.signer, p.pubs, p.imports = nil, nil, nil, nil, nil, nil
		p.mu.Unlock()
	}()
	p.log.Info("plugin running", "pid", pid, "sdk", h.sdk)

	// signs of life until the end
	ticker := time.NewTicker(lim.PingInterval)
	defer ticker.Stop()
	missed := 0
	for {
		select {
		case err := <-exited:
			return fmt.Errorf("the process ended: %v", err)
		case <-p.stop:
			ctx, cancel := context.WithTimeout(context.Background(), lim.StopGrace)
			_, _ = client.Stop(ctx, &pluginv1.StopRequest{})
			cancel()
			_ = stdin.Close() // the plugin ends when its standard input closes
			select {
			case <-exited:
			case <-time.After(lim.StopGrace):
				kill()
			}
			return nil
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), lim.PingTimeout)
			res, err := client.Ping(ctx, &pluginv1.PingRequest{})
			cancel()
			if err != nil {
				missed++
				if missed >= lim.PingFailures {
					kill()
					return fmt.Errorf("no sign of life %d times in a row: %v", missed, err)
				}
				continue
			}
			missed = 0
			p.set(func(s *Status) {
				s.Message = res.GetMessage()
				if res.GetState() == pluginv1.PingResponse_STATE_DEGRADED {
					s.State = StateDegraded
				} else {
					s.State = StateRunning
				}
			})
		}
	}
}

// dial connects to the plugin's socket and checks that the process at the
// other end is the plugin's process (peer); every call carries the session and the limits.
func (p *Plugin) dial(sock string, peer Peer, session string) (*grpc.ClientConn, error) {
	lim := p.spec.Limits
	sem := make(chan struct{}, lim.MaxConcurrent)
	limit := func(ctx context.Context) (context.Context, context.CancelFunc, error) {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return nil, nil, status.Error(codes.ResourceExhausted, "too many calls to the plugin at the same time")
		}
		ctx = metadata.AppendToOutgoingContext(ctx, plugin.SessionHeader, session)
		if _, ok := ctx.Deadline(); !ok {
			c, cancel := context.WithTimeout(ctx, lim.CallTimeout)
			return c, cancel, nil
		}
		return ctx, func() {}, nil
	}
	return grpc.NewClient("passthrough:///plugin",
		grpc.WithTransportCredentials(insecure.NewCredentials()), // a Unix socket of the plugin's directory, peer checked below
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			var d net.Dialer
			c, err := d.DialContext(ctx, "unix", sock)
			if err != nil {
				return nil, err
			}
			if err := checkPeer(c, peer); err != nil {
				_ = c.Close()
				return nil, fmt.Errorf("the plugin's socket: %w", err)
			}
			return c, nil
		}),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(lim.MaxMessage), grpc.MaxCallSendMsgSize(lim.MaxMessage)),
		grpc.WithUnaryInterceptor(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			ctx, cancel, err := limit(ctx)
			if err != nil {
				return err
			}
			defer func() { cancel(); <-sem }()
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
		grpc.WithStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			ctx, cancel, err := limit(ctx)
			if err != nil {
				return nil, err
			}
			s, err := streamer(ctx, desc, cc, method, opts...)
			if err != nil {
				cancel()
				<-sem
				return nil, err
			}
			safe.Go(nil, "plugin stream: end", func() { <-s.Context().Done(); cancel(); <-sem })
			return s, nil
		}))
}

// recoverUnary turns a panic in a call of the plugin into an error of that
// call: gRPC does not recover the panics of its handlers, and the plugin
// must not be able to end the wiki with a call. The plugin learns nothing
// of the panic.
func recoverUnary(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (resp any, err error) {
		if perr := safe.Do(log, "plugin call "+info.FullMethod, func() error { resp, err = h(ctx, req); return nil }); perr != nil {
			return nil, status.Error(codes.Internal, "internal error")
		}
		return resp, err
	}
}

// recoverStream is recoverUnary for streams.
func recoverStream(log *slog.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) (err error) {
		if perr := safe.Do(log, "plugin stream "+info.FullMethod, func() error { err = h(srv, ss); return nil }); perr != nil {
			return status.Error(codes.Internal, "internal error")
		}
		return err
	}
}

// hostAuth: every call but Hello carries the session of the handshake.
func (p *Plugin) hostAuth(session *sessionBox) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		if info.FullMethod == pluginv1.Host_Hello_FullMethodName {
			return h(ctx, req)
		}
		want := session.get()
		md, _ := metadata.FromIncomingContext(ctx)
		got := md.Get(plugin.SessionHeader)
		if want == "" || len(got) != 1 || subtle.ConstantTimeCompare([]byte(got[0]), []byte(want)) != 1 {
			return nil, status.Error(codes.Unauthenticated, "no valid session")
		}
		return h(ctx, req)
	}
}

// hostStreamAuth: every stream carries the session of the handshake (the
// Host service has none yet; the areas that follow have).
func hostStreamAuth(session *sessionBox) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, h grpc.StreamHandler) error {
		want := session.get()
		md, _ := metadata.FromIncomingContext(ss.Context())
		got := md.Get(plugin.SessionHeader)
		if want == "" || len(got) != 1 || subtle.ConstantTimeCompare([]byte(got[0]), []byte(want)) != 1 {
			return status.Error(codes.Unauthenticated, "no valid session")
		}
		return h(srv, ss)
	}
}

// hostService is the Host service of one run of the plugin.
type hostService struct {
	pluginv1.UnimplementedHostServer
	p       *Plugin
	secret  string
	session *sessionBox
	hello   chan<- helloResult
	refuse  chan<- error
	// the proxy of the run, told to the plugin in the handshake
	netSocket, netToken string
	// the plugin's own database (empty: none)
	databaseURL string
	once        sync.Mutex
	used        bool
}

// Hello checks the handshake: once, with the start secret, for exactly
// the plugin that is installed.
func (s *hostService) Hello(_ context.Context, req *pluginv1.HelloRequest) (*pluginv1.HelloResponse, error) {
	s.once.Lock()
	defer s.once.Unlock()
	if s.used {
		return nil, status.Error(codes.FailedPrecondition, "the handshake was done")
	}
	s.used = true
	fail := func(reason string) (*pluginv1.HelloResponse, error) {
		s.refuse <- fmt.Errorf("%w: %s", errRefused, reason)
		return nil, status.Error(codes.PermissionDenied, reason)
	}
	spec := s.p.spec
	switch {
	case subtle.ConstantTimeCompare([]byte(req.GetStartSecret()), []byte(s.secret)) != 1:
		return fail("wrong start secret")
	case !slices.Contains(req.GetProtocols(), plugin.Protocol):
		return fail(fmt.Sprintf("the plugin speaks %v, the host %s", req.GetProtocols(), plugin.Protocol))
	case req.GetTransport() != plugin.Transport:
		return fail(fmt.Sprintf("transport %q, the host speaks %s", req.GetTransport(), plugin.Transport))
	case req.GetPluginId() != spec.ID:
		return fail(fmt.Sprintf("the program is the plugin %q, not %q", req.GetPluginId(), spec.ID))
	case req.GetPluginVersion() != spec.Version:
		return fail(fmt.Sprintf("the program is version %q, installed is %q", req.GetPluginVersion(), spec.Version))
	case !bytes.Equal(req.GetManifestSha256(), spec.ManifestSHA256):
		return fail("the program was built with another manifest than the installed one")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, status.Error(codes.Internal, "no session")
	}
	session := hex.EncodeToString(raw)
	s.session.set(session)
	s.hello <- helloResult{session: session, sdk: req.GetSdkVersion()}
	return &pluginv1.HelloResponse{Protocol: plugin.Protocol, Session: session, NetProxy: s.netSocket, NetProxyToken: s.netToken, Granted: s.p.spec.Granted,
		Capabilities: Capabilities(), DatabaseUrl: s.databaseURL}, nil
}

// sessionBox holds the session of a run.
type sessionBox struct {
	mu sync.Mutex
	v  string
}

func (b *sessionBox) set(v string) {
	b.mu.Lock()
	b.v = v
	b.mu.Unlock()
}

func (b *sessionBox) get() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.v
}

// tail keeps the last lines a process wrote (for the reason of a crash).
type tail struct {
	mu  sync.Mutex
	max int
	buf []string
	cur bytes.Buffer
}

func newTail(n int) *tail { return &tail{max: n} }

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cur.Write(b)
	for {
		line, err := t.cur.ReadString('\n')
		if err != nil {
			t.cur.Reset()
			t.cur.WriteString(line)
			break
		}
		if len(line) > 500 {
			line = line[:500]
		}
		t.buf = append(t.buf, line[:len(line)-min(1, len(line))])
		if len(t.buf) > t.max {
			t.buf = t.buf[len(t.buf)-t.max:]
		}
	}
	if t.cur.Len() > 4096 {
		t.cur.Reset()
	}
	return len(b), nil
}

func (t *tail) lines() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.buf)
}

var _ io.Writer = (*tail)(nil)

// maxSocketPath is the longest path of a Unix socket on Linux (sun_path
// holds 108 bytes with the closing zero).
const maxSocketPath = 107

// longestRunSocket is the longest path a socket of a run gets below dir:
// the run's directory (os.MkdirTemp adds at most ten digits) and the
// longest name in it. That is the plugin's own socket while the SDK makes
// it: listenPrivate (sdk/plugin) binds it as s in a new directory .l<digits>
// and then moves it to plugin.sock; it is longer than the database's
// socket.
func longestRunSocket(dir string) string {
	run := filepath.Join(dir, "run-4294967295")
	sdkBind := filepath.Join(run, ".l4294967295", "s")
	if db := filepath.Join(run, databaseSocketName); len(db) > len(sdkBind) {
		return db
	}
	return sdkBind
}

// checkSocketRoom refuses a plugin directory too long for the sockets of
// a run. Without it, binding fails with "invalid argument", which names
// neither the cause nor the remedy.
func checkSocketRoom(dir string) error {
	if n := len(longestRunSocket(dir)); n > maxSocketPath {
		return fmt.Errorf("the directory %s is too long for the plugin's sockets (%d of at most %d characters); choose a shorter storage.path (or plugins.runner data folder)", dir, n, maxSocketPath)
	}
	return nil
}
