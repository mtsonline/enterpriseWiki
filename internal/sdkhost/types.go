package sdkhost

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"time"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The types in this file exist on every system, so that the wiki builds
// everywhere; the host itself runs on Linux only.

// States of a plugin.
const (
	StateStarting   = "starting"
	StateRunning    = "running"
	StateDegraded   = "degraded"   // running, but reports that a part does not work
	StateRestarting = "restarting" // waiting before the next start
	StateDisabled   = "disabled"   // switched off: crashed too often or refused (Reason)
	StateStopped    = "stopped"
)

// Status is what the administration shows of a plugin.
type Status struct {
	State   string    `json:"state"`
	Reason  string    `json:"reason,omitempty"`
	Message string    `json:"message,omitempty"` // of the last Ping
	Crashes int       `json:"crashes"`
	Since   time.Time `json:"since"`
	PID     int       `json:"pid,omitempty"`
	// UID is the Linux user the plugin runs as, where the wiki knows it
	// (in the runner); OwnUser: a user of its own (--uid-range), not the
	// runner's shared one.
	UID     int    `json:"uid,omitempty"`
	OwnUser bool   `json:"own_user,omitempty"`
	SDK     string `json:"sdk,omitempty"`
	// Sandbox is how the plugin is confined: "landlock-<ABI>" (Landlock of
	// that version and the seccomp filter) or "off".
	Sandbox   string   `json:"sandbox"`
	LastLines []string `json:"last_lines,omitempty"` // of the standard error, for the reason of a crash
}

// Backend is the wiki's side of the Host service. The host has checked a
// call before it reaches the backend: the session of the process, the
// call token, the namespaces and the limits below. What only the wiki
// knows stays the backend's duty, above all the rule of the rights
// (decision of the project owner, 09.12.2026): what the plugin does
// through the host for a person needs both the person's permission and
// the grant the administrator confirmed for the plugin, else it is
// refused with an error; without a person only the confirmed grants
// count. The plugin's account (<id>@plugin) has no permissions of the wiki
// (no roles, groups or rules), only these grants. CheckPermissions is no
// action but an answer about the person of the call token (without one:
// about the plugin's account, so always "no").
type Backend interface {
	CheckPermissions(ctx context.Context, q PermissionQuery) ([]bool, error)
	// Settings returns the plugin's settings as JSON and its limits.
	Settings(ctx context.Context, pluginID, instance, site string) (string, map[string]int64, error)
	License(ctx context.Context, pluginID string) (*pluginv1.GetLicenseResponse, error)
	Status(ctx context.Context) (*pluginv1.StatusResponse, error)
	// Translate returns one text per key, in the same order.
	Translate(ctx context.Context, pluginID, site, language string, keys []*pluginv1.TranslateKey) ([]string, error)
}

// EventStore keeps the events of the plugins (the wiki's side of
// Events.Subscribe). Every method acts only on the events of pluginID.
type EventStore interface {
	// Claim hands out at most n due events, oldest first, never one of an
	// object while an older one of it is still open; each is leased until
	// its acknowledgement deadline, then due again.
	Claim(ctx context.Context, pluginID string, n int) ([]*pluginv1.Event, error)
	// Ack removes acknowledged events.
	Ack(ctx context.Context, pluginID string, ids []int64) error
	// Retry makes an event due again after wait.
	Retry(ctx context.Context, pluginID string, id int64, wait time.Duration, reason string) error
	// Wake is closed when new events may be due (it is a new channel each
	// time); the host also looks every few seconds.
	Wake() <-chan struct{}
	// MaxCredit is the most events a plugin may hold unacknowledged.
	MaxCredit() int
	// Resync returns the event types the plugin must sync again fully
	// (events removed unread); confirmed (the plugin says it did) clears
	// them and returns none.
	Resync(ctx context.Context, pluginID string, confirmed bool) ([]string, error)
}

