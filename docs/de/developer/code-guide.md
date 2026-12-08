# Entwickler-Leitfaden: Was steht wo

Dieser Leitfaden sagt für jeden Bereich des Wikis, in welchem Ordner und in welcher Datei er liegt und was dort geschieht. Er ist für neue Entwicklerinnen und Entwickler und für alle, die die Ursache eines Fehlers suchen. Wer Code anlegt, verschiebt oder umbenennt, zieht diesen Leitfaden im selben Pull Request nach; `go run ./tools/docscheck` prüft, dass jede verlinkte Datei existiert und jedes Paket und jedes Plugin genannt ist. Wie die Teile zusammenspielen, beschreibt [architecture.md](architecture.md), Plugins [plugins.md](plugins.md) und [sdk-plugins.md](sdk-plugins.md), die API [api.md](api.md) und die Sicherheitstests [security-testing.md](security-testing.md).

## Konventionen

- **Ein Bereich, eine Datei.** Eine Datei heißt nach dem, was sie tut: Die Routen der API für Webhooks stehen in `internal/server/api_webhooks.go`, der Dienst dahinter in `internal/webhook/`. Auch Tests heißen nach ihrem Thema (`webhooks_test.go`).
- **Handler sind dünn, Dienste prüfen.** Eine Route in `internal/server` liest die Anfrage und ruft einen Dienst. Der Dienst (`content`, `auth`, `media` …) prüft das Recht selbst, so nehmen API, Kommandozeile und Plugins denselben Weg.
- **Jede Route hat eine Aktion.** Über jeder Route steht `// action: <id>`; der Eintrag im Aktionsregister (`internal/actions/core/*.yaml`, `plugins/*/actions.yaml`) beschreibt sie: Recht, Kommandozeile, Oberfläche, Beispiele. Wer die Aktions-ID sucht, findet Route, Befehl und Tests auf einmal.
- **Kommentare sagen, warum.** Jedes Paket beginnt mit einem Paketkommentar; lesen Sie ihn zuerst. Kommentare nennen die Regel, die gilt (Sicherheit, Grenzwert, Transaktion), nicht, was die nächste Zeile tut.

## Die Ursache eines Fehlers finden

Beginnen Sie dort, wohin das Anzeichen zeigt:

| Anzeichen | Wo zuerst suchen |
|---|---|
| `403` mit Code `forbidden` | die Prüfung im Dienst ([`internal/acl/`](../../../internal/acl/), [`internal/perm/`](../../../internal/perm/)); die Route in `internal/server/api_*.go`; mit `--as`: [`internal/identity/`](../../../internal/identity/) |
| `403` mit Code `waf_blocked` | die Firewall des Wikis: das Protokoll des Servers (`waf:` nennt die Regeln), [`plugins/core_waf/exclusions.conf`](../../../plugins/core_waf/exclusions.conf) |
| `500` oder `request failed` im Protokoll | die Protokollzeile nennt Methode und Pfad; den Pfad in `internal/server/` suchen (oder `plugins/*/` für `/api/v1/x/…`); Fehler sind in [`internal/apperr/`](../../../internal/apperr/) typisiert |
| Das Wiki startet nicht | Konfiguration [`internal/config/`](../../../internal/config/), Datenbank und Migrationen [`internal/db/db.go`](../../../internal/db/db.go) (eine veraltete Entwicklungsdatenbank wird dort abgelehnt), Verdrahtung [`internal/app/app.go`](../../../internal/app/app.go) |
| Ein Text fehlt oder ist englisch | `internal/i18n/locales/` und `plugins/*/locales/` (Oberfläche), `internal/apperr/locales/` (Fehlermeldungen); gesammelt von [`internal/i18n/i18n.go`](../../../internal/i18n/i18n.go) |
| Eine Seite sieht falsch aus | die Ansicht in `web/src/views/`, Stile in `web/src/styles/`, das Template in [`plugins/core_template/`](../../../plugins/core_template/); der Inhalt einer Seite wird in [`internal/content/macros.go`](../../../internal/content/macros.go) bereinigt und dargestellt |
| Ein Baustein (Makro) zeigt nichts oder Falsches | das Plugin des Bausteins ([`plugins/core_macros/`](../../../plugins/core_macros/), [`plugins/core_layout/`](../../../plugins/core_layout/) oder das in der Bausteinliste genannte), Darstellung in [`internal/content/macros.go`](../../../internal/content/macros.go) |
| Eine E-Mail oder Benachrichtigung kommt nicht an | *Administration → E-Mail* (Postausgang), [`internal/mail/`](../../../internal/mail/), [`internal/notify/`](../../../internal/notify/); Folgearbeit von Änderungen: [`internal/content/changes.go`](../../../internal/content/changes.go) und der Worker in [`internal/worker/`](../../../internal/worker/) |
| Die Anmeldung scheitert | [`internal/auth/service.go`](../../../internal/auth/service.go) (Kette der Verfahren), das Plugin des Verfahrens (`plugins/auth_*`, `plugins/mfa_*`), Routen in [`internal/server/api_auth.go`](../../../internal/server/api_auth.go) und [`internal/server/api_sso.go`](../../../internal/server/api_sso.go) |
| Die Suche findet zu viel oder zu wenig | [`internal/content/search.go`](../../../internal/content/search.go) (PostgreSQL), [`plugins/search_external/`](../../../plugins/search_external/) (externe Suchmaschinen); die Rechte wirken in der Suche selbst |
| Ein Workflow-Schritt läuft nicht | [`plugins/workflow_process/engine.go`](../../../plugins/workflow_process/engine.go) und die Datei des Schritts in [`plugins/workflow_process/`](../../../plugins/workflow_process/); Fristen in `timers.go`; das Protokoll des Servers (`workflow step failed`) |
| Die falschen Personen dürfen einen Workflow-Schritt bearbeiten oder die richtigen bekommen keine Aufgabe | `assignees` und `assigned` in [`plugins/workflow_process/plugin.go`](../../../plugins/workflow_process/plugin.go) (wer handeln darf), `membersOf` in [`plugins/workflow_process/engine.go`](../../../plugins/workflow_process/engine.go) (wer die Aufgabe bekommt und wie viele Stimmen eine Freigabe braucht), das Feld im Editor [`plugins/workflow_process/web/assignees.ts`](../../../plugins/workflow_process/web/assignees.ts) |
| Ein Befehl von `ewiki` verhält sich anders als die Oberfläche | Befehle gehen im Prozess über die API ([`internal/cli/commands.go`](../../../internal/cli/commands.go), `serveInProcess`); erzeugte Befehle kommen aus dem Aktionsregister ([`internal/cli/register.go`](../../../internal/cli/register.go)) |

## Der Weg einer Anfrage

1. [`cmd/ewiki/main.go`](../../../cmd/ewiki/main.go) startet die Kommandozeile ([`internal/cli/cli.go`](../../../internal/cli/cli.go)); `ewiki serve` baut die App.
2. [`internal/app/app.go`](../../../internal/app/app.go) verdrahtet Konfiguration, Datenbank, Dienste und Plugins; [`internal/app/instance.go`](../../../internal/app/instance.go) hält, was alle Websites einer Instanz teilen.
3. [`internal/server/instance.go`](../../../internal/server/instance.go) wählt die Website nach dem Hostnamen; [`internal/server/middleware.go`](../../../internal/server/middleware.go) (`wrap`, `authenticate`) setzt die Sicherheits-Header, begrenzt die Anfrage, ermittelt die Adresse des Clients und die angemeldete Person.
4. [`internal/server/api.go`](../../../internal/server/api.go) meldet alle Routen an (`routes`) und umhüllt jeden Handler (`handle`): Recht der Route, JSON-Antwort, Fehlerformat. Die Routen selbst stehen in den `api_*.go`-Dateien unten.
5. Der Handler ruft einen Dienst ([`internal/content/`](../../../internal/content/), [`internal/auth/`](../../../internal/auth/), [`internal/media/`](../../../internal/media/) …), der das Recht prüft und in PostgreSQL schreibt; Änderungen hält [`internal/audit/`](../../../internal/audit/) fest.
6. Routen von Plugins (`/api/v1/x/<plugin>/…`) meldet das Plugin in seinem `Setup` über [`internal/coreplugin/coreplugin.go`](../../../internal/coreplugin/coreplugin.go) an.

