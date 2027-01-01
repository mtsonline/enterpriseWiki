package server

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/feed"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/storage"
)

// routesFeeds registers the feeds of categories and the personal feed keys,
// with which feed readers and calendar apps read without signing in.
func (s *Server) routesFeeds() {
	// ---------------------------------------------------------------- feed keys
	// A person's keys for personal feed links (auth/feedkeys.go): only with a
	// session, never with an API key or a feed key; the key is in the answer
	// of POST only.
	// action: core.me.feed_keys.list
	s.handle("GET /api/v1/me/feed-keys", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.app.Auth.FeedKeys(r.Context())
	})
	// action: core.me.feed_keys.create
	s.handle("POST /api/v1/me/feed-keys", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Name string `json:"name"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		k, err := s.app.Auth.CreateFeedKey(r.Context(), in.Name)
		return h.Created{V: k}, err
	})
	// action: core.me.feed_keys.delete
	s.handle("DELETE /api/v1/me/feed-keys/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.Auth.DeleteFeedKey(r.Context(), id)
	})
	// action: core.me.feed_keys.delete_all
	s.handle("DELETE /api/v1/me/feed-keys", func(w http.ResponseWriter, r *http.Request) (any, error) {
		n, err := s.app.Auth.DeleteFeedKeys(r.Context())
		return map[string]int64{"deleted": n}, err
	})
	// action: core.users.feed_keys.list
	s.handle("GET /api/v1/admin/users/{id}/feed-keys", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Auth.UserFeedKeys(r.Context(), id)
	})
	// action: core.users.feed_keys.delete_all
	s.handle("DELETE /api/v1/admin/users/{id}/feed-keys", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		n, err := s.app.Auth.DeleteUserFeedKeys(r.Context(), id)
		return map[string]int64{"deleted": n}, err
	})
	// ---------------------------------------------------------------- feeds
	// action: core.feeds.category
	s.handle("GET /api/v1/feeds/categories/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx, private, err := s.app.Auth.FeedContext(r)
		if err != nil {
			return nil, err
		}
		c, err := s.app.Content.GetCategory(ctx, id)
		if err != nil {
			return nil, err
		}
		if c.Feed == "off" {
			return nil, apperr.NotFound("feed (switch it on in the category settings)")
		}
		scope, err := s.app.Content.Scope(ctx, id, c.Feed == "recursive")
		if err != nil {
			return nil, err
		}
		q := r.URL.Query()
		lang := q.Get("lang")
		if lang == "" {
			lang = s.app.Content.DefaultLanguage()
		}
		list, _, err := s.app.Content.ListIn(ctx, content.ListOptions{Categories: scope, Lang: lang, Order: "updated", Limit: min(max(h.QueryInt(r, "limit", 30), 1), 200), WithContent: q.Get("content") == "1", NoConfidential: true})
		if err != nil {
			return nil, err
		}
		base := feed.BaseURL(s.app.Config.Get().Server.BaseURL, r)
		f := feed.Feed{ID: fmt.Sprintf("%s/c/%d", base, id), Title: feed.Pick(c.Titles, lang) + " – " + s.app.Config.Get().UI.SiteName,
			Subtitle: content.DescriptionText(feed.Pick(c.Descriptions, lang)), Link: fmt.Sprintf("%s/c/%d", base, id), Self: feed.SelfURL(base, r), Lang: lang, Updated: c.UpdatedAt}
		f.Entries = feed.FromListing(base, list)
		s.feedImages(r, base, private, list, f.Entries)
		if !s.app.Config.Get().UI.PlainEmails {
			// feed readers have no JavaScript: addresses only as "name (at) example.com"
			for i := range f.Entries {
				f.Entries[i].Summary = content.HideMailsText(f.Entries[i].Summary)
			}
		}
		if err := feed.Write(w, r, f, q.Get("format"), private); err != nil {
			return nil, apperr.BadRequest("%v", err)
		}
		return h.Handled{}, nil
	})
}

// feedImages gives the entries the preview image set on their page (only
// that one: no search for an image in the text; decision of the project
// owner, 11.12.2026), when guests may load it: an image of another server
// (https) always; a file of the wiki only in a feed for guests (the page is
// visible to guests, so is its preview image) and only when it does not
// belong to a medium with settings of its own (one query for all entries).
// Other addresses are left out.
func (s *Server) feedImages(r *http.Request, base string, private bool, list []content.ListedElement, entries []feed.Entry) {
	var hashes []string
	for _, e := range list {
		if h, ok := strings.CutPrefix(e.PreviewImage, "/api/v1/files/"); ok && storage.ValidHash(h) {
			hashes = append(hashes, h)
		}
	}
	restricted := map[string]bool{}
	if !private && len(hashes) > 0 {
		restricted = s.app.Media.RestrictedHashes(r.Context(), hashes)
	}
	for i, e := range list {
		img := e.PreviewImage
		if h, ok := strings.CutPrefix(img, "/api/v1/files/"); ok {
			if !private && storage.ValidHash(h) && !restricted[h] {
				entries[i].Image = base + img
			}
			continue
		}
		if u, err := url.Parse(img); err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil {
			entries[i].Image = u.String()
		}
	}
}
