// Package sdkplugins runs the SDK plugins of a wiki instance. For now these
// are the plugins of the development mode (plugins.sdk_dev in config.yaml):
// a program and its manifest, started without a package and without a
// signature check, and shown as such in the administration. Installing
// signed packages comes with phase P5.
//
// Every plugin runs through internal/sdkhost: its own process, confined by
// Landlock, reaching other servers only through the host's proxy and only
// the targets confirmed in config.yaml that its manifest asks for.
package sdkplugins

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/safe"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/sdk/manifest"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Info is what the administration shows of a plugin.
type Info struct {
	ID      string            `json:"id"`
	Version string            `json:"version"`
	Name    map[string]string `json:"name"`
	// Dev: started in the development mode, without a signature check.
	Dev      bool     `json:"dev"`
	Program  string   `json:"program"`
	Net      []string `json:"net"`
	Internal bool     `json:"allow_internal"`
	// ContentKinds are the content kinds it declares (content it keeps
	// itself and has the content policies check).
	ContentKinds []string `json:"content_kinds"`
	// UploadScanner: it checks every file before it is stored (with the
	// grant files.inspect confirmed).
	UploadScanner bool `json:"upload_scanner"`
	// Thumbnails: the file types it makes preview pictures and search
	// text for (with the grant files.inspect confirmed; else empty).
	Thumbnails []string `json:"thumbnails"`
	// SourceKinds are the blocks of its source kinds ("<plugin>.<name>").
	SourceKinds []string `json:"source_kinds"`
	// MailAddresses are its addresses for e-mail (with the grant
	// mail.inbound confirmed; else empty).
	MailAddresses []MailAddressInfo `json:"mail_addresses"`
	// CalendarProviders are the names of its calendars.
	CalendarProviders []string `json:"calendar_providers"`
	// ChatIntegrations are the names of its chat services.
	ChatIntegrations []string `json:"chat_integrations"`
	// Grants are the confirmed grants other than net:.
	Grants []string `json:"grants"`
	// Error is why the plugin was not started (an invalid manifest, a
	// target its manifest does not ask for, ...); empty when it runs.
	Error string `json:"error,omitempty"`
	// Actions are the plugin's declared actions (for the developer's
	// console of the development mode).
	Actions []ActionInfo `json:"actions"`
	// SettingsSchema is the JSON schema of the plugin's settings (empty:
	// it has none); the administration builds its form from it.
	SettingsSchema string `json:"settings_schema,omitempty"`
	// SettingsPerSite: each site has settings of its own (manifest:
	// settings_per_site); otherwise the main site's apply to all sites.
	SettingsPerSite bool `json:"settings_per_site"`
	// Status is the state of the running plugin; none in a process that
	// does not run plugins (a command of the CLI asks its own process,
	// the server runs them).
	Status *sdkhost.Status `json:"status,omitempty"`
	// Runner: started by the runner (another Linux user, no network)
	// instead of from the wiki's process.
	Runner bool `json:"runner"`
	// Events are the event types the plugin subscribed to.
	Events []string `json:"events"`
	// Emits are the plugin's own events (manifest: emits).
	Emits []string `json:"emits"`
	// Jobs are the names of the plugin's jobs (manifest: jobs).
	Jobs []string `json:"jobs"`
	// Kinds are the types of the plugin (manifest: kinds, the list of the
	// core plugins); the administration orders by the first one.
	Kinds []string `json:"kinds"`
	// Database: the plugin has its own database schema (manifest:
	// database).
	Database bool `json:"database"`
	// Level and Package: installed from a package (plan P5c), with its
	// level of trust and its record; empty in the development mode.
	Level   string `json:"level,omitempty"`
	Package int64  `json:"package,omitempty"`
}

// FileKeeper backs up and deletes the files of a plugin in the runner,
// as the owner of those files (pluginrunner.Client).
type FileKeeper interface {
	// Files writes them as tar into w; found false: there are none.
	Files(ctx context.Context, id string, w io.Writer) (found bool, err error)
	// EmptyFiles deletes them; the directory itself stays.
	EmptyFiles(ctx context.Context, id string) error
	// EmptyVerify deletes what the plugin wrote during the check token.
	EmptyVerify(ctx context.Context, token, id string) error
}

// ActionInfo is a declared action as the administration shows it.
type ActionInfo struct {
	ID         string            `json:"id"`
	Method     string            `json:"method"`
	Path       string            `json:"path"`
	Summary    map[string]string `json:"summary"`
	Permission string            `json:"permission,omitempty"`
	HasBody    bool              `json:"has_body"`
	// Inbound is the verification of an inbound endpoint ("" for an
	// action people call)
	Inbound string `json:"inbound,omitempty"`
	// Files are the properties of the body that take a file
	// ("x-ewiki-file"), for the file fields of forms of views
	Files []string `json:"files,omitempty"`
	// Public: everyone may call it, guests too (manifest: public)
	Public bool `json:"public,omitempty"`
}