## Pakete des Kerns (`internal/`)

Jedes Paket beginnt mit einem Paketkommentar, der es genauer erklärt.

| Paket | Was es tut |
|---|---|
| [`acl`](../../../internal/acl/) | Rechte von Kategorien und Elementen, geprüft aus einem Abbild im Speicher; welche Regeln gelten und wie weit sie ihr Vergeber deckt: [`grant.go`](../../../internal/acl/grant.go); ein Recht auf Kategorien nach seinem Schlüssel prüfen (Zugriffsbits `core.category.*`, Teile der Verwaltung, benannte Rechte von Plugins): [`keys.go`](../../../internal/acl/keys.go) |
| [`actions`](../../../internal/actions/) | das Aktionsregister: ein Eintrag je Aktion der API (Kern in `core/*.yaml`) |
| [`app`](../../../internal/app/) | Verdrahtung von Konfiguration, Datenbank, Diensten und Plugins; Websites einer Instanz |
| [`apperr`](../../../internal/apperr/) | typisierte Fehler und ihre Meldungen auf Deutsch und Englisch |
| [`audit`](../../../internal/audit/) | das unveränderliche Audit-Log (vorher und nachher jeder Änderung) |
| [`auth`](../../../internal/auth/) | Anmeldeverfahren, Sitzungen, API-Schlüssel, SSH-Schlüssel, Benutzer, Gruppen, Rollen, SCIM, Mehr-Faktor-Anmeldung |
| [`catlist`](../../../internal/catlist/) | gemeinsame Teile von Typen, die eine Kategorie darstellen (Blog, FAQ) |
| [`cli`](../../../internal/cli/) | die Kommandozeile `ewiki`; jeder Befehl geht im Prozess über die API |
| [`collab`](../../../internal/collab/) | Weiterleitung des gemeinsamen Bearbeitens zwischen Editoren |
| [`config`](../../../internal/config/) | Einstellungen: Schichten (Vorgaben, Dokumente in der Datenbank, `config.yaml` und Site-Dateien als Festwerte, `database.go`), `.env`, atomares Schreiben, Einstellungsdateien für Export und Import (`transfer.go`); die Seite der Datenbank in `internal/app/configdb.go` (Dokumente, Versiegeln, Prüfwerte) und `internal/app/configwatch.go` (Benachrichtigung der Prozesse) |
| [`content`](../../../internal/content/) | Kategorien, Elemente, Versionen, Übersetzungen, Papierkorb, Suche, Schlagwörter, Bausteine, Platzierungen, Pfade, Bereiche |
| [`coreplugin`](../../../internal/coreplugin/) | die Schnittstelle mitkompilierter Plugins (`Host`, `Register`); `Host.TrustTransport` für Verbindungen, die gegen die Vertrauensliste des Plugins geprüft werden |
| [`csvsafe`](../../../internal/csvsafe/) | CSV-Werte, die Tabellenprogramme nie als Formel lesen |
| [`db`](../../../internal/db/) | Verbindungspool, Transaktionen (`TxRetry` wiederholt nach Deadlock), Migrationen, Prüfung gegen veraltete Entwicklungsdatenbanken |
| [`events`](../../../internal/events/) | Ereignisse zum Leeren von Caches (im Prozess oder PostgreSQL NOTIFY) |
| [`feed`](../../../internal/feed/) | Atom- und RSS-Feeds schreiben |
| [`feedfetch`](../../../internal/feedfetch/) | externe Feeds lesen, mit Schutz vor internen Adressen |
| [`httpx`](../../../internal/httpx/) | kleine HTTP-Helfer: JSON-Antworten, Abfrageparameter |
| [`i18n`](../../../internal/i18n/) | Texte von Kern und Plugins, Vollständigkeit, Import und Export von Übersetzungen |
| [`identity`](../../../internal/identity/) | die Person hinter einer Anfrage (`Principal`) |
| [`kernel`](../../../internal/kernel/) | welche Plugins aktiv sind, ihre Reihenfolge und Abhängigkeiten |
| [`license`](../../../internal/license/) | Offline-Prüfung von Lizenzschlüsseln |
| [`limits`](../../../internal/limits/) | Register der technischen Grenzwerte (Experteneinstellungen) |
| [`tplsettings`](../../../internal/tplsettings/) | die Einstellungen, die ein Template anmeldet (Farben, Schriften, Logos …): Beschreibung, Prüfung der Werte, wirksame Werte |
| [`mail`](../../../internal/mail/) | Postausgang in der Datenbank, Worker mit Wiederholung, SMTP, sendmail |
| [`markdown`](../../../internal/markdown/) | Markdown von Seiten mit Baustein-Direktiven, HTML zu Markdown |
| [`media`](../../../internal/media/) | Medienbibliothek: Dateien in Kategorien, Versionen, Rechte, Wasserzeichen, Bildeditor |
| [`netguard`](../../../internal/netguard/) | HTTP-Clients, die interne Adressen ablehnen (Schutz vor SSRF) |
| [`netlist`](../../../internal/netlist/) | Listen erlaubter Adressen, Netze und Hostnamen |
| [`notify`](../../../internal/notify/) | Benachrichtigungen im Wiki (Glocke) und per E-Mail |
| [`ooxml`](../../../internal/ooxml/) | einfache Word- und Excel-Dateien ohne Abhängigkeiten |
| [`pagecache`](../../../internal/pagecache/) | Cache der Seiten für Gäste |
| [`pdfdoc`](../../../internal/pdfdoc/) | einfache PDF-Dokumente (Nachweise) |
| [`perm`](../../../internal/perm/) | Register der Rechte (global und je Kategorie); die Teile der Verwaltung einer Kategorie in [`core.go`](../../../internal/perm/core.go) (`manageParts`), geprüft mit `acl.Service.CanPart` und `content.Service.requirePart`; Gruppen einer Kategorie: [`categorygroups.go`](../../../internal/content/categorygroups.go) (Prüfung der Geltung `categoryGroupUsable`), Routen in [`api_categorygroups.go`](../../../internal/server/api_categorygroups.go), Reiter in [`categoryGroups.ts`](../../../web/src/views/categoryGroups.ts); eigene Seiten löschen (`core.elements.delete_own`): `deletesOwn` in [`elements.go`](../../../internal/content/elements.go), auch für den Papierkorb; Rechte einzelner Seiten (`core.elements.restrict`): `elemPerms` in [`element.go`](../../../internal/acl/element.go); Einzelrechte für Dateien (`core.files.add`, `.edit`, `.delete`): `catPerms` und `mayAdd` in [`internal/media/service.go`](../../../internal/media/service.go), für Seiten vom Typ Datei der Guard in [`plugins/core_attachment/plugin.go`](../../../plugins/core_attachment/plugin.go); Test, dass es jedes Recht einer Vorlage auch einzeln gibt: `TestPresetsAreSingleRights` in [`own_rights_test.go`](../../../internal/server/own_rights_test.go) |
| [`pgversion`](../../../internal/pgversion/) | Prüfungen der PostgreSQL-Version |
| [`pluginmgr`](../../../internal/pluginmgr/) | Plugins installieren, aktualisieren und entfernen, das Programm neu bauen |
| [`readability`](../../../internal/readability/) | lange Sätze und Wörter (einfache Sprache) |
| [`keys`](../../../internal/keys/) | Inventar der Schlüssel, Zertifikate und Geheimnisse mit Quanten-Ampel (`keys.go`), als CBOM nach CycloneDX 1.7 exportiert (`cbom.go`, geprüft gegen das Schema in `testdata/cyclonedx`); Kern-Einträge in `internal/app/keys.go`, Plugins über `Host.RegisterKeys`. Schlüsselspeicher (`store.go`): Tabelle `keys`, Signieren nur durch den Besitzer des Namens; die geheimen Teile hält ein Treiber, den jede Zeile nennt ([`driver.go`](../../../internal/keys/driver.go): vom Tresor versiegelt in der Datenbank; [`openbao.go`](../../../internal/keys/openbao.go): die Transit-Engine von OpenBao, eingerichtet in [`internal/app/keystores.go`](../../../internal/app/keystores.go) mit seiner Vertrauensliste, getestet gegen ein echtes OpenBao aus [`tests/keystores/start.sh`](../../../tests/keystores/start.sh); [`pkcs11.go`](../../../internal/keys/pkcs11.go): ein HSM über das Hilfsprogramm [`cmd/ewiki-pkcs11`](../../../cmd/ewiki-pkcs11/main.go) (cgo-Schicht auf dem p11-kit-Header in [`token.go`](../../../cmd/ewiki-pkcs11/token.go)), ihr Protokoll und die Prüfung von Socket und Benutzer der Gegenseite in [`internal/keys/p11proto`](../../../internal/keys/p11proto/p11proto.go), getestet gegen ein echtes SoftHSM mit ML-DSA aus [`tests/keystores/pkcs11.sh`](../../../tests/keystores/pkcs11.sh)); die hybriden Signaturen `hybrid-sig-v1` und `-v2` in [`hybrid.go`](../../../internal/keys/hybrid.go); Schlüssel von Zertifikaten (`x509.go`: RSA/ECDSA mit Zertifikat, ein crypto.Signer statt des Schlüssels, die Sicht eines Besitzers `Owned`); Erneuern: `Registry.RegisterRenewal`/`Renew` in `keys.go`, `Store.RotateHybrid` in [`store.go`](../../../internal/keys/store.go), das Siegel angemeldet in [`internal/app/keys.go`](../../../internal/app/keys.go), Erneuern läuft über einen freigegebenen Antrag (unten); Warnungen vor dem Ende von Schlüsseln: [`internal/app/keyexpiry.go`](../../../internal/app/keyexpiry.go); Widerrufsprüfung (CRL, OCSP): [`revocation.go`](../../../internal/keys/revocation.go); Schlüssel-Logbuch: [`log.go`](../../../internal/keys/log.go), Kontrollpunkte und ihre Zeitstempel in [`internal/app/keylog.go`](../../../internal/app/keylog.go), Zeitstempel nach RFC 3161 in [`tsa.go`](../../../internal/keys/tsa.go) und [`anchor.go`](../../../internal/keys/anchor.go) (Ansicht [`adminKeyAnchor.ts`](../../../web/src/views/adminKeyAnchor.ts), echter Dienst aus [`tests/keystores/tsa.sh`](../../../tests/keystores/tsa.sh)); Verankerung in der Bitcoin-Blockchain über OpenTimestamps in [`anchor_ots.go`](../../../internal/keys/anchor_ots.go) (Einreichen, Nachholen, Prüfen gegen den eigenen Bitcoin-Knoten); Prüfung über Block-Explorer mit eigener Prüfung der Blockköpfe (Arbeitsnachweis, Folgeblöcke, Block 0) und Abgleich mehrerer Quellen in [`bitcoin_explorer.go`](../../../internal/keys/bitcoin_explorer.go), echter Test aus [`tests/keystores/explorer.sh`](../../../tests/keystores/explorer.sh), das Nachweisformat in [`internal/keys/ots`](../../../internal/keys/ots/ots.go) (Lesen mit Grenzwerten, Schreiben, Zusammenführen), echter Knoten und Kalender aus [`tests/keystores/ots.sh`](../../../tests/keystores/ots.sh); Ablage im Speicher mit Objektsperre in [`anchor_s3.go`](../../../internal/keys/anchor_s3.go) (Schreiben mit Sperre, Bestätigen, Prüfen gegen die Datenbank) mit dem kleinen S3-Client [`internal/s3client`](../../../internal/s3client/s3client.go) (Signatur SigV4, nur Standardbibliothek), echter Speicher aus [`tests/keystores/s3lock.sh`](../../../tests/keystores/s3lock.sh); Freigaben kritischer Schlüssel-Aktionen (Richtlinien, Anträge, signierte Stimmen, k von n): [`approvals.go`](../../../internal/keys/approvals.go), die Aktionen und Benachrichtigungen in [`internal/app/keyrequests.go`](../../../internal/app/keyrequests.go), Routen und Signaturen in [`api_keyrequests.go`](../../../internal/server/api_keyrequests.go), die Ansicht in [`adminKeyApprovals.ts`](../../../web/src/views/adminKeyApprovals.ts); der Notfall-Code: [`emergency.go`](../../../internal/keys/emergency.go), die Ansicht in [`adminKeyEmergency.ts`](../../../web/src/views/adminKeyEmergency.ts); die Schlüssel-Sicherung: [`backup.go`](../../../internal/keys/backup.go) (Antrag, einmal erstellt, Probelauf), die geschützte Datei und das Wiederherstellen in [`internal/secrets/backup.go`](../../../internal/secrets/backup.go), die Befehle in [`internal/cli/keybackup.go`](../../../internal/cli/keybackup.go), die Ansicht in [`adminKeyBackup.ts`](../../../web/src/views/adminKeyBackup.ts); Vertrauenslisten: [`trust.go`](../../../internal/keys/trust.go) (`TrustPool`, genutzt vom Mail-Versand, dem LDAP-Plugin und S/MIME, `Host.TrustPool` für Plugins), die Ansicht in [`adminKeyTrust.ts`](../../../web/src/views/adminKeyTrust.ts) |
| [`shamir`](../../../internal/shamir/) | Geheimnisteilung nach Shamir über GF(2^8): ein Geheimnis in n Teile teilen, beliebige k ergeben es; die Textform eines Teils mit Prüfzeichen (`EWK1-…`). Der Browser hat dasselbe in [`web/src/core/shamir.ts`](../../../web/src/core/shamir.ts), geprüft mit einem gemeinsamen Testvektor. Genutzt vom Notfall-Code und der Schlüssel-Sicherung |
| [`sdkplugins`](../../../internal/sdkplugins/) | die SDK-Plugins einer Instanz: liest `plugins.sdk_dev` und prüft jedes Manifest (jeder Prozess, `Load`), startet die Plugins über `sdkhost` (der Server alle auf einmal, `Start`; andere Prozesse eines, wenn eine Anfrage es braucht, `Find`), listet sie mit Zustand für die Administration (`sdkplugins.go`; der Start je System in `start_linux.go`, `start_other.go`); ordnet eine Anfrage einer angegebenen Aktion zu, nennt die Kategorie oder das Element eines Rechts auf Kategorien (`Match.Scope`) und prüft sie nach deren Schemas (`route.go`); prüft die Einstellungen der Plugins nach ihrem Schema und durch das Plugin und meldet ihnen Änderungen (`settings.go`); die Route `/api/v1/x/{plugin}/{path...}` mit den Prüfungen des Aufrufers in [`internal/server/api_sdkplugins.go`](../../../internal/server/api_sdkplugins.go), die Antworten des Wikis auf die Host-Aufrufe der Plugins in [`internal/app/sdkbackend.go`](../../../internal/app/sdkbackend.go); im Browser die Tafel in [`web/src/views/adminSdkPlugins.ts`](../../../web/src/views/adminSdkPlugins.ts) |
| [`plugindb`](../../../internal/plugindb/) | die eigene Datenbank eines SDK-Plugins: Datenbank, Rolle und Schema desselben Namens anlegen und bei jedem Start prüfen (nur Anmelden, die eigene Datenbank und das eigene Schema; eine eigene Datenbank, weil LISTEN/NOTIFY und Advisory Locks innerhalb einer Datenbank ohne Rechteprüfung geteilt werden), Passwort in `sdk_plugin_db` versiegelt, an PostgreSQL nur der SCRAM-Prüfwert (`provision.go`, `plugindb.go`); der Vermittler auf dem Socket des Laufs, der Token und Gegenstelle annimmt, sich selbst mit der Rolle anmeldet, die Nachrichten durchreicht und Abfragezeit, offene Transaktionen und Verbindungen begrenzt (`proxy.go`); die Migrationen des Pakets, nur vorwärts, mit der Rolle des Plugins (`migrate.go`); der Ausgang: Schema `ewiki_outbox` mit Eigentümer-Rolle `ewo_…`, Funktionen `put` und `audit` mit ihren Prüfungen, der Arbeiter, der Einträge mit `FOR UPDATE SKIP LOCKED` übernimmt, `TakeOnce` für genau einmal (`outbox.go`), Liste, erneut versuchen und verwerfen für die Administration (`outboxadmin.go`); im Wiki die Übernahme in das Audit-Protokoll mit erneuter Prüfung und die Verwaltung (`internal/app/sdkoutbox.go`, Routen in `internal/server/api_plugins.go`); die Ereignisse für SDK-Plugins: in der Transaktion der Änderung geschrieben (`Content.OnChangeTx`, `internal/app/sdkevents.go`, Tabelle `sdk_events`), ausgeteilt mit Frist, Reihenfolge je Objekt und Fehlschlag, entfernt nach der Aufbewahrung mit verlangtem Neuabgleich (ebenda), der Strom `Events.Subscribe` mit Guthaben und Lebenszeichen ([`internal/sdkhost/events.go`](../../../internal/sdkhost/events.go)), im SDK `Host.Subscribe` und `ExactlyOnce` mit `ewiki_inbox` ([`sdk/plugin/events.go`](../../../sdk/plugin/events.go)); die Seite für den Wirt, ein `sdkhost.Database` (`host.go`), eingehängt in [`internal/app/instance.go`](../../../internal/app/instance.go) (`pluginDatabase`); im Wirt der Socket und die URL für das Plugin in [`internal/sdkhost/database.go`](../../../internal/sdkhost/database.go) |
| [`pluginrunner`](../../../internal/pluginrunner/) | der Läufer der SDK-Plugins (`ewiki plugin-runner`, Befehl in [`internal/cli/runner_linux.go`](../../../internal/cli/runner_linux.go)): ein Dienst unter einem anderen Linux-Benutzer ohne Netz, der Prozesse der Plugins über den Starter der Abschottung startet, beendet und überwacht; er nimmt nur den Benutzer des Wikis an (SO_PEERCRED), mit frischem, nie wiederholtem HMAC, nur Programme unter seinem Programmverzeichnis und je Plugin dessen eigenes Datenverzeichnis (`runner.go`); die Seite des Wikis ist `Client`, ein `sdkhost.Spawner` (`client.go`), genutzt bei gesetztem `plugins.runner` (`internal/sdkplugins/start_linux.go`); Einrichtung mit systemd: [`scripts/install-plugin-runner.sh`](../../../scripts/install-plugin-runner.sh) |
| [`sdkhost`](../../../internal/sdkhost/) | Start über einen `Spawner` aus dem Prozess des Wikis oder über den Läufer (`spawn.go`), die Gegenstelle jedes Sockets geprüft nach Prozess oder Benutzer (`peer.go`); Wirt für SDK-Plugins (Phase P3a): startet das Programm eines Plugins als eigenen Prozess, Startgeheimnis über die Standardeingabe, Handschlag, Sockets mit SO_PEERCRED geprüft, Sitzung bei jedem Aufruf, Lebenszeichen, Neustart mit wachsender Wartezeit und Abschalten nach zu vielen Abstürzen (`host.go`, `peer.go`); Aufrufe aus dem Browser als Strom weitergeleitet, mit gefilterten Kopfzeilen, Grenzen und Aufruf-Tokens (`http.go`); der Grunddienst des Wirts, den das Plugin aufruft (Rechte für die Person des Aufruf-Tokens oder das Plugin-Konto, Einstellungen, Lizenz, Status, Übersetzungen), vom Wirt auf Namensraum, Grenzen und Token geprüft, bevor das `Backend` des Wikis antwortet (`backend.go`); die Abschottung mit Linux Landlock (eigenes Verzeichnis, kein TCP, keine Signale an das Wiki), gestartet über das eigene Programm des Wikis als Starter (`sandbox.go`, aufgerufen aus `cmd/ewiki/main.go`), dazu ein seccomp-Filter auf jedem Kernel (nur Unix-Sockets, Signale nur an sich selbst, kein ptrace, kein io_uring; `seccomp.go`, die Architektur in `seccomp_amd64.go`, `seccomp_arm64.go`); der Weg des Plugins nach außen, ein Proxy auf einem Unix-Socket, der nur bestätigte Ziele und keine internen Adressen durchlässt (`netproxy.go`); getestet mit echten Prozessen: dem Beispiel-Plugin des SDK und einem Test-Plugin mit Fehlverhalten (`testdata/badplugin`) |
| [`secrets`](../../../internal/secrets/) | Schutz der in der Datenbank gespeicherten Geheimnisse; Sicherung der Schlüsseldatei mit Wiederherstellungs-Passwort (`backup.go`); Bindung der Schlüsseldatei an das TPM des Servers (`tpm.go`, echtes TPM aus [`tests/keystores/tpm.sh`](../../../tests/keystores/tpm.sh); Befehle `secrets tpm-wrap`/`tpm-unwrap` in `internal/cli/keybackup.go`, Startprüfung in `internal/app/instance.go`) |
| [`server`](../../../internal/server/) | die REST-API (`/api/v1`) und die Auslieferung des Frontends; Routen nach Bereich, siehe unten |
| [`shellcmd`](../../../internal/shellcmd/) | Shell-Befehle von Makro und Workflow-Schritten: Freigabe nach genauem Text, sicheres Ausführen |
| [`signature`](../../../internal/signature/) | Nachweise mit Verfahren von Plugins signieren, prüfbare Belege |
| [`storage`](../../../internal/storage/) | Dateien nach ihrem SHA-256 gespeichert, sichere Auslieferung |
| [`tlsutil`](../../../internal/tlsutil/) | TLS für Mail- und Verzeichnisserver, mit eigener Zertifizierungsstelle |
| [`version`](../../../internal/version/) | Build-Informationen |
| [`watch`](../../../internal/watch/) | Kategorien und Elemente beobachten, E-Mails über Änderungen |
| [`webhook`](../../../internal/webhook/) | HTTP-Benachrichtigungen an Teams, Slack oder JSON-Endpunkte |
| [`wopi`](../../../internal/wopi/) | Helfer für Office-Server (Discovery, Proof Keys) |
| [`worker`](../../../internal/worker/) | regelmäßige Hintergrundaufgaben, im Cluster auf einem Knoten zugleich |
| [`xlsx`](../../../internal/xlsx/) | einfache Tabellen |

