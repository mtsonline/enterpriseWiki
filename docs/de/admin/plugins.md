# Plugins verwalten

Fast alles im Wiki ist ein Plugin: Elementtypen (z. B. Seiten), Anmeldeverfahren, Menüs, Templates, Admin-Seiten. Plugins werden **zusammen mit dem Kern kompiliert**. Das macht sie schnell und typsicher, und es gibt keine Laufzeit-Abhängigkeiten.

| Aktion | Wirkung | Neubau nötig? |
|---|---|---|
| aktivieren / deaktivieren | sofort (API-Routen, Elementtypen, Oberflächenteile) | nein |
| installieren / aktualisieren | Quellcode wird in den Plugin-Ordner kopiert, das Wiki baut sich neu und startet danach automatisch neu | ja (automatisch) |
| entfernen | Quellcode wird nach `.backup/` im Plugin-Ordner verschoben, Daten bleiben in der Datenbank; Neubau und Neustart automatisch | ja (automatisch) |
| in den Plugin-Ordner kopieren | wird nach etwa 20 Sekunden ohne weitere Änderungen erkannt und gebaut; aktiv nach **Neu starten** (oder automatisch mit `plugins.auto_restart_on_drop: true`) | ja (automatisch) |

Plugin-Ordner: bei der Quellinstallation `plugins/`, im Docker-Full-Image `./data/wiki/plugins` (im Container `/data/plugins`).

## In der Oberfläche

*Administration → Plugins*:

- Liste aller Plugins mit Version, Art, Abhängigkeiten (*Baut auf*) und Status (aktiv / deaktiviert / inaktiv, weil ein Basis-Plugin fehlt / erforderlich),
- **Aktivieren/Deaktivieren**: Ein Plugin, auf dem andere aktive Plugins aufbauen, muss zuletzt deaktiviert werden. Pflicht-Plugins (`auth.local`) lassen sich nicht deaktivieren,
- **Installieren** aus
  - GitHub: `github.com/owner/repo` (optional Tag/Branch),
  - einer beliebigen Git-URL (`https://…`, `git@…`),
  - einer Katalog-ID (siehe unten) oder
  - einem Verzeichnis auf dem Server,
- **Ausstehende Änderungen** zeigt, was nach dem nächsten Neubau aktiv wird,
- nach dem Installieren, Aktualisieren oder Entfernen baut das Wiki im Hintergrund neu und startet danach automatisch neu; die Seite lädt sich selbst neu, sobald das Wiki wieder antwortet. Ein fehlgeschlagener Build lässt die laufende Version unverändert (Protokoll unter *Build-Protokoll*),
- **Jetzt neu bauen** startet einen Build von Hand, **Neu starten** schaltet ohne Abbruch laufender Anfragen auf den neuen Build um (im Cluster ein Knoten nach dem anderen),
- **Nach abgelegten Plugins automatisch neu starten** (`plugins.auto_restart_on_drop`): sonst wartet ein Build aus dem Plugin-Ordner auf **Neu starten**, damit nicht mitten im Kopieren neu gestartet wird.

Bauen setzt eine der folgenden Varianten voraus:

| Variante | Plugins installieren | Gebaut wird … |
|---|---|---|
| Quellinstallation (`scripts/install.sh`) | ja | im Quellbaum, das Programm wird ersetzt |
| Docker **Full-Image** (`ghcr.io/mtsonline/enterprisewiki:full`, `EWIKI_IMAGE_TAG=full`) | ja | in `./data/wiki/build`, Ergebnis in `./data/wiki/bin/ewiki-<Kennung>` |
| eigenes Image (`docker-compose.build.yml`, Ziel `full`) | ja | wie beim Full-Image; Plugins in `plugins/` sind bereits eingebaut |
| Docker **Lite-Image** (`:latest`, Standard) | nein (Hinweis in der Oberfläche) | – nur aktivieren und deaktivieren |

### Docker-Full-Image im Detail

- Das Image enthält zusätzlich den Quellcode des Kerns, Go, Node.js sowie alle Go-Module und npm-Pakete des Kerns. npm und die TypeScript-Typprüfung enthält es nicht: Zum Bauen braucht man sie nicht, und beide bringen eigene Bestandteile mit bekannten Schwachstellen mit. Plugins ohne weitere Abhängigkeiten werden daher auch **ohne Internet** gebaut; braucht ein Plugin weitere Go-Module, werden sie beim Bau geladen.
- Alles Veränderliche liegt im Datenordner und übersteht Updates und neu angelegte Container: `plugins/` (zusätzliche Plugins), `build/cache/` (Build-Cache), `bin/` (gebaute Programme, die letzten drei bleiben erhalten).
- **Beim Start** sucht das Image-Programm ein gebautes Programm passend zu Kernversion, Architektur und Plugin-Quellen und übergibt an dieses. Gibt es keines (erster Start, neues Image), baut es zuerst; das dauert beim ersten Mal einige Minuten, danach dank Cache deutlich kürzer. Währenddessen zeigt das Wiki eine Seite „Das Wiki wird aktualisiert“ (HTTP 503). Schlägt der Bau fehl, startet das Wiki ohne die zusätzlichen Plugins, und *Administration → Plugins* zeigt das Protokoll.
- Ein Plugin mit derselben ID wie ein mitgeliefertes ersetzt dieses (neuere Version). Mitgelieferte Plugins lassen sich nur deaktivieren, nicht entfernen.
- Gebaut wird als der Benutzer aus `.env`, nicht als root.
- **Cluster**: Alle Knoten teilen den Datenordner. Es baut immer nur ein Knoten (Dateisperre in `bin/`), die anderen warten und übernehmen das Ergebnis. Neu gestartet wird ein Knoten nach dem anderen; der nächste erst, wenn der vorige wieder Anfragen annimmt (Abstimmung über die Datenbank), so bleibt das Wiki erreichbar.

## Herkunft von Core-Plugins

Die Plugins auf dieser Seite sind **Core-Plugins**: Sie werden mit dem Wiki kompiliert, laufen im Wiki-Prozess und haben dieselben Rechte wie das Wiki selbst. Deshalb zeigt das Wiki vor jeder Installation eine Warnung und prüft, woher der Code kommt. Die Prüfung richtet sich nur nach der Quelle, nie nach Angaben im Plugin selbst.

| Herkunft | Woher | Installieren |
|---|---|---|
| **Offiziell** | mit dem Wiki ausgeliefert (später zusätzlich mit geprüfter Signatur des Projekts) | mit Warnung |
| **Organisation** | aus einer Quelle, die ein Instanz-Administrator vorher als vertrauenswürdig eingetragen hat | mit Warnung |
| **Extern** | jede andere Quelle, zum Beispiel ein unbekanntes GitHub-Repository | mit Warnung **und** einem Kontrollkästchen, das angehakt werden muss; bei jedem Update erneut |
| **Unbekannt** | ein Ordner, der von Hand in den Plugin-Ordner kopiert wurde | wird wie *Extern* behandelt |

**SDK-Plugins sind davon nicht betroffen.** Sie laufen als eigener, abgeschotteter Prozess und greifen nur über das SDK auf das Wiki zu.

### Vertrauenswürdige Quellen

*Administration → Plugins → Vertrauenswürdige Quellen* (nur Instanz-Administratoren):

- Ein Eintrag ist eine Adresse (`https://…` oder `ssh://…`, auch `git@host:pfad`) oder ein Verzeichnis auf dem Server. Er gilt für die Adresse und alles darunter, nur an Pfadgrenzen: `https://git.example.com/team` umfasst `https://git.example.com/team/kanban`, aber nicht `https://git.example.com/team-fremd/kanban`.
- Ein ganzer Server ohne Pfad wird nicht angenommen. Adressen mit Passwort, Abfrage (`?`), `..`, leeren Pfadteilen (`//`), `%`-Kodierung, `\`, Steuerzeichen oder `http://` werden abgelehnt, damit das Wiki genau die Adresse prüft, die Git abruft. Groß- und Kleinschreibung des Servers, `.git` am Ende, der Standard-Port und ein Benutzername vor dem Server spielen keine Rolle.
- **Externe Quellen erlauben** (`plugins.allow_external`, Standard: an): Ausgeschaltet lassen sich nur offizielle Core-Plugins und solche aus vertrauenswürdigen Quellen installieren.
- Eine Quelle eintragen und externe Quellen wieder erlauben geht nur mit einer **Anmeldung in den letzten 15 Minuten** im Browser oder mit der Kommandozeile auf dem Server, nicht mit API-Schlüsseln. Entfernen und Ausschalten geht jederzeit.
- Bereits installierte Core-Plugins bleiben installiert, wenn ihre Quelle entfernt wird.

Die Liste der Plugins zeigt in der Spalte *Herkunft* die Stufe, die Quelle und den Stand (Commit). Das Wiki legt dazu im Ordner jedes installierten Plugins die Datei `.ewiki-origin.json` an. Eine Datei dieses Namens in den Quellen eines Plugins wird beim Installieren entfernt.

Die Einstellungen liegen in der Datenbank; als Festwerte in `config.yaml`:

```yaml
plugins:
  allow_external: true
  trusted_sources:
    - prefix: https://git.example.com/wiki-plugins
      note: Plugins unseres Teams
    - prefix: /srv/ewiki-plugins
```

### Zugangsdaten für private Quellen

Plugins aus privaten Repositorys (zum Beispiel Pro-Plugins oder eigene Plugins der Organisation) brauchen Zugangsdaten. *Administration → Plugins → Zugangsdaten für Plugin-Quellen* (nur Instanz-Administratoren):

- Ein Eintrag gilt für alle Repositorys unter einer **https-Adresse**, z. B. `https://github.com/acme` oder `https://git.example.com/team`, an Pfadgrenzen wie bei den vertrauenswürdigen Quellen. Passen mehrere Einträge, gilt der längste. Ohne `https://` wird nichts gesendet.
- **Token:** am besten ein Token nur zum Lesen, nur für die nötigen Repositorys (bei GitHub ein „Fine-grained token“ mit *Contents: Read-only*). Der Benutzername ist ohne Angabe `x-access-token`, wie GitHub es für Tokens erwartet.
- Das Wiki nutzt die Zugangsdaten beim **Installieren**, beim **Aktualisieren** und bei der **Suche nach Updates**. Git bekommt sie nur über die Umgebung, nie in der Befehlszeile oder in der Adresse; Weiterleitungen werden dabei nicht verfolgt, damit das Token nicht an einen anderen Server geht. In Fehlermeldungen wird es unkenntlich gemacht.
- Das Token wird nach dem Speichern **nie wieder angezeigt**, auch nicht in der API oder im Audit-Protokoll (dort steht nur die Adresse). Zum Ändern einen neuen Eintrag mit derselben Adresse speichern.
- Speichern braucht eine **Anmeldung in den letzten 15 Minuten** oder die Kommandozeile auf dem Server. Entfernen geht jederzeit.
- Per CLI, ohne das Token in der Shell-Historie: `printf '{"prefix":"https://github.com/acme","token":"%s"}' "$TOKEN" | ewiki plugin credentials set --json -`; `ewiki plugin credentials list`, `ewiki plugin credentials remove --prefix …`.

Die Zugangsdaten liegen in der Datenbank, das Token vom Tresor versiegelt wie andere Geheimnisse. Als Festwerte in `config.yaml` (ein Verweis auf eine Umgebungsvariable ist nur hier möglich, nicht über Oberfläche oder API):

```yaml
plugins:
  credentials:
    - prefix: https://github.com/acme
      token: ${ACME_PLUGIN_TOKEN}
      note: Pro-Plugins
```

## SDK-Plugins im Entwicklungsmodus

SDK-Plugins laufen als eigener Prozess neben dem Wiki und nutzen nur das stabile SDK (`sdk/`). Das Installieren signierter Pakete folgt später. Bis dahin können Sie im Entwicklungsmodus ein selbst gebautes SDK-Plugin betreiben. Er wird nur in `config.yaml` eingestellt, nie in der Oberfläche:

```yaml
plugins:
  sdk_dev:
    - program: /opt/ewiki-dev/hello            # Programm des Plugins (absoluter Pfad)
      manifest: /opt/ewiki-dev/plugin.yaml     # sein Manifest (absoluter Pfad)
      net: [api.example.com]                   # bestätigte Ziele; nur solche, die das Manifest erbittet (net:…)
      allow_internal: false                    # true: das Plugin darf auch interne Adressen erreichen
```

Was das Wiki tut:

- **Es prüft das Manifest** beim Start. Abgelehnt werden unbekannte Felder, Namen außerhalb des Namensraums des Plugins, Pfade, die den API-Teil des Plugins verlassen, und Ziele in `net`, die das Manifest nicht erbittet. Ein Plugin, das die Prüfung nicht besteht, startet nicht; die Administration zeigt den Grund.
- **Es startet das Plugin als eigenen Prozess**, abgeschottet mit Linux Landlock und einem seccomp-Filter. Landlock lässt das Plugin nur in seinem eigenen Verzeichnis lesen und schreiben (`sdk-plugins/<plugin-id>` unter `storage.path`). Der seccomp-Filter wirkt auf jedem Kernel: Das Plugin kann nur Unix-Sockets öffnen (kein TCP, kein UDP), Signale nur an sich selbst senden und weder ptrace noch io_uring nutzen. Neuere Kernel sperren dasselbe zusätzlich mit Landlock (TCP ab Linux 6.7, Signale ab Linux 6.12); die Administration zeigt die Landlock-Version. Jedes Plugin startet mit festen Grenzen, die es nicht erhöhen kann: Speicher (`core.plugins.sdk_memory_mb`), Größe einer Datei (`core.plugins.sdk_file_mb`) und offene Dateien (`core.plugins.sdk_open_files`, Experteneinstellungen, gelten ab dem nächsten Start des Plugins); Speicherabbilder (Core-Dumps) schreibt es nie. **Grenzen ohne Läufer:** Das Plugin läuft unter demselben Linux-Benutzer wie das Wiki. Unix-Sockets mit Pfad außerhalb seines Verzeichnisses sperrt Landlock erst ab ABI 9; auf älteren Kerneln kann es sich mit Sockets verbinden, die dieser Benutzer nutzen darf. Lassen Sie den Benutzer des Wikis darum weder an den PostgreSQL-Socket mit `peer`-Anmeldung noch an den Docker-Socket; im mitgelieferten Docker-Compose läuft PostgreSQL in einem eigenen Container, und keiner der beiden Sockets ist vorhanden. CPU-Anteil und Zahl der Prozesse sind je Plugin noch nicht begrenzt. Der Läufer (unten) startet Plugins unter einem eigenen Benutzer. Ohne Landlock im Kernel startet das Wiki das Plugin nicht. Nur auf einem Server, dessen Kernel kein Landlock hat, lässt `plugins.sandbox: off` in `config.yaml` Plugins unabgeschottet laufen; die Administration zeigt die Abschottung dann als aus. Die Vorgabe ist `landlock`.
- **Andere Server erreicht das Plugin nur über den Proxy des Wikis**, an den bestätigten Zielen. Interne Adressen werden abgelehnt, außer `allow_internal` ist gesetzt.
- **Eigene Datenbank:** Ein Plugin, dessen Manifest `database: true` angibt, bekommt eine eigene PostgreSQL-Datenbank auf dem Server des Wikis. Das Wiki legt beim ersten Start des Plugins drei Dinge mit demselben Namen an (`ewp_` und eine Zufallszahl): eine Datenbank, eine Rolle und darin ein Schema, das der Rolle gehört. Die Zuordnung steht in der Tabelle `sdk_plugin_db`, das Passwort der Rolle wie alle Geheimnisse. Eine eigene Datenbank ist nötig, weil PostgreSQL manches innerhalb einer Datenbank ohne jede Rechteprüfung teilt: Benachrichtigungen (LISTEN/NOTIFY) und Advisory Locks. In der Datenbank des Wikis könnte ein Plugin damit falsche Ereignisse an alle Knoten senden oder Sperren des Wikis belegen. Die Rolle darf sich anmelden, nur mit ihrer eigenen Datenbank verbinden und besitzt dort ihr Schema, sonst nichts: kein Superuser, keine neuen Rollen oder Datenbanken, keine Replikation, Mitglied keiner anderen Rolle. Das prüft das Wiki bei jedem Start; hat die Rolle mehr Rechte, startet das Plugin nicht. Vor jedem Start führt das Wiki die neuen Migrationen des Plugins aus (im Entwicklungsmodus die Dateien `migrations/NNNN_name.sql` neben `plugin.yaml`), mit der Rolle des Plugins, jede in einer eigenen Transaktion, nur vorwärts. Eine Migration, die scheitert, die nach dem Anwenden geändert wurde oder die das Plugin nicht mehr kennt (eine ältere Fassung des Plugins), schaltet das Plugin ab; die Administration zeigt den Grund. Das Plugin erreicht seine Datenbank nur über einen Socket in seinem Verzeichnis. Dahinter meldet sich das Wiki selbst mit der Rolle an; das Plugin sieht kein Passwort der Datenbank, und welchen Benutzer oder welche Datenbank es nennt, spielt keine Rolle. Grenzen, die das Plugin auch mit `SET` nicht ändern kann (Experteneinstellungen, gelten ab dem nächsten Start): gleichzeitige Verbindungen (`core.plugins.sdk_db_connections`), Dauer einer Abfrage (`core.plugins.sdk_db_query_seconds`, eine längere bricht das Wiki ab) und einer offenen Transaktion ohne Abfrage (`core.plugins.sdk_db_idle_tx_seconds`, danach trennt das Wiki die Verbindung, die Datenbank rollt zurück), dazu die Größe temporärer Dateien einer Sitzung (`core.plugins.sdk_db_temp_mb`, als `temp_file_limit` der Rolle; das setzt das Wiki nur, wenn sein Datenbank-Benutzer Superuser ist oder `SET` auf diesen Parameter hat: `GRANT SET ON PARAMETER temp_file_limit TO ewiki`; sonst steht ein Hinweis im Protokoll). **Voraussetzung:** Der Datenbank-Benutzer des Wikis darf Rollen und Datenbanken anlegen (`CREATEROLE` und `CREATEDB`, oder er ist Superuser des Datenbank-Servers wie im mitgelieferten Docker-Compose). Bei einer eigenen Installation: `sudo -u postgres psql -c 'ALTER ROLE ewiki CREATEROLE CREATEDB'`. Ab PostgreSQL 16 verwaltet er mit `CREATEROLE` nur Rollen, die er selbst angelegt hat. Fehlt ein Recht, startet das Plugin nicht und nennt den Grund. Das gilt für jeden Weg, auf dem ein Plugin dazukommt; die Datenbank entsteht beim ersten Start. **Sicherung und Umzug:** Die Sicherung vor Updates (`scripts/update.sh`, `scripts/update-docker.sh`) sichert die Datenbanken der Plugins mit, je in eine eigene Datei (`…<zeit>.ewp_….dump`). Rollen gehören dagegen zum ganzen Datenbank-Server und sind nicht Teil der Sicherung einer Datenbank. Für einen Umzug auf einen anderen Server sichern Sie sie mit `pg_dumpall --roles-only` und spielen sie vor den Datenbanken ein. Fehlt eine Rolle trotzdem, legt das Wiki sie mit dem gespeicherten Passwort neu an. Gehört das Schema dann einem anderen Benutzer (Wiederherstellung mit `--no-owner`), startet das Plugin nicht, bis Sie es der Rolle zurückgeben. Fehlt die Datenbank eines Plugins, das schon lief, legt das Wiki sie **nicht** leer neu an; das Plugin startet nicht, bis die Sicherung eingespielt ist. Wird das Plugin entfernt, bleiben Datenbank, Rolle und Daten erhalten. **Grenzen heute:** Den Speicherplatz einer Datenbank begrenzt PostgreSQL nicht. Eine Sicherung vor den Migrationen eines Plugins kommt mit der Sicherung vor Migrationen des Kerns.
- **Ausgang:** Was aus einer Änderung des Plugins im Wiki folgen soll, schreibt das Plugin in derselben Transaktion in seinen Ausgang (Schema `ewiki_outbox` seiner Datenbank, angelegt vom Wiki mit einer eigenen Eigentümer-Rolle `ewo_…` ohne Anmeldung). Das Plugin schreibt nur über Funktionen, die Art, Größe, Namensraum und Menge prüfen; die Tabellen kann es weder lesen noch ändern. Das Wiki übernimmt jeden Eintrag genau einmal, auch nach einem Absturz (Tabelle `sdk_outbox_done` in der Datenbank des Wikis), und prüft ihn dabei noch einmal selbst. Es gibt drei Arten: Einträge im Audit-Protokoll (Recht `audit.write`), Benachrichtigungen (Recht `notify.send`) und E-Mails (Recht `mail.send`). Alle stehen unter dem Konto `plugin:<plugin-id>`, nie unter einer Person. Benachrichtigungen gibt es nur in den Arten, die das Manifest angibt; Personen schalten deren E-Mails im Profil ein und aus. Sie erreichen nur aktive Konten, zu einem Objekt des Wikis nur Personen, die es sehen dürfen, und höchstens `core.plugins.sdk_notify_recipients` Personen je Eintrag. E-Mails gehen über die Warteschlange des Wikis, eine Nachricht je Empfänger, höchstens an `core.plugins.sdk_mail_recipients` Empfänger, an Personen und Gruppen des Wikis. Drei Häkchen in den Einstellungen des Plugins erlauben mehr, jedes einzeln und standardmäßig aus: *Auch an Adressen, die zu keiner Person im Wiki gehören*, *HTML in E-Mails* (das Wiki säubert es) und *Anhänge in E-Mails*. Speichern braucht eine Anmeldung in den letzten 15 Minuten und steht im Audit-Protokoll; ein laufendes Plugin bekommt die Änderung sofort. Kommandozeile: `ewiki plugin sdk options PLUGIN [--mail-external on|off] [--mail-html on|off] [--mail-attachments on|off]`. Im Entwicklungsmodus bestätigen Sie Rechte mit `grants` (`plugins.sdk_dev: [{program: …, manifest: …, grants: [audit.write]}]`). Ein verlangtes, aber nicht bestätigtes Recht hat das Plugin nicht: Die Funktion lehnt den Eintrag ab. Ein bestätigtes Recht, das das Manifest nicht verlangt, ist ein Fehler der Einstellung; das Plugin startet dann nicht. Grenzen (Experteneinstellungen, ab dem nächsten Start): Größe eines Eintrags (`core.plugins.sdk_outbox_kb`), wartende Einträge (`core.plugins.sdk_outbox_open`), neue Einträge je Minute (`core.plugins.sdk_outbox_per_minute`) und Versuche (`core.plugins.sdk_outbox_attempts`). Danach, oder wenn das Recht nicht mehr bestätigt ist, gilt ein Eintrag als **fehlgeschlagen**. Er geht nicht verloren: Die Tafel zeigt unter *Ausgang* wartende und fehlgeschlagene Einträge mit Inhalt und letztem Fehler; *Erneut versuchen* stellt einen fehlgeschlagenen Eintrag wieder an, *Verwerfen* löscht ihn (nur nach einer Anmeldung in den letzten 15 Minuten). Beides steht im Audit-Protokoll, beim Verwerfen mit dem Inhalt des Eintrags. Kommandozeile: `ewiki plugin sdk outbox list PLUGIN [--state open|failed]`, `ewiki plugin sdk outbox retry|discard PLUGIN UID`. Übernommene Einträge löscht das Wiki nach 7 Tagen aus dem Ausgang.
- **Ereignisse:** Ein Plugin, das im Manifest Ereignisse abonniert (`events`, bisher Änderungen an Seiten und Kategorien), bekommt sie über einen Strom des Wirts. Das braucht das bestätigte Recht `content.read`. Ein Ereignis enthält nur Kennungen, keine Inhalte. Es entsteht in derselben Transaktion wie die Änderung (Tabelle `sdk_events`) und bleibt, bis das Plugin es bestätigt. Grenzen (Experteneinstellungen): Ereignisse, die ein Plugin unbestätigt halten darf (`core.plugins.event_credit`), Zeit zum Bestätigen (`core.plugins.event_ack_seconds`), Zustellungen bis zum Fehlschlag (`core.plugins.event_max_attempts`) und wie lange Ereignisse warten (`core.plugins.event_retention_days`). Danach entfernt das Wiki sie und verlangt vom Plugin einen vollständigen Neuabgleich, bis es ihn bestätigt; fehlgeschlagene Ereignisse bleiben. Die Tafel zeigt unter *Ereignisse* wartende und fehlgeschlagene Ereignisse, das Alter des ältesten und einen verlangten Neuabgleich. *Erneut versuchen* stellt ein fehlgeschlagenes Ereignis wieder zu, *Verwerfen* löscht es (nur nach einer Anmeldung in den letzten 15 Minuten); beides steht im Audit-Protokoll. Kommandozeile: `ewiki plugin sdk events list PLUGIN [--state open|failed]`, `ewiki plugin sdk events retry|discard PLUGIN EREIGNIS`.
- **Es zeigt das Plugin unter Administration → Plugins** als Plugin des Entwicklungsmodus, mit Zustand und Abschottung. `ewiki plugin sdk list` und `GET /api/v1/admin/plugins/sdk` zeigen die Einstellung und ihre Fehler.
- **Es leitet Anfragen an die Aktionen des Plugins weiter**, unter `/api/v1/x/<plugin-id>/<pfad>`, aber nur an Aktionen, die das Manifest angibt. Bevor das Plugin eine Anfrage sieht, prüft das Wiki den Aufrufer (angemeldet, öffentlich oder das Recht der Aktion, für genau die Identität der Anfrage, also gelten auch die Grenzen eines API-Schlüssels) sowie Pfad, Query und Inhalt nach den Schemas der Aktion. Abgelehnte Anfragen erreichen das Plugin nie. Größengrenzen: Experteneinstellungen `core.plugins.sdk_body_kb` und `core.plugins.sdk_answer_kb`.
- **Es setzt die Sicherheitsangaben der Aktionen durch:** Eine kritische Aktion (`safety.recent_sign_in`) läuft nur nach einer Anmeldung im Browser in den letzten 15 Minuten oder über die Kommandozeile auf dem Server, nie mit einem API-Schlüssel. Jeder Aufruf, der etwas ändern kann, steht im Audit-Protokoll (`plugin.call`): jeder, den das Manifest als ändernd angibt (`safety.changes`), und jeder mit einer anderen Methode als GET oder HEAD. Eine Aktion mit GET oder HEAD darf nichts ändern, weil diese Methoden keinen CSRF-Schutz haben. Was das Wiki noch nicht durchsetzt, lehnt es ab, statt es zu übergehen: eingehende Endpunkte für andere Systeme (`inbound`, Kategorie `CATEGORY_PROTOCOL`) und eigene Größengrenzen (`safety.body_limit`).
- **Sie können die Aktionen ausprobieren:** Die Tafel hat für jedes laufende Plugin ein Formular, und `ewiki plugin sdk call PLUGIN METHODE PFAD [--json INHALT] [--as BENUTZER]` ruft eine Aktion von der Kommandozeile auf. Der Befehl startet für den Aufruf eine eigene Instanz des Plugins, mit denselben Daten.
- **Es verwaltet die Einstellungen des Plugins** wie die von Core-Plugins (`plugin_settings.<plugin-id>`, in der Datenbank). Die Tafel bietet ein Formular, das aus dem Schema im Manifest entsteht. Vor dem Speichern prüft das Wiki die Werte nach dem Schema und fragt das Plugin; Geheimnisse (Namen mit password, secret, token, `_key`) werden wie überall maskiert und verlassen das Wiki nur zum Plugin selbst. Das Plugin liest seine Einstellungen und erfährt Änderungen, auf jedem Knoten.
- **Es meldet die eigenen Rechte des Plugins an**, wie die von Core-Plugins: globale Rechte für Rollen, Rechte auf Kategorien für die Regeln einer Kategorie (mit Voreinstellungen wie *Lesen*). Eine Aktion mit einem Recht auf Kategorien nennt den Parameter, in dem die Kategorie steht (`category_param`, ein Pfad- oder Query-Parameter), oder mit `element:<name>` das Element darin. Das Wiki prüft das Recht auf genau dieser Kategorie oder diesem Element (dort gelten dessen eigene Regeln). Was die Person nicht sehen darf, beantwortet das Wiki mit 404, wie überall; fehlt nur das Recht, mit 403. Fragt das Plugin den Wirt nach einem Recht auf einer Kategorie oder einem Element, gilt dieselbe Prüfung. Ein Feld im Inhalt kann die Kategorie bei SDK-Plugins noch nicht nennen; ein solches Manifest wird abgelehnt. Rechte für Instanz-Administratoren gibt es nur im Kern.

