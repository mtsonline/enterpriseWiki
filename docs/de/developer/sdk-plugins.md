# SDK-Plugins entwickeln

Ein **SDK-Plugin** läuft als eigener Prozess, vom Wiki abgeschottet, und spricht mit dem Wiki nur über den stabilen Vertrag `ewiki.plugin.v1` (gRPC über Unix-Sockets). Es nutzt nur das SDK in `sdk/` (eigenes Go-Modul unter Apache-2.0), nie die internen Pakete des Wikis. Core-Plugins, die ins Wiki kompiliert werden, beschreibt [plugins.md](plugins.md).

**Stand:** SDK-Plugins laufen im **Entwicklungsmodus** eines Wikis (Programm und Manifest in `config.yaml`) oder werden als signierte Pakete installiert (siehe *Paket bauen*). Der Wirt bietet die Fähigkeiten `host@1` (Rechte prüfen und Einstellungen), `actions@1` (Anfragen an die Aktionen des Plugins), `events@1` (Ereignisse des Wikis; Folgen gehen über den Ausgang der eigenen Datenbank), `people@1` (Personen und Gruppen, siehe unten) und `content@1` (Seiten und Kategorien, siehe unten). `GetLicense`, `Status`, `Translate` und `Events.Enqueue` antworten vorerst mit *unimplemented*. Dateien und die übrigen Erweiterungspunkte des Vertrags gibt es noch nicht. Die nächsten Schritte stehen in der Roadmap.

## Was Sie brauchen

- Go (die Version aus `sdk/go.mod`) und einen Checkout des Repositorys. Das SDK ist noch nicht als Modul veröffentlicht: Bauen Sie Ihr Plugin im Modul `sdk` (wie `sdk/examples/hello`) oder lassen Sie eine `replace`-Anweisung in Ihrer `go.mod` auf `sdk/` des Checkouts zeigen.
- Einen Linux-Server mit Landlock im Kernel. Ohne Landlock startet das Wiki kein Plugin, außer der Betreiber setzt `plugins.sandbox: off` (siehe die Admin-Doku zu Plugins). Netz und Signale sperrt zusätzlich ein seccomp-Filter auf jedem Kernel (siehe unten).
- Ein Wiki, dessen `config.yaml` Sie ändern dürfen, zum Beispiel eines, das mit `./scripts/build.sh` und `./bin/ewiki serve` läuft.

## Ein neues Plugin anlegen

`ewiki-plugin new` legt ein Plugin an, das sofort baut und `lint` und seine eigenen Tests besteht:

```bash
(cd sdk && go build -o /usr/local/bin/ewiki-plugin ./cmd/ewiki-plugin)
ewiki-plugin new --sdk "$PWD/sdk" --author "Acme" acme.timesheet ../acme.timesheet
cd ../acme.timesheet && go mod tidy && go test ./...
ewiki-plugin lint .           # mit --strict gelten die Regeln des Projekts als Fehler
ewiki-plugin test .           # startet das Plugin wie das Wiki
```

- **`new`** schreibt `plugin.yaml` (ein Recht, eine Aktion `GET hello`, alle Texte auf Englisch und Deutsch), `main.go`, `main_test.go` (auch ein Test, der das Plugin baut und wie das Wiki startet, mit `plugintest`), `go.mod` (mit `replace` auf das SDK, solange es nicht veröffentlicht ist) und eine `README.md` mit den nächsten Schritten. Es schreibt nie in einen Ordner, der nicht leer ist; die ID muss der Namensraum-Regel folgen, `core.` ist dem Kern vorbehalten.
- **`lint`** liest `plugin.yaml` genau wie das Wiki (`manifest.Load`) und nennt jeden Fund mit Datei und dem, was zu tun ist. Dazu prüft es:
  - jeden Text auf Englisch und Deutsch, auch die Titel der Einstellungen (`x-ewiki-i18n`);
  - eine freizügige Lizenz;
  - Migrationen fortlaufend nummeriert und nur mit eigener Datenbank (`database: true`);
  - keinen privaten Schlüssel, keine `.key`-Datei und kein Token im Ordner;
  - `gofmt` und `go vet`.

  Texte und Lizenz sind bei Plugins anderer Anbieter Warnungen; `--strict` macht sie zu Fehlern (so gelten sie für die Plugins des Projekts).
- **`test`** baut das Plugin (oder nimmt das Programm aus `--program`) und startet es als echten Prozess wie das Wiki. Es prüft:
  - den Handschlag: Startgeheimnis, Plugin-ID und die SHA-256 von `plugin.yaml` (ein Programm, das mit einer anderen `plugin.yaml` gebaut wurde, wird abgewiesen);
  - `Start` und `Ping` (der Zustand muss OK sein);
  - jede `GET`-Aktion ohne Pfad- und Pflicht-Parameter, aufgerufen als angemeldete Person: Der Status muss `success_status` sein, die Antwort muss zum Antwort-Schema passen;
  - `Stop` und das Ende des Prozesses, wenn seine Standardeingabe schließt.

  Aktionen, die Daten ändern oder Parameter brauchen, prüfen die eigenen Tests des Plugins; dafür gibt es das Paket [`plugintest`](../../../sdk/plugintest/plugintest.go) (`Start`, `Do`, `Close`). Rechte, Proxy und die Dienste des Wirts prüft nur ein Wiki. Ein Plugin mit eigener Datenbank bekommt mit `--database URL` ein Schema, in dem die Migrationen schon angewendet sind.
