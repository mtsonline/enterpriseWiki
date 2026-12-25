# Import helper: preparing exports of other systems

The import helper is a stand-alone program. It runs on a machine without a wiki, without a database and without a network, reads the export of another system and prepares its import. The code is in [`tools/importhelper/`](../../../tools/importhelper/).

## State

This version reads exports of WordPress (see [WordPress](#wordpress)) and of Confluence in two formats:

- **XML** (space export and site backup of Server and Data Center; the Cloud variant still writes this format as well): report, anonymized copy and import file.
- **Tables (CSV)** of the Cloud variant (space export and site backup): report, anonymized copy and import file.

It can do three things:

1. **Report:** What does the export contain? Objects or tables, macros with their parameters, elements of the storage format, attachments, findings. The report never contains content.
2. **Anonymized copy:** the same export with the same structure, but without content, people and files. It allows developing the importer without the original leaving the house.
3. **Import file:** the export converted into the format the wiki imports, with all content and files. Format and specification for the wiki: [import-file.md](import-file.md). The wiki itself cannot import the file yet.

The report compares the macros and elements in use with what the wiki covers (see below). The report compares the kinds of permissions as well. Not built yet: further systems. Bodies in the old wiki markup are converted; the import file counts them, so that such pages get compared with the source.

The program is checked against exports built by hand and against 95 public sample exports of the open-source importer of XWiki (several versions, both formats). Every anonymized copy gave the same report as its original. These samples are not in the repository.

## Build and run

```bash
CGO_ENABLED=0 go build -o ewiki-import-helper ./tools/importhelper
./ewiki-import-helper -in export.zip -report report.json -lang en
./ewiki-import-helper -in export.zip -anonymize copy.zip
./ewiki-import-helper -in export.zip -build space.ewikiimport
./ewiki-import-helper -verify space.ewikiimport
```

| Flag | Meaning |
|---|---|
| `-in` | Export file (zip, for WordPress also the XML file alone). It is only read. |
| `-system` | Source system: `confluence` (default) or `wordpress`. |
| `-report` | Writes the complete report as JSON. The file must not exist yet. |
| `-anonymize` | Writes the anonymized copy (XML and tables). The file must not exist yet. |
| `-keep-dates` | Keeps dates and times in the copy. Without the flag, every date becomes the same day. |
| `-build` | Writes the import file (XML and tables). The file must not exist yet. It holds all content. After writing it is checked completely. |
| `-allow-gaps` | Writes the import file even when the wiki does not cover everything. What is missing is marked in the file (`import-missing`) and counted in the manifest. Without the flag `-build` stops in that case. |
| `-verify` | Checks an import file completely and exits. |
| `-lang` | Language of the summary on the screen: `en` or `de`. |
| `-max-xml-gb` | Largest allowed size of the object file in the export (default 64 GiB). |
| `-catalog` | Prints the catalog of known macros as JSON. |
| `-site-mapping` | Mapping for the macros of the own site (see [Macros of the own site](#macros-of-the-own-site)). |
| `-plugin-tables` | Folder with tables of plugins exported from the database of the source as CSV (one file `AO_….csv` per table, column names in the first line). For data an export of a space does not hold, see [Data that apps keep outside the page](#data-that-apps-keep-outside-the-page). |
| `-sql-dump` | Dump of the database of the source as SQL text (PostgreSQL, MySQL or MariaDB, SQL Server, Oracle). For data an export of a space does not hold. Only the tables the program names are read; nothing is executed. See "Dump of the database". |
| `-sql-tables` | Writes the names of the tables of `-sql-dump` with their columns and counts of rows as JSON to this file and exits. The file holds no value of the dump and may be passed on. |
| `-values` | Lists the values the parameters of one macro have in the current pages, with counts, and exits. This is content of the export: the list appears on the screen only and is part of no report. |

The program is a single file without dependencies. It reads the export piece by piece; the memory it needs depends on the largest single object, not on the size of the export.

## The report

- **Objects:** every class with its count and its properties (name, kind of values). The report shows values only for enumerations, media types and keys of plugins.
- **Content:** pages, posts, comments and attachments by state, split into current and old versions.
- **Macros:** name, count (in current content and in total), kind of body, parameters with the kind of their values, surrounding macros. For macros with a query (parameter `cql`), `queries` says how the queries are built: fields, operators and functions, with `x` at the place of every value (`label = x and space = currentspace()`), with a count per shape. Only time spans (`now("-4w")`) and the kind of content (`type = "page"`) stay. A field the program does not know is called `field` there. Every macro is checked against the catalog: `builtin` or `app` (documented), `observed` (seen in public samples, not researched yet) or `unknown`.
- **Structure and permissions:** spaces, pages and how many of them have child pages (they become categories), depth of the page tree, versions, comments and replies, labels, users, groups, templates, restrictions of pages; and every kind of permission with its count and the rights of the wiki that cover it.
- **Attachments:** objects, files, matching, file extensions and media types.
- **Findings:** what a developer has to look at, for example macros outside the catalog or content in the old wiki syntax.

Names of macros, parameters, classes and properties are part of the structure and appear in the report, but only when they look like an identifier. Everything else is counted and not named.

## What the wiki already covers

The report compares every macro in use with the wiki. For this the program carries two files:

- **List of capabilities** [`tools/importhelper/capabilities/wiki.json`](../../../tools/importhelper/capabilities/wiki.json): every macro of the wiki with its parameters, every element type, the rights the wiki can grant, and the HTML elements and attributes the wiki keeps in the text of a page. The HTML is measured, not declared: the test passes every pair of element and attribute through the sanitizer of the wiki and records what is left. The test `TestImportCapabilities` in [`internal/server/import_capabilities_test.go`](../../../internal/server/import_capabilities_test.go) writes it from a running wiki and fails in the CI as soon as wiki and file differ. Writing it again: `EWIKI_UPDATE_CAPABILITIES=1 EWIKI_TEST_DATABASE_URL=… go test ./internal/server -run TestImportCapabilities`.
- **Mapping** [`tools/importhelper/confluence/mapping.json`](../../../tools/importhelper/confluence/mapping.json): for every macro of the source system, which macro of the wiki shows it, which parameter goes where and what is missing. This is where development records its decisions. A test checks that every target and every target parameter is in the list of capabilities.
- **Mapping of elements** [`tools/importhelper/confluence/elements.json`](../../../tools/importhelper/confluence/elements.json): the same for the elements of the storage format that are not HTML (links, images, tasks, layouts, emoticons, variables of templates). HTML elements need no entry; the measurement in the list of capabilities applies to them.
- **Mapping of permissions** [`tools/importhelper/confluence/permissions.json`](../../../tools/importhelper/confluence/permissions.json): for every permission on spaces, every global permission and every restriction of pages the rights of the wiki. For this the list of capabilities names the rights the wiki can grant.

The states of a mapping:

| State | Meaning |
|---|---|
| `mapped` | A macro of the wiki shows it, every parameter has a place. |
| `partial` | A macro of the wiki shows it, parameters or values are missing. |
| `design` | Needs a decision or the design of the conversion. |
| `missing` | Nothing in the wiki shows it. Also every macro without an entry. |

For each macro the report names the state, the target and the used parameters without a place in the wiki. A used parameter without a place turns `mapped` into `partial`. For every element in the bodies the report names its count, its attributes (names only) and its place in the wiki; for HTML also the attributes in use that the wiki removes (for example `style`). The readiness is `blocked` as long as a macro, an element or a permission in use is not covered completely, else `content-covered`. The conversion follows the mapping (`-build`); with `-allow-gaps` it writes the import file even when the state is `blocked` and marks in it what is missing.

A macro does not always become a block of the wiki. The field `as` of the mapping then names the way of conversion:

| `as` | Conversion |
|---|---|
| (empty) | The macro becomes the block `target`. Parameters without a place travel in the parameter `_import` of the block. |
| `unwrap` | Only the content is kept; the macro has no effect in the wiki. |
| `hidden` | Stays in the page, is not shown (the reader of the source does not see it either). |
| `restricted` | The macro limits who sees the content. Until the wiki can do that, only editors see it. So nobody sees more than in the source. |
| `part` | Part of the macro around it (tab, step); converted there. |
| `element` | An HTML element around the content (`element`). |
| `text` | A fixed text (`text`), for example a symbol. |
| `code` | The plain text content as a code block. |
| `language` | The content of the page in one language. At the top level of the page every language becomes a translation. |
| `diagram` | A diagram stored as a file attached to the page. Its picture is shown; the file stays attached. |
| `markdown` | Markdown in the text content; converted like the rest of the page. |
| `pages` | The body is a list of links to pages. Every page becomes a part of the target (a tab, for example) that is named like the page and shows it (block `include`). |

Further fields: `parts` (which macros in the body are the parts, which parameter is their title and, with `link`, which parameter names the link the whole part leads to; the part then ends with this link), `derived` (a parameter of the target whose value follows from the value of a parameter of the source), `body_to` (parameter of the target that gets the text content), `values` (translation of the values of a parameter), `preview` (parameters that name the file of a diagram).

Three rules hold for every macro:

- A parameter without a value is not counted as a loss.
- A macro with parts that holds no part has built its content itself (cards from pages with a label, for example). It is kept as a marked block with all its settings instead of appearing as an empty block.
- **Security:** A macro that no mapping knows has content, and its name says that it limits who sees the content (for example `only`, `hide`, `restrict`, `private`, `internal`, `admin`). Then only editors see the content (`restricted`) until a person has decided. The list of losses counts these cases.

Whoever builds or changes a macro of the wiki: write the list of capabilities again, adjust the entry in the mapping, commit both.

## The anonymized copy

The rule is: only what a rule explicitly knows as structure is kept. Everything unknown is replaced.

| What | What becomes of it |
|---|---|
| Texts in content, comments on versions, descriptions, unknown properties | filler text of the same length |
| Titles, keys of spaces, users, groups, email addresses, labels, file names | pseudonyms; the same value gives the same pseudonym everywhere in one copy, so that references still match. File extensions stay. |
| Files of attachments and all other files | empty |
| Tables of plugins | the structure stays, values are replaced like the cells of tables |
| Dates and times | the same day, unless `-keep-dates` is set |
| Addresses in links | `https://example.com/x` |
| Values of macro parameters | filler text; only `true`, `false` and short numbers stay, and the words of a fixed choice for `sort` (`title`, `creation`, `modified`) and `operator` (`AND`, `OR`) |
| Queries of lists (parameter `cql`) | the shape stays: fields, operators and functions. Labels, spaces and titles get the same pseudonyms as everywhere in the copy, numbers of pages stay; every other value becomes `x`. The lists of the copy so ask what the lists of the export ask. |
| Markup, names of macros and parameters, numbers, states, media types, keys of plugins | stay |

In exports made of tables the name of the column decides. Ids, states and keys of plugins stay. Every other cell is replaced and keeps its shape: a number becomes another number with as many digits, a date the same day, text becomes filler text. A person gets the same pseudonym in all tables, also when one table names the person by key and another by account id. Tables of plugins are treated the same way.

The pseudonyms are made with a random key that exists only during the run. Nobody can compute the original from them or compare two copies.

**Final check:** The program reads the finished copy once more, without using the rules, and searches it for every value it replaced. If it finds one, it deletes the copy and reports an error.

**Please look before passing it on:** The program lists the names that stay readable in the copy (macros, parameters, keys of plugins). Macros written in-house can carry internal names.

## WordPress

With `-system wordpress` the program reads the export of a WordPress site (format WXR, one XML file). The export names the files of the media library only by their address. To bring the files along, put the XML file and the folder `uploads` of the site (`wp-content/uploads`) into one zip file. The program never fetches anything from a network.

```bash
./ewiki-import-helper -system wordpress -in site.zip -report report.json -build site.ewikiimport -allow-gaps
```

For WordPress there are the report, the import file and the anonymized copy (`-anonymize`). The copy keeps the structure: items with type and state, the tree of pages, blocks and shortcodes with the names of their settings, the references between posts and the names of the files (empty). Text becomes filler (every letter an x), names and addresses become pseudonyms that are the same for the same original. A password becomes `x`. At the end the program reads the copy again: no word of a replaced value may be in it, unless it is a name of the structure as well. The names of blocks, shortcodes, settings and types stay readable; the program lists them so that you look at them before passing the copy on.

| From the export | In the import file |
|---|---|
| Site | one category |
| Page | element; a page with child pages becomes a category with the page as its start page |
| Posts | category "Blog" with a blog element; every post an element in it |
| Categories and tags of a post | tags (question `wp_categories`) |
| File of the media library | file on the post it belongs to, else on an element "Media" (draft) that lists all other files |
| Comment | comment; of visitors only the name, no e-mail address, no website, no network address. Comments that were not approved and pingbacks are left out (counted). |
| Entry of a menu | link of the navigation (`shortcut`); the name of the menu and the nesting are lost (counted) |
| old address of a post | redirect (`redirect`; the path is in `source` as `path`) |
| featured image, "sticky" | properties `featured_image`, `sticky` |
| Block that several posts share | its content is copied into every post that uses it (counted) |
| types of items of plugins | see [Plugins](#plugins) |
| types of items the program does not know (theme, own code) | skipped, with kind and id |

The export holds only the current content, no older versions.

**Security:** a post behind a password or a private post arrives as a draft, never public; the password is never in the import file (question `protected`). Scripts, form fields and embedded pages are never carried over: an embedded frame, a video or an embed stays as a link in a marked block. HTML written by hand (block "Custom HTML") is kept apart in `import-raw-html`.

**Content:** the block editor marks every block with a comment; the classic editor writes HTML with line breaks instead of paragraphs and shortcodes in square brackets. Both are converted into the HTML of the wiki. The mapping of blocks and shortcodes is in [`tools/importhelper/wordpress/mapping.json`](../../../tools/importhelper/wordpress/mapping.json) with the ways `html` (the HTML of the block), `grid` (columns), `button`, `macro` (a block of the wiki builds the same list), `raw`, `embed`, `drop` and `missing`. A block that is not in the list (of a plugin) is kept with its settings and its content in a marked block. Only the site knows which names are shortcodes. So a shortcode is what WordPress itself brings, what carries settings (`name="value"`) or has a closing counterpart; anything else in square brackets stays text.

The report names for every block and shortcode the number of uses and the names of the settings, and the names of the settings of posts (`postmeta`). They show which plugins left data behind. Checked with the public test data for themes (two exports, 258 items): the sanitizer of the wiki changes none of the 169 converted bodies.

### Plugins

A WordPress site gets most of its functions from plugins. The export does not list them, but each leaves traces: blocks with its prefix, shortcodes, types of items, settings of items (`postmeta`) and taxonomies. The catalogue [`tools/importhelper/wordpress/plugins.json`](../../../tools/importhelper/wordpress/plugins.json) names these traces for the plugins in wide use (236 entries in the groups SEO, forms, page builders, block libraries, shop, events, languages, tables, galleries, sliders, access, courses, forum, knowledge base, fields, redirects, media, consent and more). For each plugin it says what of its data the export holds (`export`), how far the wiki covers it (`state`: `mapped`, `partial`, `design`, `missing`, or `nothing` when nothing belongs into the wiki) and what the wiki lacks (`wiki`).

The report has the section “Plugins” for it: every plugin found, with the number of its traces by kind. Only names are compared; nothing of the content is read for it. The names of the traces come from the public documentation and the public source of the plugins. An entry is confirmed only by an export that shows it.

What the program makes of the traces:

| Trace | In the import file |
|---|---|
| Shortcodes of page builders that write their layout into the content (three builders and one collection of shortcodes, 119 shortcodes) | Rows with columns become the block `grid`; text, headings, pictures, buttons and galleries stay content; tabs, accordions, texts that open, message boxes, calls to action, counters, testimonials, headers and dividers become the matching blocks. Widths, colours and animations are lost (counted). |
| Types of items that are pages for readers (events, knowledge base, portfolio, FAQ and the like) | one category `c-type-TYPE` per type, every item an element in it |
| Types that are not meant for everybody or need a function the wiki lacks (lessons of courses, products of a shop, downloads with access rules, tables) | as above, but always as a draft |
| Forms of the two form plugins whose forms are in the export | one form element (`content.forms`) per form in the category `c-forms`; at its place in the page a marked block with a link. Only one plain e-mail address becomes an e-mail target, and the import asks before a form sends anything (question `form_mail`). A form no published page shows arrives as a draft. Protection against misuse (quiz, captcha) is dropped: the wiki protects its forms itself. |
| all other types of a plugin (forms of other plugins, orders, messages people sent, logs, code snippets) | skipped, with the name of the plugin as the reason |
| Title and description for search engines, “do not list” (five SEO plugins) | properties `seo_title`, `seo_description`, `noindex`; texts built from templates of the plugin are left out (counted) |
| Start, end and address of an event | properties `event_start`, `event_end` (UTC), `event_all_day`, `event_url` at the page of the event |
| Events of two events plugins whose times are in the export ([`events.go`](../../../tools/importhelper/wordpress/events.go)) | in addition to the page an event (`event`) in a calendar: a container (`calendar`) in the category of the type, with one calendar per category of events. Start, end, whole days, time zone, place (the venue with its address), organizers and cost (in the description), address of the event. The description starts with a link to the page (`/.ewiki-import/ref/e-…`), which holds the text. A series only when its rule is understood in full (daily, weekly with days, monthly by date or by weekday, yearly; single days left out); else the first event arrives and the case is counted, never simplified. Older versions store each event of a series as an item of its own: then each arrives alone, without a rule. Events that are not public stay draft pages. Stored lists of the old site are read by [`php.go`](../../../tools/importhelper/wordpress/php.go): text, numbers and lists only, never objects, with limits, and nothing is executed. Confirmed against the code and the documentation of the plugins, not yet against a real export. |
| Date at which a plugin would have taken the post back | property `expires_at` (counted; the wiki does not act on it by itself) |
| Shortcodes of plugins and themes many sites use (about 300 names: texts that open, accordions, tabs, columns, boxes, formulas, lists of pages, embedded pages and videos, PDF viewers, maps, bookings, calendars, search, snippets of code and others) | What has a block in the wiki becomes that block (`expand`, `accordion`, `tabs`, `panel`, `divider`, `math`, `children`, `pagetree`); columns without a container that follow one another become one row of the block `grid` (a column whose name ends in `_last` closes the row); what loads or runs something stays a marked block (an address outside as a link, never embedded). The place of a snippet of code and of a calendar that follows an address is shown to editors only (`restricted`): the settings can name a secret. A word in square brackets without settings and without an end stays text. |
| Language of a post and the group of its translations | `lang` on the revision, property `translation_group` |
| Page that only leads to another address | property `links_to` |
| Values of custom fields (found by the pair of a value and the key of its definition, `field_…`) | hidden properties in the group `custom fields`; text, number, date, yes/no, formatted text, file and reference to a post. Lists, people and very long values are left out (counted), a field of the type password always. The import asks before readers see the values (question `custom_fields`): on the old site only the theme showed them, and they can hold notes for editors. |
| Table of a table plugin | draft with the table as HTML |
| Table of contents, placed by hand | block `toc` |
| Code with colours | code block |

Blocks of block libraries (249 blocks of 13 libraries in the mapping): rows with columns become the block `grid`, also when the library puts several elements around the columns. Headings, text, lists, boxes, pictures and galleries stay content; buttons, dividers, tables of contents and lists of posts become blocks. The title of a panel of an accordion stands in a button in the source and becomes a heading. A grid inside a part of a grid has no place: the outer row is then written one column after another and the inner one stays a grid. Form blocks stay marked blocks only editors see (field `editors_only` in the mapping), because their settings name recipients. Elements that only group other blocks and say nothing without their class are dropped.

**Tables of the database beside the export** ([`tables.go`](../../../tools/importhelper/wordpress/tables.go), switch `-plugin-tables FOLDER`): The export leaves out what plugins keep in tables of their own and in the options. A folder with the results of fixed queries (one file `NAME.tsv` per query, tab separated as the client of the database writes them, column names in the first line) fills these gaps:

| File | What the program takes from it |
|---|---|
| `options` | three options only: the list of active plugins (the report names each, also those the catalogue does not know: state `unknown`), the time zone (with it the events of two events plugins that store local times only become events of a calendar too; without it they stay pages), the numbers of the tables of the table plugin (a table a page shows by number is written into the page). No other option is read. |
| `icl_translations` | language of each post (`lang` at the revision) and the group of its translations (property `translation_group`) |
| `ppc_exceptions`, `ppc_exception_items`, `pp_groups`, `posts_tree`, `term_taxonomy` | rules of the plugin for permissions. A post from which reading is taken from anybody, a post in such a category (also in the categories below it when the rule says so), the pages below such a page, and every post of a type of which visitors see only a list arrive as drafts. Who may read instead is not carried over; the rights are to be set after the import. Rules on editing and rights given in addition limit no reader and are only counted. A rule that cannot be worked out per post is a finding of its own (`rules-not-worked-out`). |
| `redirection_items` | redirects kept by hand: only a redirect that is switched on and leads from one address of the old site to something that arrives is carried over (line `redirect`). Patterns, targets outside, redirects that depend on who asks, and error pages are not carried over and are counted with the reason. |
| `users`, `user_roles`, `pp_group_members`, `ppc_roles`, `tec_events`, `tec_occurrences` | counted, not used yet |

Security: only these files are read, and of each only the named columns; nothing in the folder is executed. Passwords, keys and sessions are never read. The rules are read to keep a post from becoming public, never to give anybody more than the old site did. The output names the files with their count of rows, never a value. The queries are written from the code and the documentation of the plugins and are not confirmed against a real database.

**Security with plugins:**

- A post a plugin shows to some people only (a setting of the post, for example roles or groups) arrives as a draft. The rule itself is not carried over.
- Content inside a shortcode that shows it to some people only (members, roles, people who are signed in) is kept in a marked block with `restricted`: only editors see it until a person has decided.
- Several membership plugins keep their rules in tables of their own or in the options. **The export then does not say which pages were protected.** When the program finds traces of such a plugin, the report warns (`access-rules-not-in-export`) and the import file asks the question `protected`. A plugin that leaves no trace at all in the export cannot be found: please check the list of active plugins of the site before the import.
- A menu entry only some roles saw does not become a link for everybody.
- A post with a status a plugin added arrives as a draft.
- Code snippets, scripts and HTML written by hand on the old site are never run or shown.

The page builder in widest use does not write its layout into the content but as a tree (JSON) into a setting of the post. The program reads this tree ([`elementor.go`](../../../tools/importhelper/wordpress/elementor.go)): sections with columns and containers laid out in a row become the block `grid`; heading, text, picture, button, lists, tabs, accordion, counter, progress, alert, testimonial, call to action and map become content or blocks. The report lists the widgets as `elementor:NAME`. The form widget becomes a form element in the category `c-forms`, with the same rules as the forms of form plugins; the page links to it. A widget the program does not know (lists of posts, templates, widgets of add-ons) stays a marked block with its settings that only editors see. For a widget of a widespread collection of content widgets (told by the start of its name, [`elementor_addons.go`](../../../tools/importhelper/wordpress/elementor_addons.go)) the texts for readers stay in the page as well: settings whose name points to a title, a line below it or a text, also in lists of entries, in the order of the names. For security never for a widget whose name says a form, a sign-in, a list of posts, a shop or something for members, and never a setting whose name says an address, a recipient or a secret. When the tree cannot be read, the copy in the content field is carried over.

**Settings with secrets never travel** (for every source system, [`internal/importfile/secrets.go`](../../../internal/importfile/secrets.go)): macros, blocks, shortcodes and widgets carry their settings inside the page, where everybody who may read the page can see them. A setting whose name points to a key, a password or the address of a service (for example `api_key`, `token`, `webhook`) is left out and counted. The rule goes by the name of a setting, not by its value.

Other page builders that keep their layout outside the content are not read yet: the copy in the content field (texts, pictures, links) is carried over, the layout is not. The report says so (`builder-layout-not-read`).

## Macros of the own site

Every Confluence site has macros of its own (user macros written by its administrators) that no public list knows. Their names say something about the site. So they do not belong into the built-in mapping but into a file of their own that is kept outside the program:

```bash
./ewiki-import-helper -in export.zip -site-mapping site-mapping.json -report report.json
```

The file has the form of the built-in mapping ([`tools/importhelper/confluence/mapping.json`](../../../tools/importhelper/confluence/mapping.json)): `{"macros": [ … ]}` with `source`, `state`, `target`, `params` and the other fields. The program checks it against the list of capabilities of the wiki at the start and stops on an error (unknown block, unknown setting, misspelled field). An entry for a macro the built-in mapping knows replaces that entry. The report names `site` as the origin of such macros, and the version of the mapping ends in `+site`.

The report shows which macros of the site are still missing: origin `unknown`, with the names of their parameters and the kind of their body. The file can be written from that without knowing the content of the pages.

Some mappings need the values of a parameter, for example the names of icons or the texts of a status. The report never holds them. Whoever owns the export lists them:

```bash
./ewiki-import-helper -in export.zip -values status-handy
```

The list shows the values of the current pages per parameter with their counts (at most 500 different values, the first 64 bytes of each). It appears on the screen only.

**Colour from the text:** Some apps do not store the colour of a status in the page but in their settings; an export does not hold it. The mapping of the site can derive the colour from the text:

```json
{"source": "status-handy", "state": "partial", "target": "status",
 "params": {"Status": "text", "id": "-"},
 "derived": {"color": {"from": "Status", "values": {"done": "green", "open": "red", "*": "grey"}}}}
```

The values on the left are in lower case; `*` stands for all others.

## Data that apps keep outside the page

Some apps do not store in the page what the page shows. Example: the app Handy Macros keeps the colours of its statuses in tables of its own (`AO_9437C1_STATUS_ENTITY`, `AO_9437C1_STATUS_MACRO_ENTITY`). An export of a space does not hold these tables; the vendor of the app says so explicitly. The program reads them when

- the export holds them (backup of the plugin tables in a site backup), or
- they lie as CSV files in a folder: `-plugin-tables folder`, or
- a dump of the database holds them: `-sql-dump file` (see below).

Then every status gets the colour of the wiki nearest to its background colour; the exact colours travel in `_import` at the block (`background`, `colour`; `outline` when the source draws the status as an outline). The app writes every change of a status into the page as a new version; so the text of the page is what counts, also in an old version. The match is made in this order: by the id of the macro when its status in the tables has this text; else by the text in the set of the macro (this is how an old version finds the status it had); else by the text over all sets when every status with this text has the same colours. When nothing is found, the colour stays grey and the list of losses counts the case (status not in the tables, or the same text in different colours). After the import file is written, the output names the tables of the folder with the count of their rows and whether the program uses them, and how many statuses got their colours from the tables; names and counts only, never a value. Without the tables the colour is grey, unless the mapping of the site derives it.

The public documentation of the app names the tables and their keys, not the columns with name and colours. The program recognises these columns by their names. When a table does not fit, it does not guess: the list of losses names the table with the names of its columns.

**Icons:** Name and size of an icon are in the page. The name is brought into the form of the names of the wiki, the size becomes one of the sizes of the wiki; the wiki looks up the matching icon at import (question `icons` in [`import-file.md`](import-file.md)).

## Dump of the database

A dump of the database of the source can stand beside the export (`-sql-dump file`). The export stays the base: it decides what is imported. The dump only adds what the export refers to. Without it everything works as before.

The program reads the forms the usual tools write:

| Database | Form |
| --- | --- |
| PostgreSQL | `pg_dump` in plain format: blocks `COPY … FROM stdin;` and `INSERT` statements |
| MySQL, MariaDB | `mysqldump`: `INSERT` statements with many rows, names in backticks |
| SQL Server | script with data: `INSERT [dbo].[table] (…) VALUES (…)`, batches with `GO` |
| Oracle | export as `INSERT` statements, also with `to_date(…)`, `to_clob(…)` and texts joined by `\|\|` |

It does not read binary backups (for example the format `custom` of `pg_dump`, `.bak` of SQL Server, Data Pump of Oracle); such backups have to be written as SQL text first.

A dump of a whole system holds far more than is imported: password hashes, keys, access data of services, licences and the content of every area. So:

- **Named tables only.** The tables named in the program are read (`sqlTables` in `confluence/sqlsource.go`). Every other table is passed over without a value being kept in memory.
- **No secrets.** Of a table that is read, a column whose name points to a secret is passed over (the same rule as for settings of blocks).
- **Only what belongs to the export.** A table is in the list only when nothing of it reaches the import file but what belongs to the export. These are the two tables of the statuses of Handy Macros (a status is found by the id of its macro in a page), the tables of the calendars and the links of the navigation. Of the calendars of a whole system only what belongs to a space of the export is carried over, with events, rights and people. A calendar of another space or a personal calendar is dropped before anything is written: no name, no event, no person, no group of it reaches the import file (`settlePlugins` in `confluence/plugindata.go`). When such a calendar is shown in a space of the export, the program counts that as a loss, so that someone can decide to export its space as well. The same holds for tables from a folder (`-plugin-tables`).
- **What does not arrive is named.** After the import file is written, the output names the tables read and, apart from them, the tables of apps (their name starts with `AO_`) that hold rows in the dump and that the program does not read, the largest first. Each stands for data of an app that is not carried over. Only names and counts of rows are named.
- **Nothing is executed.** The dump is read like a text. No database is started and no connection is opened. What the program does not understand it skips and counts.
- **No values in outputs.** The screen and the file of `-sql-tables` show only names of tables and columns and counts of rows.
- **Where it stays.** The dump never belongs in a repository and is never uploaded to the wiki. It stays on the host the program runs on.

New readers need the names of tables and columns, not the data: `-sql-dump file -sql-tables tables.json` writes exactly that.

## Security

An export is foreign input. The program unpacks nothing to disk, resolves no XML entities, limits the size of the object file, of one object, the nesting and the number of files, and never overwrites an existing file. Report and copy are created with the permissions `0600`. Broken markup does not stop the program: what is not a tag is text and is replaced.

## The catalog of macros

[`tools/importhelper/confluence/catalog/macros.json`](../../../tools/importhelper/confluence/catalog/macros.json) names the macros that exist in the source system, even when an export does not use them: name in the storage format, title, kind of body, parameters, short description and source. The sources are in the file.

- `builtin`: shipped with the product. Parameters from the documentation of the vendor are in `params`, further ones from public sample exports in `params_seen`.
- `observed`: seen in public sample exports or handled by the open-source importer of XWiki. Vendor and function are not researched yet.
- `unresolved`: documented macros whose name in the storage format is not confirmed yet.

- `app`: macro of an app, confirmed by the knowledge base of the vendor (which macro names belong to which app) or by the documentation of the app; `app` names the app. Parameters are mostly not recorded there yet.

For `observed`, `likely_app` names an assumption from the name. The report shows the app of every macro and marks assumptions.

## What is known about the format

**XML:** a zip file with `entities.xml` (all objects), `exportDescriptor.properties` and the folder `attachments`. A site backup contains no files of attachments.

**Tables:** a zip file with one CSV file per database table (`content`, `bodycontent`, `spaces` …), at the top in a space export, in the folder `data` in a site backup. The files are named `.csv.gz` but are not always compressed; the program decides by the content. The bodies are in the same storage format as in XML.

**Tables of plugins:** plugins keep tables of their own (their names start with `AO_`). An export made of tables holds each as a CSV file. An XML export holds all of them in one file, the backup of the plugin tables (`plugin-data/com.atlassian.activeobjects.confluence.spi/activeObjectsBackupRestoreProvider.pdata`): per table the columns and per row the values with their type. The report names every table with its number of rows and the shape of its columns, never a value. From them the import file takes the calendars with their events and the links people put into the navigation of a space. The anonymized copy keeps the tables and replaces their values by the same rules.

**Files of attachments:** `attachments/<page>/<attachment>/<version>`. `<page>` is the latest version of the page, `<attachment>` the latest version of the attachment in XML and the version itself in tables. Newer exports name the path in the property `FILESTORE_ID` of the attachment.

Inside a body in XML, `]] >` stands for the end of a CDATA section.

Sources:

- Documentation of the format by the XWiki project: <https://www.xwiki.org/xwiki/bin/view/documentation/extensions/admin/confluence/xml-format/>
- Open-source importer of XWiki with sample exports: <https://github.com/xwiki-contrib/confluence>
- Storage format of the macros (vendor): <https://confluence.atlassian.com/spaces/CONF54/pages/428803596/Confluence+Storage+Format+for+Macros>
- List of the macros of Data Center (vendor): <https://confluence.atlassian.com/doc/macros-139387.html>
- End of support for the XML export of the Cloud variant on 1 December 2026 (vendor): <https://support.atlassian.com/confluence/kb/xml-export-end-of-life-confluence-cloud/>

## Where things are

- [`tools/importhelper/main.go`](../../../tools/importhelper/main.go): flags and flow.
- [`tools/importhelper/xmlscan/xmlscan.go`](../../../tools/importhelper/xmlscan/xmlscan.go): splits XML into pieces without interpreting it.
- [`tools/importhelper/confluence/export.go`](../../../tools/importhelper/confluence/export.go): opens the export, limits, reads objects one after the other.
- [`tools/importhelper/confluence/tables.go`](../../../tools/importhelper/confluence/tables.go): reads the tables of the CSV format.
- [`tools/importhelper/confluence/storage.go`](../../../tools/importhelper/confluence/storage.go): reads bodies in storage format (macros, parameters, elements).
- [`tools/importhelper/confluence/analyze.go`](../../../tools/importhelper/confluence/analyze.go): builds the report.
- [`tools/importhelper/confluence/values.go`](../../../tools/importhelper/confluence/values.go): kinds of values, pseudonyms, filler text.
- [`tools/importhelper/confluence/anonymize.go`](../../../tools/importhelper/confluence/anonymize.go): rules per property, writes the copy, final check.
- [`tools/importhelper/confluence/anonymize_tables.go`](../../../tools/importhelper/confluence/anonymize_tables.go): rules per column for exports made of tables.
- [`tools/importhelper/confluence/plugintables.go`](../../../tools/importhelper/confluence/plugintables.go): reads the tables of plugins from both formats.
- [`tools/importhelper/confluence/plugindata.go`](../../../tools/importhelper/confluence/plugindata.go): calendars, events and links of the navigation for the import file.
- [`tools/importhelper/confluence/roadmap.go`](../../../tools/importhelper/confluence/roadmap.go): reads the plan of the roadmap planner.
- [`tools/importhelper/capabilities/capabilities.go`](../../../tools/importhelper/capabilities/capabilities.go): loads the list of capabilities of the wiki.
- [`tools/importhelper/confluence/mapping.go`](../../../tools/importhelper/confluence/mapping.go): loads and checks the mapping.
- [`tools/importhelper/confluence/catalog.go`](../../../tools/importhelper/confluence/catalog.go): loads the catalog.
- [`tools/importhelper/report/report.go`](../../../tools/importhelper/report/report.go): structure of the report and text output.
- [`internal/importfile/importfile.go`](../../../internal/importfile/importfile.go): format of the import file, writing and complete check (shared with the wiki); [`pagebody.go`](../../../internal/importfile/pagebody.go): a page as the Markdown the wiki stores, converted with the code of the wiki.
- [`tools/importhelper/confluence/build.go`](../../../tools/importhelper/confluence/build.go): builds the import file: page tree to categories, versions, files, comments, permissions.
- [`tools/importhelper/confluence/tableobjects.go`](../../../tools/importhelper/confluence/tableobjects.go): turns the rows of the tables into the same objects as the XML format.
- [`tools/importhelper/confluence/forms.go`](../../../tools/importhelper/confluence/forms.go), [`forms_matrix.go`](../../../tools/importhelper/confluence/forms_matrix.go), [`forms_conditions.go`](../../../tools/importhelper/confluence/forms_conditions.go), [`cql.go`](../../../tools/importhelper/confluence/cql.go), [`markdown.go`](../../../tools/importhelper/confluence/markdown.go): forms (also matrix fields: one field per row; conditional fields: the condition `show_if` of the target field), list queries, Markdown.
- [`tools/importhelper/confluence/wikimarkup.go`](../../../tools/importhelper/confluence/wikimarkup.go): converts the old wiki markup into the storage format.
- [`tools/importhelper/confluence/convert.go`](../../../tools/importhelper/confluence/convert.go): converts bodies from the storage format into the HTML of the wiki (then into Markdown, see `pagebody.go`).
- [`tools/importhelper/confluence/lists.go`](../../../tools/importhelper/confluence/lists.go) and [`cql.go`](../../../tools/importhelper/confluence/cql.go): macros that list the pages matching a question. `cql.go` splits the query text into filters and order and builds the shape without values for report and copy (`cqlShape`). `lists.go` reads the question from the query or from the older parameters (labels, spaces, kind, order) and writes it as sources and conditions of the wiki; what cannot be said is counted as a loss and travels with the block.
- [`tools/importhelper/htmltidy/htmltidy.go`](../../../tools/importhelper/htmltidy/htmltidy.go): brings the converted HTML into the form the wiki stores without a change: wrappers without attributes go, formatting cut into pieces becomes one, line breaks stand outside the formatting, blocks do not stand inside formatting, lists directly in lists go into an item. The content stays the same. Both adapters call it before `pagebody.go`. [`changekind.go`](../../../tools/importhelper/htmltidy/changekind.go) names, for every page the wiki would still change, the kind of the change without content: only the elements and the names of their attributes at the place, before and after. The import file counts them under “kind of change (markup only, no content): …”, with the first character that differs (letter, digit or code point). For changes by the conversion to Markdown, [`changecontext.go`](../../../tools/importhelper/htmltidy/changecontext.go) also names the surroundings of the place: what it is nested in and which elements stand before and after it (“surroundings of a change (markup only, no content): …”).
- [`tools/importhelper/sqldump/sqldump.go`](../../../tools/importhelper/sqldump/sqldump.go): reads rows from a dump of a database as SQL text (four dialects) without executing anything; values of tables and columns that are not asked for are not kept. [`confluence/sqlsource.go`](../../../tools/importhelper/confluence/sqlsource.go): the list of the tables read from a dump and the security rules for it.
- [`tools/importhelper/wordpress/`](../../../tools/importhelper/wordpress/): the adapter for WordPress: `wxr.go` (reads the export), `site.go` (items without content), `content.go` and `shortcodes.go` (conversion of content), `mapping.json` (blocks and shortcodes), `analyze.go` (report), `build.go` (import file), `anonymize.go` (anonymized copy), `plugins.go` and `plugins.json` (catalogue of plugins and their traces), `shortcode_ways.go` (ways of the conversion for shortcodes of page builders and plugins), `plugindata.go` (settings of plugins as properties, tables), `events.go` (events of events plugins as calendars and events), `php.go` (reads stored lists of the old site without executing anything), `tables.go` (tables of the database beside the export), `elementor_addons.go` (texts of widgets of widespread collections), `forms.go` (forms of form plugins), `fields.go` (custom fields). The form of the settings of a form element for all source systems is in [`tools/importhelper/formdef/`](../../../tools/importhelper/formdef/).
