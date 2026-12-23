package sdkplugins

import (
	"bytes"
	"fmt"
	"image"
	_ "image/jpeg" // dimensions of pictures of a canvas
	_ "image/png"  // dimensions of pictures of a canvas
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	_ "golang.org/x/image/webp" // dimensions of pictures of a canvas

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Pictures on the canvas of a view of way 3 (decision of the project
// owner, 16.12.2026; plan-sdk-zeichenflaeche-bilder-technik.md): the script
// draws only pictures that come through the wiki, never from the network
// (its worker has none). Two sources:
//   - pictures of the plugin's package, which its manifest names for the
//     view (ui: images, files ui/images/<name>.png, .jpg or .webp), checked
//     and read when the plugin is loaded;
//   - files of the media library, only for a plugin with the confirmed
//     grant media.read and only as the person may download them: the
//     script can read the pixels and send them to its plugin with an
//     action, so it gets no picture the plugin could not read itself.
// No SVG: it can hold scripts and links to other servers.

// UIImage is a picture of a package for the canvas of a view.
type UIImage struct {
	Data   []byte
	Mime   string
	Width  int
	Height int
}

var uiImageRe = regexp.MustCompile(`^ui/images/([a-z0-9][a-z0-9-]{0,40})\.(png|jpg|webp)$`)

// Limits of the pictures of a view: how many, the bytes of one, and the
// longest side (the largest canvas the expert setting
// core.plugins.sdk_canvas_px allows; the current setting is checked when a
// picture is delivered).
const (
	maxUIImages    = 16
	maxUIImage     = 2 << 20
	MaxUIImageSide = 8192
)

// imageMimes are the types of pictures a canvas draws, by file extension.
var imageMimes = map[string]string{"png": "image/png", "jpg": "image/jpeg", "webp": "image/webp"}

// formatMimes are the same types by the name of the decoder (package image).
var formatMimes = map[string]string{"png": "image/png", "jpeg": "image/jpeg", "webp": "image/webp"}

// ImageName is the name of a picture of a package ("ui/images/logo.png":
// "logo"); "" for an invalid path.
func ImageName(path string) string {
	m := uiImageRe.FindStringSubmatch(path)
	if m == nil {
		return ""
	}
	return m[1]
}

// UIImages are the pictures of canvases a manifest names (ui: images).
func UIImages(mf *pluginv1.Manifest) []string {
	var out []string
	for _, d := range mf.GetUi() {
		out = append(out, d.GetImages()...)
	}
	return out
}

// checkUIImages: pictures only for a canvas (way 3), each a valid path,
// each name once, at most maxUIImages.
func checkUIImages(d *pluginv1.UiContribution) error {
	imgs := d.GetImages()
	switch {
	case len(imgs) == 0:
		return nil
	case d.GetWay() != pluginv1.UiContribution_WAY_FRAME:
		return fmt.Errorf("ui %s: images only for a canvas (WAY_FRAME)", d.GetId())
	case len(imgs) > maxUIImages:
		return fmt.Errorf("ui %s: at most %d images", d.GetId(), maxUIImages)
	}
	seen := map[string]bool{}
	for _, p := range imgs {
		n := ImageName(p)
		if n == "" {
			return fmt.Errorf("ui %s: the image %q is not ui/images/<name>.png, .jpg or .webp", d.GetId(), p)
		}
		if seen[n] {
			return fmt.Errorf("ui %s: the image name %q is there twice", d.GetId(), n)
		}
		seen[n] = true
	}
	return nil
}

// loadUIImages reads the pictures of the views below the plugin's
// directory (dir): each a regular file of at most maxUIImage whose content
// is a picture of the type its extension names, of at most MaxUIImageSide
// pixels a side. Keyed by package path.
func loadUIImages(mf *pluginv1.Manifest, dir string) (map[string]UIImage, error) {
	out := map[string]UIImage{}
	for _, d := range mf.GetUi() {
		for _, p := range d.GetImages() {
			if _, ok := out[p]; ok {
				continue
			}
			m := uiImageRe.FindStringSubmatch(p)
			if m == nil { // checked before; the path is built from it
				return nil, fmt.Errorf("ui %s: the image %q is not valid", d.GetId(), p)
			}
			img, err := readUIImage(filepath.Join(dir, filepath.FromSlash(p)), imageMimes[m[2]])
			if err != nil {
				return nil, fmt.Errorf("ui %s: %s: %w", d.GetId(), p, err)
			}
			out[p] = img
		}
	}
	return out, nil
}

// readUIImage reads and checks one picture of a package.
func readUIImage(path, mime string) (UIImage, error) {
	st, err := os.Lstat(path) // #nosec G703 -- a checked image path (ui/images/<name>.<ext>) below the plugin's directory
	switch {
	case err != nil:
		return UIImage{}, err
	case !st.Mode().IsRegular():
		return UIImage{}, fmt.Errorf("not a file")
	case st.Size() > maxUIImage:
		return UIImage{}, fmt.Errorf("larger than %d MB", maxUIImage>>20)
	}
	b, err := os.ReadFile(path) // #nosec G304 G703 -- a checked image path below the plugin's directory, a regular file
	if err != nil {
		return UIImage{}, err
	}
	return checkImage(b, mime)
}

// checkImage checks that b is a picture of type mime (by its content, not
// only its name) and returns it with its size.
func checkImage(b []byte, mime string) (UIImage, error) {
	if got := http.DetectContentType(b); got != mime {
		return UIImage{}, fmt.Errorf("the content is %s, not %s", strings.TrimSuffix(got, "; charset=utf-8"), mime)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	switch {
	case err != nil:
		return UIImage{}, fmt.Errorf("not a readable picture: %w", err)
	case formatMimes[format] != mime:
		return UIImage{}, fmt.Errorf("the picture is %s, not %s", format, mime)
	case cfg.Width < 1 || cfg.Height < 1 || cfg.Width > MaxUIImageSide || cfg.Height > MaxUIImageSide:
		return UIImage{}, fmt.Errorf("%d × %d pixels; at most %d a side", cfg.Width, cfg.Height, MaxUIImageSide)
	}
	return UIImage{Data: b, Mime: mime, Width: cfg.Width, Height: cfg.Height}, nil
}

// ViewImage returns the picture name of the view of way 3 of a usable
// plugin, if its manifest names it for that view.
func (m *Manager) ViewImage(pluginID, view, name string) (UIImage, bool) {
	if m == nil {
		return UIImage{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		if e.info.ID != pluginID || e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetUi() {
			if d.GetId() != view || d.GetWay() != pluginv1.UiContribution_WAY_FRAME {
				continue
			}
			for _, p := range d.GetImages() {
				if ImageName(p) == name {
					img, ok := e.uiImages[p]
					return img, ok
				}
			}
		}
	}
	return UIImage{}, false
}

// CanvasReadsMedia reports whether the canvas of a usable plugin may draw
// files of the media library: only with the confirmed grant media.read.
func (m *Manager) CanvasReadsMedia(pluginID string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.entries, func(e *entry) bool {
		return e.info.ID == pluginID && e.info.Error == "" && e.manifest != nil && slices.Contains(e.info.Grants, sdkhost.GrantMediaRead)
	})
}

// CheckCanvasImage checks a file of the media library before a canvas
// draws it: a picture (PNG, JPEG or WebP by its content) of at most side
// pixels a side.
func CheckCanvasImage(b []byte, side int) (UIImage, error) {
	mime := http.DetectContentType(b)
	if !slices.Contains([]string{"image/png", "image/jpeg", "image/webp"}, mime) {
		return UIImage{}, fmt.Errorf("only PNG, JPEG and WebP pictures can be drawn")
	}
	img, err := checkImage(b, mime)
	if err != nil {
		return UIImage{}, err
	}
	if img.Width > side || img.Height > side {
		return UIImage{}, fmt.Errorf("%d × %d pixels; at most %d a side (core.plugins.sdk_canvas_px)", img.Width, img.Height, side)
	}
	return img, nil
}
