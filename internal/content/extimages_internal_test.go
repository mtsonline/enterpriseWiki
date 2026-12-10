package content

import (
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestExternalImages: images of the wiki and of allowed servers stay;
// others become a note with a link (no request to their server); all
// servers when allowed.
func TestExternalImages(t *testing.T) {
	cfg := &config.Config{}
	cfg.Media.ImageAllow = []string{"https://img.example.com"}
	in := `<p>a <img src="/api/v1/media/3/view" alt="own"> b <img src="https://img.example.com/x.png" alt="allowed">` +
		` c <img src="https://tracker.example.net/p.gif?u=1" alt="Logo & more"> d <img src="//cdn.example.org/y.png">` +
		` e <img src="http://img.example.com/x.png"> f <img src="data:image/png;base64,AAAA"> g <img src="/z.png" srcset="https://evil.example.net/z.png 2x"></p>`
	out := externalImages(cfg, in, "de")
	for _, want := range []string{`<img src="/api/v1/media/3/view" alt="own">`, `<img src="https://img.example.com/x.png" alt="allowed">`, `<img src="data:image/png;base64,AAAA">`,
		`Externes Bild nicht angezeigt (sein Server ist nicht freigegeben): Logo &amp; more <a href="https://tracker.example.net/p.gif?u=1" rel="nofollow noreferrer noopener" target="_blank">Bild öffnen</a>`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %s", want, out)
		}
	}
	for _, gone := range []string{`src="https://tracker`, `src="//cdn`, `src="http://img`, `srcset="https://evil`} {
		if strings.Contains(out, gone) {
			t.Errorf("still there: %s in %s", gone, out)
		}
	}
	if n := strings.Count(out, `class="ew-ext-img"`); n != 4 {
		t.Errorf("%d notes, want 4: %s", n, out)
	}
	cfg.Media.ImageAllowAll = true
	if out := externalImages(cfg, in, "en"); strings.Contains(out, "ew-ext-img") != true || strings.Count(out, "ew-ext-img") != 1 {
		// all https servers allowed: only the http image is replaced
		t.Errorf("all servers allowed: %s", out)
	}
	if out := externalImages(&config.Config{}, "<p>no images</p>", "en"); out != "<p>no images</p>" {
		t.Errorf("changed without images: %s", out)
	}
}
