package app

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckPreview: only PNG and WebP as stated, within the limits; the
// picture is made anew and scaled down; the text is plain text.
func TestCheckPreview(t *testing.T) {
	encode := func(w, h int, f func(*bytes.Buffer, image.Image) error) []byte {
		var b bytes.Buffer
		if err := f(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	pngOf := func(w, h int) []byte {
		return encode(w, h, func(b *bytes.Buffer, i image.Image) error { return png.Encode(b, i) })
	}
	jpg := encode(10, 10, func(b *bytes.Buffer, i image.Image) error { return jpeg.Encode(b, i, nil) })
	answer := func(ct string, data []byte, text string) *pluginv1.ThumbnailResponse {
		return &pluginv1.ThumbnailResponse{Picture: &pluginv1.FileData{ContentType: ct, Data: data}, Text: text}
	}

	p, err := checkPreview(answer("image/png", pngOf(2048, 512), "a\x00b\n\tc  d\u200b"))
	if err != nil {
		t.Fatal(err)
	}
	if p.width != maxPreviewSide || p.height != 256 || p.text != "a b c d\u200b" {
		t.Fatalf("scaled %dx%d, text %q", p.width, p.height, p.text)
	}
	if img, err := png.Decode(bytes.NewReader(p.picture)); err != nil || img.Bounds().Dx() != maxPreviewSide {
		t.Fatalf("made anew: %v", err)
	}
	for name, c := range map[string]struct {
		res  *pluginv1.ThumbnailResponse
		want string
	}{
		"jpeg":          {answer("image/jpeg", jpg, ""), "PNG or WebP"},
		"jpeg as png":   {answer("image/png", jpg, ""), "not image/png as stated"},
		"no picture":    {answer("image/png", []byte("not a picture"), ""), "cannot be read"},
		"too large":     {answer("image/png", make([]byte, maxPreviewBytes+1), ""), "larger than"},
		"svg":           {answer("image/svg+xml", []byte("<svg/>"), ""), "PNG or WebP"},
		"nothing":       {&pluginv1.ThumbnailResponse{}, "neither a picture nor text"},
		"only controls": {&pluginv1.ThumbnailResponse{Text: "\x00\x01"}, "neither a picture nor text"},
	} {
		if _, err := checkPreview(c.res); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	if p, err := checkPreview(&pluginv1.ThumbnailResponse{Text: strings.Repeat("x", 2<<20)}); err != nil || len(p.text) > 1<<20 || p.picture != nil {
		t.Fatalf("text only, cut: %d %v", len(p.text), err)
	}
}
