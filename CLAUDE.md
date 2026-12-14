# Regeln für die Arbeit am Enterprise Wiki

Diese Datei gilt für alle, die am Repository arbeiten: Menschen und KI-Agenten. `AGENTS.md` verweist hierher, es gibt nur diese eine Quelle. Änderungen an dieser Datei brauchen die Freigabe des Projektinhabers.

Enterprise Wiki ist eine sichere und flexible Alternative für herkömmliche Enterprise-Wikis und CMS-Systeme: ein einzelnes Go-Programm (`ewiki`), PostgreSQL, Frontend in TypeScript. Überblick: `README.de.md`, Aufbau: `docs/de/developer/architecture.md`, wo was steht: `docs/de/developer/code-guide.md`. Englische Fassung dieser Datei: `CLAUDE.en.md`; maßgeblich ist diese deutsche Fassung.

## 1. Grundsätze

Bei jedem Konflikt gilt diese Reihenfolge: Sicherheit, kein Datenverlust, Stabilität, Barrierefreiheit, Geschwindigkeit, Komfort.

- **Sicherheit zuerst. Lücken sind tabu.** Jede Eingabe ist feindlich, bis sie geprüft ist. Rechte werden im Server geprüft, nie nur in der Oberfläche. Ansicht als andere Person (`--as`) zeigt nie mehr, als die Rechte des angemeldeten Benutzers erlauben.
- **Kein Datenverlust.** Nichts, was jemand eingegeben hat, geht verloren, auch nicht bei Überlast, Abbruch oder Absturz.
- **Folgen in derselben Transaktion.** Was aus einer Änderung folgt (Benachrichtigung, E-Mail, Warteschlangen-Eintrag), wird mit ihr in derselben Transaktion gespeichert (`Notify.SendQ`, `Mail.Enqueue`, `Content.OnChangeDurable`, `Content.TouchTx`). Folgearbeit muss Wiederholungen vertragen.
- **Jede Funktion auf allen Wegen:** API, CLI und Oberfläche. **Alle** CLI-Befehle gehen über den API-Weg (`serveInProcess`), damit Rechte, Prüfungen und Audit dieselben sind. Ausnahmen nur mit dokumentierter Genehmigung des Projektinhabers; die genehmigten stehen in `internal/cli/direct_test.go`.
- **Barrierefreiheit** nach der jeweils aktuellen WCAG-Version, Stufe AA (Stand 13.11.2026: WCAG 2.2), in jeder Ansicht; geprüft mit axe in den Browser-Tests.
- **Schnell:** keine Abfragen in Schleifen, Grenzwerte für alles, was wachsen kann. Grenzwerte gehören in die Experteneinstellungen (`limits`), Plugins melden ihre im Manifest an.
- **Modular:** Funktionen außerhalb des Kerns sind Plugins. **Core-Plugins** werden mitkompiliert, laufen im Wiki-Prozess und dürfen interne Pakete nutzen (`internal/coreplugin`, `@ewiki/coreplugin`); diese Schnittstelle hat keine Stabilitätszusage. **SDK-Plugins** laufen als eigener, abgeschotteter Prozess und nutzen nur das stabile SDK (`sdk/`, eigenes Go-Modul unter Apache-2.0, im Aufbau).
- **Pro** (Festlegung des Projektinhabers vom 13.12.2026): Pro-Plugins liegen in `pro/`, je Plugin `pro/plugins/<id>/` mit eigenem Go-Modul. Sie sind SDK-Plugins und nutzen nur `sdk/`, nie den Kern; der Kern nutzt nie etwas aus `pro/` und kompiliert es nie mit. Die CI prüft beides (`go run ./tools/procheck`). `pro/` ist quelloffen, aber nicht Open Source, und steht unter eigener Lizenz (`pro/LICENSE`). Für Beiträge dort gilt dieselbe CLA.
- **Ehrlich:** Was die Oberfläche zeigt oder die Dokumentation beschreibt, existiert und funktioniert so, wie man es erwartet. Keine Simulationen, keine Attrappen, keine Ankündigungen als Funktion.
- **Fremde Produktnamen:** Namen von Konkurrenzprodukten stehen nur in Import-Funktionen für das jeweilige System, deren Tests und Abdeckungsvergleichen, sonst nirgends. Namen von Systemen, die das Wiki anbindet (zum Beispiel Office-Server, Anmeldeanbieter, Verzeichnisdienste, Chat-Dienste), sind erlaubt.
- **Namensräume:** Alles, was ein Plugin anmeldet (Routen, Rechte, Einstellungen, Ereignisse, Aktionen), trägt seine Plugin-ID; Instanzen heißen `plugin-id/instanz-id`; `core.` ist dem Kern vorbehalten.
- **Geheimnisse:** Vorgabe `plain`. Verschlüsselung ist immer wählbar, nie Pflicht.
- **Konfiguration** (Festlegung des Projektinhabers vom 05.12.2026, ersetzt die vom 13.11.2026): Alles, was sich in der Oberfläche ändern lässt, liegt in der Datenbank, im Einzelbetrieb wie im Cluster. `config.yaml` gilt immer und enthält den Start (Datenbank, Adressen, Pfade, Tresor), die Freischaltungen, die ein Administrator-Konto allein nicht vornehmen darf (z. B. `plugins.macros`), und optionale Festwerte; diese sind in der Oberfläche gesperrt („in config.yaml festgelegt“). Oberfläche, API und Plugins schreiben `config.yaml` nie. Export und Import nutzen eine eigene Einstellungsdatei (`kind: settings`), Geheimnisse darin nur als Platzhalter.

