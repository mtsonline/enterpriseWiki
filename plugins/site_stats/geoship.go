package site_stats

import (
	"embed"
	"io"
	"os"
	"path/filepath"

	"github.com/mtsonline/enterprisewiki/internal/geodb"
)

// The databases of IP ranges come from one of three sources, the first
// that has one (decision of the project owner of 13.12.2026):
//
//  1. uploaded by the administration (plugin settings geo_country,
//     geo_asn, geo_city: file hashes);
//  2. fetched by the monthly update, when the administration switched it
//     on (off by default; table plugin_stats_geo, geoupdate.go);
//  3. shipped with the wiki: countries and networks embedded into the
//     program (shipped/, filled by scripts/geodata.sh before the build),
//     cities from geo/ next to the program or /usr/share/ewiki/geo/ (the
//     Docker image).

// shippedFS holds shipped/README.md always and the databases of countries
// and networks when the build fetched them.
//
//go:embed shipped
var shippedFS embed.FS

// shippedCityDirs are where the shipped database of cities is looked for:
// beside the program, then in the place of the Docker image.
func shippedCityDirs() []string {
	dirs := []string{}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Join(filepath.Dir(exe), "geo"))
	}
	return append(dirs, "/usr/share/ewiki/geo")
}

// Sources of a database, as the administration sees them.
const (
	geoUploaded = "uploaded"
	geoUpdated  = "updated"
	geoShipped  = "shipped"
	geoNone     = "none"
)

// shippedKey marks the shipped database of a kind in the cache of geoDB
// (file hashes never contain a colon).
func shippedKey(k geodb.Kind) string { return "shipped:" + string(k) }

// shippedGeo reads the shipped database of kind k (nil without one).
func shippedGeo(k geodb.Kind) ([]byte, error) {
	name := geodb.Prefix(k) + ".mmdb"
	if b, err := shippedFS.ReadFile("shipped/" + name); err == nil {
		return b, nil
	}
	if k != geodb.City {
		return nil, nil
	}
	for _, dir := range shippedCityDirs() {
		f, err := os.Open(filepath.Join(dir, name)) // #nosec G304 -- fixed directories and file name
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(f, geodb.MaxBytes+1))
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		return b, nil
	}
	return nil, nil
}