// entry is one configured plugin.
type entry struct {
	conf config.SDKDevPlugin
	// installed: from a package (nil: the development mode)
	installed   *Installed
	info        Info
	manifest    *pluginv1.Manifest
	manifestRaw []byte
	actions     []*action
	plugin      runner
	// settings is the schema of the plugin's settings (nil: none);
	// settingsSums the settings it was last told about, by site ("": the
	// instance and the site main; other sites only with settings_per_site).
	settings     *jsonschema.Schema
	settingsSums map[string][32]byte
	// macros: the compiled parameters of each macro (macros.go)
	macros map[string]*jsonschema.Schema
	// forms: the checked public forms (publicforms.go)
	forms map[string]publicFormEntry
	// exporters: the compiled options of each format (exporters.go)
	exporters map[string]*jsonschema.Schema
	// sources: the compiled configuration of each source kind (sources.go)
	sources map[string]*jsonschema.Schema
	// types: the compiled fields of each element type (elementtypes.go)
	types map[string]*jsonschema.Schema
	// personData: the compiled schema of each key of person_data (persondata.go)
	personData map[string]*jsonschema.Schema
	// elementData: the checked keys of element_data (elementdata.go)
	elementData map[string]elementDataDef
	// linkPreviews: the checked patterns of each link preview (linkpreviews.go)
	linkPreviews map[string][]linkPattern
	// propertyTypes: the names of the property types (propertytypes.go)
	propertyTypes map[string]bool
	// editorCommands: the schema of the form of each editor command (editorcommands.go)
	editorCommands map[string]*jsonschema.Schema
	// publishOptions: the schema of the value of each publish option (publishoptions.go)
	publishOptions map[string]*jsonschema.Schema
	// workflowSteps, workflowConds: the schema of the configuration of each
	// workflow step and condition (workflowext.go)
	workflowSteps, workflowConds map[string]*jsonschema.Schema
	// workflowTrigs: the schema of the configuration of each workflow
	// trigger (workflowtriggers.go)
	workflowTrigs map[string]*jsonschema.Schema
	// emits: the compiled payload of each event the plugin emits (emits.go)
	emits map[string]*jsonschema.Schema
	// texts: the plugin's own texts by language (languages.go)
	texts map[string]map[string]string
	// uiAssets: the scripts of its views of way 2 (ui.go), by asset path
	uiAssets map[string][]byte
	// uiImages: the pictures of its views of way 3 (uiimages.go), by
	// package path
	uiImages map[string]UIImage
}

// runner is a started plugin (sdkhost.Plugin on Linux).
type runner interface {
	Status() sdkhost.Status
	Stop()
	ForwardHTTP(w http.ResponseWriter, r *http.Request, c sdkhost.Call) error
	RenderMacro(ctx context.Context, req *pluginv1.RenderMacroRequest) (*pluginv1.RenderMacroResponse, error)
	ValidateElement(ctx context.Context, req *pluginv1.ValidateElementRequest) (*pluginv1.ValidateElementResponse, error)
	RenderElement(ctx context.Context, req *pluginv1.RenderElementRequest) (*pluginv1.RenderElementResponse, error)
	RunJob(ctx context.Context, req *pluginv1.RunJobRequest) (*pluginv1.RunJobResponse, error)
	ExportPersonalData(ctx context.Context, req *pluginv1.PersonalDataRequest) (pluginv1.Privacy_ExportPersonalDataClient, error)
	ErasePersonalData(ctx context.Context, req *pluginv1.ErasePersonalDataRequest) (*pluginv1.ErasePersonalDataResponse, error)
	Preview(ctx context.Context, req *pluginv1.PreviewRequest, c sdkhost.Call) (*pluginv1.PreviewResponse, error)
	ValidateValue(ctx context.Context, req *pluginv1.ValidateValueRequest) (*pluginv1.ValidateValueResponse, error)
	FormatValue(ctx context.Context, req *pluginv1.FormatValueRequest) (*pluginv1.FormatValueResponse, error)
	RunCommand(ctx context.Context, req *pluginv1.RunCommandRequest, c sdkhost.Call) (*pluginv1.EditorInsert, error)
	CheckContent(ctx context.Context, req *pluginv1.CheckContentRequest, c sdkhost.Call, person bool) (*pluginv1.CheckContentResponse, error)
	Deliver(ctx context.Context, req *pluginv1.DeliverRequest, c sdkhost.Call) (*pluginv1.DeliverResponse, error)
	ValidateField(ctx context.Context, req *pluginv1.ValidateFieldRequest) (*pluginv1.ValidateFieldResponse, error)
	RunStep(ctx context.Context, req *pluginv1.RunStepRequest, c sdkhost.Call) (*pluginv1.RunStepResponse, error)
	Evaluate(ctx context.Context, req *pluginv1.EvaluateRequest, c sdkhost.Call) (*pluginv1.EvaluateResponse, error)
	Poll(ctx context.Context, req *pluginv1.PollRequest) (*pluginv1.PollResponse, error)
	TemplateQuestions(ctx context.Context, req *pluginv1.TemplateQuestionsRequest, c sdkhost.Call) (*pluginv1.TemplateQuestionsResponse, error)
	Instantiate(ctx context.Context, req *pluginv1.InstantiateRequest, c sdkhost.Call) (*pluginv1.InstantiateResponse, error)
	ScanFile(ctx context.Context, head *pluginv1.FileHead, r io.Reader) (*pluginv1.ScanResponse, error)
	Thumbnail(ctx context.Context, head *pluginv1.FileHead, r io.Reader) (*pluginv1.ThumbnailResponse, error)
	ResolveSource(ctx context.Context, req *pluginv1.SourceResolveRequest, c sdkhost.Call) (*pluginv1.SourceResolveResponse, error)
	VisibleFiles(ctx context.Context, paths []string, c sdkhost.Call) (*pluginv1.FileSourcesVisibleResponse, error)
	DescribeImport(ctx context.Context, importer string, c sdkhost.Call) (*pluginv1.ImportDescribeResponse, error)
	Import(ctx context.Context, req *pluginv1.ImportRequest, c sdkhost.Call, recv func(*pluginv1.ImportItem) error) error
	WriteAudit(ctx context.Context, batch *pluginv1.AuditBatch) (*pluginv1.AuditBatchResponse, error)
	RecordAnalytics(ctx context.Context, batch *pluginv1.AnalyticsBatch) error
	Export(ctx context.Context, req *pluginv1.ExportRequest, c sdkhost.Call, recv func(*pluginv1.ExportPart) error) error
	AnalyticsReport(ctx context.Context, req *pluginv1.AnalyticsReportRequest) (*pluginv1.AnalyticsReportResponse, error)
	DescribeView(ctx context.Context, req *pluginv1.DescribeViewRequest, c sdkhost.Call) (*pluginv1.DescribeViewResponse, error)
	ViewFile(ctx context.Context, req *pluginv1.ViewFileRequest, c sdkhost.Call) (*pluginv1.ViewFileResponse, error)
	ReceiveMail(ctx context.Context, req *pluginv1.ReceiveMailRequest, c *sdkhost.Call) (*pluginv1.ReceiveMailResponse, error)
	SignMail(ctx context.Context, req *pluginv1.SignMailRequest) (*pluginv1.SignMailResponse, error)
	PutEvent(ctx context.Context, req *pluginv1.PutEventRequest, c sdkhost.Call) (*pluginv1.PutEventResponse, error)
	FreeBusy(ctx context.Context, req *pluginv1.FreeBusyRequest, c sdkhost.Call) (*pluginv1.FreeBusyResponse, error)
	DeleteEvent(ctx context.Context, req *pluginv1.DeleteEventRequest, c sdkhost.Call) error
}

