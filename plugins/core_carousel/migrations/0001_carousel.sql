-- A carousel is an element of the type core.carousel (its settings are the
-- body of the element). Its slides and the items of its external feeds
-- belong to the element (carousel_element_id) and go with it.

-- Slides: own ones (manual) and news (a published page).
CREATE TABLE plugin_carousel_slides (
    id          bigserial PRIMARY KEY,
    carousel_element_id bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    kind        text NOT NULL CHECK (kind IN ('manual', 'news')),
    element_id  bigint REFERENCES elements(id) ON DELETE CASCADE,
    title       text NOT NULL DEFAULT '',
    text        text NOT NULL DEFAULT '',
    link        text NOT NULL DEFAULT '',
    image       text NOT NULL DEFAULT '',
    image_alt   text NOT NULL DEFAULT '',
    starts_at   timestamptz,
    ends_at     timestamptz,
    position    int NOT NULL DEFAULT 0,
    created_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    -- own slides in the other languages: {"de": {"title", "text", "image_alt"}}
    translations jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX plugin_carousel_slides_carousel ON plugin_carousel_slides(carousel_element_id, position);
CREATE UNIQUE INDEX plugin_carousel_slides_news ON plugin_carousel_slides(carousel_element_id, element_id) WHERE kind = 'news';

-- Items of external feeds (fetched in the background).
CREATE TABLE plugin_carousel_feed_items (
    carousel_element_id bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    feed         text NOT NULL,
    guid         text NOT NULL,
    title        text NOT NULL,
    link         text NOT NULL DEFAULT '',
    summary      text NOT NULL DEFAULT '',
    image        text NOT NULL DEFAULT '',
    published_at timestamptz,
    fetched_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (carousel_element_id, feed, guid)
);
CREATE TABLE plugin_carousel_feed_state (
    carousel_element_id bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    feed        text NOT NULL,
    fetched_at  timestamptz,
    error       text NOT NULL DEFAULT '',
    PRIMARY KEY (carousel_element_id, feed)
);
