-- Search engine settings of single pages and categories: no indexing,
-- a title and a description of their own per language. One row per page
-- or category; it goes with it when it is removed for good.

CREATE TABLE plugin_seo_pages (
    id           bigserial PRIMARY KEY,
    element_id   bigint UNIQUE REFERENCES elements(id) ON DELETE CASCADE,
    category_id  bigint UNIQUE REFERENCES categories(id) ON DELETE CASCADE,
    noindex      boolean NOT NULL DEFAULT false,
    titles       jsonb NOT NULL DEFAULT '{}',   -- {"en": "...", "de": "..."}
    descriptions jsonb NOT NULL DEFAULT '{}',
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK ((element_id IS NULL) <> (category_id IS NULL)),
    CHECK (jsonb_typeof(titles) = 'object' AND jsonb_typeof(descriptions) = 'object')
);

-- Own redirects (301/302) from addresses that are no page any more, e.g.
-- after a move from another system. The target is a page or category of
-- the wiki (it follows renames and moves), a local path or an address of
-- an allowed host. Hits are counted (in batches, see redirects.go).
CREATE TABLE plugin_seo_redirects (
    id              bigserial PRIMARY KEY,
    from_path       text NOT NULL UNIQUE CHECK (from_path LIKE '/%' AND length(from_path) <= 2000),
    target_element  bigint REFERENCES elements(id) ON DELETE CASCADE,
    target_category bigint REFERENCES categories(id) ON DELETE CASCADE,
    target_url      text CHECK (length(target_url) <= 2000),
    status          smallint NOT NULL DEFAULT 301 CHECK (status IN (301, 302)),
    hits            bigint NOT NULL DEFAULT 0,
    last_hit_at     timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    created_by      bigint REFERENCES users(id) ON DELETE SET NULL,
    CHECK (num_nonnulls(target_element, target_category, target_url) = 1)
);
