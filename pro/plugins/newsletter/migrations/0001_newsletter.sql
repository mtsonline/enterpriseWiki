-- The data of the newsletters (pro.newsletter). Each newsletter is an
-- element of the wiki (the element type pro.newsletter.newsletter); its id
-- is the column "newsletter" here. The host runs this with the plugin's own
-- role, in its own schema.

-- The newsletters the plugin knows: made with its action, or used by
-- someone with a permission on them (the host checked then that the page
-- is a newsletter). A sign-up is taken only for a newsletter known here,
-- since the public form names it by a number anyone can type. The title
-- is the one of the page when it was last used, for the e-mail of a
-- sign-up.
CREATE TABLE newsletters (
    site        text NOT NULL CHECK (length(site) BETWEEN 1 AND 100),
    id          bigint NOT NULL CHECK (id > 0),
    title       jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(title) = 'object' AND length(title::text) <= 4000),
    -- the footer of every issue and of the e-mail of a sign-up, for
    -- example the imprint the law asks for (set by who manages it)
    footer      text NOT NULL DEFAULT '' CHECK (length(footer) <= 2000),
    -- the name in issues for a contact without one ({{name}})
    name_fallback text NOT NULL DEFAULT '' CHECK (length(name_fallback) <= 100 AND name_fallback !~ '[[:cntrl:]]'),
    -- the e-mail to a contact who confirmed the sign-up (none if empty)
    welcome_subject text NOT NULL DEFAULT '' CHECK (length(welcome_subject) <= 190 AND welcome_subject !~ '[[:cntrl:]]'),
    welcome_body    text NOT NULL DEFAULT '' CHECK (length(welcome_body) <= 10000),
    CHECK ((welcome_subject = '') = (welcome_body = '')),
    -- an issue written as a page starts with a link to its page (useful
    -- where the recipients may view it, for example a public category)
    web_link    boolean NOT NULL DEFAULT false,
    -- issues are plain text (a subject and a text), not pages: "New issue"
    -- makes a text issue
    text_only   boolean NOT NULL DEFAULT false,
    -- the workflow that approves issues before they are sent (approval.go;
    -- 0: no approval)
    approval_workflow bigint NOT NULL DEFAULT 0 CHECK (approval_workflow >= 0),
    -- the page with the block "My subscriptions" (preferences.go) each
    -- issue links to, with a token of the contact's address (0: none)
    preferences_page bigint NOT NULL DEFAULT 0 CHECK (preferences_page >= 0),
    -- issues from the content of the wiki (digest.go): a draft issue from
    -- the new pages of a category every digest_days days, in the name of
    -- the person who set it up (mandate until digest_until); digest_last
    -- is the moment the last issue looked from; digest_error why it stopped
    digest_category  bigint NOT NULL DEFAULT 0 CHECK (digest_category >= 0),
    digest_days      int NOT NULL DEFAULT 7 CHECK (digest_days BETWEEN 1 AND 31),
    digest_recursive boolean NOT NULL DEFAULT false,
    digest_by        bigint,
    digest_mandate   text CHECK (length(digest_mandate) BETWEEN 1 AND 100),
    digest_until     timestamptz,
    digest_last      timestamptz,
    digest_error     text CHECK (length(digest_error) <= 500),
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (site, id)
);

-- The consent texts of sign-ups that were not the default of the form:
-- the version a contact keeps is "custom-" and the start of the hash, the
-- text is kept once here, as proof of what the contact agreed to.
CREATE TABLE consent_texts (
    version     text PRIMARY KEY CHECK (length(version) <= 40),
    text        text NOT NULL CHECK (length(text) BETWEEN 1 AND 500),
    first_used  timestamptz NOT NULL DEFAULT now()
);