**Sicherheit:** Der Entwicklungsmodus prüft keine Signatur. Nutzen Sie ihn nur für Plugins, die Sie selbst bauen oder geprüft haben. Instanz-Administratoren sehen die Plugins; über Oberfläche oder API kann niemand eines hinzufügen.

### Der Läufer: Plugins in einem eigenen Dienst

Ohne weitere Einrichtung startet das Wiki SDK-Plugins aus seinem eigenen Prozess; sie laufen dann unter dem Linux-Benutzer des Wikis. Das ist für die Entwicklung gedacht. Auf einem Server sollte der **Läufer** sie starten: `ewiki plugin-runner` ist ein eigener Dienst unter einem anderen Linux-Benutzer, ganz ohne Netz. Er startet, beendet und überwacht die Prozesse der Plugins, mit derselben Abschottung (Landlock, seccomp, Grenzen). Das Wiki behält alles, was Rechte und Daten betrifft: die Prüfung jedes Aufrufs, das Startgeheimnis, den Proxy, Neustarts.

- **Trennung:** Ein Plugin kann weder die Dateien, die Konfiguration noch die Geheimnisse des Wikis lesen und keine Sockets des Wiki-Benutzers nutzen (etwa den der Datenbank). Es erreicht das Wiki nur über die Sockets seines eigenen Verzeichnisses.
- **Wer mit dem Läufer sprechen darf:** nur der Benutzer des Wikis (der Kernel meldet den Benutzer am anderen Ende des Sockets), und jede Anfrage trägt eine Signatur mit einem Geheimnis, das beide aus einer eigenen Datei kennen. Sie muss frisch sein und gilt nur einmal. Der Läufer startet nur Programme aus seinem Programmverzeichnis, jedes in seinem eigenen Verzeichnis unter seinem Datenverzeichnis, mit Grenzen in den Bereichen der Experteneinstellungen.
- **Ein Plugin, auf das das Wiki nicht mehr wartet** (das Wiki wurde beendet), endet nach drei Minuten.
- **systemd:** `sudo ./scripts/install-plugin-runner.sh` richtet ihn neben einer Installation mit `scripts/install.sh` ein. Das Skript legt den Benutzer und die Gruppe `ewiki-plugins` an (der Benutzer des Wikis kommt in die Gruppe), dazu `/var/lib/ewiki-plugins/programs` und `/var/lib/ewiki-plugins/data`, das Geheimnis in `/etc/ewiki` und den Dienst `enterprisewiki-plugins.service` (ohne Netz, `ProtectSystem=strict`, Grenzen für Speicher und Prozesse aller Plugins zusammen). Es trägt außerdem `plugins.runner` in `config.yaml` ein:

```yaml
plugins:
  runner:
    socket: /run/ewiki-plugins/runner.sock
    secret_file: /etc/ewiki/plugin-runner.wiki.secret   # mindestens 32 Bytes; nie das Geheimnis selbst
    data: /var/lib/ewiki-plugins/data                    # derselbe Pfad für das Wiki und den Läufer
```

  Programme des Entwicklungsmodus gehören dann nach `/var/lib/ewiki-plugins/programs`.
- *Administration → Plugins* zeigt je Plugin, ob es im Läufer oder im Prozess des Wikis läuft. `plugins.sandbox` des Wikis und `--sandbox` des Läufers müssen übereinstimmen, sonst startet kein Plugin.
- **Docker Compose:** Antworten Sie mit *ja*, wenn `./docker-setup.sh` fragt, ob SDK-Plugins mit dem Läufer starten sollen, oder setzen Sie `EWIKI_PLUGINS=runner` in `.env` und starten Sie das Skript noch einmal. Es ergänzt das Profil `plugins`, wählt für den Läufer eine Benutzer-ID, die nie die des Wikis ist (`EWIKI_PLUGIN_RUNNER_UID`, Vorgabe 10003), und legt `./data/plugins` an (`programs`, `data`, `run` und die Datei mit dem Geheimnis). Der Dienst `plugins` nutzt dasselbe Image und läuft unter diesem Benutzer in der Gruppe des Wikis, mit `network_mode: none`, nur lesend, ohne Capabilities und mit Grenzen für alle Plugins zusammen (`EWIKI_PLUGINS_MEMORY`, `EWIKI_PLUGINS_PIDS`, `EWIKI_PLUGINS_CPUS`). Das Wiki findet ihn über `EWIKI_PLUGIN_RUNNER_*` in `.env`; ein `plugins.runner` in `config.yaml` hat Vorrang. Programme des Entwicklungsmodus gehören nach `./data/plugins/programs` (in den Containern: `/plugins/programs`). Das Geheimnis ist für die Gruppe lesbar, also auch für Plugins, wo Landlock fehlt; der Läufer gehorcht trotzdem nur dem Benutzer des Wikis.
- **gVisor ist zurückgestellt** (Entscheidung vom 08.12.2026). Über die Grenze von gVisor meldet der Kernel keinen Benutzer am anderen Ende eines Sockets. Die Prüfung der Gegenseite, auf der Läufer und Wiki aufbauen, ginge damit verloren. gVisor kommt zurück, sobald es eine gleich starke Prüfung gibt.

**Paket prüfen:** *Paket eines SDK-Plugins prüfen* unter *Administration → Plugins* liest ein Paket (`.ewp`) so, wie es das Wiki beim Installieren tun wird, und zeigt seine Programme, die Dateien mit ihrer SHA-256, die angefragten Freigaben mit ihren Gründen und seine Ereignisse. Es wird nichts gespeichert, installiert oder gestartet. Kommandozeile: `ewiki plugin sdk inspect DATEI.ewp`. Ein Paket über `core.plugins.sdk_package_mb`, mit einer Datei über `core.plugins.sdk_package_file_mb` oder mit mehr als `core.plugins.sdk_package_files` Dateien wird abgelehnt. Sie zeigt auch die **Stufe**: *Offiziell* (vom Projekt signiert), *Geprüft* (von einem Partner signiert, dessen Schlüssel das Projekt bestätigt hat, mit dem Namen des Partners und bis wann), *Organisation* oder *Unsigniert* (läuft nur im Entwicklungsmodus). Eine Signatur, die nicht stimmt, eine abgelaufene oder nicht passende Bestätigung eines Partners oder ein Schlüssel, dem dieses Wiki nicht vertraut: Das Paket wird mit dem Grund abgelehnt.