// servedServices are the extension services the host calls.
var servedServices = []string{ServesMacros, ServesElementTypes, ServesPrivacy, ServesLinkPreviews, ServesPropertyTypes, ServesEditorCommands, ServesContentPolicy, ServesNotificationChannel, ServesFormFields, ServesWorkflowSteps, ServesWorkflowConditions, ServesWorkflowTriggers, ServesTemplates, ServesUploadScanner, ServesThumbnails, ServesSources, ServesAuditSink, ServesViews, ServesAnalytics, ServesExporter, ServesFileHandlers, ServesInboundMail, ServesCalendarProvider, ServesMailSigner, ServesFileSources, ServesImporter}

// Manager loads, starts, lists and stops the SDK plugins of an instance.
type Manager struct {
	log *slog.Logger

	mu      sync.Mutex
	entries []*entry
	opts    Options
	// serving: this process runs the plugins (Start was called); plugins
	// added later start at once
	serving bool
}

// New makes a manager; nothing is read before Load, nothing starts
// before Start.
func New(log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	return &Manager{log: log.With("area", "sdk-plugins")}
}

// Options of the plugins of an instance.
type Options struct {
	// Dir is where each plugin gets its own directory (<Dir>/<plugin-id>).
	Dir string
	// Launcher is the wiki's own program, which confines a plugin
	// (sdkhost.SandboxMain).
	Launcher string
	// Backend answers the plugins' calls to the Host service.
	Backend sdkhost.Backend
	// People answers the plugins' calls to the People service.
	People sdkhost.PeopleBackend
	// PersonData keeps the plugins' own data about people.
	PersonData sdkhost.PersonDataBackend
	// Connections keeps the plugins' connections to other services.
	Connections sdkhost.ConnectionsBackend
	// Content answers the plugins' calls to the Content service.
	Content sdkhost.ContentBackend
	// Media reads the media library for the person of a call.
	Media sdkhost.MediaBackend
	// Mandates keeps the plugins' mandates to act later for a person.
	Mandates sdkhost.MandatesBackend
	// Files keeps the own file areas of the plugins.
	Files sdkhost.FilesBackend
	// Events holds the events the plugins subscribed to (nil: none).
	Events sdkhost.EventStore
	// HostVersion is told to the plugins.
	HostVersion string
	// SandboxOff runs the plugins without Landlock (plugins.sandbox: off).
	SandboxOff bool
	// Limits of each plugin; the zero value takes sdkhost.DefaultLimits.
	Limits sdkhost.Limits
	// BodyCeiling is the most an action may take with a limit of its own
	// (expert setting core.plugins.sdk_body_max_kb, in bytes); a plugin
	// whose limit is larger by default is refused. 0: not checked.
	BodyCeiling int64
	// Runner starts the plugins in the runner's service (plugins.runner);
	// empty starts them from this process. Their directories then lie
	// below its data directory instead of Dir.
	Runner config.PluginRunner
	// Database gives a plugin whose manifest asks for it its own database
	// schema; migrations is the directory of its SQL files. Nil: this
	// process cannot (such a plugin does not start).
	Database func(pluginID, migrations string, grants, notifyKinds, emits []string, tolerate []config.ToleratedMigration) sdkhost.Database
}

// LimitsFrom are the limits of the expert settings (memory, file size,
// open files, processes) on top of the host's defaults.
func LimitsFrom(c *config.Config) sdkhost.Limits {
	l := sdkhost.DefaultLimits()
	l.MemoryBytes = uint64(limits.Bytes(c, limits.SDKMemoryMB)) // #nosec G115 -- a positive limit
	l.FileBytes = uint64(limits.Bytes(c, limits.SDKFileMB))     // #nosec G115 -- a positive limit
	l.OpenFiles = uint64(limits.Value(c, limits.SDKOpenFiles))  // #nosec G115 -- a positive limit
	l.Processes = uint64(limits.Value(c, limits.SDKProcesses))  // #nosec G115 -- a positive limit
	return l
}

// Load reads and checks the configured plugins without starting them, so
// that every process of the wiki (also a command of the CLI) can list
// them. A plugin with an invalid configuration is listed with the reason.
func (m *Manager) Load(list []config.SDKDevPlugin, o Options) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries != nil {
		return
	}
	m.opts = o
	m.entries = []*entry{}
	seen := map[string]bool{}
	for _, c := range list {
		e := &entry{conf: c, info: Info{Dev: true, Program: c.Program, Net: slices.Clone(c.Net), Internal: c.AllowInternal, Grants: slices.Clone(c.Grants),
			Runner: o.Runner.Socket != ""}}
		m.entries = append(m.entries, e)
		if err := e.load(seen, m.opts.Limits, m.opts.BodyCeiling); err != nil {
			e.info.Error = err.Error()
			m.log.Error("SDK plugin not usable", "program", c.Program, "err", err)
		}
	}
}

