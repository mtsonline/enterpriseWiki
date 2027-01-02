# Newsletter (Pro-Plugin `pro.newsletter`)

Ein Newsletter ist eine Seite des Wikis mit dem Typ *Newsletter*. Seine Kontakte und Ausgaben gehören zu ihm. Eine Ausgabe geht als Listenmail des Wikis hinaus: eine Nachricht je Kontakt, mit der Adresse des Wikis zum Abmelden (RFC 8058). Das Wiki vermerkt, wer sich abgemeldet hat, deshalb kann das Plugin diesen Personen nie wieder schreiben. Es gelten die Versandgrenzen des Wikis (Quelle `pro.newsletter`).

Englisch: [README.md](README.md).

## Rechte eines Newsletters
Jeder Newsletter ist eine Instanz mit eigenen Rechten, vergeben an einer Kategorie oder am Newsletter: *Verwalten* (`pro.newsletter.manage`, ändert die Rechte), *Ausgaben schreiben* (`pro.newsletter.write`), *Ausgaben verschicken* (`pro.newsletter.send`) und *Kontakte verwalten* (`pro.newsletter.contacts`). Der Wirt prüft sie an genau dem Newsletter im Pfad und nur an Seiten dieses Typs.

## Aktionen (API und Kommandozeile)
Alle unter `/api/v1/x/pro.newsletter/`; die Kommandozeile hat dieselben Aktionen.

| Aktion | Route | Recht |
|---|---|---|
| Newsletter anlegen | `POST newsletters?category=ID` mit `title`, `text` | Seiten in der Kategorie anlegen |
| Kontakte | `GET newsletters/{id}/contacts?q=&after=` | Kontakte verwalten |
| Kontakt hinzufügen | `POST newsletters/{id}/contacts` mit `address`, `name`, `language` (optional), `consent: true` | Kontakte verwalten |
| Kontakt entfernen | `DELETE newsletters/{id}/contacts/{contact}` | Kontakte verwalten |
| Kontakte importieren | `POST newsletters/{id}/contacts/import` mit `format` (`csv`, `vcard` oder `xlsx`), `data` oder `file` (`{"name", "type", "data"}`, in UTF-8), `address_column`, `name_column`, `consent: true` | Kontakte verwalten |
| Kontakte exportieren | `GET newsletters/{id}/contacts/export` (CSV) | Kontakte verwalten |
| Ausgaben | `GET newsletters/{id}/issues` | Ausgaben schreiben |
| Neuer Entwurf | `POST newsletters/{id}/issues` mit `subject`, `body` | Ausgaben schreiben |
| Neue Ausgabe als Seite | `POST newsletters/{id}/issue-pages` mit `title`, wahlweise `template` (ihre Nummer; `409` bei einem Newsletter aus reinem Text) | Ausgaben schreiben |
| Vorlagen | `GET`, `POST newsletters/{id}/templates` (mit `title`), `DELETE newsletters/{id}/templates/{template}` | Ausgaben schreiben |
| Vorlage aus einer E-Mail | `POST newsletters/{id}/template-imports` mit `file` (`.eml` oder `.msg`) | Ausgaben schreiben |
| Entwurf ändern oder löschen | `PUT`, `DELETE newsletters/{id}/issues/{issue}` | Ausgaben schreiben |
| Vor dem Verschicken prüfen | `GET newsletters/{id}/issues/{issue}/check` | Ausgaben schreiben |
| Test an sich selbst | `POST newsletters/{id}/issues/{issue}/test` | Ausgaben schreiben |
| Test an Personen des Wikis | `POST newsletters/{id}/issues/{issue}/test-people` mit `people` (bis zu 10 E-Mail-Adressen oder Benutzernamen, durch Kommas getrennt) | Ausgaben schreiben |
| Verschicken | `POST newsletters/{id}/issues/{issue}/send` | Ausgaben verschicken |
| Mit älteren Übersetzungen verschicken | `POST newsletters/{id}/issues/{issue}/send-outdated` mit `include_outdated: true` | Ausgaben verschicken |

