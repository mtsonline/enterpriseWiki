# Newsletter (Pro plugin `pro.newsletter`)

A newsletter is a page of the wiki with the type *Newsletter*. Its contacts and issues belong to it. An issue goes out as list mail of the wiki: one message per contact, with the wiki's address to leave the list (RFC 8058). The wiki records who left, so the plugin can never write to them again. The wiki's limits of sending apply (source `pro.newsletter`).

German: [README.de.md](README.de.md).

## Permissions of a newsletter
Each newsletter is an instance with permissions of its own, given on a category or on the newsletter: *Manage* (`pro.newsletter.manage`, changes the permissions), *Write issues* (`pro.newsletter.write`), *Send issues* (`pro.newsletter.send`) and *Manage contacts* (`pro.newsletter.contacts`). The host checks them on exactly the newsletter in the path, and only on pages of this type.

## Actions (API and CLI)
All under `/api/v1/x/pro.newsletter/`; the command line has the same actions.

| Action | Route | Permission |
|---|---|---|
| Create a newsletter | `POST newsletters?category=ID` with `title`, `text` | create pages in the category |
| Contacts | `GET newsletters/{id}/contacts?q=&after=` | Manage contacts |
| Add a contact | `POST newsletters/{id}/contacts` with `address`, `name`, `language` (optional), `consent: true` | Manage contacts |
| Remove a contact | `DELETE newsletters/{id}/contacts/{contact}` | Manage contacts |
| Import contacts | `POST newsletters/{id}/contacts/import` with `format` (`csv`, `vcard` or `xlsx`), `data` or `file` (`{"name", "type", "data"}`, in UTF-8), `address_column`, `name_column`, `consent: true` | Manage contacts |
| Export contacts | `GET newsletters/{id}/contacts/export` (CSV) | Manage contacts |
| Issues | `GET newsletters/{id}/issues` | Write issues |
| New draft | `POST newsletters/{id}/issues` with `subject`, `body` | Write issues |
| New issue as a page | `POST newsletters/{id}/issue-pages` with `title`, optionally `template` (its number; `409` for a newsletter of plain text) | Write issues |
| Templates | `GET`, `POST newsletters/{id}/templates` (with `title`), `DELETE newsletters/{id}/templates/{template}` | Write issues |
| Template from an e-mail | `POST newsletters/{id}/template-imports` with `file` (`.eml` or `.msg`) | Write issues |
| Change or delete a draft | `PUT`, `DELETE newsletters/{id}/issues/{issue}` | Write issues |
| Check before sending | `GET newsletters/{id}/issues/{issue}/check` | Write issues |
| Test to yourself | `POST newsletters/{id}/issues/{issue}/test` | Write issues |
| Test to people of the wiki | `POST newsletters/{id}/issues/{issue}/test-people` with `people` (up to 10 e-mail addresses or user names, separated by commas) | Write issues |
| Send | `POST newsletters/{id}/issues/{issue}/send` | Send issues |
| Send with older translations | `POST newsletters/{id}/issues/{issue}/send-outdated` with `include_outdated: true` | Send issues |
| Ask for approval | `POST newsletters/{id}/issues/{issue}/review` with `send` and `include_outdated` | Write issues |
| Withdraw the request for approval | `DELETE newsletters/{id}/issues/{issue}/review` | Write issues |
| Send later | `POST newsletters/{id}/issues/{issue}/schedule` with `at` (a moment in RFC 3339) and `include_outdated` | Send issues |
| Cancel the planned send | `DELETE newsletters/{id}/issues/{issue}/schedule` | Send issues |