func (e *entry) load(seen map[string]bool, lim sdkhost.Limits, bodyCeiling int64) error {
	raw, err := os.ReadFile(e.conf.Manifest) // #nosec G304 -- a path from config.yaml
	if err != nil {
		return fmt.Errorf("manifest: %w", err)
	}
	mf, err := manifest.Load(raw)
	if err != nil {
		return err
	}
	e.manifest, e.manifestRaw = mf, raw
	e.info.ID, e.info.Version, e.info.Name = mf.GetId(), mf.GetVersion(), mf.GetName().GetText()
	e.info.SettingsSchema = mf.GetSettings().GetJson()
	e.info.SettingsPerSite = mf.GetSettingsPerSite()
	e.info.Database = mf.GetDatabase()
	for _, ev := range mf.GetEvents() {
		e.info.Events = append(e.info.Events, ev.GetType())
	}
	e.info.Emits = emitNames(mf)
	for _, j := range mf.GetJobs() {
		e.info.Jobs = append(e.info.Jobs, j.GetName())
	}
	e.info.Kinds = slices.Clone(mf.GetKinds())
	for _, a := range mf.GetActions() {
		files, _ := compileFiles(a.GetBody().GetJson()) // an error refuses the plugin in compileActions
		info := ActionInfo{ID: a.GetId(), Method: a.GetMethod(), Path: a.GetPath(),
			Summary: a.GetSummary().GetText(), Permission: a.GetPermission().GetKey(), HasBody: a.GetBody().GetJson() != "", Inbound: inboundName(a), Public: a.GetPublic()}
		for _, f := range files {
			info.Files = append(info.Files, f.name)
		}
		e.info.Actions = append(e.info.Actions, info)
	}
	if seen[mf.GetId()] {
		return fmt.Errorf("the plugin %s is configured twice", mf.GetId())
	}
	seen[mf.GetId()] = true
	if err := checkGrants(mf, e.conf.Grants); err != nil {
		return err
	}
	if err := checkNet(mf, e.conf.Net); err != nil {
		return err
	}
	if err := CheckSupported(mf); err != nil {
		return err
	}
	if err := checkEvents(mf, e.conf.Grants); err != nil {
		return err
	}
	if e.macros, err = checkMacros(mf); err != nil {
		return err
	}
	if e.forms, err = checkPublicForms(mf); err != nil {
		return err
	}
	if e.exporters, err = checkExporters(mf); err != nil {
		return err
	}
	if e.types, err = checkElementTypes(mf); err != nil {
		return err
	}
	if err := checkPersonalData(mf); err != nil {
		return err
	}
	if e.personData, err = checkPersonData(mf); err != nil {
		return err
	}
	if err := checkConnections(mf); err != nil {
		return err
	}
	if e.elementData, err = checkElementData(mf); err != nil {
		return err
	}
	if e.linkPreviews, err = checkLinkPreviews(mf); err != nil {
		return err
	}
	if e.propertyTypes, err = checkPropertyTypes(mf); err != nil {
		return err
	}
	if e.editorCommands, err = checkEditorCommands(mf); err != nil {
		return err
	}
	if err := checkContentPolicies(mf); err != nil {
		return err
	}
	if e.publishOptions, err = checkPublishOptions(mf); err != nil {
		return err
	}
	if err := checkNotifyChannels(mf); err != nil {
		return err
	}
	if err := checkFormFieldTypes(mf); err != nil {
		return err
	}
	if e.workflowSteps, e.workflowConds, err = checkWorkflowExt(mf); err != nil {
		return err
	}
	if e.workflowTrigs, err = checkWorkflowTriggers(mf); err != nil {
		return err
	}
	if err := checkTemplates(mf); err != nil {
		return err
	}
	if err := checkContentKinds(mf); err != nil {
		return err
	}
	if err := checkUploadScanner(mf); err != nil {
		return err
	}
	if err := checkMailSigner(mf); err != nil {
		return err
	}
	if err := checkThumbnails(mf); err != nil {
		return err
	}
	if err := checkAnalytics(mf); err != nil {
		return err
	}
	if err := checkFileHandlers(mf); err != nil {
		return err
	}
	if err := checkInboundMail(mf); err != nil {
		return err
	}
	if err := checkCalendarProviders(mf); err != nil {
		return err
	}
	if err := checkChatIntegrations(mf); err != nil {
		return err
	}
	if err := checkMediaSource(mf); err != nil {
		return err
	}
	if err := checkImporters(mf); err != nil {
		return err
	}
	if err := checkChatActions(mf); err != nil {
		return err
	}
	if err := checkAuditSink(mf); err != nil {
		return err
	}
	if err := checkUI(mf); err != nil {
		return err
	}
	if e.sources, err = checkSourceKinds(mf); err != nil {
		return err
	}
	if e.emits, err = checkEmits(mf); err != nil {
		return err
	}
	if e.actions, err = compileActions(mf); err != nil {
		return err
	}
	if e.settings, err = compileSchema(mf.GetSettings().GetJson()); err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	if mf.GetSettingsPerSite() && e.settings == nil {
		return errors.New("settings_per_site needs settings (a schema)")
	}
	// inbound endpoints take their secret from a field of the settings
	var settings map[string]any
	if raw := mf.GetSettings().GetJson(); raw != "" {
		if err := json.Unmarshal([]byte(raw), &settings); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	if err := checkInbound(mf, settings); err != nil {
		return err
	}
	if _, err := withResources(mf, lim); err != nil {
		return err
	}
	if err := checkBodyCeiling(mf, bodyCeiling); err != nil {
		return err
	}
	// the texts lie next to the manifest (also in an unpacked package)
	if e.texts, err = loadLanguages(mf, filepath.Dir(e.conf.Manifest)); err != nil {
		return err
	}
	// the scripts of its views of way 2, next to the manifest too
	if e.uiAssets, err = loadUIAssets(mf, filepath.Dir(e.conf.Manifest)); err != nil {
		return err
	}
	// and the pictures of its canvases
	if e.uiImages, err = loadUIImages(mf, filepath.Dir(e.conf.Manifest)); err != nil {
		return err
	}
	if err := registerPermissions(mf); err != nil {
		return err
	}
	if err := registerLimits(mf); err != nil {
		return err
	}
	registerNotificationKinds(mf)
	if err := checkActionKeys(mf); err != nil {
		return err
	}
	if st, err := os.Stat(e.conf.Program); err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("program %s: not an executable file", e.conf.Program)
	}
	return nil
}

