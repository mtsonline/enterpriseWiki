-- The notes of the example plugin. The host runs this with the plugin's
-- own role, in its own schema.
CREATE TABLE notes (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    text       text NOT NULL CHECK (length(text) BETWEEN 1 AND 200),
    author     text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
