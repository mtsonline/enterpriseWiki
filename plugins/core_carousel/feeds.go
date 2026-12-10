package core_carousel

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/feedfetch"
	"github.com/mtsonline/enterprisewiki/internal/netguard"
)

// External feeds are fetched every 10 minutes (and when a carousel is
// saved). Only public addresses are reached unless feeds.allow_private is
// set in config.yaml and the carousel allows them too (netguard); at most
// 2 MB per feed.

func (p *Plugin) fetchAll(ctx context.Context) error {
	cars, err := p.list(ctx, p.host.DB, false)
	if err != nil {
		return err
	}
	for _, c := range cars {
		if !c.Enabled || len(c.Feeds) == 0 {
			continue
		}
		if err := p.fetchCarousel(ctx, c); err != nil {
			p.host.Log.Warn("carousel feeds", "carousel", c.ID, "err", err)
		}
	}
	return nil
}

func (p *Plugin) fetchCarousel(ctx context.Context, c Carousel) error {
	// two stages: config.yaml (feeds.allow_private) decides whether internal
	// addresses may be allowed at all, the setting of the carousel whether
	// it uses that permission
	allowPrivate := c.AllowPrivate && p.host.Config.Get().Feeds.AllowPrivate
	var firstErr error
	for _, f := range c.Feeds {
		items, err := feedfetch.Fetch(ctx, f, allowPrivate)
		err = netguard.Hint(err, `feeds.allow_private: true in config.yaml together with "Allow feeds on internal addresses" in the carousel settings`)
		if err == nil {
			// the images are shown from the wiki, never from the feed's server
			items = feedfetch.LocalImages(ctx, p.host.DB, p.host.Files, items, allowPrivate)
		}
		msg := ""
		if err != nil {
			msg = err.Error()
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", f, err)
			}
		}
		err = pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO plugin_carousel_feed_state(carousel_element_id, feed, fetched_at, error) VALUES ($1,$2,now(),$3)
				ON CONFLICT (carousel_element_id, feed) DO UPDATE SET fetched_at=now(), error=EXCLUDED.error`, c.ID, f, msg); err != nil {
				return err
			}
			if msg != "" {
				return nil // keep the old items
			}
			if _, err := tx.Exec(ctx, `DELETE FROM plugin_carousel_feed_items WHERE carousel_element_id=$1 AND feed=$2`, c.ID, f); err != nil {
				return err
			}
			for i, it := range items {
				if i >= 20 {
					break
				}
				if _, err := tx.Exec(ctx, `INSERT INTO plugin_carousel_feed_items(carousel_element_id, feed, guid, title, link, summary, image, published_at)
					VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`, c.ID, f, it.GUID, it.Title, it.Link, it.Summary, it.Image, it.Published); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return firstErr
}