### Inhalte und Anmeldung im Einzelnen

- [`content`](../../../internal/content/): Das größte Paket. Seine Dateien nach Thema: [`categories.go`](../../../internal/content/categories.go) (Kategorien), [`elements.go`](../../../internal/content/elements.go) (Elemente), [`drafts.go`](../../../internal/content/drafts.go) (Entwürfe und Vorlagen), [`trash.go`](../../../internal/content/trash.go) (Papierkorb und Aufbewahrungs-Lauf), [`retentionquery.go`](../../../internal/content/retentionquery.go) (was der Aufbewahrungs-Lauf entfernt, gemeinsam für Lauf und Vorschau), [`retentioncat.go`](../../../internal/content/retentioncat.go) (Aufbewahrung je Kategorie und rechtliche Sperre), [`search.go`](../../../internal/content/search.go) (Suche), [`macros.go`](../../../internal/content/macros.go) (Darstellung von Bausteinen in Seiten), [`categoryview.go`](../../../internal/content/categoryview.go) (die Übersicht einer Kategorie in ihrer Darstellung, mit dem Titelblatt eines Handbuchs), [`placements.go`](../../../internal/content/placements.go) (Platzierung von Bausteinen; eine Platzierung für eine Kategorie gilt nur für die Kategorie selbst, außer sie nimmt ihre Seiten oder Unterkategorien dazu), [`startpage.go`](../../../internal/content/startpage.go) (die Startseite einer Kategorie: ihre Standard-Elemente im Inhalt und das Kästchen *Auf der Kategorie-Startseite anzeigen*), [`elementparts.go`](../../../internal/content/elementparts.go) (die Teile von Elementseiten: die des Kerns, die Prüfung der Manifeste, die Positionen einer Seite), [`missingpositions.go`](../../../internal/content/missingpositions.go) (Bausteine an Positionen, die ihr Template nicht hat, für die Warnungen), [`placementcopy.go`](../../../internal/content/placementcopy.go) (Platzierungen beim Wechsel des Templates übernehmen), [`inventory.go`](../../../internal/content/inventory.go) (*Administration → Inhalte*: jeder genutzte Typ einmal, seine Verwendungen mit Namen und Ort, nur was die Person sehen darf), [`templatewishes.go`](../../../internal/content/templatewishes.go) (die Standard-Bausteine, die Templates sich wünschen, die Arten leerer Instanzen, *Standard-Bausteine anlegen*), [`paths.go`](../../../internal/content/paths.go) (lesbare Pfade), [`spaces.go`](../../../internal/content/spaces.go) (Bereiche = oberste Kategorien, Kategorie aus Vorlage, persönlicher Bereich, Bereichs-Liste), [`categorysettings.go`](../../../internal/content/categorysettings.go) (Einstellungen jeder Kategorie mit Vererbung, als Vorlage anbieten), [`personal.go`](../../../internal/content/personal.go) (die Kategorie Persönlich mit den persönlichen Bereichen und ihr Schutz), [`changes.go`](../../../internal/content/changes.go) (dauerhafte Folgearbeit), [`resolve.go`](../../../internal/auth/resolve.go) (Namen von Personen, Gruppen und Rollen zu IDs für API und CLI, nur innerhalb der eigenen Sicht), [`people.go`](../../../internal/content/people.go) (Namen von Personen für Lesende), [`sources.go`](../../../internal/content/sources.go) (Quellen von Listen), [`elementrights.go`](../../../internal/content/elementrights.go) (Rechte einzelner Elemente), [`ruletransfer.go`](../../../internal/content/ruletransfer.go) (Verwaltungsrechte übertragen: eine Regel geht an eine andere Person, Gruppe oder Rolle), [`sitecategory.go`](../../../internal/content/sitecategory.go) (die Kategorie Website, Kategorie 0, und ihr Schutz).
- [`auth`](../../../internal/auth/): Seine Dateien: [`service.go`](../../../internal/auth/service.go) (Kette der Anmeldeverfahren), [`manage.go`](../../../internal/auth/manage.go) (Benutzer, Gruppen, Rollen), [`sessions.go`](../../../internal/auth/sessions.go) (Sitzungen), [`mfaflow.go`](../../../internal/auth/mfaflow.go) (Faktoren einer Anmeldung), [`sso.go`](../../../internal/auth/sso.go) (Single Sign-on), [`scim.go`](../../../internal/auth/scim.go) (SCIM), [`directory.go`](../../../internal/auth/directory.go) (Abgleich mit Verzeichnissen), [`emails.go`](../../../internal/auth/emails.go) (E-Mail-Adressen), [`people.go`](../../../internal/auth/people.go) (wer wen öffnen darf), [`feedkeys.go`](../../../internal/auth/feedkeys.go) (persönliche Feed-Schlüssel: nur Hashes gespeichert, mehrere je Person, nur von Feed-Routen angenommen).