// Start starts every loaded plugin without an error: the server does this
// when it starts. A plugin that cannot start is listed with the reason,
// and the wiki starts anyway. Any other process (a command of the CLI)
// starts a plugin only when a request first needs it (see Find), and
// ends it with the process.
func (m *Manager) Start() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.serving = true
	for _, e := range m.entries {
		m.startLocked(e)
	}
}

// startLocked starts a loaded plugin that does not run yet; m.mu is held.
func (m *Manager) startLocked(e *entry) {
	if e.info.Error != "" || e.plugin != nil {
		return
	}
	if err := m.startOne(e, m.opts); err != nil {
		e.info.Error = err.Error()
		m.log.Error("SDK plugin not started", "plugin", e.info.ID, "err", err)
	}
}

func (m *Manager) startOne(e *entry, o Options) error {
	if o.Dir == "" || !filepath.IsAbs(o.Dir) {
		return errors.New("no directory for SDK plugins")
	}
	if e.installed != nil {
		// a changed program never runs
		if err := checkProgram(e.conf.Program, e.installed.ProgramSHA256); err != nil {
			return err
		}
	}
	sum := sha256.Sum256(e.manifestRaw)
	c := e.conf
	lim, err := withResources(e.manifest, o.Limits)
	if err != nil {
		return err
	}
	spec := sdkhost.Spec{
		ID: e.info.ID, Version: e.info.Version, Binary: c.Program, ManifestSHA256: sum[:],
		Dir: filepath.Join(o.Dir, e.info.ID), HostVersion: o.HostVersion, Backend: o.Backend, People: o.People, PersonData: o.PersonData, Connections: o.Connections, Content: o.Content, Media: o.Media, Mandates: o.Mandates, Files: o.Files, Events: o.Events,
		Sandbox: sdkhost.Sandbox{Launcher: o.Launcher, Off: o.SandboxOff}, Limits: lim,
		Net:     sdkhost.Net{Targets: slices.Clone(c.Net), AllowInternal: c.AllowInternal},
		Granted: granted(c),
	}
	if e.manifest.GetDatabase() {
		if o.Database == nil {
			return errors.New("the plugin asks for its own database, which this process cannot give")
		}
		// the migrations lie next to the manifest (also in an unpacked package)
		spec.Database = o.Database(e.info.ID, filepath.Join(filepath.Dir(c.Manifest), "migrations"), slices.Clone(c.Grants), notifyKinds(e.manifest), emitNames(e.manifest), slices.Clone(c.TolerateMigrations))
	}
	if o.Runner.Socket != "" {
		sp, err := runnerSpawner(o.Runner)
		if err != nil {
			return err
		}
		spec.Spawner, spec.Group, spec.Dir = sp, true, filepath.Join(o.Runner.Data, e.info.ID)
	}
	p, err := start(spec, m.log)
	if err != nil {
		return err
	}
	e.plugin = p
	if e.installed != nil {
		m.log.Info("installed SDK plugin started", "plugin", e.info.ID, "version", e.info.Version, "level", e.installed.Level)
		return nil
	}
	m.log.Warn("SDK plugin started in the development mode, without a signature check", "plugin", e.info.ID, "program", c.Program)
	return nil
}

