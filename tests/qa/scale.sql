-- Data of a very large wiki for the scale test (tests/qa/local.sh scale).
--
-- Never run this against a real wiki. It writes directly into the tables,
-- with triggers switched off for the bulk (session_replication_role =
-- replica, so it needs a superuser): only the throw-away database of
-- local.sh qualifies. Every row is copied from rows the wiki itself wrote
-- through its API ("qa scale-seed"): the template page :tpl with its
-- revision and properties in the category :root. The token SCALETOKEN in
-- the template is replaced by a word per page, so a search finds some
-- pages, not all.
--
-- Variables (psql -v): root, tpl, admin, readers (group of the QA readers),
-- cats, pages, revs (revisions per page), users, groups, rules (category
-- rules), erules (element rules), props (pages with properties), seed.
\set ON_ERROR_STOP on
\timing on

BEGIN;
SET LOCAL session_replication_role = replica;
-- the schema of the only site (local.sh sets up one), then the shared one
SELECT set_config('search_path', (SELECT string_agg(quote_ident(nspname), ', ') FROM pg_namespace WHERE nspname LIKE 'site\_%') || ', public', true);
DO $$ BEGIN
  IF (SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'site\_%') <> 1 THEN
    RAISE EXCEPTION 'the scale test needs a wiki with exactly one site';
  END IF;
END $$;
SELECT setseed(:seed);
-- psql does not fill in variables inside $$ blocks: they read these
SELECT set_config('scale.root', :'root', true), set_config('scale.tpl', :'tpl', true),
       set_config('scale.cats', :'cats', true), set_config('scale.admin', :'admin', true);

-- refuse a second run and a database that is not the one of the seed
DO $$
DECLARE root bigint := current_setting('scale.root')::bigint; tpl bigint := current_setting('scale.tpl')::bigint;
BEGIN
  IF EXISTS (SELECT 1 FROM categories WHERE parent_id = root) THEN
    RAISE EXCEPTION 'the scale area % already has categories: start from a fresh database', root;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM elements WHERE id = tpl AND category_id = root) THEN
    RAISE EXCEPTION 'template page % not found in category %', tpl, root;
  END IF;
END $$;

-- people and groups (accounts without a password: they only give the
-- rules their size)
INSERT INTO users (username, provider, subject, display_name)
SELECT 'scale-u' || i, 'local', 'scale-u' || i, 'Scale person ' || i FROM generate_series(1, :users) i;
INSERT INTO groups (name, description)
SELECT 'scale-g' || i, 'scale test' FROM generate_series(1, :groups) i;
CREATE TEMP TABLE scale_groups AS SELECT id, row_number() OVER (ORDER BY id) AS n FROM groups WHERE name LIKE 'scale-g%';
CREATE UNIQUE INDEX ON scale_groups (n);
INSERT INTO user_groups (user_id, group_id)
SELECT DISTINCT u.id, g.id FROM users u CROSS JOIN LATERAL generate_series(1, 3) k
JOIN scale_groups g ON g.n = 1 + ((u.id * 7 + k * 13) % :groups)
WHERE u.username LIKE 'scale-u%';

-- the tree: level by level below :root, each parent with four children,
-- until :cats categories exist (depth 9 below the area for 100 000)
CREATE TEMP TABLE scale_cats (id bigint PRIMARY KEY, level int, n bigint);
DO $$
DECLARE root bigint := current_setting('scale.root')::bigint; total bigint := current_setting('scale.cats')::bigint;
        admin bigint := current_setting('scale.admin')::bigint;
        lvl int := 1; made bigint := 0; parents bigint; want bigint;
BEGIN
  WHILE made < total AND lvl <= 12 LOOP
    IF lvl = 1 THEN parents := 1; ELSE SELECT count(*) INTO parents FROM scale_cats WHERE level = lvl - 1; END IF;
    want := least(total - made, parents * 4);
    WITH p AS (
      SELECT id, row_number() OVER (ORDER BY id) - 1 AS k
      FROM (SELECT id FROM scale_cats WHERE level = lvl - 1 UNION ALL SELECT root WHERE lvl = 1) c
    ), ins AS (
      INSERT INTO categories (id, parent_id, path, position, slug, titles, original_lang, created_by)
      SELECT nextval('categories_id_seq'), p.id, '0', i, '', jsonb_build_object('en', 'Scale ' || lvl || '.' || i, 'de', 'Umfang ' || lvl || '.' || i), 'en', admin
      FROM generate_series(0, want - 1) i JOIN p ON p.k = i % parents
      RETURNING id
    )
    INSERT INTO scale_cats SELECT id, lvl, 0 FROM ins;
    made := made + want;
    lvl := lvl + 1;
  END LOOP;
