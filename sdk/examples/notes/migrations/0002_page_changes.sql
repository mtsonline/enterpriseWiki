-- How often each page of the wiki changed, counted from the events the
-- plugin subscribed to (core.element.*), each event exactly once.
CREATE TABLE page_changes (
    element_id bigint PRIMARY KEY,
    changes    int NOT NULL,
    last_event text NOT NULL
);
