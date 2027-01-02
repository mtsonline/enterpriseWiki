package plugindb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/safe"
)

// The outbox of a plugin: consequences of its work (an audit event, later
// notifications and e-mail) written in the plugin's own transaction, so
// they exist exactly when its change does (concept 5.4a, "consequences in
// the same transaction").
//
//   - In the plugin's database, a schema ewiki_outbox belongs to a role of
//     its own without login (ewo_…), never to the plugin's role. The
//     plugin may only call its functions (SECURITY DEFINER with a fixed
//     search path); it can neither read nor write the table. The
//     functions check right away: the kind is confirmed (grant), the
//     size, the plugin's namespace, the plugin's quota. A wrong entry
//     fails the plugin's transaction, so the plugin learns at once.
//   - The wiki takes entries over exactly once in effect: it locks an
//     entry in the plugin's database (FOR UPDATE SKIP LOCKED, so nodes of
//     a cluster do not get in each other's way), writes the consequence
//     and a row sdk_outbox_done (plugin, entry) in one transaction of the
//     wiki's database, and only then marks the entry done. After a crash
//     in between the entry comes again; the row shows that its
//     consequence exists, so it is only marked done. Nothing is lost,
//     nothing takes effect twice.
//   - Failures are tried again with a growing wait; after the limit of
//     attempts the entry is failed, never gone: an administrator retries
//     or discards it.

// Kinds of entries and the grant each needs.
var outboxKinds = map[string]string{
	"audit":        "audit.write",
	"notification": "notify.send",
	"mail":         "mail.send",
	"bulk_mail":    "mail.send",
}

// eventKind is the kind of the plugin's own events (ewiki_outbox.event):
// no grant, but only the events its manifest declares (emits), which the
// administrator sees.
const eventKind = "event"

// Outbound is what a plugin may put into its outbox: the grants the
// administrator confirmed and the notification kinds of its manifest.
type Outbound struct {
	Grants      []string
	NotifyKinds []string
	// what the administrator allowed for e-mails beyond people of the wiki
	// and plain text (checked again when the wiki takes an entry over)
	MailExternal, MailHTML, MailAttachments bool
	// MailBulk: list mail to subscribers (ewiki_outbox.bulk_mail)
	MailBulk bool
	// Emits are the plugin's own events of its manifest
	// (ewiki_outbox.event); none: the kind is not confirmed.
	Emits []string
}

// outboxRoleName is the role that owns the outbox of the plugin's role.
func outboxRoleName(role string) string { return "ewo_" + role[len("ewp_"):] }

// Entry is one entry of an outbox, as the wiki takes it over.
type Entry struct {
	UID      string          `json:"uid"`
	Kind     string          `json:"kind"`
	Body     json.RawMessage `json:"body"`
	Attempts int             `json:"attempts"`
	Created  time.Time       `json:"created_at"`
	State    string          `json:"state"`
	Error    string          `json:"error,omitempty"`
	// Images are the pictures of an e-mail (the set its body names as
	// images_key), loaded from the plugin's database for Apply.
	Images []Image `json:"-"`
}

// Image is a picture of an e-mail of a plugin (ewiki_outbox.put_images).
type Image struct {
	CID         string
	ContentType string
	Data        []byte
}

// Applier makes the consequence of an entry in the wiki. It must, in one
// transaction of the wiki's database, record (plugin, uid) in
// sdk_outbox_done and make the consequence only if that row is new.
// ErrNotGranted or ErrInvalid (wrapped) fails the entry at once.
type Applier func(ctx context.Context, pluginID string, e Entry) error

// TakeOnce records in tx (a transaction of the wiki's database) that the
// entry uid of the plugin is taken over. False: it was before, so its
// consequence exists already and must not be made again.
func TakeOnce(ctx context.Context, tx pgx.Tx, pluginID, uid string) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO sdk_outbox_done (plugin_id, uid) VALUES ($1, $2) ON CONFLICT DO NOTHING`, pluginID, uid)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ErrNotGranted: the grant for the entry's kind was withdrawn since it
// was written.
var ErrNotGranted = errors.New("the grant for this kind is not confirmed (any more)")

// ErrInvalid: the entry breaks a rule the wiki checks again on taking it
// over (the database functions check it first); it fails at once.
var ErrInvalid = errors.New("the entry is not valid")

// outboxSQL makes the outbox (run as its owner role in the plugin's
// database). {{role}} is the plugin's role.
const outboxSQL = `
CREATE TABLE IF NOT EXISTS ewiki_outbox.entries (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    uid             uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    idempotency_key text NOT NULL UNIQUE CHECK (length(idempotency_key) BETWEEN 1 AND 200),
    ordering_key    text CHECK (length(ordering_key) BETWEEN 1 AND 200),
    kind            text NOT NULL,
    body            jsonb NOT NULL,
    state           text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'done', 'failed')),
    attempts        integer NOT NULL DEFAULT 0,
    next_at         timestamptz NOT NULL DEFAULT now(),
    last_error      text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    done_at         timestamptz
);
CREATE INDEX IF NOT EXISTS entries_open ON ewiki_outbox.entries (next_at, id) WHERE state = 'open';
CREATE INDEX IF NOT EXISTS entries_created ON ewiki_outbox.entries (created_at);
CREATE TABLE IF NOT EXISTS ewiki_outbox.config (
    one        boolean PRIMARY KEY DEFAULT true CHECK (one),
    plugin_id  text NOT NULL,
    kinds      text[] NOT NULL,
    max_bytes  integer NOT NULL,
    max_open   integer NOT NULL,
    per_minute integer NOT NULL,
    notify_kinds text[] NOT NULL DEFAULT '{}',
    mail_external    boolean NOT NULL DEFAULT false,
    mail_html        boolean NOT NULL DEFAULT false,
    mail_attachments boolean NOT NULL DEFAULT false,
    mail_bulk        boolean NOT NULL DEFAULT false,
    emits            text[] NOT NULL DEFAULT '{}'
);
ALTER TABLE ewiki_outbox.config ADD COLUMN IF NOT EXISTS mail_bulk boolean NOT NULL DEFAULT false;
ALTER TABLE ewiki_outbox.config ADD COLUMN IF NOT EXISTS emits text[] NOT NULL DEFAULT '{}';
ALTER TABLE ewiki_outbox.config ADD COLUMN IF NOT EXISTS max_image_bytes integer NOT NULL DEFAULT 5242880;