## 2. Abhängigkeiten und Lizenzen

- Immer die neueste stabile Version. Renovate aktualisiert; die CI scheitert, wenn ein Update länger als 7 Tage offen ist.
- Alles, was ausgeliefert wird, außer dem Code in `pro/` selbst, steht unter einer freizügigen Lizenz (auch die Abhängigkeiten der Pro-Plugins): MIT, MIT-0, BSD, 0BSD, Apache-2.0, ISC, Zlib, Unlicense, CC0, BlueOak-1.0.0, Python-2.0, BSL-1.0 (0BSD, MIT-0, BlueOak-1.0.0, Python-2.0 und BSL-1.0: Freigabe des Projektinhabers vom 11.12.2026), für Daten, Bilder und Icons auch CC-BY-4.0 mit Namensnennung in den Hinweisen (Freigabe vom 11.12.2026), für Daten auch Unicode-3.0 (Freigabe des Projektinhabers vom 22.11.2026, z. B. Emoji-Namen aus Unicode CLDR), für den PKCS#11-Header des Hilfsprogramms `ewiki-pkcs11` auch die freizügige Lizenz des p11-kit-Headers (Hinweis bleibt erhalten; Freigabe des Projektinhabers vom 06.12.2026), für `pg_dump` in den Docker-Images (Sicherungen) auch die PostgreSQL License (Freigabe des Projektinhabers vom 09.12.2026). Das gilt auch für Schriften, Bilder und Icons; Schriften stehen unter OFL-1.1 oder einer der genannten Lizenzen. Schriften werden selbst ausgeliefert, nie von fremden Servern geladen. Bei OFL-Schriften mit reserviertem Namen vor dem Verkleinern oder Umwandeln prüfen, ob sie umbenannt werden müssen. Werkzeuge, die nur beim Bauen oder Testen laufen und nicht ausgeliefert werden, sind davon ausgenommen. `go run ./tools/notices -check` prüft die Go-Module.
- Neue Bibliotheken nur mit Begründung im Pull Request und im Plan; Pflegezustand vorher prüfen. Freizügige, gut gepflegte Bibliotheken dürfen so ohne Rückfrage aufgenommen werden (Festlegung des Projektinhabers vom 11.12.2026). Lieber die Go-Standardbibliothek.
- **Patente werden nicht verletzt.** Nur Verfahren und Bibliotheken mit bekannter Patentlage verwenden, bevorzugt Normen mit lizenzfreien Zusagen (z. B. NIST-Verfahren, IETF-Normen ohne einschränkende IPR-Erklärungen; die IPR-Datenbank der IETF prüfen). Bei Zweifeln vorher melden statt einbauen. Vor dem ersten Release prüft eine Patentanwältin oder ein Patentanwalt die Kernbereiche.

## 3. Arbeitsweise im Repository