END $$;
-- paths from the parents, level by level
DO $$ DECLARE lvl int; BEGIN
  FOR lvl IN 1..12 LOOP
    UPDATE categories c SET path = p.path || c.id::text::ltree
    FROM categories p, scale_cats s WHERE s.id = c.id AND s.level = lvl AND p.id = c.parent_id;
  END LOOP;
END $$;
UPDATE scale_cats s SET n = x.n FROM (SELECT id, row_number() OVER (ORDER BY id) AS n FROM scale_cats) x WHERE x.id = s.id;
CREATE UNIQUE INDEX ON scale_cats (n);
ANALYZE scale_cats;
INSERT INTO path_slugs (target_type, target_id, lang, parent_id, slug)
SELECT 'category', c.id, l, c.parent_id, 'c' || c.id FROM categories c JOIN scale_cats s ON s.id = c.id CROSS JOIN (VALUES ('en'), ('de')) v(l);

-- pages, spread over the tree, each with :revs revisions in English and a
-- German translation of every second page
CREATE TEMP TABLE scale_pages AS
SELECT nextval('elements_id_seq') AS id, i, (SELECT id FROM scale_cats WHERE n = 1 + (i % (SELECT count(*) FROM scale_cats))) AS cat
FROM generate_series(1, :pages) i;
CREATE INDEX ON scale_pages (i);
ANALYZE scale_pages;
INSERT INTO elements (id, category_id, type, position, original_lang, titles, created_by, updated_by, created_at, updated_at)
SELECT p.id, p.cat, t.type, p.i, t.original_lang,
       CASE WHEN p.i % 2 = 0 THEN jsonb_build_object('en', 'Scale page ' || p.i, 'de', 'Umfangseite ' || p.i) ELSE jsonb_build_object('en', 'Scale page ' || p.i) END,
       :admin, :admin, now() - (p.i % 1000) * interval '1 hour', now() - (p.i % 1000) * interval '1 minute'
FROM scale_pages p, elements t WHERE t.id = :tpl;
INSERT INTO element_revisions (element_id, lang, rev, title, body, created_by, created_at)
SELECT p.id, 'en', r, 'Scale page ' || p.i, replace(t.body::text, 'SCALETOKEN', 'scaleword' || (p.i % 1000))::jsonb, :admin,
       now() - (p.i % 1000) * interval '1 hour' + r * interval '1 second'
FROM scale_pages p CROSS JOIN generate_series(1, :revs) r,
     (SELECT body FROM element_revisions WHERE element_id = :tpl ORDER BY rev DESC LIMIT 1) t;
INSERT INTO element_revisions (element_id, lang, rev, source_rev, title, body, created_by, created_at)
SELECT p.id, 'de', 1, :revs, 'Umfangseite ' || p.i, replace(t.body::text, 'SCALETOKEN', 'umfangwort' || (p.i % 1000))::jsonb, :admin, now()
FROM scale_pages p, (SELECT body FROM element_revisions WHERE element_id = :tpl ORDER BY rev DESC LIMIT 1) t
WHERE p.i % 2 = 0;
INSERT INTO path_slugs (target_type, target_id, lang, parent_id, slug)
SELECT 'element', p.id, 'en', p.cat, 'p' || p.id FROM scale_pages p;
-- the search index as the wiki writes it (content/elements.go, tsvExpr)
INSERT INTO search_docs (element_id, lang, category_id, title, body_text, tags, tsv)
SELECT p.id, 'en', p.cat, 'Scale page ' || p.i, replace(d.body_text, 'SCALETOKEN', 'scaleword' || (p.i % 1000)), '{}',
       setweight(to_tsvector('simple', 'Scale page ' || p.i), 'A') || setweight(to_tsvector('simple', replace(d.body_text, 'SCALETOKEN', 'scaleword' || (p.i % 1000))), 'C')
