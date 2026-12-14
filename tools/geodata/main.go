// Command geodata fetches the databases of IP ranges the wiki ships for
// its statistics: DB-IP Lite (CC BY 4.0, IP Geolocation by DB-IP) of the
// current month, only from download.db-ip.com, each checked before it is
// written (internal/geodb). Countries and networks go into
// plugins/site_stats/shipped/ and are embedded into the program; the
// cities, too large for that, go into geo/ next to it (the Docker image
// keeps them in /usr/share/ewiki/geo/). scripts/geodata.sh runs it before
// the program is built for a release or an image.
//
// Usage: go run ./tools/geodata [-shipped DIR] [-cities DIR]
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/geodb"
)

func main() {
	shipped := flag.String("shipped", "plugins/site_stats/shipped", "directory of the databases embedded into the program (countries, networks)")
	cities := flag.String("cities", "geo", "directory of the database of cities")
	flag.Parse()
	if err := run(*shipped, *cities); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "geodata:", err)
		os.Exit(1)
	}
}

func run(shipped, cities string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	for _, k := range geodb.Kinds {
		data, month, err := geodb.Fetch(ctx, k, time.Now())
		if err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
		dir := shipped
		if k == geodb.City {
			dir = cities
		}
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
		// written beside and renamed: never half a file under the name
		path := filepath.Join(dir, geodb.Prefix(k)+".mmdb")
		if err := os.WriteFile(path+".new", data, 0o644); err != nil { // #nosec G306 -- a public database, read by the program and the image
			return err
		}
		if err := os.Rename(path+".new", path); err != nil {
			return err
		}
		fmt.Printf("geodata: %s of %s, %d MB → %s\n", k, month, len(data)>>20, path)
	}
	return nil
}
