# Import-Helper: Exporte anderer Systeme vorbereiten

Der Import-Helper ist ein eigenständiges Programm. Es läuft auf einem Rechner ohne Wiki, ohne Datenbank und ohne Netzwerk, liest den Export eines anderen Systems und bereitet dessen Import vor. Der Code liegt in [`tools/importhelper/`](../../../tools/importhelper/).

## Stand

Diese Version liest Exporte von WordPress (siehe [WordPress](#wordpress)) und von Confluence in zwei Formaten:

- **XML** (Bereichs-Export und Site-Sicherung von Server und Data Center; auch die Cloud-Variante schreibt dieses Format noch): Bericht, anonymisierte Kopie und Import-Datei.
- **Tabellen (CSV)** der Cloud-Variante (Bereichs-Export und Site-Sicherung): Bericht, anonymisierte Kopie und Import-Datei.

Sie kann drei Dinge:

1. **Bericht:** Was enthält der Export? Objekte oder Tabellen, Makros mit ihren Parametern, Elemente des Speicherformats, Anhänge, Befunde. Der Bericht enthält nie Inhalte.
2. **Anonymisierte Kopie:** derselbe Export mit gleicher Struktur, aber ohne Inhalte, Personen und Dateien. Mit ihr lässt sich der Importer entwickeln, ohne dass das Original das Haus verlässt.
3. **Import-Datei:** der Export umgewandelt in das Format, das das Wiki importiert, mit allen Inhalten und Dateien. Format und Vorgabe für das Wiki: [import-file.md](import-file.md). Das Wiki selbst kann die Datei noch nicht importieren.

Der Bericht vergleicht die genutzten Makros und Elemente mit dem, was das Wiki abbildet (siehe unten). Der Bericht vergleicht auch die Arten von Rechten. Noch nicht gebaut sind weitere Systeme. Inhalte in der alten Wiki-Auszeichnung werden umgewandelt; die Import-Datei zählt sie, damit man solche Seiten mit der Quelle vergleicht.

Geprüft ist das Programm an selbst gebauten Exporten und an 95 öffentlichen Beispiel-Exporten des quelloffenen Importers von XWiki (verschiedene Versionen, beide Formate). Jede anonymisierte Kopie ergab denselben Bericht wie ihr Original. Diese Beispiele liegen nicht im Repository.

## Bauen und starten

```bash
CGO_ENABLED=0 go build -o ewiki-import-helper ./tools/importhelper
./ewiki-import-helper -in export.zip -report bericht.json -lang de
./ewiki-import-helper -in export.zip -anonymize kopie.zip
./ewiki-import-helper -in export.zip -build bereich.ewikiimport
./ewiki-import-helper -verify bereich.ewikiimport
```

| Schalter | Bedeutung |
|---|---|
| `-in` | Export-Datei (zip, bei WordPress auch die XML-Datei allein). Sie wird nur gelesen. |
| `-system` | Quellsystem: `confluence` (Vorgabe) oder `wordpress`. |
| `-report` | Schreibt den vollständigen Bericht als JSON. Die Datei darf noch nicht existieren. |
| `-anonymize` | Schreibt die anonymisierte Kopie (XML und Tabellen). Die Datei darf noch nicht existieren. |
| `-keep-dates` | Behält Datum und Uhrzeit in der Kopie. Ohne den Schalter wird jedes Datum derselbe Tag. |
| `-build` | Schreibt die Import-Datei (XML und Tabellen). Die Datei darf noch nicht existieren. Sie enthält alle Inhalte. Nach dem Schreiben wird sie vollständig geprüft. |
| `-allow-gaps` | Schreibt die Import-Datei auch, wenn das Wiki nicht alles abbildet. Was fehlt, steht markiert in der Datei (`import-missing`) und gezählt im Manifest. Ohne den Schalter bricht `-build` dann ab. |
| `-verify` | Prüft eine Import-Datei vollständig und endet. |
| `-lang` | Sprache der Übersicht am Bildschirm: `en` oder `de`. |
| `-max-xml-gb` | Größte erlaubte Größe der Objektdatei im Export (Vorgabe 64 GiB). |
| `-catalog` | Gibt den Katalog der bekannten Makros als JSON aus. |
| `-site-mapping` | Zuordnung für die Makros der eigenen Site (siehe [Makros der eigenen Site](#makros-der-eigenen-site)). |
| `-plugin-tables` | Ordner mit Tabellen von Plugins, die aus der Datenbank der Quelle als CSV exportiert wurden (je Tabelle eine Datei `AO_….csv`, Spaltennamen in der ersten Zeile). Für Daten, die ein Export eines Bereichs nicht enthält, siehe [Daten, die Apps außerhalb der Seite führen](#daten-die-apps-außerhalb-der-seite-führen). |
| `-sql-dump` | Auszug der Datenbank der Quelle als SQL-Text (PostgreSQL, MySQL oder MariaDB, SQL Server, Oracle). Für Daten, die ein Export eines Bereichs nicht enthält. Gelesen werden nur die Tabellen, die das Programm nennt; nichts wird ausgeführt. Siehe „Auszug der Datenbank“. |
| `-sql-tables` | Schreibt die Namen der Tabellen von `-sql-dump` mit ihren Spalten und Zeilenzahlen als JSON in diese Datei und endet. Die Datei enthält keinen Wert des Auszugs und darf weitergegeben werden. |
| `-values` | Listet für ein Makro die Werte seiner Parameter in den aktuellen Seiten, mit Anzahl, und endet. Das sind Inhalte des Exports: Die Liste erscheint nur am Bildschirm und steht in keinem Bericht. |

Das Programm ist eine einzelne Datei ohne Abhängigkeiten. Es liest den Export stückweise; der Speicherbedarf hängt vom größten einzelnen Objekt ab, nicht von der Größe des Exports.

## Der Bericht

- **Objekte:** jede Klasse mit Anzahl und ihren Eigenschaften (Name, Art der Werte). Werte zeigt der Bericht nur bei Aufzählungen, Medientypen und Schlüsseln von Plugins.
- **Inhalte:** Seiten, Beiträge, Kommentare und Anhänge nach Zustand, getrennt nach aktuell und alten Versionen.
- **Makros:** Name, Anzahl (in aktuellen Inhalten und insgesamt), Art des Körpers, Parameter mit der Art ihrer Werte, umgebende Makros. Bei Makros mit einer Abfrage (Parameter `cql`) steht unter `queries`, wie die Abfragen gebaut sind: Felder, Operatoren und Funktionen, mit `x` an der Stelle jedes Werts (`label = x and space = currentspace()`), je Bauform mit Anzahl. Nur Zeitspannen (`now("-4w")`) und die Art des Inhalts (`type = "page"`) bleiben stehen. Ein Feld, das das Programm nicht kennt, heißt darin `field`. Jedes Makro ist gegen den Katalog geprüft: `builtin` oder `app` (dokumentiert), `observed` (in öffentlichen Beispielen gesehen, noch nicht recherchiert) oder `unknown`.
- **Aufbau und Rechte:** Bereiche, Seiten und wie viele davon Unterseiten haben (sie werden Kategorien), Tiefe des Seitenbaums, Versionen, Kommentare und Antworten, Schlagwörter, Benutzer, Gruppen, Vorlagen, Einschränkungen an Seiten; dazu jede Art von Recht mit Anzahl und den Rechten des Wikis, die sie abbilden.
- **Anhänge:** Objekte, Dateien, Zuordnung, Dateiendungen und Medientypen.
- **Befunde:** was eine Entwicklerin oder ein Entwickler ansehen muss, zum Beispiel Makros außerhalb des Katalogs oder Inhalte in der alten Wiki-Syntax.

Namen von Makros, Parametern, Klassen und Eigenschaften gehören zur Struktur und stehen im Bericht, aber nur, wenn sie wie ein Bezeichner aussehen. Alles andere wird gezählt und nicht genannt.

## Was das Wiki schon abbildet

Der Bericht vergleicht jedes genutzte Makro mit dem Wiki. Dazu trägt das Programm zwei Dateien in sich:

- **Fähigkeitsliste** [`tools/importhelper/capabilities/wiki.json`](../../../tools/importhelper/capabilities/wiki.json): jedes Makro des Wikis mit seinen Parametern, jeder Elementtyp, die Rechte, die das Wiki vergeben kann, und die HTML-Elemente und Attribute, die das Wiki im Text einer Seite behält. Das HTML ist gemessen, nicht erklärt: Der Test schickt jedes Paar aus Element und Attribut durch die Bereinigung des Wikis und hält fest, was übrig bleibt. Der Test `TestImportCapabilities` in [`internal/server/import_capabilities_test.go`](../../../internal/server/import_capabilities_test.go) schreibt sie aus einem laufenden Wiki und schlägt in der CI fehl, sobald Wiki und Datei auseinanderlaufen. Neu schreiben: `EWIKI_UPDATE_CAPABILITIES=1 EWIKI_TEST_DATABASE_URL=… go test ./internal/server -run TestImportCapabilities`.
- **Zuordnung** [`tools/importhelper/confluence/mapping.json`](../../../tools/importhelper/confluence/mapping.json): für jedes Makro des Quellsystems, welches Makro des Wikis es zeigt, welcher Parameter wohin gehört und was fehlt. Hier hält die Entwicklung ihre Entscheidungen fest. Ein Test prüft, dass jedes Ziel und jeder Ziel-Parameter in der Fähigkeitsliste steht.
- **Zuordnung der Elemente** [`tools/importhelper/confluence/elements.json`](../../../tools/importhelper/confluence/elements.json): dasselbe für die Elemente des Speicherformats, die kein HTML sind (Links, Bilder, Aufgaben, Layouts, Emoticons, Variablen von Vorlagen). HTML-Elemente brauchen keinen Eintrag; für sie gilt die Messung in der Fähigkeitsliste.
- **Zuordnung der Rechte** [`tools/importhelper/confluence/permissions.json`](../../../tools/importhelper/confluence/permissions.json): für jedes Recht auf Bereichen, jedes globale Recht und jede Einschränkung an Seiten die Rechte des Wikis. Die Fähigkeitsliste nennt dafür die Rechte, die das Wiki vergeben kann.

Die Zustände einer Zuordnung:

| Zustand | Bedeutung |
|---|---|
| `mapped` | Ein Makro des Wikis zeigt es, jeder Parameter hat einen Platz. |
| `partial` | Ein Makro des Wikis zeigt es, Parameter oder Werte fehlen. |
| `design` | Braucht eine Entscheidung oder den Entwurf der Umwandlung. |
| `missing` | Nichts im Wiki zeigt es. Auch jedes Makro ohne Eintrag. |

Der Bericht nennt je Makro den Zustand, das Ziel und die genutzten Parameter ohne Platz im Wiki. Ein genutzter Parameter ohne Platz macht aus `mapped` ein `partial`. Für jedes Element in den Inhaltskörpern nennt der Bericht Anzahl, Attribute (nur Namen) und seinen Platz im Wiki; bei HTML auch die genutzten Attribute, die das Wiki entfernt (zum Beispiel `style`). Die Bereitschaft ist `blocked`, solange ein genutztes Makro, Element oder Recht nicht vollständig abgebildet ist, sonst `content-covered`. Die Umwandlung folgt der Zuordnung (`-build`); mit `-allow-gaps` schreibt sie die Import-Datei auch bei `blocked` und markiert darin, was fehlt.

Ein Makro wird nicht immer zu einem Block des Wikis. Das Feld `as` der Zuordnung nennt dann die Art der Umwandlung:

| `as` | Umwandlung |
|---|---|
| (leer) | Das Makro wird der Block `target`. Parameter ohne Platz reisen im Parameter `_import` des Blocks mit. |
| `unwrap` | Nur der Inhalt bleibt; das Makro hat im Wiki keine Wirkung. |
| `hidden` | Bleibt in der Seite, wird nicht gezeigt (in der Quelle sieht der Leser es auch nicht). |
| `restricted` | Das Makro schränkt ein, wer den Inhalt sieht. Bis das Wiki das kann, sehen ihn nur Bearbeitende. So sieht niemand mehr als in der Quelle. |
| `part` | Teil des umgebenden Makros (Reiter, Schritt); wird dort umgewandelt. |
| `element` | Ein HTML-Element um den Inhalt (`element`). |
| `text` | Ein fester Text (`text`), zum Beispiel ein Zeichen. |
| `code` | Der reine Textinhalt als Code-Block. |
| `language` | Der Inhalt der Seite in einer Sprache. Auf oberster Ebene der Seite wird daraus je Sprache eine Übersetzung. |
| `diagram` | Ein Diagramm, das als Datei an der Seite hängt. Gezeigt wird sein Bild; die Datei bleibt angehängt. |
| `markdown` | Markdown im Textinhalt; wird wie der Rest der Seite umgewandelt. |
| `pages` | Der Inhalt ist eine Liste von Links auf Seiten. Jede Seite wird ein Teil des Ziels (zum Beispiel ein Reiter), der wie die Seite heißt und sie zeigt (Block `include`). |

Weitere Felder: `parts` (welche Makros im Inhalt die Teile sind, welcher Parameter ihr Titel ist und, mit `link`, welcher Parameter den Link nennt, zu dem der ganze Teil führt; der Teil endet dann mit diesem Link), `derived` (Parameter des Ziels, dessen Wert aus dem Wert eines Parameters der Quelle folgt), `body_to` (Parameter des Ziels, der den Textinhalt bekommt), `values` (Übersetzung von Werten eines Parameters), `preview` (Parameter, die die Datei eines Diagramms nennen).

Drei Regeln gelten für jedes Makro:

- Ein Parameter ohne Wert geht nicht als Verlust in die Zählung ein.
- Ein Makro mit Teilen, in dem kein Teil steht, hat seinen Inhalt selbst erzeugt (zum Beispiel Karten aus Seiten mit einem Stichwort). Es bleibt als markierter Block mit allen Einstellungen erhalten, statt als leerer Block zu erscheinen.
- **Sicherheit:** Ein Makro, das keine Zuordnung kennt, hat Inhalt, und sein Name sagt, dass es einschränkt, wer den Inhalt sieht (zum Beispiel `only`, `hide`, `restrict`, `private`, `internal`, `admin`). Dann sehen den Inhalt nur Bearbeitende (`restricted`), bis ein Mensch entschieden hat. Die Liste der Verluste zählt diese Fälle.

Wer ein Makro im Wiki baut oder ändert: Fähigkeitsliste neu schreiben, den Eintrag in der Zuordnung anpassen, beides committen.

## Die anonymisierte Kopie

Die Regel lautet: Erhalten bleibt nur, was eine Regel ausdrücklich als Struktur kennt. Alles Unbekannte wird ersetzt.

| Was | Was daraus wird |
|---|---|
| Texte in Inhalten, Kommentare zu Versionen, Beschreibungen, unbekannte Eigenschaften | Fülltext gleicher Länge |
| Titel, Schlüssel von Bereichen, Benutzer, Gruppen, E-Mail-Adressen, Schlagwörter, Dateinamen | Pseudonyme; derselbe Wert ergibt in einer Kopie überall dasselbe Pseudonym, damit Verweise weiter aufgehen. Dateiendungen bleiben. |
| Dateien der Anhänge und alle übrigen Dateien | leer |
| Tabellen von Plugins | Aufbau bleibt, Werte werden wie die Zellen von Tabellen ersetzt |
| Datum und Uhrzeit | derselbe Tag, außer mit `-keep-dates` |
| Adressen in Links | `https://example.com/x` |
| Werte von Makro-Parametern | Fülltext; nur `true`, `false` und kurze Zahlen bleiben, dazu die Wörter einer festen Auswahl bei `sort` (`title`, `creation`, `modified`) und `operator` (`AND`, `OR`) |
| Abfragen von Listen (Parameter `cql`) | die Bauform bleibt: Felder, Operatoren und Funktionen. Schlagwörter, Bereiche und Titel bekommen dieselben Ersatzwerte wie überall in der Kopie, Nummern von Seiten bleiben; jeder andere Wert wird `x`. Die Listen der Kopie fragen damit dasselbe wie die des Exports. |
| Markup, Namen von Makros und Parametern, Nummern, Zustände, Medientypen, Schlüssel von Plugins | bleiben |

In Exporten aus Tabellen entscheidet der Name der Spalte. Kennungen, Zustände und Schlüssel von Plugins bleiben. Jede andere Zelle wird ersetzt und behält dabei ihre Form: Eine Zahl wird eine andere Zahl mit gleich vielen Stellen, ein Datum derselbe Tag, Text wird Fülltext. Eine Person bekommt in allen Tabellen dasselbe Pseudonym, auch wenn eine Tabelle sie mit ihrem Schlüssel und eine andere mit ihrer Konto-Kennung nennt. Tabellen von Plugins werden genauso behandelt.

Die Pseudonyme entstehen mit einem zufälligen Schlüssel, den es nur während des Laufs gibt. Niemand kann daraus das Original berechnen oder zwei Kopien vergleichen.

**Prüfung am Ende:** Das Programm liest die fertige Kopie noch einmal, ohne die Regeln zu benutzen, und sucht darin jeden Wert, den es ersetzt hat. Findet es einen, löscht es die Kopie und meldet einen Fehler.

**Bitte vor der Weitergabe ansehen:** Das Programm listet die Namen, die in der Kopie lesbar bleiben (Makros, Parameter, Schlüssel von Plugins). Selbst gebaute Makros können interne Bezeichnungen im Namen tragen.

## WordPress

Mit `-system wordpress` liest das Programm den Export einer WordPress-Site (Format WXR, eine XML-Datei). Der Export nennt die Dateien der Mediathek nur mit ihrer Adresse. Damit die Dateien mitkommen, packen Sie die XML-Datei und den Ordner `uploads` der Site (`wp-content/uploads`) zusammen in eine Zip-Datei. Das Programm ruft nie etwas aus einem Netzwerk ab.

```bash
./ewiki-import-helper -system wordpress -in site.zip -report bericht.json -build site.ewikiimport -allow-gaps
```

Für WordPress gibt es Bericht, Import-Datei und anonymisierte Kopie (`-anonymize`). Die Kopie behält den Aufbau: Einträge mit Art und Zustand, den Baum der Seiten, Blöcke und Shortcodes mit den Namen ihrer Einstellungen, die Verweise zwischen Beiträgen und die Namen der Dateien (leer). Text wird Fülltext (jeder Buchstabe ein x), Namen und Adressen werden Pseudonyme, die für denselben Ausgangswert gleich sind. Ein Passwort wird zu `x`. Am Ende liest das Programm die Kopie noch einmal: Kein Wort eines ersetzten Werts darf darin stehen, außer es ist auch ein Name der Struktur. Die Namen von Blöcken, Shortcodes, Einstellungen und Arten bleiben lesbar; das Programm listet sie auf, damit Sie sie vor der Weitergabe ansehen.

| Aus dem Export | In der Import-Datei |
|---|---|
| Site | eine Kategorie |
| Seite | Element; eine Seite mit Unterseiten wird eine Kategorie mit der Seite als Startseite |
| Beiträge | Kategorie „Blog“ mit einem Blog-Element; jeder Beitrag ein Element darin |
| Kategorien und Schlagwörter eines Beitrags | Schlagwörter (Frage `wp_categories`) |
| Datei der Mediathek | Datei an dem Beitrag, zu dem sie gehört, sonst an einem Element „Media“ (Entwurf), das alle übrigen Dateien auflistet |
| Kommentar | Kommentar; von Besuchern nur der Name, keine E-Mail-Adresse, keine Website, keine Netzwerkadresse. Nicht freigegebene Kommentare und Pingbacks bleiben weg (gezählt). |
| Eintrag eines Menüs | Link der Navigation (`shortcut`); Name des Menüs und Verschachtelung gehen verloren (gezählt) |
| alte Adresse eines Beitrags | Weiterleitung (`redirect`; der Pfad steht in `source` als `path`) |
| Beitragsbild, „oben halten“ | Eigenschaften `featured_image`, `sticky` |
| Block, den mehrere Beiträge teilen | sein Inhalt wird in jeden Beitrag kopiert, der ihn nutzt (gezählt) |
| Arten von Einträgen von Plugins | siehe [Plugins](#plugins) |
| Arten von Einträgen, die das Programm nicht kennt (Theme, eigener Code) | übersprungen, mit Art und Kennung |

Der Export enthält nur den aktuellen Inhalt, keine älteren Versionen.

**Sicherheit:** Ein Beitrag hinter einem Passwort oder ein privater Beitrag kommt als Entwurf an, nie öffentlich; das Passwort steht nie in der Import-Datei (Frage `protected`). Skripte, Formularfelder und eingebettete Seiten werden nie übernommen: Ein eingebetteter Rahmen, ein Video oder eine Einbettung bleibt als Link in einem markierten Block. Von Hand geschriebenes HTML (Block „Eigenes HTML“) steht getrennt in `import-raw-html`.

**Inhalte:** Der Block-Editor markiert jeden Block mit einem Kommentar; der klassische Editor schreibt HTML mit Zeilenumbrüchen statt Absätzen und Shortcodes in eckigen Klammern. Beides wird in das HTML des Wikis umgewandelt. Die Zuordnung der Blöcke und Shortcodes steht in [`tools/importhelper/wordpress/mapping.json`](../../../tools/importhelper/wordpress/mapping.json) mit den Wegen `html` (das HTML des Blocks), `grid` (Spalten), `button`, `macro` (ein Baustein des Wikis baut dieselbe Liste), `raw`, `embed`, `drop` und `missing`. Ein Block, der nicht in der Liste steht (von einem Plugin), bleibt mit seinen Einstellungen und seinem Inhalt in einem markierten Block. Welche Namen Shortcodes sind, weiß nur die Site. Als Shortcode gilt deshalb, was WordPress selbst mitbringt, was Einstellungen trägt (`name="wert"`) oder ein schließendes Gegenstück hat; alles andere in eckigen Klammern bleibt Text.

Der Bericht nennt je Block und Shortcode die Zahl der Verwendungen und die Namen der Einstellungen, dazu die Namen der Einstellungen an Beiträgen (`postmeta`). An ihnen sieht man, welche Plugins Daten hinterlassen haben. Geprüft an den öffentlichen Testdaten für Themes (zwei Exporte, 258 Einträge): Die Bereinigung des Wikis ändert keinen der 169 umgewandelten Inhalte.

### Plugins

Eine WordPress-Site bekommt die meisten Funktionen von Plugins. Der Export listet sie nicht auf, aber jedes hinterlässt Spuren: Blöcke mit seinem Präfix, Shortcodes, Arten von Einträgen, Einstellungen an Einträgen (`postmeta`) und Taxonomien. Der Katalog [`tools/importhelper/wordpress/plugins.json`](../../../tools/importhelper/wordpress/plugins.json) nennt diese Spuren für die verbreiteten Plugins (236 Einträge in den Gruppen SEO, Formulare, Page-Builder, Block-Sammlungen, Shop, Termine, Sprachen, Tabellen, Galerien, Slider, Zugriff, Kurse, Forum, Wissensdatenbank, Felder, Weiterleitungen, Medien, Einwilligung und weitere). Je Plugin steht dort, was von seinen Daten im Export liegt (`export`), wie weit das Wiki es abbildet (`state`: `mapped`, `partial`, `design`, `missing`, oder `nothing`, wenn nichts ins Wiki gehört) und was dem Wiki fehlt (`wiki`).

Der Bericht hat dafür den Abschnitt „Plugins“: jedes erkannte Plugin mit der Zahl seiner Spuren je Art. Verglichen werden nur Namen; vom Inhalt wird dafür nichts gelesen. Die Namen der Spuren stammen aus der öffentlichen Dokumentation und dem öffentlichen Quelltext der Plugins. Bestätigt ist ein Eintrag erst durch einen Export, der ihn zeigt.

Was das Programm aus den Spuren macht:

| Spur | In der Import-Datei |
|---|---|
| Shortcodes von Page-Buildern, die ihr Layout in den Inhalt schreiben (drei Builder und eine Shortcode-Sammlung, 119 Shortcodes) | Zeilen mit Spalten werden der Baustein `grid`; Text, Überschriften, Bilder, Schaltflächen, Galerien bleiben Inhalt; Tabs, Akkordeons, aufklappbare Texte, Hinweis-Boxen, Handlungsaufrufe, Zähler, Kundenstimmen, Kopfbereiche und Trennlinien werden die passenden Bausteine. Breiten, Farben und Animationen gehen verloren (gezählt). |
| Arten von Einträgen, die Seiten für Leser sind (Termine, Wissensdatenbank, Portfolio, FAQ und ähnliche) | je Art eine Kategorie `c-type-ART`, jeder Eintrag ein Element darin |
| Arten, die nicht für alle gedacht sind oder eine Funktion brauchen, die dem Wiki fehlt (Lektionen von Kursen, Produkte eines Shops, Downloads mit Zugriffsregeln, Tabellen) | wie oben, aber immer als Entwurf |
| Formulare der zwei Formular-Plugins, deren Formulare im Export liegen | je Formular ein Formular-Element (`content.forms`) in der Kategorie `c-forms`; an der Stelle in der Seite ein markierter Block mit Link. Nur eine einzelne, ausgeschriebene E-Mail-Adresse wird ein E-Mail-Ziel, und der Import fragt, bevor ein Formular etwas sendet (Frage `form_mail`). Ein Formular, das keine veröffentlichte Seite zeigt, kommt als Entwurf an. Schutz gegen Missbrauch (Rechenaufgabe, Captcha) entfällt: Das Wiki schützt seine Formulare selbst. |
| alle anderen Arten eines Plugins (Formulare anderer Plugins, Bestellungen, gesendete Nachrichten, Protokolle, Code-Schnipsel) | übersprungen, mit dem Namen des Plugins als Grund |
| Titel und Beschreibung für Suchmaschinen, „nicht auflisten“ (fünf SEO-Plugins) | Eigenschaften `seo_title`, `seo_description`, `noindex`; aus Vorlagen des Plugins gebaute Texte bleiben weg (gezählt) |
| Beginn, Ende und Adresse eines Termins | Eigenschaften `event_start`, `event_end` (UTC), `event_all_day`, `event_url` an der Seite des Termins |
| Termine zweier Termin-Plugins, deren Zeiten im Export stehen ([`events.go`](../../../tools/importhelper/wordpress/events.go)) | zusätzlich zur Seite ein Termin (`event`) in einem Kalender: ein Behälter (`calendar`) in der Kategorie der Art, darin ein Kalender je Termin-Kategorie. Beginn, Ende, ganztägig, Zeitzone, Ort (Veranstaltungsort mit Adresse), Veranstalter und Kosten (in der Beschreibung), Adresse des Termins. Die Beschreibung beginnt mit einem Link auf die Seite (`/.ewiki-import/ref/e-…`), dort steht der Text. Eine Serie nur, wenn ihre Regel ganz verstanden wird (täglich, wöchentlich mit Tagen, monatlich nach Datum oder Wochentag, jährlich; ausgelassene einzelne Tage); sonst kommt der erste Termin, und der Fall wird gezählt, nie vereinfacht. Ältere Versionen speichern jeden Termin einer Serie als eigenen Eintrag: dann kommt jeder einzeln, ohne Regel. Nicht öffentliche Termine bleiben Entwürfe als Seite. Gespeicherte Listen der alten Site liest [`php.go`](../../../tools/importhelper/wordpress/php.go): nur Text, Zahlen und Listen, nie Objekte, mit Grenzen, und nichts wird ausgeführt. Bestätigt am Code und an der Dokumentation der Plugins, noch nicht an einem echten Export. |
| Datum, an dem ein Plugin den Beitrag zurückgezogen hätte | Eigenschaft `expires_at` (gezählt; das Wiki handelt nicht von selbst danach) |
| Shortcodes häufig genutzter Plugins und Themes (rund 300 Namen: aufklappbare Texte, Akkordeons, Tabs, Spalten, Boxen, Formeln, Seitenlisten, eingebettete Seiten und Videos, PDF-Anzeige, Karten, Buchungen, Kalender, Suche, Code-Schnipsel und andere) | Was einen Baustein im Wiki hat, wird dieser Baustein (`expand`, `accordion`, `tabs`, `panel`, `divider`, `math`, `children`, `pagetree`); Spalten ohne Behälter, die aufeinander folgen, werden eine Zeile des Bausteins `grid` (eine Spalte, deren Name auf `_last` endet, schließt die Zeile); was etwas lädt oder ausführt, bleibt ein markierter Block (eine Adresse außerhalb als Link, nie eingebettet). Der Platz eines Code-Schnipsels und eines Kalenders, der einer Adresse folgt, ist nur für Bearbeitende sichtbar (`restricted`): die Einstellungen können ein Geheimnis nennen. Ein Wort in eckigen Klammern ohne Einstellungen und ohne Ende bleibt Text. |
| Sprache eines Beitrags und Gruppe seiner Übersetzungen | `lang` an der Version, Eigenschaft `translation_group` |
| Seite, die nur auf eine andere Adresse führt | Eigenschaft `links_to` |
| Werte eigener Felder (erkannt am Paar aus Wert und Schlüssel der Definition, `field_…`) | versteckte Eigenschaften in der Gruppe `custom fields`; Text, Zahl, Datum, Ja/Nein, formatierter Text, Datei und Verweis auf einen Beitrag. Listen, Personen und sehr lange Werte bleiben weg (gezählt), ein Feld der Art Passwort immer. Der Import fragt, bevor Leser die Werte sehen (Frage `custom_fields`): Auf der alten Site zeigte sie nur das Theme, und sie können Notizen für die Redaktion enthalten. |
| Tabelle eines Tabellen-Plugins | Entwurf mit der Tabelle als HTML |
| Inhaltsverzeichnis, von Hand gesetzt | Baustein `toc` |
| Code mit Farben | Code-Block |

Blöcke von Block-Sammlungen (249 Blöcke aus 13 Sammlungen in der Zuordnung): Zeilen mit Spalten werden der Baustein `grid`, auch wenn die Sammlung mehrere Elemente um die Spalten legt. Überschriften, Text, Listen, Boxen, Bilder und Galerien bleiben Inhalt; Schaltflächen, Trennlinien, Inhaltsverzeichnisse und Listen von Beiträgen werden Bausteine. Der Titel eines Akkordeon-Teils steht in der Quelle in einer Schaltfläche und wird eine Überschrift. Ein Raster in einem Teil eines Rasters hat keinen Platz: Dann steht die äußere Zeile Spalte für Spalte untereinander, die innere bleibt ein Raster. Formular-Blöcke bleiben markierte Blöcke, die nur Bearbeitende sehen (Feld `editors_only` in der Zuordnung), weil ihre Einstellungen Empfänger nennen. Elemente, die nur andere Blöcke gruppieren und ohne ihre Klasse nichts aussagen, entfallen.

**Tabellen der Datenbank neben dem Export** ([`tables.go`](../../../tools/importhelper/wordpress/tables.go), Schalter `-plugin-tables ORDNER`): Der Export lässt aus, was Plugins in eigenen Tabellen und in den Optionen halten. Ein Ordner mit den Ergebnissen fester Abfragen (je Abfrage eine Datei `NAME.tsv`, Tabulator-getrennt, wie der Client der Datenbank sie schreibt, Spaltennamen in der ersten Zeile) füllt diese Lücken:

| Datei | Was das Programm daraus nimmt |
|---|---|
| `options` | nur drei Optionen: die Liste der aktiven Plugins (der Bericht nennt jedes, auch die, die der Katalog nicht kennt: Zustand `unknown`), die Zeitzone (mit ihr werden auch Termine zweier Termin-Plugins, die nur lokale Zeiten speichern, zu Terminen eines Kalenders; ohne sie bleiben sie Seiten), die Nummern der Tabellen des Tabellen-Plugins (eine Tabelle, die eine Seite per Nummer zeigt, wird in die Seite geschrieben). Keine andere Option wird gelesen. |
| `icl_translations` | Sprache jedes Beitrags (`lang` an der Version) und die Gruppe seiner Übersetzungen (Eigenschaft `translation_group`) |
| `ppc_exceptions`, `ppc_exception_items`, `pp_groups`, `posts_tree`, `term_taxonomy` | Regeln des Plugins für Rechte. Ein Beitrag, dem irgendwem das Lesen genommen ist, ein Beitrag in einer solchen Kategorie (auch in Unterkategorien, wenn die Regel das sagt), die Seiten unter einer solchen Seite und jeder Beitrag einer Art, von der Besucher nur eine Liste sehen, kommt als Entwurf an. Wer stattdessen lesen darf, wird nicht übernommen; die Rechte sind nach dem Import zu setzen. Regeln zum Bearbeiten und zusätzlich gegebene Rechte schränken keinen Leser ein und werden nur gezählt. Eine Regel, die sich nicht je Beitrag auflösen lässt, ist ein eigener Befund (`rules-not-worked-out`). |
| `redirection_items` | von Hand gepflegte Weiterleitungen: übernommen wird nur eine eingeschaltete Weiterleitung von einer Adresse der alten Site auf etwas, das ankommt (Zeile `redirect`). Muster, Ziele außerhalb, Weiterleitungen, die davon abhängen, wer fragt, und Fehlerseiten werden nicht übernommen und mit dem Grund gezählt. |
| `users`, `user_roles`, `pp_group_members`, `ppc_roles`, `tec_events`, `tec_occurrences` | gezählt, noch nicht genutzt |

Sicherheit: Gelesen werden nur diese Dateien und von jeder nur die genannten Spalten; nichts im Ordner wird ausgeführt. Passwörter, Schlüssel und Sitzungen werden nie gelesen. Die Regeln werden gelesen, um einen Beitrag nicht öffentlich werden zu lassen, nie um jemandem mehr zu geben als die alte Site. Die Ausgabe nennt die Dateien mit Zeilenzahl, nie einen Wert. Die Abfragen sind nach Code und Dokumentation der Plugins geschrieben und an keiner echten Datenbank bestätigt.

**Sicherheit bei Plugins:**

- Ein Beitrag, den ein Plugin nur bestimmten Personen zeigt (Einstellung am Beitrag, zum Beispiel Rollen oder Gruppen), kommt als Entwurf an. Die Regel selbst wird nicht übernommen.
- Inhalt in einem Shortcode, der ihn nur bestimmten Personen zeigt (Mitglieder, Rollen, Angemeldete), steht in einem markierten Block mit `restricted`: Nur Bearbeitende sehen ihn, bis ein Mensch entschieden hat.
- Mehrere Plugins für Mitgliedschaften speichern ihre Regeln in eigenen Tabellen oder in den Optionen. **Dann steht im Export nicht, welche Seiten geschützt waren.** Findet das Programm Spuren eines solchen Plugins, warnt der Bericht (`access-rules-not-in-export`), und die Import-Datei stellt die Frage `protected`. Hinterlässt das Plugin gar keine Spur im Export, kann das Programm es nicht erkennen: Bitte prüfen Sie vor dem Import die Liste der aktiven Plugins der Site.
- Ein Menü-Eintrag, den nur bestimmte Rollen sahen, wird kein Link für alle.
- Ein Beitrag mit einem Zustand, den ein Plugin hinzugefügt hat, kommt als Entwurf an.
- Code-Schnipsel, Skripte und von Hand geschriebenes HTML der alten Site werden nie ausgeführt oder gezeigt.

Der verbreitetste Page-Builder schreibt sein Layout nicht in den Inhalt, sondern als Baum (JSON) in eine Einstellung des Beitrags. Das Programm liest diesen Baum ([`elementor.go`](../../../tools/importhelper/wordpress/elementor.go)): Abschnitte mit Spalten und Container mit Zeilen-Richtung werden der Baustein `grid`; Überschrift, Text, Bild, Schaltfläche, Listen, Tabs, Akkordeon, Zähler, Fortschritt, Hinweis, Kundenstimme, Handlungsaufruf und Karte werden Inhalt oder Bausteine. Im Bericht stehen die Widgets als `elementor:NAME`. Das Formular-Widget wird ein Formular-Element in der Kategorie `c-forms`, mit denselben Regeln wie die Formulare der Formular-Plugins; die Seite verlinkt darauf. Ein Widget, das das Programm nicht kennt (Listen von Beiträgen, Vorlagen, Widgets von Zusatz-Plugins), bleibt ein markierter Block mit seinen Einstellungen, den nur Bearbeitende sehen. Bei einem Widget einer verbreiteten Sammlung von Inhalts-Widgets (erkannt am Anfang seines Namens, [`elementor_addons.go`](../../../tools/importhelper/wordpress/elementor_addons.go)) bleiben zusätzlich die Texte für Leser in der Seite: Einstellungen, deren Name auf einen Titel, eine Unterzeile oder einen Text hinweist, auch in Listen von Einträgen, in der Reihenfolge der Namen. Aus Sicherheitsgründen nie bei einem Widget, dessen Name ein Formular, eine Anmeldung, eine Liste von Beiträgen, einen Shop oder etwas für Mitglieder nennt, und nie eine Einstellung, deren Name eine Adresse, einen Empfänger oder ein Geheimnis nennt. Lässt sich der Baum nicht lesen, wird die Kopie im Inhaltsfeld übernommen.

**Einstellungen mit Geheimnissen reisen nie mit** (gilt für jedes Quellsystem, [`internal/importfile/secrets.go`](../../../internal/importfile/secrets.go)): Makros, Blöcke, Shortcodes und Widgets tragen ihre Einstellungen in der Seite, wo sie jeder sehen kann, der die Seite lesen darf. Eine Einstellung, deren Name auf einen Schlüssel, ein Passwort oder die Adresse eines Dienstes hinweist (zum Beispiel `api_key`, `token`, `webhook`), wird weggelassen und gezählt. Die Regel geht nach dem Namen der Einstellung, nicht nach ihrem Wert.

Andere Page-Builder, die ihr Layout außerhalb des Inhalts speichern, sind noch nicht gelesen: Übernommen wird die Kopie im Inhaltsfeld (Texte, Bilder, Links), das Layout nicht. Der Bericht meldet das (`builder-layout-not-read`).

## Makros der eigenen Site

Jede Confluence-Site hat eigene Makros (Benutzermakros, von ihren Administratoren geschrieben), die keine öffentliche Liste kennt. Ihre Namen sagen etwas über die Site aus. Sie gehören deshalb nicht in die eingebaute Zuordnung, sondern in eine eigene Datei, die außerhalb des Programms liegt:

```bash
./ewiki-import-helper -in export.zip -site-mapping site-mapping.json -report bericht.json
```

Die Datei hat die Form der eingebauten Zuordnung ([`tools/importhelper/confluence/mapping.json`](../../../tools/importhelper/confluence/mapping.json)): `{"macros": [ … ]}` mit `source`, `state`, `target`, `params` und den übrigen Feldern. Das Programm prüft sie beim Start gegen die Fähigkeitsliste des Wikis und bricht bei einem Fehler ab (unbekannter Baustein, unbekannte Einstellung, falsch geschriebenes Feld). Ein Eintrag für ein Makro, das die eingebaute Zuordnung kennt, ersetzt deren Eintrag. Im Bericht steht bei solchen Makros als Herkunft `site`, und die Version der Zuordnung endet auf `+site`.

Welche Makros der Site noch fehlen, zeigt der Bericht: Herkunft `unknown`, mit den Namen ihrer Parameter und der Art ihres Inhalts. Daraus lässt sich die Datei schreiben, ohne den Inhalt der Seiten zu kennen.

Manche Zuordnung braucht die Werte eines Parameters, zum Beispiel die Namen der Symbole oder die Texte eines Status. Der Bericht enthält sie nie. Wer den Export besitzt, listet sie selbst:

```bash
./ewiki-import-helper -in export.zip -values status-handy
```

Die Liste zeigt je Parameter die Werte der aktuellen Seiten mit ihrer Anzahl (höchstens 500 verschiedene, je die ersten 64 Bytes). Sie erscheint nur am Bildschirm.

**Farbe aus dem Text:** Manche Apps speichern die Farbe eines Status nicht in der Seite, sondern in ihren Einstellungen; ein Export enthält sie nicht. Die Zuordnung der Site kann die Farbe aus dem Text ableiten:

```json
{"source": "status-handy", "state": "partial", "target": "status",
 "params": {"Status": "text", "id": "-"},
 "derived": {"color": {"from": "Status", "values": {"erledigt": "green", "offen": "red", "*": "grey"}}}}
```

Die Werte links stehen in Kleinbuchstaben; `*` gilt für alle übrigen.

## Daten, die Apps außerhalb der Seite führen

Manche Apps speichern, was eine Seite zeigt, nicht in der Seite. Beispiel: Die App Handy Macros führt die Farben ihrer Status in eigenen Tabellen (`AO_9437C1_STATUS_ENTITY`, `AO_9437C1_STATUS_MACRO_ENTITY`). Ein Export eines Bereichs enthält diese Tabellen nicht; der Hersteller der App sagt das ausdrücklich. Das Programm liest sie, wenn

- der Export sie enthält (Sicherung der Plugin-Tabellen in einer Site-Sicherung), oder
- sie als CSV-Dateien in einem Ordner liegen: `-plugin-tables ordner`, oder
- ein Auszug der Datenbank sie enthält: `-sql-dump datei` (siehe unten).

Dann bekommt jeder Status die Farbe des Wikis, die seiner Hintergrundfarbe am nächsten kommt; die genauen Farben reisen in `_import` am Block mit (`background`, `colour`; `outline`, wenn die Quelle den Status als Umriss zeichnet). Die App schreibt jede Änderung eines Status als neue Version in die Seite; deshalb zählt der Text der Seite, auch in einer alten Version. Zugeordnet wird in dieser Reihenfolge: über die Nummer des Makros, wenn sein Status in den Tabellen diesen Text hat; sonst über den Text im Set des Makros (so findet eine alte Version ihren damaligen Status); sonst über den Text in allen Sets, wenn alle Status mit diesem Text dieselben Farben haben. Findet sich nichts, bleibt die Farbe grau, und die Liste der Verluste zählt den Fall (Status nicht in den Tabellen, oder derselbe Text in verschiedenen Farben). Nach dem Schreiben der Import-Datei nennt die Ausgabe die Tabellen des Ordners mit der Zahl ihrer Zeilen und ob das Programm sie nutzt, und wie viele Status ihre Farben aus den Tabellen bekommen haben; nur Namen und Zahlen, nie ein Wert. Ohne die Tabellen ist die Farbe grau, außer die Zuordnung der Site leitet sie ab.

Die öffentliche Dokumentation der App nennt die Tabellen und ihre Schlüssel, nicht die Spalten mit Name und Farben. Das Programm erkennt diese Spalten an ihren Namen. Passt eine Tabelle nicht, rät es nicht: Die Liste der Verluste nennt die Tabelle mit den Namen ihrer Spalten.

**Symbole:** Name und Größe eines Symbols stehen in der Seite. Der Name wird in die Form der Namen des Wikis gebracht, die Größe wird eine der Größen des Wikis; das Wiki sucht beim Import das passende Symbol (Frage `icons` in [`import-file.md`](import-file.md)).

## Auszug der Datenbank

Neben dem Export kann ein Auszug der Datenbank der Quelle stehen (`-sql-dump datei`). Der Export bleibt die Grundlage: Er bestimmt, was importiert wird. Der Auszug ergänzt nur, worauf der Export verweist. Ohne ihn läuft alles wie bisher.

Das Programm liest die Formen, die die üblichen Werkzeuge schreiben:

| Datenbank | Form |
| --- | --- |
| PostgreSQL | `pg_dump` im Textformat: Blöcke `COPY … FROM stdin;` und `INSERT`-Anweisungen |
| MySQL, MariaDB | `mysqldump`: `INSERT`-Anweisungen mit vielen Zeilen, Namen in Backticks |
| SQL Server | Skript mit Daten: `INSERT [dbo].[tabelle] (…) VALUES (…)`, Stapel mit `GO` |
| Oracle | Export als `INSERT`-Anweisungen, auch mit `to_date(…)`, `to_clob(…)` und mit `\|\|` verbundenen Texten |

Binäre Sicherungen (zum Beispiel das Format `custom` von `pg_dump`, `.bak` von SQL Server, Data Pump von Oracle) liest es nicht; solche Sicherungen müssen zuerst als SQL-Text ausgegeben werden.

Ein Auszug eines ganzen Systems enthält weit mehr, als importiert wird: Passwort-Hashes, Schlüssel, Zugangsdaten zu Diensten, Lizenzen und die Inhalte aller Bereiche. Deshalb gilt:

- **Nur benannte Tabellen.** Gelesen werden die Tabellen, die im Programm stehen (`sqlTables` in `confluence/sqlsource.go`). Jede andere Tabelle wird überlesen, ohne dass ein Wert im Speicher gehalten wird.
- **Keine Geheimnisse.** Aus einer gelesenen Tabelle wird eine Spalte übergangen, deren Name auf ein Geheimnis hinweist (dieselbe Regel wie für Einstellungen von Bausteinen).
- **Nur was zum Export gehört.** Eine Tabelle steht nur dann in der Liste, wenn aus ihr nichts in die Import-Datei kommt außer dem, was zum Export gehört. Das sind die zwei Tabellen der Status von Handy Macros (ein Status wird über die Nummer seines Makros in einer Seite gefunden), die Tabellen der Kalender und die Links der Navigation. Von den Kalendern eines ganzen Systems wird nur übernommen, was zu einem Bereich des Exports gehört, mit Terminen, Rechten und Personen. Ein Kalender eines anderen Bereichs oder ein persönlicher Kalender fällt weg, bevor etwas geschrieben wird: kein Name, kein Termin, keine Person, keine Gruppe davon erreicht die Import-Datei (`settlePlugins` in `confluence/plugindata.go`). Wird ein solcher Kalender in einem Bereich des Exports angezeigt, zählt das Programm das als Verlust, damit jemand entscheiden kann, seinen Bereich auch zu exportieren. Dasselbe gilt für Tabellen aus einem Ordner (`-plugin-tables`).
- **Was nicht ankommt, wird genannt.** Nach dem Schreiben der Import-Datei nennt die Ausgabe die gelesenen Tabellen und, getrennt, die Tabellen von Apps (Name beginnt mit `AO_`), die im Auszug Zeilen haben und die das Programm nicht liest, die größten zuerst. Jede steht für Daten einer App, die nicht übernommen werden. Genannt werden nur Namen und Zeilenzahlen.
- **Nichts wird ausgeführt.** Der Auszug wird gelesen wie ein Text. Es wird keine Datenbank gestartet und keine Verbindung geöffnet. Was das Programm nicht versteht, überspringt es und zählt es.
- **Keine Werte in Ausgaben.** Am Bildschirm und in der Datei von `-sql-tables` stehen nur Namen von Tabellen und Spalten und Zeilenzahlen.
- **Ablage.** Der Auszug gehört nie in ein Repository und wird nie in das Wiki geladen. Er bleibt auf dem Host, auf dem das Programm läuft.

Für neue Leser braucht es die Namen der Tabellen und Spalten, nicht die Daten: `-sql-dump datei -sql-tables tabellen.json` schreibt genau das.

## Sicherheit

Ein Export ist eine fremde Eingabe. Das Programm entpackt nichts auf die Platte, löst keine XML-Entitäten auf, begrenzt die Größe der Objektdatei, eines Objekts, die Schachtelung und die Zahl der Dateien und überschreibt nie eine vorhandene Datei. Bericht und Kopie werden mit den Rechten `0600` angelegt. Kaputtes Markup führt nicht zu einem Abbruch: Was kein Tag ist, ist Text und wird ersetzt.

## Der Katalog der Makros

[`tools/importhelper/confluence/catalog/macros.json`](../../../tools/importhelper/confluence/catalog/macros.json) nennt die Makros, die es im Quellsystem gibt, auch wenn ein Export sie nicht nutzt: Name im Speicherformat, Titel, Art des Körpers, Parameter, Kurzbeschreibung und Quelle. Die Quellen stehen in der Datei.

- `builtin`: mit dem Produkt geliefert. Parameter aus der Dokumentation des Herstellers stehen unter `params`, weitere aus öffentlichen Beispiel-Exporten unter `params_seen`.
- `observed`: in öffentlichen Beispiel-Exporten gesehen oder vom quelloffenen Importer von XWiki behandelt. Hersteller und Funktion sind noch nicht recherchiert.
- `unresolved`: dokumentierte Makros, deren Name im Speicherformat noch nicht belegt ist.

- `app`: Makro einer App, belegt durch die Wissensdatenbank des Herstellers (Zuordnung von Makronamen zu Apps) oder die Dokumentation des App-Anbieters; `app` nennt die App. Parameter sind dort meist noch nicht erfasst.

Bei `observed` nennt `likely_app` eine Vermutung aus dem Namen. Der Bericht zeigt die App je Makro und kennzeichnet Vermutungen.

## Was über das Format bekannt ist

**XML:** eine Zip-Datei mit `entities.xml` (alle Objekte), `exportDescriptor.properties` und dem Ordner `attachments`. Eine Site-Sicherung enthält keine Dateien der Anhänge.

**Tabellen:** eine Zip-Datei mit einer CSV-Datei je Datenbank-Tabelle (`content`, `bodycontent`, `spaces` …), im Bereichs-Export oben, in der Site-Sicherung im Ordner `data`. Die Dateien heißen `.csv.gz`, sind aber nicht immer komprimiert; das Programm erkennt es am Inhalt. Die Inhaltskörper stehen im selben Speicherformat wie in XML.

**Tabellen von Plugins:** Plugins führen eigene Tabellen (Namen beginnen mit `AO_`). Ein Export aus Tabellen enthält jede als CSV-Datei. Ein XML-Export enthält alle in einer Datei, der Sicherung der Plugin-Tabellen (`plugin-data/com.atlassian.activeobjects.confluence.spi/activeObjectsBackupRestoreProvider.pdata`): je Tabelle die Spalten und je Zeile die Werte mit ihrem Typ. Der Bericht nennt jede Tabelle mit Zeilenzahl und der Form ihrer Spalten, nie einen Wert. In die Import-Datei kommen daraus die Kalender mit ihren Terminen und die Links, die Menschen in die Navigation eines Bereichs gelegt haben. Die anonymisierte Kopie behält die Tabellen und ersetzt ihre Werte nach denselben Regeln.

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
- [`tools/importhelper/confluence/anonymize_tables.go`](../../../tools/importhelper/confluence/anonymize_tables.go): Regeln je Spalte für Exporte aus Tabellen.
- [`tools/importhelper/confluence/plugintables.go`](../../../tools/importhelper/confluence/plugintables.go): liest die Tabellen der Plugins aus beiden Formaten.
- [`tools/importhelper/confluence/plugindata.go`](../../../tools/importhelper/confluence/plugindata.go): Kalender, Termine und Links der Navigation für die Import-Datei.
- [`tools/importhelper/confluence/roadmap.go`](../../../tools/importhelper/confluence/roadmap.go): liest den Plan des Roadmap-Planers.
- [`tools/importhelper/capabilities/capabilities.go`](../../../tools/importhelper/capabilities/capabilities.go): lädt die Fähigkeitsliste des Wikis.
- [`tools/importhelper/confluence/mapping.go`](../../../tools/importhelper/confluence/mapping.go): lädt und prüft die Zuordnung.
- [`tools/importhelper/confluence/catalog.go`](../../../tools/importhelper/confluence/catalog.go): lädt den Katalog.
- [`tools/importhelper/report/report.go`](../../../tools/importhelper/report/report.go): Aufbau des Berichts und Textausgabe.
- [`internal/importfile/importfile.go`](../../../internal/importfile/importfile.go): Format der Import-Datei, Schreiben und vollständige Prüfung (gemeinsam mit dem Wiki); [`pagebody.go`](../../../internal/importfile/pagebody.go): eine Seite als das Markdown, das das Wiki speichert, umgewandelt mit dem Code des Wikis.
- [`tools/importhelper/confluence/build.go`](../../../tools/importhelper/confluence/build.go): baut die Import-Datei: Seitenbaum zu Kategorien, Versionen, Dateien, Kommentare, Rechte.
- [`tools/importhelper/confluence/tableobjects.go`](../../../tools/importhelper/confluence/tableobjects.go): macht aus den Zeilen der Tabellen dieselben Objekte wie im XML-Format.
- [`tools/importhelper/confluence/forms.go`](../../../tools/importhelper/confluence/forms.go), [`forms_matrix.go`](../../../tools/importhelper/confluence/forms_matrix.go), [`forms_conditions.go`](../../../tools/importhelper/confluence/forms_conditions.go), [`cql.go`](../../../tools/importhelper/confluence/cql.go), [`markdown.go`](../../../tools/importhelper/confluence/markdown.go): Formulare (auch Matrix-Felder: je Zeile ein Feld; bedingte Felder: Bedingung `show_if` am Zielfeld), Abfragen von Listen, Markdown.
- [`tools/importhelper/confluence/wikimarkup.go`](../../../tools/importhelper/confluence/wikimarkup.go): wandelt die alte Wiki-Auszeichnung in das Speicherformat um.
- [`tools/importhelper/confluence/convert.go`](../../../tools/importhelper/confluence/convert.go): wandelt Inhalte aus dem Speicherformat in das HTML des Wikis um (danach in Markdown, siehe `pagebody.go`).
- [`tools/importhelper/confluence/lists.go`](../../../tools/importhelper/confluence/lists.go) und [`cql.go`](../../../tools/importhelper/confluence/cql.go): Makros, die Seiten zu einer Frage auflisten. `cql.go` zerlegt den Abfragetext in Filter und Sortierung und bildet die Bauform ohne Werte für Bericht und Kopie (`cqlShape`). `lists.go` liest die Frage aus der Abfrage oder aus den älteren Parametern (Schlagwörter, Bereiche, Art, Sortierung) und schreibt sie als Quellen und Bedingungen des Wikis; was sich nicht sagen lässt, wird als Verlust gezählt und reist mit dem Baustein.
- [`tools/importhelper/htmltidy/htmltidy.go`](../../../tools/importhelper/htmltidy/htmltidy.go): bringt das umgewandelte HTML in die Form, die das Wiki ohne Änderung speichert: Hüllen ohne Attribute entfallen, zerstückelte Formatierung wird eine, Zeilenumbrüche stehen außerhalb der Formatierung, Blöcke stehen nicht in Formatierung, Listen direkt in Listen kommen in einen Listenpunkt. Der Inhalt bleibt gleich. Beide Adapter rufen es vor `pagebody.go` auf. [`changekind.go`](../../../tools/importhelper/htmltidy/changekind.go) nennt zu jeder Seite, die das Wiki trotzdem verändern würde, die Art der Änderung ohne Inhalt: nur die Elemente und die Namen ihrer Attribute an der Stelle, vorher und nachher. Die Import-Datei zählt sie unter „kind of change (markup only, no content): …“, mit dem ersten abweichenden Zeichen (Buchstabe, Ziffer oder Codepunkt). Für Änderungen durch die Markdown-Umwandlung nennt [`changecontext.go`](../../../tools/importhelper/htmltidy/changecontext.go) dazu die Umgebung der Stelle: worin sie verschachtelt ist und welche Elemente davor und danach stehen („surroundings of a change (markup only, no content): …“).
- [`tools/importhelper/sqldump/sqldump.go`](../../../tools/importhelper/sqldump/sqldump.go): liest Zeilen aus einem Auszug einer Datenbank als SQL-Text (vier Dialekte), ohne etwas auszuführen; Werte von Tabellen und Spalten, die nicht verlangt sind, werden nicht gehalten. [`confluence/sqlsource.go`](../../../tools/importhelper/confluence/sqlsource.go): die Liste der Tabellen, die aus einem Auszug gelesen werden, und die Sicherheitsregeln dazu.
- [`tools/importhelper/wordpress/`](../../../tools/importhelper/wordpress/): der Adapter für WordPress: `wxr.go` (liest den Export), `site.go` (Einträge ohne Inhalt), `content.go` und `shortcodes.go` (Umwandlung der Inhalte), `mapping.json` (Blöcke und Shortcodes), `analyze.go` (Bericht), `build.go` (Import-Datei), `anonymize.go` (anonymisierte Kopie), `plugins.go` und `plugins.json` (Katalog der Plugins und ihrer Spuren), `shortcode_ways.go` (Wege der Umwandlung für Shortcodes von Page-Buildern und Plugins), `plugindata.go` (Einstellungen von Plugins als Eigenschaften, Tabellen), `events.go` (Termine von Termin-Plugins als Kalender und Termine), `php.go` (liest gespeicherte Listen der alten Site, ohne etwas auszuführen), `tables.go` (Tabellen der Datenbank neben dem Export), `elementor_addons.go` (Texte von Widgets verbreiteter Sammlungen), `forms.go` (Formulare von Formular-Plugins), `fields.go` (eigene Felder). Die Form der Formular-Einstellungen für alle Quellsysteme steht in [`tools/importhelper/formdef/`](../../../tools/importhelper/formdef/).