// WaitRunning waits until the plugin runs (or ctx ends). It fails at once
// for a plugin that is unknown, not started, or switched off.
func (m *Manager) WaitRunning(ctx context.Context, id string) error {
	for {
		var st *sdkhost.Status
		known := false
		for _, p := range m.List() {
			if p.ID == id {
				known, st = true, p.Status
				if p.Error != "" {
					return errors.New(p.Error)
				}
			}
		}
		switch {
		case !known:
			return fmt.Errorf("no SDK plugin %s is configured", id)
		case st == nil:
			return fmt.Errorf("the SDK plugin %s was not started", id)
		case st.State == sdkhost.StateRunning:
			return nil
		case st.State == sdkhost.StateDisabled:
			return fmt.Errorf("the SDK plugin %s is switched off: %s", id, st.Reason)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the SDK plugin %s did not start in time", id)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Forward hands a matched, checked request to its plugin.
func (m *Manager) Forward(mt *Match, w http.ResponseWriter, r *http.Request, c sdkhost.Call) error {
	m.mu.Lock()
	p := mt.entry.plugin
	m.mu.Unlock()
	if p == nil {
		return errors.New("the plugin is not running")
	}
	return p.ForwardHTTP(w, r, c)
}

// registerPermissions makes the plugin's own permissions known to the
// wiki, so that they can be checked and granted like those of core
// plugins: global ones, and category ones that appear in the rights of a
// category (perm.Register checks keys, scopes and presets), and those of
// the instances of its element types (one newsletter, one board …), given
// on a category or on one instance. Every type with instance permissions
// has one ending in ".manage": who has it changes the instance's
// permissions (content.Service.SetInstanceRights).
// registerLimits makes the limits of the manifest expert settings of the
// wiki (Administration → Expert settings), in a group of the plugin, so
// that the administration sets them like those of the core; the plugin
// reads them with GetSettings. The texts are English there; the other
// languages come from the manifest (LimitTexts).
func registerLimits(mf *pluginv1.Manifest) error {
	for _, l := range mf.GetLimits() {
		label, help := l.GetLabel().GetText()["en"], l.GetHelp().GetText()["en"]
		if label == "" {
			label = l.GetKey()
		}
		if err := limits.Replace(mf.GetId(), limits.Def{Key: l.GetKey(), Group: mf.GetId(), Label: label, Help: help,
			Unit: l.GetUnit(), Default: l.GetDefault(), Min: l.GetMin(), Max: l.GetMax()}); err != nil {
			return err
		}
	}
	return nil
}

// LimitTexts are the label and help of a limit of the usable plugin id in
// every language of its manifest (nil: no such limit).
func (m *Manager) LimitTexts(id, key string) (label, help map[string]string) {
	e := m.entry(id)
	if e == nil || e.manifest == nil {
		return nil, nil
	}
	if l := limitDef(e.manifest, key); l != nil {
		return l.GetLabel().GetText(), l.GetHelp().GetText()
	}
	return nil, nil
}

func registerPermissions(mf *pluginv1.Manifest) error {
	types := map[string]bool{}
	for _, t := range mf.GetElementTypes() {
		types[t.GetType()] = true
	}
	manage := map[string]bool{}
	var defs []perm.Def
	for _, d := range mf.GetPermissions() {
		if it := d.GetInstance(); it != "" {
			switch {
			case !types[it]:
				return fmt.Errorf("permission %s: instance %q is not an element type of this plugin", d.GetKey(), it)
			case d.GetScope() != pluginv1.Permission_SCOPE_CATEGORY:
				return fmt.Errorf("permission %s: a permission of instances has the scope SCOPE_CATEGORY", d.GetKey())
			}
			if strings.HasSuffix(d.GetKey(), ".manage") {
				manage[it] = true
			}
		}
		label := d.GetLabel().GetText()["en"]
		if label == "" {
			label = d.GetKey()
		}
		scope := perm.Global
		if d.GetScope() == pluginv1.Permission_SCOPE_CATEGORY {
			scope = perm.Category
		}
		defs = append(defs, perm.Def{Key: d.GetKey(), Scope: scope, Label: label, Presets: d.GetPresets(), Instance: d.GetInstance()})
	}
	for _, d := range defs {
		if d.Instance != "" && !manage[d.Instance] {
			return fmt.Errorf("permissions of instances of %s: one of them ends in .manage (who has it changes the permissions of an instance)", d.Instance)
		}
	}
	if len(defs) == 0 {
		return nil
	}
	return perm.Register(mf.GetId(), defs...)
}

// EventTypes are the events of the core a plugin can subscribe to (in the
// manifest: events), each also as "<area>.*" (eventAreas).
var EventTypes = []string{
	"core.element.created", "core.element.updated", "core.element.deleted", "core.element.moved", "core.element.restored",
	"core.category.created", "core.category.updated", "core.category.deleted", "core.category.moved", "core.category.restored",
	"core.person.created", "core.person.disabled", "core.person.enabled", "core.person.deleted",
	"core.mail.unsubscribed",
	// the outcome of a change asked for in chat (Connections.RequestConfirmation)
	"core.chat.confirmed", "core.chat.refused", "core.chat.failed", "core.chat.expired",
}

// eventAreas: the grant the administrator must confirm for the events of
// each area (only ids travel; the plugin asks for details with its rights).
var eventAreas = map[string]string{"core.element.": "content.read", "core.category.": "content.read", "core.person.": "users.read",
	"core.mail.": "mail.send", "core.chat.": sdkhost.GrantChatRequest}

// checkEvents: the plugin subscribes only to events this host delivers,
// without filters (not supported yet: a plugin must not rely on a filter
// that does not run), and only with the confirmed grant of their area:
// content.read for content, users.read for people.
func checkEvents(mf *pluginv1.Manifest, grants []string) error {
	for _, ev := range mf.GetEvents() {
		t := ev.GetType()
		if !strings.HasPrefix(t, "core.") {
			if ev.GetFilterJson() != "" {
				return fmt.Errorf("event %s: filters are not supported for SDK plugins yet", t)
			}
			if err := checkPluginEvent(mf, t); err != nil {
				return fmt.Errorf("event %s: %w", t, err)
			}
			continue
		}
		area := ""
		for a := range eventAreas {
			if strings.HasPrefix(t, a) {
				area = a
			}
		}
		switch {
		case ev.GetFilterJson() != "":
			return fmt.Errorf("event %s: filters are not supported for SDK plugins yet", t)
		case area == "" || (t != area+"*" && !slices.Contains(EventTypes, t)):
			return fmt.Errorf("event %s: not one this host delivers (%s, or core.element.*, core.category.*, core.person.*)", t, strings.Join(EventTypes, ", "))
		case !slices.Contains(grants, eventAreas[area]):
			return fmt.Errorf("event %s: these events need the confirmed grant %s", t, eventAreas[area])
		}
	}
	return nil
}

// subscribes reports whether the manifest subscribes to the event type.
func subscribes(mf *pluginv1.Manifest, typ string) bool {
	for _, ev := range mf.GetEvents() {
		t := ev.GetType()
		if t == typ || (strings.HasSuffix(t, ".*") && strings.HasPrefix(typ, strings.TrimSuffix(t, "*"))) {
			return true
		}
	}
	return false
}

// Subscribers are the usable plugins that subscribed to the event type.
func (m *Manager) Subscribers(typ string) []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, e := range m.entries {
		if e.info.Error == "" && e.manifest != nil && subscribes(e.manifest, typ) {
			out = append(out, e.info.ID)
		}
	}
	return out
}

// registerNotificationKinds declares the plugin's kinds of notifications
// (checked by the manifest: in its namespace, with a label), so people can
// switch their e-mails on and off in the profile.
func registerNotificationKinds(mf *pluginv1.Manifest) {
	for _, k := range mf.GetNotificationKinds() {
		mail.RegisterKindText(k.GetKind(), k.GetLabel().GetText(), k.GetEmailDefault())
	}
}

// notifyKinds are the kinds of notifications in the manifest.
func notifyKinds(mf *pluginv1.Manifest) []string {
	var out []string
	for _, k := range mf.GetNotificationKinds() {
		out = append(out, k.GetKind())
	}
	return out
}

// CheckSupported refuses what the contract describes but this host does
// not offer or enforce yet: a plugin must never rely on something that
// does not run (a required capability the host lacks, an extension
// service it never calls, an inbound endpoint whose signature nobody
// verifies, a body limit of its own, a field of the manifest it does
// nothing with).
func CheckSupported(mf *pluginv1.Manifest) error {
	if err := checkManifestFields(mf); err != nil {
		return err
	}
	for _, c := range mf.GetRequires() {
		if !sdkhost.Offers(c) {
			return fmt.Errorf("the plugin requires %s, which this wiki does not offer (it offers %s)", c, strings.Join(sdkhost.Capabilities(), ", "))
		}
	}
	// Of the extension services, the host calls only Macros and
	// ElementTypes yet: a plugin that serves another would wait for calls
	// that never come.
	for _, s := range mf.GetServes() {
		if !slices.Contains(servedServices, s) {
			return fmt.Errorf("serves %s: of the extension services, only %s are supported for SDK plugins yet", s, strings.Join(servedServices, ", "))
		}
	}
	if _, err := checkMacros(mf); err != nil {
		return err
	}
	if _, err := checkPublicForms(mf); err != nil {
		return err
	}
	if _, err := checkExporters(mf); err != nil {
		return err
	}
	if _, err := checkElementTypes(mf); err != nil {
		return err
	}
	if err := checkPersonalData(mf); err != nil {
		return err
	}
	if _, err := checkPersonData(mf); err != nil {
		return err
	}
	if err := checkConnections(mf); err != nil {
		return err
	}
	if _, err := checkElementData(mf); err != nil {
		return err
	}
	if _, err := checkLinkPreviews(mf); err != nil {
		return err
	}
	if _, err := checkPropertyTypes(mf); err != nil {
		return err
	}
	if _, err := checkEditorCommands(mf); err != nil {
		return err
	}
	if err := checkContentPolicies(mf); err != nil {
		return err
	}
	if _, err := checkPublishOptions(mf); err != nil {
		return err
	}
	if err := checkNotifyChannels(mf); err != nil {
		return err
	}
	if err := checkFormFieldTypes(mf); err != nil {
		return err
	}
	if _, _, err := checkWorkflowExt(mf); err != nil {
		return err
	}
	if _, err := checkWorkflowTriggers(mf); err != nil {
		return err
	}
	if err := checkTemplates(mf); err != nil {
		return err
	}
	if err := checkContentKinds(mf); err != nil {
		return err
	}
	if err := checkUploadScanner(mf); err != nil {
		return err
	}
	if err := checkMailSigner(mf); err != nil {
		return err
	}
	if err := checkThumbnails(mf); err != nil {
		return err
	}
	if err := checkAnalytics(mf); err != nil {
		return err
	}
	if err := checkFileHandlers(mf); err != nil {
		return err
	}
	if err := checkInboundMail(mf); err != nil {
		return err
	}
	if err := checkCalendarProviders(mf); err != nil {
		return err
	}
	if err := checkChatIntegrations(mf); err != nil {
		return err
	}
	if err := checkMediaSource(mf); err != nil {
		return err
	}
	if err := checkImporters(mf); err != nil {
		return err
	}
	if err := checkChatActions(mf); err != nil {
		return err
	}
	if err := checkAuditSink(mf); err != nil {
		return err
	}
	if err := checkUI(mf); err != nil {
		return err
	}
	if _, err := checkSourceKinds(mf); err != nil {
		return err
	}
	if err := checkJobs(mf); err != nil {
		return err
	}
	if _, err := checkEmits(mf); err != nil {
		return err
	}
	if err := checkLanguageDefs(mf); err != nil {
		return err
	}
	for _, k := range mf.GetKinds() {
		if !slices.Contains(coreplugin.PluginKinds, k) {
			return fmt.Errorf("kinds: %q is not one of %s", k, strings.Join(coreplugin.PluginKinds, ", "))
		}
	}
	for _, a := range mf.GetActions() {
		if key := a.GetSafety().GetBodyLimit(); key != "" {
			if l := limitDef(mf, key); l == nil || (l.GetUnit() != "kb" && l.GetUnit() != "mb") {
				return fmt.Errorf("action %s: safety.body_limit %q is not a limit of the manifest in kb or mb", a.GetId(), key)
			}
		}
	}
	return nil
}

// limitDef is the limit of the manifest with the key (nil: none).
func limitDef(mf *pluginv1.Manifest, key string) *pluginv1.LimitDef {
	for _, l := range mf.GetLimits() {
		if l.GetKey() == key {
			return l
		}
	}
	return nil
}

// limitBytes is a value of a limit in kb or mb, in bytes.
func limitBytes(l *pluginv1.LimitDef, v int64) int64 {
	if l.GetUnit() == "mb" {
		return v << 20
	}
	return v << 10
}

// checkBodyCeiling refuses a plugin whose own limit of a request body
// (safety.body_limit) is larger by default than the ceiling of the
// administration (core.plugins.sdk_body_max_kb): the plugin says it
// needs that much, so it is refused with the reason rather than given
// less. ceiling 0 checks nothing (no wiki configured).
func checkBodyCeiling(mf *pluginv1.Manifest, ceiling int64) error {
	if ceiling <= 0 {
		return nil
	}
	for _, a := range mf.GetActions() {
		l := limitDef(mf, a.GetSafety().GetBodyLimit())
		if l == nil {
			continue
		}
		if b := limitBytes(l, l.GetDefault()); b > ceiling {
			return fmt.Errorf("action %s: its limit %s (%d kB by default) is more than this wiki allows for requests to plugins (%d kB, expert setting core.plugins.sdk_body_max_kb)",
				a.GetId(), l.GetKey(), b>>10, ceiling>>10)
		}
	}
	return nil
}

// checkActionKeys: the permission of each action exists and fits its
// scope (a global key for a global check, a category key for a check on a
// category or element), so that no check can fail open or never pass.
func checkActionKeys(mf *pluginv1.Manifest) error {
	for _, a := range mf.GetActions() {
		key := a.GetPermission().GetKey()
		if key == "" {
			continue
		}
		if a.GetPermission().GetScope() == pluginv1.Permission_SCOPE_CATEGORY {
			if !acl.CategoryKey(key) {
				return fmt.Errorf("action %s: %s is not a permission on categories", a.GetId(), key)
			}
			// a permission of instances is checked on one instance: the
			// request names the element (a blog, a newsletter …)
			if d, _ := perm.Lookup(key); d.Instance != "" && !strings.HasPrefix(a.GetPermission().GetCategoryParam(), "element:") {
				return fmt.Errorf("action %s: %s is a permission of instances of %s; name the instance with category_param element:<name>", a.GetId(), key, d.Instance)
			}
			continue
		}
		if d, ok := perm.Lookup(key); !ok || d.Scope != perm.Global {
			return fmt.Errorf("action %s: %s is not a known global permission", a.GetId(), key)
		}
	}
	return nil
}

// checkGrants: every confirmed grant is one the manifest asks for.
func checkGrants(mf *pluginv1.Manifest, confirmed []string) error {
	asked := map[string]bool{}
	for _, g := range mf.GetGrants() {
		asked[g.GetKey()] = true
	}
	for _, g := range confirmed {
		if !asked[g] {
			return fmt.Errorf("grant %s is not one the manifest asks for", g)
		}
	}
	return nil
}

// granted are the grants the plugin is told about in the handshake: the
// confirmed ones and its confirmed network targets.
func granted(c config.SDKDevPlugin) []string {
	out := slices.Clone(c.Grants)
	for _, t := range c.Net {
		out = append(out, "net:"+t)
	}
	sort.Strings(out)
	return out
}

// checkNet: every confirmed target is one the manifest asks for (net:…).
func checkNet(mf *pluginv1.Manifest, confirmed []string) error {
	asked := map[string]bool{}
	for _, g := range mf.GetGrants() {
		if t, ok := strings.CutPrefix(g.GetKey(), "net:"); ok {
			asked[strings.ToLower(t)] = true
		}
	}
	for _, t := range confirmed {
		if !asked[strings.ToLower(t)] {
			return fmt.Errorf("net: %s is not a target the manifest asks for (net:%s)", t, t)
		}
	}
	return nil
}

// List returns the configured plugins with their state, sorted by id
// (none for a nil manager).
func (m *Manager) List() []Info {
	if m == nil {
		return []Info{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.entries))
	for _, e := range m.entries {
		info := e.info
		info.Net = slices.Clone(e.info.Net)
		info.Actions = slices.Clone(e.info.Actions)
		if info.Actions == nil {
			info.Actions = []ActionInfo{}
		}
		// the content it keeps itself and has the policies check
		info.ContentKinds = []string{}
		for _, d := range e.manifest.GetContentKinds() {
			info.ContentKinds = append(info.ContentKinds, info.ID+"."+d.GetName())
		}
		info.UploadScanner = e.manifest.GetUploadScanner() && slices.Contains(info.Grants, GrantFilesInspect)
		info.Thumbnails = []string{}
		if slices.Contains(info.Grants, GrantFilesInspect) {
			for _, d := range e.manifest.GetThumbnails() {
				info.Thumbnails = append(info.Thumbnails, d.GetPatterns()...)
			}
		}
		info.SourceKinds = []string{}
		for _, sk := range e.manifest.GetSourceKinds() {
			info.SourceKinds = append(info.SourceKinds, MacroName(info.ID, sk.GetKind().GetName()))
		}
		info.ChatIntegrations = []string{}
		for _, d := range e.manifest.GetChatIntegrations() {
			info.ChatIntegrations = append(info.ChatIntegrations, d.GetName())
		}
		info.CalendarProviders = []string{}
		for _, d := range e.manifest.GetCalendarProviders() {
			info.CalendarProviders = append(info.CalendarProviders, d.GetName())
		}
		info.MailAddresses = []MailAddressInfo{}
		if slices.Contains(info.Grants, GrantMailInbound) {
			for _, d := range e.manifest.GetInboundMail() {
				info.MailAddresses = append(info.MailAddresses, MailAddressInfo{Address: d.GetAddress(), Labels: d.GetLabel().GetText(), MaxKB: d.GetMaxKb()})
			}
		}
		if e.plugin != nil {
			st := e.plugin.Status()
			info.Status = &st
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Stop ends every plugin (nothing for a nil manager).
func (m *Manager) Stop() {
	if m == nil {
		return
	}
	m.mu.Lock()
	entries := m.entries
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, e := range entries {
		if e.plugin != nil {
			wg.Add(1)
			safe.Go(m.log, "plugin stop", func() { defer wg.Done(); e.plugin.Stop() })
		}
	}
	wg.Wait()
}