Ein Betreff ist eine Zeile mit bis zu 190 Zeichen, ein Text hat bis zu 17 000 Zeichen (Platz für die Fußzeile innerhalb der Grenze des Wikis für E-Mails). `{{person.display_name}}` in Betreff oder Text ist der Name jedes Kontakts (oder der Ersatzname des Newsletters), `{{person.email}}` seine Adresse; ein Test zeigt stattdessen Markierungen (`[Name]`, `[E-Mail-Adresse]`). Die Prüfung vor dem Verschicken nennt unbekannte Platzhalter, Links ohne `https` oder ohne Text, Links, die keine Weblinks sind, und Bilder (eine E-Mail als Text zeigt nur ihre Adresse) und zählt die Kontakte ohne Namen, wenn `{{person.display_name}}` keinen Ersatznamen hat; der Baustein *Den Newsletter verwalten* zeigt dasselbe bei jedem Entwurf. Ein Test geht nur an Personen des Wikis, so wie die sendende Person sie sehen darf, nie an andere Adressen. Namen bleiben einzeilig: Zeilenumbrüche und Steuerzeichen werden zu Leerzeichen.

**Eine Ausgabe als Seite:** *Neue Ausgabe* im Baustein *Den Newsletter verwalten* legt eine Seite vom Typ *Newsletter-Ausgabe* in der Kategorie des Newsletters an, wahlweise mit einer Vorlage. Mit der Einstellung *Nur Text* (`text_only`) legt sie stattdessen eine Text-Ausgabe an (Betreff und Text, als reiner Text verschickt); Ausgaben als Seite werden dann abgelehnt (`409`), die Vorlagen warten. Sie schreiben und gestalten sie mit dem Editor des Wikis, visuell oder in Markdown. Ihr Titel ist der Betreff. Ein Test, die Prüfung und das Verschicken lesen die Seite so, wie sie in diesem Moment ist. Sie geht als HTML-E-Mail mit einer Text-Fassung hinaus: Überschriften, Absätze, Listen, Tabellen und Links bleiben; Links des Wikis werden zu vollständigen Adressen. Die Bilder aus der Medienbibliothek gehen als Teile der Nachricht mit der E-Mail (verkleinert auf 1280 Pixel, gelesen mit den Rechten der sendenden Person, höchstens 30 und zusammen `core.plugins.sdk_mail_images_kb`), damit beim Lesen nichts vom Wiki oder anderswo geladen wird. Die Prüfung nennt jedes Bild, das nicht mitgehen kann (nicht aus der Medienbibliothek, für die sendende Person nicht sichtbar, kein Bild, das Mail-Programme zeigen, zu groß), Blöcke, die nur auf der Seite funktionieren (zum Beispiel Reiter, Schieberegler oder Formulare), und ob HTML für das Plugin erlaubt ist; ohne HTML geht die Ausgabe nur als Text hinaus, ohne Bilder. Das Verschicken vermerkt die Version der Seite, die hinausging. Danach lässt sich die Seite nicht mehr speichern und nicht auf eine alte Version zurücksetzen; für Änderungen beginnen Sie eine neue Ausgabe. Ein solcher Entwurf wird nicht über `PUT newsletters/{id}/issues/{issue}` geändert (`409`). Wer den Entwurf löscht, behält die Seite.

**Vorlagen:** Eine Vorlage ist eine Seite vom Typ *Newsletter-Vorlage* in der Kategorie des Newsletters, geschrieben wie eine Ausgabe (Bausteine, Bilder, Platzhalter). *Neue Ausgabe aus der Vorlage* legt eine Ausgabe-Seite an, die mit ihrem Inhalt beginnt; die Vorlage bleibt, wie sie ist. Wer eine Vorlage vom Newsletter nimmt, behält ihre Seite. Eine Vorlage bleibt bei ihrem Newsletter. *Neue Vorlage aus einer E-Mail* nimmt eine als `.eml` gespeicherte E-Mail oder eine Outlook-Datei `.msg` (das Wiki scannt sie vorher): Der Betreff wird der Titel, der HTML-Teil (sonst der Text) der Inhalt; Anhänge und Bilder der E-Mail werden ausgelassen und gezählt. Eine Outlook-Datei nur mit Rich Text (RTF) wird noch nicht gelesen.

