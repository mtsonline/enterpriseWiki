package core_macros

// The block "file" (decision of the project owner of 26.12.2026): one
// stored file in the text of a page, with its name, kind and size and a
// link to download it. It is seen by whoever sees the page (or the draft)
// that shows it: GET /api/v1/files/{hash}/download checks the places of
// the file (internal/library, table file_refs). The full import puts the
// files of drafts this way into the draft itself.

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/storage"
)

type fileBlock struct{ files *storage.Store }

func (fileBlock) Name() string              { return "file" }
func (fileBlock) Group() string             { return "media" }
func (fileBlock) Labels() map[string]string { return lm("File", "Datei") }
func (fileBlock) Description() map[string]string {
	return lm("One file in the text, with its name, kind and size and a link to download it. Everybody who may see the page may download it.",
		"Eine Datei im Text, mit Name, Art und Größe und einem Link zum Herunterladen. Alle, die die Seite sehen dürfen, können sie herunterladen.")
}
func (fileBlock) HasBody() bool { return false }
func (fileBlock) Params() []content.MacroParam {
	return []content.MacroParam{
		{Name: "file", Labels: lm("File", "Datei"), Type: "custom:file", Required: true},
		{Name: "name", Labels: lm("Shown name (empty: the name of the file)", "Angezeigter Name (leer: Name der Datei)")},
	}
}

func (b fileBlock) Render(ctx context.Context, mc content.MacroContext) (string, error) {
	hash := strings.TrimSpace(mc.Params["file"])
	if !storage.ValidHash(hash) {
		return "", apperr.BadRequest("choose a file")
	}
	if b.files == nil {
		return "", nil
	}
	f, err := b.files.Get(ctx, hash)
	if err != nil {
		return "", apperr.BadRequest("the file is not there")
	}
	name := strings.TrimSpace(mc.Params["name"])
	if name == "" {
		name = f.Name
	}
	if len([]rune(name)) > 200 {
		name = string([]rune(name)[:200])
	}
	lang := "en"
	if strings.HasPrefix(mc.Lang, "de") {
		lang = "de"
	}
	kind := kindLabel(f.Mime, lang)
	if ext := strings.ToUpper(strings.TrimPrefix(path.Ext(f.Name), ".")); ext != "" && len(ext) <= 8 {
		kind += ", " + ext
	}
	return fmt.Sprintf(`<p class="ewm-file"><a class="ewm-file-link" href="/api/v1/files/%s/download" download>%s</a> <span class="ewm-file-meta">(%s, %s)</span></p>`,
		hash, esc(name), esc(kind), esc(humanSize(f.Size, lang))), nil
}