// PeopleBackend is the wiki's side of the People service. The host has
// checked the session, the call token, the grants (users.read,
// groups.read) and the arguments; the backend applies exactly the rules
// the wiki applies to the person of the call token (who they may find,
// open and whose addresses they may see). Without a person (the plugin's
// account) it finds nobody. A person or group the caller may not see is
// reported like one that does not exist (codes.NotFound).
type PeopleBackend interface {
	// Resolve finds a person by e-mail address, handle (name@provider) or
	// reference ("ewiki:user:42").
	Resolve(ctx context.Context, q PeopleQuery, identifier string) (*pluginv1.Person, error)
	GetPerson(ctx context.Context, q PeopleQuery, id int64) (*pluginv1.Person, error)
	// ListPeople lists people the caller may find (only their reference),
	// ordered by id after the id after.
	ListPeople(ctx context.Context, q PeopleQuery, search string, after int64, size int) ([]*pluginv1.Person, error)
	GetGroup(ctx context.Context, q PeopleQuery, id int64) (*pluginv1.Group, error)
	ListGroups(ctx context.Context, q PeopleQuery, search string, after int64, size int) ([]*pluginv1.Group, error)
	ListMembers(ctx context.Context, q PeopleQuery, group, after int64, size int) ([]*pluginv1.Person, error)
	GetRole(ctx context.Context, q PeopleQuery, id int64) (*pluginv1.Role, error)
	ListRoles(ctx context.Context, q PeopleQuery, search string, after int64, size int) ([]*pluginv1.Role, error)
	ListRoleMembers(ctx context.Context, q PeopleQuery, role, after int64, size int) ([]*pluginv1.Person, error)
}

// ContentBackend reads and writes content with exactly the rights of the
// person of the call (capability content@1); what that person may not see
// answers like what does not exist.
type ContentBackend interface {
	GetElement(ctx context.Context, q ContentQuery, id int64, lang string, withBody bool) (*pluginv1.Element, error)
	// ListElements lists the elements of a category (with its
	// subcategories if recursive; only of the given types, if any), at
	// most size from offset; next is the next offset or -1 when there is
	// nothing more.
	// ListElements lists in the order of the category; with since (not
	// zero) only the elements changed after it, the newest change first.
	ListElements(ctx context.Context, q ContentQuery, category int64, recursive bool, types []string, since time.Time, offset, size int) (list []*pluginv1.Element, next int, err error)
	GetCategory(ctx context.Context, q ContentQuery, id int64) (*pluginv1.Category, error)
	// ListCategories lists the categories below parent (0: the top).
	ListCategories(ctx context.Context, q ContentQuery, parent int64) ([]*pluginv1.Category, error)
	// CreateElement creates an element as the API does (grant
	// content.write); a repetition with the same key returns the element
	// created first.
	CreateElement(ctx context.Context, q ContentQuery, in NewElement) (*pluginv1.Element, error)
	// UpdateElement saves a new revision as the API does; base is the
	// revision the plugin started from.
	UpdateElement(ctx context.Context, q ContentQuery, in ChangedElement) (*pluginv1.Element, error)
	// TrashElement moves an element to the trash as the API does.
	TrashElement(ctx context.Context, q ContentQuery, id int64) error
	// GetElementData reads the plugin's value of a key on an element the
	// person may view (grant content.read).
	GetElementData(ctx context.Context, q ContentQuery, id int64, key string) (*pluginv1.ElementData, error)
	// PutElementData writes it on an element the person may edit (grant
	// content.write): base 0 creates it, otherwise base must be the
	// current version.
	PutElementData(ctx context.Context, q ContentQuery, id int64, key, valueJSON string, base int64) (*pluginv1.ElementData, error)
	// DeleteElementData removes it from an element the person may edit.
	DeleteElementData(ctx context.Context, q ContentQuery, id int64, key string) error
	// CheckPolicies asks the content policies about content of a declared
	// content kind the person wrote and the plugin keeps itself.
	CheckPolicies(ctx context.Context, q ContentQuery, in PolicyCheck) (*pluginv1.CheckPoliciesResponse, error)
}

// PolicyCheck is content of a plugin the content policies are asked
// about (Content.CheckPolicies), checked by the host for its form.
type PolicyCheck struct {
	// Kind is the name of a content kind of the plugin (without its id).
	Kind  string
	Lang  string
	Title string
	Text  string
	// Object is the plugin's object it belongs to ("" if none), for the
	// audit log.
	Object         string
	AcceptWarnings bool
	OverrideReason string
}

// MediaBackend reads files of the media library with exactly the rights
// of the person of the call (capability media@1, grant media.read): only
// what the person may download, a protected file (view only, watermark, a
// category whose files are marked) only when the administration allowed
// it for the plugin. What the person may not see answers like what does
// not exist.
type MediaBackend interface {
	GetMedium(ctx context.Context, q ContentQuery, id int64) (*pluginv1.Medium, error)
	// ReadMedium returns the content of the current version (at most the
	// expert setting core.plugins.sdk_media_read_mb) and records the read
	// in the audit log.
	ReadMedium(ctx context.Context, q ContentQuery, id int64, maxWidth int) ([]byte, error)
}