Wer einen Kontakt hinzufügt, bestätigt, dass er dem Empfang zugestimmt hat. Dieselbe Adresse ist ein Kontakt. Eine verschickte Ausgabe ändert sich nie und lässt sich nicht löschen. Das Verschicken legt jeden Kontakt in einer Transaktion in den Postausgang des Wikis: alle oder keiner.

## Administration
- **Listenmail:** Zum Verschicken braucht das Plugin *Listenmail an Abonnenten* (*Administration → Plugins*); bis dahin antwortet das Verschicken mit `403`, und nichts geht hinaus.
- **HTML:** Eine Ausgabe als Seite geht nur mit *HTML in E-Mails* für das Plugin als HTML hinaus, sonst als Text.
- **Anmeldung:** Für den Link braucht das Plugin *E-Mail an andere Adressen*; bis dahin scheitert eine Anmeldung, und nichts wird gespeichert.
- **Grenzwerte:** `pro.newsletter.recipients` (Vorgabe 10 000) begrenzt die Kontakte, die eine Ausgabe erreichen darf; ein größerer Newsletter wird abgelehnt, bevor etwas verschickt wird. `pro.newsletter.pending` (Vorgabe 10 000) begrenzt die Anmeldungen eines Newsletters, die auf ihre Bestätigung warten; `pro.newsletter.pending_days` (Vorgabe 7) ist, wie lange eine wartet.
- **Sites:** Jeder Newsletter gehört zu seiner Site; Kontakte und Ausgaben einer Site sind auf einer anderen nie zu sehen.
- **Datenschutz:** Es wird keine IP-Adresse gespeichert. Für jeden Kontakt speichert das Plugin, wie die Einwilligung gegeben wurde (von einer verwaltenden Person hinzugefügt oder bestätigte Anmeldung), und die Fassung des Einwilligungstexts. Ein Kontakt, der sich abmeldet oder entfernt wird, behält nur einen Hash seiner Adresse. Das Plugin gibt seine Daten an (`personal_data`) und beantwortet Auskunft und Löschung des Wikis für eine Person.

## Import und Export
Kontakte eines früheren Newsletters kommen als CSV, als vCards oder als Excel-Datei (`.xlsx`, nur als Datei: das erste Blatt, seine erste Zeile nennt die Spalten wie bei CSV; das Wiki entpackt davon höchstens 64 MB) herein (im Baustein *Den Newsletter verwalten* als Datei, die das Wiki prüft und scannt, bevor das Plugin sie liest; über die API als `file` oder als Text in `data`). CSV: Die erste Zeile nennt die Spalten; die Adressen stehen in der Spalte `email` (auch `e-mail`, `address`, `mail` und weitere) oder in der in `address_column` genannten, die Namen in `name` oder `name_column`; Komma, Semikolon oder Tabulator trennen sie. Eine Spalte `language` (auch `sprache`, `lang`) gibt die Sprache jedes Kontakts an (`de`, `en`, `pt-BR`; leer für die Standardsprache des Wikis); eine Zeile mit einem anderen Wert zählt als ungültig. vCards: die erste `EMAIL`, der `FN` und die erste `LANG` jeder Karte. Wer importiert, bestätigt, dass jeder Kontakt dem Empfang zugestimmt hat (Fassung der Einwilligung `import-1`). Eine Adresse, die sich abgemeldet hat, wird nicht wieder hinzugefügt; eine, die schon Kontakt ist, bleibt, wie sie ist; eine Anmeldung, die auf ihre Bestätigung wartet, wird zum Kontakt. Die Antwort zählt, was hinzugefügt wurde, was schon da war und was sich abgemeldet hatte, und nennt die Zeilen ohne brauchbare Adresse. Ein Import ist eine Transaktion (alles oder nichts) und lässt sich wiederholen: Eine größere Datei wird in Teilen importiert. Grenzwerte: `pro.newsletter.import_rows` (Vorgabe 20 000) und die Größe eines Imports (`pro.newsletter.import_kb`, Vorgabe 10 MB, höchstens, was die Administration für Anfragen an Plugins erlaubt, `core.plugins.sdk_body_max_kb`).

