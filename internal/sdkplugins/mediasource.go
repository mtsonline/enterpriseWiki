package sdkplugins

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Files of SDK plugins in the media library (manifest: media_source,
// serves FileSources; plan-sdk-files-medienquelle-technik.md). A plugin
// publishes files of its own file area to a site (Files.PublishFile); the
// wiki copies them into the files of that site and lists them as places
// of the plugin, shown only to readers the plugin names
// (internal/app/sdkfilepublish.go).

// ServesFileSources is the extension service of published files.
const ServesFileSources = "FileSources"

// checkMediaSource: media_source needs an English label, serves
// FileSources and the grant files.write (publishing is writing to the
// area); serves FileSources needs media_source.
func checkMediaSource(mf *pluginv1.Manifest) error {
	src := mf.GetMediaSource()
	serves := slices.Contains(mf.GetServes(), ServesFileSources)
	switch {
	case src == nil && serves:
		return fmt.Errorf("serves %s needs media_source", ServesFileSources)
	case src == nil:
		return nil
	case !serves:
		return fmt.Errorf("media_source needs serves: [%s] (which published files a reader may see)", ServesFileSources)
	case strings.TrimSpace(src.GetLabel().GetText()["en"]) == "":
		return fmt.Errorf("media_source: a label in English is required")
	case !asksGrant(mf, sdkhost.GrantFilesWrite):
		return fmt.Errorf("media_source needs the grant %s (publishing writes from the file area)", sdkhost.GrantFilesWrite)
	}
	return nil
}

// MediaSource is the source of published files of a usable plugin.
type MediaSource struct {
	Plugin string
	Label  map[string]string
}

// MediaSources lists the usable plugins with media_source, by id.
func (m *Manager) MediaSources() []MediaSource {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []MediaSource
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil || e.manifest.GetMediaSource() == nil {
			continue
		}
		out = append(out, MediaSource{Plugin: e.info.ID, Label: e.manifest.GetMediaSource().GetLabel().GetText()})
	}
	slices.SortFunc(out, func(a, b MediaSource) int { return strings.Compare(a.Plugin, b.Plugin) })
	return out
}

// VisibleFiles asks the running plugin which of its published files the
// reader of c may see.
func (m *Manager) VisibleFiles(ctx context.Context, pluginID string, paths []string, c sdkhost.Call) (*pluginv1.FileSourcesVisibleResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.VisibleFiles(ctx, paths, c)
}