- `main` ist geschützt und immer lauffähig. Gearbeitet wird auf einem Branch; jede Änderung kommt per Pull Request.
- **Gemerged wird nur mit grünem Precheck und grüner CI.** Ein Pull Request mit freigegebenen Aufgaben wird gemergt, sobald beides grün ist, ohne auf eine weitere Freigabe zu warten (Festlegung des Projektinhabers vom 11.12.2026). Abhängigkeits-Updates von Renovate werden automatisch gemergt, wenn alle Pflicht-Checks grün sind.
- Je Aufgabe genau ein Branch und eine Sitzung. Vor Beginn `main` holen. Nichts aus späteren, noch nicht freigegebenen Schritten vorziehen.
- **Immer nur ein offener Pull Request** (Festlegung des Projektinhabers vom 26.11.2026): `main` verlangt einen aktuellen Stand. Jeder Merge zwingt sonst alle anderen offenen Pull Requests, neu auf `main` aufzusetzen und die ganze CI zu wiederholen. Weitere fertige Branches warten als Branch auf GitHub, ohne Pull Request: Jeder Branch wird gleich nach dem Commit gepusht, damit nichts verloren geht, wenn eine Arbeitsumgebung wegfällt (Festlegung des Projektinhabers vom 01.12.2026). Gemergte Branches werden gelöscht. Ist der offene Pull Request gemergt, kommt `main` in den nächsten Branch, der Precheck läuft, und erst dann wird dessen Pull Request geöffnet. Ausnahme: Abhängigkeits-Updates von Renovate.
- **Sammel-Pull-Request** (Festlegung des Projektinhabers vom 10.12.2026, spart Zeit: ein Precheck und eine CI statt einer je Branch): Mehrere fertige Branches dürfen in einem Sammel-Branch zusammengeführt, gemeinsam geprüft und als ein Pull Request gemergt werden, mit Merge-Commit statt Squash, damit jede Aufgabe in `main` einzeln sichtbar und rücknehmbar bleibt. Jede Aufgabe behält ihren Branch; ein gefundener Fehler wird im Ursprungs-Branch behoben und neu eingemergt, ein Fehler erst aus dem Zusammenspiel im Sammel-Branch mit eindeutiger Commit-Nachricht. Der Pull Request nennt jeden enthaltenen Branch mit seiner Beschreibung. Ein Branch, der auf eine Entscheidung wartet, kommt nicht hinein.
- Widersprüche zwischen Code, Dokumentation und Plänen sofort melden statt still entscheiden. Verbesserungsideen ebenso.
- **Kein Stillstand** (Festlegung des Projektinhabers vom 11.12.2026): Wartet eine Aufgabe auf eine Antwort, geht die Arbeit mit dem nächsten freigegebenen Punkt aus Roadmap und offenen Punkten weiter. Die Reihenfolge darf angepasst werden, wenn eine andere mehr Sinn ergibt; das wird im Fortschritt notiert.
- Beiträge von KI-Agenten werden offen gekennzeichnet (Co-Author-Zeile im Commit, Hinweis im Pull Request).
- Commit-Nachrichten auf Englisch, kurz, im Imperativ oder als Zusammenfassung der Funktion.
- Pull Requests nutzen die Vorlage (`.github/pull_request_template.md`) einschließlich CLA.

## 4. Jede Funktion ist erst fertig mit

1. API, CLI und Oberfläche.
2. Tests: Go-Tests (Einheit und API-Integration), Browser-Test für den Ablauf in der Oberfläche.
3. Übersetzungen Deutsch und Englisch (`TestLocaleParity` prüft, dass keine fehlt), auch die Fehlermeldungen des Servers (`internal/apperr/locales`, geprüft von `go test ./internal/apperr`).
4. Dokumentation auf Deutsch und Englisch: API-Referenz für Routen, Benutzer-Anleitung, Admin-Doku für Betrieb und Sicherheit, Roadmap.
5. Demo-Inhalt, wo die Funktion etwas zeigt.
6. Jede Route trägt eine Aktions-ID nach der Namensraum-Regel als Kommentar (Vorbereitung für das Aktionsregister); bestehende Routen werden nachgezogen.

### Datenbank

