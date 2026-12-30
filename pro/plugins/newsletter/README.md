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
| Add a contact | `POST newsletters/{id}/contacts` with `address`, `name`, `consent: true` | Manage contacts |
| Remove a contact | `DELETE newsletters/{id}/contacts/{contact}` | Manage contacts |
| Import contacts | `POST newsletters/{id}/contacts/import` with `format` (`csv` or `vcard`), `data`, `address_column`, `name_column`, `consent: true` | Manage contacts |
| Export contacts | `GET newsletters/{id}/contacts/export` (CSV) | Manage contacts |
| Issues | `GET newsletters/{id}/issues` | Write issues |
| New draft | `POST newsletters/{id}/issues` with `subject`, `body` | Write issues |
| Change or delete a draft | `PUT`, `DELETE newsletters/{id}/issues/{issue}` | Write issues |
| Test to yourself | `POST newsletters/{id}/issues/{issue}/test` | Write issues |
| Send | `POST newsletters/{id}/issues/{issue}/send` | Send issues |

Whoever adds a contact confirms that it agreed to receive the newsletter. The same address is one contact. A sent issue never changes and cannot be deleted. Sending puts every contact into the wiki's outbox in one transaction: all or none.

## Administration
- **List mail:** sending needs *List mail to subscribers* for the plugin (*Administration → Plugins*); until then sending answers `403` and nothing is sent.
- **Sign-up:** sending the link needs *E-mail to other addresses* for the plugin; until then a sign-up fails and nothing is kept.
- **Limits:** `pro.newsletter.recipients` (default 10 000) bounds the contacts one issue may reach; a larger newsletter is refused before anything is sent. `pro.newsletter.pending` (default 10 000) bounds the sign-ups of one newsletter that wait for their confirmation; `pro.newsletter.pending_days` (default 7) is how long one waits.
- **Sites:** each newsletter belongs to its site; contacts and issues of one site are never seen on another.
- **Data protection:** no IP address is kept. For every contact the plugin keeps how the consent was given (added by a manager or confirmed sign-up) and the version of the consent text. A contact that leaves or is removed keeps only a hash of its address. The plugin declares its data (`personal_data`) and answers the wiki's export and erasure for a person.

## Import and export
Contacts of an earlier newsletter come in as CSV or as vCards (also in the block *Manage the newsletter*, by pasting the text of the file). CSV: the first row names the columns; the addresses are in the column `email` (also `e-mail`, `address`, `mail` and others) or in the one named in `address_column`, the names in `name` or `name_column`; comma, semicolon or tab separate them. vCards: the first `EMAIL` and the `FN` of each card. Whoever imports confirms that every contact agreed to receive the newsletter (consent version `import-1`). An address that left the newsletter is not added again; one that is a contact already stays as it is; a sign-up that waits for its confirmation becomes a contact. The answer counts what was added, what was there already and what had left, and names the lines without a usable address. An import is one transaction (all or nothing) and may be repeated: a larger file is imported in parts. Limits: `pro.newsletter.import_rows` (default 20 000) and the size of a request (`core.request.body_kb`, default 1 MB).

The export answers the active contacts as CSV with the proof of every consent (`source`, `consent`, `added_at`, `confirmed_at`); a name that starts like a formula gets a leading `'`, so a spreadsheet does not run it. Every import and export is in the audit log.

## In the page of the newsletter
A new newsletter's page ends with the block *Manage the newsletter*. Who has a permission on the newsletter sees there, live: the number of contacts, the 50 newest with a button to remove each and the form to add one (*Manage contacts*); the drafts with their forms, a test to yourself and deleting (*Write issues*) and sending (*Send issues*), the form for a new issue and the sent issues. Every other reader sees only a short hint, never contacts or issues. The forms and buttons name the newsletter in their params; the wiki fills it into the path of the action and checks the permission there again. Editors may move the block in the page.

## People and groups of the wiki
Besides contacts, a newsletter goes to people and groups of the wiki that someone with *Manage contacts* chose (a person by e-mail address or user name, a group by its name, as they may see them): `GET`, `POST newsletters/{id}/audience`, `DELETE newsletters/{id}/audience/{kind}/{id}`, also in the block *Manage the newsletter*. When an issue is sent, the addresses of these people and of the group members, as the sender may see them, become contacts with the source `wiki`; an address that left the newsletter stays out. The plugin needs the grants `users.read`, `groups.read` and `emails.read`.

## Signing up (double opt-in)
The block *Newsletter sign-up* (in the group *Forms*) can stand on any page, for guests too; its setting is the number of the newsletter (its page). The wiki draws the form (e-mail address, name if wished, consent), checks the fields and limits the attempts. The address gets an e-mail with a link to the wiki's confirmation page; only the button there makes it a contact. Opening the link changes nothing, so mail programs that open links do not confirm. A sign-up that is not confirmed in time is deleted with its address (job `pending-cleanup`, every hour). The answers never tell whether an address is a contact already.

A sign-up is taken only for a newsletter the plugin knows: made with its action, or used once by someone with a permission on it.

**Legal notes of each block (optional):** what the newsletter is about and how often it comes (shown below the title), an own text of the consent (instead of the default), a note on data protection and a link to the privacy policy (above the button). Left empty, the block shows none of them, for example for internal news whose contacts the managers add. Each contact keeps the version of the consent text it agreed to; an own text is kept once, and the list of contacts names it (`consent_texts`), with how the consent was given (`source`) and when it was confirmed (`confirmed_at`).

**Footer:** who manages the newsletter sets a footer, for example the imprint (`GET`, `PUT newsletters/{id}/settings`, also in the block *Manage the newsletter*, which shows the number of the newsletter for the sign-up block). It ends every issue, every test and the e-mail of a sign-up, which otherwise carries only the confirmation and its link.

| Action | Route | Who |
|---|---|---|
| Sign up (the public form) | `POST signups/{id}` | everyone, through the block |
| Confirm (the button of the confirmation page) | `POST signup-confirmations` with `token` | everyone with the link |

## Not yet
Templates, scheduled issues and statistics come in later steps. Importing an Excel file (save it as CSV meanwhile) and uploading the file itself (the forms of plugin views have no file field yet) come later.

## Tests
`tests/pro/test.sh pro` (checks, unit tests, `ewiki-plugin test`) and `tests/pro/wiki.sh pro` (the plugin in a real wiki, `wiki_test.go`).
