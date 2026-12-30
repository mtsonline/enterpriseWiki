# Konfiguration (`config.yaml` und Datenbank)

Die Einstellungen liegen an zwei Orten:

- **In der Datenbank** stehen alle Einstellungen, die sich in der Oberfläche ändern lassen (*Administration → Einstellungen*, *Sprachen*, *Plugins*, die Einstellungen der Plugins …). Sie gelten sofort auf jedem Knoten eines Clusters und sind Teil der Datenbank-Sicherung. Ein Speichern benachrichtigt mit seinem Commit jeden Serverprozess (PostgreSQL `NOTIFY`); die Tabelle bleibt die einzige Wahrheit: Nach einer Unterbrechung der Verbindung und außerdem im Abstand der Experteneinstellung `core.settings.check_seconds` (Vorgabe 30 Sekunden) vergleicht jeder Prozess die Versionen, so geht keine Änderung verloren. Geheimnisse darunter (Passwörter, Client-Geheimnisse) versiegelt der Tresor ([security.md](security.md#geheimnisse-in-der-datenbank)), gebunden an ihre Stelle.
- **`config.yaml`** enthält den Start des Wikis – `mode`, `database`, `server.listen`, `server.trusted_proxies`, `server.client_ip_header`, `storage.path`, `secrets` – und die Schalter, die ein Administrator-Konto allein nicht einschalten darf: `plugins.macros`, `plugins.sdk_dev`, `plugins.sdk_unsigned`, `plugins.sandbox`, `feeds.allow_private`, `webhooks.allow_private`. Daneben kann sie jede andere Einstellung als **Festwert** enthalten. Ein Festwert gilt immer: Die Oberfläche zeigt ihn als *in config.yaml festgelegt*, und der Server lehnt Änderungen ab. Steht er nicht mehr in der Datei, gilt wieder der Wert der Datenbank.

Die Datei wird bei jedem Start gelesen und immer dann, wenn sie sich ändert (auch bei Bearbeitung von Hand), oder sofort per `systemctl reload enterprisewiki` (SIGHUP). Eine ungültige Datei wird abgelehnt, die vorherige Konfiguration bleibt dann aktiv; der Fehler steht im Log. `ewiki config set` schreibt in die Datei (ein Festwert); Oberfläche, API und Plugins schreiben sie nie. Geschrieben wird atomar (temporäre Datei, dann umbenennen).

- Werte in der Datei können Umgebungsvariablen referenzieren: `${NAME}` oder `${NAME:-standard}`. Variablen aus `.env` im selben Verzeichnis werden automatisch geladen. Bereits gesetzte Umgebungsvariablen haben Vorrang. Verweise schreibt nur der Betreiber, in der Datei selbst oder mit `ewiki config set`. Über Oberfläche, API und Plugins werden sie abgelehnt (400), damit niemand darüber Variablen des Servers wie das Datenbank-Passwort auslesen oder an fremde Server schicken kann. Ein Verweis in der Datenbank gilt nie, wer auch immer ihn dort eingetragen hat.
- Änderungen an `server`, `database` und `mode` erfordern einen Neustart.
- `ewiki setup` schreibt eine neue `config.yaml` mit dem Start und allem, was auf die Umgebung verweist; die übrigen ersten Einstellungen kommen in die Datenbank.
- Jeder Knoten meldet einen Prüfwert seiner Festwerte (`config.yaml`, bei einer Site deren eigene Datei; Geheimnisse zählen nur mit ihrem Schlüssel) beim Start, nach einer Änderung einer Datei und jede Minute. Haben die Knoten eines Clusters verschiedene Dateien, zeigt *Administration → Einstellungen* eine Warnung mit den Knoten und ihren Prüfwerten.

Vollständiges Beispiel: [config.example.yaml](../../../config.example.yaml)

## Referenz

### `server`
| Schlüssel | Bedeutung | Standard |
|---|---|---|
| `listen` | Adresse/Port | `:8080` |
| `base_url` | öffentliche URL | `http://localhost:8080` |
| `secure_cookies` | Cookies nur über HTTPS und HSTS-Header senden | `false` |
| `trusted_proxies` | IPs/CIDRs der Reverse-Proxys: nur von ihnen wird die weitergereichte Adresse der Besucher angenommen (für Anfragebegrenzung, Anmeldeschutz, Audit-Protokoll, erlaubte Netze); `EWIKI_TRUSTED_PROXIES` überschreibt den Wert | `[]` |
| `client_ip_header` | Header, in dem die Proxys die Adresse der Besucher nennen: `x-forwarded-for`, `forwarded` (RFC 7239) oder der Name eines Headers mit genau einer Adresse (`x-real-ip`, `cf-connecting-ip` …). Siehe [Adresse der Besucher](installation.md#vertrauenswürdige-proxys-ewiki_trusted_proxies) | `x-forwarded-for` |
| `max_body_mb` | ältere Einstellung für die Größe von Importen; ersetzt durch den Grenzwert `core.request.import_mb` (siehe [Experteneinstellungen](#limits-experteneinstellungen)) | `64` |
| `rate_limit.disabled` | `true` schaltet die Anfragegrenzen ab (nur für Lasttests oder mit Grenzen im Reverse Proxy) | `false` |

Hinter einem Reverse Proxy unbedingt `trusted_proxies` setzen, sonst teilen sich alle Benutzer die Grenzen der Proxy-Adresse.

### `mode`
`single` (eine Instanz) oder `cluster` (mehrere Instanzen, siehe [installation.md](installation.md#mehrere-instanzen-cluster-modus)).

### `database`
| Schlüssel | Bedeutung | Standard |
|---|---|---|
| `url` | PostgreSQL-URL, normalerweise `${EWIKI_DATABASE_URL}` | `${EWIKI_DATABASE_URL}` |
| `max_conns` | maximale Verbindungen dieser Instanz | `50` |

Eine Transaktion, die länger als 60 Sekunden auf die Anwendung wartet, beendet PostgreSQL (`idle_in_transaction_session_timeout`); so kann der Verbindungspool nie dauerhaft blockieren. Ein eigener Wert in der Datenbank-URL (`?idle_in_transaction_session_timeout=…`) hat Vorrang.

### `storage`
| Schlüssel | Bedeutung | Standard |
|---|---|---|
| `path` | Verzeichnis für hochgeladene Dateien (`<path>/files/ab/cd/<sha256>`). Im Cluster-Modus ein gemeinsames Volume | `./data` |
| `max_upload_mb` | maximale Größe einer hochgeladenen Datei | `100` |

Für die beste PDF-Texterkennung installieren Sie `pdftotext` (Paket `poppler-utils`, im Docker-Image enthalten). Ohne das Tool greift ein eingebauter Extraktor für einfache PDFs. Beide lesen fremde Dateien und haben darum feste Grenzen, damit ein präpariertes PDF den Server nicht überlastet: Die poppler-Werkzeuge (`pdftotext`, `pdfinfo`, `pdftoppm`) laufen mit begrenztem Speicher, begrenzter CPU-Zeit, begrenzter Dateigröße und ohne Speicherabbilder (das Programm des Wikis setzt die Grenzen des Kernels, bevor es das Werkzeug startet), dazu mit Zeitlimit und begrenzter Ausgabe. Der eingebaute Extraktor entpackt höchstens 64 MB und sammelt höchstens doppelt so viel Text, wie der Suchindex behält. Für geschützte Kopien wird jede Seite mit höchstens 1300 Pixeln an der längeren Seite gerendert. Dateien, die keine Version mehr referenziert, werden nach einem Tag automatisch gelöscht.

**Upload-Kontingent:** Jedes Konto darf auf einer Website höchstens eine bestimmte Menge hochladen. Die Vorgabe ist 5 GB (*Administration → Grenzwerte → Konten*, `core.accounts.upload_quota_mb`, 0 = ohne Grenze). Eine Rolle kann einen eigenen Wert für ihre Mitglieder festlegen (*Administration → Rollen*, Feld *Upload-Kontingent der Mitglieder*); der größte Wert der Rollen einer Person zählt, 0 heißt ohne Grenze. Ein einzelnes Konto kann einen eigenen Wert haben (*Administration → Benutzer*, Feld *Upload-Kontingent*); er geht den Rollen vor. Diese Werte legen nur Administratoren fest. Gezählt werden die Dateien, die ein Konto auf dieser Website als Erstes hochgeladen hat; eine Datei, die schon gespeichert ist, kostet nichts. Dateien, die nichts mehr nutzt, zählen nicht mehr, sobald das Wiki sie löscht (nach einem Tag). Ein Upload über das Kontingent hinaus wird mit `413` abgelehnt. Gäste, die über Formulare hochladen, haben kein Kontingent; die Formulare begrenzen ihre Dateien. API: `upload_quota_mb` in `PUT /api/v1/admin/users/{id}` (`-1`: zurück zu Rollen und Vorgabe) und bei den Rollen (`-1`: keines; beim Ändern weggelassen: unverändert); `GET /api/v1/admin/users/{id}` liefert die Belegung in `upload`; Kommandozeile `ewiki user update ID --json '{"upload_quota_mb": 10240}'`.

### `import`
| Schlüssel | Bedeutung | Standard |
|---|---|---|
| `dir` | Ordner auf dem Server, aus dem Administratoren der Instanz Import-Dateien (`.ewikiimport`) über ihren Pfad prüfen lassen können, statt sie hochzuladen. Nur in `config.yaml`. Das Wiki liest dort nur; ein Pfad kann den Ordner nicht verlassen, auch nicht über einen symbolischen Link. Leer: nur Hochladen | leer |

Siehe [Import aus anderen Systemen](operations.md#import-aus-anderen-systemen).

### `media`
| Schlüssel | Bedeutung | Standard |
|---|---|---|
| `viewer` | Standard-Anzeige für Dateien: `internal` (Browser) oder ein aktives Office-Plugin (`office.collabora`, `office.onlyoffice`, `office.m365`) | `internal` |
| `open_external` | Dateien, die das Standard-Programm kann, sofort dort öffnen (nur mit einem Office-Plugin als `viewer`) | `false` |
| `token_ttl` | Gültigkeit des Zugangsschlüssels eines Office-Programms für eine Datei (1m–24h) | `10h` |
| `embed_allow` | Dienste, deren Videos und Seiten im Inhalt eingebettet werden dürfen (Baustein *Externes Video oder Einbettung*), als Origin (`https://player.vimeo.com`; https, klein geschrieben, ohne Pfad, höchstens 30); dieselbe Liste öffnet die CSP `frame-src` für sie. Auch unter *Administration → Einstellungen → Medien* | leer (nichts von außen) |
| `form_allow` | Dienste, an die der Baustein *Newsletter-Anmeldung (extern)* die E-Mail-Adresse der lesenden Person senden darf, als Origin (`https://news.example.com`; https, klein geschrieben, ohne Pfad, höchstens 30); dieselbe Liste öffnet die CSP `form-action` für sie. Auch unter *Administration → Einstellungen → Medien* | leer (kein Formular sendet etwas nach außen) |
| `image_allow` | Server, deren Bilder Inhalte zeigen dürfen, als Origin (`https://images.example.com`; https, klein geschrieben, ohne Pfad, höchstens 30); dieselbe Liste öffnet die CSP `img-src` für sie. Ein Bild eines anderen Servers zeigt stattdessen einen Hinweis mit Link: Ein Browser, der es lädt, verrät dem Server, wer die Seite liest und wann. Auch unter *Administration → Einstellungen → Medien* | leer (Bilder nur aus dem Wiki) |
| `image_allow_all` | Bilder aller Server erlauben (`img-src https:`); nicht empfohlen | `false` |
| `image_widths` | Breiten in Pixel, in denen Bilder der Medienbibliothek in Seiten angeboten werden (`srcset`): Der Browser lädt die kleinste, die ihren Platz füllt; die Seite hält den Platz des Bildes frei, bevor es geladen ist (Breite und Höhe aus der Medienbibliothek). Bis zu 6 steigende Breiten von 160 bis 4000; `[0]` schaltet es aus. Jede Breite ist eine Größe im Cache je Bild. Auch unter *Administration → Einstellungen → Medien* | `[480, 960, 1600]` |

Details: [Office-Programme](office.md).

### `i18n`
| Schlüssel | Bedeutung |
|---|---|
| `languages` | aktive Sprachen (Codes wie `de`, `en`, `pt-BR`). Gilt für Oberfläche und Inhalte |
| `default_language` | Standardsprache, muss in `languages` enthalten sein |

Sprachen werden in der Oberfläche unter *Administration → Sprachen* hinzugefügt oder entfernt (Recht *Sprachen verwalten und Oberfläche übersetzen*) oder mit `ewiki i18n add|remove CODE`. Für jede konfigurierte Sprache gibt es automatisch das Recht *Oberfläche übersetzen: <Sprache>* (`core.i18n.translate.<code>`, z. B. `core.i18n.translate.pt_br`), das Sie Rollen zuweisen, siehe [Übersetzungen der Oberfläche](security.md#übersetzungen-der-oberfläche).

### `ui`
| Schlüssel | Bedeutung | Standard |
|---|---|---|
| `site_name` | Name der Website | `Enterprise Wiki` |
| `template` | aktives Template (Plugin-ID): `theme.wiki` (Dokumentation) oder `theme.cms` (Website), auch unter *Administration → Einstellungen* | `theme.wiki` |
| `prerender` | Seiten für Gäste (Suchmaschinen, Link-Vorschauen, Besucher ohne JavaScript) mit Titel, Beschreibung, kanonischer Adresse, Open-Graph-Angaben und dem Inhalt als HTML ausliefern. Immer aus Sicht eines Gastes; mit eingeschaltetem `cache` ohne Datenbankzugriff. Prüfen: *Administration → Einstellungen → Gast-Ansicht anzeigen* oder `ewiki api GET "/api/v1/prerender?path=/kalender"`. | `true` |
| `crawler_api_closed` | `robots.txt` des Plugins *Sichtbarkeit für Suchmaschinen* (`site.seo`) sperrt auch `/api/` (Vorgabe: offen). Suchmaschinen sehen dann das HTML einer Seite für Gäste, können beim Darstellen aber Inhalt und Bilder nicht laden. Hier gesperrt, kann das Plugin die API nicht öffnen; offen, kann das Plugin sie selbst sperren. | `false` |
| `plain_emails` | E-Mail-Adressen in Inhalten so ausliefern, wie sie sind. Standardmäßig sind sie vor Robotern verborgen, die Adressen sammeln: Das HTML einer Seite trägt einen mailto-Link und eine Adresse im Text nur verschlüsselt, der Browser setzt sie beim Anzeigen zusammen (Lesende und Screenreader bekommen sie wie geschrieben); ohne JavaScript, in der Seite für Gäste und in Feeds steht `name (at) example.com`. Auch unter *Administration → Einstellungen* (*E-Mail-Adressen in Inhalten vor Robotern verbergen*) | `false` |
| `readable_urls` | sprechende Adressen `/<Kategorien>/<Seite>`, je Sprache eine (Seiten der Kategorie Website: `/<Seite>`); frühere Adressen leiten weiter (301). `false`: nur `/e/12`, `/c/7` und Kurz-URLs | `true` |
| `editor` | Standard-Editor für Seiten: `visual` (ProseMirror, mit Live-Bearbeitung) oder `simple` (einfaches Eingabefeld). Benutzer können im Profil abweichen (`ewiki pref set editor simple --as NAME`). Beide speichern Markdown. | `visual` |
| `collaboration` | Live-Bearbeitung: mehrere Personen bearbeiten eine Seite gleichzeitig im visuellen Editor (WebSocket `/api/v1/collab/…`, nur mit Bearbeitungsrecht, Sitzung und Recht werden während der Verbindung alle 30 s geprüft). Im Cluster-Betrieb mit dem Cluster-Netz (`cluster.listen`, siehe *Betrieb → Cluster-Netz*) sehen sich auch Personen an verschiedenen Knoten; ohne es nur Personen am selben Knoten – dann Reverse Proxy mit Session-Affinität für `/api/v1/collab/` verwenden. | `true` |
| `preview_image` | Vorschaubild für Link-Vorschauen (`og:image`) von Seiten ohne eigenes Bild: Pfad wie `/api/v1/files/<hash>` oder http(s)-Adresse, auch unter *Administration → Einstellungen* hochladbar. Seiten verwenden zuerst ihr eigenes Vorschaubild (*Eigenschaften*), dann ihr erstes Bild. | leer |
| `editor_tools` | Knöpfe der Formatierungsleiste beim Bearbeiten (`block`, `strong`, `em`, `underline`, `strike`, `code`, `link`, `bullet`, `ordered`, `task`, `quote`, `table`, `table_edit`, `image`, `hr`, `macro`, `undo`, `redo`; leer oder `*` = alle). Kategorien wählen in den *Kategorie-Einstellungen* eigene, vererbt nach unten. Ausgeblendete Formatierungen bleiben mit Tastenkürzeln und Markdown möglich. | alle |
| `dashboard_tiles` | Kacheln, die jede Person auf ihr eigenes Dashboard legen darf (Baustein-IDs, z. B. `core.dash.recent`; leer = alle). Vorgabe-Anordnung und Pflicht-Kacheln sind Platzierungen der Website an den Positionen `dashboard-wide`, `dashboard-1` bis `dashboard-3`, für jedes Template gleich (ohne Template gespeichert). Alle drei unter *Administration → Darstellung → Dashboard*. | alle |
| `dashboard_home` | das eigene Dashboard ist die Startseite angemeldeter Personen: nach der Anmeldung und unter `/` sehen sie `/app/dashboard`; die Startseite der Website bleibt unter `/app/start` erreichbar. Gäste sehen die Startseite wie bisher. Auch unter *Administration → Darstellung → Dashboard*. | `false` |
| `not_found_element`, `forbidden_element` | die Nummer einer Seite, deren Inhalt bei „Seite nicht gefunden“ und „Kein Recht“ statt des Standardtexts erscheint (Vorschläge, *Zugriff anfragen* und der Link zur Startseite bleiben). Lesende sehen ihn mit ihren eigenen Rechten: Wählen Sie eine Seite, die alle sehen dürfen. Auch unter *Administration → Einstellungen*. | `0` (Standardtext) |
| `personal_placement` | Jede angemeldete Person darf die Bausteine (Suche, Benachrichtigungen, Kategoriebaum …) für sich selbst anordnen (*Mein Profil → Meine Anordnung*). Als Pflicht markierte Bausteine bleiben, wo sie sind. Die Platzierung für alle legt *Administration → Platzierung* fest, für eine Kategorie und ihre Unterkategorien *Kategorie-Einstellungen → Platzierung*. | `false` |
| `custom_css` | Eigenes CSS in Daten-Templates erlauben (Vorgabe aus). Es wird beim Speichern geprüft: höchstens 32 KB, kein `@import`, `url()` nur auf Dateien des Wikis (`/api/v1/files/…`, `/api/v1/media/ID/view`), kein `image-set()`, `expression()`, `-moz-binding`, keine Escapes mit Backslash, kein `<`; was abgelehnt wird, nennt die Zeile. Ausgeschaltet wird vorhandenes eigenes CSS nicht mehr ausgeliefert. Eigenes CSS kann die Barrierefreiheit verschlechtern. |
| `choice_checkboxes` | Listen von Gruppen, Rollen und Ähnlichem mit bis zu so vielen Einträgen erscheinen als Kästchen (Teilen, Rechte, Eigenschaften); längere Listen als Liste mit Filterfeld und Mehrfachauswahl. Personen werden immer über den Namen gesucht (mindestens 2 Buchstaben). `0` = 5, erlaubt 0–50. Auch unter *Administration → Einstellungen → Personen* und `ewiki config set ui.choice_checkboxes 8`. | `0` (5) |
| `readability` | Hinweis auf lange Sätze und lange Wörter beim Schreiben, im visuellen und im einfachen Editor (*Administration → Einstellungen → Hinweis auf lange Sätze*). `mode`: `off` (Vorgabe), `offered` (jede Person kann ihn im Profil einschalten) oder `on` (für alle an; jede Person kann ihn ausschalten). `sentence_words`: höchstens so viele Wörter je Satz (`0` = 20, erlaubt 5–100); `word_letters`: höchstens so viele Buchstaben je Wort (`0` = 22, erlaubt 8–60; ein Bindestrich trennt Wörter). Code, Adressen und Pfade zählen nicht. Der Hinweis verhindert nie das Speichern und ändert den Text nie; er läuft im Browser, dafür wird kein Text gesendet. Auch `ewiki config set ui.readability.mode offered`. | `off` |

### `auth`
| Schlüssel | Bedeutung | Standard |
|---|---|---|
| `order` | Reihenfolge der Anmeldeverfahren (Provider-IDs). `local` wird **immer zuerst** geprüft | `[local]` |
| `session_ttl` | Gültigkeit einer Browser-Sitzung (absolut) | `168h` |
| `session_idle` | Eine Browser-Sitzung endet nach so langer Inaktivität. Automatische Abfragen (z. B. Benachrichtigungen) zählen nicht als Aktivität. Die letzte Aktivität wird höchstens einmal pro Minute gespeichert (kein Schreibzugriff je Anfrage): Eine Sitzung kann deshalb bis zu eine Minute früher enden, nie später. `0` = nur `session_ttl` | `12h` |
| `photo_visibility` | Wer Profilfotos sieht, solange die Person nichts wählt: `nobody` (nur die Person), `users` (angemeldete Personen), `public` (alle, auch Gäste). Wer das globale Recht *Alle Profilfotos sehen* (`core.photos.view`) hat, sieht jedes Foto (Administratoren immer) | `users` |
| `photo_visibility_max` | Am weitesten darf eine Person ihr Foto so freigeben. Enger geht immer | `public` |
| `photo_visibility_fixed` | `true`: keine Wahl, es gilt immer `photo_visibility` | `false` |
| `api_key_max_ttl` | maximale Gültigkeit eines API-Keys | `8760h` |
| `ssh_token_ttl` | Gültigkeit eines Tokens nach SSH-Login | `1h` |
| `max_login_failures` | Fehlversuche bis zur Sperre eines lokalen Kontos | `10` |
| `lockout_duration` | Sperrdauer | `15m` |
| `min_password_length` | Mindestlänge lokaler Passwörter (≥ 8) | `12` |

### `retention`
| Schlüssel | Bedeutung | Standard |
|---|---|---|
| `revisions_keep_days` | ältere Versionen nach so vielen Tagen löschen (`0` = nie) | `0` |
| `revisions_keep_min` | je Seite und Sprache immer mindestens so viele Versionen behalten (≥ 1) | `50` |
| `revisions_all_days` | bis zu so vielen Tagen alle Versionen behalten | `30` |
| `revisions_daily_days` | bis zu so vielen Tagen die letzte Version je Tag behalten | `90` |
| `revisions_weekly_days` | bis zu so vielen Tagen die letzte Version je Woche behalten, danach die letzte je Monat | `365` |
| `trash_days` | Papierkorb-Einträge nach so vielen Tagen endgültig löschen (`0` = nie) | `30` |
| `audit_days` | Protokolleinträge nach so vielen Tagen löschen (`0` = nie) | `0` |
| `mail_days` | gesendete E-Mails nach so vielen Tagen aus dem Postausgang löschen (`0` = nie) | `90` |

Ältere Versionen werden ausgedünnt, bei Seiten wie bei Medien: bis `revisions_all_days` bleiben alle, bis `revisions_daily_days` die letzte je Tag, bis `revisions_weekly_days` die letzte je Woche, danach die letzte je Monat. Es muss gelten `1 ≤ revisions_all_days ≤ revisions_daily_days ≤ revisions_weekly_days`; alle drei `0` schalten das Ausdünnen aus. Auch hier bleiben die neuesten `revisions_keep_min` Versionen, die aktuelle Version, Versionen, auf denen eine Übersetzung beruht, und Versionen, aus denen wiederhergestellt wurde.

Die jeweils aktuelle Version wird nie gelöscht. Gelöscht wird nur aus dem Papierkorb. Die Regeln laufen stündlich oder sofort über *Einstellungen → Aufbewahrung jetzt anwenden* bzw. `ewiki retention run`.

**Je Kategorie** (Tab *Aufbewahrung* der Kategorie-Einstellungen, `PUT /api/v1/categories/{id}/retention`, `ewiki category retention set`): Eine Kategorie kann Versionen länger aufbewahren als diese Regeln. Möglich sind alle Versionen, eine je Tag und eine je Woche bis zu einem höheren Alter oder ein höheres Höchstalter (`0` = nie wegen des Alters gelöscht). Die Regel gilt für die Kategorie und darunter; es zählt die nächste Kategorie mit eigener Regel. Je Wert gilt die Regel, die mehr behält. Eine Kategorie behält also nie weniger als die Website. Dünnt die Website nicht aus, startet eine Kategorie das Ausdünnen auch nicht.

**Rechtliche Sperre** (derselbe Tab): Solange eine Kategorie oder eine darüber gesperrt ist, wird dort nichts endgültig gelöscht. Der Aufbewahrungs-Lauf löscht keine Versionen von Seiten und Medien und nichts aus dem Papierkorb (auch nicht eine Kategorie im Papierkorb, die eine solche Kategorie enthält). Von Hand gilt dasselbe (Entscheidung des Projektinhabers vom 04.12.2026): Endgültiges Löschen aus dem Papierkorb, Löschen der älteren Versionen eines Mediums, Zurücksetzen der Site (solange irgendeine Sperre gesetzt ist) und Entfernen der Demo (wenn eine Sperre darin liegt) werden mit `409` und dem Code `legal_hold` abgelehnt. In den Papierkorb verschieben geht weiter, denn dort geht nichts verloren. Setzen und Lösen brauchen einen Grund; beides kommt ins Protokoll (`category.legal_hold.set`, `category.legal_hold.lift`). Regel und Sperre gehören zur Einrichtung der Website: Nur wer `core.settings.manage` hat, sieht und ändert sie; die Kategorie selbst zeigt sie nicht.

**Vorschau** (*Einstellungen → Aufbewahrung → Vorschau des nächsten Laufs*, `GET /api/v1/admin/retention/preview`, `ewiki retention preview`): Was der nächste Lauf mit den gespeicherten Einstellungen entfernen würde, je Kategorie, mit denselben Abfragen wie der Lauf; nichts wird geändert. Kategorien, die Sie nicht sehen dürfen, zählen nur in der Summe; Kategorien mit rechtlicher Sperre werden genannt.

### `plugins`
| Schlüssel | Bedeutung |
|---|---|
| `disabled` | deaktivierte Plugin-IDs (Pflicht-Plugins wie `auth.local` lassen sich nicht deaktivieren) |
| `dir` | Plugin-Verzeichnis im Quellbaum |
| `catalog` | Plugins, die unter *Plugins* mit einem Klick installiert werden können (`id`, `name`, `repo`, optional `ref`, `description`) |
| `macros.*` | Sicherheitsschalter für Shell- und HTTP-Makro, siehe unten. **Nur in dieser Datei änderbar**, nicht über Oberfläche oder API |
| `trusted_sources` | vertrauenswürdige Quellen für Core-Plugins (`prefix`, optional `note`), siehe [plugins.md](plugins.md#herkunft-von-core-plugins); Änderungen in der Oberfläche brauchen eine frische Anmeldung |
| `allow_external` | Core-Plugins aus externen Quellen erlauben, mit Warnung und Bestätigung (Standard `true`) |
| `credentials` | Zugangsdaten für Plugin-Quellen in privaten Repositorys (`prefix` als https-Adresse, `token`, optional `username`, `note`), siehe [plugins.md](plugins.md#zugangsdaten-für-private-quellen); nur hier mit Verweis auf Umgebungsvariablen |
| `auto_restart_on_drop` | nach dem automatischen Bau von Plugins, die in den Plugin-Ordner kopiert wurden, sofort neu starten (Standard `false`: *Administration → Plugins* bietet **Neu starten** an); auch unter *Administration → Plugins* einstellbar |
| `updates.check` | automatische Update-Prüfung: täglich im Hintergrund und beim Öffnen von *Administration → Updates* (Standard `true`) |
| `updates.core_repo` | Repository des Kerns (Standard `github.com/mtsonline/enterpriseWiki`) |
| `updates.api_url` | GitHub-API (Standard `https://api.github.com`, für GitHub Enterprise z. B. `https://github.example.com/api/v3`) |
| `updates.token` | optionales GitHub-Token für höhere Abfragegrenzen bei der Update-Suche, z. B. `${EWIKI_GITHUB_TOKEN}`; für private Repositorys `credentials` verwenden |

#### `plugins.macros`

```yaml
plugins:
  macros:
    shell_enabled: false          # Shell-Makro einschalten
    shell_approvers:              # Superadmins, die Befehle freigeben dürfen
      - admin@local
    shell_timeout: 10s            # höchstens 5m
    shell_user: nobody            # nur relevant, wenn das Wiki als root läuft
    http_allow:                   # URL-Präfixe für das HTTP-Makro
      - https://status.example.com/api/
    http_allow_private: false     # interne Adressen (10.x, 192.168.x, localhost, …) erlauben
```

- **Shell-Makro:** Ein Befehl läuft erst, wenn ein Superadmin genau diesen Befehlstext freigegeben hat (gebunden an den SHA-256-Hash). Jede Änderung braucht eine neue Freigabe. Freigeben dürfen nur angemeldete Administratoren, die in `shell_approvers` stehen (nicht per API-Key), sowie die lokale Kommandozeile: `ewiki api POST /api/v1/x/macro.shell/commands '{"command":"uptime","approve":true}'`. Offene und freigegebene Befehle stehen unter *Administration → Shell-Befehle*.
- **HTTP-Makro und Workflow-Webhooks:** Nur URLs unter einem Präfix aus `http_allow` (gleiches Schema, gleicher Host, Pfad-Präfix). Schränkt ein Eintrag den Pfad ein, werden Pfade abgelehnt, die der Server anders auflösen könnte: `.` und `..` (auch kodiert wie `%2e%2e` oder mit `;`), kodierte Schrägstriche (`%2f`, `%5c`), Backslashes und `%25`. Verbindungen zu internen Adressen werden nach der DNS-Auflösung blockiert (auch reservierte Bereiche sowie NAT64- und 6to4-Adressen, die auf interne IPv4-Adressen führen), solange `http_allow_private` nicht gesetzt ist. Mit `http_allow_private: true` gilt nur noch die Allow-Liste. Ein Proxy aus `HTTPS_PROXY` wird nur dann verwendet, wenn interne Adressen erlaubt sind (sonst ließe sich die Sperre über den Proxy umgehen).

### `mail`
Ausgehende E-Mails (Benachrichtigungen, Workflow-E-Mails). Einstellbar auch unter *Administration → E-Mail*, dort gibt es eine Testnachricht, den Postausgang und „jetzt senden“.

```yaml
mail:
  enabled: true              # false: E-Mail komplett abgeschaltet (Tests, Installationen ohne Mailversand)
  transport: auto            # auto | smtp | sendmail | log | none
  from: wiki@example.com     # Absenderadresse (muss über den Mailserver senden dürfen: SPF/DKIM)
  from_name: Enterprise Wiki
  reply_to: ""               # optionale Antwortadresse
  subject_prefix: "[Wiki]"   # optional
  allowed_from:              # weitere Absender für Workflow-E-Mails
    - "*@hr.example.com"
  concurrency: 4             # parallele SMTP-Verbindungen (1–64)
  rate_per_minute: 0         # Obergrenze Empfänger pro Minute (0 = unbegrenzt), falls der Provider drosselt
  smtp:
    host: smtp.example.com
    port: 587                # leer: 587 (starttls), 465 (tls), 25 (none)
    security: starttls       # starttls | tls | none
    username: wiki@example.com
    password: ${EWIKI_SMTP_PASSWORD}   # Wert in .env
    skip_verify: false       # nur für interne Relays mit selbst signiertem Zertifikat
  sendmail: /usr/sbin/sendmail
  bounce:                    # optional: Rückläufer-Postfach (siehe unten)
    address: bounces@example.com
    verp: true               # bounces+m12r34@example.com: ordnet Rückläufer eindeutig zu
    imap_host: imap.example.com
    imap_port: 993
    imap_security: tls       # tls | starttls | none
    imap_username: bounces@example.com
    imap_password: ${EWIKI_BOUNCE_PASSWORD}
    imap_folder: INBOX
    delete_processed: false  # verarbeitete Rückläufer löschen statt nur als gelesen markieren
  inbound:                   # optional: Postfach für E-Mails an Plugins (siehe unten)
    address: wiki@example.com
    authserv_id: mx.example.com   # Name Ihres Mailservers in Authentication-Results
    imap_host: imap.example.com
    imap_username: wiki@example.com
    imap_password: ${EWIKI_INBOUND_PASSWORD}
```

**Zuverlässiger Versand (Warteschlange).** Jede Nachricht landet zuerst im Postausgang, und zwar in derselben Transaktion wie die Änderung, die sie auslöst. Es geht also nichts verloren, auch nicht bei einem Absturz. Pro Empfänger gibt es eine eigene Zeile (`mail_recipients`) mit Status, Versuchen und letzter Antwort des Mailservers:

- Ein Empfänger gilt erst als *versendet*, wenn der Mailserver ihn mit `250` angenommen hat.
- **Vorübergehende Fehler** (4xx, Verbindungsabbruch, Zeitüberschreitung, Server nicht erreichbar) werden **ohne Limit** wiederholt: nach 1, 2, 5, 15 und 30 Minuten, danach stündlich. Die Nachricht bleibt so lange im Postausgang.
- **Endgültige Fehler** (5xx, z. B. „Postfach existiert nicht“) und Rückläufer aus dem Bounce-Postfach markieren nur diesen Empfänger als *fehlgeschlagen*. Der Absender bzw. die auslösende Person (z. B. wer eine Seite geändert oder einen Workflow-Schritt ausgeführt hat) bekommt eine Meldung mit den betroffenen Adressen und dem Grund.
- Mehrere Server-Instanzen können gleichzeitig senden: Nachrichten werden mit `FOR UPDATE SKIP LOCKED` und einer Lease reserviert. Bricht ein Prozess ab, übernimmt nach Ablauf der Lease ein anderer.
- Der Versand nutzt eine SMTP-Verbindung für viele Nachrichten und `concurrency` parallele Verbindungen. Neue Nachrichten werden sofort angestoßen, ein Hintergrundjob prüft zusätzlich alle 10 Sekunden.

**Versandgrenzen.** Unter *Administration → E-Mail → Versandgrenzen* legen Sie fest, an wie viele Empfänger je Zeitraum (1 Minute bis 30 Tage) gesendet werden darf, zum Beispiel für das Kontingent Ihres Mail-Anbieters. Eine Grenze gilt für alle E-Mails, für jede Absenderadresse (die `From`-Adresse) oder für jede Quelle (ein Plugin oder ein Teil des Wikis, wie der Postausgang sie zeigt). Sie kann auch eine bestimmte Absenderadresse oder Quelle nennen. Jeder Empfänger zählt einmal. Über einer Grenze bleibt die E-Mail im Postausgang und geht hinaus, sobald der Zeitraum es wieder erlaubt; nichts wird verworfen. Das Wiki prüft zurückgehaltene E-Mails jede Minute neu. Erhöhen, abschalten oder entfernen Sie eine Grenze, gehen sie also sofort hinaus. Eine Nachricht mit mehr Empfängern, als eine Grenze je erlaubt, wartet, bis Sie die Grenze ändern; der Postausgang nennt den Grund. Bei der Warnschwelle und beim Erreichen einer Grenze erhalten die Administration und alle, die E-Mails verwalten, eine Benachrichtigung, einmal je Zeitraum. Das Audit-Protokoll vermerkt es (`mail.limit.warning`, `mail.limit.reached`). Grenzen gehören zur ganzen Instanz und werden auf der Hauptseite verwaltet; die Experteneinstellung `core.mail.limits_max` begrenzt ihre Zahl (Vorgabe 100). Änderungen brauchen eine frische Anmeldung und werden protokolliert. Testnachrichten (*Test senden*) zählen nicht. `rate_per_minute` bleibt eine eigene Bremse für die Verbindung zum Mailserver. API `/api/v1/admin/mail/limits`, CLI `ewiki mail limits list|add|set|remove`.

Mit `transport: auto` gilt:

1. Ist `smtp.host` gesetzt, wird über diesen SMTP-Server versendet (empfohlen: der Mailserver bzw. Relay Ihrer Organisation, Microsoft 365, Google Workspace, Mailjet …).
2. Sonst wird das `sendmail`-Programm des Servers verwendet, falls vorhanden (z. B. Postfix oder msmtp, das die Mails selbst weiterleitet).
3. Sonst wird **nichts versendet**: Die Nachrichten bleiben als „zurückgehalten“ im Postausgang. Sobald ein Versandweg eingerichtet ist, werden zurückgehaltene Nachrichten der letzten 3 Tage automatisch versendet, ältere erst nach Bestätigung unter *Administration → E-Mail*. Ein direkter Versand an die Mailserver der Empfänger (ohne Relay) ist bewusst nicht eingebaut: Er landet fast immer im Spam oder wird blockiert (Port 25, fehlendes SPF/DKIM).

`log` schreibt Nachrichten nur ins Server-Log (Test), `none` behält alles im Postausgang. Mit `enabled: false` werden **keine** Nachrichten erzeugt (auch nicht im Postausgang). Benachrichtigungen, Beobachtungen und Workflow-E-Mails entfallen dann, und die Oberfläche weist darauf hin.

**E-Mails an Plugins (`inbound`).** SDK-Plugins können E-Mails empfangen, zum Beispiel eine Antwort, die ein Kommentar wird. Das Wiki öffnet dafür keinen eigenen SMTP-Port. Es liest jede Minute das Postfach `inbound` per IMAP (Job `plugin.mail.fetch`). Das Postfach muss Plus-Adressen annehmen: Eine E-Mail an `wiki+example.hello+42@example.com` geht an das Plugin `example.hello`, wenn es diese Adresse anmeldet und die Administration sie in den Erlaubnissen des Plugins freigegeben hat. Sonst wird sie abgelehnt. Erst wenn das Wiki seine Entscheidung gespeichert hat, markiert es die E-Mail als gelesen; so geht keine verloren. Den Absender nennt es dem Plugin nur dann als Person, wenn der oberste Kopf `Authentication-Results` von Ihrem Mailserver (`authserv_id`) `dmarc=pass` meldet und genau eine aktive Person die Adresse bestätigt hat. Ihr Mailserver muss diesen Kopf hinzufügen und fremde mit seinem Namen entfernen (RFC 8601). Antworten des Plugins gehen nur an einen solchen geprüften Absender, nie an automatische E-Mails, und höchstens `core.plugins.sdk_mail_in_replies_per_hour` je Stunde. Größe, Versuche und Aufbewahrung regeln die Grenzwerte `core.plugins.sdk_mail_in_*`. Anhänge prüft ein Upload-Scanner wie jede andere Datei.

**Rückläufer (Bounces).** Viele Mailserver nehmen eine Nachricht zuerst an und melden erst später per E-Mail, dass sie nicht zustellbar war. Mit `bounce` wird als Absender im Umschlag (Return-Path) die Bounce-Adresse verwendet, mit `verp: true` je Empfänger eindeutig (`bounces+m<Nachricht>r<Empfänger>t<Marke>@…`). Das Wiki liest das Postfach alle 5 Minuten per IMAP, erkennt Zustellberichte (DSN, RFC 3464) und markiert den Empfänger als fehlgeschlagen. Zugeordnet wird nur über eine Marke, die das Wiki mit eigenem Schlüssel signiert (in der VERP-Adresse und im Kopf `X-Ewiki-Message`); ein Rückläufer ohne gültige Marke oder nur mit einer Adresse ändert nichts, damit gefälschte Rückläufer keine Zustellung als fehlgeschlagen markieren; der Absender wird wie bei 5xx informiert. Die Bounce-Adresse muss beim Mailserver als Absender erlaubt sein (bei VERP: Plus-Adressen bzw. Catch-all für `bounces+*`).

**S/MIME (Plugin `signature.smime`).** Ausgehende E-Mails werden signiert, wenn ein gültiges Zertifikat zur Absenderadresse passt: zuerst ein persönliches Zertifikat der Person, der die Adresse gehört (bestätigte Adresse), sonst eines der Organisation. Zertifikate lädt man unter *Administration → S/MIME* bzw. *Mein Profil → S/MIME-Zertifikat* hoch (PKCS#12 mit Passwort oder PEM; das Passwort wird nicht gespeichert, der private Schlüssel liegt wie alle Geheimnisse mit `secrets.mode` in der Datenbank). Mehrere Zertifikate je Adresse sind möglich: Es gilt immer das neueste gültige, ein erneuertes Zertifikat übernimmt also ab seinem Gültigkeitsbeginn. *Details* zeigt Inhaber, Aussteller, Seriennummer und SHA-256-Fingerabdruck eines Zertifikats, zum Beispiel zum Vergleich mit dem des Ausstellers. 60, 30, 14, 7 und 1 Tag vor dem Ablauf und einmal danach erhalten Administratoren (bzw. die Person) eine Benachrichtigung im Wiki und per E-Mail. Einstellungen:

```yaml
plugin_settings:
  signature.smime:
    mail_signing: true      # E-Mails signieren (Vorgabe)
    on_expired: unsigned    # oder hold: E-Mails eines Absenders ohne gültiges Zertifikat im Postausgang anhalten (Neuversuch alle 15 Minuten)
    personal: true          # persönliche Zertifikate erlauben
    seal_evidence: false    # Signatur-Nachweise zusätzlich mit dem Zertifikat der Organisation siegeln
    revocation_private: false  # Sperrlisten und OCSP-Server dürfen an internen Adressen liegen (eine Stelle in Ihrem Netz)
```

**Widerruf.** Ein Hintergrundjob (`signature.smime.revocation`, stündlich) fragt die Zertifizierungsstelle, ob ein Zertifikat widerrufen wurde: zuerst ihre Sperrliste (CRL), sonst ihren OCSP-Server, erneut, wenn die letzte Antwort abläuft, mindestens täglich. Es zählen nur Antworten, die die Ausstellerin signiert hat, und nur solange sie aktuell sind; alles andere ist *unbekannt* (nie *gültig*). Ein widerrufenes Zertifikat signiert nicht mehr (E-Mails und Siegel; mit `on_expired: hold` warten E-Mails seines Absenders), steht rot im Schlüssel-Inventar, und seine Besitzer erfahren es einmal. Scheitert eine spätere Prüfung, wird es dadurch nie wieder gültig. *Details → Jetzt prüfen* fragt sofort (API `POST /api/v1/x/signature.smime/certs/{id}/revocation`, CLI `ewiki smime revocation ID`). Die Adressen stammen aus den Zertifikaten, deshalb werden interne Adressen abgelehnt, solange `revocation_private` sie nicht erlaubt; Weiterleitungen sind begrenzt, und eine Liste darf höchstens `signature.smime.revocation_mb` groß sein (Experteneinstellung, Vorgabe 10 MB).

Signiert wird nach RFC 8551 (`multipart/signed`, CMS mit SHA-256, Zertifikatskette ohne Wurzel). Zertifikate der Organisation müssen eine Adresse enthalten, die das Wiki als Absender verwendet (`from` oder `allowed_from`); persönliche Zertifikate eine bestätigte Adresse der Person. Akzeptiert werden RSA ab 2048 Bit und ECDSA P-256/P-384/P-521 mit Verwendungszweck „E-Mail-Schutz“.

Absender: Workflow-E-Mails dürfen nur `from` oder Adressen aus `allowed_from` als Absender verwenden; andere gewünschte Absender werden als Antwortadresse (Reply-To) gesetzt, damit keine fremden Absender gefälscht werden und SPF/DMARC nicht scheitern.

**Zusammenfassungen von Beobachtungen.** Beobachtungen mit `frequency: daily` bzw. `weekly` werden einmal täglich um `digest_hour` Uhr bzw. wöchentlich am `digest_weekday` (0 = Sonntag, 1 = Montag …) verschickt, in der Zeitzone `digest_timezone` (IANA-Name, leer = Zeitzone des Servers). Sie ist auch die **Zeitzone des Wikis** für Uhrzeiten von Terminen in Seiten (Datum-Bausteine mit Uhrzeit). Standard: 7 Uhr, Montag. Auch die Datenbank zählt Tage in ihr („heute“ für Vertretungen, Fälligkeiten und Zeiträume), egal in welcher Zeitzone der Datenbankserver selbst läuft; eine Änderung erreicht alle Verbindungen innerhalb einer Stunde. Ein Parameter `timezone` in `database.url` hat Vorrang.

```yaml
mail:
  digest_hour: 7
  digest_weekday: 1
  digest_timezone: Europe/Vienna
```

Im Docker-Container werden beim ersten Start `EWIKI_MAIL_FROM`, `EWIKI_SMTP_HOST`, `EWIKI_SMTP_PORT`, `EWIKI_SMTP_SECURITY`, `EWIKI_SMTP_USER` und `EWIKI_SMTP_PASSWORD` übernommen (siehe `.env.example`).

### `cache`
Optionaler Cache für Gäste (nicht angemeldete Besucher). Einstellbar auch unter *Administration → Cache*.

```yaml
cache:
  enabled: false     # einschalten für öffentliche Wikis/Websites mit vielen Gästen
  ttl_seconds: 300   # Höchstalter eines Eintrags (0 = bis zur nächsten Änderung)
  max_entries: 5000  # 0 = unbegrenzt
  max_mb: 128        # Speicherobergrenze (0 = unbegrenzt)
```

Für Gäste werden die API-Antworten im Arbeitsspeicher gehalten. Beim Aufruf einer Seite bettet der Server die Daten ein, die diese Seite beim letzten Mal gebraucht hat. Die Seite erscheint dann mit **einer** Anfrage und ohne Datenbankzugriff. Angemeldete Personen sehen immer die aktuellen Daten.

**Jede Änderung leert den Cache**: Seiten, Kategorien, Menüs, Blöcke, Rechte, Benutzer und Gruppen, Einstellungen, Plugins, Übersetzungen, Termine. Grund sind Makros: Eine Seite kann Listen anderer Seiten, Termine oder Teammitglieder zeigen, darum wäre ein teilweises Leeren unsicher. Im Cluster und bei Änderungen über die Kommandozeile sorgt ein Zähler in der Datenbank (`cache_state`) dafür, dass alle Server ihren Cache innerhalb von 3 Sekunden leeren. Dieser Zähler wird unabhängig vom Besucheraufkommen abgefragt. `ttl_seconds` begrenzt zeitabhängige Inhalte wie „Nächste Termine“.

Kommandozeile: `ewiki cache status`, `ewiki cache clear`. API: `GET/DELETE /api/v1/admin/cache`.

### `secrets`

Wie Geheimnisse in der Datenbank gespeichert werden (Details: [Sicherheit](security.md#geheimnisse-in-der-datenbank)).

```yaml
secrets:
  mode: pq                     # plain (Vorgabe) | aes | pq
  key_file: secrets.key        # relativ zu config.yaml oder absolut
  password_env: EWIKI_SECRETS_PASSWORD   # optional: Passwort der Schlüsseldatei
  tpm: /dev/tpmrm0             # optional: Schlüsseldatei an das TPM binden (ewiki secrets tpm-wrap)
  key_store: openbao           # wo neue Schlüssel des Schlüsselspeichers entstehen: db-sealed (Vorgabe) | openbao | pkcs11
  pkcs11:                      # ein HSM über das Hilfsprogramm ewiki-pkcs11 (siehe Sicherheit, Schlüssel in einem HSM)
    socket: /run/ewiki-pkcs11/helper.sock
    helper_uid: 10002          # der Benutzer des Hilfsprogramms; das Wiki spricht nur mit ihm
  openbao:                     # die Transit-Engine von OpenBao oder Vault (siehe Sicherheit, Schlüsselspeicher)
    address: https://openbao.example.com:8200   # https; http nur zum eigenen Rechner
    mount: transit             # Vorgabe transit
    key_prefix: ewiki          # Namen der Schlüssel beginnen damit (ein Zufallsteil folgt)
    role_id: 1b2c…             # AppRole; die Secret-ID aus secret_id_env
    secret_id_env: EWIKI_OPENBAO_SECRET_ID
    # token_file: /run/openbao/token   # statt AppRole: eine Datei mit einem Token (wird neu gelesen, wenn er abgelehnt wird)
    # namespace: wiki          # optional
    # ca_cert: /etc/ewiki/openbao-ca.pem   # gilt, solange die Vertrauensliste leer ist (zum Start)
```

### `license`
Lizenzschlüssel der Organisation (siehe [LICENSING.md](../../../LICENSING.md)). Am einfachsten unter *Administration → Lizenz*
oder mit `ewiki license install KEY` einspielen; die Prüfung erfolgt offline. Mit einer gültigen Lizenz (Signatur in Ordnung, nicht abgelaufen) zeigt das Wiki das Siegel in der Fußzeile der Templates und in der Administration; `GET /api/v1/site` meldet dafür nur `licensed: true`, nichts weiter von der Lizenz. Für Name und Logos gilt [TRADEMARKS.de.md](../../../TRADEMARKS.de.md).

```yaml
license:
  key: EWL1.eyJpZCI6…   # oder ${EWIKI_LICENSE} mit dem Wert in .env
```

### `feeds`
Externe RSS/Atom-Feeds (Makro „Neuigkeiten aus mehreren Quellen“) und iCal-Abonnements (weitere Quellen eines Kalenders, Makro „Nächste Termine“) werden im Hintergrund alle 10 Minuten abgerufen und in der Datenbank zwischengespeichert; Seiten warten nie auf eine fremde Adresse. Höchstens 2 MB je Abruf, nur `http(s)`, Umleitungen nur auf öffentliche Adressen, Abrufe, die 30 Tage niemand mehr gebraucht hat, werden vergessen.

```yaml
feeds:
  allow_private: false  # true erlaubt Feeds und Kalender im internen Netz (10.x, 192.168.x, localhost …)
```

Das Karussell prüft zweistufig: `feeds.allow_private` in `config.yaml` legt fest, ob interne Adressen überhaupt erlaubt werden dürfen; die Einstellung *Feeds auf internen Adressen erlauben* jedes Karussells (*Administration → Inhalte → Elemente → Nach Typ → Karussell*, Dialog des Karussells) entscheidet, ob es diese Erlaubnis nutzt. Nur wenn beide an sind, ruft es interne Adressen ab. So kann niemand über die Oberfläche allein das interne Netz freigeben. Solange `config.yaml` interne Adressen sperrt, ist die Einstellung ausgegraut, und der Server lehnt das Einschalten ab, auch über die Element-API; eine schon eingeschaltete Einstellung bleibt und lässt sich ausschalten. Ist eine Adresse gesperrt, nennt die Fehlermeldung die Einstellung, die sie erlauben würde (gilt auch für Webhooks, HTTP-Makro, Workflows und Formulare).

### `lists`
Obergrenze für Listen aus Quellen (Makros Neuigkeiten, Blog, FAQ, Eigenschaften-Bericht …) und für Such- und Filterquellen. Bearbeitende wählen darunter beim Makro selbst die Höchstzahl und ob ab einer Anzahl seitenweise geblättert wird. Auch unter *Administration → Einstellungen → Listen*.

```yaml
lists:
  max_items: 0  # 0 = 1000; 50 bis 10000
```

### `demo`
| Schlüssel | Bedeutung | Standard |
|---|---|---|
| `rebuild_at` | die Demo jeden Tag zu dieser Uhrzeit des Servers neu aufbauen (`HH:MM`, 24 Stunden); alles, was darin geändert wurde, ist danach weg, das Besucher-Konto bleibt | `""` (nie) |

### `people`
Personenseiten und das Menü an Namen (*Administration → Einstellungen → Personen*). Wer Personen überhaupt öffnen darf, regelt das Recht *Personen öffnen* (`core.people.view`; standardmäßig alle angemeldeten Personen, zusammen mit den Regeln zum Finden von Personen: `core.users.list_all` oder die eigenen Gruppen mit `core.users.list_own`). Gäste sehen nie Personen.

```yaml
people:
  email_visibility: users    # users | permission | nobody
  email_hide_allowed: true   # Personen dürfen ihre eigene Adresse im Profil verbergen
  mention_display: masked    # masked | name
```

| Schlüssel | Bedeutung | Vorgabe |
|---|---|---|
| `email_visibility` | wer die E-Mail-Adresse auf Personenseiten, im Menü an Namen und in den Personen-Bausteinen sieht: `users` (alle Angemeldeten, die die Person öffnen dürfen), `permission` (nur mit *E-Mail-Adressen von Personen sehen*, `core.people.email`), `nobody`. Die Person sieht ihre eigene Adresse immer. Gezeigt wird nur die primäre bestätigte Adresse | `users` |
| `email_hide_allowed` | jede Person darf ihre eigene Adresse im Profil verbergen (*Meine E-Mail-Adresse verbergen*). Eine verborgene Adresse bleibt für alle anderen verborgen, auch für die Administration. Ausgeschaltet zählen frühere Entscheidungen nicht mehr | `true` |
| `mention_display` | was Lesende von `@name` in Seiten und Kommentaren sehen, wenn sie die Person nicht finden dürfen (Gäste, Personen außerhalb ihrer Gruppen): `masked` (`@na****`, die ersten zwei Zeichen) oder `name` (der Anzeigename, ohne Menü an Namen). Wer die Person finden darf, sieht immer den Anzeigenamen mit dem Menü. Ein Name, der keine Person ist, wird ebenso verdeckt | `masked` |

Team-Seiten sind davon nicht betroffen: Wer eine Team-Seite gestaltet, wählt dort die Felder (z. B. eine öffentliche Kontaktseite). Die Teilnehmerlisten von Terminen zeigen den Veranstaltern die Adressen wie bisher.

### `webhooks`
Webhooks selbst werden unter *Administration → Webhooks* (API `/api/v1/admin/webhooks`) angelegt. In `config.yaml` stehen nur:

```yaml
webhooks:
  allow_private: false  # true erlaubt Ziele im internen Netz (10.x, 192.168.x, localhost …)
  keep_days: 30         # zugestellte und fehlgeschlagene Zustellungen so lange aufbewahren
```

Formate: **Teams** (Adaptive Card; in Teams einen Workflow „Bei Empfang einer Teams-Webhookanforderung in einem Kanal posten“ anlegen), **Slack** (Incoming Webhook) und **JSON** für eigene Systeme:

```json
{"event": "element.update", "occurred_at": "2026-11-02T16:30:00Z", "site": "Intranet", "actor": "Anna Muster",
 "object": {"type": "element", "id": 12, "title": "Reisekosten", "url": "https://wiki.example.com/reisekosten"}, "data": {}}
```

Kopfzeilen: `X-Ewiki-Event`, `X-Ewiki-Delivery` und mit Signaturschlüssel `X-Ewiki-Signature: sha256=<HMAC-SHA256 des Inhalts>`. Ereignisse: `element.create|update|delete|move|restore|rollback`, `category.create|update|delete|move|restore`, `event.registration`, `event.registration_cancelled`, `event.occurrence_changed` (Daten: `occurrence`, `start`, `when`, `calendar`, `location`, `status`, `participant`), `comment.create` (Daten: `author`, `excerpt`, `reply`, `element_id`), `workflow.started`, `workflow.completed`, `workflow.cancelled` (Daten: `workflow`, `status`, `outcome`, `step`). Zustellungen laufen über eine Warteschlange; bei Fehlern wird nach 1, 5, 30 Minuten, 2 und 12 Stunden erneut versucht. Ziele im internen Netz sind ohne `allow_private` gesperrt (Schutz vor SSRF), Umleitungen nur innerhalb der Webhook-Adresse.

### `consent`
Die Frage nach der Zustimmung zu Cookies und zur Datenschutzerklärung (Vorgabe: aus). *Administration → Zustimmung*, `ewiki consent set` oder `PUT /api/v1/admin/consent` (Recht `core.settings.manage`, im Audit-Protokoll).

| Schlüssel | Bedeutung | Vorgabe |
|---|---|---|
| `cookies.enabled` | ein Banner fragt, welche Speicher über die notwendigen hinaus genutzt werden dürfen (*Alle akzeptieren*, *Nur notwendige*, eine Auswahl von Arten) | `false` |
| `cookies.required` | der Banner deckt die Seite ab, bis eine Wahl getroffen ist („nur notwendige“ ist auch eine Wahl) | `false` |
| `cookies.version` | eine höhere Version fragt alle neu | `1` |
| `cookies.text`, `cookies.page` | Text je Sprache; Seite mit der Cookie-Richtlinie | Standardtext, keine |
| `privacy.enabled` | angemeldete Personen stimmen der Datenschutzerklärung zu, bevor sie das Wiki nutzen | `false` |
| `privacy.page` | die Seite mit der Datenschutzerklärung (Pflicht; Lesende müssen sie sehen dürfen) | – |
| `privacy.version` | eine höhere Version fragt alle neu; Versionen sinken nie | `1` |
| `privacy.guests` | für Gäste: leer (nichts), `notice` (ein Hinweis mit Link) oder `required` | leer |
| `privacy.text` | Text je Sprache | Standardtext |
| `purposes.<id>.enabled` | nach der freiwilligen Einwilligung zu einem Zweck fragen, den ein Plugin angemeldet hat (z. B. Statistik mit Namen) | `false` |
| `purposes.<id>.version` | eine höhere Version fragt alle neu; Versionen sinken nie | `1` |
| `purposes.<id>.title`, `purposes.<id>.text` | Titel und Text je Sprache | die des Plugins |

Das Wiki selbst nutzt nur notwendige Speicher. Mit dem Cookie-Banner lädt die Art *Externe Medien* erlaubte Einbettungen ohne zweiten Klick; Plugins können Arten ergänzen. Die Wahl bei Cookies bleibt im Browser. Jede Zustimmung zur Datenschutzerklärung wird mit Person, Version und Zeitpunkt gespeichert (Nachweis: *Administration → Zustimmung*, `GET /api/v1/admin/consents`, CSV, Recht `core.audit.view`). Der Server setzt sie für Sitzungen im Browser durch: Bis dahin gehen nur die Website, Texte, die Seite mit der Erklärung, das Abmelden und die Zustimmung selbst (`403`, Code `consent_required`). API-Schlüssel werden nicht gestoppt (eine Person legt einen erst an, wenn sie zugestimmt hat); die Administration wird ebenfalls gefragt, aber nie ausgesperrt. Für Gäste wird „zwingend“ im Browser gespeichert und vom Server nicht durchgesetzt; das einfache HTML für Suchmaschinen bleibt.

**Einwilligungen zu Zwecken:** Plugins melden Zwecke an, für die sie die Einwilligung einer Person brauchen; *Administration → Zustimmung* zeigt sie (`GET /api/v1/admin/consent/purposes`). Ein eingeschalteter Zweck ist immer freiwillig: Angemeldete Personen werden einmal in einem Dialog mit *Zustimmen* und *Ablehnen* gefragt, beides gleich sichtbar, und ändern ihre Wahl jederzeit im Profil; Ablehnen sperrt nichts. Gäste werden im Cookie-Banner gefragt (dafür das Banner einschalten, sonst werden Gäste nie gefragt und gelten als nicht einverstanden); ihre Wahl bleibt im Browser, der die erteilten Zwecke im Kopf `X-Ewiki-Consent` mitschickt (kein Cookie, keine Kennung). Ein Plugin nutzt Daten für einen Zweck nur nach einer Einwilligung in der geltenden Version; eine neue Version fragt neu. Jede Wahl einer angemeldeten Person wird mit Version und Zeitpunkt gespeichert und kommt ins Audit-Protokoll (Nachweis je Zweck: `GET /api/v1/admin/consents?purpose=ID`, CSV). Ein eigener Titel und Text ersetzen die des Plugins; sagen Sie, was mit den Daten geschieht, wie lange und wer sie sieht. Solange ein Plugin ausgeschaltet ist, wird niemand nach seinen Zwecken gefragt, und die Seite zeigt sie nicht; ihre Einstellungen bleiben gespeichert. Beim Speichern bleiben die Einstellungen von Zwecken erhalten, die eine Anfrage nicht mitschickt.

### `maintenance`
Der Wartungsmodus: Alle außer der Administration können das Wiki nur lesen (`read_only`) oder gar nicht nutzen (`closed`). Geschaltet unter *Administration → Wartung*, mit `ewiki maintenance set` oder `PUT /api/v1/admin/maintenance` (nur Administratoren, im Audit-Protokoll).

| Schlüssel | Bedeutung | Vorgabe |
|---|---|---|
| `mode` | leer (aus), `read_only` oder `closed` | leer |
| `message` | der Text je Sprache (reiner Text, höchstens 2.000 Zeichen) | Standardtext |
| `until` | das erwartete Ende (RFC 3339); wird nur angezeigt, der Modus endet nicht von selbst | leer |
| `run_jobs` | Hintergrundaufgaben laufen während der Wartung weiter; ohne diese Wahl warten sie, damit sich die Datenbank nicht ändert | `false` |

„Nur lesen“ eignet sich für den Umzug des Servers: Das Wiki bleibt erreichbar, während die Daten kopiert werden, und nichts ändert sich mehr. Der Server lehnt jede Änderung anderer mit Status 503 ab (Code `maintenance`, mit `Retry-After`): Seiten, Dateien, Kommentare, Einstellungen, Live-Bearbeitung, SCIM, Dokumente der Office-Programme. Anmelden und Abmelden gehen immer, damit die Administration hineinkommt; Sitzungen werden weiter gespeichert. Ist das Wiki geschlossen, bekommen andere nur, was die Seite braucht, um das zu sagen und die Anmeldung zu zeigen; Gäste bekommen keinen Inhalt, auch nicht im einfachen HTML für Suchmaschinen.

### `plugin_settings`
Frei strukturierte Einstellungen je Plugin, z. B.

```yaml
plugin_settings:
  acme.kanban:
    columns: [todo, doing, done]
```

Plugins lesen sie über `Host.Settings()`. Setzen per CLI: `ewiki config set plugin_settings.acme.kanban.columns "[todo, done]"`.

Weitere Plugin-Einstellungen:

| Plugin | Schlüssel | Bedeutung |
|---|---|---|
| `search.external` | `engine`, `url`, `index`, `api_key`, `username`, `password` | externe Suchmaschine, siehe [plugins.md](plugins.md#externe-suchmaschine) |

Die Einstellungen der Anmeldeverfahren (`auth.ldap`, `auth.oidc`, `auth.shib`) sind in [authentication.md](authentication.md) beschrieben.

## Kommandozeile

```bash
ewiki config show                         # Datei anzeigen
ewiki config get auth.session_ttl         # der geltende Wert (Datei vor Datenbank; Geheimnisse maskiert)
ewiki config set retention.trash_days 60  # schreibt einen Festwert in die Datei
ewiki config set i18n.languages "[de, en, fr]"
ewiki config validate
ewiki config export settings.yaml         # Einstellungsdatei, siehe unten
ewiki config import settings.yaml         # zeigt, was sich ändern würde
ewiki config import settings.yaml --apply # ändert es
```

Ist die Datenbank nicht erreichbar, zeigt `config get` den Wert der Datei und sagt das dazu.

## Einstellungsdatei (Export und Import)

Die Einstellungen der Einstellungsseite lassen sich als Datei sichern oder in ein anderes Wiki übernehmen: *Administration → Einstellungen → Einstellungen exportieren und importieren*, `ewiki config export` / `ewiki config import` oder `GET /api/v1/admin/settings/export` und `POST /api/v1/admin/settings/import`.

- Die Einstellungsdatei ist eine eigene Datei (`kind: settings`), nie `config.yaml`. Sie wird nie von selbst gelesen; nur ein Import ändert die Einstellungen, einmal.
- Sie enthält die Einstellungen, die von der Vorgabe abweichen, aus den Abschnitten `ui`, `i18n`, `auth`, `retention`, `media`, `lists`, `people`, `mail`, `plugin_settings` und `plugins.catalog`, dazu die Anmeldeseite (`login`), die Experteneinstellungen (`limits`; importieren nur Administratoren der Instanz, weil sie für die ganze Instanz gelten) und die Einstellungen der Website-Templates (`template_settings`). Jeder Teil wird geprüft wie auf seiner eigenen Seite; würde ein Teil abgelehnt, ändert der Import nichts. Bilder eines Templates sind Dateien des Wikis: Eine Datei, die das andere Wiki nicht hat, wird abgelehnt.
- Geheimnisse stehen darin nur als Platzhalter (`********`). Beim Import behält das Wiki sein eigenes Geheimnis – aber nur, solange das Ziel des Geheimnisses (Server, Port, Adresse …) gleich bleibt; sonst wird der Import abgelehnt, und das Geheimnis muss neu eingegeben werden. Ein echtes Geheimnis in der Datei wird übernommen und in der Vorschau nur als *(new secret)* gezeigt.
- Werte, die `config.yaml` festlegt, werden weder exportiert noch importiert; der Import nennt sie, ebenso alles andere, was er auslässt.
- Der Import zeigt zuerst jede Änderung (Einstellung, jetzt, aus der Datei) und ändert nichts. Erst *Änderungen übernehmen* (oder `--apply`) ändert die Einstellungen, mit denselben Prüfungen wie die Einstellungsseite, und schreibt `settings.import` mit den geänderten Schlüsseln ins Audit-Protokoll. Einstellungen, die in der Datei fehlen, bleiben, wie sie sind.

Weitere Sites einer Instanz haben eigene Einstellungsdateien (`sites/<name>.yaml`), siehe [sites.md](sites.md).

### `limits` (Experteneinstellungen)

Technische Grenzwerte des Kerns und aller Plugins. Jeder hat eine Vorgabe und einen erlaubten Bereich; in `config.yaml` steht nur, was von der Vorgabe abweicht. Ändern unter **Administration → Experteneinstellungen** (alle Werte an einer Stelle, mit Erklärung, Vorgabe und Bereich; Änderungen stehen im Audit-Protokoll als `settings.limits`), mit `PUT /api/v1/admin/limits` oder direkt:

```yaml
limits:
  core.request.guest_kb: 128
  core.rate.user_per_second: 100
```

Die Grenzwerte gelten für die ganze Instanz; in weiteren Sites ändern sie nur Administratoren der Instanz. Plugins melden ihre eigenen Grenzwerte an (Schlüssel beginnt mit der Plugin-ID); sie erscheinen in derselben Liste.

| Schlüssel | Bedeutung | Vorgabe |
|---|---|---|
| `core.request.guest_kb` | größte Anfrage ohne Sitzung und ohne API-Key (Anmeldung, Anfragen von Gästen; Einsendungen von Formularen haben eine eigene Grenze) | 64 kB |
| `core.request.body_kb` | größte Anfrage angemeldeter Benutzer; Routen, die mehr brauchen, melden eine eigene Grenze an | 1024 kB |
| `core.request.content_kb` | Speichern von Seiten, Entwürfen, Vorlagen und Vorschauen | 4096 kB |
| `core.request.sso_kb` | Nachrichten von Identity Providern (SAML, OIDC) | 1024 kB |
| `core.request.import_mb` | Import von Kategorien und Übersetzungen | 64 MB |
| `core.import.file_mb` | größte Import-Datei (`.ewikiimport`) des vollen Imports | 4096 MB |
| `core.import.open_uploads` | gleichzeitig nicht abgeschlossene Uploads von Import-Dateien | 20 |
| `core.import.chunk_mb` | größter Teil beim Hochladen einer Import-Datei in Teilen | 16 MB |
| `core.import.line_kb` | größtes Objekt (Zeile) in einer Import-Datei | 8192 kB |
| `core.import.entries` | höchste Zahl der Einträge einer Import-Datei | 1000000 |
| `core.import.deliver_hours` | wie lange ein Importer eines Plugins eine Import-Datei liefern darf | 12 Stunden |
| `core.request.large_parallel` | Anfragen über 1 MB, die zugleich verarbeitet werden (Uploads werden durchgereicht und zählen nicht) | 4 |
| `core.request.count_ahead` | wie viele Einträge nach der aktuellen Seite Listen und Berichte zählen (Liste der Elemente, Abfrage der Eigenschaften); bei mehr zeigen sie „mehr als“ diese Zahl | 1000 |
| `core.ui.category_picker_all` | bis zu wie vielen Kategorien `GET /api/v1/categories/picker` ohne `parent` alle auflistet (zum Beispiel für den Menü-Editor); bei mehr listet es die oberen Ebenen und findet die anderen über eine Suche. Der Baum der Kategorie-Auswahl liest Ebene für Ebene und wird dadurch nicht begrenzt. | 2000 |
| `core.request.large_wait_s` | so lange wartet eine große Anfrage auf einen freien Platz, dann `503` (nichts gespeichert, wiederholbar) | 30 s |
| `core.rate.user_per_second`, `core.rate.user_burst` | Anfragen je Konto: Dauerrate und Vorrat für kurze Spitzen | 50 / 500 |
| `core.rate.guest_per_second`, `core.rate.guest_burst` | Anfragen je Adresse ohne Anmeldung (IPv6 je /64-Netz) | 20 / 200 |
| `core.rate.expensive_per_second`, `core.rate.expensive_burst` | zusätzlich für Suche, Vorschau, Export und Upload | 5 / 50 |
| `core.office.wopi_rate`, `core.office.wopi_burst` | Anfragen eines Office-Servers je Zugangsschlüssel (eine Person und ein Dokument) statt je Adresse; siehe [Office](office.md) | 20 / 200 |
| `core.auth.passkey_autofill_per_5min` | Passkey-Anfragen des Benutzernamen-Felds je Adresse in 5 Minuten (Anmeldeseite) | 600 |
| `core.auth.register_per_hour`, `core.auth.registrations_pending` | Registrierungen je Adresse in einer Stunde; gleichzeitig wartende Registrierungen | 10 / 10 000 |
| `core.auth.password_reset_per_hour` | „Passwort vergessen?“ je Absender-Adresse in einer Stunde | 10 |
| `core.people.views_per_hour` | Personenseiten und Menüs an Namen, die ein Konto in einer Stunde öffnen darf (Administration ohne Grenze); schützt Visitenkarten und E-Mail-Adressen davor, in großer Zahl gesammelt zu werden | 600 |
| `core.live.persons` | Personen, die eine Seite gleichzeitig gemeinsam bearbeiten | 50 |
| `core.live.connections_per_person` | Fenster oder Geräte einer Person an derselben Seite | 5 |
| `core.audit.search_days` | so weit reicht die Textsuche in den Vorher-/Nachher-Werten des Audit-Protokolls zurück, wenn kein Startdatum angegeben ist (mit Startdatum: jeder Zeitraum) | 90 Tage |
| `core.rollback.structure_changes` | Höchstzahl an Verschiebungen und Umsortierungen seit dem gewählten Zeitpunkt, die ein Zurücksetzen einer Kategorie mit Struktur rückgängig macht; bei mehr wird abgelehnt | 10.000 |
| `core.mail.limits_max` | wie viele Versandgrenzen die Administration festlegen darf (jede wird vor jeder E-Mail geprüft) | 100 |
| `core.watch.quiet_seconds` | wie lange eine sofortige Benachrichtigung nach der letzten Änderung eines Objekts wartet, damit mehrere Speichervorgänge eine E-Mail ergeben | 120 Sekunden |
| `core.reactions.per_person` | Plugin *Reaktionen*: verschiedene Emojis einer Person je Ziel | 10 |
| `core.comments.guest_per_hour` | Plugin *Kommentare*: Kommentare von Gästen je Netz (IPv4 /24, IPv6 /48) und Stunde, wo ihre Regeln das Kommentieren erlauben; sie warten immer auf eine Freigabe. 0: Gäste kommentieren nie | 5 |
| `content.forms.submit_mb` | Plugin *Formulare*: größte Einsendung mit allen Dateien, auch von Gästen. Jedes Formular nimmt höchstens die Dateien an, die seine Felder erlauben (Anzahl × Größe), diese Grenze deckelt alle Formulare | 200 MB |
| `workflow.process.trigger_per_hour` | Plugin *Workflow*: Starts eines Auslösers pro Stunde (Zeitplan, Änderung, Ereignis, eingehender Webhook); weitere Starts entfallen und werden im Editor angezeigt | 60 |
| `workflow.process.assignees` | Plugin *Workflow*: Einträge bei den Zuständigen eines Schritts (Personen, Gruppen, Rollen und die Person, die den Vorgang gestartet hat, zusammen; 1–200) | 20 |
| `core.audit.value_guest_bytes` | längster Wert im Audit-Protokoll bei Ereignissen ohne angemeldeten Benutzer | 1024 Bytes |
| `core.audit.value_bytes` | längster Vorher-/Nachher-Wert bei Ereignissen angemeldeter Benutzer | 65536 Bytes |
| `core.ui.wait_notice_s` | nach dieser Zeit ohne Antwort auf eine Änderung fragt die Oberfläche „weiter warten oder abbrechen“; die Eingabe bleibt in beiden Fällen erhalten. Arbeit, die ohnehin zu Ende läuft (Demo anlegen, neu aufbauen oder entfernen), zeigt nur einen Hinweis mit *OK*, der sich von selbst schließt, wenn sie fertig ist | 5 s |
| `core.ui.readability_kb` | so viel von einem Text prüft der Hinweis auf lange Sätze beim Schreiben; der Rest wird nicht geprüft, und der Hinweis sagt das | 512 KB |

Zu große Anfragen erhalten `413`, zu viele `429` mit `Retry-After`.

**Grenze je API-Schlüssel.** Jeder API-Schlüssel kann eine eigene Grenze in Anfragen pro Sekunde haben:

- Wer einen Schlüssel besitzt, kann ihn beim Anlegen (*Mein Profil*) oder mit `PUT /api/v1/me/api-keys/{id}/rate {"rate_per_second": 5}` **unterhalb** der Grenze des Kontos begrenzen. Der Schlüssel zählt weiter auch für das Konto: Mehrere Schlüssel vervielfachen das Kontingent nicht.
- Administratoren vergeben unter **Administration → Experteneinstellungen → API-Schlüssel** (oder `PUT /api/v1/admin/api-keys/{id}/rate`) ein **eigenes Kontingent**, das auch über der Grenze des Kontos liegen darf, etwa für Integrationen. Ein solcher Schlüssel zählt nicht mehr für das Konto; die Person selbst kann den Wert nicht ändern.
- `{"rate_per_second": null}` entfernt die eigene Grenze. Der Vorrat für kurze Spitzen folgt dem Verhältnis der Konten (Vorgabe: das Zehnfache der Rate). Änderungen stehen im Audit-Protokoll (`apikey.rate`).
