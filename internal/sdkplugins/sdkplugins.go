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
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/mtsonline/enterprisewiki/internal/config"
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
	// Error is why the plugin was not started (an invalid manifest, a
	// target its manifest does not ask for, ...); empty when it runs.
	Error  string          `json:"error,omitempty"`
	Status *sdkhost.Status `json:"status,omitempty"`
}

// entry is one configured plugin.
type entry struct {
	info     Info
	manifest *pluginv1.Manifest
	plugin   runner
}

// runner is a started plugin (sdkhost.Plugin on Linux).
type runner interface {
	Status() sdkhost.Status
	Stop()
}

// Manager starts, lists and stops the SDK plugins of an instance.
type Manager struct {
	log *slog.Logger

	mu      sync.Mutex
	entries []*entry
	started bool
}

// New makes a manager; nothing starts before Start.
func New(log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	return &Manager{log: log.With("area", "sdk-plugins")}
}

// Options of Start.
type Options struct {
	// Dir is where each plugin gets its own directory (<Dir>/<plugin-id>).
	Dir string
	// Launcher is the wiki's own program, which confines a plugin
	// (sdkhost.SandboxMain).
	Launcher string
	// Backend answers the plugins' calls to the Host service.
	Backend sdkhost.Backend
	// HostVersion is told to the plugins.
	HostVersion string
}

// Start reads the configured plugins and starts every one whose manifest
// and settings are valid. A plugin that cannot start is listed with the
// reason; the wiki starts anyway.
func (m *Manager) Start(list []config.SDKDevPlugin, o Options) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.started {
		return
	}
	m.started = true
	seen := map[string]bool{}
	for _, c := range list {
		e := &entry{info: Info{Dev: true, Program: c.Program, Net: slices.Clone(c.Net), Internal: c.AllowInternal}}
		m.entries = append(m.entries, e)
		if err := m.startOne(e, c, o, seen); err != nil {
			e.info.Error = err.Error()
			m.log.Error("SDK plugin not started", "program", c.Program, "err", err)
		}
	}
}

func (m *Manager) startOne(e *entry, c config.SDKDevPlugin, o Options, seen map[string]bool) error {
	raw, err := os.ReadFile(c.Manifest) // #nosec G304 -- a path from config.yaml
	if err != nil {
		return fmt.Errorf("manifest: %w", err)
	}
	mf, err := manifest.Load(raw)
	if err != nil {
		return err
	}
	e.manifest = mf
	e.info.ID, e.info.Version, e.info.Name = mf.GetId(), mf.GetVersion(), mf.GetName().GetText()
	if seen[mf.GetId()] {
		return fmt.Errorf("the plugin %s is configured twice", mf.GetId())
	}
	seen[mf.GetId()] = true
	if err := checkNet(mf, c.Net); err != nil {
		return err
	}
	if st, err := os.Stat(c.Program); err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("program %s: not an executable file", c.Program)
	}
	if o.Dir == "" || !filepath.IsAbs(o.Dir) {
		return errors.New("no directory for SDK plugins")
	}
	sum := sha256.Sum256(raw)
	p, err := start(sdkhost.Spec{
		ID: mf.GetId(), Version: mf.GetVersion(), Binary: c.Program, ManifestSHA256: sum[:],
		Dir: filepath.Join(o.Dir, mf.GetId()), HostVersion: o.HostVersion, Backend: o.Backend,
		Sandbox: sdkhost.Sandbox{Launcher: o.Launcher},
		Net:     sdkhost.Net{Targets: slices.Clone(c.Net), AllowInternal: c.AllowInternal},
	}, m.log)
	if err != nil {
		return err
	}
	e.plugin = p
	m.log.Warn("SDK plugin started in the development mode, without a signature check", "plugin", mf.GetId(), "program", c.Program)
	return nil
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

// List returns the configured plugins with their state, sorted by id.
func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.entries))
	for _, e := range m.entries {
		info := e.info
		info.Net = slices.Clone(e.info.Net)
		if e.plugin != nil {
			st := e.plugin.Status()
			info.Status = &st
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Stop ends every plugin.
func (m *Manager) Stop() {
	m.mu.Lock()
	entries := m.entries
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, e := range entries {
		if e.plugin != nil {
			wg.Add(1)
			go func() { defer wg.Done(); e.plugin.Stop() }()
		}
	}
	wg.Wait()
}