-- The pictures of e-mails (cid:), kept once per set for all entries that
-- name the set (list mail goes out in many portions). A set stays while
-- an open or failed entry names it.
CREATE TABLE IF NOT EXISTS ewiki_outbox.images (
    set_key      text NOT NULL CHECK (length(set_key) BETWEEN 1 AND 200),
    cid          text NOT NULL CHECK (cid ~ '^[A-Za-z0-9._-]{1,64}@[A-Za-z0-9.-]{1,100}$'),
    content_type text NOT NULL CHECK (content_type IN ('image/png', 'image/jpeg', 'image/gif', 'image/webp')),
    data         bytea NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (set_key, cid)
);

CREATE OR REPLACE FUNCTION ewiki_outbox.put(p_kind text, p_body jsonb, p_key text, p_order text)
RETURNS boolean LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $f$
DECLARE
    c ewiki_outbox.config;
    n integer;
BEGIN
    SELECT * INTO c FROM ewiki_outbox.config;
    IF NOT FOUND OR NOT (p_kind = ANY (c.kinds)) THEN
        RAISE EXCEPTION 'ewiki_outbox: the kind % is not confirmed for this plugin', p_kind USING ERRCODE = '42501';
    END IF;
    IF octet_length(p_body::text) > c.max_bytes THEN
        RAISE EXCEPTION 'ewiki_outbox: the entry is larger than % bytes', c.max_bytes USING ERRCODE = '54000';
    END IF;
    IF p_key IS NOT NULL AND (length(p_key) NOT BETWEEN 1 AND 200) THEN
        RAISE EXCEPTION 'ewiki_outbox: idempotency key of 1 to 200 characters' USING ERRCODE = '22023';
    END IF;
    IF p_order IS NOT NULL AND (length(p_order) NOT BETWEEN 1 AND 200) THEN
        RAISE EXCEPTION 'ewiki_outbox: ordering key of 1 to 200 characters' USING ERRCODE = '22023';
    END IF;
    SELECT count(*) INTO n FROM ewiki_outbox.entries WHERE state = 'open';
    IF n >= c.max_open THEN
        RAISE EXCEPTION 'ewiki_outbox: % entries are waiting; no more for now', n USING ERRCODE = '53400';
    END IF;
    SELECT count(*) INTO n FROM ewiki_outbox.entries WHERE created_at > now() - interval '1 minute';
    IF n >= c.per_minute THEN
        RAISE EXCEPTION 'ewiki_outbox: more than % entries per minute', c.per_minute USING ERRCODE = '53400';
    END IF;
    INSERT INTO ewiki_outbox.entries (idempotency_key, ordering_key, kind, body)
    VALUES (coalesce(p_key, gen_random_uuid()::text), p_order, p_kind, p_body)
    ON CONFLICT (idempotency_key) DO NOTHING;
    RETURN FOUND;
END
$f$;

CREATE OR REPLACE FUNCTION ewiki_outbox.audit(site text, action text, entity_type text, entity_id bigint, detail jsonb,
    idempotency_key text DEFAULT NULL, ordering_key text DEFAULT NULL)
RETURNS boolean LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $f$
DECLARE
    c ewiki_outbox.config;
    k text;
BEGIN
    SELECT * INTO c FROM ewiki_outbox.config;
    IF site IS NULL OR site !~ '^[a-z][a-z0-9_]{0,30}$' THEN
        RAISE EXCEPTION 'ewiki_outbox.audit: site is the name of a site of the wiki' USING ERRCODE = '22023';
    END IF;
    IF action IS NULL OR action !~ '^[a-z0-9][a-z0-9._-]{0,119}$' OR left(action, length(c.plugin_id) + 1) <> c.plugin_id || '.' THEN
        RAISE EXCEPTION 'ewiki_outbox.audit: the action begins with the plugin id (%.)', c.plugin_id USING ERRCODE = '22023';
    END IF;
    IF entity_type IS NULL OR entity_type !~ '^[a-z][a-z0-9_.-]{0,59}$' THEN
        RAISE EXCEPTION 'ewiki_outbox.audit: entity_type of lower case letters, digits, _ . -' USING ERRCODE = '22023';
    END IF;
    IF detail IS NULL OR jsonb_typeof(detail) <> 'object' THEN
        RAISE EXCEPTION 'ewiki_outbox.audit: detail is a JSON object' USING ERRCODE = '22023';
    END IF;
    FOR k IN SELECT jsonb_object_keys(detail) LOOP
        IF k ~* '(password|secret|token)' OR k ~* '_key$' THEN
            RAISE EXCEPTION 'ewiki_outbox.audit: the field % looks like a secret; secrets never go into the audit log', k USING ERRCODE = '22023';
        END IF;
        IF k = 'plugin' THEN
            RAISE EXCEPTION 'ewiki_outbox.audit: the field plugin is set by the wiki' USING ERRCODE = '22023';
        END IF;
    END LOOP;
    RETURN ewiki_outbox.put('audit', jsonb_build_object('site', site, 'action', action, 'entity_type', entity_type,
        'entity_id', entity_id, 'detail', detail), idempotency_key, ordering_key);
END
$f$;

CREATE OR REPLACE FUNCTION ewiki_outbox.event(site text, type text, object_kind text, object_id bigint, payload jsonb,
    idempotency_key text DEFAULT NULL, ordering_key text DEFAULT NULL)
RETURNS boolean LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $f$
DECLARE
    c ewiki_outbox.config;
