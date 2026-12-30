# Betrieb: Updates, Backup, CLI, Wartung

## Updates

### systemd-Installation

```bash
sudo /opt/enterprisewiki/scripts/update.sh            # auf das neueste Release-Tag (v*)
sudo /opt/enterprisewiki/scripts/update.sh --ref v7.1.0
sudo /opt/enterprisewiki/scripts/update.sh --plugins-off   # SDK-Plugins, die die Probe nicht bestehen, ausschalten statt anhalten
sudo /opt/enterprisewiki/scripts/update.sh --enable-timer   # wöchentlich automatisch (So 03:30 ± 1h)
```

Ablauf und Sicherheitsnetz:

1. neuen Stand holen (`git fetch --tags`), Ziel auschecken,
2. Frontend und Backend nach `bin/ewiki.new` bauen. Bei einem Fehler bleibt alles unverändert,
3. Selbsttest der neuen Binärdatei,
4. **Probe der installierten SDK-Plugins** mit der neuen Binärdatei: Jedes wird geprüft wie vor dem Installieren (seine Beispiele über API und Kommandozeile, in einer eigenen Datenbank; die Datenbank des Wikis wird nur gelesen). Besteht eines nicht, hält das Update an und die laufende Version bleibt (das Ergebnis in `backups/probe-*.json` und `.log`). Mit `--plugins-off` läuft das Update weiter, und diese Plugins werden nach dem Neustart ausgeschaltet; ihre Daten bleiben. Das neue Wiki hält das Ergebnis an jedem Paket fest (*Probe vor dem Update auf Version …* in der Liste der Pakete),
5. Datenbank-Backup mit `pg_dump` nach `backups/`, auch der eigenen Datenbanken von SDK-Plugins (je eine Datei),
6. Binärdatei tauschen (die alte bleibt als `bin/ewiki.prev`), Dienst neu starten,
7. Health-Check `/readyz`. Schlägt er fehl, werden alte Binärdatei und alter Quellstand **automatisch wiederhergestellt** und der Dienst neu gestartet.

Datenbank-Migrationen laufen beim Start automatisch, einmalig und in Transaktionen. Bei mehreren Instanzen verhindert eine Datenbank-Sperre parallele Migrationen. Migrationen fügen nur Strukturen hinzu, daher kann die vorige Version nach einem Rollback weiterlaufen. Für einen vollständigen Rückweg gibt es das Backup.

### Docker

```bash
docker compose up -d          # lädt das neueste Image und startet neu (Migrationen laufen automatisch)
```

Mit selbst gebautem Image (eigene Plugins): `git pull && docker compose -f docker-compose.build.yml up -d --build`.

### Datenbank einer älteren Entwicklungsfassung

Bis zum ersten Release kommen neue Tabellen und Spalten direkt in die ersten Schema-Dateien; Migrationen für ältere Entwicklungsstände gibt es nicht. Einer Datenbank aus so einem älteren Stand fehlen sie. Das Wiki startet dann nicht und schreibt ins Protokoll etwa „the database was created by an older development version of the wiki and lacks: table …, column …“. So läuft es nicht auf einem unvollständigen Schema, auf dem einzelne Aktionen mit einem Fehler 500 scheitern würden (zum Beispiel die Demo anlegen oder die Website zurücksetzen).

Das Wiki vergleicht das Schema nur, wenn sich die Schema-Dateien seit dem letzten Start geändert haben. Der Vergleich läuft in einem vorübergehenden Schema und hinterlässt nichts.

Was zu tun ist: eine neue, leere Datenbank anlegen. Sichern Sie vorher, was Sie noch brauchen (*Backup und Wiederherstellung*). Mit Docker:

```bash
docker compose down
mv data/postgres data/postgres.old      # aufheben, bis der neue Start klappt
docker compose up -d                    # legt Datenbank und Administrator (EWIKI_ADMIN_PASSWORD in .env) neu an
```

Mit systemd: die Datenbank neu anlegen (`dropdb`/`createdb` wie bei der Installation) und `ewiki setup` ausführen.

### Das Menü der Verwaltung

Die Verwaltung hat oben eine Leiste. Zuerst kommt *Übersicht*; sie ist die Startseite (`/app/admin`). Danach hat jeder Bereich eine Schaltfläche: Anmeldung, Personen und Rechte, Darstellung, Inhalte, Anbindungen, Sicherheit und Datenschutz, Betrieb und Erweiterungen für Plugins ohne Bereich. Eine Schaltfläche öffnet die Seiten ihres Bereichs als Menü über der Seite; die Seite selbst zeigt nur, was Sie gewählt haben. Escape schließt das Menü, die Pfeiltasten wandern durch die Leiste. Auf dem Handy ist die Leiste eine Schaltfläche, die die aktuelle Seite nennt; sie öffnet die Bereiche untereinander.

### Hinweis auf neue Versionen in der Übersicht

Die Startseite der Administration (*Administration → Übersicht*, `/app/admin`) zeigt, ob eine neue Version des Kerns erschienen ist, mit ihren Änderungen. Sicherheitsupdates sind hervorgehoben: Ihre Abschnitte `## Security` bzw. `## Sicherheit` aus den Release-Notes aller Versionen seit der installierten stehen zuerst (Regel für Release-Notes: [CONTRIBUTING.de.md](../../../CONTRIBUTING.de.md)).

Einen Knopf zum Einspielen gibt es bewusst nicht: Dafür bräuchte das Wiki Zugriff auf Docker, also Root-Rechte auf dem Server. Die Übersicht zeigt stattdessen den passenden Befehl:

| Installation | Befehl | Erkannt an |
|---|---|---|
| Docker mit dem fertigen Image | `docker compose pull` und `docker compose up -d` | `EWIKI_IMAGE_ORIGIN=published`, nur im veröffentlichten Image gesetzt |
| Docker mit selbst gebautem Image | `git pull && docker compose -f docker-compose.build.yml up -d --build` | `EWIKI_IMAGE_ORIGIN=self-built`, Vorgabe des `Dockerfile` |
| systemd | `sudo <Verzeichnis>/scripts/update.sh` | `EWIKI_INSTALL=systemd`, gesetzt von `scripts/install.sh` |

Fehlt das Merkmal (etwa bei einem älteren Image oder einer älteren systemd-Installation), zeigt die Übersicht alle Befehle mit ihrer Bezeichnung. Zum Update-Timer: Bei systemd spielt er, wenn eingeschaltet, sonntags zwischen 03:30 und 04:30 Uhr ein; ob er eingeschaltet ist, kann das Wiki nicht sehen. Unter Docker zeigt die Übersicht den nächsten Lauf des Update-Helfers (unten), wenn er sich kürzlich gemeldet hat, sonst die Befehle. Dieselben Angaben liefert `ewiki status` (`GET /api/v1/admin/status`).

### Docker: automatische Updates mit dem Update-Helfer

Das Wiki bekommt nie Zugriff auf Docker (das wäre Root auf dem Server). Neue Versionen spielt stattdessen ein Helfer auf dem Server ein: `scripts/update-docker.sh`. `./docker-setup.sh` fragt, ob er eingerichtet werden soll (Vorgabe ja, täglich um 03:30 Uhr).

```bash
scripts/update-docker.sh --enable-timer 03:30   # täglich; systemd mit Root/sudo, sonst crontab
scripts/update-docker.sh --enable-timer 03:30 --cron   # immer die crontab des Benutzers
scripts/update-docker.sh --disable-timer
scripts/update-docker.sh --status               # Timer, letzter Lauf, Meldung des Wikis
scripts/update-docker.sh --dry-run              # was ein Lauf täte, ohne Änderungen
scripts/update-docker.sh                        # jetzt einmal ausführen
```

So funktioniert es:

1. Einmal am Tag prüft das Wiki auf Updates (Job `updates.check`, abschaltbar mit `plugins.updates.check: false`). Gibt es ein neueres **veröffentlichtes Release** des Kerns, schreibt es `./data/wiki/update-available` (Version, Link, Sicherheitsupdate ja/nein); sonst entfernt es die Datei. Vorabversionen meldet es nie.
2. Der Helfer läuft täglich als der Benutzer, unter dem das Wiki läuft (`EWIKI_UID`). Ohne `update-available` tut er nichts. Er behandelt die Datei als nicht vertrauenswürdig: Er übernimmt nur eine Version der Form `1.2.3` und führt nichts daraus aus.
3. Bei einem selbst gebauten Image (`docker-compose.build.yml`) ändert er nichts und meldet das nur: Aktualisieren Sie es mit `git pull && docker compose -f docker-compose.build.yml up -d --build`.
4. Zuerst sichert er die Datenbank (`pg_dump` nach `./data/backups/before-update-*.dump`, die eigenen Datenbanken von SDK-Plugins je in eine Datei daneben; die neuesten 10 Sicherungen bleiben). Schlägt die Sicherung fehl, wird nichts aktualisiert.
5. Er prüft die installierten SDK-Plugins mit dem neuen Release, bevor sich etwas ändert. Dazu holt er das Image des Releases über sein Versions-Tag (zum Beispiel `7.6.0` oder `7.6.0-full`), damit das eingestellte Tag noch nicht weiterrückt, und lässt dessen Probe in einem eigenen Container laufen (`docker compose run --rm --no-deps wiki __ewiki-sdk-probe`). Besteht ein Plugin nicht, wird nichts aktualisiert; die Übersicht zeigt *Ein SDK-Plugin hat die Probe nicht bestanden*, die Einzelheiten stehen in `./data/backups/probe-*.log`. Aktualisieren oder entfernen Sie dieses Plugin; der nächste Lauf versucht es dann erneut.
6. Dann `docker compose pull wiki` und `docker compose up -d`; er wartet, bis das Wiki bereit ist, und vergleicht die Version. Eine feste Version in `EWIKI_IMAGE_TAG` (zum Beispiel `7.5`) kann das neue Release verhindern; das meldet der Helfer.
7. Er schreibt `./data/wiki/update-timer.json` (nächster Lauf, letzter Lauf und sein Ergebnis) und protokolliert nach `./data/update-docker.log`. Die Übersicht der Administration zeigt daraus den nächsten Lauf; das Wiki prüft die Datei streng und übergeht sie, wenn sie alt ist.

Läufe überschneiden sich nie, und ein Lauf spielt höchstens ein Update ein.

**Warum systemd oder cron:** `./docker-setup.sh` läuft meist als normaler Benutzer. Einen systemd-Timer (wie `update.sh --enable-timer`) kann nur Root einrichten; mit Root-Rechten oder `sudo` richtet der Helfer einen ein (`enterprisewiki-docker-update.timer`, zufällige Verzögerung bis zu einer Stunde, verpasste Läufe bei ausgeschaltetem Server werden nachgeholt). Der Dienst läuft als Benutzer des Wikis, nicht als Root. Ohne Root-Rechte nutzt der Helfer stattdessen die crontab des Benutzers: Sie braucht keine Rechte außer dem Zugriff auf Docker, den der Benutzer ohnehin hat. Cron kennt keine zufällige Verzögerung, daher wird einmalig eine zufällige Minute in der Stunde nach der gewählten Zeit festgelegt.

## Automatische Updates der Komponenten

Enterprise Wiki bleibt ohne manuelles Eingreifen auf dem neuesten Stand aller Komponenten (Go, Go-Module, Node.js,
npm-Pakete, Docker-Basis-Images, GitHub Actions):

1. **Renovate** (`renovate.json`) prüft täglich vor 6 Uhr und öffnet Pull Requests: kleinere Updates gesammelt in einem,
   große Versionssprünge einzeln. Excalidraw (Zeichnungen) bekommt immer einen eigenen Pull Request: Der Build passt seine Schriftenliste und ein Ereignis an und bricht ab, wenn eine neue Version diesen Code geändert hat; dann wartet nur dieser Pull Request, alle anderen werden weiter gemergt. Neue Versionen werden erst nach **3 Tagen** übernommen (zurückgezogene oder
   kompromittierte Pakete erreichen das Produkt so nicht), **Sicherheitsupdates sofort**. **Docker-Images** (Basis-Images und Testsysteme) werden sofort und zu jeder Zeit übernommen, als eigener Pull Request: Neue Images bringen die Sicherheitskorrekturen ihrer Pakete mit, und Renovate kann sie nicht von anderen Updates unterscheiden. Versionen und Docker-Images
   sind exakt festgeschrieben (bei Images und GitHub Actions mit Prüfwert); jedes Update ändert sie per Pull Request.
   Die Lock-Datei wird täglich aufgefrischt. Dabei wählt npm selbst nur Versionen, die mindestens 3 Tage alt sind,
   auch für indirekte Abhängigkeiten (`web/.npmrc` mit `min-release-age=3`, npm ab 11.10). Für Sicherheitsupdates
   bekommt npm eigene Einstellungen ohne diese Wartezeit. Ein CI-Schritt (`go run ./tools/releaseage`) prüft jede
   Änderung der Lock-Datei noch einmal und lehnt jede Version ab, die jünger als 3 Tage ist. Ausgenommen ist nur eine
   Version, die die GitHub Advisory Database als Behebung einer bekannten Lücke dieses Pakets nennt.
2. Die **CI** prüft jeden Pull Request vollständig: Build, Go-Tests mit PostgreSQL, Browser-Tests mit
   Barrierefreiheitsprüfung, Docker-Build und Lizenzprüfung der Abhängigkeiten. Nur wenn alles grün ist, führt
   GitHub den Pull Request **automatisch** zusammen (Auto-Merge, von Renovate eingeschaltet; die Repository-Einstellung
   „Allow auto-merge“ muss an sein) – auch bei großen Versionssprüngen. Rote Pull Requests bleiben
   offen; die Prüfung *Renovate watch* (Punkt 6) meldet sie. Die Übersicht aller offenen Updates steht im Issue „Dependency Dashboard“.
3. Nach jeder Änderung auf `main` baut **docker-publish** das Image `ghcr.io/mtsonline/enterprisewiki:latest` (amd64,
   arm64) neu; Versions-Tags `v7.5.0` ergeben zusätzlich `:7.5.0`, `:7.5` und `:7`.
4. Der nächtliche **Canary**-Lauf baut und testet mit den allerneuesten Versionen (ohne Wartezeit, ohne etwas zu
   übernehmen) als Frühwarnung.
5. Die tägliche Prüfung **Outdated components** (`.github/workflows/outdated.yml`, lokal `go run ./tools/outdated`)
   vergleicht Go-Toolchain, direkte Go-Module, npm-Pakete und die Node.js-LTS mit der jeweils neuesten stabilen
   Version. Ist ein Update länger als 7 Tage offen (z. B. Renovate-PR mit roter CI), schlägt sie fehl – so bleibt
   nichts unbemerkt veraltet.
6. Die tägliche Prüfung **Renovate watch** (`.github/workflows/renovate-watch.yml`) öffnet ein Issue
   „Renovate: stuck pull requests“ (Label `renovate-stuck`), sobald ein Renovate-Pull-Request hängt: rote CI aus
   einem anderen Grund als der 3-Tage-Regel für neue npm-Versionen, oder grüne CI, aber seit mehr als 2 Tagen offen.
   Das Issue wird täglich aktualisiert und geschlossen, wenn nichts mehr hängt. Anders als ein roter Check im
   Pull Request eines Bots erreicht ein Issue alle, die das Repository beobachten.