// ContentQuery is whom a Content call acts for.
type ContentQuery struct {
	PluginID string
	// Caller is the person of the call token; the host never passes nil.
	Caller *Caller
}

// NewElement is a checked CreateElement request.
type NewElement struct {
	Type     string
	Category int64
	Lang     string // the language of the title; "" for the category's
	Title    string
	Body     []byte // JSON; nil for the type's empty body
	Tags     []string
	Key      string // idempotency key; "" for none
}

// ChangedElement is a checked UpdateElement request; nil fields keep
// their value.
type ChangedElement struct {
	ID      int64
	Base    int64
	Lang    string // the language of the title; "" for the original language
	Title   *string
	Body    []byte // JSON; nil keeps the body
	Tags    []string
	SetTags bool
	Comment string
}

// PeopleQuery is whom a People call acts for and what the plugin may see.
type PeopleQuery struct {
	PluginID string
	// Caller is the person of the call token; nil is the plugin's account.
	Caller *Caller
	// Emails: the administrator confirmed emails.read; without it no
	// address leaves the wiki, and none is searched for.
	Emails bool
	// Groups: the administrator confirmed groups.read (groups of a person).
	Groups bool
}

// PersonDataBackend keeps an SDK plugin's own data about a person
// (manifest: person_data): one JSON value per plugin, person and key on
// the site of the call, checked against the key's schema. A plugin reaches
// only the data of the person of the call.
type PersonDataBackend interface {
	GetPersonData(ctx context.Context, q PeopleQuery, person *pluginv1.PersonRef, key string) (*pluginv1.PersonData, error)
	// PutPersonData writes a value: base 0 creates it, otherwise base must
	// be the version stored (a conflict answers Aborted).
	PutPersonData(ctx context.Context, q PeopleQuery, person *pluginv1.PersonRef, key, valueJSON string, base int64) (*pluginv1.PersonData, error)
}

// ConnectionsBackend keeps the connections of SDK plugins to other
// services (manifest: connections). The credentials never leave the
// wiki: the plugin learns the state of a connection, and the outgoing
// proxy gets the credential for one request (Credential).
type ConnectionsBackend interface {
	GetConnection(ctx context.Context, q ConnectionQuery, name string, instance bool) (*pluginv1.Connection, error)
	// StartConnect returns the address of the wiki's page where the
	// person of the call agrees to connect (OAuth 2.0); afterwards the
	// person returns to returnPath.
	StartConnect(ctx context.Context, q ConnectionQuery, name, returnPath string, scopes []string) (string, error)
	Disconnect(ctx context.Context, q ConnectionQuery, name string, instance bool) error
	// Credential is what the proxy adds to a request of the plugin to
	// host:port with the connection name (of the person of the call, or
	// of the instance), renewed if it expired; ErrNotConnected,
	// ErrConnectionExpired and ErrNotAllowedHere say why there is none.
	Credential(ctx context.Context, q ConnectionQuery, name string, instance bool, host, port string) (*Credential, error)
	// ResolveAccount returns the person of an account at the service and
	// the call to act for them (only reading), for a call of an inbound
	// endpoint of a plugin with chat services; ErrNotConnected when there
	// is none it may act for, whatever the reason.
	ResolveAccount(ctx context.Context, q ConnectionQuery, name, account string) (*pluginv1.PersonRef, *Call, error)
	// RequestConfirmation keeps a change the person of the call asked for
	// in chat and returns where the person confirms it in the wiki.
	RequestConfirmation(ctx context.Context, q ConnectionQuery, req *pluginv1.RequestConfirmationRequest) (*pluginv1.RequestConfirmationResponse, error)
}

// ConnectionQuery: the plugin and whom its call acts for (nil: the
// plugin's account, which reaches only connections of the instance).
type ConnectionQuery struct {
	PluginID string
	Caller   *Caller
}

// Credential is added to one request of a plugin: the header and its
// value, and the certificates the service must chain up to.
type Credential struct {
	Header, Value string
	Roots         *x509.CertPool
}

// The reasons the proxy has no credential for a request.
var (
	ErrNotConnected      = errors.New("not connected")
	ErrConnectionExpired = errors.New("the connection expired; connect again")
	ErrNotAllowedHere    = errors.New("the connection is not for this request")
)

