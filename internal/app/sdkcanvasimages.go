package app

import (
	"context"
	"regexp"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Pictures for the canvas of a view of way 3 (internal/sdkplugins/uiimages.go,
// plan-sdk-zeichenflaeche-bilder-technik.md). The page of the wiki asks for
// them on behalf of the script, with the person's session, and hands the
// decoded picture to the worker; the worker itself has no network. Both
// kinds need a view of way 3 the person may open. A file of the media
// library also needs the plugin's confirmed grant media.read and is read
// as the plugin's Media service reads it for the person (protected files
// only where the administration allowed them, at most
// core.plugins.sdk_media_read_mb, in the audit log): the script can read
// its pixels and send them to the plugin.

// canvasImageName is the name of a picture of a package in the address.
var canvasImageName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// canvasView finds the view of way 3 the person may open.
func (a *App) canvasView(ctx context.Context, plugin, view string) error {
	v, err := a.findView(ctx, plugin, view)
	if err != nil {
		return err
	}
	if v.Def.GetWay() != pluginv1.UiContribution_WAY_FRAME {
		return apperr.NotFound("view")
	}
	return nil
}

// CanvasImage returns a picture of the plugin's package that its manifest
// names for the view, if it is not larger than the canvas may be now.
func (a *App) CanvasImage(ctx context.Context, plugin, view, name string) (sdkplugins.UIImage, error) {
	if err := a.canvasView(ctx, plugin, view); err != nil {
		return sdkplugins.UIImage{}, err
	}
	if !canvasImageName.MatchString(name) {
		return sdkplugins.UIImage{}, apperr.NotFound("image")
	}
	img, ok := a.Instance.SDK.ViewImage(plugin, view, name)
	if !ok {
		return sdkplugins.UIImage{}, apperr.NotFound("image")
	}
	if side := int(limits.Value(a.Config.Get(), limits.SDKCanvasPx)); img.Width > side || img.Height > side {
		return sdkplugins.UIImage{}, apperr.BadRequest("the picture has %d × %d pixels; the canvas has at most %d a side (core.plugins.sdk_canvas_px)", img.Width, img.Height, side)
	}
	return img, nil
}

// CanvasMedia returns a file of the media library for the canvas of the
// view: only for a plugin with the confirmed grant media.read, only as the
// person may download it, only a PNG, JPEG or WebP picture of at most
// core.plugins.sdk_canvas_px pixels a side.
func (a *App) CanvasMedia(ctx context.Context, plugin, view string, id int64) (sdkplugins.UIImage, error) {
	if err := a.canvasView(ctx, plugin, view); err != nil {
		return sdkplugins.UIImage{}, err
	}
	if !a.Instance.SDK.CanvasReadsMedia(plugin) {
		return sdkplugins.UIImage{}, apperr.New(403, "grant_missing", "the plugin may not read files of the media library (grant media.read)")
	}
	if a.Media == nil {
		return sdkplugins.UIImage{}, apperr.NotFound("medium")
	}
	cfg := a.Config.Get()
	m, data, err := a.Media.ForPlugin(ctx, id, cfg.Plugins.SDKOptions[plugin].MediaProtected, true, limits.Bytes(cfg, limits.SDKMediaReadMB))
	if err != nil {
		return sdkplugins.UIImage{}, err
	}
	img, err := sdkplugins.CheckCanvasImage(data, int(limits.Value(cfg, limits.SDKCanvasPx)))
	if err != nil {
		return sdkplugins.UIImage{}, apperr.BadRequest("the file cannot be drawn: %s", err.Error())
	}
	if err := audit.Log(ctx, a.DB, "plugin.media.read", "media", m.ID, nil, map[string]any{"plugin": plugin, "version": m.Version, "view": view}); err != nil {
		return sdkplugins.UIImage{}, err
	}
	return img, nil
}
