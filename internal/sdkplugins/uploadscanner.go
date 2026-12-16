package sdkplugins

import (
	"context"
	"fmt"
	"io"
	"slices"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Upload scanners of SDK plugins (manifest: upload_scanner, serves
// UploadScanner): a check of every file before the wiki stores it (virus
// scanner, rules of the organisation). A scanner sees every file, so it
// needs the provider grant files.inspect, which the administration
// confirms when it installs the plugin (decision of the project owner of
// 16.12.2026). The wiki streams the file and refuses it unless every
// scanner finds it clean; what happens when a scanner does not answer or
// cannot tell, the administration chooses (internal/app/sdkscanner.go).

// ServesUploadScanner is the extension service of upload scanners.
const ServesUploadScanner = "UploadScanner"

// GrantFilesInspect is the provider grant an upload scanner needs.
const GrantFilesInspect = "files.inspect"

// checkUploadScanner: upload_scanner needs serves UploadScanner and the
// grant files.inspect in the manifest, and the other way round.
func checkUploadScanner(mf *pluginv1.Manifest) error {
	serves := slices.Contains(mf.GetServes(), ServesUploadScanner)
	switch {
	case mf.GetUploadScanner() && !serves:
		return fmt.Errorf("upload_scanner needs serves: [%s]", ServesUploadScanner)
	case serves && !mf.GetUploadScanner():
		return fmt.Errorf("serves %s needs upload_scanner: true", ServesUploadScanner)
	case mf.GetUploadScanner() && !slices.ContainsFunc(mf.GetGrants(), func(g *pluginv1.Grant) bool { return g.GetKey() == GrantFilesInspect }):
		return fmt.Errorf("upload_scanner needs the grant %s (it receives every file before it is stored)", GrantFilesInspect)
	}
	return nil
}

// UploadScanners lists the usable plugins that check files: upload_scanner
// with the grant files.inspect confirmed.
func (m *Manager) UploadScanners() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil || !e.manifest.GetUploadScanner() || !slices.Contains(e.info.Grants, GrantFilesInspect) {
			continue
		}
		out = append(out, e.info.ID)
	}
	return out
}

// ScanFile streams a file to the plugin for its verdict, starting it if
// needed; the deadline of ctx applies.
func (m *Manager) ScanFile(ctx context.Context, pluginID string, head *pluginv1.FileHead, r io.Reader) (*pluginv1.ScanResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.ScanFile(ctx, head, r)
}