BEGIN
    SELECT * INTO c FROM ewiki_outbox.config;
    IF site IS NULL OR site !~ '^[a-z][a-z0-9_]{0,30}$' THEN
        RAISE EXCEPTION 'ewiki_outbox.event: site is the name of a site of the wiki' USING ERRCODE = '22023';
    END IF;
    IF type IS NULL OR NOT (type = ANY (c.emits)) THEN
        RAISE EXCEPTION 'ewiki_outbox.event: the event % is not in the manifest (emits)', type USING ERRCODE = '22023';
    END IF;
    IF object_id IS NULL OR object_id <= 0 OR object_kind IS NULL OR NOT (object_kind IN ('element', 'category', 'person')
       OR (left(object_kind, length(c.plugin_id) + 1) = c.plugin_id || '.' AND object_kind ~ '^[a-z0-9][a-z0-9._-]{0,99}$')) THEN
        RAISE EXCEPTION 'ewiki_outbox.event: the object is an element, a category, a person or a kind of the plugin (%.…), with its id', c.plugin_id USING ERRCODE = '22023';
    END IF;
    IF payload IS NULL OR jsonb_typeof(payload) <> 'object' THEN
        RAISE EXCEPTION 'ewiki_outbox.event: payload is a JSON object' USING ERRCODE = '22023';
    END IF;
    RETURN ewiki_outbox.put('event', jsonb_build_object('site', site, 'type', type, 'object_kind', object_kind,
        'object_id', object_id, 'payload', payload), idempotency_key, ordering_key);
END
$f$;

CREATE OR REPLACE FUNCTION ewiki_outbox.notify(site text, kind text, people bigint[], groups bigint[], title jsonb, body jsonb,
    link text DEFAULT NULL, object_kind text DEFAULT NULL, object_id bigint DEFAULT NULL,
    idempotency_key text DEFAULT NULL, ordering_key text DEFAULT NULL)
RETURNS boolean LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $f$
DECLARE
    c ewiki_outbox.config;
    t jsonb;
    lang text;
    v jsonb;
BEGIN
    SELECT * INTO c FROM ewiki_outbox.config;
    IF site IS NULL OR site !~ '^[a-z][a-z0-9_]{0,30}$' THEN
        RAISE EXCEPTION 'ewiki_outbox.notify: site is the name of a site of the wiki' USING ERRCODE = '22023';
    END IF;
    IF kind IS NULL OR NOT (kind = ANY (c.notify_kinds)) THEN
        RAISE EXCEPTION 'ewiki_outbox.notify: the kind % is not in the manifest (notification_kinds)', kind USING ERRCODE = '22023';
    END IF;
    IF coalesce(cardinality(people), 0) + coalesce(cardinality(groups), 0) = 0 THEN
        RAISE EXCEPTION 'ewiki_outbox.notify: no recipients' USING ERRCODE = '22023';
    END IF;
    IF coalesce(cardinality(people), 0) > 1000 OR coalesce(cardinality(groups), 0) > 100 THEN
        RAISE EXCEPTION 'ewiki_outbox.notify: at most 1000 people and 100 groups' USING ERRCODE = '54000';
    END IF;
    IF array_position(people, NULL) IS NOT NULL OR array_position(groups, NULL) IS NOT NULL
       OR EXISTS (SELECT 1 FROM unnest(people) p WHERE p <= 0) OR EXISTS (SELECT 1 FROM unnest(groups) g WHERE g <= 0) THEN
        RAISE EXCEPTION 'ewiki_outbox.notify: recipients are ids of people and groups' USING ERRCODE = '22023';
    END IF;
    FOREACH t IN ARRAY ARRAY[title, body] LOOP
        IF t IS NULL OR jsonb_typeof(t) <> 'object' OR t = '{}'::jsonb THEN
            RAISE EXCEPTION 'ewiki_outbox.notify: title and body are objects of language and text' USING ERRCODE = '22023';
        END IF;
        FOR lang, v IN SELECT * FROM jsonb_each(t) LOOP
            IF lang !~ '^[a-z]{2,3}(-[A-Za-z0-9]{1,8})?$' OR jsonb_typeof(v) <> 'string' THEN
                RAISE EXCEPTION 'ewiki_outbox.notify: title and body are objects of language and text' USING ERRCODE = '22023';
            END IF;
        END LOOP;
    END LOOP;
    IF EXISTS (SELECT 1 FROM jsonb_each_text(title) e WHERE length(e.value) NOT BETWEEN 1 AND 200)
       OR EXISTS (SELECT 1 FROM jsonb_each_text(body) e WHERE length(e.value) > 2000) THEN
        RAISE EXCEPTION 'ewiki_outbox.notify: a title of 1 to 200 characters, a text of at most 2000' USING ERRCODE = '22023';
    END IF;
    IF link IS NOT NULL AND (link !~ '^/[^/\\]' OR length(link) > 500 OR link ~ '[[:cntrl:][:space:]]') THEN
        RAISE EXCEPTION 'ewiki_outbox.notify: the link is a path inside the wiki' USING ERRCODE = '22023';
    END IF;
    IF (object_kind IS NULL) <> (object_id IS NULL) OR (object_kind IS NOT NULL AND object_kind NOT IN ('element', 'category')) OR object_id <= 0 THEN
        RAISE EXCEPTION 'ewiki_outbox.notify: the object is an element or a category, with its id' USING ERRCODE = '22023';
    END IF;
    RETURN ewiki_outbox.put('notification', jsonb_build_object('site', site, 'kind', kind, 'people', coalesce(to_jsonb(people), '[]'),
        'groups', coalesce(to_jsonb(groups), '[]'), 'title', title, 'body', body, 'link', link,
        'object_kind', object_kind, 'object_id', object_id), idempotency_key, ordering_key);
END
$f$;

-- The pictures of e-mails: a set of at most 30 pictures (PNG, JPEG, GIF,
-- WebP; no SVG, which can carry scripts) of at most max_image_bytes
-- together, named by the plugin's key; e-mails name the set (images_key)
-- and show a picture with <img src="cid:…">. Only where HTML in e-mails is
-- allowed. A set that exists already stays as it is (the same key again
-- is a repetition).
CREATE OR REPLACE FUNCTION ewiki_outbox.put_images(p_key text, images jsonb)
RETURNS boolean LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $f$
DECLARE
    c ewiki_outbox.config;
    total bigint;
