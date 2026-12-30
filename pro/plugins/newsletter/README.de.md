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
| Kontakt hinzufügen | `POST newsletters/{id}/contacts` mit `address`, `name`, `consent: true` | Kontakte verwalten |
| Kontakt entfernen | `DELETE newsletters/{id}/contacts/{contact}` | Kontakte verwalten |
| Ausgaben | `GET newsletters/{id}/issues` | Ausgaben schreiben |
| Neuer Entwurf | `POST newsletters/{id}/issues` mit `subject`, `body` | Ausgaben schreiben |
| Entwurf ändern oder löschen | `PUT`, `DELETE newsletters/{id}/issues/{issue}` | Ausgaben schreiben |
| Test an sich selbst | `POST newsletters/{id}/issues/{issue}/test` | Ausgaben schreiben |
| Verschicken | `POST newsletters/{id}/issues/{issue}/send` | Ausgaben verschicken |

Wer einen Kontakt hinzufügt, bestätigt, dass er dem Empfang zugestimmt hat. Dieselbe Adresse ist ein Kontakt. Eine verschickte Ausgabe ändert sich nie und lässt sich nicht löschen. Das Verschicken legt jeden Kontakt in einer Transaktion in den Postausgang des Wikis: alle oder keiner.

## Administration
- **Listenmail:** Zum Verschicken braucht das Plugin *Listenmail an Abonnenten* (*Administration → Plugins*); bis dahin antwortet das Verschicken mit `403`, und nichts geht hinaus.
- **Grenzwert:** `pro.newsletter.recipients` (Vorgabe 10 000) begrenzt die Kontakte, die eine Ausgabe erreichen darf; ein größerer Newsletter wird abgelehnt, bevor etwas verschickt wird.
- **Datenschutz:** Es wird keine IP-Adresse gespeichert. Ein Kontakt, der sich abmeldet oder entfernt wird, behält nur einen Hash seiner Adresse. Das Plugin gibt seine Daten an (`personal_data`) und beantwortet Auskunft und Löschung des Wikis für eine Person.

## In der Seite des Newsletters
Die Seite eines neuen Newsletters endet mit dem Baustein *Den Newsletter verwalten*. Wer ein Recht auf den Newsletter hat, sieht dort live: die Zahl der Kontakte, die 50 neuesten mit je einem Knopf zum Entfernen und das Formular zum Hinzufügen (*Kontakte verwalten*); die Entwürfe mit ihren Formularen, einem Test an sich selbst und dem Löschen (*Ausgaben schreiben*) und dem Verschicken (*Ausgaben verschicken*), das Formular für eine neue Ausgabe und die verschickten Ausgaben. Alle anderen Lesenden sehen nur einen kurzen Hinweis, nie Kontakte oder Ausgaben. Formulare und Knöpfe nennen den Newsletter in ihren params; das Wiki setzt ihn in den Pfad der Aktion und prüft dort das Recht erneut. Bearbeitende können den Baustein in der Seite verschieben.

## Noch nicht
Als Nächstes kommt der Anmelde-Baustein für Gäste mit Double-Opt-in. Import, Vorlagen, geplante Ausgaben und Statistik kommen in späteren Schritten.

## Tests
`tests/pro/test.sh pro` (Prüfungen, Einheitstests, `ewiki-plugin test`) und `tests/pro/wiki.sh pro` (das Plugin in einem echten Wiki, `wiki_test.go`).