Der Export liefert die aktiven Kontakte als CSV mit dem Nachweis jeder Einwilligung (`source`, `consent`, `added_at`, `confirmed_at` und bei einer Anmeldung die Seite des Bausteins, `page_title` und `page_path`, so wie die Person sie sah) und zuletzt die Sprache (`language`), damit sich die Datei wieder importieren lässt; ein Name, der wie eine Formel beginnt, bekommt ein vorangestelltes `'`, damit eine Tabellenkalkulation sie nicht ausführt. Jeder Import und Export steht im Audit-Protokoll.

## In der Seite des Newsletters
Die Seite eines neuen Newsletters endet mit dem Baustein *Den Newsletter verwalten*. Wer ein Recht auf den Newsletter hat, sieht dort live: die Zahl der Kontakte, die 50 neuesten mit je einem Knopf zum Entfernen und das Formular zum Hinzufügen (*Kontakte verwalten*); die Entwürfe mit ihren Formularen, einem Test an sich selbst und dem Löschen (*Ausgaben schreiben*) und dem Verschicken (*Ausgaben verschicken*), das Formular für eine neue Ausgabe und die verschickten Ausgaben. Alle anderen Lesenden sehen nur einen kurzen Hinweis, nie Kontakte oder Ausgaben. Formulare und Knöpfe nennen den Newsletter in ihren params; das Wiki setzt ihn in den Pfad der Aktion und prüft dort das Recht erneut. Bearbeitende können den Baustein in der Seite verschieben.

## Sprachen
Jeder Kontakt hat eine Sprache: die beim Hinzufügen oder Importieren angegebene, bei einer Anmeldung die Sprache der Seite, bei Personen, Gruppen und Rollen des Wikis die Sprache, die die Person im Wiki gewählt hat (bei jeder Ausgabe neu übernommen). Leer heißt: die Standardsprache des Wikis. Eine als Seite geschriebene Ausgabe geht in der Fassung der Seite in der Sprache des Kontakts hinaus (auch in ihrer Grundsprache: `de` für `de-AT`), sonst in der Originalsprache der Seite; bei der Standardsprache in der Fassung, die das Wiki für sie zeigt. Eine Übersetzung, die älter als das Original ist, geht nur hinaus, wenn die sendende Person es bestätigt (eine Übersetzung kann zuerst geschrieben worden sein): Die Prüfung vor dem Verschicken nennt sie, *send* antwortet dann mit `409`, und *send-outdated* (im Baustein ein Kästchen zum Bestätigen) verschickt sie so, wie sie ist; der Audit-Eintrag nennt sie. Die eigenen Worte des Plugins in der E-Mail (die Zeile zum Abmelden) sind Deutsch für Deutsch, sonst Englisch. Der Audit-Eintrag des Verschickens nennt die Version, die in jeder Sprache hinausging. Eine als Text geschriebene Ausgabe geht so hinaus, wie sie ist.

## Personen, Gruppen und Rollen des Wikis
Neben den Kontakten geht ein Newsletter an Personen, Gruppen und Rollen des Wikis, die jemand mit *Kontakte verwalten* gewählt hat (eine Person über E-Mail-Adresse oder Benutzernamen, eine Gruppe oder Rolle über ihren Namen, so wie er sie sehen darf): `GET`, `POST newsletters/{id}/audience`, `DELETE newsletters/{id}/audience/{art}/{id}`, auch im Baustein *Den Newsletter verwalten*. Beim Verschicken einer Ausgabe werden die Adressen dieser Personen, der Gruppenmitglieder und der Personen mit den Rollen (direkt oder über eine Gruppe), so wie die sendende Person sie sehen darf, Kontakte mit der Quelle `wiki` und dem Anzeigenamen als Name; eine Adresse, die sich abgemeldet hat, bleibt draußen. Das Plugin braucht die Freigaben `users.read`, `groups.read`, `roles.read` und `emails.read`; die Mitglieder einer Gruppe brauchen `core.groups.manage` der sendenden Person, die Personen mit einer Rolle `core.roles.manage`.