FROM scale_pages p, search_docs d WHERE d.element_id = :tpl AND d.lang = (SELECT original_lang FROM elements WHERE id = :tpl);
INSERT INTO search_docs (element_id, lang, category_id, title, body_text, tags, tsv)
SELECT p.id, 'de', p.cat, 'Umfangseite ' || p.i, replace(d.body_text, 'SCALETOKEN', 'umfangwort' || (p.i % 1000)), '{}',
       setweight(to_tsvector('simple', 'Umfangseite ' || p.i), 'A') || setweight(to_tsvector('simple', replace(d.body_text, 'SCALETOKEN', 'umfangwort' || (p.i % 1000))), 'C')
FROM scale_pages p, search_docs d WHERE p.i % 2 = 0 AND d.element_id = :tpl AND d.lang = (SELECT original_lang FROM elements WHERE id = :tpl);

-- rules: on random categories of the tree, mostly groups (view, or view
-- and edit), some people; the QA readers in every fifth rule. A rule
-- replaces the inherited ones, so these subtrees are closed to others.
INSERT INTO acl_rules (category_id, subject_type, subject_id, permissions, created_by)
SELECT s.id, x.subject_type, x.subject_id, x.permissions, NULL
FROM generate_series(1, :rules) k
JOIN scale_cats s ON s.n = 1 + ((k * 7919) % (SELECT count(*) FROM scale_cats))
CROSS JOIN LATERAL (SELECT
    CASE WHEN k % 10 = 0 THEN 'user' ELSE 'group' END AS subject_type,
    CASE WHEN k % 5 = 0 THEN :readers
         WHEN k % 10 = 0 THEN (SELECT id FROM users WHERE provider = 'local' AND username = 'scale-u' || (1 + k % :users))
         ELSE (SELECT id FROM scale_groups WHERE n = 1 + k % :groups) END AS subject_id,
    CASE WHEN k % 3 = 0 THEN 3 ELSE 1 END AS permissions) x
WHERE NOT (k % 5 = 0 AND k % 10 = 0);
INSERT INTO acl_rules (category_id, subject_type, subject_id, permissions, created_by)
SELECT s.id, 'group', :readers, 1, NULL
FROM generate_series(1, :rules) k
JOIN scale_cats s ON s.n = 1 + ((k * 7919) % (SELECT count(*) FROM scale_cats))
WHERE k % 10 = 0;
INSERT INTO element_rules (element_id, subject_type, subject_id, permissions, created_by)
SELECT p.id, 'group', (SELECT id FROM scale_groups WHERE n = 1 + p.i % :groups), 1, NULL
FROM scale_pages p WHERE p.i % greatest(1, :pages / greatest(1, :erules)) = 0 LIMIT :erules;

-- properties: copies of the template's values on :props pages
INSERT INTO plugin_prop_values (element_id, key, type, def_id, label, position, raw, txt, num, ts, ts_end, arr, refs, updated_by, block)
SELECT p.id, v.key, v.type, v.def_id, v.label, v.position,
       CASE WHEN v.num IS NOT NULL THEN to_jsonb(p.i % 1000) WHEN v.txt IS NOT NULL THEN to_jsonb('Room ' || (p.i % 500)) ELSE v.raw END,
       CASE WHEN v.txt IS NOT NULL THEN 'Room ' || (p.i % 500) END,
       CASE WHEN v.num IS NOT NULL THEN p.i % 1000 END,
       v.ts, v.ts_end, v.arr, v.refs, :admin, v.block
FROM scale_pages p, plugin_prop_values v
WHERE v.element_id = :tpl AND p.i <= :props;

COMMIT;
SELECT set_config('search_path', (SELECT string_agg(quote_ident(nspname), ', ') FROM pg_namespace WHERE nspname LIKE 'site\_%') || ', public', false);
ANALYZE;
SELECT (SELECT count(*) FROM categories) AS categories, (SELECT count(*) FROM elements) AS elements,
       (SELECT count(*) FROM element_revisions) AS revisions, (SELECT count(*) FROM acl_rules) AS rules,
       (SELECT count(*) FROM element_rules) AS element_rules, (SELECT count(*) FROM users) AS users,
       (SELECT count(*) FROM plugin_prop_values) AS property_values, (SELECT max(nlevel(path)) FROM categories) AS depth,
       pg_size_pretty(pg_database_size(current_database())) AS size;