// PermissionQuery asks for permissions on behalf of a plugin.
type PermissionQuery struct {
	PluginID string
	// Caller is whom the call acts for (its call token); nil means the
	// plugin account.
	Caller *Caller
	Checks []*pluginv1.CheckPermissionRequest
}

// Caller is whom a call of the plugin to the host acts for: the person
// and site of a request, and the wiki's own record of the identity
// (Call.Identity), handed back unchanged.
type Caller struct {
	Principal *pluginv1.Principal
	Site      string
	Identity  any
}

// Spec is what the host needs to run a plugin.
type Spec struct {
	ID      string
	Version string
	// Binary is the absolute path of the plugin's program.
	Binary string
	// ManifestSHA256 is the SHA-256 of the installed manifest; the plugin
	// must report the same.
	ManifestSHA256 []byte
	// Dir is the plugin's own directory (sockets, working directory); it
	// is made with 0700 if it does not exist.
	Dir string
	// HostVersion is told to the plugin in Start (for its logs).
	HostVersion string
	Limits      Limits
	// Backend answers the plugin's calls to the Host service once the
	// host checked them; nil answers them with "unimplemented".
	Backend Backend
	// People answers the People service (nil: "unimplemented").
	People PeopleBackend
	// PersonData keeps the plugin's own data about people (People service,
	// Get/PutPersonData; nil: not offered).
	PersonData PersonDataBackend
	// Connections keeps the plugin's connections to other services and
	// gives the outgoing proxy their credentials (nil: not offered).
	Connections ConnectionsBackend
	// Content answers the plugin's calls to the Content service (nil: not
	// offered).
	Content ContentBackend
	// Media reads the wiki's media for the person of a call (media@1).
	Media MediaBackend
	// Mandates keeps the plugin's mandates to act later for a person
	// (mandates@1).
	Mandates MandatesBackend
	// Files keeps the plugin's own file area (files@1; nil: not offered).
	Files FilesBackend
	// Events serves Events.Subscribe (nil: the plugin gets no events).
	Events EventStore
	// Sandbox confines the plugin's process (see sandbox.go).
	Sandbox Sandbox
	// Net is what the plugin may reach through the host's proxy (see
	// netproxy.go); nothing when empty.
	Net Net
	// Granted are the grants the administrator confirmed (net:… included),
	// told to the plugin in the handshake.
	Granted []string
	// Spawner starts the plugin's process; nil starts it from this
	// process (LocalSpawner).
	Spawner Spawner
	// Group: the plugin runs as another user of the wiki's group (a
	// runner in a service of its own). Its directory and the sockets are
	// then for the group too (2770, 0660) instead of only the wiki's user.
	Group bool
	// Database is the plugin's own database schema (manifest: database);
	// nil: the plugin has none.
	Database Database
}

// Database gives a plugin its own database schema. Before each run the
// host calls Prepare (create the role and schema if needed, run the
// migrations of the package); then Serve answers the plugin's
// connections on a socket of the run, whose peer the host has already
// checked.
type Database interface {
	// Prepare readies the schema. An error wrapping ErrSpawnRefused (such
	// as a migration that fails) switches the plugin off; any other is
	// tried again with the next run.
	Prepare(ctx context.Context) error
	// Serve answers connections on lis until it is closed; each
	// connection must give token as its password. It returns at once.
	Serve(lis net.Listener, token string)
}

// Limits of one plugin (the values come from the expert settings).
type Limits struct {
	OpenFiles     uint64        // rlimit of open files
	MemoryBytes   uint64        // rlimit of the data segment (heap, writable mappings); 0: none
	FileBytes     uint64        // rlimit of the size of one file it writes; 0: none
	Processes     uint64        // rlimit of the processes and threads of its Linux user; 0: none
	MaxMessage    int           // bytes of one message
	MaxConcurrent int           // calls of the host to the plugin at the same time
	CallTimeout   time.Duration // time of one call
	StartTimeout  time.Duration // from the start of the process to a finished Start
	PingInterval  time.Duration
	PingTimeout   time.Duration
	PingFailures  int           // missed signs of life in a row before a restart
	StopGrace     time.Duration // time for Stop and the end of the process
	MaxCrashes    int           // crashes within CrashWindow before the plugin is switched off
	CrashWindow   time.Duration
	BackoffMin    time.Duration // wait before the first restart; doubles up to BackoffMax
	BackoffMax    time.Duration
	CallTokenTTL  time.Duration // longest life of a call token
}

