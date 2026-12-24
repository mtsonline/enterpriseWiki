// Package contract is what the server and the check of SDK plugins
// (internal/sdkverify) exchange: the server starts its own program with
// Arg first, writes an Input as JSON to its standard input and reads a
// Result as JSON from its standard output. It lets the server start the
// check without importing it (the check builds a whole wiki of its own).
package contract

// Arg is the first argument with which the server starts its own program
// as the check (sdkverify.Main).
const Arg = "__ewiki-sdk-verify"

// Input is what the server hands to the check.
type Input struct {
	// DatabaseURL is the wiki's database (its user may create databases,
	// as for the databases of plugins); the check makes one of its own on
	// the same server and drops it at the end.
	DatabaseURL string `json:"database_url"`
	// The plugin: its program and manifest, and the grants confirmed for
	// it (it gets no network targets in the check).
	PluginID string   `json:"plugin_id"`
	Program  string   `json:"program"`
	Manifest string   `json:"manifest"`
	Grants   []string `json:"grants"`
	// SandboxOff as plugins.sandbox: off of the wiki.
	SandboxOff bool `json:"sandbox_off"`
	// Runner: the wiki's runner of SDK plugins (plugins.runner); empty:
	// the check starts the plugin itself. With a runner, the plugin runs
	// in the directory of the check <data>/.verify/<Token>/<plugin-id>.
	Runner Runner `json:"runner"`
	Token  string `json:"token"`
	// Previous: the installed version an update replaces. When the update
	// brings migrations of the plugin's own database that the installed
	// version lacks, the check runs the installed version's examples on
	// the migrated data afterwards (going back after migrations, plan P5e).
	Previous *Previous `json:"previous,omitempty"`
}

// Previous is the installed version of a plugin: its program and
// manifest (in its unpacked package) and the grants confirmed for it.
type Previous struct {
	Program  string   `json:"program"`
	Manifest string   `json:"manifest"`
	Grants   []string `json:"grants"`
}

// Migration is a migration of a plugin's own database.
type Migration struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	Sum     string `json:"sum"`
}

// Rollback is whether the installed version runs on the data the update
// migrated: its examples on the API and the command line, as for the update.
type Rollback struct {
	Passed bool `json:"passed"`
	// Migrations are those of the update the installed version lacks;
	// going back tolerates exactly these.
	Migrations []Migration `json:"migrations"`
	Checks     []Check     `json:"checks"`
}

// Runner is plugins.runner of the wiki.
type Runner struct {
	Socket     string `json:"socket"`
	SecretFile string `json:"secret_file"`
	Data       string `json:"data"`
	Programs   string `json:"programs"`
}

// State of one check.
const (
	Passed     = "passed"
	Failed     = "failed"
	NotChecked = "not_checked"
)

// Codes of known findings.
const (
	CodeNoExample    = "no_example"    // the action has no example
	CodeNeedsSystem  = "needs_system"  // the example needs another system (Detail names it)
	CodeNoStart      = "no_start"      // the plugin did not start
	CodeNoUpload     = "no_upload"     // the command line of plugins sends no uploads yet
	CodeInbound      = "inbound"       // an inbound endpoint: only another system calls it, signed
	CodeInvalidInput = "invalid_input" // inputs the schemas forbid; never a 5xx (Detail: how many, or what failed)
)

// Check is the result of one example on one way, or of an action.
type Check struct {
	Action  string `json:"action"`
	Example string `json:"example,omitempty"`
	Way     string `json:"way,omitempty"` // api or cli
	State   string `json:"state"`
	// Code names known findings for the interface (CodeNoExample, ...);
	// Detail is the technical detail, as the check saw it.
	Code   string `json:"code,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Result is the outcome: Passed when no check failed.
type Result struct {
	Passed bool    `json:"passed"`
	Checks []Check `json:"checks"`
	Error  string  `json:"error,omitempty"`
	// Rollback: only for an update with migrations whose own check passed;
	// it does not decide whether the update may be installed.
	Rollback *Rollback `json:"rollback,omitempty"`
}

// ProbeArg is the first argument with which an update script starts the
// new program of the wiki to check the installed plugins with it before
// switching over (sdkverify.ProbeMain).
const ProbeArg = "__ewiki-sdk-probe"

// ProbeFile is the name of the file below the storage path in which the
// probe leaves its result for the new wiki to keep with the packages.
const ProbeFile = "sdk-probe.json"

// Probe is the result of the probe before an update of the wiki: every
// installed plugin, checked by the new program.
type Probe struct {
	// Version and Commit of the program that probed (the new wiki).
	Version string   `json:"version"`
	Commit  string   `json:"commit"`
	At      string   `json:"at"` // RFC 3339
	Passed  bool     `json:"passed"`
	Plugins []Probed `json:"plugins"`
}

// Probed is one installed package as the probe checked it.
type Probed struct {
	PackageID int64    `json:"package_id"`
	PluginID  string   `json:"plugin_id"`
	Version   string   `json:"version"`
	SHA256    string   `json:"sha256"`
	Grants    []string `json:"grants"`
	Result    *Result  `json:"result"`
}