## Die API nach Bereichen (`internal/server/`)

Jede Datei meldet die Routen eines Bereichs in einer Funktion `routes…` an, die `routes` in `api.go` aufruft.

| Datei | Bereich |
|---|---|
| [`api.go`](../../../internal/server/api.go) | Anmeldung aller Routen, der Wrapper `handle`, gemeinsame Prüfungen |
| [`api_system.go`](../../../internal/server/api_system.go) | Zustand, Bereitschaft, TLS-Prüfung des Proxys, Website-Informationen (`GET /api/v1/site`) |
| [`api_auth.go`](../../../internal/server/api_auth.go) | Anmeldung, Abmeldung, Anmeldeverfahren |
| [`api_sso.go`](../../../internal/server/api_sso.go) | Single Sign-on: Start und Antwort des Identity Providers |
| [`api_login.go`](../../../internal/server/api_login.go) | Einstellungen der Anmeldeseite |
| [`api_mfa.go`](../../../internal/server/api_mfa.go) | weitere Faktoren der Anmeldung, Anmeldung ohne Passwort |
| [`api_sessions.go`](../../../internal/server/api_sessions.go) | eigene Sitzungen, Single Logout |
| [`api_identity.go`](../../../internal/server/api_identity.go) | E-Mail-Adressen, verknüpfte Anmeldungen, Einladungen |
| [`api_me.go`](../../../internal/server/api_me.go) | die angemeldete Person: Konto, API-Schlüssel, SSH-Schlüssel, Vorlieben |
| [`api_profile.go`](../../../internal/server/api_profile.go) | Profil (Visitenkarte), Personenseite |
| [`api_users.go`](../../../internal/server/api_users.go) | Verwaltung von Benutzern, Gruppen und Rollen |
| [`api_categories.go`](../../../internal/server/api_categories.go) | Kategorien: Baum, Einstellungen, Übersetzungen, Export, Import |
| [`api_permissions.go`](../../../internal/server/api_permissions.go) | Rechte-Regeln von Kategorien, zentrale Übersicht |
| [`api_elementrights.go`](../../../internal/server/api_elementrights.go) | Regeln eines einzelnen Elements |
| [`api_access.go`](../../../internal/server/api_access.go) | Zugriffsanfragen |
| [`api_elements.go`](../../../internal/server/api_elements.go) | Elemente (Seiten und andere Typen): Inhalt, Versionen, Übersetzungen; die Liste der Bausteine |
| [`api_lookup.go`](../../../internal/server/api_lookup.go) | Elemente finden, lesbare Pfade, die Seite für unbekannte Adressen |
| [`api_drafts.go`](../../../internal/server/api_drafts.go) | Entwürfe, geplante Veröffentlichung, Vorlagen |
| [`api_trash_search.go`](../../../internal/server/api_trash_search.go) | Papierkorb, Volltextsuche, Schlagwörter |
| [`api_files.go`](../../../internal/server/api_files.go) | Dateien hochladen und ausliefern |
| [`api_media.go`](../../../internal/server/api_media.go) | Medienbibliothek |
| [`api_office.go`](../../../internal/server/api_office.go) | Office-Programme, WOPI-Host |
| [`api_notifications.go`](../../../internal/server/api_notifications.go) | Benachrichtigungen (Glocke) und die eigene Wahl der E-Mails |
| [`api_watches.go`](../../../internal/server/api_watches.go) | eigene Beobachtungen |
| [`api_feeds.go`](../../../internal/server/api_feeds.go) | Feeds von Kategorien, persönliche Feed-Schlüssel (auflisten, erzeugen, löschen; je Konto für Administratoren); im Browser [`web/src/components/feeds.ts`](../../../web/src/components/feeds.ts) (Dialog zum Abonnieren, persönliche Links, Liste der Schlüssel) |
| [`api_placements.go`](../../../internal/server/api_placements.go) | Platzierung von Bausteinen der Oberfläche |
| [`api_inventory.go`](../../../internal/server/api_inventory.go) | die genutzten Typen und ihre Verwendungen (*Administration → Inhalte*) |
| [`api_instances.go`](../../../internal/server/api_instances.go) | Instanzen von Plugins (ein Blog, ein Formular …) |
| [`api_data.go`](../../../internal/server/api_data.go) | Daten von Bausteinen und Plugins für Berichte |
| [`api_signatures.go`](../../../internal/server/api_signatures.go) | Signaturen und ihre Prüfung |
| [`api_i18n.go`](../../../internal/server/api_i18n.go) | Texte der Oberfläche und ihre Übersetzungen |
| [`api_settings.go`](../../../internal/server/api_settings.go) | Einstellungen der Website |
| [`settings_secrets.go`](../../../internal/server/settings_secrets.go) | Geheimnisse in Einstellungen maskieren, bevor sie den Server verlassen |
| [`api_secrets.go`](../../../internal/server/api_secrets.go) | Modus gespeicherter Geheimnisse (plain oder versiegelt) |
| [`api_limits.go`](../../../internal/server/api_limits.go) | technische Grenzwerte (Experteneinstellungen) |
| [`api_templates.go`](../../../internal/server/api_templates.go) | welches Template die Website nutzt und wie viele Kategorien welches wählen; die Einstellungen jedes Templates (geprüft, gespeichert, an Besucher geliefert) |
| [`api_plugins.go`](../../../internal/server/api_plugins.go) | Plugins: Liste, ein- und ausschalten, installieren, aktualisieren, entfernen |
| [`api_overview.go`](../../../internal/server/api_overview.go) | Übersicht der Administration, Update-Prüfung, Cache, Zustand der Datenbank |
| [`api_mail.go`](../../../internal/server/api_mail.go) | Verwaltung der E-Mail und des Postausgangs |
| [`api_jobs.go`](../../../internal/server/api_jobs.go) | Hintergrundaufgaben |
| [`api_webhooks.go`](../../../internal/server/api_webhooks.go) | Webhooks |
| [`api_audit.go`](../../../internal/server/api_audit.go) | Audit-Log und sein Export |
| [`api_license.go`](../../../internal/server/api_license.go) | Lizenzschlüssel |
| [`api_sites.go`](../../../internal/server/api_sites.go) | mehrere Websites einer Instanz |
| [`scim.go`](../../../internal/server/scim.go) | SCIM-Dienst für Verzeichnisse, die Konten anlegen |
| [`consent.go`](../../../internal/server/consent.go) | Zustimmung zu Cookies und Datenschutzerklärung |
| [`maintenance.go`](../../../internal/server/maintenance.go) | Wartungsmodus |
| [`scheme.go`](../../../internal/server/scheme.go) | helle und dunkle Darstellung |
| [`ratelimit.go`](../../../internal/server/ratelimit.go) | Grenzen der Anfragen je Client |
| [`bodylimit.go`](../../../internal/server/bodylimit.go) | Grenzen der Anfragegröße und paralleler Uploads |
| [`prerender.go`](../../../internal/server/prerender.go) | Seiten für Gäste und Suchmaschinen ohne JavaScript |
| [`collab.go`](../../../internal/server/collab.go) | gemeinsames Bearbeiten (WebSocket) |
| [`demo.go`](../../../internal/server/demo.go) | Demo-Inhalt: anlegen, entfernen; der Inhalt in `demo_*.go` |
| [`demovisitor.go`](../../../internal/server/demovisitor.go) | Besucher-Konto der Demo (`demo`/`demo`): was es nicht ändern darf (`demoVisitorRefuses`, aufgerufen in der Middleware), Anlegen und Entfernen, der Hinweis auf der Anmeldeseite; Neuaufbau der Demo von Hand und jeden Tag (Job `demo.rebuild`) |
| [`server.go`](../../../internal/server/server.go) | der Server, Auslieferung des Frontends |