- **Bis zum ersten Release:** neue Spalten und Tabellen direkt in die `0001`-Dateien (`internal/db/migrations/…/0001_*.sql`); keine Migrationen für alte Stände.
- **Tabellen so bauen, dass später möglichst wenige Änderungen nötig sind:** feste Spalten für das, was Indizes oder Prüfregeln braucht; Zusatzdaten (z. B. von Plugins) als JSON. Plugins haben eigene Tabellen und eigene Migrationen.
- **Ab dem ersten Release:** nötige Migrationen laufen automatisch beim Start, nur vorwärts, mit Sicherung vorher. Die CI testet das Upgrade von jeder veröffentlichten Version. Was ersetzt wird, wird frühestens in der folgenden Version gelöscht, weil im Cluster alte und neue Knoten kurz gleichzeitig laufen. Kein Zurück auf ältere Versionen; dafür gibt es die Sicherung.

## 5. Tests

- **Jede Funktion wird in echter Funktion getestet.** Nachgebaute Gegenstellen für Fremdsysteme gibt es nur in Tests, und zusätzlich zu Läufen gegen echte Testsysteme. Tests prüfen ganze Abläufe, zum Beispiel: ein Workflow wird gestartet, entschieden und abgeschlossen; die Anmeldung läuft auch mit Passkey. Das sind Beispiele, keine abschließende Liste.
- Tests laufen mit den neuesten stabilen Versionen von Go, Node.js und PostgreSQL, lokal wie in der CI.
- Tests sind unabhängig und deterministisch: keine festen Wartezeiten, kein Verlass auf Reihenfolge oder Uhrzeit, wo es sich vermeiden lässt. Die CI läuft mit Race-Detector.
- Jede API-Route wird von der Oberfläche oder einem dokumentierten Skript genutzt (`checkRouteCoverage` in `internal/server/integration_test.go`). Ausnahmen dort nur für Aufrufe von außen (Anmeldeanbieter, SCIM, Office-Server).
- Ein behobener Fehler bekommt einen Test, der ihn wieder finden würde.
- Kein Bedienelement wird von einem anderen Element verdeckt (Überdeckungsprüfung in den Browser-Tests); Bilder reservieren ihre Größe vor dem Laden (`imgsize.test.ts`).

## 6. Befehle

Vor jedem Pull Request: `scripts/precheck.sh` (schnelle Prüfungen zuerst, dann Go- und Browser-Tests wie in der CI, nebeneinander und je mit eigener Datenbank). Teile: `fast`, `go`, `e2e`, `a11y`, `security`, `docker`, `all`. Am Ende jeden fehlgeschlagenen Teil ansehen. Die einzelnen Befehle:

```bash
scripts/precheck.sh                     # fast + go + e2e; Protokolle je Teil in /tmp/ewiki-precheck.*
./scripts/build.sh                      # Frontend und Programm bauen (bin/ewiki)
gofmt -l .                              # muss leer sein
go vet ./...
go run ./tools/genplugins               # nach neuen oder entfernten Plugins; Ergebnis committen
go run ./tools/notices -check           # Lizenzen der Go-Module
go run ./tools/docscheck                # Doku Deutsch und Englisch vollständig, Links gültig, genannte Bezeichner existieren
go run ./tools/traps                    # Fallen-Tests: absichtlich eingebaute Fehler müssen die Tests rot machen
(cd sdk && go run ./tools/protocheck)   # Plugin-Vertrag übersetzt; Aktionsregister und Manifeste passen dazu

# Go-Tests; mit Datenbank auch die API-Integrationstests
EWIKI_TEST_DATABASE_URL=postgres://USER:PASS@localhost:5432/DB?sslmode=disable go test -race ./...

# Sicherheit
scripts/govulncheck.sh
GOTOOLCHAIN="$(go env GOVERSION)" go run github.com/securego/gosec/v2/cmd/gosec@latest -quiet -exclude-generated -exclude-dir=web -conf .gosec.json ./...   # mit der Go-Version des Repositorys
(cd web && npm audit --audit-level=low)

# Frontend
cd web && npm run typecheck && npm run test:unit
(cd web && EWIKI_E2E_URL=http://localhost:8080 npm run test:a11y)   # schnelle Prüfung der Barrierefreiheit (axe, Überdeckung, 3 Breiten, hell/dunkel, breite Schrift; wenige Minuten), nach jeder Änderung an Layout, CSS oder Theme
EWIKI_E2E_URL=http://localhost:8080 EWIKI_E2E_REQUIRE_AXE=1 npm run test:e2e   # gegen ein frisch eingerichtetes Wiki

# Gesamtprüfung von außen (Funktion, Last, Pentest), immer beide Varianten
tests/qa/local.sh
EWIKI_QA_PROXY=caddy EWIKI_QA_WORK=/tmp/ewiki-qa-caddy tests/qa/local.sh
```

