-- Submissions of forms (element type content.forms). data holds the values
-- by field id, files the uploaded files ([{field, name, hash, size, mime,
-- comment}]); targets the state of the further targets (e-mail, webhook,
-- property database, workflow) for the delivery worker.
CREATE TABLE plugin_form_submissions (
    id          bigserial PRIMARY KEY,
    element_id  bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    lang        text NOT NULL DEFAULT '',
    data        jsonb NOT NULL DEFAULT '{}',
    files       jsonb NOT NULL DEFAULT '[]',
    user_id     bigint REFERENCES users(id) ON DELETE SET NULL,
    author      text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    seen        boolean NOT NULL DEFAULT false,
    -- delivery of the further targets
    pending     jsonb NOT NULL DEFAULT '[]',
    attempts    int NOT NULL DEFAULT 0,
    next_at     timestamptz,
    last_error  text NOT NULL DEFAULT ''
);
CREATE INDEX plugin_form_submissions_element ON plugin_form_submissions(element_id, created_at DESC);
CREATE INDEX plugin_form_submissions_user ON plugin_form_submissions(element_id, user_id) WHERE user_id IS NOT NULL;
-- the latest submissions of all forms (tile of the dashboard)
CREATE INDEX plugin_form_submissions_recent ON plugin_form_submissions(created_at DESC);
CREATE INDEX plugin_form_submissions_due ON plugin_form_submissions(next_at) WHERE next_at IS NOT NULL;

-- Secret of the form tokens (one row; shared by all nodes of a cluster).
CREATE TABLE plugin_form_secret (
    id      int PRIMARY KEY CHECK (id = 1),
    secret  bytea NOT NULL
);

-- The files sent with a submission are places of the media library, which
-- lists the files of every source (table file_refs of the core, kind
-- content.forms, the submission as ref; plugin.go fileSource checks the
-- rights). The trigger keeps them in the transaction of every change, also
-- when a submission goes with its form or by the retention.
CREATE FUNCTION plugin_form_submissions_file_refs() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP <> 'INSERT' THEN
        DELETE FROM file_refs WHERE plugin = 'content.forms' AND plugin_ref = OLD.id::text;
    END IF;
    IF TG_OP <> 'DELETE' THEN
        INSERT INTO file_refs(hash, plugin, plugin_ref)
            SELECT DISTINCT f.hash, 'content.forms', NEW.id::text
            FROM jsonb_array_elements(CASE WHEN jsonb_typeof(NEW.files) = 'array' THEN NEW.files ELSE '[]' END) x
            JOIN files f ON f.hash = x->>'hash'
            ON CONFLICT DO NOTHING;
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER plugin_form_submissions_file_refs AFTER INSERT OR UPDATE OF files OR DELETE ON plugin_form_submissions
    FOR EACH ROW EXECUTE FUNCTION plugin_form_submissions_file_refs();
