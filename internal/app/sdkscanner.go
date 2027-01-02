package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/storage"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Upload scanners of SDK plugins (manifest upload_scanner with the provider
// grant files.inspect confirmed at the installation; see
// internal/sdkplugins/uploadscanner.go). Every file the wiki stores
// (internal/storage, Store.PutLimited) is streamed to every scanner before
// it is kept, with its name, type, size and who uploads it:
//   - clean for every scanner: stored;
//   - infected or against a rule: refused (422 file_refused, with the
//     finding), written into the audit log;
//   - the scanner cannot tell: refused unless the administration allows
//     it for that plugin;
//   - the scanner is off, too slow (core.plugins.sdk_scan_seconds) or
//     fails: refused unless the administration allows it for that plugin.
// A refusal stores nothing.

// maxFinding is the longest finding of a scanner the wiki keeps and shows.
const maxFinding = 300

// scanUpload is the storage.ScanFunc of the site.
func (a *App) scanUpload(ctx context.Context, path string, f *storage.File) error {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	scanners := a.Instance.SDK.UploadScanners()
	if len(scanners) == 0 {
		return nil
	}
	cfg := a.Config.Get()
	head := &pluginv1.FileHead{Ref: &pluginv1.ObjectRef{Kind: "file", Id: f.Hash}, Name: f.Name, ContentType: f.Mime, Size: f.Size,
		Uploader: PluginPrincipal(identity.From(ctx))}
	for _, plugin := range scanners {
		res, err := a.scanWith(ctx, cfg, plugin, path, head)
		if err := a.scanVerdict(ctx, cfg.Plugins.SDKScanners[plugin], plugin, f, res, err); err != nil {
			return err
		}
	}
	return nil
}

// scanWith streams the file at path to one scanner within the time limit.
func (a *App) scanWith(ctx context.Context, cfg *config.Config, plugin, path string, head *pluginv1.FileHead) (*pluginv1.ScanResponse, error) {
	file, err := os.Open(path) // #nosec G304 -- the temporary file of the store, never a name from outside
	if err != nil {
		return nil, err
	}
	defer file.Close()
	tctx, cancel := context.WithTimeout(ctx, time.Duration(limits.Value(cfg, limits.SDKScanSeconds))*time.Second)
	defer cancel()
	return a.Instance.SDK.ScanFile(tctx, plugin, head, file)
}

// scanVerdict turns the answer of one scanner (or its failure) into
// storing or refusing the file, as the administration chose for it.
func (a *App) scanVerdict(ctx context.Context, opts config.ScanOptions, plugin string, f *storage.File, res *pluginv1.ScanResponse, failed error) error {
	note := func(action string, verdict, finding, engine string) {
		if err := audit.Log(ctx, a.DB, action, "file", 0, nil, map[string]any{"plugin": plugin, "file": f.Hash, "name": f.Name,
			"verdict": verdict, "finding": finding, "engine": engine}); err != nil {
			a.Log.Warn("audit log of a scan", "err", err)
		}
	}
	if failed != nil {
		a.Log.Warn("upload scanner did not answer", "plugin", plugin, "err", failed)
		if opts.AllowOnFailure {
			note("files.scan_skipped", "failed", "", "")
			return nil
		}
		return apperr.Busy("the file could not be checked for viruses right now; please try again later")
	}
	finding, engine := previewText(res.GetFinding(), maxFinding), previewText(res.GetEngine(), 100)
	if finding == "" {
		finding = "-"
	}
	switch res.GetVerdict() {
	case pluginv1.ScanResponse_VERDICT_CLEAN:
		return nil
	case pluginv1.ScanResponse_VERDICT_INFECTED:
		note("files.scan_refused", "infected", finding, engine)
		return apperr.Refused("file_refused", "the file was refused: it contains malware (%s)", finding)
	case pluginv1.ScanResponse_VERDICT_POLICY:
		note("files.scan_refused", "policy", finding, engine)
		return apperr.Refused("file_refused", "the file was refused: it breaks a rule of your organisation (%s)", finding)
	default: // unknown, or no verdict at all
		if opts.AllowUnknown {
			note("files.scan_skipped", "unknown", finding, engine)
			return nil
		}
		note("files.scan_refused", "unknown", finding, engine)
		return apperr.Refused("file_refused", "the file was refused: it could not be checked (%s)", finding)
	}
}

// ScannerView is an upload scanner of a plugin with the administration's
// choices.
type ScannerView struct {
	Plugin string `json:"plugin"`
	config.ScanOptions
}

// ScannerOf returns the choices for the upload scanner of the plugin; not
// found for a plugin without one (or without the confirmed grant).
func (a *App) ScannerOf(pluginID string) (*ScannerView, error) {
	for _, p := range a.Instance.SDK.UploadScanners() {
		if p == pluginID {
			return &ScannerView{Plugin: p, ScanOptions: a.Config.Get().Plugins.SDKScanners[p]}, nil
		}
	}
	return nil, apperr.NotFound("upload scanner of the plugin")
}

// SetScanner stores the choices for the upload scanner of the plugin.
func (a *App) SetScanner(pluginID string, o config.ScanOptions) error {
	if _, err := a.ScannerOf(pluginID); err != nil {
		return err
	}
	return a.Instance.Config.Base().Update(func(c *config.Config) error {
		if c.Plugins.SDKScanners == nil {
			c.Plugins.SDKScanners = map[string]config.ScanOptions{}
		}
		if o == (config.ScanOptions{}) {
			delete(c.Plugins.SDKScanners, pluginID)
		} else {
			c.Plugins.SDKScanners[pluginID] = o
		}
		return nil
	})
}

// ScanData runs the upload scanners over a file that is not stored (a
// file in a request to an action of an SDK plugin), as for every file the
// wiki stores: a refusal is an *apperr.Error (422 file_refused), written
// into the audit log; the uploader is the person of ctx.
func (a *App) ScanData(ctx context.Context, name, mime string, data []byte) error {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	scanners := a.Instance.SDK.UploadScanners()
	if len(scanners) == 0 {
		return nil
	}
	return a.scanData(ctx, a.Config.Get(), scanners, name, mime, data, PluginPrincipal(identity.From(ctx)))
}

// scanData writes the file to a temporary file, which the scanners read
// as a stream, and asks every scanner.
func (a *App) scanData(ctx context.Context, cfg *config.Config, scanners []string, name, mime string, data []byte, uploader *pluginv1.Principal) error {
	tmp, err := os.CreateTemp("", "ewiki-scan-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	file := &storage.File{Hash: hex.EncodeToString(sum[:]), Name: name, Mime: mime, Size: int64(len(data))}
	head := &pluginv1.FileHead{Ref: &pluginv1.ObjectRef{Kind: "file", Id: file.Hash}, Name: file.Name, ContentType: file.Mime, Size: file.Size, Uploader: uploader}
	for _, p := range scanners {
		res, err := a.scanWith(ctx, cfg, p, tmp.Name(), head)
		if err := a.scanVerdict(ctx, cfg.Plugins.SDKScanners[p], p, file, res, err); err != nil {
			return err
		}
	}
	return nil
}
