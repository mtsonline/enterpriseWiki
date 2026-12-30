# Import file: format and specification for the import in the wiki

The import file is what the [import helper](import-helper.md) makes of the export of another system. It is the same for every source system. The wiki reads only this one format.

## Status

- **Built:** The import helper writes the file from XML exports of Confluence (`-build`) and checks it completely (`-verify`). Code: [`internal/importfile/`](../../../internal/importfile/), shared by the import helper (writing) and the wiki (the same `Verify`).
- **Writing:** the format and its writer are in the SDK ([`sdk/importfile`](../../../sdk/importfile/importfile.go), Apache-2.0): `Writer` writes the file (the import helper), `StreamWriter` sends lines, files and manifest from the importer of an SDK plugin; the wiki builds the file from them and checks it like an uploaded one ([SDK plugins](sdk-plugins.md)).
- **Built in the wiki:** taking the file (upload in parts, or a file below `import.dir`), the dry run and the import itself (steps 1 to 9 of “How the wiki imports”), see [operations](../admin/operations.md#import-from-other-systems): what the import writes, how it maps people, groups and rights, and what it names as not carried over. This document is the specification of the format.

The file holds all content and personal data. It is created with the mode 0600 and never belongs in a repository.

## Structure

A zip file (extension `.ewikiimport`) with exactly these entries:

| Entry | Content |
|---|---|
| `manifest.json` | Format, version, origin, counts, checksums, requirements, questions, losses. Without content. |
| **content.jsonl** | Every line is an object as JSON. The order of the kinds is fixed. |
| `files/<sha256>` | Every file once, under its SHA-256 sum, not compressed. |
| `report.json` | The report of the import helper about this export. Without content. |

Other entries are an error.

## Manifest

| Field | Meaning |
|---|---|
| `format`, `version` | `ewiki-import`, `1`. A reader refuses unknown versions. |
| `created_at`, `tool` | Time (UTC) and program with version. |
| `source` | Source system, format and facts from the export without content (for example kind of export, build number, time zone). |
| `addresses` | Forms of the old addresses of the source that name a page or space by number, space key or title (at most 20): `pattern` is a path from the root with an optional query, `kind` is `element` or `category`. `{id}`, `{space}` and `{title}` stand for a whole segment or the whole value of a parameter, each at most once; `{id}` or `{title}` is needed, the first segment is literal (`importfile.CheckAddress`). Example: `{"pattern": "/pages/viewpage.action?pageId={id}", "kind": "element"}`. |
| `wiki` | Versions of the list of capabilities and of the mapping the file was built with. |
| `counts` | Lines per kind. |
| `entries` | SHA-256 and size of **content.jsonl** and `report.json`. |
| `files` | Number and total size of the files under `files/`. |
| `needs` | What the wiki must have: `macro:<name>`, `right:<name>`, `type:<element type>`, `block:<import block>`, `kind:<kind of lines>` (`calendar`, `shortcut`). |
| `questions` | Decisions the import needs before it writes (see below). |
| `losses` | What was not carried over in full, as kind and count. |

## Lines

Every line has `kind`. The kinds come in this order: `user`, `group`, `category`, `element`, `revision`, `file`, `comment`, `watch`, `favorite`, `like`, `calendar`, `event`, `shortcut`, `permission`, `template`, `redirect`, `skipped`. A line only refers to lines before it. References name the field `ref` of the other line. A `ref` occurs only once.

| Kind | Fields |
|---|---|
| `user` | `ref`, `username`, `display_name`, `email`. Also people the export only mentions; then fields are missing. |
| `group` | `ref`, `name`, `members` (references to `user`). |
| `category` | `ref`, `parent` (category), `title`, `position`, `archived`, `personal`, `source`. |
| `element` | `ref`, `category`, `type`, `start_page`, `state` (`current`, `draft`, `trash`), `position`, `created_by`, `created_at`, `tags` (as the wiki takes them: letters, digits and `_ . + # -`, at most 50 characters, at most 30 per element; the program replaces spaces by `-`, leaves out other signs and counts every change: `TagName` and `Tags` in `internal/importfile/tagname.go`), `properties`, `source`. |
| `revision` | `element`, `number` (from 1, without gaps, oldest first), `lang`, `title`, `body`, `author`, `at`, `comment`, `source`. The highest number is the current state. |
| `file` | `ref`, `element`, `name`, `media_type`, `tags`, `versions` (each `number`, `sha256`, `bytes`, `author`, `at`, `comment`). |
| `comment` | `ref`, `element` or `file`, `parent` (comment), `author` or `author_name` (name of a visitor without an account; nothing else about them), `at`, `body`. A comment on a piece of text also has `anchor`, `quote`, `resolved`. |
| `watch`, `favorite`, `like` | A watch, a favourite, a like of a person: `author` (the person), `at` and exactly one target: `element`, `file`, `category` or `on_comment` (a comment). Carry over for mapped accounts only, without notifications. |
| `calendar` | `ref`, `name`, `description`, `type` (`calendar`: holds calendars; `events`: holds events; `subscription`: follows an address outside; `external`: shows data of another system; `other`), `parent` (calendar), `category`, `shown_in` (further categories), `color`, `time_zone`, `settings`, `created_by`, `created_at`, `source`. See Calendars. |
| `event` | `ref`, `calendar`, `title`, `description`, `location`, `url`, `start`, `end` (the end is exclusive), `all_day`, `recurrence` (rule of a series in the notation of iCalendar), `recurrence_id`, `exclusions`, `invitees` (people), `author`, `uid`, `source`. |
| `shortcut` | Link in the navigation of a category: `category`, `title`, `position`, `hidden` and either `to` (element) or `url`. |
| `permission` | `category`, `element` or `calendar`, `subject` (reference to `user` or `group`, or `authenticated`, `anonymous`), `rights`, `source_rights`, `restrict`. |
| `template` | `category` (missing for a template of the whole site), `name`, `title`, `description`, `body`, `variables` (each `name`, `type` `text`, `textarea` or `list`, for `list` the `options`). In the body a variable is an `import-missing` with `source` “template variable” and `name`, a hint text an `import-missing` with `source` “template placeholder”. |
| `redirect` | `to` (element or category), `source` (old identifier, old title, old space key, or `path`: the path of the old address). |
| `skipped` | `reason`, `source`. What was not carried over, with the reason. Nothing is dropped silently. |

Times are UTC as in RFC 3339. `body` of a page is `{"format":"markdown","source":"…"}` (see Content); for element types whose content is settings, `{"format":"config","source":"{…}"}` (see Blog). `body` of a comment is `{"format":"markdown","source":"…"}` too: comments are small pages, with the same Markdown and blocks. What the wiki would change in a comment is counted in `losses`.

### Languages

When a page holds language macros at its top level, there is one `revision` line per language with the same `number` and the field `lang` (for example `de`, `en-us`). Content outside the language macros is in every language. The wiki creates the translations of the page from them. Without `lang` the page has one language: that of the target.

### Blog

The blog of a space becomes a blog element of the wiki at the place where the blog was: an `element` line with `type` `content.blog` in the category of the space. The posts are normal elements (`type` `core.html`) in a category “Blog” of their own below it, with the day of the post in `created_at`. The `revision` line of the blog element has a body with `format` `config`: a JSON object with the settings that differ from the defaults of the type. In it `category` names the category with the posts as the address `/.ewiki-import/ref/<ref>`; the wiki sets the category of the blog from it and takes the rest from the defaults. Every setting of the file must arrive unchanged; what the type adds is no change, a setting the wiki would change refuses the element with the reason (`changed`). The category must be a `category` line before it; otherwise the element is skipped (`parent`). The import never creates a category of its own for a blog.

In parameters that name sources in the text form of the wiki (for example `source` of the block `blog`), the same address stands in the place of the number: `category:/.ewiki-import/ref/<ref>`.

### Lists of pages

Macros of the source that list the pages matching a question (report of page properties, content by label, table of a blueprint, recently updated, blog posts) arrive as the blocks `properties`, `recent` and `blog`. Where the list looks is in `source` in the text form of sources, for the block `properties` also in `conditions`:

```
source="category:/.ewiki-import/ref/c-s12+sub; +tag:risk; -tag:draft; -elements:/.ewiki-import/ref/e-77"
conditions="tags has a,b; title contains plan; created_at >= today-4w; created_by has /.ewiki-import/user/u-1"
```

- At the place of every number stands the address from the import file: after `category:` (also with `+sub` behind it), in the list after `elements:` and as the value of a condition on a person. **The import replaces every such address in `source` and `conditions` by the number** of the category, the element or the account. For a person without a matched account the condition is dropped; the import says so in its report.
- A space of the source is its category with everything below it. “Only pages” leaves out the category with the blog posts of the space, “only posts” takes only that one. “Below a page” is the category the page stands for, without the page itself (`-elements:`).
- `columns` and `sorting` of the block `properties` name properties by their keys (see “Properties of an element”). `_import_columns` gives for every key the name of the column in the source.
- When the block cannot ask everything the source asked (for example “or” between conditions, contributors, times of day, groups of spaces), it carries `_import_query` with `"complete":false` and, when the source had a query, the filters that were understood. Such a list can show more pages than in the source. It shows nobody a page they may not see: the wiki resolves every source with the rights of the reader. The import lists these blocks in its report. Without `_import_query` the question is carried over in full.
- When nothing of a question was understood, a block `import-missing` with the parameters of the source stands at the place, not a list of every page.
- When a list names only spaces that are not part of the export, a block `import-missing` stands there as well, with `"reason":"space outside the export"`. The list showed pages of another space; in the wiki it would have nothing to show. When the other space is exported too, the list is built.

### Forms

A form that stood inside a page of the source becomes a form element of the wiki: an `element` line with `type` `content.forms` in the category of the page, and a `revision` line with `format` `config`. The settings name `fields` (each `id`, `type`, `label`, and `required`, `default`, `prefill`, `help`, `rows`, and for fields with choices `options` with `value` and `label`) and `targets` (`store`, and for an e-mail address as destination `email` with `to`, `subject`, `body`). In the page a block `import-missing` stands in the place of the form, with a link to the element, the field `form` (the same address) and `complete` (whether all fields and targets were converted).

### Properties of an element

`properties` on an `element` line is a list of `name`, `key`, `value`, `group` and `hidden`. `key` is the key the property gets in the wiki: lower-case letters, digits and `_`, starting with a letter, at most 63 characters. The rule is `importfile.PropertyKey` (“Zuständige Abteilung” becomes `zustaendige_abteilung`; a name the wiki keeps for itself, such as `title` or `type`, gets `p_` in front); within one element every key is unique (`importfile.SetPropertyKeys`). The import creates the properties with exactly these keys, because reports in the bodies of the same file name their columns by them. The list comes from the “page properties” boxes in the body of the current version. `value` is HTML like a body, with the same addresses for links, people and files. `group` names the box when the page has several. `hidden` says that the source does not show the box to readers. The box itself also stays in the body as the block `pageproperties`.

The import makes them free properties of the element with exactly these keys (the categories it creates allow free properties). The type comes from the value: a date alone (`<time datetime>` or the block `date`) becomes a date, a person alone a person, a page or file of the file alone an element, the block `status` alone a status, anything else formatted text, whose links get the addresses of the wiki. When the values of one key differ in a category, the key is formatted text everywhere there. A status gets a definition in the category with every value of the key there and its colour (a colour the wiki does not know becomes grey); the values are values of this definition, so the block `status` with `property` shows and switches them. A hidden status stays formatted text with its block. A value of a hidden box stays only for the people who may edit the page: they can show it to everybody or remove it there. It is in no report and no list. The answer `show_fields` names fields to show to everybody right away. When a page has several boxes, every block `pageproperties` gets `show: selected` with its own keys.

For an export from WordPress the properties come from the settings of the post and have fixed names: `featured_image` (address of a file), `sticky`, `seo_title`, `seo_description`, `noindex` (the old site asked search engines not to list the page: the wiki must respect that or ask), `links_to` (the page only led to this address), `translation_group` (elements with the same value are translations of each other; the language is `lang` on the revision), `event_start`, `event_end` (UTC), `event_all_day`, `event_url` (the page of an event; the event itself is also a line `event` in a calendar when the export gives its times), `expires_at` (at this moment the old site would have taken the post back). The value is text, written as HTML.

### Templates

A `template` line becomes a page template of the wiki: with `category` a template of that category and everything below (it needs the permission to manage its templates), without it a template for everybody (it needs the permission to save templates for everybody). The import writes templates after the addresses of the wiki are in place, so links in them lead to the imported pages. The variables are kept with the template; their places become blocks `variable`, and creating a page from the template asks for their values. A template whose body has the format `config` is named as not imported yet, because the line does not name its element type.

### Old addresses

A `file` line of a page that arrives as a draft goes into the draft itself, not into the media library: a picture and a link in the draft get the address of the file in the wiki (`/api/v1/files/{hash}` for pictures, `…/download` for other files), a file the draft does not name comes as the block *File* at its end. Only people who may see the draft see these files. A draft holds one state: the newest version of the file comes; the number of earlier versions is named (`draft_file_versions`).

A `redirect` line whose `source` has a `path` becomes a redirect of the plugin *search engines* (`site.seo`) from that path to the element or category in `to` (301; it needs the permission to manage redirects). The path must be no address of the wiki or of a page. A draft or a page in the trash is no target (`no_target`). Without the plugin the line is named as not imported yet. A line without a path keeps its old identifier, space key and title for the source system of the manifest (`system` in `source`; without it the line is named as not imported yet): an address of one of the forms in `addresses` then leads to the element or category. A title matches regardless of case; `+` in a title of the address stands for a space. A title of two pages leads nowhere.

### Comments on a piece of text

`anchor` names the `ref` of the block `import-comment-anchor` in the body of the page. `quote` is the marked text. `resolved` says that the comment is closed. Replies hang on the comment through `parent`.

### Calendars

Calendars, events and links of the navigation come from the tables of the plugins of the source. A calendar of the type `calendar` is a container; the events belong to calendars of the type `events` inside it. `category` names the category the calendar was created in; without it the calendar belongs to no category of the file. A `permission` line with `calendar` and `restrict` restricts the calendar to its subjects; `source_rights` names the kind of the source, `rights` is empty until the wiki has rights for calendars. The address of a subscription is in `settings` (`sourceLocation`). The import never calls it without the answer to the question `calendar_subscriptions`. **How the wiki imports them** (decision of 22.12.2026): every calendar of the type `events` becomes a calendar element (type `content.events`) in its category, else in the category of its container, else in the category the import goes into (the top level holds no calendars: `no_category`). A container becomes a calendar element with its calendars as further sources; the colour of a calendar becomes its colour there. A subscription of another calendar of the file (`subscribes_to` in `settings`) becomes a source of its container; one of an address outside only with the answer, then a source `ical:` (checked as every subscribed calendar). Calendars of the types `external` and `other` are named as not imported yet. A restricted calendar becomes an element only its subjects see; further rights of the source on it are listed for review (`calendar_rights`). Events are written by the plugin of calendars with the checks of a new event and the rights of the importing person, without notification, reminder or invitation: the time zone of the calendar, a rule the calendar knows (else refused, never simplified), `exclusions` as cancelled occurrences, a line with `recurrence_id` as a changed occurrence of the series with the same `uid`. The `uid` is kept when it is free; otherwise the event gets a new one and the result lists it (`uid_changed`). If an event of a calendar in the trash holds it, for example after an undone import, the result says so (`uid_in_trash`). The old event stays in the trash; restored, the event is there twice. The organiser with an account becomes the creator, otherwise the name stands at the end of the description. Invited people with an account are entered as interested in the first occurrence; the others are counted.

### Rights

`rights` names the rights of the wiki: the five rights of a category (`view`, `edit`, `create`, `delete`, `manage`; at a single element, instead of `create` and `manage`, the right `grant`: give rights on this element. Who manages a category also gives its rights; the wiki refuses `grant` at a category) and named permissions of a category (for example `core.comments.read`; viewing a space of the source includes reading its comments). `source_rights` names the rights of the source in the original, also those without a counterpart. A later version of the wiki can grant them afterwards.

The import helper grants a right only to a subject that the source names unambiguously. A right that is switched off, a right without a readable subject and a deleted assignment give no `permission` line but a `skipped` line with the reason. Roles of the Cloud variant are resolved into their single rights: for every assignment to a person or a group the rights of the role. An assignment to a user class, an app or a team is in the file as `skipped` (kind "role assignment") and grants nothing.

`restrict: true` is a restriction: on the target only the subjects of such lines keep the right. Without `restrict` the right is added.

## Content (`body`)

The content of a page is **Markdown as the wiki stores it** (decision of 17.12.2026): an export of the wiki and an import file have the same form, and nothing is converted while importing. HTML is not allowed for pages; `Verify` refuses it. The import helper first turns the content of the source into HTML of the wiki and then, with the code of the wiki itself, into Markdown (`importfile.PageBody`: cleaning with `core_html.Policy()`, conversion with `markdown.FromHTML`). The same check as in the dry run of the wiki (`core_html.CheckKept`) tells whether anything would be lost on the way; such a page is counted in `losses` as “content of a page the wiki would change”. The tests of the helper allow none.

- **Blocks** are written as `::name{key=value}` (without content), `:::name{key=value}` … `:::` (with content) and `:name[text]{key=value}` inside a line. Parameters are texts; a value that is a JSON object, a list, a number or a truth value (for example `_import`) is written as its JSON text. Parts of a block (columns, tabs) are separated by `---`.
- **Tasks** are written as `- [x] done` and `- [ ] open`.
- **Code** is written as ```` ```go lines ```` (language, line numbers).
- **Own anchors** of headings as `## Title {#anchor}`, **sizes of images** as `![alt](src){width=300 height=200}`.
- What Markdown cannot express (classes, coloured or merged cells, a table without a heading row, figures with a caption …) stays HTML inside the Markdown; the wiki cleans it when showing the page like any other.

### Addresses the import replaces

| Address | becomes |
|---|---|
| `/.ewiki-import/ref/<ref>` | Address of the element or the category. An anchor (`#…`) is kept. |
| `/.ewiki-import/file/<ref>` | Address of the file (in `src` and `href`). |
| `/.ewiki-import/user/<ref>` | Mention of the person. A link with the text `@` becomes the mention of the mapped account. |

The same addresses occur in parameters of blocks (for example `page`, `category`, `user`). The addresses are relative paths on purpose: the sanitizer keeps relative addresses and removes unknown schemes. The parameter `medium` of the block `pdf` also carries the address of a file (`/.ewiki-import/file/f-…`); the import puts the medium of the media library in its place.

What the import completes at blocks from the source:

- **`pageproperties`** stands at the place of a properties box of the source, with `show: all`. `_import.names` lists the names of the rows of this box, `_import.keys` their keys in the same order, `_import.group` its id. When a page has several such boxes, the import sets every block to `show: selected` and writes into `keys` the keys of the properties it created for these names.
- **Coloured table cells** arrive in the two forms of the wiki: a colour of the palette as the class `ew-cell--<name>`, a free colour as `data-ew-bg="#rrggbb"`.
- **`panel` with colours** arrives as the type `neutral`. Background and border are in `options` (text form of the block options), always with `text_color` black or white, whichever has more contrast; the title bar carries the nearest colour pair in `title_color`.

### Parameter `_import`

A block can carry the parameter `_import`, as its JSON text: `{"source":"<macro of the source>","params":{…}}`. It holds the parameters of the source the block of the wiki has no place for yet. With `"open":true` the extension of the wiki decided for this block is not built yet; then it holds all parameters of the source. `_import_body` holds the body of a macro whose block in the wiki has no body.

`_import_query` carries the filters of a list that the source stores as a query text (parameter `cql`): `{"complete":true,"filters":[{"filter":"tag","op":"=","values":["a"],"not":false}]}`. Filters are `tag`, `category` (space key or `currentSpace()`), `type`, `author`, `contributor`, `title`, `query`, `below` and `parent` (old page number; the `redirect` lines name the element for it), `created`, `updated`, `mention`, `page`. `complete: false` means: the query holds more than the filters say (for example “or” or an order); the text of the query stays in the parameter `cql`. On a block `import-missing` the same field is called `query`.

When none of the sources of a list was imported, the block becomes `import-missing` with `source` the name of the block, its sources in `_import_sources` and all other parameters. The wiki must keep every parameter whose name starts with `_import` unchanged when saving and editing and may ignore it. A later version can evaluate them (catching up without a new import).

### Blocks that only exist in the import file

| Block | Meaning | Parameters |
|---|---|---|
| `import-missing` | A macro, an element, a link or an image of the source without a place in the wiki. The converted content is inside the block and stays readable. | `source` (what it was), `params`, `attributes`, `target`; also `hidden` (never show: invisible in the source), `restricted` (show the content to editors only: the source limits who sees it), `diagram` (the content is the picture of a diagram), `lang`, `plan` (the decoded plan of a roadmap planner: lanes, bars, markers), `appearance` and `datasource` (a link the Cloud editor showed as a card, an embedded page or a list; `datasource` describes the list with query and columns) |
| `import-raw-html` | Raw HTML of the source. | `source`, `html`, `address` |
| `import-comment-anchor` | The text a comment belongs to. | `ref` (identifier of the marker in the source) |

For `import-missing` the wiki needs a block that shows the content, carries the note “from the import, not mapped: …” for editors and keeps all parameters. A report in the administration lists all such blocks.

## Questions (`questions`)

| Question | Meaning |
|---|---|
| `target` | Where to: a new category on the top level or below an existing one. |
| `users` | Mapping of people and groups to accounts of the wiki (by e-mail, by name, create, map to a placeholder). |
| `permissions` | Carry over the rights or let those of the target apply. |
| `raw_html` | Raw HTML: carry over cleaned, carry over completely in a sandboxed frame (with a warning), or leave out. |
| `embeds` | Things of other sites the source showed inside its pages (embedded pages, videos, sound, documents, maps, feeds). Each is a block `import-missing` with `embed` (kind: `page`, `video`, `audio`, `document`, `map`, `feed`) and `address` (an address outside) in the page; the content of the block is a link to it. The import lists them before it writes; a person decides per entry or for all whether it becomes a block again that shows the address (`embed`). Default: embed nothing. Without consent the block with the link stays, and the report names each one, so that it can be done later. |
| `inline_comments` | Comments on a piece of text: carry over as comments on the page with a quote, as long as the wiki has no comments on a piece of text. |
| `drafts`, `trash` | Carry over drafts and the trash or not. |
| `form_mail` | Imported forms send submissions by e-mail to addresses from the source. Carry that over or only store in the wiki (default: only store). |
| `calendars` | Where calendars and events of the source go, or whether they are left out. |
| `calendar_subscriptions` | Calendars that follow an address outside: carry over or not. Default: do not subscribe. The address can hold a secret, and the wiki would call it. |
| `protected` | Posts that were behind a password in the source, were private, were shown to some people only by a plugin, or belong to a type that is not meant for everybody (for example lessons of a course). They arrive as drafts. The import never publishes them by itself. The question is also asked when rules of a plugin are not in the export: a person must then decide who may read at all. |
| `icons` | Icons carry names from the icon set of the source, brought into the form of the names of the wiki (lower case, without the mark of the set: `fa fa-phone` becomes `phone`). The import looks up the icon of the wiki for every name: first the same name, then through the search words of the icon set. A name without a match is named in the dry run; until a person has chosen, the block stays marked and is not shown as an empty icon. Colour and further settings of the source are in `_import` at the block. |
| `custom_fields` | Values of custom fields of the source (WordPress). They arrive as hidden properties in the group `custom fields`. The source showed them only where the theme printed them; the import never shows them to readers by itself. |
| `comments_of_visitors` | Comments of visitors without an account (only the name is carried over): carry over or leave out. |
| `wp_categories` | The categories of the posts of a WordPress site are carried over as tags: keep it that way or make categories of the wiki from them. |

## How the wiki imports

1. **Check without writing:** format and version, checksums of all entries and files, form and order of the lines, all references, counts (like `importfile.Verify`). The person gives the SHA-256 sum of the whole file to the import; it is in the output of `-build`.
2. **Requirements:** Every entry in `needs` must exist. If something is missing, the import names it and stops, unless the person explicitly allows gaps.
3. **Dry run:** shows counts, losses, questions and conflicts (same titles in the target) without writing.
4. **Writing** in the order of the lines. Every body goes through the same sanitizer and the same checks as through the API; the file counts as hostile input. Files go through the same checks as an upload.
5. **Versions and times:** Author and time of every version, every comment and every file stay those of the source. The import itself is in the audit.
6. **No effects to the outside:** no notifications, e-mails or webhooks for imported states.
7. **Resume and undo:** The import remembers per `ref` what was created. An interrupted import resumes without creating anything twice. An import can be undone as a whole.
8. **Old addresses:** `redirect` lines become redirects from the old addresses of the source.
9. **End:** a report with counts per kind, all `skipped`, all `import-missing` and the answers to the questions.

The import is reachable through API, CLI and interface and needs a right of its own.