## Plugins (`plugins/`)

Alles außerhalb des Kerns ist ein Plugin. Die Beschreibung jedes Plugins steht in seiner `plugin.json`.

| Ordner | ID | Name |
|---|---|---|
| [`auth_ldap`](../../../plugins/auth_ldap/) | `auth.ldap` | LDAP / Active Directory |
| [`auth_local`](../../../plugins/auth_local/) | `auth.local` | Local authentication |
| [`auth_oidc`](../../../plugins/auth_oidc/) | `auth.oidc` | OpenID Connect (Keycloak, Entra ID, ...) |
| [`auth_shib`](../../../plugins/auth_shib/) | `auth.shib` | Shibboleth / SAML 2.0 |
| [`content_blog`](../../../plugins/content_blog/) | `content.blog` | Blog |
| [`content_category`](../../../plugins/content_category/) | `content.category` | Kategorieübersicht, Kategorie-Seiten-Liste, Unterkategorien-Liste (`subcategories.go`) und Seite aus anderer Kategorie ([`reference.go`](../../../plugins/content_category/reference.go): zeigt immer das Original, der Kern lädt es mit den Rechten der lesenden Person, `content.Reference`): Elemente, die eine Kategorie zeigen (Pflicht-Plugin; die Darstellungen des Kerns aus `web/src/views/category.ts`, die Felder der Darstellung in `web/src/components/categoryDisplay.ts`) |
| [`content_handbook`](../../../plugins/content_handbook/) | `content.handbook` | Handbuch: Seiten aus Quellen (Kategorien mit oder ohne Unterkategorien, einzelne Seiten) als Kapitel, gelesen im Handbuch (`?chapter=`); Inhaltsverzeichnis mit den Rechten der lesenden Person, Navigation und Zurück/Weiter als Teile der Seite, das Kapitel über `registerShownPage` an der Stelle des Handbuchs |
| [`content_events`](../../../plugins/content_events/) | `content.events` | Event calendar |
| [`content_faq`](../../../plugins/content_faq/) | `content.faq` | FAQ |
| [`content_forms`](../../../plugins/content_forms/) | `content.forms` | Forms |
| [`content_notes`](../../../plugins/content_notes/) | `content.notes` | Shared notes |
| [`content_propdb`](../../../plugins/content_propdb/) | `content.propdb` | Property database |
| [`content_team`](../../../plugins/content_team/) | `content.team` | Team |
| [`core_attachment`](../../../plugins/core_attachment/) | `core.attachment` | File / attachment |
| [`core_blocks`](../../../plugins/core_blocks/) | `core.blocks` | Blocks at positions |
| [`core_carousel`](../../../plugins/core_carousel/) | `core.carousel` | Karussell: der Elementtyp und seine Ablage in [`element.go`](../../../plugins/core_carousel/element.go), die API, Folien und Neuigkeiten in [`plugin.go`](../../../plugins/core_carousel/plugin.go), Feeds in [`feeds.go`](../../../plugins/core_carousel/feeds.go) |
| [`core_comments`](../../../plugins/core_comments/) | `core.comments` | Kommentare; Freigabe von Kommentaren und Kommentare von Gästen in [`moderation.go`](../../../plugins/core_comments/moderation.go), die Oberfläche dazu in [`web/moderation.ts`](../../../plugins/core_comments/web/moderation.ts) |
| [`core_favorites`](../../../plugins/core_favorites/) | `core.favorites` | Favorites |
| [`core_html`](../../../plugins/core_html/) | `core.html` | Rich text page (HTML / Markdown) |
| [`core_layout`](../../../plugins/core_layout/) | `core.layout` | Layout builder macros |
| [`core_macros`](../../../plugins/core_macros/) | `core.macros` | Standard macros |
| [`core_megamenu`](../../../plugins/core_megamenu/) | `core.megamenu` | Mega menu |
| [`core_mentions`](../../../plugins/core_mentions/) | `core.mentions` | Mentions |
| [`core_menu`](../../../plugins/core_menu/) | `core.menu` | Menüs: der Elementtyp und seine Ablage in [`element.go`](../../../plugins/core_menu/element.go), die API, das Auflösen für die lesende Person und Untermenüs in [`plugin.go`](../../../plugins/core_menu/plugin.go) |
| [`core_properties`](../../../plugins/core_properties/) | `core.properties` | Properties |
| [`core_reactions`](../../../plugins/core_reactions/) | `core.reactions` | Reactions |
| [`core_share`](../../../plugins/core_share/) | `core.share` | Share |
| [`core_template`](../../../plugins/core_template/) | `core.template` | Template designer |
| [`core_waf`](../../../plugins/core_waf/) | `core.waf` | Web application firewall |
| [`example_notice`](../../../plugins/example_notice/) | `example.notice` | Notice box (example plugin) |
| [`macro_http`](../../../plugins/macro_http/) | `macro.http` | HTTP macro |
| [`macro_shell`](../../../plugins/macro_shell/) | `macro.shell` | Shell command macro |
| [`mfa_email`](../../../plugins/mfa_email/) | `mfa.email` | Code by e-mail |
| [`mfa_network`](../../../plugins/mfa_network/) | `mfa.network` | Allowed networks |
| [`mfa_totp`](../../../plugins/mfa_totp/) | `mfa.totp` | Authenticator app (TOTP) |
| [`mfa_webauthn`](../../../plugins/mfa_webauthn/) | `mfa.webauthn` | Security keys and passkeys (WebAuthn) |
| [`office_collabora`](../../../plugins/office_collabora/) | `office.collabora` | Collabora Online |
| [`office_m365`](../../../plugins/office_m365/) | `office.m365` | Microsoft 365 for the web |
| [`office_onlyoffice`](../../../plugins/office_onlyoffice/) | `office.onlyoffice` | OnlyOffice Docs |
| [`search_external`](../../../plugins/search_external/) | `search.external` | External search engine |
| [`security_crowdsec`](../../../plugins/security_crowdsec/) | `security.crowdsec` | CrowdSec |
| [`signature_passkey`](../../../plugins/signature_passkey/) | `signature.passkey` | Signature with passkey |
| [`signature_smime`](../../../plugins/signature_smime/) | `signature.smime` | S/MIME; Widerruf der Zertifikate in [`revocation.go`](../../../plugins/signature_smime/revocation.go) |
| [`theme_cms`](../../../plugins/theme_cms/) | `theme.cms` | CMS / website template |
| [`theme_cms_modern`](../../../plugins/theme_cms_modern/) | `theme.cms.modern` | Website template – modern |
| [`theme_wiki`](../../../plugins/theme_wiki/) | `theme.wiki` | Wiki template |
| [`workflow_process`](../../../plugins/workflow_process/) | `workflow.process` | Workflow |

