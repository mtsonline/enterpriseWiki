# Import-Helper: Exporte anderer Systeme vorbereiten

Der Import-Helper ist ein eigenständiges Programm. Es läuft auf einem Rechner ohne Wiki, ohne Datenbank und ohne Netzwerk, liest den Export eines anderen Systems und bereitet dessen Import vor. Der Code liegt in [`tools/importhelper/`](../../../tools/importhelper/).

## Stand

Diese Version liest Exporte von Confluence in zwei Formaten:

- **XML** (Bereichs-Export und Site-Sicherung von Server und Data Center; auch die Cloud-Variante schreibt dieses Format noch): Bericht und anonymisierte Kopie.
- **Tabellen (CSV)** der Cloud-Variante (Bereichs-Export und Site-Sicherung): nur der Bericht.

Sie kann zwei Dinge:

1. **Bericht:** Was enthält der Export? Objekte oder Tabellen, Makros mit ihren Parametern, Elemente des Speicherformats, Anhänge, Befunde. Der Bericht enthält nie Inhalte.
2. **Anonymisierte Kopie:** derselbe Export mit gleicher Struktur, aber ohne Inhalte, Personen und Dateien. Mit ihr lässt sich der Importer entwickeln, ohne dass das Original das Haus verlässt.

Noch nicht gebaut sind: der Abgleich mit dem, was das Wiki schon abbildet, die Import-Datei für das Wiki, die anonymisierte Kopie eines Exports aus Tabellen und weitere Systeme. Der Bericht nennt deshalb als Bereitschaft immer `not-evaluated`.

Geprüft ist das Programm an selbst gebauten Exporten und an 95 öffentlichen Beispiel-Exporten des quelloffenen Importers von XWiki (verschiedene Versionen, beide Formate). Jede anonymisierte Kopie ergab denselben Bericht wie ihr Original. Diese Beispiele liegen nicht im Repository.

## Bauen und starten

```bash
CGO_ENABLED=0 go build -o ewiki-import-helper ./tools/importhelper
./ewiki-import-helper -in export.zip -report bericht.json -lang de
./ewiki-import-helper -in export.zip -anonymize kopie.zip
```

| Schalter | Bedeutung |
|---|---|
| `-in` | Export-Datei (zip). Sie wird nur gelesen. |
| `-report` | Schreibt den vollständigen Bericht als JSON. Die Datei darf noch nicht existieren. |
| `-anonymize` | Schreibt die anonymisierte Kopie (nur XML). Die Datei darf noch nicht existieren. |
| `-keep-dates` | Behält Datum und Uhrzeit in der Kopie. Ohne den Schalter wird jedes Datum derselbe Tag. |
| `-lang` | Sprache der Übersicht am Bildschirm: `en` oder `de`. |
| `-max-xml-gb` | Größte erlaubte Größe der Objektdatei im Export (Vorgabe 64 GiB). |
| `-catalog` | Gibt den Katalog der bekannten Makros als JSON aus. |

Das Programm ist eine einzelne Datei ohne Abhängigkeiten. Es liest den Export stückweise; der Speicherbedarf hängt vom größten einzelnen Objekt ab, nicht von der Größe des Exports.

## Der Bericht

- **Objekte:** jede Klasse mit Anzahl und ihren Eigenschaften (Name, Art der Werte). Werte zeigt der Bericht nur bei Aufzählungen, Medientypen und Schlüsseln von Plugins.
- **Inhalte:** Seiten, Beiträge, Kommentare und Anhänge nach Zustand, getrennt nach aktuell und alten Versionen.
- **Makros:** Name, Anzahl (in aktuellen Inhalten und insgesamt), Art des Körpers, Parameter mit der Art ihrer Werte, umgebende Makros. Jedes Makro ist gegen den Katalog geprüft: `builtin` oder `app` (dokumentiert), `observed` (in öffentlichen Beispielen gesehen, noch nicht recherchiert) oder `unknown`.
- **Anhänge:** Objekte, Dateien, Zuordnung, Dateiendungen und Medientypen.
- **Befunde:** was eine Entwicklerin oder ein Entwickler ansehen muss, zum Beispiel Makros außerhalb des Katalogs oder Inhalte in der alten Wiki-Syntax.

Namen von Makros, Parametern, Klassen und Eigenschaften gehören zur Struktur und stehen im Bericht, aber nur, wenn sie wie ein Bezeichner aussehen. Alles andere wird gezählt und nicht genannt.

## Die anonymisierte Kopie

Die Regel lautet: Erhalten bleibt nur, was eine Regel ausdrücklich als Struktur kennt. Alles Unbekannte wird ersetzt.

| Was | Was daraus wird |
|---|---|
| Texte in Inhalten, Kommentare zu Versionen, Beschreibungen, unbekannte Eigenschaften | Fülltext gleicher Länge |
| Titel, Schlüssel von Bereichen, Benutzer, Gruppen, E-Mail-Adressen, Schlagwörter, Dateinamen | Pseudonyme; derselbe Wert ergibt in einer Kopie überall dasselbe Pseudonym, damit Verweise weiter aufgehen. Dateiendungen bleiben. |
| Dateien der Anhänge und alle übrigen Dateien | leer |
| Datum und Uhrzeit | derselbe Tag, außer mit `-keep-dates` |
| Adressen in Links | `https://example.com/x` |
| Werte von Makro-Parametern | Fülltext; nur `true`, `false` und kurze Zahlen bleiben |
| Markup, Namen von Makros und Parametern, Nummern, Zustände, Medientypen, Schlüssel von Plugins | bleiben |

