package site_stats

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"unicode"

	"github.com/oschwald/maxminddb-golang/v2"

	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/storage"
)

// Countries and networks come from databases of IP ranges that the
// administration uploads (MaxMind DB format, e.g. DB-IP Lite under
// CC-BY-4.0; their notice is shown with the counts). The address of a
// reader is looked up and forgotten: only the country and the network
// (autonomous system) go into the daily sums.
const (
	dimCountry = "country" // ISO 3166 code
	dimASN     = "asn"     // "AS<number> <organisation>"
	dimCity    = "city"    // "<city>, <ISO 3166 code>" (English name)

	maxGeoBytes = 256 << 20 // the largest database read into memory
	maxOrg      = 120       // the longest name of a network kept
	maxCity     = 100       // the longest name of a city kept
)

var countryRE = regexp.MustCompile(`^[A-Z]{2}$`)

// geoDB is one uploaded database, read when its file (hash) changes.
type geoDB struct {
	mu     sync.Mutex
	hash   string
	reader *maxminddb.Reader
	failed string // the hash that could not be read (not tried again)
}

// get returns the reader of the file hash, reading it the first time; nil
// without a file or when it is no database.
func (g *geoDB) get(ctx context.Context, files *storage.Store, hash string, warn func(msg string, args ...any)) *maxminddb.Reader {
	g.mu.Lock()
	defer g.mu.Unlock()
	if hash == g.hash {
		return g.reader
	}
	if hash == "" || hash == g.failed {
		return nil
	}
	r, err := readGeo(ctx, files, hash)
	if err != nil {
		g.failed = hash
		warn("statistics: the database of IP ranges cannot be read", "file", hash, "err", err)
		return nil
	}
	if g.reader != nil {
		_ = g.reader.Close()
	}
	g.hash, g.reader = hash, r
	return r
}

func readGeo(ctx context.Context, files *storage.Store, hash string) (*maxminddb.Reader, error) {
	if !storage.ValidHash(hash) {
		return nil, fmt.Errorf("not the hash of a file")
	}
	if _, err := files.Get(ctx, hash); err != nil {
		return nil, err
	}
	f, err := files.Open(hash)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxGeoBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxGeoBytes {
		return nil, fmt.Errorf("larger than %d MB", maxGeoBytes>>20)
	}
	return maxminddb.OpenBytes(b)
}

// geoRecord holds what is read from either kind of database.
type geoRecord struct {
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	ASN  uint32 `maxminddb:"autonomous_system_number"`
	Org  string `maxminddb:"autonomous_system_organization"`
	City struct {
		Names map[string]string `maxminddb:"names"`
	} `maxminddb:"city"`
}

// geoValues are the country, the network and the city of the reader of
// ctx, as far as the databases know them and the statistics count them
// (empty otherwise).
func (s *site) geoValues(ctx context.Context, st settings) (country, network, city string) {
	addr, err := netip.ParseAddr(audit.ClientIP(ctx))
	if err != nil {
		return "", "", ""
	}
	addr = addr.Unmap()
	warn := s.host.Log.Warn
	if st.Country {
		if r := s.geoCountry.get(ctx, s.host.Files, st.GeoCountry, warn); r != nil {
			var rec geoRecord
			if r.Lookup(addr).Decode(&rec) == nil && countryRE.MatchString(rec.Country.ISOCode) {
				country = rec.Country.ISOCode
			}
		}
	}
	if st.ASN {
		if r := s.geoASN.get(ctx, s.host.Files, st.GeoASN, warn); r != nil {
			var rec geoRecord
			if r.Lookup(addr).Decode(&rec) == nil && rec.ASN > 0 {
				network = networkName(rec.ASN, rec.Org)
			}
		}
	}
	if st.City {
		if r := s.geoCity.get(ctx, s.host.Files, st.GeoCity, warn); r != nil {
			var rec geoRecord
			if r.Lookup(addr).Decode(&rec) == nil {
				city = cityName(rec.City.Names["en"], rec.Country.ISOCode)
			}
		}
	}
	return country, network, city
}

// cityName is "<city>, <country>", the name without control characters
// and at most maxCity characters long; "" without a name.
func cityName(name, country string) string {
	clean := strings.Join(strings.FieldsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if rs := []rune(clean); len(rs) > maxCity {
		clean = string(rs[:maxCity])
	}
	if clean == "" {
		return ""
	}
	if countryRE.MatchString(country) {
		return clean + ", " + country
	}
	return clean
}

// networkName is "AS<number> <organisation>", the name without control
// characters and at most maxOrg characters long.
func networkName(asn uint32, org string) string {
	clean := strings.Join(strings.FieldsFunc(org, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if rs := []rune(clean); len(rs) > maxOrg {
		clean = string(rs[:maxOrg])
	}
	return strings.TrimSpace(fmt.Sprintf("AS%d %s", asn, clean))
}

// geoLoaded reports which databases are in use (for an honest page).
func (s *site) geoLoaded(ctx context.Context) map[string]bool {
	g := s.globalGeo()
	warn := s.host.Log.Warn
	return map[string]bool{
		dimCountry: s.geoCountry.get(ctx, s.host.Files, g.country, warn) != nil,
		dimASN:     s.geoASN.get(ctx, s.host.Files, g.asn, warn) != nil,
		dimCity:    s.geoCity.get(ctx, s.host.Files, g.city, warn) != nil,
	}
}