BEGIN
    SELECT * INTO c FROM ewiki_outbox.config;
    IF NOT FOUND OR NOT ('mail' = ANY (c.kinds) OR 'bulk_mail' = ANY (c.kinds)) THEN
        RAISE EXCEPTION 'ewiki_outbox.put_images: e-mail is not confirmed for this plugin' USING ERRCODE = '42501';
    END IF;
    IF NOT c.mail_html THEN
        RAISE EXCEPTION 'ewiki_outbox.put_images: HTML is not allowed for this plugin (its settings in the administration)' USING ERRCODE = '42501';
    END IF;
    IF p_key IS NULL OR length(p_key) NOT BETWEEN 1 AND 200 THEN
        RAISE EXCEPTION 'ewiki_outbox.put_images: a key of 1 to 200 characters' USING ERRCODE = '22023';
    END IF;
    IF images IS NULL OR jsonb_typeof(images) <> 'array' OR jsonb_array_length(images) NOT BETWEEN 1 AND 30
       OR EXISTS (SELECT 1 FROM jsonb_array_elements(images) a
           WHERE jsonb_typeof(a) <> 'object' OR (SELECT count(*) FROM jsonb_object_keys(a)) <> 3
              OR jsonb_typeof(a->'cid') IS DISTINCT FROM 'string' OR a->>'cid' !~ '^[A-Za-z0-9._-]{1,64}@[A-Za-z0-9.-]{1,100}$'
              OR jsonb_typeof(a->'content_type') IS DISTINCT FROM 'string' OR a->>'content_type' NOT IN ('image/png', 'image/jpeg', 'image/gif', 'image/webp')
              OR jsonb_typeof(a->'data') IS DISTINCT FROM 'string' OR a->>'data' !~ '^[A-Za-z0-9+/]+={0,2}$')
       OR (SELECT count(DISTINCT a->>'cid') FROM jsonb_array_elements(images) a) <> jsonb_array_length(images) THEN
        RAISE EXCEPTION 'ewiki_outbox.put_images: 1 to 30 pictures, each with its own cid, a content_type (PNG, JPEG, GIF, WebP) and data (base64)' USING ERRCODE = '22023';
    END IF;
    SELECT sum(octet_length(decode(a->>'data', 'base64'))) INTO total FROM jsonb_array_elements(images) a;
    IF total > c.max_image_bytes THEN
        RAISE EXCEPTION 'ewiki_outbox.put_images: the pictures are larger than % bytes together', c.max_image_bytes USING ERRCODE = '54000';
    END IF;
    IF EXISTS (SELECT 1 FROM ewiki_outbox.images WHERE set_key = p_key) THEN
        RETURN false;
    END IF;
    INSERT INTO ewiki_outbox.images (set_key, cid, content_type, data)
    SELECT p_key, a->>'cid', a->>'content_type', decode(a->>'data', 'base64') FROM jsonb_array_elements(images) a;
    RETURN true;
END
$f$;

-- the e-mail functions name a set of pictures since images_key was added,
DROP FUNCTION IF EXISTS ewiki_outbox.mail(text, bigint[], bigint[], jsonb, jsonb, text, text, text[], jsonb, jsonb);
DROP FUNCTION IF EXISTS ewiki_outbox.bulk_mail(text, jsonb, jsonb, jsonb, jsonb, text, text);
-- and a preview text (preheader) since it was added
DROP FUNCTION IF EXISTS ewiki_outbox.mail(text, bigint[], bigint[], jsonb, jsonb, text, text, text[], jsonb, jsonb, text);
DROP FUNCTION IF EXISTS ewiki_outbox.bulk_mail(text, jsonb, jsonb, jsonb, jsonb, text, text, text);

CREATE OR REPLACE FUNCTION ewiki_outbox.mail(site text, people bigint[], groups bigint[], subject jsonb, body jsonb,
    idempotency_key text DEFAULT NULL, ordering_key text DEFAULT NULL,
    addresses text[] DEFAULT NULL, html jsonb DEFAULT NULL, attachments jsonb DEFAULT NULL, images_key text DEFAULT NULL,
    preheader jsonb DEFAULT NULL)
RETURNS boolean LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $f$
DECLARE
    c ewiki_outbox.config;
    t jsonb;
    lang text;
    v jsonb;