### Teile eines Plugins

- `plugin.go`: die Go-Seite; `Setup` meldet Routen, Elementtypen, Bausteine, Aufgaben und Hooks beim `Host` an.
- `plugin.json`: das Manifest (ID, Name, Rechte, Einstellungen, Grenzwerte, Abhängigkeiten).
- `actions.yaml` (mit `actions.go`, das es einbettet): die Einträge des Plugins im Aktionsregister.
- `locales/`: Texte auf Deutsch und Englisch; `migrations/`: die eigenen Tabellen des Plugins; `web/index.ts`: sein Teil der Oberfläche.
- [`plugins/all/zz_generated.go`](../../../plugins/all/zz_generated.go) importiert alle Plugins; es wird von `go run ./tools/genplugins` erzeugt.

## Frontend (`web/`)

- [`web/src/main.ts`](../../../web/src/main.ts): Start der Oberfläche und die Liste aller Seiten (`route('/…', view)`). Hier nach einer Adresse suchen, um ihre Ansicht zu finden.
- `web/src/views/`: eine Datei je Seite oder Gruppe von Seiten (zum Beispiel [`web/src/views/admin.ts`](../../../web/src/views/admin.ts); [`web/src/views/adminWebsite.ts`](../../../web/src/views/adminWebsite.ts) ist *Administration → Inhalt → Website*; [`web/src/views/categoryRetention.ts`](../../../web/src/views/categoryRetention.ts) ist der Tab *Aufbewahrung* der Kategorie-Einstellungen; [`web/src/views/categoryPanels.ts`](../../../web/src/views/categoryPanels.ts) enthält die Reiter *Darstellung und Inhalte*, *Export und Import* und *Auswertung* jeder Kategorie; [`web/src/views/adminDashboard.ts`](../../../web/src/views/adminDashboard.ts) ist *Administration → Darstellung → Dashboard*: vorgegebene und Pflicht-Kacheln, angebotene Kacheln, das Dashboard als Startseite; [`web/src/views/adminContent.ts`](../../../web/src/views/adminContent.ts) ist *Administration → Inhalte → Elemente* mit den Reitern *Nach Typ* und *Alle Elemente* und der Anordnung je Elementtyp). [`web/src/views/content.ts`](../../../web/src/views/content.ts) zeigt eine Elementseite und die Seite einer Kategorie (`categoryView`: die Teile der Kategorie an den Positionen einer Seite, ihr Titel vom ersten Standard-Element im Inhalt); [`web/src/views/category.ts`](../../../web/src/views/category.ts) enthält die Ansichten der Seiten einer Kategorie (auch genutzt von den Elementen von `content.category`), die Standard-Elemente einer Kategorie und die Teile ihrer Seite (Titel, Pfad, Verwalten, Beobachten, Feed, Seitenaktionen).
- `web/src/core/`: die Grundlage: [`web/src/core/api.ts`](../../../web/src/core/api.ts) (alle Aufrufe der API), [`web/src/core/dom.ts`](../../../web/src/core/dom.ts) (Elemente sicher bauen), [`web/src/core/router.ts`](../../../web/src/core/router.ts), [`web/src/core/carryover.ts`](../../../web/src/core/carryover.ts) (Eingetipptes bleibt, wenn die Seite neu gezeichnet wird), [`web/src/core/i18n.ts`](../../../web/src/core/i18n.ts), [`web/src/core/state.ts`](../../../web/src/core/state.ts).
- `web/src/components/`: wiederverwendbare Teile, zum Beispiel [`web/src/components/ui.ts`](../../../web/src/components/ui.ts) (Felder, Knöpfe, Dialoge), [`web/src/components/person.ts`](../../../web/src/components/person.ts) (das Menü an Namen), [`web/src/components/bell.ts`](../../../web/src/components/bell.ts) (Benachrichtigungen), [`web/src/components/datepicker.ts`](../../../web/src/components/datepicker.ts) (die Datumsauswahl neben jedem Datumsfeld; ihre Rechnung in [`web/src/core/calendarmath.ts`](../../../web/src/core/calendarmath.ts)), [`web/src/components/choicelist.ts`](../../../web/src/components/choicelist.ts) (Auswahl mehrerer Einträge: Kästchen oder Liste mit Filter und Tasten; Personen nach 2 Buchstaben gesucht), [`web/src/components/subjects.ts`](../../../web/src/components/subjects.ts) (die Auswahl von Personen, Gruppen und Rollen darauf aufgebaut), [`web/src/components/templateSchema.ts`](../../../web/src/components/templateSchema.ts) (das Schema eines Templates für ein Gerät; die Geräte, die Beschreibung der Zeilen, die Zeilen der Seiten im Inhalt und das Lesen von Media Queries in [`web/src/core/templateSchema.ts`](../../../web/src/core/templateSchema.ts); der Aufbau einer Element-Seite aus Zeilen und Bereichen, der Aufbau des Kerns und die Werte für das CSS in [`web/src/core/pageLayout.ts`](../../../web/src/core/pageLayout.ts), gebaut in `elementLayout` in [`web/src/views/content.ts`](../../../web/src/views/content.ts)); der Editor der Platzierung zeigt die Positionen darin als Schaltflächen ([`web/src/components/placement.ts`](../../../web/src/components/placement.ts)). Die Seite *Administration → Templates* mit ihren zwei Ansichten (Übersicht für alle Templates, Bearbeiten-Ansicht eines Templates mit `?edit=ID`; Plugins melden Reiter für eine davon mit `scope` an) ist [`web/src/views/adminTemplates.ts`](../../../web/src/views/adminTemplates.ts), ihr Reiter Einstellungen mit der Live-Vorschau [`web/src/views/templateSettings.ts`](../../../web/src/views/templateSettings.ts) (die CSS-Variablen der Einstellungen: [`web/src/core/templateLook.ts`](../../../web/src/core/templateLook.ts), Bilder: [`web/src/core/templateImages.ts`](../../../web/src/core/templateImages.ts), die Einstellungen der Templates aus Daten: ihre Beschreibung und Prüfung in [`plugins/core_template/settings.go`](../../../plugins/core_template/settings.go), die Werte als Tokens im Browser in [`plugins/core_template/web/settings.ts`](../../../plugins/core_template/web/settings.ts)); der Template-Designer ergänzt seine Reiter und das Schema der Templates aus Daten ([`plugins/core_template/web/schema.ts`](../../../plugins/core_template/web/schema.ts)).
- `web/src/editor/`: der Texteditor ([`web/src/editor/editor.ts`](../../../web/src/editor/editor.ts)), Bausteine im Editor, gemeinsames Bearbeiten; `web/src/styles/`: CSS.
- [`web/src/coreplugin.ts`](../../../web/src/coreplugin.ts): was Plugins nutzen dürfen (`@ewiki/coreplugin`); [`web/build.mjs`](../../../web/build.mjs) bündelt den Kern und jedes `plugins/*/web/index.ts`.

