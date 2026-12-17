// Package site_stats counts how often pages and categories are read
// (plan "Besucherstatistik", part A; decisions of the project owner of
// 12.12.2026).
//
//   - The application reports each page it shows (POST hit). The server
//     counts only what the reader may see, never for bots without
//     JavaScript, and by default only as anonymous sums per day and object
//     (table plugin_stats_daily): no person, no address, no cookie.
//   - The administration chooses for guests and for signed-in people:
//     count, count only after consent (purpose site.stats.counting) or not
//     at all; whether "Global Privacy Control" stops counting; groups that
//     are never counted.
//   - Who read which page (table plugin_stats_readers) is kept only for
//     signed-in people who agreed to the purpose site.stats.readers, for
//     site.stats.readers_days; withdrawing the consent deletes it.
//
// Counts are collected in memory and written every few seconds in one
// statement (or earlier at site.stats.pending), so reading a page never
// waits for the statistics.
package site_stats

import (
	"context"
	"embed"
	"io/fs"

	"github.com/mtsonline/enterprisewiki/internal/consent"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

//go:embed migrations/*.sql
var migrations embed.FS

const id = "site.stats"

// The purposes this plugin asks consent for (voluntary, never required).
const (
	purposeCounting = "site.stats.counting"
	purposeReaders  = "site.stats.readers"
)

// Plugin is the statistics plugin.
type Plugin struct{}

func init() {
	coreplugin.Register(&Plugin{})
	consent.Register(consent.Purpose{ID: purposeCounting, Plugin: id,
		Title: map[string]string{"en": "Statistics of reading", "de": "Statistik des Lesens"},
		Text: map[string]string{
			"en": "The wiki counts how often each page is read, with coarse properties such as the browser, the system and the city. Your name and address are not stored.",
			"de": "Das Wiki zählt, wie oft jede Seite gelesen wird, mit groben Merkmalen wie Browser, System und Stadt. Ihr Name und Ihre Adresse werden nicht gespeichert."}})
	consent.Register(consent.Purpose{ID: purposeDevice, Plugin: id,
		Title: map[string]string{"en": "Properties of your device", "de": "Merkmale Ihres Geräts"},
		Text: map[string]string{
			"en": "With each page read, the wiki notes the size of the screen and the window, the pixel density, light or dark mode, touch, reduced motion and the time zone. Your name and address are not stored.",
			"de": "Zu jeder gelesenen Seite notiert das Wiki Bildschirm- und Fenstergröße, Pixeldichte, hellen oder dunklen Modus, Touch, reduzierte Bewegung und die Zeitzone. Ihr Name und Ihre Adresse werden nicht gespeichert."}})
	consent.Register(consent.Purpose{ID: purposeReaders, Plugin: id,
		Title: map[string]string{"en": "Who read a page", "de": "Wer eine Seite gelesen hat"},
		Text: map[string]string{
			"en": "The wiki keeps which pages you read and on which day, for a limited time. People with the permission to see readers can see it. Withdrawing the consent deletes it.",
			"de": "Das Wiki speichert für eine begrenzte Zeit, welche Seiten Sie an welchem Tag gelesen haben. Personen mit dem Recht, Leser zu sehen, können das sehen. Ein Widerruf löscht diese Angaben."}})
}

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Setup serves the API of a site and starts writing its counts.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterPersonalData("readers", "plugin_stats_readers.user_id:own")
	host.RegisterPersonalData("releases", "plugin_stats_public.released_by")
	s := newSite(host)
	s.routes()
	host.OnDownload(s.countDownload)
	host.CountsViews(viewSource{s})
	host.RegisterElementType(&instanceType{s})
	// a change of an instance or of a category: read the instances again
	host.Content.OnChange(func(context.Context, string, string, int64) { s.scope.clear() })
	host.RegisterMacro(statsMacro{s})
	host.RegisterWorker("flush", flushEvery, s.flush)
	host.RegisterWorker("cleanup", cleanupEvery, s.cleanup)
	// the monthly update of the databases of IP ranges (off by default)
	host.RegisterWorker("geo_update", geoUpdateEvery, s.updateGeo)
	host.Files.AddReference("plugin_stats_geo", "hash")
	if host.OnClose != nil {
		host.OnClose(s.close)
	}
	return nil
}