- Das Paket baut `pack` aus dem Programm, nicht aus den Quellen (siehe [Paket bauen](#paket-bauen)); die `README.md` des neuen Plugins nennt die Befehle.

## Das Beispiel-Plugin

[`sdk/examples/hello`](../../../sdk/examples/hello) ist das kleinste vollständige Plugin; die Tests des Wikis starten es als echten Prozess. Beginnen Sie mit einer Kopie. Es hat zwei Dateien:

```
main.go       das Programm: Handschlag, Lebenszyklus, Aktionen
plugin.yaml   das Manifest, auch ins Programm eingebettet (go:embed)
```

Das Programm ruft `plugin.Serve` mit ID, Version und Manifest auf. Der Wirt prüft, dass das Programm mit genau dem Manifest gebaut ist, das er geladen hat.

```go
//go:embed plugin.yaml
var manifest []byte

func main() {
	err := plugin.Serve(plugin.Info{ID: "acme.board", Version: "1.0.0", Manifest: manifest},
		func(h *plugin.Host) pluginv1.PluginServer { return &board{host: h} })
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
```

`board` bettet `pluginv1.UnimplementedPluginServer` ein und beantwortet, was es braucht: `Start`, `Stop` und `Ping` für den Lebenszyklus, `HandleHTTP` für seine Aktionen, dazu `ValidateSettings` und `SettingsChanged`, wenn es Einstellungen hat.

## Das Manifest

`plugin.yaml` beschreibt alles, was der Wirt prüft, bevor das Plugin eine Anfrage sieht. Der Wirt lehnt ein Manifest mit unbekannten Feldern, Namen außerhalb des Namensraums des Plugins oder Pfaden ab, die den API-Teil des Plugins verlassen. `manifest.Load` im SDK prüft genauso; ein Unit-Test Ihres Plugins kann also sein eigenes Manifest laden.

**Felder, die dieses Wiki anbietet:** Der Vertrag beschreibt mehr, als der Wirt bisher anbietet. Dieses Wiki setzt `manifest_version`, `id`, `version`, `name`, `description`, `author`, `homepage`, `license`, `sdk`, `requires`, `optional`, `serves`, `grants`, `permissions`, `limits`, `settings`, `actions`, `notification_kinds`, `database`, `events`, `element_types`, `macros`, `jobs`, `kinds` (die Arten der Core-Plugins; die Administration ordnet nach der ersten), `keys`, `personal_data`, `person_data`, `element_data`, `link_previews`, `property_types`, `editor_commands`, `content_policies`, `publish_options`, `notification_channels`, `form_field_types`, `workflow_steps`, `workflow_conditions`, `workflow_triggers`, `templates`, `content_kinds`, `upload_scanner`, `thumbnails`, `source_kinds`, `audit_sink`, `ui` (Wege 1 und 2 an den Stellen `settings`, `admin.page` und `global.page`), `emits`, `settings_per_site`, `resources`, `connections` und `languages` (ohne Sprachpakete) um. Ein Manifest mit einem anderen gesetzten Feld (zum Beispiel `languages`) wird mit dem Namen des Feldes abgelehnt, nie angenommen und ohne Wirkung gelassen. Die Liste wächst, wenn der Wirt mehr kann; sie steht in `checkManifestFields` in `internal/sdkplugins/manifestfields.go`, und ein Test macht jedes neue Feld des Vertrags zu einer Entscheidung.

- **`id`, `version`, `name`, `sdk`:** Die ID hat mindestens zwei Teile (zum Beispiel acme.board) und beginnt nie mit `core.`. Jedes Recht, jede Aktion und jede Einstellung trägt sie als Präfix.
- **`permissions`:** die eigenen Rechte des Plugins. Rechte mit `SCOPE_GLOBAL` bekommen Rollen. Rechte mit `SCOPE_CATEGORY` vergeben die Regeln einer Kategorie; `presets` nimmt sie in Vorlagen wie `reader` auf. Rechte für Instanz-Administratoren gehören dem Kern.
- **`grants`:** was das Plugin bei der Administration erbittet, jeweils mit `reason`: Ziele im Netz wie `net:api.example.com` (Port 443) oder `net:api.example.com:8443` und die Freigaben für den Ausgang und für Ereignisse (`audit.write`, `notify.send`, `mail.send`, `content.read`, `users.read`), für Inhalte (`content.read`, `content.write`) sowie für Personen und Gruppen (`users.read`, `groups.read`, `emails.read`).
- **`requires`, `optional`:** die Fähigkeiten, die das Plugin braucht, zum Beispiel `host@1`, und die es nutzt, wenn es sie gibt. Nennt `requires` eine Fähigkeit, die das Wiki nicht bietet, startet das Plugin nicht. Die Administration zeigt den Grund, und ein Paket damit wird schon beim Einreichen abgelehnt. Welche Fähigkeiten es gibt, erfährt das Plugin im Handschlag (`Host.Capabilities`).
- **`serves`, `macros`, `element_types`:** Erweiterungsdienste des Plugins. Davon ruft der Wirt bisher nur `Macros`, `ElementTypes`, `Privacy`, `LinkPreviews`, `PropertyTypes`, `EditorCommands`, `ContentPolicy`, `NotificationChannel`, `FormFields`, `WorkflowSteps`, `WorkflowConditions`, `WorkflowTriggers`, `Templates`, `UploadScanner`, `SourceResolvers` und `AuditSink` auf; ein Manifest mit einem anderen wird vorerst abgelehnt. Mit `serves: [Macros]` nennt das Plugin seine Bausteine für Seiten unter `macros` (`name`, `label`, `description`, `group`, `params` als JSON-Schema, `rendering: RENDERING_STATIC`) und beantwortet `RenderMacro` (in Go: `pluginv1.UnimplementedMacrosServer` einbetten und `RenderMacro` umsetzen; `plugin.Serve` meldet ihn dann an). In einer Seite steht ein Baustein mit der Plugin-ID: `::acme.board.card{title="Plan"}`. Der Wirt prüft die Einstellungen gegen das Schema, bevor das Plugin sie sieht, und baut daraus den Dialog des Editors. Er fragt ohne Person: Das Ergebnis ist für alle Lesenden gleich, also darf nichts davon abhängen, wer liest (das gehört in die Aktionen, die die Person prüfen). Er bereinigt das HTML (keine Skripte, Stile, Formulare oder Bilder fremder Websites), begrenzt Größe (`core.plugins.sdk_macro_kb`) und Zeit (`core.plugins.sdk_macro_seconds`) und bewahrt es `max_age_seconds` auf, höchstens `core.plugins.sdk_macro_cache_seconds`. Scheitert das Plugin oder ist es zu langsam, sehen Lesende statt des Bausteins einen Hinweis. Bausteine mit Inhalt und Live-Inseln gibt es noch nicht.
- **`element_types`:** Elementtypen des Plugins. Jeder baut auf `core.html` auf (`extends: core.html`; andere werden vorerst abgelehnt): Editor, Suche, Versionen und Export der Seiten werden mitgenutzt. `body` ist das JSON-Schema der eigenen Felder (Typen Text, Zahl, Ja/Nein, Auswahl, Datum, Link); daraus baut der Wirt das Formular unter dem Editor, es läuft also kein Code des Plugins im Browser. Der Inhalt eines solchen Elements ist `{"format", "source", "fields"}`; der Wirt bringt die Werte des Formulars in den richtigen Typ und prüft sie gegen das Schema. Mit `validate: true` fragt er danach `ValidateElement` (Probleme mit `field` und `message` lehnen das Speichern ab), mit `render: true` fragt er `RenderElement` und speichert die Antwort mit der Version, bereinigt und begrenzt wie bei Bausteinen (in Go: `pluginv1.UnimplementedElementTypesServer` einbetten; `plugin.Serve` meldet ihn an; `serves: [ElementTypes]`). Beides geschieht ohne Person: Das Ergebnis ist für alle Lesenden gleich. Beim Lesen wird das Plugin nie gefragt: Die Seite zeigt den Text und das beim Speichern Erzeugte, auch während das Plugin steht. Speichern braucht das laufende Plugin, wenn es prüft oder erzeugt, und wird sonst mit einer klaren Meldung abgelehnt. Ein Typ heißt `<plugin-id>.<name>` (oder wie das Plugin). Instanz-Beschriftungen gibt es noch nicht.
- **`settings`:** ein JSON-Schema der Einstellungen. Die Administration baut daraus ihr Formular.
- **`actions`:** die API des Plugins, siehe unten.

## Aktionen

Jede Aktion ist unter `/api/v1/x/<plugin-id>/<pfad>` erreichbar und hat eine ID, eine Methode, einen Pfad und genau eine Regel für den Aufrufer:

```yaml
actions:
  - id: acme.board.cards.move
    category: CATEGORY_ACTION
    method: POST
    path: boards/{board}/cards/{card}/move
    summary: {text: {en: Move a card, de: Eine Karte verschieben}}
    permission: {key: acme.board.edit, scope: SCOPE_CATEGORY, category_param: board}
    path_params:
      json: '{"type": "object", "properties": {"board": {"type": "string", "pattern": "^[1-9][0-9]{0,17}$"}, "card": {"type": "string"}}}'
    body:
      json: '{"type": "object", "additionalProperties": false, "required": ["to"], "properties": {"to": {"type": "string"}}}'
    safety: {changes: true}
    success_status: 200
```

- **Wer aufrufen darf:** `permission` (ein Recht des Kerns oder des Plugins), `signed_in: true` oder `public: true`. Der Wirt prüft es für genau die Identität der Anfrage; die Grenzen eines API-Schlüssels und von `--as` gelten also.
- **Rechte auf einer Kategorie:** Mit `scope: SCOPE_CATEGORY` nennt `category_param` den Pfad- oder Query-Parameter mit der ID der Kategorie, oder `element:<name>` für die ID eines Elements. Was die Person nicht sehen darf, beantwortet der Wirt mit 404; fehlt nur das Recht, mit 403. Ein Feld im Inhalt kann die Kategorie noch nicht nennen.
- **Eingaben:** `path_params`, `query` und `body` sind JSON-Schemas. Pfad- und Query-Werte sind Zeichenketten. Ungültige Eingaben beantwortet der Wirt mit 400; sie erreichen das Plugin nie. Ein Schema kann keine anderen Dokumente laden.
- **Sicherheit:** `safety.changes` kennzeichnet eine Aktion, die etwas ändert; Aktionen mit GET oder HEAD dürfen nichts ändern, weil diese Methoden keinen CSRF-Schutz haben. Der Wirt schreibt jeden ändernden Aufruf ins Audit-Protokoll, jeden Aufruf mit einer anderen Methode als GET oder HEAD in jedem Fall. `safety.recent_sign_in` macht eine Aktion kritisch: Sie läuft nur nach einer Anmeldung in den letzten 15 Minuten oder über die Kommandozeile auf dem Server, nie mit einem API-Schlüssel.
- **Noch nicht unterstützt** (der Wirt lehnt das Manifest ab, statt die Prüfung auszulassen): eingehende Endpunkte für andere Systeme (`inbound`, `CATEGORY_PROTOCOL`) und eigene Größengrenzen (`safety.body_limit`; es gelten die Experteneinstellungen `core.plugins.sdk_body_kb` und `core.plugins.sdk_answer_kb`).

## Anfragen beantworten

`plugin.ServeHTTP` macht aus der weitergeleiteten Anfrage einen gewöhnlichen Aufruf eines `http.Handler`. Der API-Teil des Plugins ist aus dem Pfad entfernt:

```go
func (b *board) HandleHTTP(s grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart]) error {
	return plugin.ServeHTTP(s, b.mux())
}

func (b *board) mux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /boards/{board}/cards/{card}/move", b.move)
	return mux
}
```

- `plugin.Call(r.Context())` liefert die Person der Anfrage (ID, Benutzername, Anzeigename; nie die E-Mail-Adresse) und das Aufruf-Token.
- Die Anfrage enthält keine Cookies, keine Kopfzeile `Authorization` und nicht die Adresse des Aufrufers. Die Antwort darf nur Kopfzeilen aus einer festen Liste setzen.

## Den Wirt aufrufen

`plugin.Host` ist der Client des Wirts. Mit `plugin.ForCall(r.Context())` handelt ein Aufruf für die Person der Anfrage; ohne `ForCall` handelt er für das eigene Konto des Plugins, das noch keine Rechte hat.

```go
res, err := b.host.CheckPermission(plugin.ForCall(r.Context()), &pluginv1.CheckPermissionRequest{
	Key: "core.category.edit", Object: &pluginv1.ObjectRef{Kind: "category", Id: board}})
```

- **Rechte:** `CheckPermission(s)` für Rechte des Kerns und des Plugins, global oder auf einer Kategorie oder einem Element der Site der Anfrage.
- **Einstellungen:** `GetSettings` liefert die eigenen Einstellungen des Plugins, mit Geheimnissen, und seine Grenzen. Der Wirt hat sie nach dem Schema geprüft; `ValidateSettings` ergänzt die eigenen Regeln des Plugins, und `SettingsChanged` meldet eine Änderung auf jedem Knoten.
- **Einstellungen je Site:** Mit `settings_per_site: true` (und Einstellungen) hat jede Site des Wikis eigene Einstellungen. `GetSettings` mit der Site des Aufrufs (`plugin.Call(ctx).GetSite()`) liefert die dieser Site; was eine Site nicht festlegt, hat sie von der Haupt-Site. `SettingsChanged` nennt die Site (leer für die Haupt-Site). Ohne das gelten die Einstellungen der Haupt-Site auf jeder Site, und eine andere Site lehnt Änderungen daran ab. Das Beispiel-Plugin `hello` grüßt je Site.
- **Lizenz, Status:** `GetLicense` und `Status` gehören zum Vertrag, das Wiki antwortet darauf aber vorerst mit *unimplemented*.
- **Texte:** Ein Plugin bringt seine eigenen Texte in `locales/<sprache>.json` mit, genannt im Manifest unter `languages` (`- {language: de, file: locales/de.json}`); Englisch ist Pflicht, als Rückfall. Die Schlüssel beginnen mit der ID des Plugins; Texte können `{name}` und Pluralformen (`…_one`, `…_other`) enthalten. Höchstens 50 Sprachen, je Datei 2000 Texte mit höchstens 2000 Zeichen und 256 KB. `Translate` liefert Texte in einer Sprache für eine Nachricht des Plugins (eine E-Mail, eine Chat-Nachricht): die eigenen Schlüssel aus diesen Dateien (eine Sprache mit Region fällt auf ihre Sprache zurück, dann auf Englisch), jeden anderen Schlüssel aus den Texten der Oberfläche des Wikis, wie die Site des Aufrufs sie übersetzt hat (mit `plugin.ForCall`; ohne die der Haupt-Site), nie die eines anderen SDK-Plugins. Ein Schlüssel ohne Text kommt als er selbst zurück; `count` wählt die Pluralform. Sprachpakete (`pack: true`, Texte des Kerns und anderer Plugins) werden abgelehnt: Ein Plugin ändert nie andere Texte; Sprachpakete gehören in den Ordner `locales` des Datenordners des Wikis (Admin-Doku). Das Beispiel-Plugin `hello` grüßt auf Deutsch und Englisch.
- **Andere Server:** `Host.HTTPClient(timeout)` geht über den Proxy des Wirts und erreicht nur die bestätigten Ziele aus `net:`. Eigene TCP-Verbindungen kann ein Plugin nicht öffnen.

## Eigene Datenbank

Mit `database: true` im Manifest bekommt das Plugin eine eigene PostgreSQL-Datenbank, mit einer eigenen Rolle und einem Schema, das ihr gehört; Datenbank, Rolle und Schema tragen denselben Namen. [`sdk/examples/notes`](../../../sdk/examples/notes) zeigt es: Es speichert Notizen in einer eigenen Tabelle.

- **Migrationen** brauchen `database: true` im Manifest (ein Paket mit Migrationen ohne diese Angabe wird abgelehnt: sie würden nie laufen). Sie liegen als `migrations/NNNN_name.sql` neben `plugin.yaml` (vier Ziffern ab `0001`, Kleinbuchstaben, Ziffern und `_`). Der Wirt führt die neuen vor jedem Start aus, mit der Rolle des Plugins, jede in einer eigenen Transaktion, und vermerkt sie in der Tabelle `ewiki_migrations` des Schemas. Ändern Sie eine angewandte Migration nie, sondern schreiben Sie eine neue: Eine geänderte oder fehlende angewandte Migration schaltet das Plugin ab.
- **Verbinden:** `Host.DatabaseURL()` liefert die Verbindung für jeden PostgreSQL-Treiber, etwa pgx mit `database/sql`. Sie führt zu einem Socket des Wirts im Verzeichnis des Plugins, mit einem Passwort nur für diesen Prozess. Der Suchpfad ist das eigene Schema; Tabellen brauchen keinen Schema-Namen.

```go
db, err := sql.Open("pgx", host.DatabaseURL()) // import _ "github.com/jackc/pgx/v5/stdlib"
```

- **Grenzen** setzt der Wirt, das Plugin kann sie auch mit `SET` nicht aufheben: gleichzeitige Verbindungen (Vorgabe 10; halten Sie den eigenen Pool darunter), die Dauer einer Abfrage (Vorgabe 60 s) und einer offenen Transaktion ohne Abfrage (Vorgabe 60 s). Abbruch-Anfragen des Treibers erreichen den Server nicht; der Wirt bricht selbst ab.
- Nur Protokoll 3.0, ohne TLS (der Socket ist lokal). Replikation gibt es nicht.

## Ausgang: Folgen im Wiki

Was aus einer Änderung des Plugins im Wiki folgen soll, schreibt das Plugin in derselben Transaktion wie die Änderung in seinen Ausgang. So gilt beides oder nichts: Scheitert die Transaktion, entsteht auch kein Eintrag; gelingt sie, übernimmt das Wiki den Eintrag genau einmal, auch nach einem Absturz. Der Ausgang liegt im Schema `ewiki_outbox` der eigenen Datenbank; das Plugin schreibt nur über dessen Funktionen und kann die Tabellen weder lesen noch ändern.

Es gibt vier Arten: Einträge im Audit-Protokoll des Wikis (Recht `audit.write`), Benachrichtigungen (Recht `notify.send`), E-Mails und Rundschreiben (Recht `mail.send`). Das Recht steht im Manifest (`grants`), und der Administrator muss es bestätigen.

```go
tx, _ := db.BeginTx(ctx, nil)
tx.ExecContext(ctx, `INSERT INTO notes (text) VALUES ($1)`, text)
tx.ExecContext(ctx, `SELECT ewiki_outbox.audit($1, 'example.notes.note.add', 'note', $2, '{"author": "a"}')`, site, id)
tx.Commit()
```

- **`ewiki_outbox.audit(site, action, entity_type, entity_id, detail [, idempotency_key [, ordering_key]])`:** `site` ist der Name der Website (aus dem Aufruf: `plugin.Call(ctx).GetSite()`). `action` beginnt mit der ID des Plugins und einem Punkt. `detail` ist ein JSON-Objekt; Felder, deren Name nach einem Geheimnis aussieht (`password`, `secret`, `token`, Endung `_key`), und das Feld `plugin` lehnt die Funktion ab. Im Audit-Protokoll steht der Eintrag unter dem Konto des Plugins `<plugin-id>@plugin`, nie unter einer Person, und `detail` bekommt das Feld `plugin`.
- **`ewiki_outbox.notify(site, kind, people, groups, title, body [, link [, object_kind, object_id [, idempotency_key [, ordering_key]]]])`:** eine Benachrichtigung in der Glocke und, je nach Einstellung der Person, per E-Mail. `kind` steht im Manifest unter `notification_kinds` (`<plugin-id>.<art>`, mit Beschriftung je Sprache); Personen schalten die E-Mails jeder Art im Profil ein und aus, `email_default` gibt die Vorgabe. `people` und `groups` sind IDs (`bigint[]`, zusammen mindestens eine, höchstens 1000 Personen und 100 Gruppen); Gruppen löst das Wiki beim Übernehmen auf, nur aktive Konten bekommen etwas, höchstens so viele, wie die Experteneinstellung `core.plugins.sdk_notify_recipients` erlaubt (Vorgabe 10 000; darüber schlägt der Eintrag fehl). `title` und `body` sind reiner Text je Sprache (`{"de": …, "en": …}`; Titel 1 bis 200 Zeichen, Text höchstens 2000); jede Person bekommt ihre Sprache, sonst Englisch. `link` ist ein Pfad im Wiki (`/c/5`, nie eine andere Adresse). Nennt der Eintrag ein Objekt (`element` oder `category` mit ID), bekommen ihn nur Personen, die es sehen dürfen; ist das Element gelöscht, niemand. Absender ist das Plugin.
- **`ewiki_outbox.mail(site, people, groups, subject, body [, idempotency_key [, ordering_key [, addresses [, html [, attachments]]]]])`:** eine E-Mail über die Warteschlange des Wikis, mit dessen Absender und Signatur. Empfänger sind Personen und Gruppen des Wikis (IDs wie bei `notify`); jede aktive Person mit Adresse bekommt eine eigene Nachricht in ihrer Sprache. Höchstens so viele Empfänger, wie `core.plugins.sdk_mail_recipients` erlaubt (Vorgabe 10 000). `subject` (1 bis 200 Zeichen, eine Zeile) und `body` (1 bis 20 000 Zeichen) sind reiner Text je Sprache. Was darüber hinausgeht, muss ein Administrator für das Plugin einzeln freigeben (Einstellungen des Plugins in der Administration), sonst lehnt die Funktion den Eintrag ab: `addresses` (bis 100 Adressen, die zu keiner Person im Wiki gehören; jede bekommt eine eigene Nachricht in der Vorgabesprache des Wikis), `html` (je Sprache; das Wiki säubert es: nur Formatierung, Listen, Tabellen und Links, keine Bilder) und `attachments` (1 bis 10 Objekte `{"name", "content_type", "data"}`, `data` in Base64, im Rahmen der Größe eines Eintrags). Benannte Argumente helfen: `ewiki_outbox.mail(…, addresses => '{gast@example.org}')`.
- **`ewiki_outbox.bulk_mail(site, recipients, subject, body [, html [, idempotency_key [, ordering_key]]])`:** Rundschreiben an die Abonnenten des Plugins, eine Portion je Eintrag. Eine Administratorin oder ein Administrator muss es für das Plugin erlauben (*Rundschreiben an Abonnenten*); HTML braucht zusätzlich *HTML in E-Mails*. `recipients` ist ein JSON-Array aus bis zu `core.plugins.sdk_bulk_portion` Objekten (Vorgabe 200, höchstens 1000) `{"address", "subscription", "lang", "vars"}`: die Adresse, die Nummer des Abonnements beim Plugin (eine positive ganze Zahl, die bleibt), wahlweise eine Sprache und bis zu 10 Werte (`{"name": "Ana"}`, je höchstens 200 Zeichen). Jeder Text muss `{{unsubscribe_url}}` enthalten. Das Wiki setzt je Empfänger `{{email}}`, `{{unsubscribe_url}}` und `{{var.name}}` ein (in HTML maskiert). Jeder Empfänger bekommt eine eigene Nachricht. Hat das Wiki eine `https`-Adresse, trägt sie auch `List-Unsubscribe` und `List-Unsubscribe-Post` (ein Klick, RFC 8058). Die Seite hinter der Adresse gehört dem Wiki: Wer sich dort abmeldet, wird vom Wiki vermerkt und bekommt nie wieder Rundschreiben des Plugins zu diesem Abonnement. Das Plugin erfährt es als Ereignis `core.mail.unsubscribed` (Objekt `mail.subscription` mit der Nummer; im Manifest unter `events` abonnieren, Recht `mail.send`). Wer sich neu anmeldet, braucht eine neue Nummer. Das Beispiel-Plugin `notes` zeigt alles (`circular`).
- **`ewiki_outbox.event(site, type, object_kind, object_id, payload [, idempotency_key [, ordering_key]])`:** ein Ereignis des Plugins (siehe *Ereignisse des Plugins*). `type` steht im Manifest unter `emits`. Das Objekt ist ein Element, eine Kategorie, eine Person (`element`, `category`, `person`) oder eine Art des Plugins (`<plugin-id>.<art>`), mit einer positiven Kennung. `payload` ist ein JSON-Objekt; das Wiki prüft es bei der Übernahme gegen das Schema im Manifest.
- **Doppelt geschrieben:** Ein zweiter Eintrag mit demselben `idempotency_key` wird übergangen; die Funktion gibt dann `false` zurück.
- **Reihenfolge:** Einträge mit demselben `ordering_key` übernimmt das Wiki der Reihe nach. Ein fehlgeschlagener Eintrag hält die späteren nicht auf.
- **Grenzen** (Experteneinstellungen): Größe eines Eintrags (Vorgabe 64 KiB), wartende Einträge (10 000), neue Einträge je Minute (6000). Darüber scheitert der Aufruf und damit die Transaktion des Plugins.
- **Fehlschläge:** Das Wiki versucht einen Eintrag bis zu zehnmal, mit wachsender Wartezeit. Danach gilt er als fehlgeschlagen und geht nicht verloren: Ein Administrator versucht ihn erneut oder verwirft ihn. Ein Eintrag, dessen Recht nicht mehr bestätigt ist oder der die Regeln verletzt, schlägt sofort fehl. Das Wiki prüft jeden Eintrag beim Übernehmen noch einmal selbst.
- Im Entwicklungsmodus bestätigt `grants` in `plugins.sdk_dev` die Rechte: `[{program: …, manifest: …, grants: [audit.write, notify.send, mail.send, content.read, content.write, users.read, emails.read]}]`.

## Personen und Gruppen

Mit dem bestätigten Recht `users.read` (und `groups.read` für Gruppen) liest ein Plugin Personen über `Host.People` (Fähigkeit `people@1`). Geben Sie `plugin.ForCall(ctx)` mit: Der Wirt antwortet mit genau dem, was die Person der Anfrage sehen darf. Ohne das findet das eigene Konto des Plugins niemanden.

```go
p, err := b.host.People.Resolve(plugin.ForCall(r.Context()), &pluginv1.ResolveRequest{Identifier: "ana@example.com"})
```

- **`Resolve`:** nach E-Mail-Adresse (nur mit `emails.read` und nur eine Adresse, die die Person sehen darf), Kennung (`name@anbieter`), einem Benutzernamen, den nur ein Konto hat, oder Verweis (`ewiki:user:42`). Wen die Person nicht öffnen darf, ergibt `NotFound`, wie niemand.
- **`GetPerson`, `Resolve`:** die Visitenkarte wie auf der Personenseite (`profile_json`, ohne Foto), die E-Mail-Adresse nur mit `emails.read`. Jede Karte zählt gegen `core.people.views_per_hour` der Person (`ResourceExhausted`, wenn verbraucht).
- **`ListPeople`:** nur die Verweise (Kennung, Handle, Name) aktiver Personen, die die Person finden darf, mit einer Suche ab zwei Zeichen (sonst `InvalidArgument`; Personen mit `core.users.manage` brauchen keine). Seiten zu höchstens 100, weiter mit `next_cursor`. `include_disabled` wird abgelehnt.
- **`ListGroups`, `GetGroup`:** die Gruppen, die die Person auflisten darf; die Zahl der Mitglieder nur mit `core.groups.manage`. **`ListMembers`** (auch `ListPeople` mit `group`) braucht beide Rechte und `core.groups.manage`.
- **`GetPersonData`, `PutPersonData`:** die eigenen Daten des Plugins zur Person des Aufrufs (Manifest `person_data`; siehe *Personenbezogene Daten* unten). Eine andere Person, ein Gast oder ein Aufruf ohne Person (Job, Ereignis) wird abgelehnt.
- **Noch nicht:** `Person.groups`, `language`, `time_zone` und `last_seen_at` bleiben leer; `federated` findet nur die Personen dieses Wikis, weil es noch keine Partner-Wikis gibt.

## Inhalte

Mit dem bestätigten Recht `content.read` liest ein Plugin Seiten und Kategorien über `Host.Content`, mit `content.write` legt es sie an, ändert sie und verschiebt sie in den Papierkorb (Fähigkeit `content@1`). Geben Sie `plugin.ForCall(ctx)` mit: Der Wirt antwortet mit genau dem, was die Person der Anfrage sehen darf, nach denselben Regeln wie die API. Ohne das findet das eigene Konto des Plugins nichts.

```go
e, err := b.host.Content.GetElement(plugin.ForCall(r.Context()), &pluginv1.GetElementRequest{
	Ref: &pluginv1.ObjectRef{Kind: "element", Id: "17"}})
```

- **`GetElement`:** ein Element, das die Person sehen darf, so wie `GET /api/v1/elements/{id}` es zeigt: Titel, Typ, Kategorie, Schlagwörter, Version, Zeiten, Adresse und das HTML für diese Person. `body_json` nur mit `with_body` und dem Recht zum Bearbeiten. `updated_by` nur, wenn die Person diese Person öffnen darf. Der Aufruf wird protokolliert, wenn der Administrator Aufrufe protokolliert.
- **`ListElements`:** die Elemente einer Kategorie, die die Person sehen darf, in der Reihenfolge der Kategorie, ohne versteckte Elemente; mit `recursive` auch die der Unterkategorien, mit `types` nur diese Typen (höchstens 20). Ohne HTML und Inhalt. Seiten zu höchstens 100, weiter mit `next_cursor`.
- **`GetCategory`, `ListCategories`:** eine Kategorie oder die Kategorien unter einer übergeordneten (ohne: die oberste Ebene), so wie die Navigation sie zeigt. Kategorien der obersten Ebene sind Bereiche (`space`, `key`). `ListCategories` liefert keine Adresse (`path`).
- **`CreateElement`** (Recht `content.write`): wie `POST /api/v1/elements`, mit dem Recht zum Anlegen in der Kategorie, den Prüfungen des Elementtyps und den Grenzwerten des Wikis. Der Titel hat genau eine Sprache; das ist die Sprache der Seite. Mit `idempotency_key` (bis 128 Zeichen ohne Leerzeichen) liefert eine Wiederholung innerhalb von 24 Stunden das zuerst angelegte Element statt eines zweiten. `draft` und `properties_json` werden abgelehnt (*unimplemented*).
- **`UpdateElement`** (Recht `content.write`): eine neue Version wie `PUT /api/v1/elements/{id}`, mit dem Recht zum Bearbeiten. `base_revision` ist Pflicht: Hat inzwischen jemand gespeichert, lautet die Antwort `Aborted` („conflict“), und nichts wird überschrieben. Was die Anfrage weglässt, bleibt; Schlagwörter ändern sich nur mit `set_tags`. Die Sprache ist die des Titels, sonst die Originalsprache.
- **`TrashElement`** (Recht `content.write`): in den Papierkorb wie `DELETE /api/v1/elements/{id}`; nichts wird endgültig gelöscht.
- **Audit-Protokoll:** Änderungen behalten die Person als Handelnde und nennen das Plugin als Weg (`via` `plugin:<id>`).
- **Nicht gefunden:** Was die Person nicht sehen darf, ergibt `NotFound`, wie etwas, das es nicht gibt.
- **`GetElementData`, `PutElementData`, `DeleteElementData`:** der eigene Wert des Plugins an einem Element, gespeichert vom Wiki (Manifest `element_data`, siehe unten). Lesen braucht `content.read` und das Recht, das Element zu sehen. Schreiben und Entfernen brauchen `content.write` und das Recht, es zu bearbeiten.
- **Noch nicht:** frühere Versionen (`revision`), `updated_since` und `properties_json` (bleibt leer). `QueryElements`, `ListRevisions`, `Search`, Kommentare und `ResolveSource` antworten mit *unimplemented*.

**Werte an Elementen, die das Wiki speichert (`element_data`):** Ein Plugin speichert einen Wert je Element und Schlüssel, für das Element als Ganzes (nicht je Sprache). Jeder Schlüssel hat das JSON-Schema eines flachen Objekts mit `"additionalProperties": false`. Beim Laden des Plugins wird es in Felder übersetzt:

| Schema einer Eigenschaft | Feld |
|---|---|
| `string` mit `maxLength` (höchstens 10000) | Text; über 500 Zeichen ein langer Text |
| `string` mit `enum` | Auswahl |
| `string` mit `format: date` / `date-time` | Tag / Zeitpunkt |
| `number`, `integer` | Zahl |
| `boolean` | Ja oder Nein |
| `array` aus Texten | Liste |
| `integer` mit `x-ewiki-type: person` / `page` | eine Person / eine Seite über ihre Nummer |

Was sich nicht übersetzen lässt (Objekte, mehrere Typen, ein Text ohne `maxLength`), wird mit dem Namen der Eigenschaft abgelehnt. `x-ewiki-column` (`state`, `day`, `at`, `person`, `num`, `ref`, `label`, je einmal und mit passendem Typ) gibt ein Feld für Berichte frei. Die Berichte des Wikis (`GET /api/v1/data/<plugin>.<schlüssel>`) zeigen nur diese Felder, nur für Elemente, die die lesende Person sehen darf. Eine Suche dort sieht nur die Bezeichnung an. Die anderen Felder bleiben die des Plugins. `title` (Englisch) und `x-ewiki-i18n` (`{"de": {"title": …}}`, wie bei Makros) benennen ein Feld und den Schlüssel. Die Felder behalten die Reihenfolge des Schemas. `PutElementData` schreibt einen Wert: geprüft gegen das Schema, höchstens 32 KB. `base_version` 0 legt ihn an, sonst muss es die gelesene Version sein (ein Konflikt ergibt *aborted*). Jede Änderung steht mit Person und Plugin im Audit-Protokoll (`plugin.element_data.put`, `.delete`). Beim Speichern des Elements bleibt der Wert erhalten; mit dem Element wird er gelöscht. Mit `portable: true` nimmt eine Kopie des Elements ihn mit. Ebenso ein Export seines Bereichs, aber ohne die Felder einer Person oder Seite: Ihre Nummern bedeuten in einem anderen Wiki etwas anderes. Ein Import übernimmt einen Wert nur, wenn der Schlüssel bekannt ist und der Wert noch passt. Personen in diesen Feldern werden mit der Person gelöscht (siehe *Geführtes Löschen* in der Admin-Doku). Höchstens 20 Schlüssel mit je 50 Feldern. Das Beispiel-Plugin `notes` speichert eine Prüfmarke an einer Seite (`pages/{page}/review`). **Werte je Fassung:** Ein Elementtyp des Plugins kann mit jeder Fassung, die er erzeugt, Werte seiner `element_data` mitgeben (`RenderElementResponse.data`, höchstens 20). Das Wiki prüft sie wie bei `PutElementData`; ein Wert, der nicht passt, lehnt das Speichern ab. Es speichert sie mit dieser Fassung, in ihrer Sprache und in derselben Transaktion. Das nächste Speichern dieser Sprache ersetzt sie. Berichte zeigen sie wie die anderen Werte. Die Grußkarte des Beispiel-Plugins `hello` gibt an, an wen sie geht, die Stimmung und die Sterne.

**Link-Vorschauen (`link_previews`, `serves: [LinkPreviews]`):** Für Adressen eines anderen Systems sagt das Plugin, was dahinter steht: `Preview` antwortet mit Titel (je Sprache), Beschreibung und Status. Jeder Eintrag hat einen `name`, die `connection`, mit der er liest, und bis zu 20 `patterns` wie `https://tracker.example.com/browse/*`. `*` steht für einen Teil des Pfads, der Host muss ein Host der Verbindung sein, http nur zum eigenen Rechner. Das Wiki ruft `Preview` mit dem Aufruf-Token einer Person in `context` auf (in Go: `plugin.WithCall(ctx, req.GetContext())`, dann `Host.ConnectionClient`). So wirkt die Verbindung nur für diese Person. In Seiten zeigt sie der Baustein `link-preview` des Kerns, auf eine von zwei Arten, die die schreibende Person wählt: *nur für Berechtigte* (jede angemeldete Person mit ihrer eigenen Verbindung; nur für Verbindungen je Person) oder *für alle gespeichert* (gelesen mit der Verbindung der speichernden Person, mit der Seite gespeichert und allen Lesenden mit Datum gezeigt). Gezeigt wird nur der Text, gekürzt auf 200, 500 und 40 Zeichen; `icon` und `macro_name` werden noch nicht genutzt. `max_age_seconds` begrenzt, wie lange die Vorschau einer lesenden Person aufbewahrt wird (höchstens 5 Minuten). Das Beispiel-Plugin `hello` zeigt für seine Kontoseiten das Konto beim Anmeldedienst.

**Eigenschaftstypen (`property_types`, `serves: [PropertyTypes]`):** Typen von Eigenschaften von Seiten mit der ID `<plugin>.<name>` (`name`, `label` mit Englisch, `description`; höchstens 20). Beim Speichern eines Werts ruft das Wiki vor der Transaktion und ohne Person `ValidateValue` auf. Gemeldete Probleme lehnen den Wert ab, mit bis zu drei ihrer Meldungen; `value_json` ist der normalisierte Wert. Danach ruft es `FormatValue` in jeder Sprache des Wikis auf (`text`, höchstens 500 Zeichen, und `sort_key`, höchstens 200). Gespeichert wird `{"value", "text": {Sprache: …}, "sort"}`, der Sortierschlüssel als Text, nach dem Listen sortieren und filtern. Zum Anzeigen fragt das Wiki das Plugin also nie; Werte bleiben lesbar, wenn das Plugin weg ist. Ist das Plugin aus oder antwortet nicht innerhalb von 5 Sekunden, wird der Wert abgelehnt: Ungeprüftes wird nie gespeichert. Noch nicht: Optionen je Eigenschaft (`config`), die Typen in Eigenschafts-Blöcken und als Vorgabewert. Das Beispiel-Plugin `hello` bietet eine ISBN mit Prüfziffer.

**Editor-Befehle (`editor_commands`, `serves: [EditorCommands]`):** Befehle im Menü „/“ des Editors (`kind: KIND_SLASH`; `name`, `label` mit Englisch, `params` als JSON-Schema eines Objekts; höchstens 20). Der Editor baut das Formular aus `params` wie den Dialog eines Bausteins. Das Wiki prüft die Antworten gegen das Schema. Danach ruft es `RunCommand` mit dem Aufruf-Token der Person in `context` auf (in Go: `plugin.WithCall(ctx, req.GetContext())`), mit dem markierten Text und dem Element. Einen Befehl ausführen darf nur eine angemeldete Person, auf einer Seite, die sie bearbeiten darf (oder einer neuen); höchstens 30 in der Minute je Person, je 5 Sekunden. Die Antwort ist Markdown (höchstens 64 KB), ein Baustein (`macro`: einer des Plugins mit seinem eigenen Namen oder einer des Kerns, die Parameter geprüft) oder `none`. Der Editor fügt sie ein wie getippten Text. Gespeichert wird erst, wenn die Person die Seite speichert, mit allen Prüfungen des Speicherns. Noch nicht: `KIND_TOOLBAR`, `KIND_PASTE`, `KIND_MENTION`, `icon` und `shortcut`. Das Beispiel-Plugin `hello` hat `/greeting` (Markdown) und `/greeting-block` (sein Baustein).

**Inhaltsrichtlinien (`content_policies`, `serves: [ContentPolicy]`):** Prüfungen, bevor Titel und Text einer Seite oder ein Kommentar gespeichert werden (`name`, `label` mit Englisch, `types` der Elemente, leer für alle; `timeout_ms`; `refuse_on_timeout` als Vorschlag; `needs_person`; höchstens 10). Eine Richtlinie sieht alle Inhalte, die gespeichert werden. Deshalb muss das Manifest die Anbieter-Freigabe `content.inspect` anfordern; nur wenn sie bei der Installation (oder in `plugins.sdk_dev`) bestätigt ist, werden die Richtlinien des Plugins aufgeführt und gefragt. Das Wiki ruft `CheckContent` vor der Transaktion auf, mit `policy`, `kind` (`element` oder `comment`; bei einem Kommentar ist `body_json` `{"text": …}` und `element` die Seite), `type`, `title` und `body_json`. Das gilt für jedes Speichern: Anlegen, Speichern, Veröffentlichen eines Entwurfs, Wiederherstellen einer Fassung und Kommentare, auch über API, Kommandozeile und SDK. Entwürfe werden beim Veröffentlichen geprüft. Das Plugin antwortet `VERDICT_ALLOW`, `VERDICT_WARN` oder `VERDICT_REFUSE` mit bis zu drei `problems` (ihre `message` sieht die Person als Text). Eine Ablehnung speichert nichts. Eine Warnung speichert erst, wenn die Person die Änderung noch einmal sendet und die Warnung annimmt. Eine Ablehnung überstimmt nur die Administration, mit Begründung. Beides steht im Audit-Protokoll. Die Zeit ist `timeout_ms`, höchstens die Experteneinstellung `core.plugins.sdk_policy_seconds` (Vorgabe 3 s). Ein Plugin, das aus ist, zu langsam ist oder ohne Urteil antwortet, gilt als ablehnend, außer die Administration hat für die Richtlinie *erlauben* gewählt (*Administration → Plugins*). Das Plugin sieht die Site und die Sprache, aber nicht, wer schreibt. Nur eine Richtlinie mit `needs_person` bekommt die Person und ein Aufruf-Token, und erst, wenn die Administration es bestätigt hat. **Eigenschaften setzen (`sets_properties`):** Eine Richtlinie nennt die Schlüssel der Eigenschaften, die sie setzen darf (höchstens 20); die Installation zeigt sie. Sie sieht nur die Werte dieser Eigenschaften der Seite (`properties_json`) und antwortet die Werte, die sie setzt, in `set_properties_json`. Je Eigenschaft wählt die Administration unter *Administration → Plugins*, ob der Wert übernommen wird (Vorgabe: nicht setzen), dort gesetzt wird, wo die Eigenschaft für die Seite angelegt ist, oder gesetzt und, wo sie fehlt, in der Kategorie der Seite angelegt wird (als Text mit dem Schlüssel als Namen, im Namen des Plugins, Audit `via: plugin:<id>`; die Administration kann sie danach anpassen). Ein gesetzter Wert ersetzt, was die Person eingetragen hat, ohne ihre Rechte an der Eigenschaft; die Person erfährt es (Eigenschaft, vorher und nachher, Richtlinie und Plugin), und das Audit-Protokoll vermerkt es (`content.policy_properties`). Eine Eigenschaft, die für die Seite nicht angelegt ist, berechnet wird oder deren Wert nicht zum Typ passt, wird übersprungen und vermerkt; das Speichern geht weiter. Kommentare setzen keine Eigenschaften; eine Richtlinie, die ablehnt, setzt keine. Ändern sich nur die Eigenschaften einer Seite (Eigenschaften-Feld, Bericht, Status), werden die Richtlinien, die Eigenschaften setzen dürfen, mit dem gespeicherten Titel und Text gefragt; ihre Werte gelten wie beim Speichern (abgelehnt oder gewarnt wird dabei nichts, weil sich der Inhalt nicht ändert). Ebenfalls noch nicht: `reads_files` (abgelehnt). Das Beispiel-Plugin `hello` lehnt „top secret“ ab und warnt vor einer IBAN.

**Veröffentlichungsoptionen (`publish_options`):** Auswahlen im Dialog *Veröffentlichen mit Optionen* (`name`, `label` mit Englisch, `description`, `config` als JSON-Schema eines Objekts; höchstens 10). Die Option heißt `<plugin>.<name>`. Wer sie ankreuzt, sieht die Felder aus `config`, gebaut wie der Dialog eines Bausteins. Das Wiki prüft den Wert gegen das Schema, wenn die Person veröffentlicht oder plant. In der Transaktion der Veröffentlichung schreibt es das Ereignis `core.element.published` für das Plugin, mit `object` als Element, `actor` als Person und dem Inhalt `{"option": Name, "value": {…}}`. Das Plugin muss dafür nichts abonnieren und bekommt es nur, wenn die Option gewählt wurde. Eine geplante Veröffentlichung behält die Wahl, bis sie veröffentlicht wird. Die Optionen liefert `GET /api/v1/publish-options`. Das Beispiel-Plugin `hello` zählt die Grüße seiner Option `greet-readers`.

**Benachrichtigungskanäle (`notification_channels`, `serves: [NotificationChannel]`):** Die Benachrichtigungen des Wikis werden über einen anderen Dienst zugestellt, zum Beispiel einen Chat (`name`, `label` mit Englisch, `description`; höchstens 5). Jede Person schaltet einen Kanal im Profil ein. Vorgabe ist aus, weil die Texte das Wiki verlassen. Die Schalter je Art der Benachrichtigung gelten wie für E-Mails. Das Wiki merkt eine Benachrichtigung in ihrer Transaktion vor und ruft `Deliver` aus einem Job auf. Das Plugin bekommt die Person (`id`, `username`, `display_name`; keine E-Mail-Adresse), Titel und Text in der Sprache der Person, die Adresse, die Art, eine `delivery_id` und ein Aufruf-Token der Person in `context` (für die Verbindung der Person). Antworten: `RESULT_DELIVERED`, `RESULT_RETRY` (das Wiki wartet 1, 2, 4 … Minuten, höchstens 8 Versuche, danach verwirft es die Zustellung; die Benachrichtigung im Wiki bleibt) oder `RESULT_NOT_REACHABLE` (das Wiki schaltet den Kanal für die Person aus, mit Ihrer `message` als Grund, und sagt es ihr im Wiki). 10 Sekunden je Zustellung. Das Beispiel-Plugin `hello` hat den Kanal `log`.

**Feldtypen für Formulare (`form_field_types`, `serves: [FormFields]`):** Feldtypen mit der ID `<plugin>.<name>` (`name`, `label` mit Englisch; höchstens 20; noch keine Optionen je Feld). Der Formular-Editor bietet sie an; im Formular sind sie eine Zeile Text. Beim Absenden ruft das Wiki für jeden nicht leeren Wert `ValidateField` auf, ohne die Person, mit der Sprache des Formulars in `context` (5 Sekunden). `problems` lehnen den Wert als Problem des Feldes ab, ihre Meldungen stehen dort; `value_json` ist der gespeicherte Wert. Ist das Plugin aus oder antwortet nicht, wird das Absenden als Ganzes abgelehnt (`503`): Ungeprüftes wird nie gespeichert. Ein Formular darf nur Typen nutzbarer Plugins verwenden, höchstens 20 solche Felder. Das Beispiel-Plugin `hello` bietet eine ISBN.

**Schritte und Bedingungen für Workflows (`workflow_steps`, `serves: [WorkflowSteps]`; `workflow_conditions`, `serves: [WorkflowConditions]`):** Bausteine für Workflows (`name`, `label` mit Englisch, `config` als JSON-Schema eines Objekts, `output` zur Dokumentation; je höchstens 20). Im Workflow-Editor sind sie der Schritttyp *Schritt einer Erweiterung*; seine Einstellungen kommen aus `config`. Der Worker führt sie mit den Rechten des Schritts aus (Definierende oder Startende Person, ein Aufruf-Token in `context`), mit den Daten des Vorgangs. Ein Schritt bekommt außerdem einen `idempotency_key`, der für jeden Versuch desselben Eintritts in den Schritt gleich bleibt, und `attempt`. Die Einstellungen werden zuerst nach dem Schema typisiert und geprüft; passen sie nicht, schlägt der Schritt fehl. `RunStep` antwortet `RESULT_DONE` (sein `output_json`, ein JSON-Objekt mit höchstens 64 KB, kommt als `<schritt>.<schlüssel>` in die Daten des Vorgangs), `RESULT_FAILED` (der Schritt nimmt seinen Weg für Fehler, wenn er einen hat) oder `RESULT_RETRY` (später erneut versucht, wie bei einem Fehler oder ohne Antwort binnen 10 Sekunden; nach den Versuchen wartet der Vorgang auf eine Entscheidung der Verwaltenden). `RESULT_WAITING` gibt es noch nicht; es gilt als fehlgeschlagen. `Evaluate` antwortet wahr oder falsch; eine Bedingung braucht beide Wege. Ein Workflow darf nur Bausteine nutzbarer Plugins verwenden. Das Beispiel-Plugin `hello` hat den Schritt `stamp` und die Bedingung `isbn_valid`.

Die Richtlinien prüfen außerdem die Antworten auf Formulare, bevor sie gespeichert werden (`kind` `form_answers`, `type` `content.forms`, die Antworten als Zeilen „Bezeichnung: Wert“), und die Notizen von Anmeldungen zu Terminen (`kind` `event_registration`, `type` `content.events`), auch bei Gästen; Warnungen und Ablehnungen werden im selben Dialog beantwortet.

**Inhaltsarten (`content_kinds`):** Inhalte, die Personen schreiben und das Plugin selbst speichert (`name`, `label` mit Englisch; höchstens 20), zum Beispiel eigene Kommentare oder Antworten. Bevor es solche Inhalte speichert, ruft das Plugin `Content.CheckPolicies` mit dem Aufruf-Token der Person auf: die Art, den Titel, den Text (höchstens 1 MB), sein Objekt und die Entscheidung, die die Person geschickt hat (`accept_warnings` oder `override_reason` einer Administratorin oder eines Administrators). Das Wiki fragt die Inhaltsrichtlinien wie bei einer Seite (`kind` `plugin_content`, `type` `<plugin-id>.<name>`; eine Richtlinie mit `types` prüft sie nur, wenn sie sie nennt) und antwortet mit `RESULT_ALLOW` (speichern), `RESULT_WARN` oder `RESULT_REFUSE` samt den Befunden zum Anzeigen; angenommene Warnungen und Überstimmungen kommen ins Audit-Protokoll. Das Wiki sieht nicht in die Datenbank des Plugins: Die Administration zeigt je Plugin, welche eigenen Inhalte geprüft werden, oder dass keine angemeldet sind. Das Beispiel-Plugin `hello` lässt seine Notiz prüfen.

**Upload-Scanner (`upload_scanner: true`, `serves: [UploadScanner]`):** eine Prüfung jeder Datei, bevor das Wiki sie speichert, zum Beispiel ein Virenscanner oder Regeln der Organisation. Dafür ist die Anbieter-Freigabe `files.inspect` nötig, die die Administration bei der Installation bestätigt; ohne sie sieht das Plugin keine Datei. Das Wiki schickt jede Datei als Strom an `Scan`: zuerst `head` (Verweis, Name, Typ, Größe, wer hochlädt), dann den Inhalt in Teilen zu 64 KB. Gespeichert wird eine Datei nur, wenn jeder Scanner `VERDICT_CLEAN` antwortet. `VERDICT_INFECTED` und `VERDICT_POLICY` lehnen sie ab (`422`, Code `file_refused`, mit dem `finding`) und kommen ins Audit-Protokoll (`files.scan_refused`). `VERDICT_UNKNOWN` lehnt sie ebenfalls ab, außer die Administration erlaubt solche Dateien für das Plugin. Ist das Plugin aus, scheitert es oder braucht es länger als `core.plugins.sdk_scan_seconds` (Vorgabe 30), werden Uploads abgelehnt (`503`), außer die Administration erlaubt sie; so gespeicherte Dateien werden vermerkt (`files.scan_skipped`). Das Beispiel-Plugin `hello` sucht nach Testmarken statt nach Signaturen.

**Vorschauen (`thumbnails`, `serves: [Thumbnails]`):** Vorschaubilder und Suchtext von Dateitypen, die das Wiki nicht selbst darstellt (Zeichnungen, Modelle, Archive). Jeder Eintrag nennt in `patterns` bis zu 20 Dateitypen (`typ/untertyp` oder `typ/*`); `*/*`, `image/*` und `application/pdf` werden abgelehnt, die stellt das Wiki selbst dar. Dafür ist die Anbieter-Freigabe `files.inspect` nötig, die die Administration bei der Installation bestätigt; ohne sie sieht das Plugin keine Datei. Wird eine Datei eines solchen Typs gespeichert, merkt das Wiki sie in derselben Transaktion vor. Der Job `files.previews` schickt sie wie bei einem Upload-Scanner an `Thumbnail` (Dateien bis `core.plugins.sdk_preview_mb`, je höchstens `core.plugins.sdk_preview_seconds`) und versucht es bei einem Fehler später noch einmal, höchstens 5-mal. Die Antwort: `picture` als PNG oder WebP, wie in `content_type` angegeben, höchstens 2 MB und innerhalb der Pixelgrenze; das Wiki liest es, verkleinert es auf höchstens 1024 Pixel und erzeugt es neu als PNG. `text` ist reiner Text für die Suche, gekürzt auf 1 MB. Das Bild erscheint auf der Seite der Datei mit den Rechten der Datei, in vertraulichen Inhalten mit dem Namen der ansehenden Person. Das Beispiel-Plugin `hello` macht Vorschauen von gzip-Dateien.

**Audit-Ziel (`audit_sink: true`, `serves: [AuditSink]`):** eine Kopie des Audit-Protokolls für ein anderes System, zum Beispiel ein SIEM oder ein Archiv. Dafür ist die Anbieter-Freigabe `audit.export` nötig, die die Administration bei der Installation bestätigt; ohne sie bekommt das Plugin nichts. Das Plugin erhält dann jeden Eintrag jeder Site, aus allen Bereichen, auch die, die die Weiterleitung der Administration auslässt. Der Job `audit.plugins` schickt die neuen Einträge alle 15 Sekunden, höchstens 500 je Paket, in der Reihenfolge, in der sie endgültig wurden (ein Eintrag geht hinaus, sobald jede ältere Transaktion beendet ist, so wird keiner übersprungen; die Nummern steigen nicht immer) (`AuditBatch` mit `site`; jeder Eintrag mit Nummer, Zeit, wer als Person oder System, Aktion, Objekt, Adresse und `detail_json` mit vorher, nachher, Browser und Kanal). Das Plugin antwortet mit der Nummer des letzten Eintrags des Pakets, den es samt allen davor dauerhaft gespeichert hat (`stored_up_to`); den Rest schickt das Wiki noch einmal und zeigt bis dahin einen Fehler (*Administration → Audit-Protokoll → Einstellungen*). Ein Plugin beginnt mit den Einträgen nach seiner ersten Abfrage. `chain_hash` bleibt leer: Das Audit-Protokoll hat noch keine Hash-Kette. Das Beispiel-Plugin `hello` zählt die Einträge.

**Vorlagen (`templates`, `serves: [Templates]`):** Vorlagen, die eine Person für eine Kategorie verwendet (`name`, `label` mit Englisch, `description`; höchstens 20). Die Fragen kommen aus `Questions` (ein JSON-Schema eines Objekts, höchstens 64 KB), gefragt mit einem Aufruf-Token der Person; das Wiki zeigt sie als Formular und prüft die Antworten dagegen. `Instantiate` bekommt die Antworten und antwortet mit neuen Kategorien (`title`, `parent_index`: eine frühere Kategorie oder -1 für die gewählte) und Elementen (`type`, `title`, `body_json`, `properties_json`, `tags`, `category_index`); Kategorien sind die Eltern von Elementen. Höchstens 20 Kategorien und 100 Elemente. Das Wiki prüft jeden Teil mit den Rechten der Person, als legte sie ihn selbst an (Elementtypen, Bausteine von Plugins, die eingeschaltet sein und zu ihrem Formular passen müssen, Eigenschaften, Inhaltsrichtlinien), und legt alles in einer Transaktion an oder nichts; Benachrichtigungen gehen erst danach hinaus. Ein Titel wird in der Sprache der Person genommen, sonst Englisch. Das Audit-Protokoll vermerkt die Vorlage (`content.tree`). Das Beispiel-Plugin `hello` hat die Vorlage `project`.

**Quellenarten (`source_kinds`, `serves: [SourceResolvers]`):** Quellen für Listen aus einem anderen System, zum Beispiel die Tickets eines Projekts (je eine `kind` mit `name` wie bei einem Baustein, nicht der Name eines Bausteins des Plugins, `label` mit Englisch, `description`, `config` als JSON-Schema eines Objekts; höchstens 20). `cache_suggest_seconds` schlägt vor, wie lange eine Liste für die lesende Person aufbewahrt werden darf (höchstens 30 Tage; die Administration entscheidet); `shared_connection_ok` lässt die Art mit der Verbindung für das Wiki laufen: Das Plugin braucht dafür eine Verbindung der Instanz (`per_person: false`), und der Baustein fragt dann, wer welche Verbindung nutzt (die Einstellung `connection`, `own` oder `wiki`, die die eigene Konfiguration der Art nicht verwenden darf). Über die Verbindung für das Wiki sehen alle Lesenden die Liste, auch Gäste; das Wiki fragt das Plugin ohne Person und ohne Aufruf-Token, es erfährt also nichts über die lesende Person und erreicht seine Verbindung der Instanz wie in seinen Jobs. Elemente des Wikis in der Antwort werden weiter nach den Rechten der lesenden Person gefiltert. Nur wer `core.plugins.connections.shared.use` hat, darf einen solchen Baustein auf eine Seite setzen, auch durch Wiederherstellen einer Version oder Kopieren einer Seite; um einen vorhandenen herum zu bearbeiten bleibt möglich. Gäste bekommen das Sitzungs-Cookie `ewiki_guest` nur für eine solche Liste und zählen gegen `core.plugins.sdk_source_guest_day` und `core.plugins.sdk_source_guests_day`. Das Beispiel-Plugin `hello` antwortet dann „Asked for the wiki.“. Jede Art ist ein eigener Baustein, `<plugin>.<name>` in der Gruppe *Listen*; der Dialog des Editors entsteht aus `config`. Die Seite enthält nur einen Platzhalter. Öffnet eine angemeldete Person die Seite, fragt ihr Browser nur diesen Baustein ab (`GET /api/v1/elements/{id}/macro/{index}`). Erst dann ruft das Wiki `Resolve` mit einem Aufruf-Token dieser Person auf: Die Verbindung des Plugins handelt nur für diese Person. Die Anfrage enthält die Art, die gegen `config` geprüften Einstellungen (`source_json`) und die erste Seite (`size` 50). Das Wiki wartet `core.plugins.sdk_source_seconds` (Vorgabe 3 Sekunden). Es lehnt eine Antwort mit mehr als 200 Einträgen ab und zeigt höchstens 50, mit einem Hinweis, wenn es mehr gibt. Ein Eintrag ist ein Element des Wikis (`ref` mit `kind` `element`) oder ein Objekt des anderen Systems (`title`, `url`, `excerpt`, `properties_json`). Ein Element zeigt das Wiki nur Personen, die es sehen dürfen, mit seinem eigenen Titel und seiner Zusammenfassung. Andere Objekte erscheinen nur als Text: die Adresse nur mit http oder https, von den Eigenschaften (ein Objekt mit höchstens 16 KB) die ersten 10 Texte, Zahlen und Ja/Nein-Werte nach Namen. Eine späte oder fehlgeschlagene Antwort zeigt den Hinweis, dass die Quelle nicht erreichbar ist. Gäste sehen einen Hinweis, das Plugin wird nicht gefragt; eine Person fragt höchstens 60 Listen in der Minute ab. Bewahrt die Administration die Listen des Plugins auf, behält das Wiki Ihre Antwort für die eine Person, die gefragt hat, und zeigt sie mit ihrem Stand wieder (`GET …/macro/{index}?fresh=1` liest sie neu). Das Beispiel-Plugin `hello` hat die Quelle *Begrüßte Seiten*.

**Ansichten (`ui`, `serves: [Views]`), Weg 1:** Das Plugin beschreibt eine Ansicht als Baum aus Bausteinen im Format `ewiki.ui.v1`, und das Wiki zeichnet sie mit seinen eigenen Komponenten. So ist sie barrierefrei, übersetzt und im Design des Wikis, ohne dass das Plugin etwas dafür tun muss. Jeder Eintrag unter `ui` hat eine `id`, eine `slot` (bisher `settings`, `admin.page` oder `global.page`), einen `title` mindestens auf Englisch, `way: WAY_BLOCKS` und wahlweise eine eigene `permission` des Plugins. Wer sie öffnen darf: Seiten der Verwaltung und die Einstellungsseite, wer Plugins verwaltet; die eigenen Seiten des Plugins jede angemeldete Person; in beiden Fällen nur mit dem Recht der Ansicht, wenn eines genannt ist. Das Wiki fragt `Views.DescribeView` mit einem Aufruf-Token der Person (höchstens `core.plugins.sdk_view_seconds`) und prüft den Baum, bevor ein Browser ihn sieht (`internal/uitree`): nur die Arten `stack`, `columns`, `section`, `heading`, `text`, `notice`, `link`, `list`, `table`, `button`, `form`, `tabs` und `progress`, jede mit ihren eigenen Feldern; Texte als reiner Text in einer oder mehreren Sprachen; Links nur `https`, `http` oder ein Pfad des Wikis; höchstens `core.plugins.sdk_view_nodes` Bausteine und `core.plugins.sdk_view_kb`. Ein Knopf oder Formular nennt eine Aktion des Plugins ohne Pfad-Parameter; der Browser ruft sie über `/api/v1/x/<plugin>/<pfad>` mit den Werten als Inhalt auf und fragt danach die Ansicht neu ab. Unbekanntes wird abgelehnt, nie weggelassen. Die Routen: `GET /api/v1/plugins/views` und `GET /api/v1/plugins/views/{id}/{view}`; eine Ansicht öffnet sich unter `/app/p/<plugin>/<ansicht>`, aufgelistet im Dashboard (eigene Seiten) und auf der Plugin-Seite der Verwaltung. Das Beispiel-Plugin `hello` hat die Ansichten `greetings` und `status`. Weg 3 und die übrigen Stellen folgen (Plan im Projekt).

**Ansichten, Weg 2 (`way: WAY_REMOTE`):** Das Plugin bringt ein Skript mit (`asset: ui/<name>.js`, im Paket unter `ui/`), das die Bäume selbst im Browser der lesenden Person baut. Das passt für Ansichten, die sich ändern, ohne jedes Mal den Server zu fragen (ein Zähler, eine Tafel, ein Filter). Das Skript läuft in einem Web Worker in einem versteckten, abgeschotteten Rahmen: kein DOM, keine Cookies, kein Netzwerk (`fetch` scheitert), keine anderen Skripte. Es nutzt das globale `ewiki`: `ewiki.render(tree)` zeichnet einen Baum im selben Format wie bei Weg 1; `ewiki.call(action, body)` ruft eine Aktion des eigenen Plugins über das Wiki auf, mit den Rechten der Person, und liefert ein Promise der Antwort; `ewiki.on(handler)` bekommt die Ereignisse `start` (einmal, mit `context`: der Sprache `lang` und den Parametern `params` der Ansicht), `click` und `submit` (mit `values`). Ein Knopf oder ein Formular nennt eine Aktion des Plugins (das Wiki ruft sie zuerst auf und schickt dann das Ereignis mit ihrer ID als `name`) oder `ewiki.event:<name>` (nur das Ereignis für das Skript; `name` in Kleinbuchstaben, bis zu 40 Zeichen). Jeden Baum prüft der Server (`POST /api/v1/plugins/views/{id}/{view}/check`), bevor er gezeichnet wird, mit denselben Regeln und Grenzen wie bei Weg 1. Der Rahmen öffnet sich unter `GET /api/v1/plugins/frames/{token}` mit einem Token, das die Person enthält und sich einmal innerhalb von 60 Sekunden öffnen lässt. Grenzen: `core.plugins.sdk_remote_kb` (Größe des Skripts, 512 KB) und `core.plugins.sdk_remote_start_seconds` (so lange wartet die Seite auf den ersten Baum, 2 Sekunden). Das Beispiel-Plugin `hello` hat die Ansicht `counter` (`sdk/examples/hello/ui/counter.js`).

**Auslöser für Workflows (`workflow_triggers`, `serves: [WorkflowTriggers]`):** Auslöser aus anderen Systemen (`trigger` mit `name`, `label` mit Englisch und `config` als JSON-Schema eines Objekts; `poll_seconds` von 60 bis 86400; höchstens 20). Im Workflow-Editor sind sie der Auslöser *Auslöser einer Erweiterung*. Der Worker der Workflows fragt `Poll` in diesem Abstand, auf einem Knoten, ohne Person, mit den typisierten und geprüften Einstellungen und dem `cursor`, den das Plugin zuletzt geantwortet hat (am Anfang leer, ebenso wenn sich der Auslöser oder seine Einstellungen ändern). Die Antwort hat höchstens 100 Treffer, jeder mit einer `id` (1 bis 200 Zeichen, keine Steuerzeichen) und `data_json` (ein JSON-Objekt mit höchstens 64 KB), und einen `cursor` mit höchstens 4 KB; eine Antwort, die eine Regel verletzt, wird ganz abgelehnt. Jeder neue Treffer startet einen Vorgang mit den Rechten der Person, die den Workflow gespeichert hat, seine Daten als `trigger.data.*`; eine Treffer-ID startet nur einmal einen Vorgang, auch wenn eine spätere Abfrage sie wiederholt. Der Cursor rückt nur weiter, wenn jeder Treffer der Antwort einen Vorgang gestartet hat (oder schon hatte); sonst, zum Beispiel über der Grenze der Starts je Stunde, fragt die nächste Abfrage wieder ab dem alten Cursor. Jeder Treffer startet einen Vorgang. Deshalb muss das Manifest die Freigabe `workflow.run` anfordern; nur wenn sie bei der Installation (oder in `plugins.sdk_dev`) bestätigt ist, werden die Auslöser des Plugins angeboten und gefragt. Ein Auslöser ohne `poll_seconds` (das Plugin startet Vorgänge selbst) wird abgelehnt: Das Plugin-Konto hat noch keine Rechte, Vorgänge zu starten. Das Beispiel-Plugin `hello` hat den Auslöser `greetings`: Jeder Gruß, der beim Veröffentlichen einer Seite gewählt wird, ist ein Treffer.

## Ereignisse des Wikis

Ein Plugin abonniert im Manifest Ereignisse des Kerns (`events`), etwa `core.element.*`. Es bekommt sie über einen dauerhaften Strom des Wirts und bestätigt jedes einzeln. Ein Ereignis entsteht in derselben Transaktion wie die Änderung und bleibt, bis das Plugin es bestätigt: Es geht nicht verloren, auch nicht bei Absturz oder Neustart.

- **Arten:** `core.element.created`, `.updated`, `.deleted`, `.moved`, `.restored` und dieselben für Kategorien (`core.category.created` …); für Personen `core.person.created`, `.disabled`, `.enabled`, `.deleted` (Objektart `person`, die ID des Kontos; bei gemeinsamen Konten einmal, von der Hauptwebsite; Konten von Plugins nie); auch als `core.element.*`, `core.category.*` und `core.person.*`. Filter (`filter_json`) gibt es noch nicht; ein Manifest mit Filter oder einer anderen Art lehnt der Wirt ab.
- **Recht:** Ereignisse zu Inhalten brauchen das bestätigte Recht `content.read`, Ereignisse zu Personen `users.read`.
- **Inhalt:** Art, Website, Objekt (Art und ID), handelnde Person (ID), Zeitpunkt. Keine Titel, keine Texte: Was das Plugin wissen will, fragt es mit seinen eigenen Rechten nach.
- **Reihenfolge:** Ereignisse desselben Objekts kommen erst nach der Bestätigung des vorigen.
- **Empfangen:** `host.Subscribe(ctx, credit, handler)` öffnet den Strom und öffnet ihn nach einem Abbruch neu. `credit` ist, wie viele Ereignisse der Wirt vorausschicken darf (höchstens `core.plugins.event_credit`). Gibt der Handler `nil` zurück, ist das Ereignis bestätigt. Ein Fehler bittet um eine spätere Zustellung, nach der Wartezeit von `plugin.RetryAfter` oder nach 30 Sekunden.
- **Genau einmal:** `plugin.ExactlyOnce(db, handler)` schreibt in einer Transaktion der eigenen Datenbank zuerst die ID des Ereignisses in die Tabelle `ewiki_inbox` und ruft dann den Handler. Kommt ein Ereignis erneut (die Bestätigung ging verloren), überspringt es das Ereignis und bestätigt nur. Das SDK legt die Tabelle selbst an.

```go
go host.Subscribe(ctx, 10, plugin.ExactlyOnce(db, func(ctx context.Context, tx *sql.Tx, ev *pluginv1.Event) error {
	_, err := tx.ExecContext(ctx, `UPDATE page_changes SET changes = changes + 1 WHERE element_id = $1`, ev.GetObject().GetId())
	return err
}))
```

- **Frist und Fehlschlag:** Bestätigt das Plugin ein Ereignis nicht in `core.plugins.event_ack_seconds` (Vorgabe 60), kommt es erneut. Nach `core.plugins.event_max_attempts` Zustellungen (Vorgabe 10) gilt es als fehlgeschlagen. Es geht nicht verloren: Ein Administrator stellt es erneut zu oder verwirft es.
- **Zu alt:** Ereignisse, die ein Plugin `core.plugins.event_retention_days` lang (Vorgabe 14) nicht abholt, entfernt das Wiki. `Subscribe` gibt dann `*plugin.ResyncError` mit den betroffenen Arten zurück. Das Plugin gleicht sich vollständig über die API neu ab, ruft `host.ResyncDone()` und abonniert erneut. Bis dahin endet jedes Abonnement mit demselben Fehler; ein Absturz während des Abgleichs verliert also nichts.
- [`sdk/examples/notes`](../../../sdk/examples/notes) zählt so, wie oft sich jede Seite ändert (`GET changes/{element}`). Mit `PUT changes/paused` hält es das Zählen an; die Ereignisse kommen dann später erneut oder schlagen fehl.

## Ereignisse des Plugins

Ein Plugin mit eigener Datenbank löst eigene Ereignisse aus: Andere Plugins abonnieren sie, Administratoren wählen sie für Webhooks, und deren Zuhörer (Workflow-Auslöser) bekommen sie auch.

- **Angeben:** im Manifest unter `emits`, jedes mit seinem Namen `<plugin-id>.<name>` (Kleinbuchstaben, Ziffern, `_`, `-`, Punkte), einer Beschriftung auf Englisch (weitere Sprachen nach Wunsch) und dem Schema seiner Nutzdaten (`output`, ein JSON-Schema). Höchstens 50. Das Schema ist Pflicht: Die Administration sieht vor der Installation, was ein Ereignis weitergibt, und das Wiki gibt nichts anderes weiter.
- **Auslösen:** `ewiki_outbox.event(…)` in der Transaktion des Plugins (siehe *Outbox*), so zählt das Ereignis genau dann, wenn die Änderung zählt.
- **Prüfen:** Bei der Übernahme prüft das Wiki das Ereignis gegen das Manifest, wie es jetzt ist: angegeben, Nutzdaten passend zum Schema, Objekt erlaubt. Sonst schlägt der Eintrag fehl und bleibt in der Outbox sichtbar.
- **Empfangen in einem anderen Plugin:** in dessen Manifest unter `events`, mit dem genauen Namen (`- type: example.notes.note.added`); kein `*`, nie die eigenen Ereignisse. Das Ereignis bringt die Nutzdaten (`ev.GetPayloadJson()`) und das Objekt mit; alles andere geht wie bei den Ereignissen des Wikis.
- **Webhooks:** Die Ereignisse nutzbarer Plugins stehen mit ihrer Beschriftung zur Wahl. Ein Webhook bekommt sie nur, wenn er sie gewählt hat, nie mit „alle Ereignisse“, denn was ein solches Ereignis weitergibt, bestimmt das Plugin.
- Das Beispiel-Plugin `notes` löst `example.notes.note.added` aus (die Kennung der Notiz und für wie viele Personen sie ist, nie ihren Text); `hello` empfängt es und zeigt die Zahl in `GET greeting`.

## Personenbezogene Daten

Ein Plugin, das personenbezogene Daten in seiner eigenen Datenbank (oder anderswo) speichert, gibt jede Art in `personal_data` an und bietet `Privacy` an (`serves: [Privacy]`); eines ohne das andere wird abgelehnt. Jede Art hat einen Schlüssel (`name`) sowie `label`, `what`, `purpose` und `retention` auf Englisch (weitere Sprachen nach Wunsch), `basis` (die Rechtsgrundlage) und `recipients`, wenn die Daten das Wiki verlassen. Das Wiki nennt die Arten im Verzeichnis der Verarbeitungstätigkeiten und in der Übersicht jeder Person (ohne Zahl der Einträge: Das Plugin speichert sie). Für eine Kopie der Daten einer Person ruft das Wiki `ExportPersonalData` mit der Person auf und schreibt die Dateien, die das Plugin streamt, nach `plugins/<plugin-id>/` in die ZIP-Datei: einfache Dateinamen, höchstens 100 Dateien, innerhalb der Größengrenze der Kopie und `core.privacy.export_plugin_seconds`. Ein Plugin, das scheitert oder zu lange braucht, wird in der Kopie als nicht beantwortet genannt. Liefern Sie nur, was diese Person betrifft. Nach dem geführten Löschen einer Person ruft das Wiki `ErasePersonalData` (Modus Löschen) mit dem Konto, dem Benutzernamen und den E-Mail-Adressen auf und versucht es erneut, bis es gelingt; der Aufruf muss wiederholbar sein. Löschen Sie, was diese Person betrifft, und melden Sie die Zahl der Einträge. Das Beispiel-Plugin zeigt beides mit seiner Notiz.

**Daten zu einer Person, die das Wiki speichert (`person_data`):** Ein Plugin ohne eigene Datenbank, oder für Kleines wie die Einstellungen einer Person, lässt das Wiki sie speichern. Jeder Schlüssel unter `person_data` hat ein JSON-Schema eines Objekts (`schema`) und wird unter `personal_data` als personenbezogene Daten gleichen Namens beschrieben (was, Zweck, Grundlage). `PutPersonData` schreibt den Wert eines Schlüssels für die Person des Aufrufs: ein JSON-Objekt, gegen das Schema geprüft, höchstens 32 KB. `base_version` 0 legt ihn an, sonst muss es die gelesene Version sein (ein Konflikt antwortet *aborted*). `GetPersonData` liest ihn (*not found*, solange es keinen gibt). Das Plugin erreicht nur die Daten der Person des Aufrufs, auf der Site des Aufrufs. Die Daten einer anderen Person erreicht es nie. Für Gäste und Aufrufe ohne Person gibt es nichts, für den Demo-Besucher kein Schreiben. Weil das Wiki die Werte speichert, zählt es sie in der Übersicht der Person, legt sie in die Kopie (`core.plugin_data.json`) und löscht sie mit der Person; das Plugin tut dafür nichts. Sie bleiben, wenn das Plugin entfernt wird, wie seine anderen Daten. Höchstens 20 Schlüssel. Das Beispiel-Plugin speichert den Namen, mit dem eine Person gegrüßt werden will (`PUT greeting/name`).

## Verbindungen zu anderen Diensten

Ein Plugin, das für eine Person oder für das ganze Wiki mit einem anderen Dienst arbeitet (Kalender, Chat-Dienst, CRM), gibt die Verbindung unter `connections` an. Seine Zugangsdaten hält es nie: Das Wiki meldet sich beim Dienst an, speichert den Zugang versiegelt und fügt ihn in seinem Proxy den Anfragen des Plugins hinzu.

- **Manifest:** `name` (wie Schlüssel personenbezogener Daten), `label` auf Englisch, `kind` (`KIND_OAUTH2` oder `KIND_API_KEY`), `per_person` (jede Person verbindet ihr eigenes Konto; sonst verbindet die Administration das Konto des Wikis), `hosts` (wohin der Zugang gehen darf; jeder auch ein `net:`-Ziel des Manifests), `apply_as` (`bearer` oder eine Kopfzeile für einen Schlüssel; nicht `Host`, `Cookie`, `Proxy-…` oder `Ewiki-…`). OAuth 2.0 braucht dazu `authorize_url`, `token_url`, `revoke_url` (RFC 7009, wahlweise) und `scopes`. Die Adressen sind https auf den Hosts der Verbindung. http gilt nur zum eigenen Rechner und nur, wenn die Administration interne Adressen erlaubt hat. Eine Verbindung je Person wird als personenbezogene Daten gleichen Namens beschrieben. Höchstens 10.
- **Den OAuth-2.0-Client** (seine ID und sein Secret beim Dienst) gibt die Administration beim Plugin ein, nie im Manifest. Der Dienst braucht die Rücksprungadresse `<wiki>/api/v1/plugins/connections/callback`.
- **Verbinden:** `Connections.StartConnect` (im Aufruf der Person) liefert die Seite des Wikis. Dort sieht die Person Plugin, Dienst, Hosts und Rechte und stimmt zu. Dann meldet das Wiki die Person beim Dienst an (Code mit PKCE S256, der Zustand einmalig und nur für diese Person), und die Person kehrt zu `return_path` zurück (ein Pfad dieser Site). Einen Schlüssel gibt die Person im Profil ein (für die Verbindung des Wikis die Administration); er wird nie wieder angezeigt. `GetConnection` liefert den Stand (verbunden, abgelaufen, nicht verbunden), das Konto und die Rechte, nie den Zugang.
- **Nutzen:** `Host.ConnectionClient(ctx, name, instance, timeout)` schickt eine Anfrage an einen Host der Verbindung. Die Anfrage geht in absoluter Form an den Proxy des Wikis. Das Wiki spricht selbst TLS mit dem Dienst (System-Zertifikate und die Vertrauensliste *Dienste, mit denen sich Plugins verbinden*), fügt den Zugang hinzu (und ersetzt, was das Plugin geschickt hat), entfernt seine eigenen Kopfzeilen und folgt keinen Weiterleitungen. Die Verbindung einer Person wirkt nur während eines Aufrufs dieser Person (den Kontext des Aufrufs mitgeben); ein Job oder ein Ereignis nutzt nur Verbindungen des Wikis. Ein Zugang kurz vor dem Ablauf wird vorher erneuert. Lehnt der Dienst ab, ist die Verbindung abgelaufen. Eine Antwort 401 mit `Ewiki-Connection-Status` (`not_connected`, `expired`) sagt, dass die Verbindung erst hergestellt werden muss.
- **Entfernen:** `Disconnect` (die eigene Verbindung einer Person), das Profil oder die Administration. Das Wiki vergisst den Zugang in derselben Transaktion und bittet den Dienst, ihn zu beenden (Job `plugin.connections.revoke`, mit Wiederholungen). Das gilt auch, wenn das Konto gelöscht wird.

Das Beispiel-Plugin verbindet sich mit einem Anmeldedienst auf demselben Rechner (Keycloak in den Tests): `GET account` liest das Konto der Person dort, mit ihrer Verbindung.

## Zeitgesteuerte Aufgaben

Zeitgesteuerte Aufgaben stehen im Manifest unter `jobs`; der Wirt startet jede mit `RunJob` (in Go: die Methode `RunJob` des Servers des Plugins).

- **`name`, `interval_seconds`, `timeout_seconds`:** ein Name aus Kleinbuchstaben, Ziffern, `-` und `_`, höchstens 20 Aufgaben. Das Wiki führt eine Aufgabe höchstens so oft aus, wie der Grenzwert `core.plugins.job_min_seconds` erlaubt, und beendet einen Lauf nach `timeout_seconds`, spätestens nach `core.plugins.sdk_job_seconds` (Experteneinstellungen).
- **Ein Lauf zur Zeit:** Ein Lauf wird vor dem Start in der Datenbank vermerkt. So führt im Cluster nur ein Knoten eine Aufgabe aus, und nie zweimal gleichzeitig. Ein Lauf, der nicht endete, weil sein Knoten anhielt, gilt als abgebrochen, sobald seine Zeitgrenze lange vorbei ist; die Aufgabe läuft beim nächsten Mal wieder.
- **`per_site`:** Die Aufgabe läuft einmal für jede Site (`RunJobRequest.site`), sonst einmal für die Site `main`.
- **Wer:** Nach Zeitplan läuft eine Aufgabe mit dem eigenen Konto des Plugins (`triggered_by` der Art `KIND_PLUGIN`); ein Lauf von Hand nennt die Person.
- **`manual`:** Administratoren der Instanz können die Aufgabe unter *Administration → Plugins* von Hand starten, auch als Probelauf (`dry_run`), mit `POST /api/v1/admin/plugins/sdk/{id}/jobs/{job}/run` oder `ewiki plugin sdk run-job PLUGIN JOB [--dry-run]`. Ein Lauf von Hand verschiebt den Zeitplan nicht. Eine Aufgabe ohne `manual` läuft nur nach Zeitplan.
- **Verlauf:** Die `summary` der Antwort (höchstens 2.000 Zeichen) und ein Fehler bleiben für die letzten 50 Läufe jeder Aufgabe und Site erhalten; die Administration zeigt sie, ebenso `GET /api/v1/admin/plugins/sdk/{id}/jobs` und `ewiki plugin sdk jobs PLUGIN`. Im Wartungsmodus läuft nichts, außer Aufgaben sind dort erlaubt.

## Ressourcen

Ein Plugin kann in seinem Manifest engere Grenzen verlangen als die des Wikis (`resources`):

- **`memory_mb`:** der Speicher des Prozesses (die Grenze seines Datensegments). Mehr als die Experteneinstellung `core.plugins.sdk_memory_mb` erlaubt, lehnt das Plugin ab und nennt die Einstellung: Es bekäme nicht, was es nach eigener Angabe braucht.
- **`call_timeout_ms`:** die Zeit eines Aufrufs des Wirts beim Plugin, höchstens die 30 Sekunden des Wirts; mehr lehnt das Plugin ab.
- **`max_concurrent_calls`:** gleichzeitige Aufrufe des Wirts; es gilt der kleinere Wert davon und den 32 des Wirts.
- **`max_request_kb`:** der größte Inhalt einer Anfrage, den das Wiki weitergibt; es gilt der kleinere Wert davon und `core.plugins.sdk_body_kb`. Eine größere Anfrage bekommt vom Wiki `413` und erreicht das Plugin nie.
- `cpu_percent`, `files_quota_mb` und `kv_quota_kb` werden noch nicht durchgesetzt; ein Manifest, das sie setzt, wird abgelehnt, statt ihm etwas zu versprechen.
- Das Beispiel-Plugin `hello` verlangt 512 MB und Anfragen bis 4 KB.

## Die Abschottung

Das Plugin darf nur in seinem eigenen Verzeichnis lesen und schreiben (Arbeitsverzeichnis, `HOME` und `TMPDIR`: `sdk-plugins/<plugin-id>` unter `storage.path`). Es darf Programme in den Programmverzeichnissen des Systems lesen und ausführen, die Zertifikate und Zeitzonen-Daten in `/etc` lesen und `/dev/null` sowie die Zufallsgeräte nutzen. Ein seccomp-Filter ergänzt auf jedem Kernel: nur Unix-Sockets (kein TCP, kein UDP, keine Raw-Sockets, kein Netlink; ein abgelehnter Socket scheitert mit EAFNOSUPPORT), Signale nur an das Plugin selbst und weder ptrace noch `process_vm_readv`/`writev` noch io_uring. Ab Linux 6.12 sperrt Landlock zusätzlich TCP, Signale und abstrakte Unix-Sockets außerhalb der Abschottung. Den Filter gibt es für amd64 und arm64; auf anderen Prozessorarchitekturen startet kein Plugin. Ab Landlock-ABI 9 kann sich das Plugin nur mit Unix-Sockets in seinem eigenen Verzeichnis verbinden. Grenzen, die es nicht erhöhen kann: Speicher (Datensegment), Größe einer Datei, offene Dateien (Experteneinstellungen, Vorgabe 1 GiB, 1 GiB und 1024) und keine Speicherabbilder. Der Wirt setzt `GOMEMLIMIT` auf 90 % der Speichergrenze, damit die Speicherbereinigung eines Go-Plugins darunter bleibt. Bauen Sie das Programm statisch (`CGO_ENABLED=0`), dann braucht es nichts weiter.

## Im Wiki betreiben

Bauen Sie das Programm und tragen Sie es mit seinem Manifest in `config.yaml` ein (absolute Pfade):

```bash
(cd sdk && CGO_ENABLED=0 go build -o /opt/ewiki-dev/board ./examples/board)
cp sdk/examples/board/plugin.yaml /opt/ewiki-dev/plugin.yaml
./bin/ewiki config set plugins.sdk_dev "[{program: /opt/ewiki-dev/board, manifest: /opt/ewiki-dev/plugin.yaml, net: [api.example.com]}]"
```

`sdk/examples/board` steht hier für Ihre Kopie des Beispiels. `tests/plugins/sdk-dev.sh VERZEICHNIS` macht dasselbe für das Beispiel-Plugin. Starten Sie danach das Wiki; es startet das Plugin und nach einem Absturz neu.

- **Administration → Plugins** zeigt das Plugin mit Zustand, Abschottung und dem Grund, wenn es nicht läuft. Ein Formular ruft jede seiner Aktionen mit den Prüfungen des Wirts auf, und seine Einstellungen haben ein eigenes Formular.
- `ewiki plugin sdk list` zeigt dasselbe auf der Kommandozeile. `ewiki plugin sdk call PLUGIN METHODE PFAD [--json INHALT] [--as BENUTZER]` ruft eine Aktion über die API auf.
- Der Entwicklungsmodus prüft keine Signatur: Nutzen Sie ihn nur für Plugins, die Sie selbst bauen oder geprüft haben.

## Paket bauen

Ein Plugin wird als Paket (`.ewp`) ausgeliefert: ein unkomprimiertes tar-Archiv. `sdk/cmd/ewiki-plugin` baut es aus einem Verzeichnis und prüft es so, wie es das Wiki tut:

```bash
(cd sdk && go build -o /usr/local/bin/ewiki-plugin ./cmd/ewiki-plugin)
ewiki-plugin pack ./board ./acme.board-1.0.0.ewp
ewiki-plugin check ./acme.board-1.0.0.ewp
```

Das Verzeichnis darf nur diese Dateien enthalten; alles andere wird abgelehnt, nicht ausgelassen:

| Pfad | Was |
| --- | --- |
| `MANIFEST.sig` | die Signatur (schreibt `ewiki-plugin sign`, siehe unten) |
| `plugin.yaml` | das Manifest |
| `bin/linux-<arch>/<plugin-id>` | das Programm je Prozessorarchitektur (`amd64`, `arm64`), z. B. `bin/linux-amd64/acme.board`; es muss nach dem Plugin heißen |
| `migrations/NNNN_name.sql` | die Migrationen der eigenen Datenbank |
| `locales/<sprache>.json` | Übersetzungen |
| `ui/<name>.js` | die Skripte von Ansichten, die sich selbst zeichnen (Weg 2), jedes im Manifest genannt |
| `docs/<sprache>/…` | Dokumentation |
| `LICENSES/…` | Lizenztexte |
| `sbom.cdx.json` | die Stückliste (CycloneDX, JSON); zum Installieren nötig: jede Komponente mit einer Lizenz der erlaubten Liste (MIT, BSD, 0BSD, Apache-2.0, ISC, Zlib, Unlicense, CC0, Unicode-3.0, OFL-1.1). Für ein Go-Plugin zum Beispiel: `cyclonedx-gomod app -json -licenses -output sbom.cdx.json`. Sie muss jedes Go-Modul nennen, das im Programm steckt (über den Namen oder die purl `pkg:golang/`); das Wiki liest sie aus dem Programm |

`MANIFEST.sha256` steht als erste Datei im Archiv und enthält die SHA-256 jeder anderen Datei; danach folgt bei einem signierten Paket `MANIFEST.sig`, dann `plugin.yaml`. Das Packen ist reproduzierbar: Dasselbe Verzeichnis ergibt immer dieselben Bytes (sortiert, feste Zeiten, Eigentümer und Rechte). Der Leser lehnt Verknüpfungen, Geräte, absolute Pfade, `..`, doppelte Pfade, in `MANIFEST.sha256` fehlende oder zusätzliche Dateien und jede nicht passende Prüfsumme ab. Grenzen (Experteneinstellungen des Wikis): das ganze Paket (`core.plugins.sdk_package_mb`, 256 MB), eine Datei (`core.plugins.sdk_package_file_mb`, 128 MB) und die Zahl der Dateien (`core.plugins.sdk_package_files`, 1000). Ein Administrator reicht ein Paket ein und installiert es mit Zustimmung (siehe Admin-Doku); `sdk/examples/package` ist ein kleines Plugin dafür. **Administration → Plugins → Paket eines SDK-Plugins prüfen**, `ewiki plugin sdk inspect DATEI.ewp` und `POST /api/v1/admin/plugins/sdk/package/inspect` zeigen, was das Wiki aus einem Paket liest, ohne es zu installieren.

### Signieren

```bash
ewiki-plugin keygen ./acme                    # acme.key (geheim, Rechte 0600) und acme.pub
ewiki-plugin sign ./acme.board-1.0.0.ewp ./acme.key
ewiki-plugin check ./acme.board-1.0.0.ewp     # nennt den Schlüssel der Signatur
```

Die Signatur ist hybrid: Ed25519 zusammen mit ML-DSA-65; beide Teile müssen gültig sein. Sie deckt `MANIFEST.sha256` (und damit jede Datei) zusammen mit Plugin-ID und Version ab und gilt so nie für ein anderes Plugin oder eine andere Version. `sign` schreibt sie als `MANIFEST.sig` an die zweite Stelle des Archivs und ersetzt eine frühere; die Dateien bleiben gleich. Halten Sie die `.key`-Datei geheim: Wer sie hat, signiert in Ihrem Namen.

Das Wiki bestimmt die **Stufe** nach dem Schlüssel:

| Stufe | Signiert mit |
| --- | --- |
| Offiziell | einem Schlüssel des Projekts, der im Wiki eingebaut ist |
| Geprüft | dem Schlüssel eines Partners, den das Projekt bestätigt hat (eine Bestätigung für die Namensräume des Partners bis zu einem Datum, in `MANIFEST.sig` enthalten) |
| Organisation | einem Schlüssel, dem die Administratoren des Wikis vertrauen (*Schlüssel für Plugin-Pakete*, siehe Admin-Doku) |
| Unsigniert | keine Signatur: läuft nur im Entwicklungsmodus |

Eine Signatur, die nicht stimmt, eine abgelaufene oder nicht passende Bestätigung oder ein Schlüssel, dem das Wiki nicht vertraut: Das Wiki lehnt das Paket ab. Es behandelt es nie als unsigniert. Ein Partner bekommt die Bestätigung vom Projekt als Datei und signiert damit: `ewiki-plugin sign DATEI.ewp partner.key bestaetigung.json`. Das Projekt erstellt sie mit `ewiki-plugin endorse PROJEKT.key PARTNER.pub "Name des Partners" JJJJ-MM-TT NAMENSRAUM…`; ein Partner kann nur Plugins in seinen Namensräumen signieren, nie eines in `core`.

**Sperrliste:** Das Projekt kann Versionen eines Plugins, ganze Plugins und Schlüssel sperren: `ewiki-plugin revoke PROJEKT.key NUMMER EINTRÄGE.json` schreibt eine mit dem Projektschlüssel signierte Liste. Sie ist fortlaufend nummeriert, damit eine ältere Liste nie eine neuere ersetzt. Das SDK lehnt ein Paket auf der Liste ab, signiert oder nicht (`pkg.ParseRevocations`, `Trust.Revoked`). Das Wiki übernimmt die Liste zusammen mit dem Projektschlüssel und der Installation von Paketen (Plan P5c).

## Testen

- Unit-Tests des Plugins: das Manifest mit `manifest.Load` laden und den Handler mit `net/http/httptest` testen; `plugin.WithCall` gibt einer Anfrage die fragende Person mit (wie `main_test.go` eines neuen Plugins zeigt).
- Im Repository starten die Tests des Wikis `sdk/examples/hello` als echten Prozess: `internal/sdkhost` (Handschlag, Abschottung, Proxy), `internal/sdkplugins` (Entwicklungsmodus) und `TestSDKPluginCalls` in `internal/server` (der ganze Weg über die API). Der Browser-Test ruft seine Aktionen aus der Administration auf.
- `TestSDKPluginDatabase` in `internal/server` startet `sdk/examples/notes` mit seiner Datenbank; `internal/plugindb` prüft Rolle, Vermittler, Grenzen und Migrationen gegen ein echtes PostgreSQL.