## Datenbank

- Das Schema des Kerns: [`internal/db/migrations/0001_schema.sql`](../../../internal/db/migrations/0001_schema.sql); von mehreren Websites geteilte Konten in `internal/db/migrations/identity/` und `shared/`. Tabellen eines Plugins: `plugins/<ordner>/migrations/`.
- [`internal/db/db.go`](../../../internal/db/db.go) spielt Migrationen beim Start ein und startet nicht mit einer Datenbank einer älteren Entwicklungsfassung (CLAUDE.md, Abschnitt 4).

## Texte, Übersetzungen und Aktionsregister

- Texte der Oberfläche: `internal/i18n/locales/de.json` und `en.json`, die jedes Plugins in `plugins/<ordner>/locales/`; Fehlermeldungen des Servers in `internal/apperr/locales/`. `TestLocaleParity` findet fehlende.
- Das Aktionsregister: [`internal/actions/actions.go`](../../../internal/actions/actions.go) liest `internal/actions/core/*.yaml` (eine Datei je Bereich) und die `actions.yaml` jedes Plugins. Die Beispiele dort laufen als Tests ([`internal/server/examples_test.go`](../../../internal/server/examples_test.go)).

## Tests

- Go-Tests stehen neben dem Code. Die Tests der API laufen gegen ein echtes PostgreSQL: [`internal/server/integration_test.go`](../../../internal/server/integration_test.go) (`setup`, der Client), eine Datei je Thema (`internal/server/<thema>_test.go`, zum Beispiel `workflow_test.go`, `mail_test.go`). Gemeinsame Helfer: [`internal/server/helpers_test.go`](../../../internal/server/helpers_test.go).
- Browser-Tests: [`web/tests/e2e.test.mjs`](../../../web/tests/e2e.test.mjs) (ganze Abläufe mit axe), [`web/tests/a11y-quick.mjs`](../../../web/tests/a11y-quick.mjs) (schnelle Prüfung der Barrierefreiheit); Unit-Tests des Frontends in `web/tests/unit/`.
- Fallen: [`tools/traps/traps.go`](../../../tools/traps/traps.go) nennt absichtlich eingebaute Fehler; jeder muss den genannten Test rot machen. Tests gegen echte Systeme (Anmeldung, Suche, Office, CrowdSec) liegen in `tests/`; die Gesamtprüfung von außen in `tests/qa/`.