BEGIN
    SELECT * INTO c FROM ewiki_outbox.config;
    IF site IS NULL OR site !~ '^[a-z][a-z0-9_]{0,30}$' THEN
        RAISE EXCEPTION 'ewiki_outbox.mail: site is the name of a site of the wiki' USING ERRCODE = '22023';
    END IF;
    IF coalesce(cardinality(people), 0) + coalesce(cardinality(groups), 0) + coalesce(cardinality(addresses), 0) = 0 THEN
        RAISE EXCEPTION 'ewiki_outbox.mail: no recipients' USING ERRCODE = '22023';
    END IF;
    IF coalesce(cardinality(people), 0) > 1000 OR coalesce(cardinality(groups), 0) > 100 OR coalesce(cardinality(addresses), 0) > 100 THEN
        RAISE EXCEPTION 'ewiki_outbox.mail: at most 1000 people, 100 groups and 100 addresses' USING ERRCODE = '54000';
    END IF;
    IF array_position(people, NULL) IS NOT NULL OR array_position(groups, NULL) IS NOT NULL
       OR EXISTS (SELECT 1 FROM unnest(people) p WHERE p <= 0) OR EXISTS (SELECT 1 FROM unnest(groups) g WHERE g <= 0) THEN
        RAISE EXCEPTION 'ewiki_outbox.mail: recipients are ids of people and groups' USING ERRCODE = '22023';
    END IF;
    IF coalesce(cardinality(addresses), 0) > 0 THEN
        IF NOT c.mail_external THEN
            RAISE EXCEPTION 'ewiki_outbox.mail: e-mail to other addresses is not allowed for this plugin (its settings in the administration)' USING ERRCODE = '42501';
        END IF;
        IF array_position(addresses, NULL) IS NOT NULL OR EXISTS (SELECT 1 FROM unnest(addresses) a
            WHERE length(a) > 254 OR a !~ '^[^@[:space:][:cntrl:]<>(),;:"\\]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$') THEN
            RAISE EXCEPTION 'ewiki_outbox.mail: an address is not a plain e-mail address' USING ERRCODE = '22023';
        END IF;
    END IF;
    IF html IS NOT NULL AND NOT c.mail_html THEN
        RAISE EXCEPTION 'ewiki_outbox.mail: HTML is not allowed for this plugin (its settings in the administration)' USING ERRCODE = '42501';
    END IF;
    IF attachments IS NOT NULL AND NOT c.mail_attachments THEN
        RAISE EXCEPTION 'ewiki_outbox.mail: attachments are not allowed for this plugin (its settings in the administration)' USING ERRCODE = '42501';
    END IF;
    FOREACH t IN ARRAY ARRAY[subject, body, coalesce(html, '{"en": "x"}')] LOOP
        IF t IS NULL OR jsonb_typeof(t) <> 'object' OR t = '{}'::jsonb THEN
            RAISE EXCEPTION 'ewiki_outbox.mail: subject, body and html are objects of language and text' USING ERRCODE = '22023';
        END IF;
        FOR lang, v IN SELECT * FROM jsonb_each(t) LOOP
            IF lang !~ '^[a-z]{2,3}(-[A-Za-z0-9]{1,8})?$' OR jsonb_typeof(v) <> 'string' THEN
                RAISE EXCEPTION 'ewiki_outbox.mail: subject, body and html are objects of language and text' USING ERRCODE = '22023';
            END IF;
        END LOOP;
    END LOOP;
    IF EXISTS (SELECT 1 FROM jsonb_each_text(subject) e WHERE length(e.value) NOT BETWEEN 1 AND 200 OR e.value ~ '[[:cntrl:]]')
       OR EXISTS (SELECT 1 FROM jsonb_each_text(body) e WHERE length(e.value) NOT BETWEEN 1 AND 20000) THEN
        RAISE EXCEPTION 'ewiki_outbox.mail: a subject of 1 to 200 characters on one line, a text of 1 to 20000' USING ERRCODE = '22023';
    END IF;
    IF attachments IS NOT NULL AND (jsonb_typeof(attachments) <> 'array' OR jsonb_array_length(attachments) NOT BETWEEN 1 AND 10
       OR EXISTS (SELECT 1 FROM jsonb_array_elements(attachments) a
           WHERE jsonb_typeof(a) <> 'object' OR (SELECT count(*) FROM jsonb_object_keys(a)) <> 3
              OR jsonb_typeof(a->'name') IS DISTINCT FROM 'string' OR length(a->>'name') NOT BETWEEN 1 AND 200
              OR jsonb_typeof(a->'content_type') IS DISTINCT FROM 'string' OR a->>'content_type' !~ '^[a-z0-9][a-z0-9!#$&^_.+-]{0,63}/[a-z0-9][a-z0-9!#$&^_.+-]{0,63}$'
              OR jsonb_typeof(a->'data') IS DISTINCT FROM 'string' OR a->>'data' !~ '^[A-Za-z0-9+/]*={0,2}$')) THEN
        RAISE EXCEPTION 'ewiki_outbox.mail: attachments are 1 to 10 objects of name, content_type and data (base64)' USING ERRCODE = '22023';
    END IF;
    IF images_key IS NOT NULL AND (html IS NULL OR NOT EXISTS (SELECT 1 FROM ewiki_outbox.images i WHERE i.set_key = images_key)) THEN
        RAISE EXCEPTION 'ewiki_outbox.mail: images_key names a set of pictures (ewiki_outbox.put_images) of an e-mail with HTML' USING ERRCODE = '22023';
    END IF;
    -- the preview text mail programs show next to the subject: per
    -- language one line of at most 200 characters, only with HTML
    IF preheader IS NOT NULL AND (html IS NULL OR jsonb_typeof(preheader) <> 'object' OR preheader = '{}'::jsonb
       OR EXISTS (SELECT 1 FROM jsonb_each(preheader) e WHERE e.key !~ '^[a-z]{2,3}(-[A-Za-z0-9]{1,8})?$' OR jsonb_typeof(e.value) <> 'string'
           OR length(e.value #>> '{}') NOT BETWEEN 1 AND 200 OR (e.value #>> '{}') ~ '[[:cntrl:]]')) THEN
        RAISE EXCEPTION 'ewiki_outbox.mail: preheader is an object of language and a text of 1 to 200 characters on one line, of an e-mail with HTML' USING ERRCODE = '22023';
    END IF;
    RETURN ewiki_outbox.put('mail', jsonb_build_object('site', site, 'people', coalesce(to_jsonb(people), '[]'),
        'groups', coalesce(to_jsonb(groups), '[]'), 'addresses', coalesce(to_jsonb(addresses), '[]'), 'subject', subject, 'body', body,
        'html', html, 'attachments', coalesce(attachments, '[]'), 'images_key', images_key, 'preheader', preheader), idempotency_key, ordering_key);
END
$f$;

-- List mail to the plugin's subscribers (one portion): one message each,
-- with the address to leave the list that the wiki adds ({{unsubscribe_url}}
-- must be in every text). The wiki checks everything again when it takes
-- the entry over and skips subscriptions that left.
CREATE OR REPLACE FUNCTION ewiki_outbox.bulk_mail(site text, recipients jsonb, subject jsonb, body jsonb,
    html jsonb DEFAULT NULL, idempotency_key text DEFAULT NULL, ordering_key text DEFAULT NULL, images_key text DEFAULT NULL,
    preheader jsonb DEFAULT NULL)
RETURNS boolean LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $f$
DECLARE
    c ewiki_outbox.config;
    t jsonb;
    lang text;
    v jsonb;
BEGIN
    SELECT * INTO c FROM ewiki_outbox.config;
    IF NOT c.mail_bulk THEN
        RAISE EXCEPTION 'ewiki_outbox.bulk_mail: list mail is not allowed for this plugin (its settings in the administration)' USING ERRCODE = '42501';
    END IF;
    IF site IS NULL OR site !~ '^[a-z][a-z0-9_]{0,30}$' THEN
        RAISE EXCEPTION 'ewiki_outbox.bulk_mail: site is the name of a site of the wiki' USING ERRCODE = '22023';
    END IF;
    IF html IS NOT NULL AND NOT c.mail_html THEN
        RAISE EXCEPTION 'ewiki_outbox.bulk_mail: HTML is not allowed for this plugin (its settings in the administration)' USING ERRCODE = '42501';
    END IF;
    IF recipients IS NULL OR jsonb_typeof(recipients) <> 'array' OR jsonb_array_length(recipients) NOT BETWEEN 1 AND 1000
       OR EXISTS (SELECT 1 FROM jsonb_array_elements(recipients) r
           WHERE jsonb_typeof(r) <> 'object'
              OR jsonb_typeof(r->'address') IS DISTINCT FROM 'string' OR length(r->>'address') > 254
              OR r->>'address' !~ '^[^@[:space:][:cntrl:]<>(),;:"\\]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$'
              OR jsonb_typeof(r->'subscription') IS DISTINCT FROM 'number' OR (r->>'subscription') !~ '^[1-9][0-9]{0,17}$'
              OR (r ? 'lang' AND (jsonb_typeof(r->'lang') <> 'string' OR r->>'lang' !~ '^[a-z]{2,3}(-[A-Za-z0-9]{1,8})?$'))
              OR (r ? 'vars' AND (jsonb_typeof(r->'vars') <> 'object' OR (SELECT count(*) FROM jsonb_object_keys(r->'vars')) > 10
                  OR EXISTS (SELECT 1 FROM jsonb_each(r->'vars') x WHERE x.key !~ '^[a-z][a-z0-9_]{0,30}$'
                      OR jsonb_typeof(x.value) <> 'string' OR length(x.value #>> '{}') > 200)))
              OR EXISTS (SELECT 1 FROM jsonb_object_keys(r) k WHERE k NOT IN ('address', 'subscription', 'lang', 'vars'))) THEN
        RAISE EXCEPTION 'ewiki_outbox.bulk_mail: recipients are 1 to 1000 objects of address, subscription, lang and vars' USING ERRCODE = '22023';
    END IF;
    FOREACH t IN ARRAY ARRAY[subject, body, coalesce(html, '{"en": "{{unsubscribe_url}}"}')] LOOP
        IF t IS NULL OR jsonb_typeof(t) <> 'object' OR t = '{}'::jsonb THEN
            RAISE EXCEPTION 'ewiki_outbox.bulk_mail: subject, body and html are objects of language and text' USING ERRCODE = '22023';
        END IF;
        FOR lang, v IN SELECT * FROM jsonb_each(t) LOOP
            IF lang !~ '^[a-z]{2,3}(-[A-Za-z0-9]{1,8})?$' OR jsonb_typeof(v) <> 'string' THEN
                RAISE EXCEPTION 'ewiki_outbox.bulk_mail: subject, body and html are objects of language and text' USING ERRCODE = '22023';
            END IF;
        END LOOP;
    END LOOP;
    IF EXISTS (SELECT 1 FROM jsonb_each_text(subject) e WHERE length(e.value) NOT BETWEEN 1 AND 200 OR e.value ~ '[[:cntrl:]]')
       OR EXISTS (SELECT 1 FROM jsonb_each_text(body) e WHERE length(e.value) NOT BETWEEN 1 AND 20000 OR strpos(e.value, '{{unsubscribe_url}}') = 0)
       OR EXISTS (SELECT 1 FROM jsonb_each_text(coalesce(html, '{}')) e WHERE strpos(e.value, '{{unsubscribe_url}}') = 0) THEN
        RAISE EXCEPTION 'ewiki_outbox.bulk_mail: a subject of 1 to 200 characters on one line, a text of 1 to 20000 with {{unsubscribe_url}}' USING ERRCODE = '22023';
    END IF;
    IF images_key IS NOT NULL AND (html IS NULL OR NOT EXISTS (SELECT 1 FROM ewiki_outbox.images i WHERE i.set_key = images_key)) THEN
        RAISE EXCEPTION 'ewiki_outbox.bulk_mail: images_key names a set of pictures (ewiki_outbox.put_images) of an e-mail with HTML' USING ERRCODE = '22023';
    END IF;
    -- the preview text mail programs show next to the subject: per
    -- language one line of at most 200 characters, only with HTML
    IF preheader IS NOT NULL AND (html IS NULL OR jsonb_typeof(preheader) <> 'object' OR preheader = '{}'::jsonb
       OR EXISTS (SELECT 1 FROM jsonb_each(preheader) e WHERE e.key !~ '^[a-z]{2,3}(-[A-Za-z0-9]{1,8})?$' OR jsonb_typeof(e.value) <> 'string'
           OR length(e.value #>> '{}') NOT BETWEEN 1 AND 200 OR (e.value #>> '{}') ~ '[[:cntrl:]]')) THEN
        RAISE EXCEPTION 'ewiki_outbox.bulk_mail: preheader is an object of language and a text of 1 to 200 characters on one line, of an e-mail with HTML' USING ERRCODE = '22023';
    END IF;
    RETURN ewiki_outbox.put('bulk_mail', jsonb_build_object('site', site, 'recipients', recipients, 'subject', subject, 'body', body,
        'html', html, 'images_key', images_key, 'preheader', preheader), idempotency_key, ordering_key);
END
$f$;

CREATE OR REPLACE FUNCTION ewiki_outbox.wake() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $f$
BEGIN
    PERFORM pg_notify('ewiki_outbox', '');
    RETURN NULL;
END
$f$;
CREATE OR REPLACE TRIGGER entries_wake AFTER INSERT ON ewiki_outbox.entries FOR EACH STATEMENT EXECUTE FUNCTION ewiki_outbox.wake();

REVOKE ALL ON ALL TABLES IN SCHEMA ewiki_outbox FROM PUBLIC;
REVOKE ALL ON ALL FUNCTIONS IN SCHEMA ewiki_outbox FROM PUBLIC;
GRANT USAGE ON SCHEMA ewiki_outbox TO {{role}};
-- the plugin may read what the administration allowed it (no limits, no entries)
GRANT SELECT (mail_external, mail_html, mail_attachments, mail_bulk, max_image_bytes) ON ewiki_outbox.config TO {{role}};
GRANT EXECUTE ON FUNCTION ewiki_outbox.audit(text, text, text, bigint, jsonb, text, text) TO {{role}};
GRANT EXECUTE ON FUNCTION ewiki_outbox.notify(text, text, bigint[], bigint[], jsonb, jsonb, text, text, bigint, text, text) TO {{role}};
GRANT EXECUTE ON FUNCTION ewiki_outbox.mail(text, bigint[], bigint[], jsonb, jsonb, text, text, text[], jsonb, jsonb, text, jsonb) TO {{role}};
GRANT EXECUTE ON FUNCTION ewiki_outbox.bulk_mail(text, jsonb, jsonb, jsonb, jsonb, text, text, text, jsonb) TO {{role}};
GRANT EXECUTE ON FUNCTION ewiki_outbox.put_images(text, jsonb) TO {{role}};
GRANT EXECUTE ON FUNCTION ewiki_outbox.event(text, text, text, bigint, jsonb, text, text) TO {{role}};
`

// OutboxLimits are the limits of a plugin's outbox (expert settings).
type OutboxLimits struct {
	MaxBytes    int // size of one entry
	MaxOpen     int // entries waiting at the same time
	PerMinute   int // entries written per minute
	MaxAttempts int // attempts before an entry is failed
	// MaxImageBytes is the size of the pictures of one e-mail together.
	MaxImageBytes int
}

// DefaultOutboxLimits are the defaults of the expert settings.
func DefaultOutboxLimits() OutboxLimits {
	return OutboxLimits{MaxBytes: 64 << 10, MaxOpen: 10000, PerMinute: 6000, MaxAttempts: 10, MaxImageBytes: 5 << 20}
}

// ensureOutbox makes or updates the outbox in the plugin's database
// (c: connected there as the wiki's user) and writes the confirmed kinds
// and limits into its configuration.
func ensureOutbox(ctx context.Context, c *pgx.Conn, acct Account, out Outbound, lim OutboxLimits) error {
	owner := outboxRoleName(acct.Role)
	o, r := pgx.Identifier{owner}.Sanitize(), pgx.Identifier{acct.Role}.Sanitize()
	var wiki string
	if err := c.QueryRow(ctx, `SELECT current_user`).Scan(&wiki); err != nil {
		return err
	}
	var schemaOwner string
	err := c.QueryRow(ctx, `SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = 'ewiki_outbox'`).Scan(&schemaOwner)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if _, err := c.Exec(ctx, `CREATE SCHEMA ewiki_outbox AUTHORIZATION `+o); err != nil {
			return err
		}
	case err != nil:
		return err
	case schemaOwner != owner:
		return fmt.Errorf("%w: the schema ewiki_outbox belongs to %s, not to %s", ErrRefused, schemaOwner, owner)
	}
	kinds := []string{}
	for kind, grant := range outboxKinds {
		if slices.Contains(out.Grants, grant) {
			kinds = append(kinds, kind)
		}
	}
	if len(out.Emits) > 0 {
		kinds = append(kinds, eventKind)
	}
	slices.Sort(kinds)
	emits := slices.Sorted(slices.Values(out.Emits))
	if emits == nil {
		emits = []string{}
	}
	return pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+o); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, strings.ReplaceAll(outboxSQL, "{{role}}", r)); err != nil {
			return err
		}
		w := pgx.Identifier{wiki}.Sanitize()
		if _, err := tx.Exec(ctx, `GRANT SELECT, UPDATE, DELETE ON ewiki_outbox.entries TO `+w+`; GRANT SELECT, DELETE ON ewiki_outbox.images TO `+w+`; GRANT USAGE ON SCHEMA ewiki_outbox TO `+w); err != nil {
			return err
		}
		notifyKinds := slices.Sorted(slices.Values(out.NotifyKinds))
		if notifyKinds == nil {
			notifyKinds = []string{}
		}
		_, err := tx.Exec(ctx, `INSERT INTO ewiki_outbox.config (plugin_id, kinds, max_bytes, max_open, per_minute, notify_kinds,
				mail_external, mail_html, mail_attachments, mail_bulk, emits, max_image_bytes) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT (one) DO UPDATE SET plugin_id = EXCLUDED.plugin_id, kinds = EXCLUDED.kinds, max_bytes = EXCLUDED.max_bytes,
			max_open = EXCLUDED.max_open, per_minute = EXCLUDED.per_minute, notify_kinds = EXCLUDED.notify_kinds,
			mail_external = EXCLUDED.mail_external, mail_html = EXCLUDED.mail_html, mail_attachments = EXCLUDED.mail_attachments,
			mail_bulk = EXCLUDED.mail_bulk, emits = EXCLUDED.emits, max_image_bytes = EXCLUDED.max_image_bytes`,
			acct.PluginID, kinds, lim.MaxBytes, lim.MaxOpen, lim.PerMinute, notifyKinds, out.MailExternal, out.MailHTML, out.MailAttachments, out.MailBulk, emits,
			max(lim.MaxImageBytes, 1))
		return err
	})
}

// Outbox takes over the entries of one plugin's outbox.
type Outbox struct {
	PluginID string
	// Connect connects to the plugin's database as the wiki's user.
	Connect func(ctx context.Context) (*pgx.Conn, error)
	Apply   Applier
	// Forget removes the wiki's records of entries taken over long ago
	// (sdk_outbox_done); called about once an hour.
	Forget func(ctx context.Context, pluginID string) error
	Limits OutboxLimits
	Log    *slog.Logger
	// Poll is how often it looks without a notification (default 30 s).
	Poll time.Duration
}

// Run takes over entries until ctx ends: on each notification of a new
// entry and every Poll, and again after an error (with a pause).
func (o *Outbox) Run(ctx context.Context) {
	poll := o.Poll
	if poll <= 0 {
		poll = 30 * time.Second
	}
	for ctx.Err() == nil {
		// the entries come from the plugin: a panic while taking them over
		// ends this round only, as an error (with the pause)
		if err := safe.Do(o.Log, "plugin outbox", func() error { return o.listen(ctx, poll) }); err != nil && ctx.Err() == nil {
			o.Log.Warn("plugin outbox", "plugin", o.PluginID, "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
		}
	}
}

func (o *Outbox) listen(ctx context.Context, poll time.Duration) error {
	c, err := o.Connect(ctx)
	if err != nil {
		return err
	}
	defer c.Close(context.Background())
	if _, err := c.Exec(ctx, `LISTEN ewiki_outbox`); err != nil {
		return err
	}
	var cleaned time.Time
	for {
		if time.Since(cleaned) > time.Hour {
			if err := o.cleanup(ctx, c); err != nil {
				return err
			}
			cleaned = time.Now()
		}
		for {
			n, err := o.Drain(ctx, c)
			if err != nil {
				return err
			}
			if n == 0 {
				break
			}
		}
		wctx, cancel := context.WithTimeout(ctx, poll)
		_, err := c.WaitForNotification(wctx)
		cancel()
		if err != nil && ctx.Err() != nil {
			return nil
		}
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
	}
}

// doneKeep is how long done entries stay in the plugin's outbox (their
// idempotency keys keep working that long).
const doneKeep = 7 * 24 * time.Hour

// cleanup removes done entries older than doneKeep, and the wiki's
// records of them.
func (o *Outbox) cleanup(ctx context.Context, c *pgx.Conn) error {
	if _, err := c.Exec(ctx, `DELETE FROM ewiki_outbox.entries WHERE state = 'done' AND done_at < now() - $1::interval`,
		fmt.Sprintf("%d seconds", int(doneKeep.Seconds()))); err != nil {
		return err
	}
	// pictures no waiting or failed e-mail names any more (a day of grace
	// for a plugin that writes them before its e-mails)
	if _, err := c.Exec(ctx, `DELETE FROM ewiki_outbox.images i WHERE i.created_at < now() - interval '1 day'
		AND NOT EXISTS (SELECT 1 FROM ewiki_outbox.entries e WHERE e.state IN ('open', 'failed') AND e.body->>'images_key' = i.set_key)`); err != nil {
		return err
	}
	if o.Forget != nil {
		return o.Forget(ctx, o.PluginID)
	}
	return nil
}

// Drain takes over one batch of due entries; it returns how many it
// handled (done or failed for now).
func (o *Outbox) Drain(ctx context.Context, c *pgx.Conn) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
		// an entry waits while an older one of the same ordering key is open
		rows, err := tx.Query(ctx, `SELECT e.id, e.uid::text, e.kind, e.body, e.attempts, e.created_at FROM ewiki_outbox.entries e
			WHERE e.state = 'open' AND e.next_at <= now()
			  AND (e.ordering_key IS NULL OR NOT EXISTS (SELECT 1 FROM ewiki_outbox.entries o
			       WHERE o.ordering_key = e.ordering_key AND o.state = 'open' AND o.id < e.id))
			ORDER BY e.id LIMIT 50 FOR UPDATE SKIP LOCKED`)
		if err != nil {
			return err
		}
		type item struct {
			id int64
			e  Entry
		}
		var items []item
		for rows.Next() {
			var it item
			if err := rows.Scan(&it.id, &it.e.UID, &it.e.Kind, &it.e.Body, &it.e.Attempts, &it.e.Created); err != nil {
				rows.Close()
				return err
			}
			items = append(items, it)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range items {
			if err := loadImages(ctx, tx, &items[i].e); err != nil {
				return err
			}
		}
		for _, it := range items {
			err := o.Apply(ctx, o.PluginID, it.e)
			switch {
			case err == nil:
				_, err = tx.Exec(ctx, `UPDATE ewiki_outbox.entries SET state = 'done', done_at = now(), last_error = '' WHERE id = $1`, it.id)
			case errors.Is(err, ErrNotGranted) || errors.Is(err, ErrInvalid) || it.e.Attempts+1 >= o.Limits.MaxAttempts:
				o.Log.Warn("plugin outbox: entry failed", "plugin", o.PluginID, "uid", it.e.UID, "err", err)
				_, err = tx.Exec(ctx, `UPDATE ewiki_outbox.entries SET state = 'failed', attempts = attempts + 1, last_error = left($2, 1000) WHERE id = $1`, it.id, err.Error())
			default:
				wait := backoff(it.e.Attempts)
				_, err = tx.Exec(ctx, `UPDATE ewiki_outbox.entries SET attempts = attempts + 1, next_at = now() + $2::interval, last_error = left($3, 1000) WHERE id = $1`,
					it.id, fmt.Sprintf("%d milliseconds", wait.Milliseconds()), err.Error())
			}
			if err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

// loadImages loads the pictures of the set an e-mail names (images_key).
func loadImages(ctx context.Context, tx pgx.Tx, e *Entry) error {
	if e.Kind != "mail" && e.Kind != "bulk_mail" {
		return nil
	}
	var b struct {
		ImagesKey string `json:"images_key"`
	}
	if json.Unmarshal(e.Body, &b) != nil || b.ImagesKey == "" {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT cid, content_type, data FROM ewiki_outbox.images WHERE set_key = $1 ORDER BY cid`, b.ImagesKey)
	if err != nil {
		return err
	}
	e.Images, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Image, error) {
		var im Image
		return im, r.Scan(&im.CID, &im.ContentType, &im.Data)
	})
	return err
}

// backoff is the wait before attempt n+2: doubling from 2 s up to an
// hour, with a random part so many entries do not come back together.
func backoff(attempts int) time.Duration {
	d := 2 * time.Second << min(attempts, 11)
	d = min(d, time.Hour)
	return d/2 + time.Duration(rand.Int64N(int64(d/2)+1)) // #nosec G404 -- spreading retries, not a secret
}
