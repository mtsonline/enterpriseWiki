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
| Issues | `GET newsletters/{id}/issues` | Write issues |
| New draft | `POST newsletters/{id}/issues` with `subject`, `body` | Write issues |
| Change or delete a draft | `PUT`, `DELETE newsletters/{id}/issues/{issue}` | Write issues |
| Test to yourself | `POST newsletters/{id}/issues/{issue}/test` | Write issues |
| Send | `POST newsletters/{id}/issues/{issue}/send` | Send issues |

Whoever adds a contact confirms that it agreed to receive the newsletter. The same address is one contact. A sent issue never changes and cannot be deleted. Sending puts every contact into the wiki's outbox in one transaction: all or none.

## Administration
- **List mail:** sending needs *List mail to subscribers* for the plugin (*Administration → Plugins*); until then sending answers `403` and nothing is sent.
- **Limit:** `pro.newsletter.recipients` (default 10 000) bounds the contacts one issue may reach; a larger newsletter is refused before anything is sent.
- **Data protection:** no IP address is kept. A contact that leaves or is removed keeps only a hash of its address. The plugin declares its data (`personal_data`) and answers the wiki's export and erasure for a person.

## Not yet
The pages in the interface (contacts, issues, sending) and the sign-up block for guests with double opt-in need two additions to the SDK first (proposal of 24.12.2026). Import, templates, scheduled issues and statistics come in later steps.

## Tests
`tests/pro/test.sh pro` (checks, unit tests, `ewiki-plugin test`) and `tests/pro/wiki.sh pro` (the plugin in a real wiki, `wiki_test.go`).
