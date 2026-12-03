# Import helper: preparing exports of other systems

The import helper is a stand-alone program. It runs on a machine without a wiki, without a database and without a network, reads the export of another system and prepares its import. The code is in [`tools/importhelper/`](../../../tools/importhelper/).

## State

This version reads XML exports of Confluence (space export and site backup of Server and Data Center). It can do two things:

1. **Report:** What does the export contain? Objects, macros with their parameters, elements of the storage format, attachments, findings. The report never contains content.
2. **Anonymized copy:** the same export with the same structure, but without content, people and files. It allows developing the importer without the original leaving the house.

Not built yet: the comparison with what the wiki already covers, the import file for the wiki, the export of the Cloud variant as tables (CSV) and further systems. The report therefore always names the readiness `not-evaluated`. For now, the findings and the section about the anonymized copy appear in English only.

## Build and run

```bash
CGO_ENABLED=0 go build -o ewiki-import-helper ./tools/importhelper
./ewiki-import-helper -in export.zip -report report.json -lang en
./ewiki-import-helper -in export.zip -anonymize copy.zip
```

| Flag | Meaning |
|---|---|
| `-in` | Export file (zip). It is only read. |
| `-report` | Writes the complete report as JSON. The file must not exist yet. |
| `-anonymize` | Writes the anonymized copy. The file must not exist yet. |
| `-keep-dates` | Keeps dates and times in the copy. Without the flag, every date becomes the same day. |
| `-lang` | Language of the summary on the screen: `en` or `de`. |
| `-max-xml-gb` | Largest allowed size of the object file in the export (default 64 GiB). |
| `-catalog` | Prints the catalog of known macros as JSON. |

The program is a single file without dependencies. It reads the export piece by piece; the memory it needs depends on the largest single object, not on the size of the export.

## The report

- **Objects:** every class with its count and its properties (name, kind of values). The report shows values only for enumerations, media types and keys of plugins.
- **Content:** pages, posts, comments and attachments by state, split into current and old versions.
- **Macros:** name, count (in current content and in total), kind of body, parameters with the kind of their values, surrounding macros. Every macro is checked against the catalog: `builtin`, `app` or `unknown`.
- **Attachments:** objects, files, matching, file extensions and media types.
- **Findings:** what a developer has to look at, for example macros outside the catalog or content in the old wiki syntax.

Names of macros, parameters, classes and properties are part of the structure and appear in the report, but only when they look like an identifier. Everything else is counted and not named.

## The anonymized copy

The rule is: only what a rule explicitly knows as structure is kept. Everything unknown is replaced.

| What | What becomes of it |
|---|---|
| Texts in content, comments on versions, descriptions, unknown properties | filler text of the same length |
| Titles, keys of spaces, users, groups, email addresses, labels, file names | pseudonyms; the same value gives the same pseudonym everywhere in one copy, so that references still match. File extensions stay. |
| Files of attachments and all other files | empty |
| Dates and times | the same day, unless `-keep-dates` is set |
| Addresses in links | `https://example.com/x` |
| Values of macro parameters | filler text; only `true`, `false` and short numbers stay |
| Markup, names of macros and parameters, numbers, states, media types, keys of plugins | stay |

The pseudonyms are made with a random key that exists only during the run. Nobody can compute the original from them or compare two copies.

**Final check:** The program reads the finished copy once more, without using the rules, and searches it for every value it replaced. If it finds one, it deletes the copy and reports an error.

**Please look before passing it on:** The program lists the names that stay readable in the copy (macros, parameters, keys of plugins). Macros written in-house can carry internal names.

## Security

An export is foreign input. The program unpacks nothing to disk, resolves no XML entities, limits the size of the object file, of one object, the nesting and the number of files, and never overwrites an existing file. Report and copy are created with the permissions `0600`. Broken markup does not stop the program: what is not a tag is text and is replaced.

## The catalog of macros

[`tools/importhelper/confluence/catalog/macros.json`](../../../tools/importhelper/confluence/catalog/macros.json) names the macros that exist in the source system, even when an export does not use them: name in the storage format, title, kind of body, parameters, short description and source. It comes from the public documentation of the vendor; the sources are in the file. `unresolved` holds documented macros whose name in the storage format is not yet confirmed by a source. Macros of apps are still missing.

## What is known about the format

An export is a zip file with `entities.xml` (all objects), `exportDescriptor.properties` and the folder `attachments`. The facts come from public sources and are not yet checked against a real export:

- Documentation of the format by the XWiki project: <https://www.xwiki.org/xwiki/bin/view/documentation/extensions/admin/confluence/xml-format/>
- Storage format of the macros (vendor): <https://confluence.atlassian.com/spaces/CONF54/pages/428803596/Confluence+Storage+Format+for+Macros>
- List of the macros of Data Center (vendor): <https://confluence.atlassian.com/doc/macros-139387.html>

Assumptions a real export has to confirm: the file of an attachment is at `attachments/<content>/<id of the latest version>/<version>`; inside a body, `]] >` stands for the end of a CDATA section.

## Where things are

- [`tools/importhelper/main.go`](../../../tools/importhelper/main.go): flags and flow.
- [`tools/importhelper/xmlscan/xmlscan.go`](../../../tools/importhelper/xmlscan/xmlscan.go): splits XML into pieces without interpreting it.
- [`tools/importhelper/confluence/export.go`](../../../tools/importhelper/confluence/export.go): opens the export, limits, reads objects one after the other.
- [`tools/importhelper/confluence/storage.go`](../../../tools/importhelper/confluence/storage.go): reads bodies in storage format (macros, parameters, elements).
- [`tools/importhelper/confluence/analyze.go`](../../../tools/importhelper/confluence/analyze.go): builds the report.
- [`tools/importhelper/confluence/values.go`](../../../tools/importhelper/confluence/values.go): kinds of values, pseudonyms, filler text.
- [`tools/importhelper/confluence/anonymize.go`](../../../tools/importhelper/confluence/anonymize.go): rules per property, writes the copy, final check.
- [`tools/importhelper/confluence/catalog.go`](../../../tools/importhelper/confluence/catalog.go): loads the catalog.
- [`tools/importhelper/report/report.go`](../../../tools/importhelper/report/report.go): structure of the report and text output.
