-- Daily sums of the statistics (site.stats): how often an element or a
-- category was shown (or a file downloaded), by guests or by signed-in people. No person, no
-- address, no cookie.
CREATE TABLE plugin_stats_daily (
    day         date NOT NULL,
    object_kind text NOT NULL CHECK (object_kind IN ('element', 'category', 'attachment', 'medium')), -- attachment, medium: a file element or a file of the media library downloaded
    object_id   bigint NOT NULL CHECK (object_id >= 0),
    audience    text NOT NULL CHECK (audience IN ('guest', 'user')),
    count       bigint NOT NULL CHECK (count > 0),
    PRIMARY KEY (day, object_kind, object_id, audience)
);
CREATE INDEX plugin_stats_daily_object ON plugin_stats_daily (object_kind, object_id, day);

-- Who read which element on which day: only signed-in people who agreed
-- to the purpose site.stats.readers, kept site.stats.readers_days.
CREATE TABLE plugin_stats_readers (
    day        date NOT NULL,
    element_id bigint NOT NULL,
    user_id    bigint NOT NULL,
    PRIMARY KEY (element_id, day, user_id)
);
CREATE INDEX plugin_stats_readers_user ON plugin_stats_readers (user_id);
CREATE INDEX plugin_stats_readers_day ON plugin_stats_readers (day);

-- Daily sums of what is counted besides the pages: the domain a reader
-- came from, the kind of device, the language of the interface, the
-- country and network (looked up, the address is not kept), the terms
-- searched for (and those that found nothing). Never of a person.
CREATE TABLE plugin_stats_dims (
    day   date NOT NULL,
    dim   text NOT NULL CHECK (dim IN ('referrer', 'device', 'lang', 'country', 'asn', 'search', 'search_none')),
    value text NOT NULL CHECK (length(value) BETWEEN 1 AND 253),
    count bigint NOT NULL CHECK (count > 0),
    PRIMARY KEY (day, dim, value)
);
CREATE INDEX plugin_stats_dims_dim ON plugin_stats_dims (dim, day);

-- Pages whose statistics blocks show their numbers to all readers,
-- released by someone who may see statistics and change the page.
CREATE TABLE plugin_stats_public (
    element_id  bigint PRIMARY KEY,
    released_by bigint,                 -- emptied when the account is erased
    released_at timestamptz NOT NULL DEFAULT now()
);

-- Single visits (statistics with visits switched on): one row per page
-- shown, for questions across all properties ("readers from Vienna with
-- Safari"). Never a name, an address or an identifier; the time rounded
-- (visit_hours of the statistics), the properties as the statistics
-- allow (props: referrer, country, city, asn, device, browser,
-- browser_version, os, lang, and with consent screen, viewport, dpr,
-- scheme, touch, motion, tz). Deleted after visit_days of the statistics.
CREATE TABLE plugin_stats_visits (
    id          bigserial PRIMARY KEY,
    at          timestamptz NOT NULL,
    instance_id bigint NOT NULL,
    object_kind text NOT NULL CHECK (object_kind IN ('element', 'category')),
    object_id   bigint NOT NULL CHECK (object_id >= 0),
    audience    text NOT NULL CHECK (audience IN ('guest', 'user')),
    props       jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(props) = 'object')
);
CREATE INDEX plugin_stats_visits_object ON plugin_stats_visits (object_kind, object_id, at);
CREATE INDEX plugin_stats_visits_instance ON plugin_stats_visits (instance_id, at);
CREATE INDEX plugin_stats_visits_props ON plugin_stats_visits USING gin (props jsonb_path_ops);

-- Daily sums of each property per page or category (what stays after the
-- single visits are deleted): kept 400 days per day, then as sums per
-- month (day = the first of the month).
CREATE TABLE plugin_stats_page_dims (
    day         date NOT NULL,
    object_kind text NOT NULL CHECK (object_kind IN ('element', 'category')),
    object_id   bigint NOT NULL CHECK (object_id >= 0),
    dim         text NOT NULL CHECK (length(dim) BETWEEN 1 AND 40),
    value       text NOT NULL CHECK (length(value) BETWEEN 1 AND 253),
    count       bigint NOT NULL CHECK (count > 0),
    PRIMARY KEY (day, object_kind, object_id, dim, value)
);
CREATE INDEX plugin_stats_page_dims_object ON plugin_stats_page_dims (object_kind, object_id, dim, day);

-- Databases of IP ranges fetched by the monthly update (off by default;
-- geoupdate.go): the file (in the file store) and the month of each kind.
-- An uploaded database comes before these, these before the shipped ones.
CREATE TABLE plugin_stats_geo (
    kind       text PRIMARY KEY CHECK (kind IN ('country', 'asn', 'city')),
    hash       text NOT NULL CHECK (length(hash) BETWEEN 1 AND 128),
    month      text NOT NULL CHECK (month ~ '^([0-9]{4}-[0-9]{2})?$'),
    fetched_at timestamptz NOT NULL DEFAULT now()
);
