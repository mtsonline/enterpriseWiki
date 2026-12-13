package feedfetch

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/netguard"
	"github.com/mtsonline/enterprisewiki/internal/storage"
)

// Images of feeds are loaded by the wiki when it fetches the feed and kept
// in its file storage (table feed_images: address and hash); pages show
// them from the wiki (/api/v1/files/HASH). A reader's browser never asks
// the feed's server, so that server learns nothing about who reads
// (decision of the project owner, 09.12.2026: images only from the wiki
// and allowed servers). Internal addresses are reached only where the feed
// itself may be read from one (the same decision: what the feed shows is
// shown to everybody who sees it); only PNG, JPEG, GIF and WebP (never
// SVG, which can carry script), at most MaxImageBytes each.

// MaxImageBytes is the largest image of a feed that is kept.
const MaxImageBytes = 2 << 20

// imageTypes are the kinds of images kept, by their content.
var imageTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

// LocalImages loads the images of items that are not kept yet, marks the
// others as in use, and replaces each image address with its path in the
// wiki; an image that cannot be loaded is left out (no request of the
// reader's browser to its server).
func LocalImages(ctx context.Context, pool *pgxpool.Pool, files *storage.Store, items []Item, allowPrivate bool) []Item {
	client := netguard.Client(nil, allowPrivate, 15*time.Second)
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || CheckURL(req.URL.String()) != nil {
			return errors.New("redirect refused")
		}
		return nil
	}
	for i := range items {
		u := items[i].Image
		items[i].Image = ""
		if u == "" || files == nil || CheckURL(u) != nil {
			continue
		}
		var hash string
		err := pool.QueryRow(ctx, `UPDATE feed_images SET used_at=now() WHERE url=$1 RETURNING hash`, u).Scan(&hash)
		if errors.Is(err, pgx.ErrNoRows) {
			data, ferr := fetchImage(ctx, client, u)
			if ferr != nil {
				continue
			}
			f, perr := files.Put(ctx, bytes.NewReader(data), "feed-image")
			if perr != nil {
				continue
			}
			hash = f.Hash
			_, err = pool.Exec(ctx, `INSERT INTO feed_images(url, hash) VALUES ($1,$2) ON CONFLICT (url) DO UPDATE SET hash=EXCLUDED.hash, used_at=now()`, u, hash)
		}
		if err == nil {
			items[i].Image = "/api/v1/files/" + hash
		}
	}
	return items
}

// fetchImage loads one image of a feed.
func fetchImage(ctx context.Context, client *http.Client, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "image/png, image/jpeg, image/gif, image/webp")
	req.Header.Set("User-Agent", "EnterpriseWiki-Feeds/1.0")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("HTTP " + strconv.Itoa(res.StatusCode))
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, MaxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxImageBytes {
		return nil, errors.New("image larger than 2 MB")
	}
	if !imageTypes[http.DetectContentType(b)] {
		return nil, errors.New("not a PNG, JPEG, GIF or WebP image")
	}
	return b, nil
}

// IsImage reports whether hash is a kept image of a feed (shown to
// everybody, like the image of a public feed).
func IsImage(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, hash string) bool {
	var ok bool
	return q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM feed_images WHERE hash=$1)`, hash).Scan(&ok) == nil && ok
}

// ForgetImages forgets the images no feed used for a week (worker); the
// file storage deletes their files when nothing else refers to them.
func ForgetImages(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `DELETE FROM feed_images WHERE used_at < now() - interval '7 days'`)
	return err
}