7. Die Prüfung **Image watch** (`.github/workflows/image-watch.yml`, alle 3 Stunden; lokal
   `scripts/image-scan.sh IMAGE…`) durchsucht die veröffentlichten Images `:latest` und `:full` mit Trivy nach
   bekannten Schwachstellen **jeder Schwere, für die es schon eine Korrektur gibt**. Bei einem Fund öffnet sie sofort
   das Issue „Image vulnerabilities“ (Label `image-vulnerability`) mit der Liste, baut dann beide Images aus `main`
   mit den neuesten Alpine-Paketen neu und prüft sie erneut. Ist nichts mehr übrig, schließt sie das Issue mit einem
   Kommentar; sonst bleibt das Issue offen, mit den übrigen Funden und dem wahrscheinlichen Grund (Korrektur erst in
   einer neueren Alpine-Version oder einem neueren Basisimage, oder in einem Bestandteil, der ein Update im
   Repository braucht). Für dieselben Funde wird frühestens nach 24 Stunden erneut gebaut, für neue sofort. Geprüft
   werden die amd64-Images. Jedes veröffentlichte Image bekommt die neuesten Alpine-Pakete (`apk upgrade`,
   Build-Argument `PACKAGES_REFRESH`, nie aus dem Build-Cache). Installationen holen die korrigierten Images mit
   `docker compose pull` und `docker compose up -d`.

**PostgreSQL-Hauptversionen:** Renovate hebt die *empfohlene* Version an (`docker-compose*.yml`, `.env.example`,
Hinweis in der Administration), die CI testet sie und das Upgrade von den älteren Versionen. Bestehende Installationen
wechseln erst mit `./docker-postgres-upgrade.sh` (nächster Abschnitt). Die `go`-Zeile in `go.mod` bleibt die
Mindestversion zum Bauen; verwendet wird immer die Go-Version aus der `toolchain`-Zeile.

## PostgreSQL-Upgrades (Docker)

Docker Compose verwendet das **offizielle** Image `postgres:<Version>`. Die Version steht in `.env`
(`POSTGRES_VERSION`), die Daten jeder Hauptversion liegen in einem eigenen Ordner: `./data/postgres/19/docker`,
später `./data/postgres/19/docker` usw. Ein `docker compose up -d` wechselt daher **nie** von selbst die Hauptversion.

**Wann?** Ist eine neuere Version empfohlen oder endet die Unterstützung der verwendeten Version durch das
PostgreSQL-Projekt (fünf Jahre nach Erscheinen), zeigt das die Administration (Hinweis auf allen Admin-Seiten bzw.
unter *Einstellungen → Datenbank*), das Server-Log beim Start und eine E-Mail an alle Administratoren – einmal, wenn
eine neue Version empfohlen wird, und 180 bzw. 30 Tage vor sowie nach dem Ende der Unterstützung. API:
`GET /api/v1/admin/database`.

**Wie?** Im Ordner der Installation:

```bash
./docker-postgres-upgrade.sh             # auf die empfohlene Version (fragt vorher nach)
./docker-postgres-upgrade.sh --check     # nur prüfen (Exit 0: aktuell, 10: Upgrade empfohlen)
./docker-postgres-upgrade.sh --yes       # ohne Rückfrage, z. B. per Cron/systemd-Timer
./docker-postgres-upgrade.sh --to 19     # auf eine bestimmte Version
./docker-postgres-upgrade.sh --link      # pg_upgrade --link: schnell, fast kein Zusatzplatz, alte Daten danach nicht mehr nutzbar
```

Ablauf:

1. Prüft den freien Speicherplatz (Kopie: etwa die Größe der Datenbank) und stoppt die Container.
2. Startet einmalig einen Container aus dem **offiziellen Image der neuen Version** und installiert darin die Programme
   der alten Version aus dem offiziellen PostgreSQL-Paketarchiv (im Image bereits eingerichtet; braucht Internetzugang).
3. Liest Zeichensatz, Sortierung und Prüfsummen-Einstellung der alten Daten, legt den neuen Datenbestand passend an,
   führt `pg_upgrade --check` und dann `pg_upgrade` aus.
4. Vergleicht die Zeilenanzahl **jeder Tabelle aller Datenbanken** vorher und nachher, aktualisiert die Statistiken.
5. Trägt `POSTGRES_VERSION` in `.env` ein und startet alles wieder.

Schlägt ein Schritt fehl, wird nichts umgeschaltet: Der unvollständige neue Ordner wird entfernt und die bisherige
Version startet wieder. Die alten Daten bleiben in `./data/postgres/<alt>` erhalten (Rückweg: `POSTGRES_VERSION` in
`.env` zurücksetzen); nach der Kontrolle löschen mit `rm -rf data/postgres/<alt>`. Die CI testet das Upgrade von 16 und
17 auf die empfohlene Version (Testdaten, `ltree`, mehrere Datenbanken, Rollen und Passwörter, Kopie und `--link`,
das Wiki selbst, eigener Benutzer statt root).

Bei Installationen ohne Docker (systemd) betreibt die Organisation PostgreSQL selbst; dort gilt das Upgrade-Verfahren der
jeweiligen Distribution (z. B. `pg_upgradecluster`). Die Hinweise in der Administration erscheinen dort ebenso.

## Backup und Wiederherstellung

Zu sichern sind:

| Was | Wo |
|---|---|
| Datenbank | `pg_dump --format=custom -f ewiki.dump "$EWIKI_DATABASE_URL"` |
| Datenbanken von SDK-Plugins | je `pg_dump` der Datenbanken aus `SELECT role_name FROM sdk_plugin_db` (gleiche URL, anderer Datenbankname); für einen Umzug auf einen anderen Server dazu die Rollen: `pg_dumpall --roles-only` ([plugins.md](plugins.md#sdk-plugins-im-entwicklungsmodus)) |
| Konfiguration | die Einstellungen der Oberfläche liegen in der Datenbank (in deren Sicherung, Geheimnisse vom Tresor versiegelt); `config.yaml` und `.env` enthalten den Start und die Festwerte (können Geheimnisse enthalten, verschlüsselt ablegen); die Schlüsseldatei des Tresors getrennt ([security.md](security.md#geheimnisse-in-der-datenbank)) |
| hochgeladene Dateien | Verzeichnis aus `storage.path` (inhaltsadressiert, Dateien ändern sich nie: inkrementelle Sicherung genügt); dort liegen auch die eigenen Dateibereiche von SDK-Plugins (`sdk-files`, ihre Pfade in der Datenbank) |
| eigene Plugins | `plugins/` im Quellbaum (bzw. das Git-Repository des Plugins) |

Wiederherstellen:

```bash
systemctl stop enterprisewiki
pg_restore --clean --if-exists -d "$EWIKI_DATABASE_URL" ewiki.dump
systemctl start enterprisewiki
```

## Kommandozeile (`ewiki`)

Die CLI ist dieselbe Binärdatei. Sie läuft mit Superadmin-Rechten; wer sie als Dienstbenutzer ausführen kann, hat volle Kontrolle. Mit `--config` bzw. `EWIKI_CONFIG` wählen Sie die Installation.

**Alle Befehle gehen über die API** (im selben Prozess, durch den normalen Server-Handler): Es gelten dieselben Prüfungen, Grenzwerte und Audit-Einträge wie in der Oberfläche; im Audit-Protokoll stehen sie mit „cli“. Mit `--as BENUTZER` gelten genau dessen Rechte. Ausnahmen, vom Projektinhaber genehmigt, weil sie nicht mit dem Wiki, sondern mit Dateien arbeiten:

- `serve`, `setup`, `migrate` (starten oder richten das Wiki ein);
- `config show|path|validate|get|set` (bearbeitet `config.yaml` direkt und funktioniert auch, wenn die Datenbank nicht erreichbar ist; `get` zeigt bei erreichbarer Datenbank den geltenden Wert über die API; `export` und `import` gehen über die API). `config set` schreibt einen Eintrag ins Audit-Protokoll (`settings.config_set`, nur der Schlüssel), wenn die Datenbank erreichbar ist. Übernimmt ein laufendes Wiki eine von außen geänderte Datei, protokolliert es die geänderten Schlüssel (`settings.file_changed`), nie die Werte;
- `plugin generate|build` (Quellbaum und Bauen des Programms);
- `signature verify DATEI --offline` (prüft eine exportierte Datei ohne Wiki).

```text
ewiki serve | setup [--non-interactive] | migrate | version
ewiki api METHOD PATH [BODY|@datei.json|-] [--as BENUTZER]
ewiki user list|create|passwd|disable|enable|unlock ...
ewiki directory sync|runs|adopt PROVIDER ...   # Verzeichnis-Abgleich LDAP/AD, siehe authentication.md
ewiki plugin list|enable|disable|install|remove|generate|build ...
ewiki config show|path|validate|get|set ...
ewiki retention run
ewiki signature verify DATEI [--offline] | ewiki signature keys
ewiki smime list [--all | --mine --as BENUTZER]
ewiki smime add DATEI [--label TEXT] [--password-file PFAD | --password-stdin] [--seal] [--no-sign] [--mine --as BENUTZER]
ewiki smime set ID [--label TEXT] [--sign | --no-sign] [--seal | --no-seal] | ewiki smime remove ID
ewiki smime revocation ID
ewiki smime settings [mail_signing=true|false] [on_expired=unsigned|hold] [personal=true|false] [seal_evidence=true|false] [revocation_private=true|false]
ewiki mail status|list|show|retry|delete|test|send|bounces ...
ewiki jobs list | ewiki jobs run NAME
ewiki cache status|clear
ewiki watch list|add|remove ... --as BENUTZER
ewiki watch assign list|add|remove ...
ewiki perm list | overview TYP [ID] | defaults set RECHT...
ewiki audit search|export [Filter] | settings [set @datei] | forward-test @ziel.json
ewiki draft list|show|publish|delete ... --as BENUTZER
ewiki inbox [list] | read [ID...] --as BENUTZER
```

**Jede API-Funktion** steht über `ewiki api` zur Verfügung, auch die von Plugins:

```bash
ewiki api GET /api/v1/categories
ewiki api POST /api/v1/categories '{"titles":{"de":"Personal"},"parent_id":1}'
ewiki api GET /api/v1/x/core.menu/menus
ewiki api GET /api/v1/categories/1 --as anna        # mit den Rechten von anna@local
```

`--as BENUTZER` arbeitet **genau** mit den Rechten dieses Benutzers, nie mit
mehr: Die Sonderrechte der Kommandozeile (z. B. Shell-Befehle freigeben)
gelten dabei nicht, auch nicht mit `--as admin`. Die Option gibt es nur in
der lokalen Kommandozeile, die ohnehin Zugriff auf Konfiguration und
Datenbank hat; über HTTP, API-Schlüssel oder SSH-Token kann man sich nicht
als anderer Benutzer ausgeben. Im Audit-Log erscheinen solche Aufrufe mit
`via = cli-as`.

Typische Aufgaben:

```bash
ewiki user create anna --display-name "Anna Muster" --email anna@example.com   # fragt das Passwort ab
echo 'Neues-Passwort-42' | ewiki user passwd admin --password-stdin
ewiki user create notfall --admin --password-stdin < pw.txt   # lokaler Notfall-Admin
ewiki user unlock anna
ewiki plugin disable example.notice
ewiki mail status                       # Warteschlange: wartend, versendet, fehlgeschlagen, älteste wartende Nachricht
ewiki mail list --status failed         # fehlgeschlagene Nachrichten (mit Empfängern)
ewiki mail retry 123                    # fehlgeschlagene Empfänger erneut versuchen
ewiki mail bounces                      # Bounce-Postfach jetzt abrufen
ewiki plugin sdk mail list ID          # E-Mails an ein SDK-Plugin (ohne Inhalt)
ewiki cache clear                       # Gäste-Cache auf allen Servern leeren
ewiki license install @lizenz.txt       # Lizenzschlüssel einspielen (offline geprüft)
ewiki license show                      # Lizenznehmer, Benutzer, Laufzeit
ewiki license notices                   # Lizenzen der enthaltenen Komponenten
ewiki watch add category 12 --mode content --as anna   # anna beobachtet Kategorie 12 (mit Inhalt)
ewiki watch add category 12 --frequency daily --as anna    # tägliche Zusammenfassung statt sofortiger E-Mails
ewiki watch assign add group 4 category 12 --mandatory --frequency weekly --note "Pflicht für das Team"
ewiki perm overview group 4             # direkte und wirksame Rechte der Gruppe 4 je Kategorie
ewiki perm overview user lea@example.com   # Namen statt IDs: Benutzername, Wiki-Benutzername, bestätigte E-Mail, Gruppen- oder Rollenname
ewiki watch assign add group "Team Nord" category 12
ewiki perm defaults set core.share.use core.mentions.use   # Standardrechte aller Angemeldeten
ewiki audit search --actor anna --from 2026-11-01 --area acl   # Rechteänderungen von anna seit 1.11.
ewiki audit export --format csv --area auth > anmeldungen.csv
ewiki draft publish 7 --at 2026-12-01T08:00:00+01:00 --as anna   # Entwurf geplant veröffentlichen
ewiki api GET /api/v1/admin/webhooks                      # Webhooks und Ereignisse
ewiki api POST /api/v1/admin/webhooks/3/test              # Testnachricht senden
ewiki api GET /api/v1/x/content.events/upcoming        # nächste Termine aller Kalender
ewiki api GET '/api/v1/elements?q=kalender&type=core.html'   # Elemente suchen (wie Administration → Elemente)
ewiki api PATCH /api/v1/elements/12 '{"short_url":"kalender"}' # Kurz-URL setzen
ewiki api PUT /api/v1/categories/0/start-page/12 '{"shown":true}'   # Element 12 auf der Startseite / zeigen
```

### Befehle aus dem Aktionsregister

Für jede Aktion des Aktionsregisters (siehe [API: Aktionsregister](../developer/api.md#aktionsregister)) gibt es einen eigenen Befehl, auch wenn kein handgeschriebener existiert. Er geht wie alle Befehle über die API, mit denselben Rechten, Prüfungen und Audit-Einträgen.

```bash
ewiki help                                  # alle Befehle, unten die aus dem Register
ewiki smime show --help                     # Aufruf, Route und Recht eines Befehls
ewiki smime show 7 --as anna                # Pfad-Parameter als Argument, mit den Rechten von anna
ewiki auth password-reset request --email anna@example.com
ewiki ldap test --json @test.json           # Inhalt als JSON (Datei, inline oder - für stdin)
ewiki file upload --file file=@notizen.txt  # Hochladen (multipart): --form NAME=WERT, --file FELD=@DATEI
```

- Pfad-Parameter stehen als Argument oder als Option (`--id 7`), Felder von Abfrage und Inhalt als Optionen (`--email …`), soweit das Register sie beschreibt; sonst `--json` bzw. `--query NAME=WERT`.
- Hochladen: `--form NAME=WERT` für Textfelder (in der angegebenen Reihenfolge) und `--file FELD=@DATEI` für Dateien; nicht zusammen mit `--json`.
- Passwörter und andere Geheimnisse besser mit `--json -` über die Standardeingabe übergeben, nicht als Option (sie stünden sonst im Verlauf der Shell).
- Handgeschriebene Befehle (`ewiki smime list` usw.) haben Vorrang und bleiben, wie sie sind.

## Import aus anderen Systemen

Das Import-Hilfsprogramm macht aus dem Export eines anderen Systems eine Import-Datei (`.ewikiimport`) und gibt am Ende ihre SHA-256-Prüfsumme aus. *Administration → Inhalte → Import* (Recht `core.import.run`, in der Vorgabe nur Administratoren) nimmt die Datei an:

- **Hochladen:** Datei wählen und Prüfsumme eingeben. Die Datei wird in Teilen gesendet (Grenzwert `core.import.chunk_mb`). Bricht das Hochladen ab, sendet *Hochladen fortsetzen* den Rest derselben Datei. Das Wiki vergleicht die Prüfsumme der ganzen Datei; eine Datei, die sich unterwegs verändert hat, wird abgelehnt.
- **Datei auf dem Server:** Für große Dateien können Administratoren der Instanz die Datei in den Ordner `import.dir` aus `config.yaml` legen und dort ihren Pfad eingeben. Das Wiki liest die Datei nur und entfernt sie nie.
- **Aus einem Plugin:** Ein Importer eines SDK-Plugins liest ein anderes System selbst. *Importieren aus …* zeigt, was er abdeckt und was nicht, und fragt, woher (zum Beispiel die Adresse der Quelle und einen Zugangsschlüssel). Das Plugin liefert dann die Import-Datei; das Wiki baut sie, prüft jeden Teil und macht weiter wie bei einer hochgeladenen Datei. Die Antworten bleiben nur, solange das Plugin liefert, und werden nie gespeichert. Der Bericht nennt die Warnungen des Plugins. Eine durch einen Neustart beendete Lieferung wird als fehlgeschlagen markiert; starten Sie sie neu (Grenze `core.import.deliver_hours`).

Danach prüft das Wiki die ganze Datei im Hintergrund (Job `core.import.check`, im Cluster eine Datei nach der anderen) und **schreibt dabei nichts**. Es prüft Zip und Manifest, alles, was die Datei braucht (Typen, Bausteine, Rechte), jede Zeile, jeden Verweis und jede Datei (Prüfsumme und die Prüfung für Uploads, auch die Virenscanner). Außerdem prüft es jeden Seiteninhalt so, wie das Wiki ihn speichern würde: Seiten werden als Markdown gespeichert, der Inhalt wird also bereinigt und umgewandelt. Würde einer der beiden Schritte etwas entfernen oder verändern, nennt der Bericht die Stelle; die Seite wird nur importiert, wenn Sie ihre bereinigte Fassung annehmen (siehe unten). Der Bericht zeigt, was die Datei enthält, und jedes Problem (höchstens 500 mit Zeile). *Erneut prüfen* wiederholt die Prüfung, zum Beispiel nachdem ein Plugin eingeschaltet wurde.

Hochgeladene Import-Dateien liegen unter `storage.path` in `imports/`, mit den Rechten `0600`; sie enthalten Inhalte und personenbezogene Daten. *Löschen* entfernt die Datei mit ihrem Bericht. Das Audit-Protokoll vermerkt Hochladen, Prüfung und Löschen.

**Importieren.** Wählen Sie auf der Seite des Berichts die Kategorie, in die der Import geht (Sie brauchen dort das Recht, Kategorien anzulegen; die oberste Ebene braucht das Recht für Kategorien der obersten Ebene), und ob Entwürfe und der Papierkorb übernommen werden. *Testlauf starten* geht alle Prüfungen des Imports mit Ihren Rechten durch und schreibt nichts (Job `core.import.write`). Das Ergebnis zeigt, was importiert würde, wie viele Personen der Datei ein Konto haben und welche Einträge abgelehnt oder weggelassen werden, mit dem Grund:

- *Die Bereinigung des Wikis würde es ändern:* Kreuzen Sie *Bereinigt importieren* an (oder das Kästchen für alle), um die Seite in der bereinigten Fassung zu importieren.
- *Eine Inhaltsrichtlinie lehnt es ab:* Administratoren können die Richtlinie mit einem Grund übergehen; der Grund steht im Protokoll der Inhaltsrichtlinien.
- *Fehlende Rechte* und *In diesem Wiki nicht erlaubt* (ein Typ, eine Sprache oder ein Baustein, den das Wiki nicht erlaubt): lassen sich nicht übergehen.


**Namen ohne Konto:** Der Abschnitt *Namen ohne Konto* auf der Seite des Imports listet jeden Namen aus der Quelle, zu dem kein Konto passte. Dazu stehen seine Versionen, Kommentare und der Import, aus dem er stammt. *Konto zuordnen* gibt ihnen ein Konto, das Sie wählen. Konten mit gleichem Namen erscheinen als Vorschlag; das Wiki ordnet nie von selbst zu. Niemand wird benachrichtigt, das Audit-Protokoll hält die Zuordnung fest (`import.author_assign`). Unter *Zugeordnete Namen* zeigt *Zuordnung aufheben* auf den noch bestehenden Einträgen wieder den Namen (`import.author_unassign`). Ein Plugin, dessen Einträge beteiligt waren (Kommentare), muss dafür eingeschaltet sein. Wer ein Konto löscht, löscht auch seine Zuordnungen; seine Versionen haben dann keinen Autor mehr, wie bei jedem gelöschten Konto.
Geänderte Antworten oder Auswahlen brauchen einen neuen Testlauf. *Importieren* schreibt dann so, wie der Testlauf es gezeigt hat: Kategorien, Seiten mit allen Versionen (Autor und Zeit aus der Quelle) und, wenn gewählt, Entwürfe und den Papierkorb. Personen werden über den Benutzernamen oder eine bestätigte E-Mail-Adresse zugeordnet. Versionen einer Person ohne Konto zeigen den Namen aus der Quelle und werden der Person zugeordnet, die die Zielkategorie angelegt hat. Ein Import sendet keine Benachrichtigungen, Webhooks oder E-Mails. Bricht der Import ab (zum Beispiel beim Neustart eines Knotens), geht er von selbst oder mit *Importieren* weiter; nichts wird doppelt geschrieben. Importierte Versionen werden `core.import.keep_days` Tage lang nicht ausgedünnt und nicht wegen ihres Alters gelöscht (Experteneinstellung, Vorgabe 365). **Rechte:** In der Vorgabe gelten die Rechte der Kategorie, in die der Import geht, wie bei jeder neuen Kategorie. Mit *Rechte der Quelle übernehmen* bekommt eine Kategorie die Regeln der Quelle, und eine Seite bekommt nur Regeln, wenn die Quelle sie eingeschränkt hat: zum Lesen eingeschränkt, sehen sie nur die genannten Personen; zum Bearbeiten eingeschränkt, lesen sie weiter alle und bearbeiten nur die genannten. Benannte Rechte der Quelle (Kommentare lesen oder schreiben …) kommen mit den Regeln; eine eingeschränkte Seite behält für die genannten Personen die benannten Rechte, die sie an der Kategorie haben. Niemand bekommt mehr als in der Quelle, und Sie können nur Rechte vergeben, die Sie selbst haben; Personen ohne Konto bekommen keine Rechte. Was nicht vergeben werden kann, nennt das Ergebnis. **Gruppen:** Eine Gruppe der Datei wird über ihren Namen genau einer Gruppe der Site oder der Zielkategorie zugeordnet; diese wird verwendet und nicht geändert. Sonst wird sie mit den Mitgliedern angelegt, die ein Konto haben: als Gruppe der Zielkategorie (gültig auch darunter, verwaltet von denen, die dort Mitglieder verwalten) oder auf der obersten Ebene als Gruppe der Site (braucht das Recht, Gruppen zu verwalten). Ihre Beschreibung nennt die Import-Datei. **Dateien und Kommentare:** Dateien kommen mit allen Versionen (Autor und Zeit aus der Quelle) und werden an ihre Seite angehängt; sie durchlaufen die Prüfung für Uploads und zählen zum Upload-Kontingent der Person, der sie in der Quelle gehören (mit Konto), nicht zu Ihrem. Kommentare behalten Zusammenhang, Autor und Zeit; Personen ohne Konto erscheinen mit ihrem Namen. Ein Kommentar zu einer Textstelle wird ein Kommentar der Seite mit der Textstelle als Zitat; erledigte nur mit *Auch erledigte Kommentare zu einer Textstelle übernehmen*, dann als erledigt markiert. Kommentare zu Dateien werden nicht übernommen (das Wiki hat keine). Der Import sendet keine Benachrichtigungen. **Beobachtungen, Favoriten und „Gefällt mir“** werden übernommen, außer Sie wählen *Beobachtungen, Favoriten und „Gefällt mir“ übernehmen* ab: nur für Personen mit Konto und nur für das, was diese Person hier nach dem Import sehen darf (mit den Rechten, die der Import vergibt), so als hätte sie sie selbst gesetzt; ein „Gefällt mir“ wird die Reaktion 👍, niemand wird benachrichtigt. Die Beobachtung einer Kategorie schließt ihre Unterkategorien ein, sofort und als Link, wie jede neue Beobachtung. Das Ergebnis zählt die nicht übernommenen mit dem Grund (kein Konto, nicht sichtbar, nicht importiert, abgelehnt wegen eines Grenzwerts oder eines gesperrten Emojis). Markierungen an Dateien sowie Beobachtungen und Favoriten von Kommentaren nennt es als noch nicht importiert (das Wiki hat keine). **Links:** Nach allen Einträgen bekommen Links auf Seiten, Kategorien, Dateien und Personen sowie Seiten und Quellen in Bausteinen die Adressen dieses Wikis, in jeder importierten Version und jedem Kommentar; eine Person mit Konto wird eine Erwähnung, ohne Konto bleibt der Name als Text. Ein Link auf etwas, das die Datei nicht importiert hat, behält seine alte Adresse und steht unter *Nach dem Import ansehen*, zusammen mit Listen, deren Frage das Wiki nicht vollständig stellen konnte, und Platzhaltern der Quelle. Eine Liste, von deren Quellen keine importiert wurde, wird ein Platzhalter. **Eigenschaften:** Die Eigenschaften einer Seite kommen mit den Schlüsseln der Datei; der Testlauf zeigt den gefundenen Typ jeder Eigenschaft (ein Datum, eine Person, eine Seite, ein Status, sonst formatierter Text). Ein Status bekommt eine Definition in seiner Kategorie mit allen Werten und Farben. Felder, die die Quelle ihren Lesenden nicht angezeigt hat, stehen nach dem Testlauf in einer Liste: Nicht angekreuzt, bleiben sie nur für die Personen, die die Seite bearbeiten dürfen; diese können sie in den Eigenschaften der Seite allen zeigen oder entfernen. Angekreuzt sieht sie jede Person, die die Seite sehen darf. **Vorlagen** eines Bereichs werden Vorlagen seiner Kategorie, Vorlagen der ganzen Quelle Vorlagen für alle (mit dem Recht dafür); ihre Links führen zu den importierten Seiten. Ihre Variablen bleiben als Bausteine *Variable der Vorlage* erhalten; beim Anlegen einer Seite aus der Vorlage fragt das Wiki nach ihren Werten. **Alte Adressen** mit einem Pfad werden Weiterleitungen des Plugins *Suchmaschinen* zur importierten Seite oder Kategorie (Sie brauchen das Recht, Weiterleitungen zu verwalten); ein Pfad, der eine Adresse des Wikis oder einer Seite ist, wird abgelehnt. **Alte Kennungen** (Nummern, Titel und Bereichsschlüssel von Seiten und Bereichen) werden aufbewahrt, damit alte Links des Quellsystems zur importierten Seite führen; wer die Seite nicht sehen darf, kommt zu ihrem dauerhaften Link, nie zu ihrem Titel. *Alte Kennungen* auf der Import-Seite listet sie je Quellsystem mit den Formen alter Adressen; *Alte Kennungen löschen* entfernt die eines Systems, wenn niemand die alten Links mehr nutzt (die importierten Seiten bleiben; das Audit-Protokoll vermerkt es). **Rückgängig:** *Import rückgängig machen …* auf der Berichtsseite eines geschriebenen Imports zeigt, was entfernt würde, und entfernt den Import als Ganzes, solange nichts, was er geschrieben hat, seither bearbeitet wurde (eine neue Version oder ein Entwurf, etwas Neues in seinen Kategorien, geänderte Einstellungen, Dateien, Kommentare, Eigenschaften, Vorlagen oder Rechte, eine seiner Gruppen anderswo verwendet; Reaktionen, Beobachtungen und Favoriten zählen nicht). Sonst listet der Dialog, was sich geändert hat, und nichts wird entfernt. Die Kategorien kommen mit allem darin in den Papierkorb und lassen sich von dort wiederherstellen; Vorlagen, Weiterleitungen (braucht das Plugin *Suchmaschinen*), alte Kennungen und die vom Import angelegten Gruppen werden gelöscht, jeweils mit ihrem Inhalt im Audit-Protokoll. Die Import-Datei lässt sich danach erneut importieren. Sie brauchen die Rechte, die Kategorien, Vorlagen und Gruppen zu löschen. **Bericht:** *Bericht als PDF* und *Bericht als CSV* auf der Berichtsseite laden alles herunter, was die Seite zeigt, mit Links; ist ein Import geschrieben oder hält er an, bekommen Sie eine Benachrichtigung mit dem Link. **Kalender** werden Kalender in ihren Kategorien (eine Sammlung von Kalendern ein Kalender mit ihnen als Quellen, ein eingeschränkter Kalender einer, den nur die genannten Personen sehen) mit ihren Terminen, Serien und geänderten Einzelterminen, außer Sie entfernen das Häkchen bei *Kalender und Termine übernehmen*. Niemand wird benachrichtigt, eingeladen oder erinnert; Eingeladene mit Konto werden als interessiert eingetragen. Abonnements von Adressen außerhalb kommen nur mit *Abonnements von Adressen außerhalb übernehmen*, weil die Adresse ein Geheimnis enthalten kann und das Wiki sie aufruft. Der Rest der Datei folgt in den nächsten Schritten; das Ergebnis nennt ihn als noch nicht importiert.

## Demo-Inhalte und Zurücksetzen

Unter *Administration → Demo* (nur Administratoren) legt **Demo anlegen** einen Bereich „Demo: Enterprise Wiki“
(Schlüssel `DEMO`, Kurz-URL `/demo`) mit drei Wegen ins Wiki an (während des Aufbaus steht auf der Seite „Die Demo wird
angelegt …“; nach einigen Sekunden sagt ein Hinweis, dass es etwas dauert, mit *OK* zum Schließen – die Demo wird auf
jeden Fall angelegt):

- **Beispiel-Firma** („Enterprise IT Services“, ein erfundener IT-Dienstleister): ein Intranet, wie es eine Firma nutzt –
  Startseite mit Schnellzugriffen, Neuigkeiten (Blog mit Kommentar, @Erwähnung und Reaktion), Termine mit Anmeldung
  und Serie, Teams (Teamseite, Entscheidungsprotokoll, Aufgaben im Text, Kalender der Teams, gemeinsame Notizen),
  Handbuch (Elementtyp *Handbuch*), Wissensdatenbank (FAQ mit Sofortsuche), Formulare und Abläufe (Urlaubsantrag
  mit Entscheidung der Teamleitung und Eintrag im Kalender, interne Bewerbung mit Lebenslauf, Vorprüfung durch das
  Personal, Entscheidung der Teamleitung und der Antwort als Pop-up im Wiki, Geräteantrag, Einarbeitung, Ideenbox mit öffentlichen
  Ergebnissen, Kontaktformular, weitere Workflows mit Auslösern), Projekte (Eigenschaften, Projekt-Datenbank,
  Berichte), Dokumente (vertraulich eingestuft, PDF nur zur Ansicht mit Wasserzeichen, Word-Datei für das
  Office-Programm, eine Seite mit eigenen Rechten) und Kategorien als Karten, Tabelle und „alles auf einer Seite“.
  Ein kurzer Hinweis „So funktioniert das“ erklärt die Funktion dort, wo sie genutzt wird, und verweist auf die
  passende Station des Rundgangs. Die Demo-Konten der Teamleitung entscheiden Anträge; damit Sie Urlaubsantrag und
  Bewerbung selbst ganz durchspielen können, gehört das Administratorkonto, das die Demo anlegt, für die Dauer der
  Demo zu den Gruppen „Demo: Verwaltung“ und „Demo: Teamleitung“.
- **Rundgang durch die Funktionen**: eine Station je Funktion, jede eine Seite mit immer demselben Aufbau – was es
  ist, *So geht's* (die Schritte), *So sieht es aus* (das Ergebnis live auf der Seite), *Wofür Sie es nutzen* und
  bei Bedarf *Gut zu wissen*. Ein *Handbuch* auf der Startseite der Kategorie zeigt die Stationen als Kapitel: alle
  stehen in seiner Navigation, am Ende jeder Station führen *Zurück* und *Weiter* zur vorigen und nächsten. Die Station
  *Menüs, Platzierung und Karussell* sagt für jeden Teil außerhalb der Seiten (Menü, Baustein „Empfang“, Hell und
  dunkel, Karussell, Handbuch), was er zeigt, wo er platziert ist und wo man ihn ändert.
- **Hochschule (Beispiel)**: das Beschäftigten-Portal einer erfundenen Hochschule im mitgelieferten Template aus Daten
  „Wiki / Hochschule“ (Menüleiste in der Hauptfarbe, Überschriften als Balken, die Seiten des Bereichs neben dem
  Inhalt): Startseite mit Mitteilungen, Schnellzugriff, Terminen und den letzten Änderungen, ein Organisationshandbuch
  mit Suche und den Themen als Karten und eine Anleitung mit Inhaltsverzeichnis. Für das Template bekommt der Bereich
  die Bausteine des Rahmens der Website (Menü, Suche, Benutzermenü, Seitenbaum, Fuß) als Platzierungen der Kategorie;
  **Demo entfernen** löscht sie mit dem Bereich.

Was ein deaktiviertes Plugin braucht, wird ausgelassen (auch die Station dazu); die Meldung nach dem Anlegen nennt
die ausgelassenen Teile (in der API das Feld `skipped` der Antwort auf `POST /api/v1/admin/demo`). Ein Test prüft
die Mindestregeln der Demo: jede Seite auf Deutsch und Englisch, ohne Fehler in Bausteinen, ohne tote Links, nur
Adressen der Demo-Firma (`enterpriseit.local`, im Internet nie gültig), kein englischer Text in der deutschen Fassung, jede Station mit demselben Aufbau und ohne Lücke in der Reihenfolge; die
Browser-Tests prüfen jede Seite mit axe, hell und dunkel.

- **Startseite:** Die Demo setzt ihre Seite *Enterprise Wiki auf einen Blick* als Startseite der Website (Kurz-URL
  `/willkommen`, in einem Wiki mit Englisch als Grundsprache `/welcome`, Template „CMS modern“): was neugierig
  macht, Einsatzbereiche (Intranet, Handbuch, Wissensdatenbank, Abläufe und Formulare, Hochschule, Website) als
  Einstieg in die passende Stelle der Demo, die Highlights und die drei Wege in die Demo – ohne Pfad, Seitendetails
  und Kommentare. **Demo entfernen** stellt die vorige Startseite wieder her, außer sie wurde inzwischen unter
  *Administration → Einstellungen* geändert.
- Die **Demo-Konten** (`demo-anna`, `demo-ben`, …) haben keine Anmeldung (Anbieter `demo`), keine E-Mail-Adresse
  und zählen nicht zur Lizenz.
- **Besucher-Konto** (Option beim Anlegen, Vorgabe aus; Entscheidung des Projektinhabers vom 03.12.2026): Gäste
  bekommen immer nur *Ansehen*. Für eine öffentliche Demo lässt das Konto `demo` mit dem Passwort `demo` Besucher
  mehr ausprobieren: Es ist in der Gruppe „Demo: Besucher“, die im Demo-Bereich Seiten anlegen und bearbeiten darf
  (Vorlage *Editor*). Die Anmeldeseite zeigt die Zugangsdaten mit einem Knopf zum Eintragen
  (`GET /api/v1/auth/demo-visitor`, öffentlich). Das Passwort kennen alle, deshalb schützt der Server das Konto selbst:
  Passwort, Profil, Wiki-Benutzername, E-Mail-Adressen, API-, SSH- und Feed-Schlüssel, Anmeldewege und
  Benachrichtigungen lassen sich nicht ändern, und seine Sitzungen werden nicht angezeigt (es sind die Geräte anderer
  Besucher). Ändern lassen sich nur Posteingang, Beobachtungen und die Zustimmung zur Datenschutzerklärung.
  Fehlversuche bei der Anmeldung sperren es nie. Das Konto zählt nicht für die Lizenz und geht mit der Demo. Gibt es
  schon eine Person mit diesem Benutzernamen, wird die Demo ohne das Konto angelegt.
- **Neu aufbauen** entfernt die Demo und legt sie neu an, mit dem Besucher-Konto, wenn sie eines hatte
  (`POST /api/v1/admin/demo/rebuild`). Das läuft mit den Rechten der Person, die die Demo angelegt hat; ist sie nicht
  mehr Administrator, wird es abgelehnt. **Jeden Tag:** Mit `demo.rebuild_at: "03:00"`
  (*Administration → Demo → Täglich neu aufbauen*, `PUT /api/v1/admin/demo/settings`) macht der Job `demo.rebuild`
  das einmal am Tag zu dieser Uhrzeit des Servers (eine verpasste Zeit folgt am selben Tag; im Cluster nur einmal).
  Vorgabe aus. Anlegen, Entfernen und Neuaufbau laufen nie gleichzeitig: Eine zweite Anfrage wartet, bis die erste
  fertig ist (auch von Hand, während der tägliche Neuaufbau läuft, und über die Knoten eines Clusters). Solange einer
  läuft, sagt der Status das (`busy` in `GET /api/v1/admin/demo`; die Seite zeigt „Die Demo wird gerade aufgebaut …“ und
  danach das Ergebnis).
- Alles, was die Demo anlegt, wird in `demo_objects` vermerkt. **Demo entfernen** löscht genau das restlos:
  Inhalte samt Versionen, Übersetzungen, Adressen, Kommentaren, Reaktionen, Favoriten, Benachrichtigungen,
  Medien und gespeicherten Dateien, Konten und Gruppen der Demo sowie ihre Einträge im Audit-Log. Eigene Inhalte
  bleiben unberührt – auch eigene Seiten, die Sie in Demo-Kategorien angelegt haben, verschwinden mit ihnen.

**Site auf den ersten Start zurücksetzen** (auf derselben Seite) löscht alle Inhalte, Medien, Dateien, Versionen, den
Papierkorb, das Audit-Log und die Einstellungen der Site. Übrig bleiben Ihr Administratorkonto, die Rollen und die
Willkommensseite – wie nach `ewiki setup`. Instanz-Einstellungen, Adresse, Sprachen, E-Mail-Versand, Name der Site und
Lizenz bleiben. Bei mehreren Sites mit gemeinsamen Konten bleiben die Konten erhalten (sie gehören allen Sites).
Bestätigung: Name der Site eintippen und (bei lokalem Konto) das eigene Passwort; mit API-Schlüsseln ist das nicht
möglich. Danach melden Sie sich neu an. Vorher eine Sicherung machen!

```bash
ewiki demo status
ewiki demo create --as admin --visitor
ewiki demo rebuild --as admin
ewiki demo settings --as admin --rebuild-at 03:00
ewiki demo remove
ewiki demo reset-site --as admin --confirm "Enterprise Wiki"
```

## Wartungsmodus

Für Arbeiten am Server – zum Beispiel einen Umzug – stellt die Administration das Wiki unter *Administration → Wartung* auf **nur lesen** oder **geschlossen** (oder mit `ewiki maintenance set`, siehe [configuration.md](configuration.md#maintenance)). Nur lesen: Alle lesen, nur die Administration ändert, ein Balken auf jeder Seite sagt das mit Ihrem Hinweis und dem erwarteten Ende. Geschlossen: Andere sehen nur diesen Hinweis und den Weg zur Anmeldung. Hintergrundaufgaben warten in der Vorgabe, damit eine jetzt gezogene Kopie der Datenbank vollständig ist und nach dem Umzug keine E-Mail doppelt sendet. Der Modus endet nicht von selbst: Schalten Sie ihn aus, wenn Sie fertig sind.

Umzug des Servers: „nur lesen“ einschalten, Datenbank und Datenverzeichnis kopieren, den neuen Server starten (weiter „nur lesen“, die Einstellung zieht mit der Konfiguration um), prüfen, die Adresse auf ihn zeigen lassen, die Wartung ausschalten.

## Wartungsaufgaben

Stündlich läuft automatisch (im Cluster nur auf einer Instanz):

- abgelaufene Sessions, SSH-Challenges und SSO-Anfragen löschen,
- Dateien entfernen, auf die nichts mehr verweist: keine Version, kein Entwurf und keine Vorlage eines Elements und keine Einstellung (älter als ein Tag),
- Aufbewahrungsregeln anwenden (alte Versionen, Papierkorb, Protokoll, siehe [configuration.md](configuration.md#retention)).

Außerdem laufen Hintergrundjobs (Liste und „jetzt ausführen“ unter *Administration → E-Mail*, per API `GET /api/v1/admin/jobs`, `POST /api/v1/admin/jobs/{name}/run`):

| Job | Intervall | Aufgabe |
|---|---|---|
| `mail` | 10 s (und sofort bei neuen Nachrichten) | E-Mails aus dem Postausgang senden: pro Empfänger, vorübergehende Fehler ohne Limit wiederholen |
| `mail.bounces` | 5 min | Bounce-Postfach per IMAP lesen und Rückläufer zuordnen (nur wenn `mail.bounce` eingerichtet) |
| `plugin.mail.fetch` | 1 min | Postfach `mail.inbound` per IMAP lesen und jede E-Mail an Plugins mit Entscheidung speichern (nur wenn eingerichtet) |
| `plugin.mail.deliver` | 1 min | gespeicherte E-Mails den Plugins übergeben, mit wachsender Pause wiederholen; alte Einträge der Liste löschen |
| `plugin.calendar.deliver` | 1 min | Termine in die Kalender schreiben, die Personen gewählt haben, mit wachsender Pause wiederholen |
| `watch` | 30 s | gesammelte Änderungen an beobachteten Kategorien und Seiten als eine E-Mail pro Person versenden (nach 2 Minuten Ruhe) |
| `content.events.reminders` | 1 min | Termin-Erinnerungen an angemeldete und interessierte Personen |
| `mail.cleanup` | 6 h | gesendete E-Mails nach `retention.mail_days` löschen |
| `search.changes.cleanup` | täglich | Änderungsprotokoll für externe Suchmaschinen kürzen (30 Tage) |
| `data.rebuild` | 1 min | Daten für Berichte (zum Beispiel Entscheidungen) von neuen Arten oder Arten mit neuer Version aus den neuesten Fassungen der Seiten aufbauen, 200 Seiten je Schritt; *Administration → Daten für Berichte* zeigt den Stand und startet den Aufbau neu |
| `workflow.process.timers` | 30 s | Wartezeiten und Webhooks von Workflows fortsetzen, Erinnerungen für überfällige Aufgaben |
| `search.external.sync` | 10 s | externen Suchindex abgleichen (nur wenn konfiguriert) |
| `updates.check` | täglich (und 3 s nach dem Start) | auf Updates des Kerns und der Plugins prüfen (`plugins.updates.check`); unter Docker der Hinweis für den Update-Helfer |

Im Cluster-Modus läuft jeder Job zur selben Zeit nur auf einer Instanz (Advisory Lock).

## Cluster-Netz

Im Modus `cluster` teilen sich die Knoten die Datenbank. Mit dem Cluster-Netz verbinden sie sich außerdem untereinander. So sehen sich Personen, die an verschiedenen Knoten dieselbe Seite bearbeiten.

- **Einstellungen** (nur in `config.yaml`): `cluster.listen` (der Port für die anderen Knoten, z. B. `:7443`), `cluster.advertise` (wie die anderen diesen Knoten erreichen, `host:port`) und `cluster.dir` (der Ordner für Schlüssel und Zertifikat des Knotens, nur für das Wiki lesbar).
- **Sicherheit:** nur TLS 1.3 mit dem hybriden Post-Quanten-Schlüsseltausch X25519MLKEM768 und Zertifikaten der eigenen Zertifizierungsstelle des Clusters (ML-DSA-65, NIST FIPS 204) auf beiden Seiten. Jeder Knoten nimmt nur gelistete, nicht widerrufene Knoten an. Rechte von Personen werden nicht übertragen: Jeder Knoten prüft seine eigenen Besucher.
- **Firewall:** `cluster.listen` nur zwischen den Knoten öffnen.
- **Ein neuer Knoten tritt bei:** In *Verwaltung → Cluster* (Instanz-Administration) oder mit `ewiki cluster token` ein Token erzeugen (10 Minuten, einmal). Auf dem neuen Knoten mit seiner `config.yaml` `ewiki cluster join TOKEN` ausführen. Der Knoten erzeugt seinen Schlüssel in `cluster.dir`, der Schlüssel verlässt ihn nie. Zertifikate gelten 30 Tage und erneuern sich nach 20 Tagen selbst.
- **Widerrufen:** *Verwaltung → Cluster* oder `ewiki cluster revoke ID`; die anderen Knoten nehmen ihn binnen Sekunden nicht mehr an.
- **Ein Knoten fällt aus:** Seine Bearbeitenden verschwinden binnen 6 Sekunden aus der Liste der anderen. Ihre Browser verbinden sich mit einem anderen Knoten, nichts geht verloren.
- `ewiki cluster nodes` listet die Knoten mit letztem Lebenszeichen und Gültigkeit des Zertifikats.
- **Verfahren** (*Verwaltung → Cluster* oder `ewiki cluster security KEX[,KEX] SIGNATUR`, gespeichert als `cluster_security`): der Schlüsseltausch in der Reihenfolge der Vorliebe (Vorgabe X25519MLKEM768, außerdem SecP256r1MLKEM768, SecP384r1MLKEM1024, MLKEM1024) und das Signaturverfahren (Vorgabe ML-DSA-65, außerdem ML-DSA-44, ML-DSA-87). Nur Post-Quanten-Verfahren der Go-Standardbibliothek. Ein neuer Schlüsseltausch gilt für die nächsten Verbindungen. Ein neues Signaturverfahren wirkt mit **Zertifizierungsstelle erneuern** (`ewiki cluster authority`): Die Knoten erhalten binnen Sekunden neue Schlüssel und Zertifikate, die alte Zertifizierungsstelle bleibt 30 Tage vertrauenswürdig.

## Logs und Überwachung

- Logs gehen nach stderr, also in systemd ins Journal (`journalctl -u enterprisewiki -f`). JSON-Format mit `EWIKI_LOG_FORMAT=json`, mehr Details mit `EWIKI_LOG_LEVEL=debug`.
- `GET /healthz` meldet, dass der Prozess läuft. `GET /readyz` prüft zusätzlich die Datenbank (für Load Balancer und Kubernetes).
- Das Audit-Protokoll aller Änderungen (Benutzer, Rechte, Inhalte, Einstellungen, Plugins) steht unter *Administration → Protokoll* bzw. `GET /api/v1/admin/audit/search` (`ewiki audit search`).

## Leistung und Skalierung

- Berechtigungsprüfungen brauchen keinen Datenbankzugriff (Snapshot im Speicher, invalidiert bei Änderungen).
- Sessions und API-Keys werden 30 Sekunden im Speicher gehalten. Logout und Rechteänderungen leeren den Cache sofort, auch auf allen Cluster-Instanzen.
- Statische Dateien haben Content-Hashes im Namen und werden ein Jahr lang gecacht. Sie können über ein CDN ausgeliefert werden.
- Horizontal skalieren: weitere Instanzen im Modus `cluster`, PostgreSQL mit PgBouncer bzw. Read-Replicas.
- Öffentliche Wikis/Websites: den Gäste-Cache einschalten (`cache.enabled`, siehe [configuration.md](configuration.md#cache)). Seiten kommen dann für Gäste aus dem Speicher, ohne Datenbankzugriff.
- E-Mail in großen Mengen: Mehrere hundert Benachrichtigungen an jeweils tausende Empfänger pro Tag sind kein Problem. Gemessen wurden rund 1.000 Empfänger pro Sekunde gegen einen lokalen SMTP-Server bei 4 Verbindungen. In der Praxis begrenzt der Mailserver bzw. Provider, daher `mail.concurrency` und ggf. `mail.rate_per_minute` an dessen Limits anpassen. Beobachten: `ewiki mail status` (Feld `oldest_pending`) bzw. die Warnung unter *Administration → E-Mail*.
