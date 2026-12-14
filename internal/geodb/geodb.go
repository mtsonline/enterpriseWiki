// Package geodb fetches and checks the databases of IP ranges the
// statistics use: DB-IP Lite "IP to Country Lite", "IP to ASN Lite" and
// "IP to City Lite" (CC BY 4.0, IP Geolocation by DB-IP), in the MaxMind
// DB format. The build (tools/geodata) ships them with the wiki; the
// statistics plugin may fetch newer ones every month when the
// administration switched that on (off by default, decision of the project
// owner of 13.12.2026). Both take a file only after Check: a database of
// the expected kind whose records read as such.
package geodb

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"

	"github.com/mtsonline/enterprisewiki/internal/netguard"
)

// Kind is one of the three databases.
type Kind string

// The databases of DB-IP Lite.
const (
	Country Kind = "country"
	ASN     Kind = "asn"
	City    Kind = "city"
)

// Kinds are all databases, in the order they are fetched.
var Kinds = []Kind{Country, ASN, City}

// Host is the only host the databases are fetched from (the official
// source, never a copy elsewhere).
const Host = "download.db-ip.com"

// MaxBytes bounds a database (unpacked); the city database is the largest
// (about 130 MB in 2026).
const MaxBytes = 256 << 20

// Base is the address of the downloads; tests point it to their server.
var Base = "https://" + Host + "/free/"

// Client is the HTTP client of the downloads: it reaches only Host, never
// an internal address (netguard). Tests replace it with their server's.
var Client = func() *http.Client { return netguard.Client([]string{Host}, false, 10*time.Minute) }

// MinBytes is the smallest database Fetch accepts (a cut or empty download
// is refused); tests lower it.
var MinBytes = 1 << 20

// File is the name of the database of kind k for the month of t, as DB-IP
// names its downloads (without .gz).
func File(k Kind, t time.Time) string {
	return fmt.Sprintf("dbip-%s-lite-%s.mmdb", k, t.UTC().Format("2006-01"))
}

// Prefix is the start of the file names of kind k.
func Prefix(k Kind) string { return "dbip-" + string(k) + "-lite" }

// typeOf is how the metadata of each kind names it.
var typeOf = map[Kind]string{Country: "DBIP-Country-Lite", ASN: "DBIP-ASN-Lite", City: "DBIP-City-Lite"}

// record holds what Check reads of a record of any kind.
type record struct {
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	ASN  uint32 `maxminddb:"autonomous_system_number"`
	City struct {
		Names map[string]string `maxminddb:"names"`
	} `maxminddb:"city"`
}

// sample is how many records Check reads.
const sample = 200

// Check opens data as a database of kind k and returns its month
// (YYYY-MM, from the time it was built). It fails unless the metadata name
// the kind and the first records read as records of that kind.
func Check(k Kind, data []byte) (string, error) {
	want, ok := typeOf[k]
	if !ok {
		return "", fmt.Errorf("unknown kind %q", k)
	}
	if len(data) > MaxBytes {
		return "", fmt.Errorf("larger than %d MB", MaxBytes>>20)
	}
	r, err := maxminddb.OpenBytes(data)
	if err != nil {
		return "", fmt.Errorf("not a database in the MaxMind DB format: %w", err)
	}
	defer func() { _ = r.Close() }()
	if !strings.HasPrefix(r.Metadata.DatabaseType, want) {
		return "", fmt.Errorf("a database of the kind %q, not %s", r.Metadata.DatabaseType, want)
	}
	n := 0
	for res := range r.Networks() {
		var rec record
		if err := res.Decode(&rec); err != nil {
			return "", fmt.Errorf("a record cannot be read: %w", err)
		}
		if !rec.fits(k) {
			continue
		}
		n++
		if n >= sample {
			break
		}
	}
	if n == 0 {
		return "", fmt.Errorf("no record of the kind %s", k)
	}
	return Month(r.Metadata), nil
}

func (rec record) fits(k Kind) bool {
	switch k {
	case Country:
		return len(rec.Country.ISOCode) == 2
	case ASN:
		return rec.ASN > 0
	default:
		return rec.City.Names["en"] != ""
	}
}

// Month is the month a database was built (YYYY-MM), "" if unknown.
func Month(m maxminddb.Metadata) string {
	if m.BuildEpoch == 0 {
		return ""
	}
	return time.Unix(int64(m.BuildEpoch), 0).UTC().Format("2006-01") // #nosec G115 -- a time stamp of the file, far below the range of int64
}

// ErrNotYet: the database of the month is not published yet.
var ErrNotYet = errors.New("not published yet")

// Fetch downloads the newest database of kind k (of the month of now, or
// of the month before when that one is not out yet), unpacks and checks
// it, with Client.
func Fetch(ctx context.Context, k Kind, now time.Time) ([]byte, string, error) {
	client := Client()
	data, err := fetchMonth(ctx, client, k, now)
	if errors.Is(err, ErrNotYet) {
		data, err = fetchMonth(ctx, client, k, now.AddDate(0, 0, -now.Day()))
	}
	if err != nil {
		return nil, "", err
	}
	month, err := Check(k, data)
	if err != nil {
		return nil, "", err
	}
	return data, month, nil
}

func fetchMonth(ctx context.Context, client *http.Client, k Kind, t time.Time) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, Base+File(k, t)+".gz", nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	switch {
	case res.StatusCode == http.StatusNotFound:
		return nil, ErrNotYet
	case res.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%s: %s", req.URL, res.Status)
	}
	// the packed file is smaller than the unpacked one: the same bound
	packed, err := io.ReadAll(io.LimitReader(res.Body, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(packed) > MaxBytes {
		return nil, fmt.Errorf("larger than %d MB", MaxBytes>>20)
	}
	zr, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, fmt.Errorf("not packed with gzip: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(zr, MaxBytes+1)) // #nosec G110 -- bounded by MaxBytes
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("larger than %d MB unpacked", MaxBytes>>20)
	}
	if len(data) < MinBytes {
		return nil, fmt.Errorf("only %d bytes: the download is cut or empty", len(data))
	}
	return data, nil
}