## Werkzeuge, Skripte und Installation

- `tools/`: [`tools/docscheck/`](../../../tools/docscheck/) (Dokumentation), [`tools/traps/`](../../../tools/traps/) (Fallen), [`tools/genplugins/`](../../../tools/genplugins/) (Plugin-Liste), [`tools/notices/`](../../../tools/notices/) (Lizenzen), [`tools/uicoverage/`](../../../tools/uicoverage/) (jede Aktion von der Oberfläche genutzt), [`tools/testshard/`](../../../tools/testshard/) (Aufteilung der Tests in der CI).
- `scripts/`: [`scripts/build.sh`](../../../scripts/build.sh) (bauen), [`scripts/precheck.sh`](../../../scripts/precheck.sh) (alle Prüfungen vor einem Pull Request), [`scripts/update-docker.sh`](../../../scripts/update-docker.sh) (Updates einer Docker-Installation), [`scripts/image-scan.sh`](../../../scripts/image-scan.sh) (Schwachstellen mit Korrektur in Docker-Images, genutzt von `.github/workflows/image-watch.yml`) und die Docker-Tests `scripts/test-docker-*.sh`.
- Installation mit Docker: [`docker-setup.sh`](../../../docker-setup.sh), [`docker-compose.yml`](../../../docker-compose.yml), Dateien für die Container in `docker/`; das stabile SDK für Plugins als eigener Prozess: [`sdk/`](../../../sdk/) – der Vertrag in `sdk/proto/ewiki/plugin/v1` mit seinem erzeugten Go-Code (geschrieben von [`sdk/tools/protogen`](../../../sdk/tools/protogen/main.go) ohne protoc, in der CI mit `-check` geprüft), die Go-Seite eines Plugins in [`sdk/plugin`](../../../sdk/plugin/plugin.go) (`plugin.Serve`: Start-Nachricht, Handschlag, Sitzung), das Lesen und Prüfen des Manifests eines Plugins in [`sdk/manifest`](../../../sdk/manifest/manifest.go) (Namensraum, Pfade der Aktionen, Freigaben, Schemas) das kleinste Beispiel-Plugin in [`sdk/examples/hello`](../../../sdk/examples/hello/main.go) und eines mit eigener Datenbank und Migrationen in [`sdk/examples/notes`](../../../sdk/examples/notes/main.go).
