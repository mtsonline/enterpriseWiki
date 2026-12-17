package content

import (
	"strings"
	"testing"
)

// TestResponsiveImages: images of the media library with a known size get
// width, height and the widths smaller than the image; other images, images
// of unknown size, images with a size or srcset of their own stay as they
// are; attributes stay escaped.
func TestResponsiveImages(t *testing.T) {
	ws := []int{480, 960, 1600}
	dims := imageDims{"7|0": {1200, 800}, "7|3": {700, 300}, "8|0": {300, 200}}
	for _, c := range []struct{ in, want string }{
		{`<p><img src="/api/v1/media/7/view" alt="A &#34;b&#34;"></p>`,
			`<p><img src="/api/v1/media/7/view" alt="A &#34;b&#34;" width="1200" height="800" srcset="/api/v1/media/7/view?w=480 480w, /api/v1/media/7/view?w=960 960w, /api/v1/media/7/view 1200w" sizes="(max-width: 1200px) 100vw, 1200px"></p>`},
		// a fixed version: its own size, its version in every size
		{`<img src="/api/v1/media/7/view?v=3">`,
			`<img src="/api/v1/media/7/view?v=3" width="700" height="300" srcset="/api/v1/media/7/view?v=3&amp;w=480 480w, /api/v1/media/7/view?v=3 700w" sizes="(max-width: 700px) 100vw, 700px">`},
		// smaller than every width, unknown, own size or srcset, other sources: unchanged
		{`<img src="/api/v1/media/8/view">`, `<img src="/api/v1/media/8/view">`},
		{`<img src="/api/v1/media/9/view">`, `<img src="/api/v1/media/9/view">`},
		// a width of the page ({width=N}): shown that wide, the height
		// follows (the room is kept before loading), sizes for that width
		{`<img src="/api/v1/media/7/view" width="600">`,
			`<img src="/api/v1/media/7/view" width="600" height="400" srcset="/api/v1/media/7/view?w=480 480w, /api/v1/media/7/view?w=960 960w, /api/v1/media/7/view 1200w" sizes="(max-width: 600px) 100vw, 600px">`},
		{`<img src="/api/v1/media/8/view" width="150">`, `<img src="/api/v1/media/8/view" width="150" height="100">`},
		{`<img src="/api/v1/media/8/view" height="50">`, `<img src="/api/v1/media/8/view" width="75" height="50">`},
		{`<img src="/api/v1/media/8/view" width="50" height="9">`, `<img src="/api/v1/media/8/view" width="50" height="9">`},
		{`<img src="/api/v1/media/7/view" width="x">`, `<img src="/api/v1/media/7/view" width="x">`},
		{`<img src="/api/v1/media/7/view" srcset="x 1w">`, `<img src="/api/v1/media/7/view" srcset="x 1w">`},
		{`<img src="/api/v1/files/abc">`, `<img src="/api/v1/files/abc">`},
		{`<img src="/api/v1/media/7/view?w=99">`, `<img src="/api/v1/media/7/view?w=99">`},
		{`<img src="/api/v1/media/7/view/../../x">`, `<img src="/api/v1/media/7/view/../../x">`},
	} {
		if got := responsiveImages(ws, dims, c.in); got != c.want {
			t.Errorf("\n in: %s\ngot: %s\nwant %s", c.in, got, c.want)
		}
	}
	if got := responsiveImages(nil, dims, `<img src="/api/v1/media/7/view">`); strings.Contains(got, "srcset") {
		t.Errorf("off: %s", got)
	}
	// the references: unique, with their version, bounded
	keys, ids, vers := mediaImageRefs(`<img src="/api/v1/media/7/view"><img alt="x" src="/api/v1/media/7/view"><img src="/api/v1/media/7/view?v=3"><img src="/api/v1/media/8/view">`, 2)
	if strings.Join(keys, ",") != "7|0,7|3" || len(ids) != 2 || vers[1] != 3 {
		t.Errorf("refs: %v %v %v", keys, ids, vers)
	}
}
