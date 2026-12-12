-- Daily sums of the statistics (site.stats): how often an element or a
-- category was shown, by guests or by signed-in people. No person, no
-- address, no cookie.
CREATE TABLE plugin_stats_daily (
    day         date NOT NULL,
    object_kind text NOT NULL CHECK (object_kind IN ('element', 'category')),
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
