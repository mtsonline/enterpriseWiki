package sdkplugins

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

func encodePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestUIImagesOfManifest: pictures only for a canvas, each a picture path
// of its own name, at most maxUIImages.
func TestUIImagesOfManifest(t *testing.T) {
	canvas := func(images ...string) *pluginv1.UiContribution {
		return &pluginv1.UiContribution{Id: "draw", Way: pluginv1.UiContribution_WAY_FRAME, Asset: "ui/draw.js", Images: images}
	}
	if err := checkUIImages(canvas("ui/images/a.png", "ui/images/b-2.webp", "ui/images/c.jpg")); err != nil {
		t.Fatal(err)
	}
	many := make([]string, maxUIImages+1)
	for i := range many {
		many[i] = "ui/images/p" + strings.Repeat("x", i) + ".png"
	}
	for name, d := range map[string]*pluginv1.UiContribution{
		"an SVG":                canvas("ui/images/a.svg"),
		"outside ui/images":     canvas("ui/a.png"),
		"a path that climbs":    canvas("ui/images/../a.png"),
		"a subfolder":           canvas("ui/images/x/a.png"),
		"a name twice":          canvas("ui/images/a.png", "ui/images/a.webp"),
		"too many":              canvas(many...),
		"a view without canvas": {Id: "list", Way: pluginv1.UiContribution_WAY_REMOTE, Asset: "ui/list.js", Images: []string{"ui/images/a.png"}},
	} {
		if checkUIImages(d) == nil {
			t.Errorf("%s was not refused", name)
		}
	}
}

// TestLoadUIImages: a picture of the package is read only when its content
// is a picture of the type its name says, of at most MaxUIImageSide a side.
func TestLoadUIImages(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "ui", "images"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "ui", "images", name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 4, 3)), nil); err != nil {
		t.Fatal(err)
	}
	write("ok.png", encodePNG(t, 5, 4))
	write("photo.jpg", jpg.Bytes())
	write("fake.png", jpg.Bytes())
	write("script.png", []byte("<svg xmlns='http://www.w3.org/2000/svg'><script>x</script></svg>"))
	write("huge.png", encodePNG(t, MaxUIImageSide+1, 1))
	load := func(images ...string) (map[string]UIImage, error) {
		return loadUIImages(&pluginv1.Manifest{Ui: []*pluginv1.UiContribution{{Id: "draw", Way: pluginv1.UiContribution_WAY_FRAME, Images: images}}}, dir)
	}
	got, err := load("ui/images/ok.png", "ui/images/photo.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if p := got["ui/images/ok.png"]; p.Mime != "image/png" || p.Width != 5 || p.Height != 4 {
		t.Fatalf("the PNG: %+v", p)
	}
	if p := got["ui/images/photo.jpg"]; p.Mime != "image/jpeg" || p.Width != 4 {
		t.Fatalf("the JPEG: %+v", p)
	}
	for _, bad := range []string{"ui/images/fake.png", "ui/images/script.png", "ui/images/huge.png", "ui/images/missing.png"} {
		if _, err := load(bad); err == nil {
			t.Errorf("%s was read", bad)
		}
	}
	if _, err := CheckCanvasImage(encodePNG(t, 300, 2), 256); err == nil {
		t.Error("a file larger than the canvas was accepted")
	}
	if _, err := CheckCanvasImage([]byte("GIF89a"), 256); err == nil {
		t.Error("a GIF was accepted")
	}
	if p, err := CheckCanvasImage(encodePNG(t, 3, 2), 256); err != nil || p.Width != 3 {
		t.Errorf("a small PNG: %+v %v", p, err)
	}
}