// DefaultLimits are the defaults of the expert settings.
func DefaultLimits() Limits {
	return Limits{OpenFiles: 1024, MemoryBytes: 1 << 30, FileBytes: 1 << 30, Processes: 4096, MaxMessage: plugin.MaxMessage, MaxConcurrent: 32, CallTimeout: 30 * time.Second,
		StartTimeout: 30 * time.Second, PingInterval: 10 * time.Second, PingTimeout: 5 * time.Second, PingFailures: 3,
		StopGrace: 10 * time.Second, MaxCrashes: 5, CrashWindow: 10 * time.Minute, BackoffMin: time.Second, BackoffMax: 2 * time.Minute,
		CallTokenTTL: 5 * time.Minute}
}

// Sandbox says how plugins are confined.
type Sandbox struct {
	// Launcher is the program that implements SandboxMain (the wiki's own
	// program).
	Launcher string
	// Off starts plugins without Landlock. Only for kernels without it,
	// set in config.yaml by the operator, and shown in the status.
	Off bool
}

// Net is what a plugin may reach.
type Net struct {
	// Targets are "host" or "host:port"; without a port only 443.
	Targets []string
	// AllowInternal also allows private, loopback and link-local
	// addresses (for servers in the own network, confirmed by the
	// administrator).
	AllowInternal bool
}

// Call is a request the wiki has checked and hands to the plugin.
type Call struct {
	RequestID string
	Principal *pluginv1.Principal
	Site      string
	// SiteURL is the address of the site (its base URL), for links the
	// plugin puts into e-mails.
	SiteURL  string
	Language string
	ActionID string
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
	// PassHeaders are further request headers for the plugin (an inbound
	// endpoint's pass_headers, checked by the manifest check).
	PassHeaders []string
	// FormPage is the page of the block of a public form (nil elsewhere).
	FormPage *pluginv1.FormPage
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

// ErrSpawnRefused marks a start a spawner will never make (a program it
// may not run, a limit out of range): the host switches the plugin off. A
// spawner that is only out of reach for a moment returns another error,
// and the host tries again with its waits.
var ErrSpawnRefused = errors.New("start refused")

// A Spawner starts the process of a plugin. The host keeps everything
// that concerns rights and data (its sockets, the start secret, the
// proxy, restarts); a spawner only starts the process in its sandbox,
// ends it and reports its end. The local spawner starts it from the
// wiki's own process (development mode, tests); a runner in a service
// of its own (another Linux user, no network) is another spawner.
type Spawner interface {
	// Sandbox says how its plugins are confined ("landlock-<ABI>" or
	// "off"), or why it cannot start them confined as asked.
	Sandbox(s Sandbox) (string, error)
	Spawn(s SpawnSpec) (Process, error)
}

// SpawnSpec is what a spawner needs to start one run of a plugin.
type SpawnSpec struct {
	ID string
	// Binary is the plugin's program; Dir its own directory (working
	// directory, HOME, TMPDIR, the only place it may write).
	Binary, Dir string
	Sandbox     Sandbox
	Limits      Limits
	// User, if set, is the Linux user the process runs as, with the
	// group of the same number and no other groups (a runner with
	// --uid-range; it needs CAP_SETUID and CAP_SETGID). Nil: the
	// spawner's own user.
	User *ProcessUser
}

// ProcessUser is the user and group of a plugin's process.
type ProcessUser struct {
	UID, GID int
	// Keeper is the runner's own user: it may reach the plugin's
	// directory (never the sockets of a run), to hand over files it
	// owned before the plugin had a user of its own; 0: none.
	Keeper int
}

// Peer names the process at the other end of a socket, as the kernel
// reports it (SO_PEERCRED). With a PID, exactly that process; without one
// (the plugin runs in another container, whose processes the host cannot
// see), any process of the user UID. The start secret and the session
// then tell the run apart. Neither known: nobody.
type Peer struct {
	PID int
	UID int // -1: unknown
}

// A Process is one run of a plugin's program.
type Process interface {
	// Stdin is the plugin's standard input: the host writes the start
	// message into it and closes it to end the plugin.
	Stdin() io.WriteCloser
	// Exited delivers the end of the process, once.
	Exited() <-chan error
	// Kill ends the process and what it started, and waits for its end.
	Kill()
	// Peer is who may be at the other end of the host's and the plugin's
	// sockets (see peer.go).
	Peer() Peer
	// LastLines are the last lines of its output.
	LastLines() []string
}