-- Contacts of a newsletter. An active contact gets the issues as list mail
-- (ewiki_outbox.bulk_mail); its id is the subscription the wiki puts into
-- the address to leave. A contact that signed up itself is pending until
-- it confirms with the link of the e-mail (double opt-in; only the hash of
-- the token is kept) and is deleted if it does not confirm in time. Data
-- protection: no IP address is kept; who left keeps only a hash of the
-- address (so a later sign-up is a new consent), the address and the name
-- are removed.
CREATE TABLE contacts (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- a newsletter is its site and the id of its page there (the ids of
    -- pages belong to a site)
    site            text NOT NULL CHECK (length(site) BETWEEN 1 AND 100),
    newsletter      bigint NOT NULL CHECK (newsletter > 0),
    address         text CHECK (address IS NULL OR length(address) BETWEEN 3 AND 254),
    -- one line: the name goes into the subject of issues ({{name}})
    name            text NOT NULL DEFAULT '' CHECK (length(name) <= 200 AND name !~ '[[:cntrl:]]'),
    -- the language the contact gets issues in ("" for the wiki's default
    -- language): the version of an issue page in it, if there is one
    lang            text NOT NULL DEFAULT '' CHECK (lang = '' OR lang ~ '^[a-z]{2,3}(-[A-Za-z0-9]{1,8})?$'),
    state           text NOT NULL CHECK (state IN ('pending', 'active', 'left')),
    -- how the contact came: added by a manager of the newsletter (their
    -- id), or signed up itself with the block of a page
    source          text NOT NULL CHECK (source IN ('manager', 'signup', 'wiki')),
    -- the text of the consent the contact gave (its version, see signup.go)
    consent_version text NOT NULL DEFAULT '' CHECK (length(consent_version) <= 40),
    -- for a sign-up: the page of the block, as the person saw it (the
    -- proof of where the consent was given; the wiki names it)
    page_id         bigint CHECK (page_id IS NULL OR page_id > 0),
    page_title      text NOT NULL DEFAULT '' CHECK (length(page_title) <= 500),
    page_path       text NOT NULL DEFAULT '' CHECK (length(page_path) <= 2000),
    -- SHA-256 of the token in the link of the confirmation, while pending
    confirm_hash    bytea CHECK (confirm_hash IS NULL OR length(confirm_hash) = 32),
    confirmed_at    timestamptz,
    added_by        bigint,
    added_at        timestamptz NOT NULL DEFAULT now(),
    left_at         timestamptz,
    -- SHA-256 of the lower-case address, kept after leaving
    address_hash    bytea NOT NULL CHECK (length(address_hash) = 32),
    CHECK ((state = 'left') = (address IS NULL)),
    CHECK ((state = 'pending') = (confirm_hash IS NOT NULL))
);
CREATE UNIQUE INDEX contacts_active ON contacts (site, newsletter, lower(address)) WHERE state = 'active';
CREATE UNIQUE INDEX contacts_pending ON contacts (site, newsletter, lower(address)) WHERE state = 'pending';
CREATE UNIQUE INDEX contacts_confirm ON contacts (confirm_hash) WHERE state = 'pending';
CREATE INDEX contacts_pending_age ON contacts (added_at) WHERE state = 'pending';
CREATE INDEX contacts_newsletter ON contacts (site, newsletter, id);

-- People and groups of the wiki an issue goes to besides the contacts. A
-- manager adds them as they may see them; when an issue is sent, their
-- members (as the sender may see them) become contacts with the source
-- "wiki", except an address that left this newsletter before.
CREATE TABLE audience (
    site        text NOT NULL CHECK (length(site) BETWEEN 1 AND 100),
    newsletter  bigint NOT NULL CHECK (newsletter > 0),
    kind        text NOT NULL CHECK (kind IN ('person', 'group', 'role')),
    ref         bigint NOT NULL CHECK (ref > 0),
    label       text NOT NULL DEFAULT '' CHECK (length(label) <= 300),
    added_by    bigint,
    added_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (site, newsletter, kind, ref)
);

-- Templates of a newsletter: pages of the type pro.newsletter.template in
-- its category (templates.go); the title is the one the page was made
-- with, shown when the page cannot be read.
CREATE TABLE templates (
    site        text NOT NULL CHECK (length(site) BETWEEN 1 AND 100),
    newsletter  bigint NOT NULL CHECK (newsletter > 0),
    element     bigint NOT NULL CHECK (element > 0),
    title       text NOT NULL CHECK (length(title) BETWEEN 1 AND 190),
    created_by  bigint,
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (site, element)
);
CREATE INDEX templates_newsletter ON templates (site, newsletter);