A subject is one line of up to 190 characters, a text has up to 17 000 characters (room for the footer within the wiki's limit for e-mail). `{{person.display_name}}` in the subject or text is the name of each contact (or the name fallback of the newsletter), `{{person.email}}` their address; a test shows marks instead (`[name]`, `[e-mail address]`). The check before sending names unknown placeholders, links without `https` or without a text, links that are no web links, and images (an e-mail as text shows only their address), and counts the contacts without a name when `{{person.display_name}}` has no fallback; the block *Manage the newsletter* shows the same with each draft. A test goes only to people of the wiki, as the sender may see them, never to other addresses. Names are kept on one line: line breaks and control characters become spaces.

**An issue as a page:** *New issue* in the block *Manage the newsletter* makes a page of the type *Newsletter issue* in the category of the newsletter, optionally starting with a template. With the setting *Only text* (`text_only`) it makes a text issue instead (a subject and a text, sent as plain text); issues as pages are then refused (`409`), the templates wait. You write and design it with the editor of the wiki, visually or in Markdown. Its title is the subject. A test, the check and sending read the page as it is at that moment. It goes out as an HTML e-mail with a text part: headings, paragraphs, lists, tables and links stay; links of the wiki become full addresses. The pictures of the media library go with the e-mail as parts of the message (scaled down to 1280 pixels, read with the rights of the person who sends, at most 30 and `core.plugins.sdk_mail_images_kb` together), so nothing is loaded from the wiki or elsewhere when it is read. The check names each picture that cannot go with it (not from the media library, not visible to the sender, no picture mail programs show, beyond the size), blocks that work only on the page (such as tabs, sliders or forms) and whether HTML is allowed for the plugin; without it the issue goes out as text only, without pictures. Sending records the version of the page that went out. After that the page cannot be saved again or set back to an old version; start a new issue for changes. Such a draft is not changed through `PUT newsletters/{id}/issues/{issue}` (`409`). Deleting the draft keeps the page.

**Templates:** a template is a page of the type *Newsletter template* in the category of the newsletter, written like an issue (blocks, pictures, placeholders). *New issue from the template* makes an issue page that starts with its content; the template stays as it is. Taking a template off the newsletter keeps its page. A template stays with its newsletter. *New template from an e-mail* takes an e-mail saved as `.eml` or an Outlook `.msg` file (the wiki scans it first): the subject becomes the title, the HTML part (else the text) the content; attachments and pictures in the e-mail are left out and counted. An Outlook file with only rich text (RTF) is not read yet.

Whoever adds a contact confirms that it agreed to receive the newsletter. The same address is one contact. A sent issue never changes and cannot be deleted. Sending puts every contact into the wiki's outbox in one transaction: all or none.

## Administration
- **List mail:** sending needs *List mail to subscribers* for the plugin (*Administration → Plugins*); until then sending answers `403` and nothing is sent.
- **HTML:** an issue written as a page goes out as HTML only with *HTML in e-mails* for the plugin; otherwise as text.
- **Sign-up:** sending the link needs *E-mail to other addresses* for the plugin; until then a sign-up fails and nothing is kept.
- **Limits:** `pro.newsletter.recipients` (default 10 000) bounds the contacts one issue may reach; a larger newsletter is refused before anything is sent. `pro.newsletter.pending` (default 10 000) bounds the sign-ups of one newsletter that wait for their confirmation; `pro.newsletter.pending_days` (default 7) is how long one waits.
- **Sites:** each newsletter belongs to its site; contacts and issues of one site are never seen on another.
- **Data protection:** no IP address is kept. For every contact the plugin keeps how the consent was given (added by a manager or confirmed sign-up) and the version of the consent text. A contact that leaves or is removed keeps only a hash of its address. The plugin declares its data (`personal_data`) and answers the wiki's export and erasure for a person.

## Import and export
Contacts of an earlier newsletter come in as CSV, as vCards or as an Excel file (`.xlsx`, only as a file: the first sheet, its first row names the columns as in a CSV file; the wiki unpacks at most 64 MB of it) (in the block *Manage the newsletter* as a file, which the wiki checks and scans before the plugin reads it; through the API as `file` or as the text in `data`). CSV: the first row names the columns; the addresses are in the column `email` (also `e-mail`, `address`, `mail` and others) or in the one named in `address_column`, the names in `name` or `name_column`; comma, semicolon or tab separate them. A column `language` (also `sprache`, `lang`) gives the language of each contact (`de`, `en`, `pt-BR`; empty for the default language of the wiki); a line with another value counts as invalid. vCards: the first `EMAIL`, the `FN` and the first `LANG` of each card. Whoever imports confirms that every contact agreed to receive the newsletter (consent version `import-1`). An address that left the newsletter is not added again; one that is a contact already stays as it is; a sign-up that waits for its confirmation becomes a contact. The answer counts what was added, what was there already and what had left, and names the lines without a usable address. An import is one transaction (all or nothing) and may be repeated: a larger file is imported in parts. Limits: `pro.newsletter.import_rows` (default 20 000) and the size of one import (`pro.newsletter.import_kb`, default 10 MB, at most what the administration allows for requests to plugins, `core.plugins.sdk_body_max_kb`).

The export answers the active contacts as CSV with the proof of every consent (`source`, `consent`, `added_at`, `confirmed_at`, and for a sign-up the page of the block, `page_title` and `page_path`, as the person saw it) and, last, the `language`, so the file can be imported again; a name that starts like a formula gets a leading `'`, so a spreadsheet does not run it. Every import and export is in the audit log.

## In the page of the newsletter
A new newsletter's page ends with the block *Manage the newsletter*. Who has a permission on the newsletter sees there, live: the number of contacts, the 50 newest with a button to remove each and the form to add one (*Manage contacts*); the drafts with their forms, a test to yourself and deleting (*Write issues*) and sending (*Send issues*), the form for a new issue and the sent issues. Every other reader sees only a short hint, never contacts or issues. The forms and buttons name the newsletter in their params; the wiki fills it into the path of the action and checks the permission there again. Editors may move the block in the page.

## Languages
Every contact has a language: the one given when adding or importing it, the language of the page for a sign-up, the language the person chose in the wiki for people, groups and roles of the wiki (taken again with every issue). Empty means the default language of the wiki. An issue written as a page goes out in the version of the page in the contact's language (also its base language: `de` for `de-AT`), else in the original language of the page; with the default language in the version the wiki shows for it. A translation that is older than the original goes out only when the sender confirms it (a translation may have been written first): the check before sending names it, *send* then answers `409`, and *send-outdated* (in the block a checkbox to confirm) sends it as it is; the audit entry names it. The plugin's own words in the e-mail (the line to leave the list) are German for German, else English. The audit entry of the sending names the revision that went out in each language. An issue written as text goes out as it is.

## People, groups and roles of the wiki
Besides contacts, a newsletter goes to people, groups and roles of the wiki that someone with *Manage contacts* chose (a person by e-mail address or user name, a group or role by its name, as they may see them): `GET`, `POST newsletters/{id}/audience`, `DELETE newsletters/{id}/audience/{kind}/{id}`, also in the block *Manage the newsletter*. When an issue is sent, the addresses of these people, of the group members and of the people with the roles (directly or through a group), as the sender may see them, become contacts with the source `wiki` and the display name as their name; an address that left the newsletter stays out. The plugin needs the grants `users.read`, `groups.read`, `roles.read` and `emails.read`; the members of a group need `core.groups.manage` of the sender, the people with a role `core.roles.manage`.

## Signing up (double opt-in)
The block *Newsletter sign-up* (in the group *Forms*) can stand on any page, for guests too; its setting is the newsletter, chosen by name from the newsletters you manage (the wiki checks this again when the page is saved). The wiki draws the form (e-mail address, name if wished, consent), checks the fields and limits the attempts. The address gets an e-mail with a link to the wiki's confirmation page; only the button there makes it a contact. Opening the link changes nothing, so mail programs that open links do not confirm. A sign-up that is not confirmed in time is deleted with its address (job `pending-cleanup`, every hour). The answers never tell whether an address is a contact already.

A sign-up is taken only for a newsletter the plugin knows: made with its action, or used once by someone with a permission on it.

**Legal notes of each block (optional):** what the newsletter is about and how often it comes (shown below the title), an own text of the consent (instead of the default), a note on data protection and a link to the privacy policy (above the button). Left empty, the block shows none of them, for example for internal news whose contacts the managers add. Each contact keeps the version of the consent text it agreed to; an own text is kept once, and the list of contacts names it (`consent_texts`), with how the consent was given (`source`) and when it was confirmed (`confirmed_at`).

**Settings:** who manages the newsletter sets (`GET`, `PUT newsletters/{id}/settings`, also in the block *Manage the newsletter*, which shows the number of the newsletter for the sign-up block; a field left out stays as it is):
- `footer`, for example the imprint. It ends every issue, every test and every e-mail of a sign-up; the e-mail with the link otherwise carries only the confirmation and its link.
- `name_fallback`, the name for `{{person.display_name}}` of a contact without one.
- `welcome_subject` and `welcome_body` (both or neither): the welcome e-mail to each contact who confirms the sign-up, with `{{person.display_name}}` and `{{person.email}}`. If e-mail to other addresses is no longer allowed, the confirmation still works and the welcome is left out.
- `text_only`: the issues are plain text (*New issue* makes a text issue); see *An issue as a page*.
- `web_link`: an issue written as a page starts with the link *View in the browser* to its page, in the version of the e-mail's language (also in a test). Only useful where the recipients may view the page, for example in a public category; the wiki checks the rights when the link is opened.

| Action | Route | Who |
|---|---|---|
| Sign up (the public form) | `POST signups/{id}` | everyone, through the block |
| Confirm (the button of the confirmation page) | `POST signup-confirmations` with `token` | everyone with the link |

## Sending later
A person who may send issues plans the send of a draft for a moment (in the block: *Send … later*, the moment chosen in their own time zone). With it the person gives the plugin a **mandate** for exactly this send (grant `mandates.use`); the person sees it in the profile under *Mandates of plugins* and can revoke it there. The checks of a send run when planning (translations older than the original only when confirmed) and again at the moment. The job `scheduled-send` (every minute, per site) sends the issues whose moment has come with the mandate: with the permissions the person has then, the page as the person may see it then, the people and groups of the wiki as the person may see them then. The plugin never sends with its own rights. If the send cannot succeed (the mandate was revoked or ended, the person's account is disabled, the person may no longer send, a check fails), the issue stays a draft, is no longer planned and the block and `GET newsletters/{id}/issues` (`schedule_error`) say why; the audit log has `pro.newsletter.issue.schedule_failed`. If the host or the database did not answer, the next run tries again (at most 3 tries). Planning again replaces the moment; cancelling, deleting the draft or sending it by hand revokes the mandate. A moment lies in the future and at most as far ahead as the mandates of plugins may last (`core.plugins.sdk_mandate_days`, less one day). Instance administrators can start the job by hand, also as a trial run that only counts what is due (*Administration → Plugins*). Audit: `pro.newsletter.issue.schedule`, `pro.newsletter.issue.unschedule`; the entry of the send names the planned moment.

## Approval through a workflow
Who manages a newsletter can name the workflow of the wiki that approves its issues (setting `approval_workflow`: the number of a workflow page the person may see; 0 for none). Then an issue is sent or planned only once it is approved, and only as it was approved: a change of the page (in any language) or of the text afterwards needs a new approval. A person who writes issues asks for the approval (in the block: *Ask for the approval of …*). This starts a case of exactly the named workflow through its trigger *A newsletter issue is to be approved* (grant `workflow.run`; the wiki asks every minute, per site; another workflow learns nothing). The workflow decides with the step *Approve or reject the newsletter issue* (setting: approve or reject, optionally a note for the people who write the issue), for example after a decision of the editors. The step takes the issue from the trigger that started the case, which no person of the case can change, and decides only for the named workflow and only for the latest request. Who may send issues can choose *Send it to all contacts right after the approval*: the person gives a mandate for it (valid for 30 days, seen in the profile), and after the approval the job `scheduled-send` sends it in that person's name and with that person's permissions at that time, with all checks again. A rejection stays a draft with its note; asking again replaces the request (and ends a planned send), a waiting request can be withdrawn. Audit: `pro.newsletter.issue.review`, `pro.newsletter.issue.review_withdrawn`, `pro.newsletter.issue.approve`, `pro.newsletter.issue.reject`. `GET newsletters/{id}/issues` shows `review_state` and `review_note`.

## Not yet
Statistics come in a later step.

## Tests
`tests/pro/test.sh pro` (checks, unit tests, `ewiki-plugin test`) and `tests/pro/wiki.sh pro` (the plugin in a real wiki, `wiki_test.go`).