**Schlüssel für Plugin-Pakete:** Ein Paket, das mit einem Schlüssel Ihrer Organisation signiert ist, hat die Stufe *Organisation*. Der Abschnitt *Schlüssel für Plugin-Pakete* unter *Administration → Plugins* listet diese Schlüssel (nur Instanz-Administratoren; `ewiki plugin sdk keys`). Um einem Schlüssel zu vertrauen, geben Sie einen Namen und den Inhalt der `.pub`-Datei aus `ewiki-plugin keygen` ein. Das ist ein Antrag der Aktion *Schlüssel für Plugin-Pakete vertrauen oder entfernen* (`core.plugins.sdk.keys`), wie eine Änderung einer Vertrauensliste: Sie bestätigen ihn mit einer Signatur, und er gilt, sobald die Freigaben seiner Richtlinie vorliegen (*Administration → Sicherheit → Schlüssel und Zertifikate*). Das Entfernen eines Schlüssels geht genauso. Nur Instanz-Administratoren auf der Hauptwebsite können das beantragen; die Schlüssel gelten für alle Websites. Jede Änderung steht im Schlüssel-Logbuch, und die Schlüssel erscheinen im Inventar. Kommandozeile: `ewiki keys request --json '{"action": "core.plugins.sdk.keys", "params": {"add": "<Schlüssel>", "name": "Build-Team"}}'`, Entfernen mit `"params": {"remove": "<Schlüssel-ID>"}`; der Antrag wird dann wie jeder Antrag bestätigt und freigegeben.

### Schutz der SDK-Plugins: was abgedeckt ist und was nicht

Ein SDK-Plugin ist fremder Code. Das Wiki behandelt es so, als könnte es bösartig sein. Die Schichten wirken unabhängig voneinander; fällt eine aus, halten die anderen.

**Schichten (mit dem Läufer, wie im mitgelieferten Docker-Compose):**

| Schicht | Was sie leistet |
|---|---|
| Eigener Prozess | Das Plugin teilt keinen Speicher mit dem Wiki. Stürzt es ab oder hängt es, startet das Wiki es neu; nach zu vielen Abstürzen schaltet es das Plugin ab. |
| Eigener Linux-Benutzer (Läufer) | Das Plugin kann keine Datei des Wikis lesen: keine Konfiguration, keine Geheimnisse, keine Schlüsseldateien, keine hochgeladenen Dateien. |
| Landlock | Lesen und Schreiben nur im eigenen Verzeichnis. Dazu kommen Programme und Bibliotheken des Systems (`/usr`, `/bin`, `/lib`, nur lesen und ausführen), Zertifikate und Zeitzone in `/etc` (nur lesen) und `/dev/null`, `/dev/zero`, `/dev/random`, `/dev/urandom`. Kein `/proc` anderer Prozesse, kein `/home`, kein `/var`. Ab Landlock-ABI 4 zusätzlich kein TCP, ab ABI 6 keine Signale und keine abstrakten Unix-Sockets außerhalb der Abschottung, ab ABI 9 Unix-Sockets mit Pfad nur im eigenen Verzeichnis. |
| seccomp-Filter (jeder Kernel) | Sockets nur als Unix-Socket, also kein TCP, kein UDP, keine Raw-Sockets, kein Netlink. Signale nur an sich selbst. Gesperrt sind außerdem `ptrace`, `process_vm_readv`/`writev`, `pidfd_getfd`, `pidfd_send_signal` und `io_uring`. Nur amd64 und arm64; auf anderen Architekturen startet kein Plugin. Ein Aufruf über die 32-Bit-Schnittstelle x32 beendet den Prozess. |
| Grenzen (Experteneinstellungen) | Speicher, Größe einer Datei und offene Dateien je Plugin, keine Speicherabbilder. Das Plugin kann sie nicht erhöhen. |
| Netz nur über das Wiki | Andere Server erreicht das Plugin nur über den Proxy des Wikis, nur an Zielen, die das Manifest erbittet und der Admin bestätigt. Die Namen löst das Wiki selbst auf; interne Adressen sind gesperrt, auch über DNS-Tricks, außer `allow_internal` ist gesetzt. Zugangsdaten von Verbindungen setzt der Proxy ein; das Plugin sieht sie nie. |
| Datenbank nur über das Wiki | Hat das Plugin eine eigene Datenbank, ist das eine eigene PostgreSQL-Datenbank, getrennt von der des Wikis und der anderer Plugins, mit einer Rolle ohne weitere Rechte. Das Plugin erreicht sie nur über einen Socket des Wikis und sieht kein Passwort der Datenbank. Abfragezeit, offene Transaktionen, Verbindungen und temporäre Dateien begrenzt das Wiki. |
| Folgen nur über den Ausgang | Was im Wiki aus einer Änderung des Plugins folgt (Audit-Einträge, Benachrichtigungen, E-Mails), schreibt das Plugin nur in den Ausgang seiner Datenbank, über geprüfte Funktionen und nur mit bestätigtem Recht. Das Wiki prüft jeden Eintrag beim Übernehmen noch einmal und übernimmt ihn genau einmal, unter dem Konto des Plugins. |
| Jeder Aufruf geprüft | Anfragen erreichen das Plugin nur für Aktionen aus dem Manifest, nach der Prüfung von Anmeldung, Recht und Eingaben. Ruft das Plugin das Wiki zurück, gelten die Rechte der Person der Anfrage, nie mehr; das Plugin-Konto hat keine Admin-Rechte. Jede Änderung steht im Audit. |
| Sockets mit Prüfung der Gegenseite | Der Kernel meldet, welcher Prozess oder Benutzer am anderen Ende ist (SO_PEERCRED). Zusätzlich gelten Startgeheimnis, Sitzung und Token je Lauf. Den Läufer steuert nur der Benutzer des Wikis, mit einer frischen, nur einmal gültigen Signatur. |
| Container des Läufers | `network_mode: none` (kein Netz im Container), nur lesendes Dateisystem, keine Capabilities, `no-new-privileges`, Grenzen für Speicher, Prozesse und CPU aller Plugins zusammen (`EWIKI_PLUGINS_MEMORY`, `EWIKI_PLUGINS_PIDS`, `EWIKI_PLUGINS_CPUS`). Mit systemd entsprechend `PrivateNetwork`, `RestrictAddressFamilies=AF_UNIX`, `ProtectSystem=strict`, `NoNewPrivileges`, `MemoryMax`, `TasksMax`. |

Die CI prüft das mit einem Test-Plugin, das jeden dieser Ausbrüche versucht (`tests/plugins/probe`, `scripts/test-docker-runner.sh`): Dateien und Geheimnis des Wikis lesen, TCP zur Datenbank und ins Internet, UDP, den Läufer steuern, ihm Signale senden. Alles muss scheitern.

**Nicht abgedeckt, bewusst:**

- **Lücken im Linux-Kernel.** Der seccomp-Filter sperrt gezielt gefährliche Aufrufe, erlaubt aber die übrigen. Eine Lücke in einem erlaubten Systemaufruf kann die Abschottung umgehen. Dagegen hülfe ein Kernel im Userspace wie gVisor (zurückgestellt, siehe oben) oder eine virtuelle Maschine. Halten Sie den Kernel aktuell; Plugins, denen Sie gar nicht trauen, gehören auf einen eigenen Server.
- **Plugins desselben Läufers untereinander.** Sie laufen unter demselben Benutzer. Landlock trennt ihre Dateien, und Signale sind auf den eigenen Prozess beschränkt. Auf Kerneln vor Landlock-ABI 9 kann ein Plugin sich aber mit den Sockets eines anderen verbinden. Dort schützen nur Startgeheimnis, Sitzung und Token, die das andere Plugin nie preisgibt. Plugins, denen Sie nicht gleich vertrauen, gehören in eigene Läufer.
- **Verbrauch einzelner Plugins.** CPU-Anteil, Zahl der Prozesse und Plattenplatz sind nur für alle Plugins eines Läufers zusammen begrenzt, nicht je Plugin. Begrenzt ist die Größe einer einzelnen Datei, nicht ihre Zahl. Ein Plugin kann also die anderen bremsen oder den Platz seines Verzeichnisses füllen. Die Datenbank begrenzt den Platz eines Plugins nicht.
- **Seitenkanäle** wie die Messung von Zeiten oder Cache-Effekte zwischen Prozessen auf derselben CPU.
- **Was das Plugin rechtmäßig bekommt.** Was das Wiki ihm gibt, kann es auch weitergeben: an die bestätigten Ziele, und in seine Antworten an die Person, für die es arbeitet. Das gilt für Einstellungen samt Geheimnissen, Daten aus Rückfragen mit den Rechten der Person und eigene Daten. Bestätigen Sie Netz-Ziele und Freigaben deshalb nur, wenn Sie dem Plugin dafür trauen.
- **Ohne Läufer** läuft das Plugin unter dem Benutzer des Wikis. Landlock und seccomp gelten weiter, aber auf Kerneln vor Landlock-ABI 9 kann es sich mit Unix-Sockets dieses Benutzers verbinden (siehe oben). Für den Betrieb ist der Läufer gedacht; ohne ihn nur zur Entwicklung.
- **Der Entwicklungsmodus** prüft keine Signatur. Signierte Pakete mit Vertrauensstufen folgen.

## Katalog (1-Klick-Installation)

Plugins aus dem Katalog (`plugins.catalog`, in der Datenbank oder als Festwerte in `config.yaml`) erscheinen unter *Katalog* mit einem Installations-Knopf:

```yaml
plugins:
  catalog:
    - id: acme.kanban
      name: Kanban board
      repo: github.com/acme/ewiki-kanban
      ref: v1.2.0
      description: Agiles Board als Elementtyp
```

## Kommandozeile

```bash
ewiki plugin list
ewiki plugin install github.com/acme/ewiki-kanban --ref v1.2.0 --build
ewiki plugin install ./mein-plugin
ewiki plugin enable acme.kanban
ewiki plugin disable acme.kanban
ewiki plugin remove acme.kanban --build
ewiki plugin build              # Neubau, danach: systemctl restart enterprisewiki

# Herkunft
ewiki plugin install github.com/fremd/plugin --accept-external   # externe Quelle: Warnung bestätigen
ewiki plugin sources list
ewiki plugin sources add https://git.example.com/wiki-plugins --note "unser Team"
ewiki plugin sources remove https://git.example.com/wiki-plugins
ewiki plugin sources check github.com/acme/ewiki-kanban
ewiki plugin sources external forbid   # oder: allow
```

Ohne `--accept-external` bricht die Installation aus einer externen Quelle mit der Warnung ab.

## Updates

*Administration → Updates* vergleicht die installierten Versionen mit dem neuesten GitHub-Release (oder, ohne Releases, dem höchsten Versions-Tag) des Kerns und aller Plugins, die in `plugin.json` ein `repo` angeben oder im Katalog stehen. Das Ergebnis wird eine Stunde zwischengespeichert; *Nach Updates suchen* prüft sofort.

- **Plugins:** *Aktualisieren* lädt das Release herunter, legt die alte Version unter `plugins/.backup` ab und baut das Wiki neu. Danach unter *Plugins* neu starten. Per CLI: `ewiki plugin updates`, `ewiki plugin update ID --build`.
- **Kern:** wird auf dem Server mit `scripts/update.sh` (oder dem Update-Timer) aktualisiert, mit Backup und automatischem Rollback; die Oberfläche zeigt nur an, dass ein Update verfügbar ist.

