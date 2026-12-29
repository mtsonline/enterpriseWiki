# Import-Datei: Format und Vorgabe für den Import im Wiki

Die Import-Datei ist das, was der [Import-Helper](import-helper.md) aus dem Export eines anderen Systems macht. Sie ist für jedes Quellsystem gleich. Das Wiki liest nur dieses eine Format.

## Stand

- **Gebaut:** Der Import-Helper schreibt die Datei aus XML-Exporten von Confluence (`-build`) und prüft sie vollständig (`-verify`). Code: [`internal/importfile/`](../../../internal/importfile/), gemeinsam genutzt vom Import-Helper (Schreiben) und vom Wiki (dasselbe `Verify`).
- **Schreiben:** Format und Schreiber liegen im SDK ([`sdk/importfile`](../../../sdk/importfile/importfile.go), Apache-2.0): `Writer` schreibt die Datei (der Import-Helper), `StreamWriter` sendet Zeilen, Dateien und Manifest aus dem Importer eines SDK-Plugins; das Wiki baut daraus die Datei und prüft sie wie eine hochgeladene ([SDK-Plugins](sdk-plugins.md)).
- **Im Wiki gebaut:** das Annehmen der Datei (Hochladen in Teilen oder eine Datei unter `import.dir`), der Probelauf und der Import selbst (Schritte 1 bis 9 von „So importiert das Wiki“), siehe [Betrieb](../admin/operations.md#import-aus-anderen-systemen): was der Import schreibt, wie er Personen, Gruppen und Rechte zuordnet und was er als nicht übernommen nennt. Dieses Dokument ist die Vorgabe des Formats.

Die Datei enthält alle Inhalte und persönlichen Daten. Sie wird mit dem Modus 0600 angelegt und gehört nie in ein Repository.

## Aufbau

Eine zip-Datei (Endung `.ewikiimport`) mit genau diesen Einträgen:

| Eintrag | Inhalt |
|---|---|
| `manifest.json` | Format, Version, Herkunft, Zählungen, Prüfsummen, Voraussetzungen, Fragen, Verluste. Ohne Inhalte. |
| **content.jsonl** | Jede Zeile ein Objekt als JSON. Die Reihenfolge der Arten ist fest. |
| `files/<sha256>` | Jede Datei einmal, unter ihrer SHA-256-Summe, unkomprimiert. |
| `report.json` | Der Bericht des Import-Helpers zu diesem Export. Ohne Inhalte. |

Andere Einträge sind ein Fehler.

## Manifest

| Feld | Bedeutung |
|---|---|
| `format`, `version` | `ewiki-import`, `1`. Ein Leser lehnt unbekannte Versionen ab. |
| `created_at`, `tool` | Zeitpunkt (UTC) und Programm mit Version. |
| `source` | Quellsystem, Format und Angaben aus dem Export ohne Inhalte (zum Beispiel Art des Exports, Build-Nummer, Zeitzone). |
| `addresses` | Formen der alten Adressen der Quelle, die eine Seite oder einen Bereich mit Nummer, Bereichsschlüssel oder Titel nennen (höchstens 20): `pattern` ist ein Pfad ab der Wurzel mit optionaler Abfrage, `kind` ist `element` oder `category`. `{id}`, `{space}` und `{title}` stehen für ein ganzes Segment oder den ganzen Wert eines Parameters, jeweils höchstens einmal; `{id}` oder `{title}` ist nötig, das erste Segment ist fest (`importfile.CheckAddress`). Beispiel: `{"pattern": "/pages/viewpage.action?pageId={id}", "kind": "element"}`. |
| `wiki` | Versionen der Fähigkeiten-Liste und der Zuordnung, mit denen die Datei gebaut wurde. |
| `counts` | Zeilen je Art. |
| `entries` | SHA-256 und Größe von **content.jsonl** und `report.json`. |
| `files` | Anzahl und Gesamtgröße der Dateien unter `files/`. |
| `needs` | Was das Wiki haben muss: `macro:<Name>`, `right:<Name>`, `type:<Elementtyp>`, `block:<Import-Block>`, `kind:<Art von Zeilen>` (`calendar`, `shortcut`). |
| `questions` | Entscheidungen, die der Import vor dem Schreiben braucht (siehe unten). |
| `losses` | Was nicht vollständig übernommen wurde, als Art und Anzahl. |

## Zeilen

Jede Zeile hat `kind`. Die Arten kommen in dieser Reihenfolge: `user`, `group`, `category`, `element`, `revision`, `file`, `comment`, `watch`, `favorite`, `like`, `calendar`, `event`, `shortcut`, `permission`, `template`, `redirect`, `skipped`. Eine Zeile verweist nur auf Zeilen vor ihr. Verweise nennen das Feld `ref` der anderen Zeile. Ein `ref` kommt nur einmal vor.

| Art | Felder |
|---|---|
| `user` | `ref`, `username`, `display_name`, `email`. Auch Personen, die der Export nur nennt; dann fehlen Felder. |
| `group` | `ref`, `name`, `members` (Verweise auf `user`). |
| `category` | `ref`, `parent` (Kategorie), `title`, `position`, `archived`, `personal`, `source`. |
| `element` | `ref`, `category`, `type`, `start_page`, `state` (`current`, `draft`, `trash`), `position`, `created_by`, `created_at`, `tags` (wie das Wiki sie annimmt: Buchstaben, Ziffern und `_ . + # -`, höchstens 50 Zeichen, höchstens 30 je Element; das Programm ersetzt Leerzeichen durch `-`, lässt andere Zeichen weg und zählt jede Änderung: `TagName` und `Tags` in `internal/importfile/tagname.go`), `properties`, `source`. |
| `revision` | `element`, `number` (ab 1, lückenlos, älteste zuerst), `lang`, `title`, `body`, `author`, `at`, `comment`, `source`. Die höchste Nummer ist der aktuelle Stand. |
| `file` | `ref`, `element`, `name`, `media_type`, `tags`, `versions` (je `number`, `sha256`, `bytes`, `author`, `at`, `comment`). |
| `comment` | `ref`, `element` oder `file`, `parent` (Kommentar), `author` oder `author_name` (Name eines Besuchers ohne Konto; sonst nichts über ihn), `at`, `body`. Bei einem Kommentar zu einer Textstelle zusätzlich `anchor`, `quote`, `resolved`. |
| `watch`, `favorite`, `like` | Beobachtung, Favorit, „Gefällt mir“ einer Person: `author` (die Person), `at` und genau ein Ziel: `element`, `file`, `category` oder `on_comment` (Kommentar). Nur für zugeordnete Konten übernehmen, ohne Benachrichtigung. |
| `calendar` | `ref`, `name`, `description`, `type` (`calendar`: enthält Kalender; `events`: enthält Termine; `subscription`: folgt einer Adresse außerhalb; `external`: zeigt Daten eines anderen Systems; `other`), `parent` (Kalender), `category`, `shown_in` (weitere Kategorien), `color`, `time_zone`, `settings`, `created_by`, `created_at`, `source`. Siehe Kalender. |
| `event` | `ref`, `calendar`, `title`, `description`, `location`, `url`, `start`, `end` (das Ende zählt nicht mehr dazu), `all_day`, `recurrence` (Regel einer Serie in der Schreibweise von iCalendar), `recurrence_id`, `exclusions`, `invitees` (Personen), `author`, `uid`, `source`. |
| `shortcut` | Link in der Navigation einer Kategorie: `category`, `title`, `position`, `hidden` und entweder `to` (Element) oder `url`. |
| `permission` | `category`, `element` oder `calendar`, `subject` (Verweis auf `user` oder `group`, oder `authenticated`, `anonymous`), `rights`, `source_rights`, `restrict`. |
| `template` | `category` (fehlt bei einer Vorlage der ganzen Site), `name`, `title`, `description`, `body`, `variables` (je `name`, `type` `text`, `textarea` oder `list`, bei `list` die `options`). Im Inhalt steht eine Variable als `import-missing` mit `source` „template variable“ und `name`, ein Hinweistext als `import-missing` mit `source` „template placeholder“. |
| `redirect` | `to` (Element oder Kategorie), `source` (alte Kennung, alter Titel, alter Bereichsschlüssel, oder `path`: der Pfad der alten Adresse). |
| `skipped` | `reason`, `source`. Was nicht übernommen wurde, mit Grund. Nichts fällt still weg. |

Zeitpunkte sind UTC nach RFC 3339. `body` einer Seite ist `{"format":"markdown","source":"…"}` (siehe Inhalte); bei Elementtypen, deren Inhalt Einstellungen sind, `{"format":"config","source":"{…}"}` (siehe Blog). `body` eines Kommentars ist ebenfalls `{"format":"markdown","source":"…"}`: Kommentare sind kleine Seiten, mit demselben Markdown und denselben Bausteinen. Was das Wiki an einem Kommentar ändern würde, steht in `losses`.

### Sprachen

Enthält eine Seite auf oberster Ebene Sprach-Makros, steht je Sprache eine Zeile `revision` mit derselben `number` und dem Feld `lang` (zum Beispiel `de`, `en-us`). Inhalt außerhalb der Sprach-Makros steht in jeder Sprache. Das Wiki legt daraus die Übersetzungen der Seite an. Ohne `lang` hat die Seite eine Sprache: die des Ziels.

### Blog

Der Blog eines Bereichs wird ein Blog-Element des Wikis an der Stelle, an der der Blog war: eine Zeile `element` mit `type` `content.blog` in der Kategorie des Bereichs. Die Beiträge liegen als normale Elemente (`type` `core.html`) in einer eigenen Kategorie „Blog“ darunter, mit dem Tag des Beitrags in `created_at`. Die Zeile `revision` des Blog-Elements hat einen Inhalt mit `format` `config`: ein JSON-Objekt mit den Einstellungen, die von den Vorgaben des Typs abweichen. `category` nennt darin die Kategorie mit den Beiträgen als Adresse `/.ewiki-import/ref/<ref>`; das Wiki setzt daraus die Kategorie des Blogs und ergänzt den Rest aus den Vorgaben. Jede Einstellung der Datei muss unverändert ankommen; was der Typ ergänzt, ist keine Änderung, eine Einstellung, die das Wiki ändern würde, lehnt das Element mit dem Grund ab (`changed`). Die Kategorie muss eine Zeile `category` davor sein; sonst wird das Element übersprungen (`parent`). Der Import legt für einen Blog nie eine eigene Kategorie an.

In Parametern, die Quellen in der Textform des Wikis nennen (zum Beispiel `source` am Baustein `blog`), steht dieselbe Adresse an der Stelle der Nummer: `category:/.ewiki-import/ref/<ref>`.

### Listen von Seiten

Makros der Quelle, die Seiten zu einer Frage auflisten (Bericht der Seiteneigenschaften, Inhalt nach Schlagwort, Tabelle einer Vorlage, zuletzt geändert, Blog-Beiträge), kommen als Bausteine `properties`, `recent` und `blog` an. Wo die Liste sucht, steht in `source` in der Textform der Quellen, beim Baustein `properties` dazu in `conditions`:

```
source="category:/.ewiki-import/ref/c-s12+sub; +tag:risiko; -tag:entwurf; -elements:/.ewiki-import/ref/e-77"
conditions="tags has a,b; title contains Plan; created_at >= today-4w; created_by has /.ewiki-import/user/u-1"
```

- An der Stelle jeder Nummer steht die Adresse aus der Import-Datei: nach `category:` (auch mit `+sub` dahinter), in der Liste nach `elements:` und als Wert einer Bedingung auf eine Person. **Der Import ersetzt jede solche Adresse in `source` und `conditions` durch die Nummer** der Kategorie, des Elements oder des Kontos. Für eine Person ohne zugeordnetes Konto entfällt die Bedingung; der Import nennt das im Bericht.
- Ein Bereich der Quelle ist seine Kategorie mit allem darunter. „Nur Seiten“ lässt die Kategorie mit den Blog-Beiträgen des Bereichs aus, „nur Beiträge“ nimmt nur sie. „Unterhalb einer Seite“ ist die Kategorie, die für die Seite steht, ohne die Seite selbst (`-elements:`).
- `columns` und `sorting` am Baustein `properties` nennen Eigenschaften mit ihren Schlüsseln (siehe „Eigenschaften eines Elements“). `_import_columns` nennt zu jedem Schlüssel den Namen der Spalte in der Quelle.
- Kann der Baustein nicht alles fragen, was die Quelle fragte (zum Beispiel „oder“ zwischen Bedingungen, Mitwirkende, Uhrzeiten, Gruppen von Bereichen), trägt er `_import_query` mit `"complete":false` und, wenn die Quelle eine Abfrage hatte, den verstandenen Filtern. Eine solche Liste kann mehr Seiten zeigen als in der Quelle. Sie zeigt niemandem eine Seite, die er nicht sehen darf: Das Wiki löst jede Quelle mit den Rechten der lesenden Person auf. Der Import nennt diese Bausteine im Bericht. Ohne `_import_query` ist die Frage vollständig übertragen.
- Wurde von einer Frage gar nichts verstanden, steht an der Stelle ein Block `import-missing` mit den Parametern der Quelle, keine Liste aller Seiten.
- Nennt eine Liste nur Bereiche, die nicht zum Export gehören, steht dort ebenfalls ein Block `import-missing`, mit `"reason":"space outside the export"`. Die Liste zeigte Seiten eines anderen Bereichs; im Wiki hätte sie nichts zu zeigen. Wird der andere Bereich mit exportiert, entsteht die Liste.

### Formulare

Ein Formular, das in der Quelle in einer Seite stand, wird ein Formular-Element des Wikis: eine Zeile `element` mit `type` `content.forms` in der Kategorie der Seite, dazu eine Zeile `revision` mit `format` `config`. Die Einstellungen nennen `fields` (je `id`, `type`, `label`, dazu `required`, `default`, `prefill`, `help`, `rows` und bei Feldern mit Auswahl `options` mit `value` und `label`) und `targets` (`store`, und bei einer E-Mail-Adresse als Ziel `email` mit `to`, `subject`, `body`). In der Seite steht an der Stelle des Formulars ein Block `import-missing` mit einem Link auf das Element, dem Feld `form` (dieselbe Adresse) und `complete` (ob alle Felder und Ziele umgewandelt wurden).

### Eigenschaften eines Elements

`properties` an einer Zeile `element` ist eine Liste aus `name`, `key`, `value`, `group` und `hidden`. `key` ist der Schlüssel, den die Eigenschaft im Wiki bekommt: Kleinbuchstaben, Ziffern und `_`, mit einem Buchstaben am Anfang, höchstens 63 Zeichen. Die Regel steht in `importfile.PropertyKey` (aus „Zuständige Abteilung“ wird `zustaendige_abteilung`; ein Name, den das Wiki selbst führt, etwa `title` oder `type`, bekommt `p_` davor); innerhalb eines Elements ist jeder Schlüssel einmalig (`importfile.SetPropertyKeys`). Der Import legt die Eigenschaften mit genau diesen Schlüsseln an, weil Berichte in den Inhalten derselben Datei ihre Spalten damit nennen. Die Liste stammt aus den Kästen „Seiteneigenschaften“ im Inhalt der aktuellen Version. `value` ist HTML wie ein Inhalt, mit denselben Adressen für Links, Personen und Dateien. `group` nennt den Kasten, wenn die Seite mehrere hat. `hidden` sagt, dass die Quelle den Kasten Lesern nicht zeigt. Der Kasten selbst bleibt als Baustein `pageproperties` im Inhalt stehen.

Der Import legt sie als freie Eigenschaften des Elements mit genau diesen Schlüsseln an (die Kategorien, die er anlegt, erlauben freie Eigenschaften). Der Typ ergibt sich aus dem Wert: ein Datum allein (`<time datetime>` oder der Baustein `date`) wird ein Datum, eine Person allein eine Person, eine Seite oder Datei der Datei allein ein Element, der Baustein `status` allein ein Status, alles andere formatierter Text, dessen Links die Adressen des Wikis bekommen. Unterscheiden sich die Werte eines Schlüssels in einer Kategorie, ist der Schlüssel dort überall formatierter Text. Ein Status bekommt eine Definition in der Kategorie mit allen Werten des Schlüssels dort und ihrer Farbe (eine Farbe, die das Wiki nicht kennt, wird grau); die Werte gehören zu dieser Definition, so zeigt und schaltet sie der Baustein `status` mit `property`. Ein verborgener Status bleibt formatierter Text mit seinem Baustein. Ein Wert eines verborgenen Kastens bleibt nur für die Personen, die die Seite bearbeiten dürfen: Sie können ihn dort allen zeigen oder entfernen. Er steht in keinem Bericht und keiner Liste. Die Antwort `show_fields` nennt Felder, die gleich allen gezeigt werden. Hat eine Seite mehrere Kästen, bekommt jeder Baustein `pageproperties` `show: selected` mit seinen eigenen Schlüsseln.

Bei einem Export aus WordPress stammen die Eigenschaften aus den Einstellungen des Beitrags und haben feste Namen: `featured_image` (Adresse einer Datei), `sticky`, `seo_title`, `seo_description`, `noindex` (die alte Site bat Suchmaschinen, die Seite nicht aufzulisten: Das Wiki muss das beachten oder fragen), `links_to` (die Seite führte nur auf diese Adresse), `translation_group` (Elemente mit demselben Wert sind Übersetzungen voneinander; die Sprache steht als `lang` an der Version), `event_start`, `event_end` (UTC), `event_all_day`, `event_url` (die Seite eines Termins; der Termin selbst steht zusätzlich als Zeile `event` in einem Kalender, wenn der Export seine Zeiten nennt), `expires_at` (an diesem Zeitpunkt hätte die alte Site den Beitrag zurückgezogen). Der Wert ist Text, als HTML geschrieben.

### Vorlagen

Eine Zeile `template` wird eine Seitenvorlage des Wikis: mit `category` eine Vorlage dieser Kategorie und allem darunter (braucht das Recht, ihre Vorlagen zu verwalten), ohne eine Vorlage für alle (braucht das Recht, Vorlagen für alle zu speichern). Der Import schreibt Vorlagen, nachdem die Adressen des Wikis eingesetzt sind; Links darin führen so zu den importierten Seiten. Die Variablen bleiben bei der Vorlage; ihre Stellen werden Bausteine `variable`, und beim Anlegen einer Seite aus der Vorlage fragt das Wiki nach ihren Werten. Eine Vorlage, deren Inhalt das Format `config` hat, wird als noch nicht importiert genannt, weil die Zeile ihren Elementtyp nicht nennt.

### Alte Adressen

Eine Zeile `file` einer Seite, die als Entwurf ankommt, kommt in den Entwurf selbst, nicht in die Medienbibliothek: Ein Bild und ein Link im Entwurf bekommen die Adresse der Datei im Wiki (`/api/v1/files/{hash}` für Bilder, `…/download` für andere Dateien), eine Datei, die der Entwurf nicht nennt, kommt als Baustein *Datei* an sein Ende. Nur wer den Entwurf sehen darf, sieht diese Dateien. Ein Entwurf hat einen Stand: Es kommt die neueste Fassung der Datei; die Zahl der früheren Fassungen wird genannt (`draft_file_versions`).

Eine Zeile `redirect`, deren `source` einen `path` hat, wird eine Weiterleitung des Plugins *Suchmaschinen* (`site.seo`) von diesem Pfad zum Element oder zur Kategorie in `to` (301; braucht das Recht, Weiterleitungen zu verwalten). Der Pfad darf keine Adresse des Wikis oder einer Seite sein. Ein Entwurf oder eine Seite im Papierkorb ist kein Ziel (`no_target`). Ohne das Plugin wird die Zeile als noch nicht importiert genannt. Eine Zeile ohne Pfad bewahrt ihre alte Kennung, ihren Bereichsschlüssel und Titel für das Quellsystem des Manifests auf (`system` in `source`; ohne es wird die Zeile als noch nicht importiert genannt): Eine Adresse in einer der Formen aus `addresses` führt dann zum Element oder zur Kategorie. Ein Titel passt ohne Rücksicht auf Groß- und Kleinschreibung; `+` in einem Titel der Adresse steht für ein Leerzeichen. Ein Titel zweier Seiten führt nirgends hin.

### Kommentare zu einer Textstelle

`anchor` nennt den `ref` des Blocks `import-comment-anchor` im Inhalt der Seite. `quote` ist der markierte Text. `resolved` sagt, dass der Kommentar erledigt ist. Antworten hängen über `parent` am Kommentar.

### Kalender

Kalender, Termine und Links der Navigation stammen aus den Tabellen der Plugins der Quelle. Ein Kalender der Art `calendar` ist ein Behälter; die Termine hängen an Kalendern der Art `events` darin. `category` nennt die Kategorie, in der ein Kalender angelegt wurde; fehlt sie, gehört er zu keiner Kategorie der Datei. Eine Zeile `permission` mit `calendar` und `restrict` schränkt den Kalender auf ihre Subjekte ein; `source_rights` nennt die Art der Quelle, `rights` ist leer, bis das Wiki Rechte für Kalender hat. Die Adresse eines Abonnements steht in `settings` (`sourceLocation`). Der Import ruft sie nie ohne die Antwort auf die Frage `calendar_subscriptions` auf. **Wie das Wiki sie importiert** (Entscheidung vom 22.12.2026): Jeder Kalender vom Typ `events` wird ein Kalender-Element (Typ `content.events`) in seiner Kategorie, sonst in der Kategorie seines Behälters, sonst in der Kategorie, in die der Import geht (die oberste Ebene hat keine Kalender: `no_category`). Ein Behälter wird ein Kalender-Element mit seinen Kalendern als weiteren Quellen; die Farbe eines Kalenders wird dort seine Farbe. Ein Abonnement eines anderen Kalenders der Datei (`subscribes_to` in `settings`) wird eine Quelle seines Behälters; eines einer Adresse außerhalb nur mit der Antwort, dann als Quelle `ical:` (geprüft wie jeder abonnierte Kalender). Kalender der Typen `external` und `other` werden als noch nicht importiert genannt. Ein eingeschränkter Kalender wird ein Element, das nur seine Subjekte sehen; weitere Rechte der Quelle daran stehen zur Durchsicht (`calendar_rights`). Termine schreibt das Plugin der Kalender mit den Prüfungen eines neuen Termins und den Rechten der importierenden Person, ohne Benachrichtigung, Erinnerung oder Einladung: die Zeitzone des Kalenders, eine Regel, die der Kalender kennt (sonst abgelehnt, nie vereinfacht), `exclusions` als ausgefallene Termine, eine Zeile mit `recurrence_id` als geänderter Termin der Serie mit derselben `uid`. Die `uid` bleibt, wenn sie frei ist; sonst bekommt der Termin eine neue, und das Ergebnis nennt das (`uid_changed`). Gehört sie einem Termin eines Kalenders im Papierkorb, etwa nach einem rückgängig gemachten Import, nennt das Ergebnis das (`uid_in_trash`). Der alte Termin bleibt im Papierkorb; wiederhergestellt, gibt es den Termin zweimal. Wer organisiert und ein Konto hat, wird Ersteller, sonst steht der Name am Ende der Beschreibung. Eingeladene mit Konto werden als interessiert beim ersten Termin eingetragen; die übrigen werden gezählt.

### Rechte

`rights` nennt die Rechte des Wikis: die fünf Rechte einer Kategorie (`view`, `edit`, `create`, `delete`, `manage`; an einem einzelnen Element statt `create` und `manage` das Recht `grant`: Rechte an diesem Element vergeben. Wer eine Kategorie verwaltet, vergibt auch ihre Rechte; `grant` an einer Kategorie lehnt das Wiki ab) und benannte Rechte einer Kategorie (zum Beispiel `core.comments.read`; das Ansehen eines Bereichs der Quelle schließt das Lesen seiner Kommentare ein). `source_rights` nennt die Rechte der Quelle im Original, auch die ohne Entsprechung. So kann eine spätere Version des Wikis sie nachträglich vergeben.

Der Import-Helper vergibt ein Recht nur an ein Subjekt, das die Quelle eindeutig nennt. Ein abgeschaltetes Recht, ein Recht ohne lesbares Subjekt und eine gelöschte Zuweisung ergeben keine Zeile `permission`, sondern eine Zeile `skipped` mit dem Grund. Rollen der Cloud-Variante werden in ihre einzelnen Rechte aufgelöst: je Zuweisung an eine Person oder Gruppe die Rechte der Rolle. Eine Zuweisung an eine Benutzerklasse, eine App oder ein Team steht als `skipped` (Art „role assignment“) in der Datei und vergibt nichts.

`restrict: true` ist eine Einschränkung: Auf dem Ziel behalten nur die Subjekte solcher Zeilen das Recht. Ohne `restrict` kommt das Recht hinzu.

## Inhalte (`body`)

Der Inhalt einer Seite ist **Markdown, wie das Wiki es speichert** (Entscheidung vom 17.12.2026): Ein Export des Wikis und eine Import-Datei haben dieselbe Form, und beim Import wird nichts umgewandelt. HTML ist für Seiten nicht zulässig; `Verify` lehnt es ab. Der Import-Helper wandelt den Inhalt der Quelle zuerst in HTML des Wikis und dann mit dem Code des Wikis selbst in Markdown um (`importfile.PageBody`: Bereinigung mit `core_html.Policy()`, Umwandlung mit `markdown.FromHTML`). Dieselbe Prüfung wie im Probelauf des Wikis (`core_html.CheckKept`) stellt fest, ob dabei etwas verloren ginge; eine solche Seite zählt in `losses` als „content of a page the wiki would change“. Die Tests des Helpers lassen keine zu.

- **Blöcke** stehen als `::name{key=value}` (ohne Inhalt), `:::name{key=value}` … `:::` (mit Inhalt) und im Fließtext als `:name[Text]{key=value}`. Parameter sind Texte; ein Wert, der ein JSON-Objekt, eine Liste, eine Zahl oder ein Wahrheitswert ist (zum Beispiel `_import`), steht als sein JSON-Text. Teile eines Blocks (Spalten, Reiter) trennt `---`.
- **Aufgaben** stehen als `- [x] erledigt` und `- [ ] offen`.
- **Code** steht als ```` ```go lines ```` (Sprache, Zeilennummern).
- **Eigene Anker** von Überschriften als `## Titel {#anker}`, **Bildgrößen** als `![alt](src){width=300 height=200}`.
- Was Markdown nicht ausdrücken kann (Klassen, eingefärbte oder verbundene Zellen, eine Tabelle ohne Kopfzeile, Abbildungen mit Unterschrift …), bleibt als HTML im Markdown; das Wiki bereinigt es beim Anzeigen wie bei jeder Seite.

### Adressen, die der Import ersetzt

| Adresse | wird zu |
|---|---|
| `/.ewiki-import/ref/<ref>` | Adresse des Elements oder der Kategorie. Ein Anker (`#…`) bleibt erhalten. |
| `/.ewiki-import/file/<ref>` | Adresse der Datei (in `src` und `href`). |
| `/.ewiki-import/user/<ref>` | Erwähnung der Person. Ein Link mit dem Text `@` wird zur Erwähnung des zugeordneten Kontos. |

Dieselben Adressen stehen in Parametern von Blöcken (zum Beispiel `page`, `category`, `user`). Die Adressen sind absichtlich relative Pfade: Der Sanitizer behält relative Adressen und entfernt unbekannte Schemata. Auch der Parameter `medium` des Blocks `pdf` trägt die Adresse einer Datei (`/.ewiki-import/file/f-…`); der Import setzt dafür das Medium der Medienbibliothek ein.

Was der Import an Blöcken aus der Quelle nachzieht:

- **`pageproperties`** steht an der Stelle einer Eigenschaften-Box der Quelle, mit `show: all`. `_import.names` nennt die Namen der Zeilen dieser Box, `_import.keys` in derselben Reihenfolge ihre Schlüssel, `_import.group` ihre Kennung. Hat eine Seite mehrere solche Boxen, stellt der Import jeden Block auf `show: selected` und trägt in `keys` die Schlüssel der Eigenschaften ein, die er für diese Namen angelegt hat.
- **Farbige Tabellenzellen** kommen in den zwei Formen des Wikis an: eine Farbe der Palette als Klasse `ew-cell--<name>`, eine freie Farbe als `data-ew-bg="#rrggbb"`.
- **`panel` mit Farben** kommt als Typ `neutral` an. Hintergrund und Rahmen stehen in `options` (Textform der Block-Optionen), immer mit `text_color` Schwarz oder Weiß, je nachdem, was mehr Kontrast hat; die Titelzeile trägt in `title_color` das nächste Farbpaar.

### Parameter `_import`

Ein Block kann den Parameter `_import` tragen, als seinen JSON-Text: `{"source":"<Makro der Quelle>","params":{…}}`. Darin stehen die Parameter der Quelle, für die der Block des Wikis noch keinen Platz hat. Mit `"open":true` ist die für diesen Block beschlossene Erweiterung des Wikis noch nicht gebaut; dann stehen alle Parameter der Quelle darin. `_import_body` enthält den Inhalt eines Makros, dessen Block im Wiki keinen Inhalt hat.

`_import_query` trägt die Filter einer Liste, die die Quelle als Abfrage-Text speichert (Parameter `cql`): `{"complete":true,"filters":[{"filter":"tag","op":"=","values":["a"],"not":false}]}`. Filter sind `tag`, `category` (Bereichsschlüssel oder `currentSpace()`), `type`, `author`, `contributor`, `title`, `query`, `below` und `parent` (alte Seitennummer; die Zeilen `redirect` nennen dazu das Element), `created`, `updated`, `mention`, `page`. `complete: false` heißt: Die Abfrage enthält mehr, als die Filter sagen (zum Beispiel „oder“ oder eine Sortierung); der Text der Abfrage steht weiter im Parameter `cql`. An einem Block `import-missing` heißt dasselbe Feld `query`.

Wurde keine der Quellen einer Liste importiert, wird der Baustein `import-missing` mit `source` gleich dem Namen des Bausteins, seinen Quellen in `_import_sources` und allen anderen Parametern. Das Wiki muss jeden Parameter, dessen Name mit `_import` beginnt, beim Speichern und Bearbeiten unverändert erhalten und darf ihn ignorieren. Eine spätere Version kann sie auswerten (Nachziehen ohne neuen Import).

### Blöcke, die es nur in der Import-Datei gibt

| Block | Bedeutung | Parameter |
|---|---|---|
| `import-missing` | Ein Makro, ein Element, ein Link oder ein Bild der Quelle ohne Platz im Wiki. Der umgewandelte Inhalt steht im Block und bleibt lesbar. | `source` (was es war), `params`, `attributes`, `target`; dazu `hidden` (nie zeigen: in der Quelle unsichtbar), `restricted` (Inhalt nur Bearbeitenden zeigen: die Quelle schränkt ein, wer ihn sieht), `diagram` (der Inhalt ist das Bild eines Diagramms), `lang`, `plan` (der entschlüsselte Plan eines Roadmap-Planers: Bahnen, Balken, Marken), `appearance` und `datasource` (ein Link, den der Cloud-Editor als Karte, eingebettete Seite oder Liste zeigte; `datasource` beschreibt die Liste mit Abfrage und Spalten) |
| `import-raw-html` | Rohes HTML der Quelle. | `source`, `html`, `address` |
| `import-comment-anchor` | Die Textstelle, zu der ein Kommentar gehört. | `ref` (Kennung der Markierung in der Quelle) |

Das Wiki braucht für `import-missing` einen Block, der den Inhalt zeigt, für Bearbeitende den Hinweis „aus dem Import, nicht abgebildet: …“ trägt und alle Parameter erhält. Ein Bericht in der Verwaltung listet alle solchen Blöcke.

## Fragen (`questions`)

| Frage | Bedeutung |
|---|---|
| `target` | Wohin: neue Kategorie auf oberster Ebene oder unter einer bestehenden. |
| `users` | Zuordnung der Personen und Gruppen zu Konten des Wikis (nach E-Mail, nach Name, anlegen, einem Platzhalter zuordnen). |
| `permissions` | Rechte übernehmen oder die des Ziels gelten lassen. |
| `raw_html` | Rohes HTML: bereinigt übernehmen, vollständig in einem abgeschotteten Rahmen übernehmen (mit Warnung), oder weglassen. |
| `embeds` | Dinge anderer Sites, die die Quelle in ihren Seiten zeigte (eingebettete Seiten, Videos, Ton, Dokumente, Karten, Feeds). Jedes steht als Block `import-missing` mit `embed` (Art: `page`, `video`, `audio`, `document`, `map`, `feed`) und `address` (Adresse außerhalb) in der Seite; der Inhalt des Blocks ist ein Link dorthin. Der Import listet sie vor dem Schreiben; eine Person entscheidet je Eintrag oder für alle, ob daraus wieder ein Baustein wird, der die Adresse zeigt (`embed`). Vorgabe: nichts einbetten. Ohne Zustimmung bleibt der Block mit dem Link stehen, und der Bericht nennt jeden, damit er später nachgezogen werden kann. |
| `inline_comments` | Kommentare zu Textstellen: als Kommentare zur Seite mit Zitat übernehmen, solange das Wiki keine Kommentare zu Textstellen hat. |
| `drafts`, `trash` | Entwürfe und Papierkorb übernehmen oder nicht. |
| `form_mail` | Importierte Formulare senden Einsendungen per E-Mail an Adressen aus der Quelle. Übernehmen oder nur im Wiki speichern (Vorgabe: nur speichern). |
| `calendars` | Wohin Kalender und Termine der Quelle kommen, oder ob sie wegbleiben. |
| `calendar_subscriptions` | Kalender, die einer Adresse außerhalb folgen: übernehmen oder nicht. Vorgabe: nicht abonnieren. Die Adresse kann ein Geheimnis enthalten, und das Wiki würde sie aufrufen. |
| `protected` | Beiträge, die in der Quelle hinter einem Passwort lagen, privat waren, von einem Plugin nur bestimmten Personen gezeigt wurden oder zu einer Art gehören, die nicht für alle gedacht ist (zum Beispiel Lektionen eines Kurses). Sie kommen als Entwurf an. Der Import veröffentlicht sie nie von selbst. Die Frage steht auch, wenn Regeln eines Plugins nicht im Export liegen: Dann muss ein Mensch entscheiden, wer überhaupt lesen darf. |
| `icons` | Symbole tragen Namen aus dem Symbolsatz der Quelle, gebracht in die Form der Namen des Wikis (Kleinbuchstaben, ohne die Kennung des Satzes: aus `fa fa-phone` wird `phone`). Der Import sucht je Name das Symbol des Wikis: erst den gleichen Namen, dann über die Suchwörter des Symbolsatzes. Ein Name ohne Treffer wird im Probelauf genannt; bis ein Mensch gewählt hat, bleibt der Block markiert und wird nicht als leeres Symbol gezeigt. Farbe und weitere Angaben der Quelle stehen in `_import` am Block. |
| `custom_fields` | Werte eigener Felder der Quelle (WordPress). Sie kommen als versteckte Eigenschaften in der Gruppe `custom fields` an. Die Quelle zeigte sie nur, wo das Theme sie ausgab; der Import zeigt sie Lesern nie von selbst. |
| `comments_of_visitors` | Kommentare von Besuchern ohne Konto (nur der Name ist übernommen): übernehmen oder weglassen. |
| `wp_categories` | Die Kategorien der Beiträge einer WordPress-Site sind als Schlagwörter übernommen: so lassen oder Kategorien des Wikis daraus machen. |

## So importiert das Wiki

1. **Prüfen ohne zu schreiben:** Format und Version, Prüfsummen aller Einträge und Dateien, Form und Reihenfolge der Zeilen, alle Verweise, Zählungen (wie `importfile.Verify`). Die SHA-256-Summe der ganzen Datei gibt der Mensch beim Import an; sie steht in der Ausgabe von `-build`.
2. **Voraussetzungen:** Jeder Eintrag in `needs` muss vorhanden sein. Fehlt etwas, nennt der Import es und bricht ab, außer der Mensch lässt Lücken ausdrücklich zu.
3. **Probelauf:** zeigt Zählungen, Verluste, Fragen und Konflikte (gleiche Titel im Ziel), ohne zu schreiben.
4. **Schreiben** in der Reihenfolge der Zeilen. Jeder Inhalt geht durch denselben Sanitizer und dieselben Prüfungen wie über die API; die Datei gilt als feindliche Eingabe. Dateien gehen durch dieselben Prüfungen wie ein Upload.
5. **Versionen und Zeitpunkte:** Autor und Zeitpunkt jeder Version, jedes Kommentars und jeder Datei bleiben die der Quelle. Der Import selbst steht im Audit.
6. **Keine Folgen nach außen:** keine Benachrichtigungen, E-Mails oder Webhooks für importierte Stände.
7. **Fortsetzen und Zurücknehmen:** Der Import merkt sich je `ref`, was angelegt wurde. Ein abgebrochener Import setzt fort, ohne etwas doppelt anzulegen. Ein Import lässt sich als Ganzes zurücknehmen.
8. **Alte Adressen:** Aus `redirect` entstehen Weiterleitungen von den alten Adressen der Quelle.
9. **Abschluss:** Bericht mit Zählungen je Art, allen `skipped`, allen `import-missing` und den Antworten auf die Fragen.

Der Import ist über API, CLI und Oberfläche erreichbar und braucht ein eigenes Recht.
