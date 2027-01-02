package sdkplugins

// Plugins installed from a package (plan P5c), next to those of the
// development mode: their program and manifest lie in the directory the
// package was unpacked to, their grants and network targets are the ones
// an instance administrator confirmed. Before every start the program is
// checked against its SHA-256 from MANIFEST.sha256, so a changed file on
// disk never runs.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// Installed is an SDK plugin installed from a package.
type Installed struct {
	// Program and Manifest lie in the unpacked package; Net, Grants and
	// AllowInternal are what the administrator confirmed.
	config.SDKDevPlugin
	// Package is the record of the package (sdk_packages.id); Level its
	// level of trust (official, verified, organization, unsigned).
	Package int64
	Level   string
	// ProgramSHA256 is the program's sum from MANIFEST.sha256 (hex).
	ProgramSHA256 string
}

// LoadInstalled adds the installed plugins to the loaded ones (after Load:
// the records are read once the database is ready). A plugin id that is
// already loaded (the development mode) is listed with the reason.
func (m *Manager) LoadInstalled(list []Installed) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := m.seenLocked()
	for _, it := range list {
		m.entries = append(m.entries, m.newInstalledLocked(it, seen))
	}
}

// Add loads an installed plugin while the wiki runs, and starts it when
// this process runs the plugins (the server). It is refused when the id
// is already loaded.
func (m *Manager) Add(it Installed) (Info, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// load refuses an id that is loaded already, before it registers anything
	e := m.newInstalledLocked(it, m.seenLocked())
	if e.info.Error != "" {
		return e.info, errors.New(e.info.Error)
	}
	m.entries = append(m.entries, e)
	if m.serving {
		m.startLocked(e)
	}
	return e.info, nil
}

// Remove stops a plugin installed from a package and forgets it (its
// permissions stay known until the next start of the wiki). The
// development mode's plugins stay.
func (m *Manager) Remove(id string) {
	m.mu.Lock()
	var gone *entry
	m.entries = slices.DeleteFunc(m.entries, func(e *entry) bool {
		if e.installed != nil && e.info.ID == id {
			gone = e
			return true
		}
		return false
	})
	m.mu.Unlock()
	if gone != nil && gone.plugin != nil {
		gone.plugin.Stop()
	}
}

// Loaded reports whether a plugin with the id is loaded, and whether it is
// one of the development mode.
func (m *Manager) Loaded(id string) (loaded, dev bool) {
	if m == nil {
		return false, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		if e.info.ID == id {
			return true, e.installed == nil
		}
	}
	return false, false
}

func (m *Manager) seenLocked() map[string]bool {
	seen := map[string]bool{}
	for _, e := range m.entries {
		if e.info.ID != "" {
			seen[e.info.ID] = true
		}
	}
	return seen
}

func (m *Manager) newInstalledLocked(it Installed, seen map[string]bool) *entry {
	e := &entry{conf: it.SDKDevPlugin, installed: &it, info: Info{Program: it.Program, Net: slices.Clone(it.Net), Internal: it.AllowInternal,
		Grants: slices.Clone(it.Grants), Runner: m.opts.Runner.Socket != "", Level: it.Level, Package: it.Package}}
	if err := e.load(seen, m.opts.Limits, m.opts.BodyCeiling); err != nil {
		e.info.Error = err.Error()
		m.log.Error("installed SDK plugin not usable", "package", it.Package, "err", err)
	}
	return e
}

// CheckInstalledProgram compares a program on disk with its sum from the
// package (each node of a cluster before an installation is switched on).
func CheckInstalledProgram(path, want string) error { return checkProgram(path, want) }

// checkProgram compares the program on disk with its sum from the package.
func checkProgram(path, want string) error {
	f, err := os.Open(path) // #nosec G304 -- the program of an installed package, below the wiki's storage
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("the program %s was changed after the installation (SHA-256 %s, not %s)", path, got, want)
	}
	return nil
}

// Ensure starts the plugin in this process if it does not run yet and
// waits until it runs (or ctx ends): the health check of an installation.
// In a process that does not serve the plugins (a command of the CLI) the
// plugin ends with the process; the server starts its own.
func (m *Manager) Ensure(ctx context.Context, id string) error {
	m.mu.Lock()
	for _, e := range m.entries {
		if e.info.ID == id {
			m.startLocked(e)
		}
	}
	m.mu.Unlock()
	return m.WaitRunning(ctx, id)
}