Private Repositorys: siehe [Zugangsdaten für private Quellen](#zugangsdaten-für-private-quellen). Für GitHub Enterprise siehe `plugins.updates` in [configuration.md](configuration.md).

## Vorlagen (Templates) und Positionen

Alle Vorlagen-Plugins sind „aktiv“, das heißt verfügbar. **Verwendet wird genau eine**: die unter *Administration → Einstellungen → Vorlage* gewählte (`ui.template`). Auf der Plugin-Seite ist sie als *Verwendete Vorlage* markiert; bei den anderen wechselt *Als Vorlage verwenden* direkt.

Jede Vorlage bietet Positionen, an denen Menüs (`core.menu`), Bausteine (`core.blocks`, Elemente vom Typ *Baustein*) und Widgets anderer Plugins erscheinen:

| Position | Wiki (`theme.wiki`) | Website (`theme.cms`) |
|---|---|---|
| `top-bar` | Leiste über dem Kopfbereich (z. B. Hinweise) | links in der dunklen Leiste ganz oben |
| `header-tools` | Suche, Sprache, Bearbeiten, Benutzer | rechts in der Leiste ganz oben |
| `header-nav` | Navigation im Kopfbereich | neben der Hauptnavigation |
| `cms-nav` | – | Hauptnavigation (automatisch: oberste Kategorien) |
| `hero` | – | volle Breite unter dem Kopfbereich (Banner) |
| `sidebar` | Seitenleiste mit Seitenbaum | Bereich unter dem Inhalt |
| `sidebar-bottom` | Seitenleiste unter dem Seitenbaum | – |
| `content-top`, `content-bottom` | über bzw. unter dem Inhalt jeder Seite | über bzw. unter dem Inhalt jeder Seite |
| `footer-1` … `footer-4` | – | Spalten im Fußbereich |
| `footer` | Fußbereich | unterste Zeile des Fußbereichs |

Bei der Wiki-Vorlage (`theme.wiki`) lässt sich die Seitenleiste auf allen Bildschirmgrößen über den Knopf im Kopfbereich ausblenden; der Zustand wird im Browser gemerkt.

### Einstellungen der Templates

Jedes Template bietet seine Einstellungen unter *Administration → Templates → Bearbeiten → Einstellungen* an, jedes Template mit eigenen Werten: das Wiki-Template (`theme.wiki`) seine Farben im hellen und im dunklen Schema (auch die Farbe der Überschriften im Inhalt; ohne eigene Wahl haben sie die Farbe des Texts), die Schriften von Text und Überschriften, das Logo, das Logo auf dunklem Hintergrund, die Bildmarke und die Bildmarke auf dunklem Hintergrund (schmale Bildschirme), die Höhe des Logos und die Breite der Seitenleiste. Jedes Feld zeigt die Vorgabe, die das Template mitbringt; *Zurücksetzen* führt dorthin zurück. Logos und Bilder sind hochgeladene PNG-, WebP- oder JPEG-Dateien (kein SVG). Templates mit dunklen Farben bieten außerdem das **Farbschema als Vorgabe** an (wie am Gerät eingestellt, hell oder dunkel); die Wahl einer Person hat immer Vorrang.

Templates aus Daten (siehe unten) bieten die Werte ihres Designs an: jede Farbe des hellen und, falls vorhanden, des dunklen Schemas (auch die Farbe der Überschriften), die Schriften, die Größe der Überschriften (normal wie im Wiki oder groß wie auf der Website), die Größe der Schrift, die Ecken, die Inhaltsbreite und das Logo, mit den Werten des Designs als Vorgaben. Dazu kommen die Bildmarke für schmale Bildschirme und, mit dunklen Farben, Logo und Bildmarke auf dunklen Farben. Der Server prüft das Design mit diesen Werten wie ein gespeichertes Design: Jedes Farbpaar braucht seinen Kontrast und jede Zeile ihren Platz. Ein Wert, der das verletzt, wird abgelehnt, und das Formular nennt den Grund sofort. Eine Kopie eines Templates aus Daten übernimmt die Werte ihres Originals als Werte ihres Designs und behält Bildmarke und Logos auf dunklen Farben als eigene Einstellungen. Ein endgültig gelöschtes Template verliert seine Einstellungen.

### Website-Templates einrichten

*Administration → Templates → Bearbeiten → Einstellungen*, für jedes der beiden Website-Templates einzeln (`theme.cms` und `theme.cms.modern`; gespeichert in `template_settings` in der Datenbank, API `PUT /api/v1/admin/templates/{id}/settings`, CLI `ewiki templates settings set`). Der Server prüft jeden Wert gegen die Liste, die das Template anmeldet. Ohne Änderung hat jede Einstellung die Vorgabe, die das Template mitbringt; *Zurücksetzen* führt dorthin zurück.

| Einstellung | Bedeutung |
|---|---|
| `logo`, `logo_light`, `logo_height` | Logo (hochgeladenes Bild) und helle Variante für den transparenten Kopfbereich über dem Startbild; Höhe in Pixel; im dunklen Schema zeigt der Kopf immer die helle Variante (ohne sie das normale Logo) |
| `primary_color`, `primary_color_dark` | Hauptfarbe (Links, Schaltflächen, aktive Navigation) im hellen und im dunklen Schema, `#rrggbb` |
| `page_bg`, `surface`, `text`, `heading`, `muted`, `line`, … (jeweils auch `_dark`) | die Farben der Seite in beiden Schemata; das Formular warnt, wenn Text weniger als 4,5 : 1 hat |
| `font`, `heading_font` | Schrift des Textes und der Überschriften |
| `mark`, `mark_on_dark` | die Bildmarke, auf schmalen Bildschirmen statt des Logos |
| `header` | `overlay`: Kopfbereich liegt transparent über dem Startbild und wird beim Scrollen weiß; `solid`: immer weiß |
| `hero_image`, `hero_title`, `hero_subtitle`, `hero_button_label`, `hero_button_link`, `hero_size` | Startbild nur auf der Startseite; Größe `large` oder `medium` |
| `banner`, `banner_image` | Seitentitel auf Unterseiten in einem Bild-Banner (ohne eigenes Bild wird ein Farbverlauf verwendet) |
| `copyright` | Text in der untersten Zeile, `{year}` wird durch das aktuelle Jahr ersetzt |
| `back_to_top` | „Nach oben“-Knopf beim Scrollen |

Logos und Bilder sind hochgeladene PNG-, WebP- oder JPEG-Dateien (kein SVG); die Speicherbereinigung löscht sie nicht, solange eine Einstellung auf sie verweist. `GET /api/v1/templates/{id}/settings` liefert die wirksamen Werte. Menüs legen Sie unter *Administration → Inhalte → Elemente → Nach Typ → Menü* an: Hauptnavigation an `header-nav` (ersetzt dann die automatische Navigation), Quicklinks an `top-bar`, Footer-Spalten mit Blöcken oder Menüs an `footer-1` … `footer-4`, rechtliche Links an `footer`.

Mit `?positions=1` an einer beliebigen Adresse (oder *Positionen auf der Seite anzeigen* unter *Menüs* bzw. *Blöcke*) sehen Administratoren alle Positionen mit Namen umrahmt. Menüs und Blöcke an einer Position, die die aktive Vorlage nicht hat, werden in der Verwaltung markiert und nicht angezeigt.

Mehrstufige Menüs: In horizontalen Positionen (`header-nav`, `top-bar`, `cms-nav`, `header-tools`) öffnen sich Untermenüs als Ausklapp-Menüs mit seitlichen Flyouts. In der Seitenleiste werden sie als aufklappbarer Baum gezeigt, im Fußbereich vollständig. Auf schmalen Bildschirmen und im Off-Canvas-Menü des CMS-Templates klappen sie untereinander auf. Templates passen das Aussehen über CSS-Variablen an: `--ewm-link`, `--ewm-link-hover-bg`, `--ewm-panel-bg`, `--ewm-panel-border`, `--ewm-accent`.

### Templates aus Daten (Template-Designer)

Neben Templates aus Code (Plugins, als Referenz) kennt das Wiki **Templates aus Daten**. Ein solches Template ist nur eine Beschreibung: Zeilen mit Bereichen und Positionen, Gestaltungswerte und die Ansichten für Tablet und Handy. Das Wiki baut daraus die Seite, mit demselben Code im Designer und auf jeder Seite. Was gestaltet wird, wird also genau so gezeigt.

- **Wo:** *Administration → Templates* hat zwei Ansichten mit Reitern. Die Übersicht enthält, was für alle Templates gilt: *Übersicht*, *Eigene Schriften*, *Importieren* und *Papierkorb*. Die *Übersicht* zeigt jedes Template als Karte mit einem Schema: wo seine Positionen auf einem Desktop, einem Tablet und einem Handy hochkant oder quer liegen (das Gerät wählen Sie über den Karten). Auf Tablet und Handy zeigt das Schema, welche Positionen hinter der Menü-Schaltfläche oder der Werkzeug-Schaltfläche liegen und was dort ausgeblendet ist. Die Karte sagt, welches Template für die Website aktiv ist und wie viele Kategorien es wählen (`GET /api/v1/admin/templates/usage`, CLI `ewiki templates usage`). Stehen Bausteine an Positionen, die das Template nicht (mehr) hat, etwa weil ein Template aus Daten eine Position verloren hat, zeigt die Karte eine Warnung mit diesen Bausteinen und wo sie platziert sind (`missing`); sie werden nicht angezeigt. Dieselbe Warnung steht im Reiter *Platzierungen* des Templates, die Zahl unter *Administration → Übersicht*. Wählen Sie mit *Für die Website verwenden* ein Template, das noch keine Platzierungen hat, bietet das Wiki an, die des bisherigen Templates zu übernehmen (alle Ebenen; Bausteine an Positionen, die das neue Template nicht hat, bleiben weg; das bisherige behält seine). *Bearbeiten* auf einer Karte öffnet die Ansicht dieses Templates (`/app/admin/templates?edit=ID`; *Alle Templates* oder die Zurück-Taste des Browsers führt zurück) mit den Reitern *Einstellungen*, *Positionen*, *Platzierungen* und, bei Templates aus Daten, *Designer*. *Positionen* zeigt, wie das Template aufgebaut ist: seine Bereiche und Positionen auf jedem Gerät. *Platzierungen* ordnet die Bausteine an diesen Positionen für die ganze Website, und zwar nur für dieses Template: Jedes Template hat seine eigenen Platzierungen, ein Wechsel des Templates lässt die des anderen unverändert (siehe Benutzer-Anleitung). Darunter stehen ein Verweis auf die Anordnung je Elementtyp (in der Ansicht des Typs unter *Administration → Inhalte → Elemente*) und die Kacheln für Dashboards (für alle Templates gleich). Der Reiter ersetzt die frühere Seite *Platzierung* (`/app/admin/placement` führt zu den Platzierungen des Templates der Website). Die Ansicht eines Templates ist eine Einheit: Die Reiter wechseln nur, was gezeigt wird, und behalten ihre Änderungen. *Speichern* und *Abbrechen* unter jedem Reiter speichern oder verwerfen die Änderungen aller Reiter zusammen (*Einstellungen*, *Platzierungen*, *Designer*); ein Reiter mit Änderungen sagt das in seinem Namen (*(geändert)*). Lässt sich ein Reiter nicht speichern (der Designer findet Probleme, der Server lehnt ab), öffnet sich sein Reiter und die Meldung nennt den Grund; die übrigen Änderungen bleiben. Wer die Ansicht mit Änderungen verlässt, die nicht gespeichert sind (*Alle Templates*, eine andere Seite), wird vorher gefragt. Aktionen, die sofort wirken (*Alles zurücksetzen*, *Standard-Bausteine anlegen*), bitten zuerst, die Änderungen zu speichern oder zu verwerfen. Kopieren und Importieren öffnen den Designer des neuen Templates. Templates aus Code lassen sich nicht ändern oder kopieren. Die beiden mitgelieferten Templates aus Daten (*Wiki (Daten)*, *Website modern (Daten)*) sind schreibgeschützt; zum Ändern kopieren Sie eines. Sie sind die Gegenstücke der Code-Templates *Wiki* und *Website (CMS) modern*: dieselben Farben im hellen und im dunklen Schema, dieselben Schriften, dieselben Bereiche an denselben Stellen; ein Browser-Test vergleicht sie auf Desktop, Tablet und Handy. Wie die Templates aus Code zeigen sie das Logo von Enterprise Wiki, solange weder das Design noch die Einstellungen ein eigenes Logo haben (mit dem Namen der Website daneben, wenn er nicht „Enterprise Wiki“ ist); ein eigenes Logo trägt den Namen der Website. Unter *Positionen der Seiten* wählt der Designer, welche Positionen einer Seite, einer Kategorieseite, der Bearbeitungsseite und des Dashboards das Template mitbringt; die Seite zeigt nur diese, und Bausteine werden nur dort platziert (Inhalt, Verwaltung einer Seite, Speichern und eine Spalte des Dashboards sind immer da). Was der Designer nicht ausdrücken kann und worin sie sich darum unterscheiden: ein Hintergrund oder eine Linie für einen einzelnen Bereich (die graue Seitenleiste und die Linien des Wikis) und der Knopf im Kopf, der die Seitenleiste ausblendet (der Designer kann einen eigenen Knopf neben der Spalte anbieten, der dort Platz braucht). Überschriften in einem Baustein mit eigenen Farben (Optionen der Bausteine) haben die Textfarbe des Bausteins, in jedem Template. Ein Bereich, in dem nichts platziert ist, braucht auf der Seite keinen Platz (ein leeres Menü schiebt die Werkzeuge nicht in eine zweite Zeile); die Vorschau der Positionen zeigt ihn trotzdem. Der Designer hat zwei Ansichten desselben Designs; eine Änderung in der einen steht sofort in der anderen:
  - **visuell:** der Aufbau (Zeilen von oben nach unten, Bereiche nebeneinander; auswählen, mit den Pfeil-Knöpfen verschieben, hinzufügen, löschen), die Eigenschaften einer Zeile oder eines Bereichs, die Ansichten für Tablet und Handy (automatisch oder von Hand angepasst und *Wieder automatisch*), Farben mit dem Kontrast jedes Paares und der nächsten Farbe, die reicht (*übernehmen*), Schrift, Größe, Ecken, Logo und Verhalten. Alles geht mit der Tastatur; Rückgängig und Wiederholen auch mit Strg+Z und Strg+Y;
  - der **Inhaltsbereich einer Seite** in derselben Ansicht, gebaut wie der Rahmen: Zeilen und Bereiche hinzufügen, verschieben, löschen; Positionen in einem Bereich ordnen, in einen anderen Bereich verschieben, entfernen oder hinzufügen; Breite durch Ziehen am Rand oder mit den Pfeiltasten, Mindesthöhe durch Ziehen am unteren Rand oder mit den Pfeiltasten (jeweils auch als Zahl). Pflicht-Positionen lassen sich nur verschieben, ein Bereich mit einer davon nicht löschen. Beim Lesen sind die Bereiche des Bearbeitens leer und nehmen keinen Platz ein. Ohne eigenen Aufbau nutzt das Template den des Kerns; *Aufbau des Kerns verwenden* kehrt dorthin zurück;
  - **als Text (JSON)**, beim Tippen geprüft.

  Jede Änderung prüft der Server sofort. An jeder Zeile sagt der Designer, wie viel Platz die Bereiche in jeder Ansicht brauchen und wie viel es gibt.
- **Vorschau:** das Wiki selbst mit dem Design, als Desktop (1280 px), Tablet (768 px) oder Handy (375 px), auf jeder Seite des Wikis, auch in einem eigenen Fenster. Der Schalter *Lesen/Bearbeiten* zeigt die Seite der Vorschau gelesen oder bearbeitet (bei einer Kategorie: eine neue Seite darin; gespeichert wird dabei nichts). Sie sehen sie nur selbst, mit Ihren Rechten; gespeichert wird erst beim Speichern. Die Vorschau misst, was wirklich Platz hat, zum Beispiel wie viele Einträge eines Menüs in eine Zeile passen und wie hoch ein klebender Kopf ist, und nennt es unter *Hinweise*. Ein klebender Kopf klebt nur bis zu einem Viertel der Fensterhöhe (`sticky_max_vh`); ist er höher, sagt der Hinweis das, in der Handy-Ansicht auch für ein quer gehaltenes Handy (etwa 360 px Fensterhöhe). In den mitgelieferten Templates aus Daten liegen auf Tablet und Handy darum auch die Werkzeuge (Suche, Sprache, Bearbeiten, Benachrichtigungen, Benutzermenü) hinter einem Knopf *Werkzeuge*. Der Baukasten schreibt CSS nur aus Werten mit sicherer Form; ein noch nicht geprüfter Entwurf kann also nichts anderes verändern.
- **Wer:** das Recht `core.template.design` (anlegen, kopieren, importieren, ändern, Papierkorb). Welches Template gilt, wählen weiter die Einstellungen der Website (`core.settings.manage`) und einer Kategorie (*Verwalten*).
- **Standard-Bausteine:** Ein Template kann sich Bausteine an seinen Positionen wünschen: Bausteine ohne Inhalt (etwa die Suche) sowie leere Menüs, Karussells oder Inhaltsblöcke, nie Inhalte. Im Reiter *Platzierungen* eines Templates listet *Standard-Bausteine* sie mit ihrem Zustand; ein Baustein, dessen Plugin nicht installiert oder ausgeschaltet ist, wird mit einer Warnung genannt (mit dem Weg zu *Plugins* für alle, die sie verwalten dürfen). *Standard-Bausteine anlegen* zeigt, was entsteht, legt dann an, was fehlt, und platziert es für die ganze Website, solange dieses Template gezeigt wird; bestehende Platzierungen bleiben, wie sie sind, und nichts entsteht doppelt. Ein Inhaltsblock braucht eine Kategorie, in der er liegt (eine, in der Sie Seiten anlegen dürfen). Braucht das Recht, die Website anzuordnen (`core.settings.manage`). Ein Template aus Daten nennt seine Standard-Bausteine im Designer unter *Standard-Bausteine* (Art, Name je Sprache, Position des Designs); sie werden mit dem Design gespeichert und geprüft.
- **Prüfungen im Server**, dieselben wie im Designer (`plugins/core_template/limits.json`):
  - genau ein Bereich ist der Inhalt der Seite, dazu mindestens ein weiterer Bereich (für das Benutzermenü);
  - überall, wo Teile nebeneinander stehen, muss Platz sein: bei den Bereichen jeder Zeile (nicht nur neben dem Inhalt) und bei den Positionen in einem Bereich (Anordnung `row`). Auf dem Desktop wird das immer geprüft, auf Tablet und Handy, wenn eine Ansicht sie nebeneinander lässt, sonst stehen sie untereinander. Die Meldung nennt, wie viel Platz nötig ist und wie viel es gibt;
  - ein klebender Kopf belegt höchstens ein Viertel der Fensterhöhe (`sticky_max_vh`); ist er höher, etwa auf dem Handy quer oder mit offener Schublade, scrollt er mit der Seite und verdeckt so nie Inhalt oder Fokus;
  - jedes Farbpaar hat genug Kontrast (Text 4,5:1, Bedienelemente und Fokus 3:1), auch in den dunklen Farben;
  - Kopf und Fuß sind Zeilen mit der Rolle `banner` oder `contentinfo`; nebeneinanderliegende Zeilen bilden eine Landmarke;
  - mehrere Navigationen oder Seitenspalten brauchen verschiedene Beschriftungen; Positionen der Seiten selbst (`element-…`, `category-…`) sind im Rahmen nicht erlaubt;
  - der **Inhaltsbereich einer Seite** (`page`): 1 bis 10 Zeilen, je Zeile bis zu 8 Bereiche mit mindestens einer Position; jede Position einer Seite höchstens einmal; die Pflicht-Positionen (Inhalt, Werkzeugleiste, Infoleiste, Formatierungsleiste, Eigenschaften, Pflichtfelder, Bedienfeld) immer; Breite 8 bis 40 rem oder der Rest der Zeile;
  - die **Mindesthöhe** eines Bereichs (Rahmen und Seite) 2 bis 40 rem oder so hoch wie der Inhalt; ein Bereich wächst immer mit seinem Inhalt, nichts wird abgeschnitten;
  - nur Schriften des Wikis selbst und Bilder des Wikis (`/api/v1/files/…`, PNG, WebP oder JPEG; kein SVG); unbekannte Felder werden abgelehnt.
- **Hell und dunkel:** Unter *Gestaltung → Dunkle Farben* bietet ein Template mit *Dunkle Farben anbieten* eine zweite Palette (in den Tokens unter `dark`, dieselben 13 Farben). Der erste Vorschlag nimmt die dunklen Farben des Wikis für Flächen und Text und hellt Hauptfarbe, Link und Fokus des Designs so weit auf wie für den Kontrast nötig; jede Farbe lässt sich ändern, mit eigener Kontrastliste und *übernehmen*. Mit dunklen Farben folgt das Template der Wahl jeder Person (Profil, Baustein *Hell und dunkel*); ohne Wahl gilt *Farbschema ohne Wahl der Person* (`options.color_scheme`: `system`, `light`, `dark`; Vorgabe `system`). Ohne dunkle Farben bleibt das Template hell. Die Vorschau zeigt beide Schemata (*Farbschema der Vorschau*).
- **Ansichten:** Tablet und Handy ergeben sich nach Regeln aus dem Desktop: Seitenspalten neben dem Inhalt und die Menüs des Kopfs kommen in Schubladen (ein Knopf öffnet sie, Escape schließt sie), Bereiche, die nicht passen, rutschen in die nächste Zeile oder untereinander. Eine Zeile kann ihre Ansicht auch von Hand festlegen (`tablet`, `mobile`: `stack`, `hidden`, `drawer`, `widths`). **Eigenes CSS:** Ist es in den Einstellungen erlaubt (`ui.custom_css`), hat der Designer unter *Gestaltung* ein Feld *Eigenes CSS*; es prüft beim Tippen nach denselben Regeln wie der Server (`limits.json`, Abschnitt `css`). **Auch auf dem Desktop** kann ein Bereich in einer Schublade liegen (`desktop`: nur `drawer`), zum Beispiel das Menü als „Burger-Menü“; er liegt dann in jeder Ansicht in einer Schublade und braucht in der Zeile keinen Platz.
- **Verhalten** (Designer: *Verhalten* und die Eigenschaften einer Zeile oder eines Bereichs):
  - der klebende Kopf kann **niedriger werden**, sobald die Seite gescrollt ist (`header_shrink`), und **beim Hinunterscrollen verschwinden** (`header_hide`); er kommt beim Hinaufscrollen zurück und immer, wenn der Tastatur-Fokus in ihm ist, so verdeckt er nie, was den Fokus hat. Beides setzt `sticky_header` voraus;
  - der Kopf kann **auf einem Hero-Banner liegen** (`header_overlay`): Auf Seiten, die direkt unter dem Kopf mit einem Hero-Banner beginnen, hat der Kopf keinen eigenen Hintergrund und nimmt die Textfarbe des Banners an (deren Kontrast das Banner geprüft hat); das Banner reicht über die ganze Breite unter ihn. Seinen Hintergrund bekommt er zurück, solange ein Menü oder eine Schublade von ihm offen ist, und – wenn er klebt – sobald das Banner weggescrollt ist. Steht eine Seitenspalte neben dem Inhalt oder etwas über dem Banner (ein Titel, ein Pfad), bleibt der Kopf, wie er ist;
  - den **Pfad** (Brotkrumen) für ein Template ein- oder ausschalten: Der Pfad ist der Baustein *Pfad der Seite* (`core.element.path`) und auf Kategorie-Seiten *Kategorie: Pfad* (`core.category.path`); unter *Administration → Platzierung* bekommen beide auf der Ebene *Template* für dieses Template keine Position (oder eine andere), und Kategorien, Elementtypen oder einzelne Seiten können ihn wieder zeigen;
  - eine Seitenspalte (Rolle `complementary`) kann beim Scrollen **neben dem Inhalt sichtbar bleiben** (`sticky`; ist sie höher als das Fenster, scrollt sie in sich) und sich **mit einem Knopf ausblenden** lassen (`collapsible`; der Browser merkt sich die Wahl). Beides wirkt nur auf dem Desktop; auf Tablet und Handy folgt die Spalte der gestalteten Ansicht. Nicht zusammen mit einer Schublade auf dem Desktop;
  - eine Fußzeile (Rolle `contentinfo`) kann sich **auf dem Handy auf- und zuklappen** (`collapse_mobile`): Jeder Bereich zeigt nur seinen Namen, ein Tippen öffnet ihn. Dann braucht jeder Baustein einen Namen (`label`);
  - **nur den Inhalt drucken** (`print_plain`): Kopf, Fuß, Seitenspalten und Knöpfe werden beim Drucken weggelassen.
  - **gerahmtes Layout** (`boxed`): die ganze Seite – Kopf, Inhalt und Fuß – ist ein Kasten in der Inhaltsbreite in der Mitte des Fensters, außen herum der gedämpfte Hintergrund; ohne diese Wahl reichen die Zeilen über das ganze Fenster. Jede Zeile hat dann höchstens die Inhaltsbreite, und die Prüfung des Platzes rechnet damit.
- **Breiten mit der Maus:** Die Eigenschaften einer Zeile zeigen die Breiten auf dem Desktop als Balken; ziehen Sie am Rand eines Bereichs oder nutzen Sie darauf die Pfeiltasten (Bild auf/ab: 4 rem). **Standard-Positionen:** Verlässt eine Position das Template, an der Bausteine als Vorgabe stehen, nennt der Designer diese Bausteine und fragt vorher. **Leere Positionen** sind in der Vorschau mit ihrem Namen markiert, im Wiki nicht.
- **Rechte je Template:** *Rechte* in der Liste der Templates legt fest, wer ein Template ändern und wer es verwalten darf (seine Rechte, den Papierkorb, sein eigenes CSS): Personen, Gruppen, Rollen oder alle Angemeldeten. Niemand eingetragen: alle Gestaltenden dürfen. Nur Verwaltende eingetragen: nur sie dürfen es auch ändern. Diese Rechte schränken nur ein: Ohne `core.template.design` geben sie nichts; Administratoren dürfen immer; niemand kann sich selbst das Verwalten nehmen. Andere können das Template weiter ansehen und kopieren (sein Design ist ohnehin öffentlich). Änderungen der Rechte stehen im Audit.
- **Eigene Schriften:** Der Reiter *Eigene Schriften* lädt eine Schrift als eine oder mehrere Dateien in den üblichen Formaten hoch (WOFF2, WOFF, TTF, OTF), zum Beispiel normal, fett und kursiv, oder eine variable Schrift mit allen Stärken; Stärke und Stil werden aus den Dateinamen übernommen und lassen sich ändern. Nennen Sie ihre Lizenz (SIL OFL 1.1, Apache 2.0, MIT oder eine andere mit einem Hinweis, woher das Recht kommt) und bestätigen Sie, dass sie auf dieser Website verwendet werden darf; beides steht im Audit. Das Wiki liefert die Datei unverändert selbst aus (`/api/v1/x/core.template/fonts/ID/files/N`), nie von fremden Servern; öffentlich ist sie nur, solange ein Template außerhalb des Papierkorbs sie verwendet. Weil die Datei nicht verändert wird (keine Umwandlung, keine Teilmenge), gilt die Regel der OFL zu reservierten Schriftnamen für veränderte Fassungen nicht. Eine Schrift, die ein Template verwendet (auch im Papierkorb) oder die in den Einstellungen eines Templates gewählt ist, lässt sich nicht entfernen. Ein exportiertes Template mit eigener Schrift braucht im anderen Wiki dieselbe Schrift. Grenzen: `core.template.fonts`, `core.template.font_kb`, `core.template.font_upload_kb`.
- **Jede Schrift funktioniert:** Das Wiki bringt Inter (Text) und Poppins Bold (Überschriften des Wiki-Templates) mit und liefert sie selbst aus, damit das Layout auf jedem Rechner gleich ist. Ein Template oder Design darf jede andere Schrift wählen, breiter oder schmaler: Reihen von Schaltflächen brechen um, lange Wörter werden in schmalen Kästen getrennt, Kästen mit Text wachsen mit, statt ihn abzuschneiden. Die Browser-Tests prüfen das bei jeder Änderung mit einer breiten und einer schmalen Schrift, Text in 200 % und den Textabständen nach WCAG 1.4.12 (siehe Entwickler-Dokumentation, Prüfungen der Barrierefreiheit). Ein Design mit eigener Überschriftenschrift behält sie.
- **Ein Template zuerst ausprobieren:** *Nur für mich* zeigt das Wiki mit einem Template nur Ihnen, in diesem Browser; ein Balken oben auf jeder Seite sagt das und beendet es, oder verwendet es mit dem Recht für die Einstellungen für alle. Kategorien mit eigenem Template behalten es. Auch eine Kategorie kann ein Template zuerst bekommen (Einstellungen der Kategorie).
- **Versionen und Papierkorb:** Jedes Speichern ist eine Version (höchstens `core.template.versions`); ein verwendetes Template kann nicht in den Papierkorb. Höchstens `core.template.count` Templates.
- **Export und Import** als Datei (`format: ewiki-template`).

## Externe Suchmaschine

Für sehr große Datenbestände kann die Volltextsuche **OpenSearch/Elasticsearch** (ab 7.10 bzw. OpenSearch 1.x) oder **Meilisearch** (ab 1.3) verwenden: bessere Relevanz, Tippfehler-Toleranz, Entlastung der Datenbank. Einrichtung unter *Administration → Suchmaschine*: Suchmaschine wählen, URL, Indexname und Zugangsdaten eintragen, *Verbindung testen*.

- PostgreSQL bleibt die Referenz. Jede Änderung (Speichern, Verschieben, Tags, Papierkorb, Wiederherstellen, Löschen) landet über Datenbank-Trigger in einem Änderungsprotokoll; ein Hintergrundjob überträgt sie alle 10 Sekunden. Nach einer Änderung von Suchmaschine, URL oder Index sowie mit *Index neu aufbauen* wird der Index vollständig neu erstellt.
- Gesucht wird extern erst, wenn der Index vollständig aufgebaut ist. Bis dahin, bei Fehlern der Suchmaschine und bei deaktiviertem Plugin antwortet automatisch die eingebaute Suche. Die Antwort der Such-API enthält dazu `engine`.
- Zu jedem Dokument speichert die Suchmaschine, wer es sehen darf (Benutzer, Gruppen, Rollen, angemeldete Personen, Gäste; Administratoren sehen alles). Jede Suche filtert danach. So findet jede Person ihre Seiten, auch wenn es zum Suchbegriff viel mehr Seiten gibt, die sie nicht sehen darf. Eine Änderung der Rechte überträgt das Wiki innerhalb von Sekunden in den Index.
- Danach prüft das Wiki jeden Treffer noch einmal selbst mit den aktuellen Rechten, ebenso Papierkorb und Tags. Ein veralteter oder fehlerhafter Index zeigt deshalb nie mehr, als jemand sehen darf.
- Die Suchmaschine enthält Seiteninhalte und die Kennungen der Berechtigten. Sie muss nicht öffentlich erreichbar sein und sollte es auch nicht sein; schützen Sie sie mit Zugangsdaten.
- Die eingebaute Suche (PostgreSQL) filtert genauso schon in der Abfrage nach den Bereichen, die jemand sehen darf.
- Die automatischen Tests laufen gegen die jeweils neueste Version von OpenSearch, Elasticsearch und Meilisearch (Indexaufbau, Änderungen, Rechte, Tags, Tippfehler, Ausfall der Suchmaschine). Ältere Versionen ab den oben genannten werden nicht automatisch getestet; bitte vor dem Produktiveinsatz mit Ihrer Version prüfen (*Verbindung testen*, *Index neu aufbauen*, Anzahl der Dokumente vergleichen).
- Für Elasticsearch wählen Sie die Suchmaschine *OpenSearch / Elasticsearch*.

## Manuelle Installation

Plugin-Verzeichnis (mit `plugin.json`, Go-Dateien und optional `web/`, `locales/`, `migrations/`) in den Plugin-Ordner kopieren – der laufende Server baut es automatisch (siehe oben). Ohne laufenden Server:

- Quellinstallation: `go run ./tools/genplugins` und `./scripts/build.sh`, dann den Dienst neu starten.
- Full-Image: `docker compose exec wiki ewiki plugin build` (oder einfach `docker compose restart wiki`, dann wird beim Start gebaut).

## Sicherheit

Core-Plugins sind vollwertiger Code mit Zugriff auf Datenbank und Server. Installieren Sie nur Core-Plugins aus vertrauenswürdigen Quellen und mit fester Version (`ref`), siehe [Herkunft von Core-Plugins](#herkunft-von-core-plugins). Installieren, Aktualisieren und vertrauenswürdige Quellen sind Sache der Instanz-Administratoren. Jede Installation (mit Herkunft, Quelle, Commit und Bestätigung), Entfernung, (De-)Aktivierung und jede Änderung der vertrauenswürdigen Quellen wird protokolliert.

## Mitgelieferte Plugins

| ID | Art | Beschreibung |
|---|---|---|
| `auth.local` | Authentifizierung | lokale Konten, immer zuerst, erforderlich |
| `auth.ldap` | Authentifizierung | LDAP / Active Directory |
| `auth.oidc` | Authentifizierung | OpenID Connect (Keycloak, Entra ID, …) |
| `auth.shib` | Authentifizierung | Shibboleth / SAML 2.0 |
| `mfa.totp` | Anmeldefaktor | Code einer Authenticator-App (RFC 6238) |
| `mfa.email` | Anmeldefaktor | Einmal-Code per E-Mail an die Haupt-Adresse |
| `mfa.network` | Anmeldefaktor | erlaubte Netze je Person (stiller Faktor, wahlweise für alle Sitzungen, API-Keys und Feed-Links durchgesetzt) |
| `mfa.webauthn` | Anmeldefaktor | Passkeys und Sicherheitsschlüssel (FIDO2), auch Anmeldung ohne Passwort |
| `signature.passkey` | Signatur | Entscheidungen (z. B. Freigaben in Workflows) mit Passkey oder Sicherheitsschlüssel signieren, fortgeschrittene elektronische Signatur |
| `signature.smime` | Signatur | ausgehende E-Mails mit S/MIME signieren (Zertifikate der Organisation und persönliche), Ablaufwarnungen, zweites Siegel für Nachweise |
| `office.collabora` | Office | Office-Dateien in Collabora Online öffnen und bearbeiten (WOPI) |
| `office.onlyoffice` | Office | Office-Dateien in OnlyOffice Docs öffnen und bearbeiten (OnlyOffice-API oder WOPI) |
| `office.m365` | Office | Word-, Excel- und PowerPoint-Dateien in Microsoft 365 für das Web (WOPI, nur mit CSPP) |
| `core.attachment` | Elementtyp | Dateien (PDF, Office, Bilder, Video) mit Vorschau und Volltext |
| `core.html` | Elementtyp | Seiten mit WYSIWYG oder Markdown |
| `core.menu` | Menü | beliebig viele, auch mehrstufige Menüs an jeder Position der Vorlage. Ziele sind Kategorien, Elemente, Links oder andere Menüs (*Administration → Inhalte → Elemente → Nach Typ → Menü*). **Ein Menü ist ein Element** vom Typ *Menü*: Ein neues Menü liegt in der Kategorie *Website* mit der Regel, dass alle es sehen dürfen (es kann auch in einer anderen Kategorie liegen, mit deren Rechten). Es hat Versionen, lässt sich samt Platzierungen aus dem Papierkorb zurückholen und steht nie in der Suche oder in Listen. Ein Menü sieht nur, wer es sehen darf; seine Einträge nur, wer ihre Ziele sehen darf. Anlegen, Ändern und Löschen brauchen das Recht *Menüs bearbeiten* (`core.menu.edit`) **und** die Rechte am Element. Ein Menü hat eine Sprache: Die Beschriftungen seiner Einträge tragen die Sprachen. |
| `core.blocks` | Allgemein | **Bausteine als Elemente:** Ein Element vom Typ *Baustein* liegt in einer Kategorie (deren Rechte, Versionen, Entwürfe, Übersetzungen), wird wie eine Seite geschrieben (Editor mit allen Bausteinen) und erscheint an Positionen des Templates: in der Kategorie (wahlweise nur auf ihrer Seite, mit oder ohne Unterkategorien), auf einer Seite oder auf der ganzen Website. Es steht nie in der Suche oder in Seitenlisten. Auf der Seite des Bausteins zeigt *Wo dieser Baustein erscheint* alle Platzierungen; *Baustein platzieren* fügt eine hinzu. **Ein Baustein, der auf der ganzen Website erscheint** (Ebene Template, Website oder Elementtyp), lässt sich nur mit dem Recht *Bausteine der ganzen Website bearbeiten* (`core.blocks.edit`) ändern, verschieben oder löschen, damit niemand mit Rechten in einer Kategorie still Inhalt auf allen Seiten ändert. **Eine Seite als Fußzeile:** ein Baustein mit `::include{page=ID title=false}` an der Position `footer`; Spalten mit `:::grid`. Einbindungen zählen auch hier zur Grenze `core.content.includes_per_page` |
| `core.macros` | Makros | Inhaltsverzeichnis, Unterseiten, Zuletzt geändert (mit Quellen), Neuigkeiten aus mehreren Quellen und RSS/Atom-Feeds, Hinweis-Boxen, Aufklappbereich, Status-Label, Spalten, Bildergalerie, Seite einbinden, Auszug, Anker, Seitenbaum, Suchfeld, Seite aus Vorlage anlegen, Anhänge. Codeblöcke färbt der Browser mit highlight.js (BSD-3-Clause), geladen nur für Seiten mit Code. **Formeln** (`:math{tex="…"}` oder ein Codeblock ```` ```math ````) setzt der Browser mit Temml (MIT) als MathML, geladen nur für Seiten mit Formeln. Der Server schreibt nur den TeX-Text; in die Seite kommt ein neu gebauter MathML-Baum aus einer festen Liste von Elementen und Attributen (keine Links, keine Stile, kein HTML). Es gibt keine mitgelieferte Mathe-Schrift; der Browser nimmt die Mathe-Schrift des Systems. *Seite einbinden* zeigt nur, was die lesende Person sehen darf, und nie Inhalt, der strenger eingestuft ist als die einbindende Seite; die Grenze `core.content.includes_per_page` zählt Einbindungen über alle Ebenen |
| `core.layout` | Makros | Layout-Bausteine: Abschnitt, Hero, Karten, Button, Abstand, Raster, Überschrift, Trenner, Knopfgruppe, Handlungsaufruf, Reiter, Akkordeon, Symbol, Symbolbox, Symbolliste (erbt von `core.macros`). Die Symbole sind eine freie Sammlung (MIT), die mit dem Programm ausgeliefert und vom Wiki selbst bereitgestellt wird, eine Datei je Symbol |
| `macro.shell` | Makro | Ausgabe eines Shell-Befehls, nur nach exakter Freigabe durch einen Superadmin, standardmäßig aus |
| `macro.http` | Makro | Ergebnis eines HTTP-Abrufs, nur Adressen aus der Allow-Liste |
| `core.comments` | Allgemein | Kommentare und Antworten unter Seiten |
| `core.share` | Allgemein | Seiten und Kategorien mit Personen, Gruppen und Rollen teilen (ändert keine Rechte) |
| `core.mentions` | Allgemein | @Erwähnungen in Seiten und Kommentaren mit Vorschlägen beim Tippen |
| `core.reactions` | Allgemein | Emoji-Reaktionen auf Seiten, Kategorien und Kommentare; jedes Emoji, Sperrliste unter *Administration → Reaktionen*; Benachrichtigung des Autors (E-Mail standardmäßig aus) |
| `core.favorites` | Allgemein | persönliche Favoriten (Stern bei Seiten und Kategorien), Liste als Baustein der Platzierung (Vorgabe: Seitenleiste; dort ausgeblendet nur im Profil) und im Profil |
| `core.properties` | Allgemein, Makro | Eigenschaften für Elemente jedes Typs: Definitionen global und pro Kategorie (vererbt) mit über 30 Typen, Pflicht, Vorgabe, Elementtypen, Rechten (wer sieht, wer ändert); freie Eigenschaften (pro Kategorie erlaub- oder verbietbar, Plugin-Einstellung `free`); laufende Nummern und Formeln; Verlauf; Makro „Eigenschaften-Bericht“ mit 13 Darstellungen. Rechte: `core.properties.admin` (global), `core.properties.define` und `core.properties.free` (Kategorie) |
| `content.propdb` | Element | Eigenschaften-Datenbank: Elemente aus Quellen interaktiv als Tabelle, Karten, Board, Kalender, Zeitleiste oder Diagramm, mit Filtern, Bearbeiten und neuen Einträgen (braucht `core.properties`) |
| `core.carousel` | Allgemein | Karussells an Positionen der Vorlage: Neuigkeiten (Option „Als Neuigkeit“ beim Veröffentlichen), eigene Folien, externe RSS/Atom-Feeds, Elemente beliebiger Quellen (*Administration → Inhalte → Elemente → Nach Typ → Karussell*). **Ein Karussell ist ein Element** vom Typ *Karussell*: Ein neues liegt in der Kategorie *Website* mit der Regel, dass alle es sehen dürfen (oder in einer anderen Kategorie, mit deren Rechten); seine Einstellungen haben Versionen, es kommt mit Folien und Platzierungen in den Papierkorb und steht nie in der Suche. Ein Karussell sieht nur, wer es sehen darf; Neuigkeiten lassen sich nur in Karussells veröffentlichen, die man sehen darf. Ein Karussell oder seine Folien ändern braucht *Karussells verwalten* (`core.carousel.manage`) **und** die Rechte am Element |
| `core.megamenu` | Menü (optional) | Darstellung „Mega-Menü“ für waagrechte Menüs: breite Panels mit Spalten, Überschriften und Beschreibungen (Auswahl im Menü unter *Darstellung*) |
| `workflow.process` | Elementtyp | Abläufe wie Bewerbungen oder Genehmigungen: Formular, Aufgaben, Freigaben (Vier-Augen), Bedingungen, E-Mails, Webhooks, Wartezeiten, Erinnerungen; Workflow 2: Auslöser (Zeitplan, Seitenänderungen, Ereignisse, Konten und Gruppen, signierter eingehender Webhook), Schritte Nachricht, Werte/Formeln, HTTP-Abfrage, Seite anlegen, Eigenschaften, Berechtigungen (auch befristet), Gruppenmitgliedschaft, Seite verschieben, Datei erzeugen, Kalendereintrag, weiterer Workflow, parallele Zweige; Entscheidungslinks in E-Mails, Testlauf, Auswertung, Aufbewahrung; Fristen mit Arbeitstagen (Feiertage unter *Administration → Workflow*), Warnungen und Eskalation |
| `content.blog` | Elementtyp, Makro | Blog aus den Seiten einer Kategorie und weiteren Quellen: Anrisstexte, Layouts, Suche im Blog, Tags, Atom/RSS; Makro „Blogbeiträge aus mehreren Quellen“ |
| `content.forms` | Elementtyp | Webformulare: alle üblichen Felder, Bedingungen, Prüfregeln, Uploads mit Prüfung (Dateityp nach Inhalt, Office-Makros, aktive PDF-Inhalte, optional ClamAV und/oder ICAP), Raster oder frei platziert, Schritte, berechnete Werte, Wiederholgruppen, Unterschrift, Rechenaufgabe gegen Bots; Einsendungen speichern, exportieren, per E-Mail, Webhook, in eine Eigenschaften-Datenbank oder an einen Workflow; Einstellungen `clamd` und `icap` unter *Administration → Formulare*; Makro „Formular-Ergebnisse“ |
| `content.faq` | Elementtyp, Makro | FAQ aus Kategorien und Seiten (plus weitere Quellen): aufklappbare Abschnitte und Fragen, Sofort-Filter, Atom/RSS; Makro „FAQ aus mehreren Quellen“ |
| `content.events` | Elementtyp | Veranstaltungskalender: Monat/Woche/Liste, Serien, Anmeldung mit Warteliste, E-Mail-Erinnerungen, iCal-Abo, weitere Kalender und iCal-Abonnements als Quellen, Makro „Nächste Termine“ |
| `content.category` | Elementtyp (Pflicht) | Kategorieübersicht (Beschreibung und Schlagwörter, Seiten in einer der zehn Darstellungen, Unterkategorien) Kategorie-Seiten-Liste (nur die Seiten) und Unterkategorien-Liste (die Unterkategorien einer Kategorie oder der obersten Ebene als Karten oder Liste, 1–5 Ebenen, auf Wunsch mit Beschreibungen und Seiten; früher ein eigenes Plugin) sowie Seite aus anderer Kategorie (zeigt immer das Original). Die Darstellung gehört zum Element; gezeigt wird die Kategorie der Seite oder eine gewählte, nur mit dem, was die lesende Person sehen darf. API: `GET /api/v1/x/content.category/elements/{id}/overview` |
| `content.handbook` | Elementtyp | Handbuch: Seiten aus Quellen (Kategorien mit oder ohne Unterkategorien, einzelne Seiten) als Kapitel, gelesen im Handbuch mit Navigation und *Zurück*/*Weiter*, wahlweise mit Titelblatt. Zeigt immer die Originale, nur was die lesende Person lesen darf. Experteneinstellung `content.handbook.chapters`. API: `GET /api/v1/x/content.handbook/elements/{id}/chapters`, `…/chapters/{chapter}` |
| `content.team` | Elementtyp | Team-Seite aus Gruppen mit wählbaren Angaben aus der Visitenkarte bzw. dem Identity Provider. Eine Gruppe fügt nur hinzu, wer sie und ihre Mitglieder auflisten darf (eigene Gruppen mit `core.groups.list_own` und `core.users.list_own`, alle mit `core.groups.list_all` und `core.users.list_all`); vorhandene Gruppen bleiben für alle, die die Seite bearbeiten. **Gäste** sehen nur Name, Funktion, Abteilung und Foto (nach der Foto-Regel der Person); Kontaktdaten (E-Mail, Telefon, Mobilnummer, Büro, „Über mich“, Gruppen, Attribute) nur, wenn die Seite *Kontaktdaten auch Gästen zeigen* hat. Das setzt nur, wer das Recht *Kontaktdaten öffentlich zeigen* (`content.team.public`) hat; ohne das Recht bleibt eine öffentliche Seite öffentlich, solange Gruppen und Felder gleich bleiben. Attribute des Identity Providers (`attr:…`) wählt nur, wer Benutzer verwaltet (`core.users.manage`). Dazu die Bausteine *Profilkarte* und *Personen einer Gruppe* für beliebige Seiten. Sie zeigen nur Personen, die die lesende Person auflisten darf; Gäste sehen keine. |
| `content.notes` | Elementtyp | Gemeinsame Notizen: direkt in der Seitenansicht live gemeinsam schreiben, automatisch gespeichert (Besprechungen, Brainstorming, Aufgabenlisten) |
| `search.external` | Allgemein | OpenSearch/Elasticsearch oder Meilisearch für die Volltextsuche |
| `theme.wiki` | Template | Dokumentations-Layout mit Seitenbaum; Text in Inter, Überschriften in Poppins Bold (der Schrift des Logos) |
| `theme.cms` | Template | Website, klassisch (Hochschule, Organisation): Hauptnavigation, transparenter Kopfbereich über dem Startbild, Titel-Banner, Footer-Spalten |
| `theme.cms.modern` | Template | Website, modern und neutral: erbt Aufbau, Positionen und Einstellungen von `theme.cms`, eigene Gestaltung (Schrift Inter, Glas-Kopfbereich, linksbündiges Startbild, abgerundete Karten) |
| `example.notice` | Elementtyp (Beispiel) | Hinweisbox, erbt von `core.html` |

Eigene Plugins entwickeln: [Plugins entwickeln](../developer/plugins.md)
