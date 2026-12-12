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
