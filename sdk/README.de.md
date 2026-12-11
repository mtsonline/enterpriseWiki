# Enterprise Wiki – Plugin-SDK

> English version: [README.md](README.md)

**Stand: im Aufbau (Vorschau).** Der Vertrag liegt als **Entwurf zur Durchsicht** vor:
[`proto/ewiki/plugin/v1`](proto/ewiki/plugin/v1) (Dienste `Host` und `Plugin`, das Manifest und das Aktionsregister),
mit Beispielen in [`proto/examples`](proto/examples). Vor SDK 1.0 ist daran nichts stabil.

Was es bisher gibt (Phase P3a):

- den Go-Code des Vertrags, erzeugt mit `go run ./tools/protogen` (ohne protoc; `-check` sagt, ob er aktuell ist);
- [`plugin`](plugin): `plugin.Serve` betreibt ein in Go geschriebenes Plugin. Der Wirt startet das Programm des Plugins
  und schreibt ihm eine JSON-Zeile auf die Standardeingabe: das einmalige Startgeheimnis und zwei Unix-Sockets (den des
  Wirts und den des Plugins). Das Plugin weist das Geheimnis in `Host.Hello` nach und bekommt eine Sitzung, die jeder
  Aufruf in beide Richtungen mitträgt. Schließt der Wirt die Standardeingabe, beendet sich das Plugin;
- `plugin.ServeHTTP` beantwortet die Aktionen des Plugins mit einem gewöhnlichen `http.Handler`; `plugin.Call` liefert
  Person und Aufruf-Token der Anfrage, und mit `plugin.ForCall` handeln Aufrufe an den Wirt für diese Person;
- die Grundaufrufe an den Wirt (`Host.CheckPermission(s)`, `GetSettings`, `GetLicense`, `Status`, `Translate`): mit
  Aufruf-Token handeln sie für diese Person (nur im Rahmen der für das Plugin bestätigten Rechte), ohne Token für das
  eigene Konto des Plugins. Ein Plugin kann nur nach Rechten des Kerns (`core.…`) und eigenen (`<plugin-id>.…`)
  fragen; ein unbekanntes oder abgelaufenes Aufruf-Token wird abgelehnt, nie als Plugin-Konto behandelt;
- die Abschottung: Der Wirt schließt jedes Plugin mit Linux Landlock ein. Ein Plugin darf nur in seinem eigenen
  Verzeichnis lesen und schreiben (Arbeitsverzeichnis, `HOME` und `TMPDIR`), Programme in den Programmverzeichnissen
  des Systems lesen und ausführen, die Zertifikate und Zeitzonen-Daten in `/etc` lesen und `/dev/null` sowie die
  Zufallsgeräte nutzen. Ein seccomp-Filter ergänzt auf jedem Kernel: nur
  Unix-Sockets (kein TCP, kein UDP), Signale nur an das Plugin selbst, kein ptrace, kein io_uring;
- ausgehende Verbindungen: `Host.HTTPClient` geht über den Proxy des Wirts. Er lässt nur Ziele durch, die die
  Administration bestätigt hat (`net:<host>[:<port>]` im Manifest; ohne Port nur 443). HTTPS läuft durch einen Tunnel,
  der Wirt sieht den Inhalt nie; einfaches HTTP wird weitergereicht. Der Wirt löst Namen selbst auf und lehnt interne
  Adressen ab, außer die Administration hat sie erlaubt;
- `manifest.Load` liest `plugin.yaml` und prüft es wie der Wirt: keine unbekannten Felder, jeder Name im Namensraum
  des Plugins, Pfade von Aktionen nur unterhalb des API-Teils des Plugins, bekannte Freigaben, gültige Schemas;
- [`examples/hello`](examples/hello): das kleinste Plugin, mit seinen Aktionen: `GET greeting` für alle Angemeldeten und
  `POST echo` mit eigenem Recht und einem Inhalt, den der Wirt nach dem Schema in `plugin.yaml` prüft; eine Notiz zeigt
  die anderen Methoden (`PUT`, `PATCH`, `DELETE note`). `GET categories/{category}/summary` und
  `GET elements/{element}/summary` brauchen sein Recht auf dieser Kategorie oder diesem Element (`category_param` im
  Manifest); der Wirt prüft es, und das Plugin fragt den Wirt nach einem weiteren Recht dort. `POST forget` ist eine
  kritische Aktion (`safety.recent_sign_in`): Der Wirt lässt sie nur nach einer frischen Anmeldung durch, nie mit einem
  API-Schlüssel. Seine Einstellungen zeigen `Host.GetSettings`,
  `ValidateSettings` und `SettingsChanged`: Der Wirt prüft das Schema, das Plugin seine eigene Regel.

