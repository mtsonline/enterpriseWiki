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
	"github.com/mtsonline/enterprisewiki/internal/geodb"
	"github.com/mtsonline/enterprisewiki/internal/storage"
)

// Countries, networks and cities come from databases of IP ranges
// (MaxMind DB format, DB-IP Lite under CC BY 4.0; the pages that show the
// values link to db-ip.com): uploaded, fetched by the monthly update or
// shipped (geoship.go). The address of a reader is looked up and
// forgotten: only the country, the network (autonomous system) and the
// city go into the sums.
const (
	dimCountry = "country" // ISO 3166 code
	dimASN     = "asn"     // "AS<number> <organisation>"
	dimCity    = "city"    // "<city>, <ISO 3166 code>" (English name)

	maxGeoBytes = 256 << 20 // the largest database read into memory
	maxOrg      = 120       // the longest name of a network kept
	maxCity     = 100       // the longest name of a city kept
)

var countryRE = regexp.MustCompile(`^[A-Z]{2}$`)

// geoDB is the database of one kind in use, read again when its source
// (a file hash, or the key of the shipped one) changes.
type geoDB struct {
	kind   geodb.Kind
	mu     sync.Mutex
	key    string
	reader *maxminddb.Reader
	month  string // when it was built (YYYY-MM)
	failed string // the key that could not be read (not tried again)
}

// get returns the reader of the source key (a file hash or shippedKey),
// reading it the first time; nil without a source or when it is no
// database.
func (g *geoDB) get(ctx context.Context, files *storage.Store, key string, warn func(msg string, args ...any)) *maxminddb.Reader {
	g.mu.Lock()
	defer g.mu.Unlock()
	if key == g.key {
		return g.reader
	}
	if key == "" || key == g.failed {
		return nil
	}
	var r *maxminddb.Reader
	var err error
	if key == shippedKey(g.kind) {
		var b []byte
		if b, err = shippedGeo(g.kind); err == nil && b != nil {
			r, err = maxminddb.OpenBytes(b)
		} else if err == nil {
			err = fmt.Errorf("no shipped database")
		}
	} else {
		r, err = readGeo(ctx, files, key)
	}
	if err != nil {
		g.failed = key
		warn("statistics: the database of IP ranges cannot be read", "source", key, "err", err)
		return nil
	}
	if g.reader != nil {
		_ = g.reader.Close()
	}
	g.key, g.reader, g.month = key, r, geodb.Month(r.Metadata)
	return r
}

// built is the month the database in use was built ("" if unknown).
func (g *geoDB) built() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.month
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

// geoInfo is the state of the database of one kind, for the
// administration: where it comes from and how old it is.
type geoInfo struct {
	Source string `json:"source"` // uploaded | updated | shipped | none
	Month  string `json:"month,omitempty"`
	Loaded bool   `json:"loaded"` // it could be read
}

// geoState is the state of the three databases, by dimension.
func (s *site) geoState(ctx context.Context) map[string]geoInfo {
	g := s.globalGeo()
	warn := s.host.Log.Warn
	one := func(db *geoDB, key, source string) geoInfo {
		ok := db.get(ctx, s.host.Files, key, warn) != nil
		info := geoInfo{Source: source, Loaded: ok}
		if ok {
			info.Month = db.built()
		}
		return info
	}
	return map[string]geoInfo{
		dimCountry: one(&s.geoCountry, g.country, g.source[dimCountry]),
		dimASN:     one(&s.geoASN, g.asn, g.source[dimASN]),
		dimCity:    one(&s.geoCity, g.city, g.source[dimCity]),
	}
}