Die Pseudonyme entstehen mit einem zufälligen Schlüssel, den es nur während des Laufs gibt. Niemand kann daraus das Original berechnen oder zwei Kopien vergleichen.

**Prüfung am Ende:** Das Programm liest die fertige Kopie noch einmal, ohne die Regeln zu benutzen, und sucht darin jeden Wert, den es ersetzt hat. Findet es einen, löscht es die Kopie und meldet einen Fehler.

**Bitte vor der Weitergabe ansehen:** Das Programm listet die Namen, die in der Kopie lesbar bleiben (Makros, Parameter, Schlüssel von Plugins). Selbst gebaute Makros können interne Bezeichnungen im Namen tragen.

## Sicherheit

Ein Export ist eine fremde Eingabe. Das Programm entpackt nichts auf die Platte, löst keine XML-Entitäten auf, begrenzt die Größe der Objektdatei, eines Objekts, die Schachtelung und die Zahl der Dateien und überschreibt nie eine vorhandene Datei. Bericht und Kopie werden mit den Rechten `0600` angelegt. Kaputtes Markup führt nicht zu einem Abbruch: Was kein Tag ist, ist Text und wird ersetzt.

## Der Katalog der Makros

[`tools/importhelper/confluence/catalog/macros.json`](../../../tools/importhelper/confluence/catalog/macros.json) nennt die Makros, die es im Quellsystem gibt, auch wenn ein Export sie nicht nutzt: Name im Speicherformat, Titel, Art des Körpers, Parameter, Kurzbeschreibung und Quelle. Die Quellen stehen in der Datei.

- `builtin`: mit dem Produkt geliefert. Parameter aus der Dokumentation des Herstellers stehen unter `params`, weitere aus öffentlichen Beispiel-Exporten unter `params_seen`.
- `observed`: in öffentlichen Beispiel-Exporten gesehen oder vom quelloffenen Importer von XWiki behandelt. Hersteller und Funktion sind noch nicht recherchiert.
- `unresolved`: dokumentierte Makros, deren Name im Speicherformat noch nicht belegt ist.

Dokumentierte Makros von Apps (`app`) fehlen noch.

## Was über das Format bekannt ist

**XML:** eine Zip-Datei mit `entities.xml` (alle Objekte), `exportDescriptor.properties` und dem Ordner `attachments`. Eine Site-Sicherung enthält keine Dateien der Anhänge.

**Tabellen:** eine Zip-Datei mit einer CSV-Datei je Datenbank-Tabelle (`content`, `bodycontent`, `spaces` …), im Bereichs-Export oben, in der Site-Sicherung im Ordner `data`. Die Dateien heißen `.csv.gz`, sind aber nicht immer komprimiert; das Programm erkennt es am Inhalt. Die Inhaltskörper stehen im selben Speicherformat wie in XML.

**Dateien der Anhänge:** `attachments/<Seite>/<Anhang>/<Version>`. `<Seite>` ist die neueste Version der Seite, `<Anhang>` in XML die neueste Version des Anhangs, in Tabellen die Version selbst. Neuere Exporte nennen den Pfad in der Eigenschaft `FILESTORE_ID` des Anhangs.

Innerhalb eines Inhaltskörpers in XML steht `]] >` für das Ende eines CDATA-Abschnitts.

Quellen:

- Dokumentation des Formats beim Projekt XWiki: <https://www.xwiki.org/xwiki/bin/view/documentation/extensions/admin/confluence/xml-format/>
- Quelloffener Importer von XWiki mit Beispiel-Exporten: <https://github.com/xwiki-contrib/confluence>
- Speicherformat der Makros (Hersteller): <https://confluence.atlassian.com/spaces/CONF54/pages/428803596/Confluence+Storage+Format+for+Macros>
- Liste der Makros von Data Center (Hersteller): <https://confluence.atlassian.com/doc/macros-139387.html>
- Ende der Unterstützung des XML-Exports der Cloud-Variante am 1. Dezember 2026 (Hersteller): <https://support.atlassian.com/confluence/kb/xml-export-end-of-life-confluence-cloud/>

## Wo was liegt

- [`tools/importhelper/main.go`](../../../tools/importhelper/main.go): Schalter und Ablauf.
- [`tools/importhelper/xmlscan/xmlscan.go`](../../../tools/importhelper/xmlscan/xmlscan.go): zerlegt XML in Stücke, ohne es zu deuten.
- [`tools/importhelper/confluence/export.go`](../../../tools/importhelper/confluence/export.go): öffnet den Export, Grenzwerte, liest Objekte nacheinander.
- [`tools/importhelper/confluence/tables.go`](../../../tools/importhelper/confluence/tables.go): liest die Tabellen des CSV-Formats.
- [`tools/importhelper/confluence/storage.go`](../../../tools/importhelper/confluence/storage.go): liest Inhaltskörper im Speicherformat (Makros, Parameter, Elemente).
- [`tools/importhelper/confluence/analyze.go`](../../../tools/importhelper/confluence/analyze.go): baut den Bericht.
- [`tools/importhelper/confluence/values.go`](../../../tools/importhelper/confluence/values.go): Arten von Werten, Pseudonyme, Fülltext.
- [`tools/importhelper/confluence/anonymize.go`](../../../tools/importhelper/confluence/anonymize.go): Regeln je Eigenschaft, schreibt die Kopie, Prüfung am Ende.
- [`tools/importhelper/confluence/catalog.go`](../../../tools/importhelper/confluence/catalog.go): lädt den Katalog.
- [`tools/importhelper/report/report.go`](../../../tools/importhelper/report/report.go): Aufbau des Berichts und Textausgabe.