Um ein Plugin in einem Wiki zu betreiben, bevor es Pakete gibt, nutzen Sie den Entwicklungsmodus: Tragen Sie das
Programm und seine `plugin.yaml` in `plugins.sdk_dev` der `config.yaml` des Wikis ein (siehe die Admin-Doku zu
Plugins). Die Administration zeigt das Plugin dann an und bietet ein Formular, um seine Aktionen auszuprobieren;
`ewiki plugin sdk call` tut dasselbe auf der Kommandozeile.

Ein Plugin kommt als Paket (`.ewp`) in ein Wiki: gebaut und signiert mit `ewiki-plugin`, installiert unter
*Administration → Plugins* oder mit `ewiki plugin sdk install` (siehe die Admin-Doku zu Plugins).

## Ein neues Plugin: `ewiki-plugin`

Das Werkzeug des SDK läuft ohne Wiki. Das SDK ist noch nicht als Modul veröffentlicht: Bauen Sie das Werkzeug aus
einem Checkout (`cd sdk && go build -o /usr/local/bin/ewiki-plugin ./cmd/ewiki-plugin`) und lassen Sie neue Plugins
auf den Checkout zeigen:

```sh
ewiki-plugin new --sdk PFAD/ZU/sdk acme.timesheet   # baut, besteht lint und seine Tests
cd acme.timesheet && go mod tidy && go test ./...
ewiki-plugin lint .                       # prüft wie das Wiki und nach den Regeln des Projekts
ewiki-plugin test .                       # startet es wie das Wiki
mkdir -p dist/bin/linux-amd64 && cp plugin.yaml dist/
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o dist/bin/linux-amd64/acme.timesheet .
ewiki-plugin pack dist acme.timesheet.ewp
ewiki-plugin sign acme.timesheet.ewp IHR.key    # den Schlüssel macht ewiki-plugin keygen IHR
```

- `new` schreibt `plugin.yaml`, `main.go` mit einer ersten Aktion, `main_test.go`, `go.mod` und eine `README.md`. Es
  schreibt nie in einen Ordner, der nicht leer ist. `--sdk ORDNER` nutzt eine lokale Kopie des SDK.
- `lint` liest `plugin.yaml` genau wie das Wiki und prüft dazu die Regeln des Projekts: jeder Text auf Englisch und
  Deutsch (auch die Titel der Einstellungen), eine freizügige Lizenz, Migrationen ohne Lücke nummeriert und nur mit
  eigener Datenbank, kein Schlüssel und kein Token im Ordner, `gofmt` und `go vet`. Texte und Lizenz sind bei fremden
  Plugins Warnungen; `--strict` macht sie zu Fehlern.
- `test` baut das Plugin und startet es wie das Wiki: Handschlag mit der SHA-256 von `plugin.yaml`, `Start`, `Ping`,
  jede `GET`-Aktion ohne Parameter als angemeldete Person (Status und Antwort-Schema wie im Manifest), `Stop` und das
  Ende des Prozesses, wenn seine Standardeingabe schließt. Das Paket `plugintest` macht dasselbe in den eigenen
  Go-Tests des Plugins.

Das SDK wird die stabile Schnittstelle für Plugins, die als eigener, abgeschotteter Prozess neben Enterprise Wiki
laufen: ein versionierter Vertrag (`ewiki.plugin.v1`, Protobuf über gRPC auf einem Unix-Socket), signierte Pakete,
Rechte, denen der Admin bei der Installation zustimmt, und eine lange Stabilitätszusage je Hauptversion.

Bis es so weit ist, sind Plugins **Core-Plugins**: Sie werden mit dem Wiki kompiliert und nutzen `internal/coreplugin`.
Diese Schnittstelle ändert sich mit dem Kern (siehe [docs/de/developer/plugins.md](../docs/de/developer/plugins.md)).

## Lizenz

Anders als der Rest des Repositorys steht dieses Verzeichnis unter der
[Apache License, Version 2.0](LICENSE), damit Plugins anderer Anbieter unter eigener Lizenz entstehen können.