Die Browser-Tests bauen aufeinander auf und laufen nur vollständig. Vor einem Release laufen zusätzlich die Testroutine `tests/qa`, alle Sicherheitsprüfungen, die Fallen-Tests (`tools/traps`) und die unabhängige Prüfung durch einen Agenten ohne Entwicklungskontext.

## 7. Sauberer Code, ohne Warnungen

Build, `go vet`, gosec, Typprüfung und Tests laufen ohne Warnungen. Eine Ausnahme steht nur mit Begründung direkt an der Stelle (`// #nosec G… -- Grund`). Eine Übersicht aller Ausnahmen wird automatisch erzeugt; die CI prüft, dass sie aktuell ist (wird mit Phase 1 eingeführt).

Der Code ist aufgeräumt, auf dem Stand der Technik und für Menschen geschrieben (Festlegung des Projektinhabers vom 26.11.2026). Wer ihn zum ersten Mal liest, soll ihn verstehen und für vorbildlich halten:

- **Klare Namen und Aufbau:** Dateien, Typen und Funktionen heißen nach dem, was sie tun, nie nach Meilensteinen oder Reihenfolge (nicht `api_m6.go`, `part2.go`). Eine Funktion hat eine Aufgabe. Keine toten Reste, keine Doppelungen, kein auskommentierter Code.
- **Kommentare auf Englisch, einfach und nachvollziehbar:** Jedes Paket hat einen Paketkommentar, jede exportierte Funktion und jeder nicht offensichtliche Ablauf einen Kommentar. Kommentare erklären, warum etwas so ist und welche Regel gilt (Sicherheit, Grenzwert, Transaktion), nicht Zeile für Zeile, was der Code ohnehin sagt.
- **Entwickler-Leitfaden** (`docs/de/developer/code-guide.md`, `docs/en/developer/code-guide.md`): Für jede Funktion, jeden Bereich und jeden Ablauf steht dort, in welcher Datei er liegt und was dort geschieht. Wer neu ist oder einen Fehler sucht, findet so schnell die richtige Stelle. Wer Code anlegt, verschiebt oder umbenennt, zieht den Leitfaden im selben Pull Request nach. `go run ./tools/docscheck` prüft, dass jede dort verlinkte Datei existiert und jedes Paket und jedes Plugin vorkommt.

## 8. Was nie ins Repository gehört

- Berichte oder `pentest.json` mit offenen Schwachstellen (siehe `SECURITY.md`).
- Das Werkzeug zum Erzeugen von Lizenzschlüsseln und dessen Schlüssel.
- Persönliche Daten: echte E-Mail-Adressen, Passwörter, Tokens, Schlüssel. Beispiele nutzen `example.com`.
- Umgebungsspezifisches: lokale Pfade, private Startskripte.

Docker-Images werden vorerst nur privat veröffentlicht.

## 9. Sprache

- Oberfläche, Dokumentation und Anleitungen gibt es **immer auf Deutsch und Englisch**, vollständig und gleichwertig. Deutsch mit „Sie“. Kurze, klare Sätze, einfache Sprache. Die Vollständigkeit wird automatisch geprüft (`TestLocaleParity`, `go run ./tools/docscheck`).
- Ablage: `docs/de/…` und `docs/en/…` mit gleichen Dateinamen. Im Hauptverzeichnis ist die Datei ohne Sprachkürzel Englisch, die mit `.de` Deutsch (zum Beispiel `README.md` und `README.de.md`). Ausnahme: `CLAUDE.md` ist Deutsch, die Übersetzung heißt `CLAUDE.en.md`. Bei Rechtstexten (Lizenz, CLA) ist die deutsche Fassung verbindlich.
- Code, Bezeichner, Kommentare, Commit-Nachrichten: Englisch.

## 10. Planung

Entscheidungen und Pläne des Projekts führt der Projektinhaber außerhalb des Repositorys. Wer im Auftrag des Projektinhabers arbeitet, liest vor Beginn die aktuellen Entscheidungen und den Plan der jeweiligen Aufgabe und trägt Fortschritt und neue Entscheidungen dort nach. Diese Datei fasst die dauerhaft gültigen Regeln daraus zusammen.