-- Issues of a newsletter: drafts until they are sent, then kept as sent
-- (text, time and the number of recipients) and never changed again.
CREATE TABLE issues (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    site        text NOT NULL CHECK (length(site) BETWEEN 1 AND 100),
    newsletter  bigint NOT NULL CHECK (newsletter > 0),
    -- the limits leave room for "[Test] ", the footer and the line to
    -- leave the list within those of the wiki's mail (200 and 20 000)
    subject     text NOT NULL CHECK (length(subject) BETWEEN 1 AND 190 AND subject !~ '[[:cntrl:]]'),
    -- an issue is a text (body) or a page of the wiki (element, the type
    -- pro.newsletter.issue, written with the editor); revision: the version
    -- of the page that went out
    body        text NOT NULL DEFAULT '' CHECK (length(body) <= 17000),
    element     bigint CHECK (element > 0),
    revision    bigint CHECK (revision > 0),
    state       text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'sent')),
    created_by  bigint,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    sent_by     bigint,
    sent_at     timestamptz,
    recipients  int,
    -- a planned send (schedule.go): the moment, who planned it, the
    -- mandate of that person for this send, whether older translations
    -- were confirmed, the version of the page then; the error of the last
    -- planned send that could not go out, and tries without an answer
    scheduled_at       timestamptz,
    scheduled_by       bigint,
    scheduled_mandate  text CHECK (length(scheduled_mandate) BETWEEN 1 AND 100),
    scheduled_outdated boolean NOT NULL DEFAULT false,
    scheduled_revision bigint CHECK (scheduled_revision > 0),
    schedule_error     text CHECK (length(schedule_error) BETWEEN 1 AND 500),
    schedule_tries     int NOT NULL DEFAULT 0 CHECK (schedule_tries >= 0),
    -- the approval (approval.go): pending, approved or rejected; the
    -- token the case of the workflow carries; what was approved (the
    -- versions of the page, or the text); who asked and whether the issue
    -- goes out right after the approval, with that person's mandate
    review_state       text CHECK (review_state IN ('pending', 'approved', 'rejected')),
    review_seq         bigint,
    review_token       text CHECK (length(review_token) = 32),
    review_fingerprint text CHECK (length(review_fingerprint) <= 200),
    review_by          bigint,
    review_at          timestamptz,
    review_send        boolean NOT NULL DEFAULT false,
    review_outdated    boolean NOT NULL DEFAULT false,
    review_mandate     text CHECK (length(review_mandate) BETWEEN 1 AND 100),
    review_note        text CHECK (length(review_note) <= 1000),
    reviewed_at        timestamptz,
    CHECK ((review_state IS NULL) = (review_token IS NULL)),
    CHECK ((scheduled_at IS NULL) = (scheduled_mandate IS NULL)),
    CHECK (scheduled_at IS NULL OR state = 'draft'),
    CHECK ((state = 'sent') = (sent_at IS NOT NULL)),
    CHECK (element IS NOT NULL OR length(body) >= 1),
    CHECK (revision IS NULL OR element IS NOT NULL)
);
-- a page is the issue of one newsletter
CREATE UNIQUE INDEX issues_element ON issues (site, element) WHERE element IS NOT NULL;
-- the approvals asked for, in order, for the trigger of the workflow
CREATE SEQUENCE review_seq;
CREATE INDEX issues_review ON issues (site, review_seq) WHERE review_state = 'pending';
-- the planned sends that are due, for the job scheduled-send
CREATE INDEX issues_scheduled ON issues (site, scheduled_at) WHERE scheduled_at IS NOT NULL;
CREATE INDEX issues_newsletter ON issues (site, newsletter, id DESC);

-- The page of one's subscriptions (preferences.go). Each issue links to it
-- with a token of the contact's address: HMAC-SHA256 of the lower-case
-- address with the key of the site, in base64url. The key is made once per
-- site; a new key ends every link made before. The plugin keeps only the
-- SHA-256 of a token and of its address: the page shows the newsletters
-- whose contacts have that address (as a hash, like a contact that left).
CREATE TABLE preference_keys (
    site        text PRIMARY KEY CHECK (length(site) BETWEEN 1 AND 100),
    key         bytea NOT NULL CHECK (length(key) = 32),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE preference_links (
    site         text NOT NULL CHECK (length(site) BETWEEN 1 AND 100),
    token_hash   bytea NOT NULL CHECK (length(token_hash) = 32),
    address_hash bytea NOT NULL CHECK (length(address_hash) = 32),
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (site, token_hash)
);
CREATE INDEX preference_links_address ON preference_links (site, address_hash);