## Anmelden (Double-Opt-in)
Der Baustein *Newsletter-Anmeldung* (in der Gruppe *Formulare*) kann auf jeder Seite stehen, auch für Gäste; seine Einstellung ist der Newsletter, gewählt mit Namen aus den Newslettern, die Sie verwalten (das Wiki prüft das beim Speichern der Seite erneut). Das Wiki zeichnet das Formular (E-Mail-Adresse, Name auf Wunsch, Einwilligung), prüft die Felder und begrenzt die Versuche. Die Adresse bekommt eine E-Mail mit einem Link zur Bestätigungsseite des Wikis; erst der Knopf dort macht sie zum Kontakt. Das Öffnen des Links ändert nichts, so bestätigen E-Mail-Programme, die Links öffnen, nicht von selbst. Eine Anmeldung, die nicht rechtzeitig bestätigt wird, wird mit ihrer Adresse gelöscht (Aufgabe `pending-cleanup`, jede Stunde). Die Antworten verraten nie, ob eine Adresse schon ein Kontakt ist.

Eine Anmeldung wird nur für einen Newsletter angenommen, den das Plugin kennt: angelegt mit seiner Aktion oder einmal von jemandem mit einem Recht darauf genutzt.

**Rechtliche Hinweise je Baustein (freiwillig):** worum es im Newsletter geht und wie oft er kommt (unter dem Titel), ein eigener Text der Einwilligung (statt der Vorgabe), ein Hinweis zum Datenschutz und ein Link zur Datenschutzerklärung (über dem Knopf). Leer gelassen, zeigt der Baustein nichts davon, zum Beispiel bei internen News, deren Kontakte die Verwaltung hinzufügt. Jeder Kontakt behält die Fassung des Einwilligungstexts, dem er zugestimmt hat; ein eigener Text wird einmal gespeichert, und die Liste der Kontakte nennt ihn (`consent_texts`), dazu, wie die Einwilligung gegeben wurde (`source`) und wann sie bestätigt wurde (`confirmed_at`).

**Einstellungen:** Wer den Newsletter verwaltet, legt fest (`GET`, `PUT newsletters/{id}/settings`, auch im Baustein *Den Newsletter verwalten*, der die Nummer des Newsletters für den Anmelde-Baustein zeigt; ein weggelassenes Feld bleibt, wie es ist):
- `footer`, zum Beispiel das Impressum. Sie beendet jede Ausgabe, jeden Test und jede E-Mail einer Anmeldung; die E-Mail mit dem Link enthält sonst nur die Bestätigung und ihren Link.
- `name_fallback`, den Namen für `{{person.display_name}}` bei einem Kontakt ohne Namen.
- `welcome_subject` und `welcome_body` (beide oder keines): die Willkommens-E-Mail an jeden Kontakt, der die Anmeldung bestätigt, mit `{{person.display_name}}` und `{{person.email}}`. Ist E-Mail an andere Adressen nicht mehr erlaubt, funktioniert die Bestätigung trotzdem, und die Willkommens-E-Mail entfällt.
- `text_only`: Die Ausgaben sind reiner Text (*Neue Ausgabe* legt eine Text-Ausgabe an); siehe *Eine Ausgabe als Seite*.
- `web_link`: Eine als Seite geschriebene Ausgabe beginnt mit dem Link *Im Browser ansehen* zu ihrer Seite, in der Fassung der Sprache der E-Mail (auch in einem Test). Nur sinnvoll, wo die Empfänger die Seite sehen dürfen, zum Beispiel in einer öffentlichen Kategorie; das Wiki prüft die Rechte, wenn der Link geöffnet wird.

| Aktion | Route | Wer |
|---|---|---|
| Anmelden (das öffentliche Formular) | `POST signups/{id}` | alle, über den Baustein |
| Bestätigen (der Knopf der Bestätigungsseite) | `POST signup-confirmations` mit `token` | alle mit dem Link |

## Noch nicht
Geplante Ausgaben und Statistik kommen in späteren Schritten.

## Tests
`tests/pro/test.sh pro` (Prüfungen, Einheitstests, `ewiki-plugin test`) und `tests/pro/wiki.sh pro` (das Plugin in einem echten Wiki, `wiki_test.go`).
