# REST-API

Die Weboberfläche nutzt ausschließlich diese API. Alles, was in der Oberfläche geht, geht damit auch per Skript oder über `ewiki api` (CLI).

- Basis: `/api/v1`, JSON (UTF-8). Plugin-Routen liegen unter `/api/v1/x/<plugin-id>/…`.
- Fehler: HTTP-Status plus `{"error": {"code": "not_found", "message": "…"}}`. Codes: `bad_request`, `unauthorized`, `invalid_credentials`, `forbidden`, `csrf`, `not_found`, `conflict`, `rate_limited`, `internal`. Die Meldung steht in der Sprache des Headers `Accept-Language` (erster Eintrag; Deutsch mit `de`), sonst auf Englisch; der Code ist in jeder Sprache gleich. Die Texte stehen in `internal/apperr/locales/<sprache>.json` (Schlüssel: das englische Format); `go test ./internal/apperr` prüft, dass jede Meldung des Codes einen Text hat.
- Mehrsprachige Felder sind Objekte `{"de": "…", "en": "…"}`.
- Berechtigungen als Bitmaske: 1 = Ansehen, 2 = Bearbeiten, 4 = Erstellen, 8 = Löschen/Verschieben, 16 = Berechtigungen verwalten.

## Authentifizierung

| Verfahren | Verwendung |
|---|---|
| Session-Cookie | `POST /api/v1/auth/login {"username","password"}` setzt `ewiki_session`. Schreibende Anfragen – auch die Anmeldung selbst und Anfragen von Gästen – brauchen den Header `X-Requested-With: ewiki` |
| API-Key | `Authorization: Bearer ewk_…` (unter *Mein Profil* erstellen) |
| SSH-Schlüssel | Challenge holen, mit `ssh-keygen -Y sign -n ewiki-login` signieren, das Token als `Authorization: Bearer …` senden (siehe `scripts/ewiki-ssh-login.sh`) |
| LDAP-Konten | wie lokale Konten über `POST /api/v1/auth/login` (auch für Skripte); weitere Faktoren danach über `/api/v1/auth/mfa/…` |
| SSO (OIDC/SAML) | nur im Browser: `/api/v1/auth/sso/<id>/start?next=/pfad`. Für Skripte danach einen API-Key oder SSH-Schlüssel anlegen |

```bash
KEY=ewk_...
curl -H "Authorization: Bearer $KEY" https://wiki.example.com/api/v1/categories?parent=0
curl -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
     -d '{"category_id": 3, "type": "core.html", "lang": "de", "title": "Neue Seite",
          "body": {"format": "markdown", "source": "# Hallo"}}' \
     https://wiki.example.com/api/v1/elements
```

### Anmeldung aus Skripten

Für Skripte ist ein API-Key der einfachste Weg. Wer stattdessen mit Benutzername und Passwort arbeitet, sendet bei **jeder schreibenden Anfrage ohne API-Key – auch bei der Anmeldung selbst – den Header `X-Requested-With: ewiki`**. Ohne ihn lautet die Antwort `403` mit `"code": "csrf"`. Der Header schützt Browser davor, dass fremde Seiten im Namen der Besucher Anfragen stellen oder sie in ein fremdes Konto einloggen; Skripte setzen ihn einfach mit.

```bash
WIKI=https://wiki.example.com
JAR=$(mktemp)            # Datei für das Sitzungs-Cookie

# 1. anmelden: das Cookie ewiki_session landet in $JAR
curl -sS -c "$JAR" -H 'X-Requested-With: ewiki' -H 'Content-Type: application/json' \
     -d '{"username": "anna", "password": "…"}' "$WIKI/api/v1/auth/login"

# 2. lesen: Cookie genügt
curl -sS -b "$JAR" "$WIKI/api/v1/auth/me"

# 3. schreiben: Cookie und Header
curl -sS -b "$JAR" -H 'X-Requested-With: ewiki' -H 'Content-Type: application/json' \
     -d '{"category_id": 3, "type": "core.html", "title": "Neue Seite",
          "body": {"format": "markdown", "source": "# Hallo"}}' "$WIKI/api/v1/elements"

# 4. abmelden
curl -sS -b "$JAR" -H 'X-Requested-With: ewiki' -X POST "$WIKI/api/v1/auth/logout"; rm -f "$JAR"
```

Dasselbe in Python:

```python
import requests

s = requests.Session()
s.headers["X-Requested-With"] = "ewiki"      # gilt für alle Anfragen der Sitzung
r = s.post("https://wiki.example.com/api/v1/auth/login", json={"username": "anna", "password": "…"})
r.raise_for_status()
print(s.get("https://wiki.example.com/api/v1/auth/me").json())
```

Verlangt das Konto einen zweiten Faktor, antwortet die Anmeldung mit `mfa_required` und einem Token für `/api/v1/auth/mfa/…`; für unbeaufsichtigte Skripte deshalb API-Key oder SSH-Schlüssel verwenden. Anfragen mit `Authorization: Bearer …` brauchen den Header nicht.

**Grenzen.** Zu viele Anfragen beantwortet das Wiki mit `429` und `Retry-After` (Sekunden), zu große mit `413`, bei kurzzeitiger Überlast mit `503` und `Retry-After`. In allen drei Fällen wurde nichts gespeichert; die Anfrage kann nach der genannten Zeit unverändert wiederholt werden. Ein API-Key kann eine eigene Grenze haben (`rate_per_second` beim Anlegen, siehe [Konfiguration](../admin/configuration.md#limits-experteneinstellungen)).

## Wichtige Abläufe

- **Seite speichern:** `PUT /api/v1/elements/{id}` mit `{"lang", "title", "body", "comment", "base_rev"}`. `base_rev` ist die Version, mit der der Editor begonnen hat (0 für eine neue Übersetzung). Wurde inzwischen eine andere Version gespeichert, kommt `409 conflict` zurück. Jede Speicherung erzeugt eine neue Version.
- **Übersetzung:** Speichern in einer anderen Sprache als `original_lang`. Der Status je Sprache steht in `translations` (`original`, `current`, `outdated`, `missing`), der Fortschritt in `translated_percent`. Fehlt eine Sprache, liefert `GET /elements/{id}?lang=xx` die Originalsprache mit `fallback: true`.
- **Inhalt eines Elements** (`body`) hängt vom Elementtyp ab, für `core.html` ist es `{"format": "html"|"markdown", "source": "…"}`. Seiten werden als Markdown gespeichert (HTML wird bereinigt und umgewandelt; was Markdown nicht ausdrücken kann, bleibt darin HTML); eigene Anker von Überschriften sind `## Titel {#anker}`, Größen von Bildern `![alt](src){width=400 height=300}`. `GET /elements/{id}?edit=1` liefert `body` (nur mit Bearbeitungsrecht), `html` ist immer die bereinigte Darstellung.
- **Neues Element mit seinen ersten Regeln:** `POST /api/v1/elements` (und `POST /api/v1/drafts/{id}/publish` für ein neues Element) nimmt `rules` (die ersten eigenen Regeln der Seite, in der Form von `POST /api/v1/elements/{id}/acl`; nur für wen dort Rechte vergeben darf, also die Kategorie verwaltet) und `instance_rules` (die ersten Rechte einer neuen Instanz, in der Form von `PUT /api/v1/elements/{id}/rights`; nur was der Ersteller vergeben darf). Sie werden geprüft, bevor etwas gespeichert wird, und mit dem Element in einer Transaktion gespeichert; eine geplante Veröffentlichung behält sie. Ohne sie gelten die Regeln der Kategorie, und der Ersteller einer Instanz verwaltet sie. Eine Regel in `instance_rules` für den Ersteller ersetzt diese Vorgabe.
- **Neue Kategorie mit ihren ersten Regeln:** `POST /api/v1/categories` nimmt `rules` (höchstens 100) in der Form der Regeln einer Kategorie: `{"subject_type", "subject_id" oder "subject_name", "permissions", "actions", "preset"}`. Sie werden wie jede Regel geprüft (niemand gibt mehr, als er hat; Gäste nur Lesen; kein Subjekt doppelt) und mit der Kategorie in einer Transaktion gespeichert. Ohne sie gehört eine oberste Kategorie nur ihrem Ersteller, und eine Unterkategorie übernimmt die Regeln von oben. Der Dialog *Neue Kategorie* gibt auf der obersten Ebene `{"subject_type": "authenticated", "permissions": 1}`, solange im Tab *Rechte* nichts geändert wird.
- **Zurücksetzen:** `POST /api/v1/categories/{id}/rollback {"at": "2026-10-01T12:00:00Z", "recursive": true, "structure": true}`; `structure` (nur mit `recursive`) macht seitdem erfolgte Verschiebungen und Umsortierungen rückgängig (neueste zuerst, mit den Prüfungen des normalen Verschiebens) und verschiebt seitdem angelegte Unterkategorien in den Papierkorb; Antwort `{categories, revisions, trashed, moved, categories_trashed}`, ein nicht mehr vorhandener früherer Platz gibt `409` und ändert nichts. Höchstzahl der Änderungen: Grenzwert `core.rollback.structure_changes`.
- **Dateien:** `POST /api/v1/files` (multipart, Feld `file`) liefert `{hash, name, mime, size}`. Ein Element `core.attachment` referenziert die Datei mit `{"file": {"hash": "…"}, "description": "…"}`. Heruntergeladen wird mit Rechteprüfung über `GET /api/v1/x/core.attachment/elements/{id}/file[?hash=…][&inline=1]`. Bilder sind zusätzlich unter `GET /api/v1/files/{hash}` abrufbar (für Bilder in Seiten und Entwürfen). Jede Datei, die eine Seite oder ein Entwurf zeigt (Baustein *Datei*, `::file{file=HASH name="…"}`), wird über `GET /api/v1/files/{hash}/download` heruntergeladen: nur von Personen, die eine solche Seite oder einen solchen Entwurf sehen dürfen oder die Datei hochgeladen haben, immer als Download, an einer streng vertraulichen Stelle nur mit dem Recht, dort zu verwalten (sonst `403`). Für Dateitypen, die das Wiki nicht selbst darstellt, kann ein SDK-Plugin eine Vorschau gemacht haben: `GET /api/v1/files/{hash}/preview-info` antwortet `{plugin, plugin_name, width, height, pages, src}` oder `404`, `GET /api/v1/files/{hash}/preview` liefert das Bild (PNG), beides nur mit den Rechten der Datei; in vertraulichen Inhalten trägt das Bild den Namen der ansehenden Person und die Uhrzeit.
- **Medien auflisten:** `GET /api/v1/media?category=ID&recursive=1&q=&type=&sort=&used_by=&limit=&offset=` liefert nur Dateien, die Sie sehen dürfen. `type`: `image`, `video`, `audio`, `pdf`, `document`; `sort`: `updated` (Vorgabe, neueste zuerst), `name`, `size` (größte zuerst), `type`; `used_by=ID`: nur die Dateien, die diese Seite zeigt oder die an sie angehängt sind (nur für eine Seite, die Sie sehen dürfen). Der Baustein *Anhänge* nutzt dieselbe Liste.
- **Alle Dateien aus allen Quellen:** `GET /api/v1/media/files?source=&category=ID&recursive=1&q=&type=&sort=&limit=&offset=` liefert `{files, more}`: jede gespeicherte Datei einmal, mit `places` (`kind`: `media`, `attachment`, `page`, `draft`, `template` oder die ID eines Plugins, z. B. `content.forms`, `workflow.process`; `id`, `title`, `url` der Stelle, `file` zum Ansehen oder Herunterladen dort, `view_only`). Es zählen nur Stellen, die Sie sehen dürfen; eine Datei ohne solche Stelle fehlt. `source` (mehrfach) begrenzt die Arten; `type` kennt zusätzlich `other`; `sort`: `updated` (Vorgabe: die neueste Stelle zuerst), `name`, `size`; jede Datei hat zudem `created_at` und `updated_at`. CLI: `ewiki media files`. Eine Stelle eines Plugins hat `label` (ein Schlüssel der Übersetzungen) oder `label_names` (ihren Namen je Sprache, bei SDK-Plugins). `GET /api/v1/media/sources` listet die Quellen von Plugins für den Filter (`sources`: `id`, `label` oder `label_names`; angemeldet). Dateien, die SDK-Plugins für die Website freigegeben haben, sind Stellen mit der ID des Plugins; `GET /api/v1/published-files/{id}` lädt eine herunter, wenn das Plugin sie Ihnen zeigt (sonst `404`). CLI: `ewiki media sources`, `ewiki media published ID`.
- **Datei an eine Seite anhängen:** `element_id` im Feld `meta` von `POST /api/v1/media` oder `PATCH /api/v1/media/{id}` mit `{"element_id": ID}` (`0` löst sie). Nur an eine Seite der Kategorie der Datei (sonst `400`) und nur mit dem Recht, die Seite zu bearbeiten (sonst `403`). Die Datei gehört dann zu den Dateien der Seite, auch wenn die Seite sie nicht zeigt, und wer die Seite lesen darf, sieht sie. Eine angehängte Datei wird nicht in eine andere Kategorie verschoben (`409`; zuerst lösen). Die Datei zeigt `element_id`.
- **Suche:** `GET /api/v1/search?q=wort&tags=a,b&lang=de` liefert `snippet` als HTML-escaped Text mit `<mark>`. Mit `category=ID` wird nur in dieser Kategorie und ihren Unterkategorien gesucht (`recursive=0`: nur in der Kategorie).
- **Suchmaschinen** (`site.seo`): `GET /robots.txt` und `GET /sitemap.xml` im Hauptverzeichnis der Website (keine API-Routen, keine Anmeldung) zeigen das Wiki so, wie ein Gast es sieht: Ein Wiki, in dem Gäste nichts sehen, antwortet mit `Disallow: /` und hat keine Sitemap (`404`). Die Sitemap nennt Kategorien und Seiten, die Gäste lesen dürfen (die neuesten `site.seo.sitemap_max`), nie verborgene, gelöschte oder archivierte; über `site.seo.sitemap_part` Adressen (höchstens 50.000) ist `/sitemap.xml` ein Verzeichnis der Teile `/sitemap.xml?part=1` … (ein Teil, den es nicht gibt: `404`); Seiten in mehreren Sprachen erhalten `xhtml:link`-Verweise mit `hreflang` (nur Sprachen, in denen die Seite geschrieben ist). Beide Dateien werden `site.seo.cache_seconds` lang behalten; eine Änderung der Einstellungen (`plugin_settings.site.seo`: `robots_disallow` ein Pfad je Zeile, `sitemap_off`) erstellt sie neu. `GET /api/v1/x/site.seo/status` (Recht `site.seo.manage`) liefert `guests`, `base_url`, `robots` (der Text wie jetzt), `sitemap`, `sitemap_entries`, `ignored`, `api_closed` und `api_closed_core` (Zeilen von `robots_disallow`, die kein Pfad sind und ausgelassen werden). `GET /api/v1/x/site.seo/elements/{id}/meta` (wer die Seite bearbeiten darf) und `GET`/`PUT /api/v1/x/site.seo/categories/{id}/meta` (wer die Kategorie verwalten darf) lesen und ändern die Einstellungen einer Seite oder Kategorie: `noindex`, `titles` und `descriptions` je Sprache (reiner Text in einer Zeile, höchstens 120 und 320 Zeichen; unbekannte Sprachen: `400`). Seiten speichern sie mit der Seite: `fields["site.seo"]` in `PUT /api/v1/elements/{id}`, in Entwürfen und beim Veröffentlichen. Sie ändern den Kopf der Seite für Gäste (Titel, Beschreibung, `<meta name="robots" content="noindex">` und den Header `X-Robots-Tag: noindex`, `<link rel="alternate" hreflang>` für die Sprachen, in denen die Seite geschrieben ist); nicht zu indexierende Seiten fehlen in der Sitemap. Plugins ändern den Kopf über `content.PageHeadHook` (`Host.Content.RegisterPageHeadHook`). **Eigene Weiterleitungen** (Recht `site.seo.manage`): `GET /api/v1/x/site.seo/redirects?q=&page=` (`items` mit `id`, `from`, `to`, `target_type` = `element`, `category`, `path` oder `url`, `status`, `hits`, `last_hit_at`; `total`; 100 je Seite), `POST …/redirects` mit `{from, to, status}` (`201`; `status` 301 oder 302, Vorgabe 301), `POST …/redirects/import` mit `{csv}` (Zeilen `from,to[,status]`, eine Kopfzeile `from,…` wird übersprungen; Antwort `{added, errors: [{line, error}]}`, bei einem Fehler wird nichts angelegt) und `DELETE …/redirects/{id}`. `from` ist ein Pfad der Website (nicht `/`, keine Adresse des Wikis selbst, nicht die Adresse einer Seite, die der Aufrufer sieht: `409`); `to` ist eine Seite (`/e/ID`, `/c/ID` oder ihr lesbarer Pfad: die Weiterleitung folgt Verschiebungen), ein anderer lokaler Pfad oder eine `http(s)`-Adresse der Website selbst oder eines Hosts aus `plugin_settings.site.seo.redirect_hosts`. Weiterleitungen zu einer anderen Weiterleitung werden abgelehnt (keine Ketten, keine Schleifen). Eine Adresse, die keine Seite ist (auch Namen mit Punkt, `/ueber-uns.html`), antwortet mit der Weiterleitung; ein Seitenziel wird nur Besuchern, die es sehen dürfen, mit seinem lesbaren Pfad genannt, sonst `/e/ID`. Plugins fügen Weiterleitungen über `content.Redirector` hinzu (`Host.Content.RegisterRedirector`). **Strukturierte Daten:** Der Kopf der Seiten für Gäste enthält JSON-LD von schema.org: `WebSite` (Name und Adresse) auf der Startseite, `BreadcrumbList` (die Kategorien über einer Seite, soweit Gäste sie sehen dürfen, und die Seite) auf anderen Seiten, `BlogPosting` (Titel, Beschreibung, Sprache, Adresse, Daten; kein Autor) für Beiträge, die über einen Blog angelegt wurden; Plugins fügen eigene Objekte über `PageHead.StructuredData` hinzu.
- **Statistik** (`site.stats`, standardmäßig aus): `POST /api/v1/x/site.stats/hit` mit `{"kind": "element"|"category", "id": N}` meldet eine gezeigte Seite (auch von Gästen; immer `204`, die Antwort verrät nichts); gezählt wird, wie die Statistik ihres Bereichs es sagt: ein Element vom Typ `site.stats` in ihrer Kategorie oder der nächsten Kategorie darüber (sonst das in der Kategorie Website, `0`), angelegt mit `POST /api/v1/elements` und dem Recht `site.stats.manage` (eines je Kategorie); sein Inhalt: `guests`, `users`: `count`, `consent` oder `off`; `readers`; `respect_gpc`; `count_bots`; `exclude_groups`; `count_downloads`, `count_referrer`, `count_device`, `count_lang`, `count_country`, `count_asn`, `count_search` (Suchbegriffe und Downloads aus der Medienbibliothek nur über die Statistik der ganzen Website), `count_city`, `count_browser`, `count_os`; `device_props`: `off`, `consent` (Vorgabe, nur nach der Einwilligung `site.stats.device`) oder `always`; `visits` (Einzelbesuche speichern, Vorgabe an), `visit_hours` (1, 6 oder 24), `visit_days` (1–3650, höchstens der Grenzwert `site.stats.visits_days`), `min_count` (seltener gesehene Werte werden nicht gezeigt, 0–1000, Vorgabe 3). Die Meldung kann `device` tragen (`screen`, `viewport` als `BxH`, `dpr`, `scheme`, `touch`, `motion`, `tz`); die Anwendung sendet das nur nach der Einwilligung, gespeichert wird es nur, wie `device_props` es erlaubt. `GET /api/v1/x/site.stats/props?dim=&days=&scope=site|category|element&id=&filter=merkmal:wert&format=json|csv` (mit `site.stats.view`): wie oft jeder Wert eines Merkmals (`referrer`, `country`, `city`, `asn`, `device`, `browser`, `browser_version`, `os`, `lang`, `screen`, `viewport`, `dpr`, `scheme`, `touch`, `motion`, `tz`) auf den Seiten des Bereichs vorkam, die man sehen darf; mit bis zu 5 `filter` aus den Einzelbesuchen (`source: visits`), sonst aus den Summen je Seite und Tag (`source: sums`); Werte, die seltener als `min_count`-mal vorkamen, fehlen (`hidden`). Wo keine Statistik gilt, zählt das Plugin nichts. Die eigenen Einstellungen `plugin_settings.site.stats` enthalten nur `geo_country`, `geo_asn` und `geo_city`: die Hashes hochgeladener Datenbanken der IP-Bereiche im Format MaxMind DB. `GET /api/v1/x/site.stats/instances?lang=` listet die Statistiken mit ihrer Kategorie auf (mit `site.stats.view` oder `site.stats.manage`, die, die man sehen darf); die Meldung kann `ref` (Domain einer anderen Website, von der man kam) und `lang` (Sprache der Oberfläche) tragen. `POST /api/v1/x/site.stats/searched` mit `{"query": "…", "results": N}` meldet eine Suche (immer `204`; gezählt nach denselben Regeln, nur als Summe je Tag), und nur, wenn die aufrufende Person die Seite sehen darf. Mit dem Recht `site.stats.view`: `GET /api/v1/x/site.stats/summary?days=` (`per_day` mit `guests` und `users`, `top`: die meistgelesenen Seiten, die die aufrufende Person sehen darf; `downloads`: ebenso die am meisten heruntergeladenen Datei-Elemente; `media_downloads`: die am meisten heruntergeladenen Dateien der Medienbibliothek, nach ihren eigenen Regeln; `dims`: die häufigsten Werte je Art, `referrer`, `device`, `lang`, `country`, `asn`, `search` und `search_none`; `geo`: welche Datenbanken der IP-Bereiche genutzt werden, Suchbegriffe erst ab 3 Suchen) und `GET /api/v1/x/site.stats/elements/{id}?days=`; mit `site.stats.readers`: `GET /api/v1/x/site.stats/elements/{id}/readers?days=` (Personen, die eingewilligt haben, soweit die aufrufende Person sie sehen darf). `GET /api/v1/x/site.stats/export?days=&lang=` liefert die Summen je Tag und Seite oder Kategorie als CSV (`day`, `kind`, `id`, `title`, `guests`, `signed_in`), nur von denen, die die aufrufende Person sehen darf, höchstens `site.stats.export_rows` Zeilen. `PUT /api/v1/x/site.stats/elements/{id}/public` mit `{"public": true}` zeigt die Zahlen der Statistik-Bausteine (`::stats`) der Seite allen Lesenden, `false` nimmt das zurück (braucht `site.stats.view` und das Recht, die Seite zu ändern; Audit `site.stats.public` / `site.stats.private`). `days` ist 1 bis 366 (Vorgabe 30).
- **Optionen platzierter Bausteine:** Jede Platzierung kann `options` tragen (Aussehen und Anzeige an ihrer Position). `GET /api/v1/block-options` (öffentlich) liefert das Schema: Gruppen, Optionen mit Art, Werten oder Bereich und ob ein Wert je Ansicht (`desktop`, `tablet`, `mobile`) möglich ist. Der Server prüft die Optionen bei `PUT /api/v1/placements/{level}`: unbekannte Optionen, Form und Bereich jedes Werts, Kontrast der Textfarbe auf ihrem Hintergrund (auch auf Verläufen und Bildern unter ihrer Überlagerung), Platz für Spalten in jeder Ansicht, eindeutige Anker; ein ausgeblendeter Baustein hat keine Optionen. CLI: `ewiki placement options`.
- **Templates aus Daten:** `GET /api/v1/x/core.template/designs` (öffentlich) liefert die verwendbaren Templates mit ihrem Design; das Wiki baut daraus seine Seiten. `GET …/limits` liefert die Grenzen (dieselbe Datei, mit der der Server prüft). Mit `core.template.design`: `GET …/templates` (`?deleted=1`: der Papierkorb), `GET …/templates/{key}` (mit `used_by`), `POST …/check` (Probleme eines Designs, nichts wird gespeichert), `POST …/templates` (`names` und `design` oder `copy_of`), `PUT …/templates/{key}` (`version` muss die geladene sein, sonst 409), `DELETE …/templates/{key}` (in den Papierkorb, nicht solange verwendet; `?purge=1` endgültig aus dem Papierkorb), `POST …/templates/{key}/restore`, `GET …/templates/{key}/versions`, `GET …/templates/{key}/export`, `POST …/templates/import`, `PUT …/templates/{key}/rights` (`edit_subjects`, `manage_subjects`: Personen, Gruppen, Rollen oder alle Angemeldeten, die dieses Template ändern oder verwalten dürfen; leere Listen: alle Gestaltenden; ein leeres `edit_subjects` mit Personen in `manage_subjects`: nur diese; Verwalten umfasst die Rechte, den Papierkorb und das eigene CSS; Administratoren dürfen immer; niemand kann sich selbst das Verwalten nehmen; die Antwort von `GET …/templates/{key}` hat `may` und `subject_names`). Schriften: `GET …/fonts`, `POST …/fonts` (`name`, `license` eine von `OFL-1.1`, `Apache-2.0`, `MIT`, `other` mit `license_note`, `confirm: true`, `files`: 1 bis 8 Dateien, je `data` (WOFF2, WOFF, TTF oder OTF als base64; eine Schrift, keine Sammlung), `weight` (`400` oder ein Bereich `100 900`) und `style` (`normal`, `italic`)), `DELETE …/fonts/{id}` (409, solange ein Template sie verwendet, auch im Papierkorb), `GET …/fonts/{id}/css` (ihre `@font-face`-Regeln) und `GET …/fonts/{id}/files/{n}` (öffentlich, solange ein Template außerhalb des Papierkorbs sie hat, wie die Designs; sonst nur für Gestaltende). Ein Design verwendet eine hochgeladene Schrift als `own-ID` in `tokens.font` oder `tokens.heading_font`. IDs sind `core.template/<key>`; sie werden wie andere Template-IDs verwendet (`ui.template`, das Template einer Kategorie, die Platzierungsebene `template`). CLI: `ewiki site-template …`.
- **Kategorie-Auswahl:** `GET /api/v1/categories/picker?around=&q=` liefert `{nodes, complete}` (Knoten wie `GET /api/v1/categories/tree`, mit `has_children`). Bis `core.ui.category_picker_all` (Experteneinstellung, 2000) Kategorien ist es der ganze Baum, den Sie sehen dürfen (`complete: true`). Darüber sind es die oberen zwei Ebenen und mit `around` der Weg zu dieser Kategorie mit den Geschwistern auf dem Weg; `q` (mindestens 2 Zeichen) findet Kategorien über einen Teil eines Titels (höchstens 200, mit den Kategorien darüber). Nur Kategorien, die Sie sehen dürfen. CLI: `ewiki category picker`. Der Baum der Auswahl liest Ebene für Ebene: `parent` (0 für die oberste Ebene) liefert die Kinder dieser Kategorie, die Sie sehen dürfen, `path` den Weg zu einer Kategorie (sie und die Kategorien darüber). Eine Ebene und eine Suche (`q`) kommen seitenweise: Bei `more: true` setzt die nächste Seite mit `after` gleich `next` fort, bis `more` fehlt; eine Suche nennt ihre Treffer in `matches` (die übrigen Knoten sind die Kategorien darüber).
- **Kategorieseite:** `GET /api/v1/categories/{id}/overview?lang=&page=&view=` liefert eine Seite der Übersicht einer Kategorie in ihrer Darstellung: `display` (`view`: `list`, `cards`, `tiles`, `tree`, `table`, `accordion`, `tabs`, `az`, `timeline`, `all`; `sort`: `manual`, `title`, `updated`, `created`; `page_size`, `subcategories`, `excerpt`; `columns`: bis zu 12 weitere Schlüssel der Tabelle, zum Beispiel Eigenschaften; `date`: `updated` oder `created` für die Zeitleiste), `items` (mit `excerpt` aus dem Textindex), `total`, `page`, `pages` und `category_titles`. `az` geht immer nach Titel, `timeline` nach ihrem Datum (neueste zuerst); `accordion`, `tabs` und `all` zeigen ganze Seiten, höchstens `core.categories.full` je Seite (Experteneinstellung). Nur Seiten, die Sie sehen dürfen; unsichtbare Seiten nur für Bearbeitende der Kategorie; mit `subcategories` auch die Seiten der Unterkategorien, die weder unsichtbar noch archiviert sind. Die Darstellung wird mit `PUT /api/v1/categories/{id}/settings` gesetzt (`display`; ohne: wie darüber) und gilt für die Unterkategorien weiter. CLI: `ewiki category overview ID`.
- **Vorlagen:** `GET /api/v1/templates?kind=page|block&type=&category=` (Vorgabe `page`); `POST /api/v1/templates` mit `kind: "block"` speichert eine Baustein-Vorlage (immer Markdown einer Seite, `type` wird `core.html`). Die Art einer Vorlage lässt sich nicht ändern; der Baustein *Seite aus Vorlage anlegen* nimmt nur Seitenvorlagen.
- **Geltungsbereich einer Platzierung für eine Kategorie:** Eine Platzierung der Ebene `category` gilt als Vorgabe nur auf der Seite der Kategorie selbst. `include_pages: true` nimmt die Seiten darin dazu, `include_subcategories: true` die Unterkategorien (ihre Seite; mit `include_pages` auch ihre Seiten). Andere Ebenen lehnen beides ab (`400`). `GET /api/v1/placements?category=&element=` lässt weg, was für diese Seite nicht gilt.
- **Platzierungen je Template:** Jede Platzierung gehört zu einem Template. `GET` und `PUT /api/v1/placements/{level}` nehmen `?template=` (eine dem Wiki bekannte ID, sonst `400`); ohne gilt das Template, das dort wirkt (bei einer Kategorie ihr eigenes oder geerbtes, bei einem Element das seiner Kategorie, sonst das der Website). `PUT` ersetzt nur die Platzierungen für dieses Template; die für andere Templates bleiben. `GET /api/v1/placements?template=` löst die Platzierungen dieses Templates auf. Die Kacheln des eigenen Dashboards (`dashboard-…` auf der Ebene `user`) gehören zu keinem Template. CLI: `ewiki placement show|set EBENE --target … --template …`. **Übernehmen beim Wechsel:** `POST /api/v1/placements/copy` mit `{"from": …, "to": …}` übernimmt die Platzierungen eines Templates auf allen Ebenen (ohne die Vorgaben des Templates selbst) für ein Template, das noch keine hat; sonst `409`, nichts wird überschrieben. Platzierungen an Positionen, die das neue Template nicht hat, bleiben weg; die Antwort nennt `copied` und `skipped`. Braucht das Recht, die Website anzuordnen (`core.settings.manage`). `GET /api/v1/admin/templates/usage` nennt je Template die Zahl seiner Platzierungen (`placements`). CLI: `ewiki placement copy`.
- **Inhalte nach Typ** (*Administration → Inhalte → Elemente*, Recht `core.elements.admin`): `GET /api/v1/admin/content` nennt jeden genutzten Typ einmal (`kind`: `element` oder `block`) mit der Zahl der Verwendungen, die Sie sehen dürfen (`uses`), und der übrigen (`hidden`). Verwendungen sind die Elemente eines Typs, die Instanzen eines Plugins und jede Platzierung. Ein platziertes Element (Standard-Element, Baustein, Menü, Karussell) zählt zu seinem Elementtyp. `GET /api/v1/admin/content/{type}?template=&q=&sort=name|place|template|position&limit=&offset=&lang=` listet die Verwendungen mit Namen und Ort (`category_path`, `level`, `target`, `target_path`, `template`, `position`), dazu `total` und `hidden`. `template` filtert die Platzierungen; Verwendungen ohne Template (Elemente, Instanzen) bleiben in der Liste. Sie sehen nur, was Sie im Wiki sehen dürfen: Elemente und Platzierungen auf Kategorien und Seiten mit Leserecht, persönliche Platzierungen nur die eigenen. CLI: `ewiki content types`, `ewiki content uses TYP`.
- **Standard-Bausteine eines Templates:** `GET /api/v1/admin/templates/wishes?template=ID` listet die Wünsche eines Templates (Manifest `template_wishes`: Bausteine ohne Inhalt und leere Instanzen an seinen Positionen) mit `plugin` und `state` (`done`, `todo`, `plugin_missing`, `plugin_off`, `position_missing`; `needs_category` für einen Inhaltsblock, `placed` für eine früher angelegte Instanz). `POST /api/v1/admin/templates/wishes {"template": …, "category_id": …}` legt die fehlenden leeren Instanzen an (Inhaltsblöcke in `category_id`, sonst werden sie ausgelassen) und platziert, was noch nicht platziert ist, auf der Ebene Website des Templates; bestehende Platzierungen bleiben, eine Instanz entsteht nur einmal (vermerkt je Template und Wunsch). Die Antwort nennt `created`, `placed` und `skipped`. Braucht `core.settings.manage`; jede Art prüft ihr eigenes Recht (`core.menu.edit`, `core.carousel.manage`, Seiten in der Kategorie anlegen). Ein Baustein ist nie die Seite seiner Kategorie (Standard-Element). CLI: `ewiki templates wishes`, `ewiki templates wishes-apply`.
- **Layout je Elementtyp:** Die Ebene `type` (Ziel: die ID des Elementtyps, zum Beispiel `content.blog`; braucht `core.settings.manage`) ordnet die Positionen der Seiten dieses Typs (`element-…`). Sie gilt nach der Website und vor den Kategorien; `GET /api/v1/placements?element=ID` liefert sie nur für eine Seite, die Sie sehen dürfen. CLI: `ewiki placement set type --query target=content.blog`. Die Teile einer Elementseite (`GET /api/v1/site`, `element_parts`) stehen nur an Positionen einer Seite; im Layout eines Typs nur die Teile dieses Typs (sonst `400`).
- **Seite aus anderer Kategorie:** Eine Elementansicht (`GET /api/v1/elements/{id}`) eines Typs, der `content.Reference` erfüllt (`content.category.page`, Inhalt `{"element_id": ID}`), zeigt das Original: `title` und `html` sind die des Originals, `source` nennt es (`id`, `category_id`, `type`, die eigenen `permissions` dort, `url`). Geladen wird es mit den Rechten der lesenden Person; ohne Leserecht fehlen `source`, Titel und Inhalt des Originals. Beim Speichern muss das Original eine Seite sein, die Sie sehen dürfen, kein Baustein und kein weiterer Verweis (`400`). Verweise stehen nicht im Suchindex.
- **Startseite einer Kategorie und Standard-Elemente:** Die Startseite einer Kategorie wird mit der Ebene `category` platziert (ohne `include_pages` und `include_subcategories` gilt eine Platzierung nur dort), mit den Positionen einer Seite (`element-header`, `element-toolbar`, `element-content`, `element-aside`, `element-footer` und den weiteren, die das Template mitbringt). Ein Standard-Element ist der Baustein `core.category.element/<Element-ID>` auf dieser Ebene: nur an den Positionen einer Seite, nie mit `include_pages` oder `include_subcategories`, nur Elemente dieser Kategorie, die Sie sehen dürfen, höchstens `core.categories.featured` (Experteneinstellung). Das erste im Inhalt (`element-content`) gibt der Startseite ihren Titel. Verschoben oder in den Papierkorb gelegt, verschwindet ein Element von der Startseite (in derselben Transaktion). `GET /api/v1/categories/{id}/start-page` nennt die Standard-Elemente im Inhalt (`elements`, in ihrer Reihenfolge, nur die sichtbaren), das Template (`template`) und ob Sie sie ändern dürfen (`manage`). `PUT /api/v1/categories/{id}/start-page/{element}` mit `{"shown": true|false}` ist das Kästchen *Auf der Kategorie-Startseite anzeigen*: Es platziert das Element im Inhalt, nur für die Kategorie selbst und hinter den anderen, oder entfernt genau diese Platzierung; nie doppelt; Platzierungen an anderen Positionen bleiben; braucht *Verwalten*. CLI: `ewiki category start-page show ID`, `ewiki category start-page set ID ELEMENT`. `GET /api/v1/elements/batch?ids=1,2,3&lang=` (höchstens der größere Wert von `core.categories.featured` und `core.categories.full`) lädt mehrere Seiten auf einmal (wie `GET /elements/{id}`); Seiten, die Sie nicht sehen dürfen, fehlen. CLI: `ewiki element batch --query ids=1,2`.
- **Import aus anderen Systemen** (Recht `core.import.run`): Eine Import-Datei (`.ewikiimport`, geschrieben vom Import-Hilfsprogramm) wird in Teilen hochgeladen. `POST /api/v1/admin/imports` mit `{"name", "bytes", "sha256"}` beginnt (`201`, `state: uploading`, `chunk_bytes`: der größte Teil, Grenzwert `core.import.chunk_mb`). Danach sendet `PUT /api/v1/admin/imports/{id}/data?offset=N` jeden Teil als rohen Inhalt, der Reihe nach. Ein Teil, der nicht am erreichten Stand beginnt, bekommt `409` mit der Position (`received` in `GET /api/v1/admin/imports/{id}`); dort geht es weiter. Nach dem letzten Teil vergleicht das Wiki die SHA-256-Prüfsumme der ganzen Datei mit der angegebenen (`state: refused`, wenn sie abweicht) und reiht die Prüfung ein (`queued`). Administratoren der Instanz können stattdessen eine Datei auf dem Server nennen: `POST /api/v1/admin/imports/path` mit `{"path", "sha256"}`, der Pfad relativ zu `import.dir` aus `config.yaml` (ein Pfad außerhalb, auch über einen symbolischen Link: `400`; ohne `import.dir`: `403`). Das Wiki liest diese Datei nur. Die Prüfung (Job `core.import.check`) liest die ganze Datei einmal und schreibt nichts: Zip und Manifest, jede Zeile gegen das Schema ihrer Art, jeden Verweis, jeden Inhalt so, wie das Wiki ihn speichern würde, jede Datei gegen ihre Prüfsumme und die Prüfung für Uploads. `GET /api/v1/admin/imports/{id}` hat dann `state` `checked` oder `refused`, `progress` (Promille), `manifest` und `report` (`counts`, `losses` laut Import-Hilfsprogramm, `problems` mit `line`, `ref`, `code`, `detail`, höchstens 500, `more`, `questions`; eine Datei, die nicht wie im Format aufgebaut ist, hat das eine Problem `structure` mit dem ersten Fehler). `POST …/{id}/check` prüft erneut; `DELETE …/{id}` entfernt den Lauf und seine hochgeladene Datei (eine Datei auf dem Server bleibt; nicht während der Prüfung: `409`). Audit: `import.upload`, `import.path`, `import.check`, `import.recheck`, `import.delete`. CLI: `ewiki import upload DATEI --sha256 SUMME`, `ewiki import resume LAUF-ID DATEI`, `ewiki import list|get|check|delete|path`. Schreiben (Schritte 2 und 3 des Imports): `PUT …/{id}/answers` speichert die Antworten auf die Fragen: `target` (die Kategorie, in die der Import geht, `0`: die oberste Ebene; nötig), `drafts`, `trash` (übernehmen), `gaps` (den Rest schreiben, obwohl dem Wiki etwas fehlt, das die Datei braucht), `inline_resolved` (auch erledigte Kommentare zu einer Textstelle), `skip_marks` (Beobachtungen, Favoriten und „Gefällt mir“ der Personen weglassen), `skip_calendars` (Kalender und Termine weglassen), `calendar_subscriptions` (Abonnements von Adressen außerhalb übernehmen; Vorgabe aus), `show_fields` (Namen von Feldern, die die Quelle nicht angezeigt hat und die allen gezeigt werden; die anderen bleiben für die Bearbeitenden ihrer Seite), `permissions` (`target`, Vorgabe: Es gelten die Rechte des Ziels; `source`: die Rechte der Quelle, nur soweit die importierende Person sie vergeben darf, nie mehr als in der Quelle; eine Kategorie bekommt die Regeln der Quelle, eine Seite nur, wenn die Quelle sie eingeschränkt hat), `accept` (je `ref` eines Elements `{"change", "policy"}`: trotz Ablehnung im Testlauf importieren), `accept_all` (dasselbe für alle), `override_reason`. Eine geänderte Antwort setzt einen getesteten Lauf auf `checked` zurück. `POST …/{id}/test` reiht den Testlauf ein (`test_queued`, `testing`, `tested`): Er geht alle Prüfungen des Schreibens mit den Rechten der Person durch, die ihn gestartet hat, und schreibt nichts. `POST …/{id}/write` schreibt nach einem Testlauf (`write_queued`, `writing`, `written` oder `write_failed`; vor dem Testlauf: `409`); erneut gestartet, geht es weiter und nichts wird doppelt geschrieben. Beides läuft im Job `core.import.write`. `result` hat dann `counts` (`group`: angelegt, `group_existing`: über den Namen zugeordnet, `category`, `element`, `draft`, `trash`, `revision`, `file`, `file_version`, `comment`, `watch`, `favorite`, `like`, `rules`, `link`, `property`, `property_hidden`, `template`, `redirect`, `calendar`, `calendar_subscription`, `event`, `event_occurrence`), `later` (Arten, die dieses Wiki noch nicht schreibt), `left` (nicht übernommene Beobachtungen, Favoriten und „Gefällt mir“, gezählt nach Art und Grund (`kind.reason`): `answer`, `no_account`, `no_view`, `no_target`, `refused`; `property.empty` für Eigenschaften ohne Wert), `property_types` (der für jeden Schlüssel gefundene Typ), `hidden_fields` (die Felder, die die Quelle nicht angezeigt hat, mit der Zahl ihrer Werte), `people` (`matched`, `unmatched` mit Namen, `more`), `skipped` und `refused` (je mit `line`, `ref`, `kind`, `title`, `code`, `detail`; Codes: `answer_drafts`, `answer_trash`, `answer_permissions`, `subject`, `ambiguous`, `members`, `answer_inline`, `parent`, `personal`, `changed`, `policy`, `rights`, `invalid`, `no_target`), `review` (nach dem Schreiben: was sich jemand ansehen sollte, je mit `ref`, `kind`, `code`, `detail` und `target`, dem Element; Codes `link_missing` mit der Adresse, `query_incomplete` mit der Frage, `placeholder`, `scheduled` mit dem Datum, für das ein Beitrag in der Quelle geplant war: er kommt als Entwurf und wird nicht von selbst veröffentlicht), `more`. Nach allen Zeilen setzt das Schreiben die Adressen des Wikis an die Stelle derer der Import-Datei, in jeder Version, jedem Kommentar, jeder Beschreibung eines Termins (auch eines geänderten Vorkommens) und jedem Parameter eines Bausteins, die der Lauf geschrieben hat (`link` zählt sie); eine Liste, deren Quellen alle nicht importiert wurden, wird ein Platzhalter. `changed` (die Bereinigung des Wikis würde die Seite ändern) lässt sich annehmen: Die Seite wird in der bereinigten Fassung geschrieben. `policy` (eine Inhaltsrichtlinie lehnt sie ab) können Administratoren mit einem Grund übergehen, wie beim Speichern. Die anderen lassen sich nicht übergehen. Eine Datei mit fehlerhaftem Aufbau wird nie geschrieben. Personen der Datei werden über den Benutzernamen oder eine bestätigte E-Mail-Adresse zugeordnet; eine Version einer Person ohne Konto zeigt den Namen aus der Quelle und wird der Person zugeordnet, die die Zielkategorie angelegt hat (auf der obersten Ebene: wer importiert). Versionen behalten Autor und Zeit; importierte Versionen werden `core.import.keep_days` Tage lang nicht ausgedünnt und nicht wegen ihres Alters gelöscht. Ein Import sendet keine Benachrichtigungen, Webhooks oder E-Mails. Audit: `import.answers`, `import.test`, `import.write`, `import.written`, `element.import`, `category.import`, `draft.import`, `acl.import`, `element.acl.import`, `media.import`, `comment.import`, `element.properties_import`, `template.import`, `redirect.import`. CLI: `ewiki import answers|test|write LAUF-ID`. **Alte Kennungen:** Eine Zeile `redirect` ohne Pfad bewahrt Nummer, Bereichsschlüssel und Titel der Quelle auf (`old_id` in `counts` von `result`), für ihr Quellsystem (`system` in `source` des Manifests); die Formen alter Adressen in `addresses` des Manifests führen dann zur importierten Seite oder Kategorie (`301`; den lesbaren Pfad nur für alle, die sie sehen dürfen, sonst den dauerhaften Link `/e/ID` oder `/c/ID`; ein Titel zweier Seiten führt nirgends hin). `GET /api/v1/admin/imports/old-ids` listet sie je Quellsystem (`systems`: `system`, `elements`, `categories`, `addresses`, `first`, `last`); `DELETE /api/v1/admin/imports/old-ids/{system}` löscht die eines Systems und seine Formen (`{"deleted": N}`; keine: `404`); die alten Adressen führen dann nirgends mehr hin, ein späteres Schreiben eines Laufs bewahrt sie erneut auf. Audit: `import.old_ids.delete`. CLI: `ewiki import old-ids`, `ewiki import old-ids-delete SYSTEM`. **Namen ohne Konto** (Entscheidung vom 29.12.2026): `GET /api/v1/admin/imports/names?q=&after=` listet die Namen von Autorinnen und Autoren aus Importen, zu denen kein Konto passte (`names`: `name`, `counts` mit `revisions` und den Einträgen von Plugins wie `comments`, `runs`, aus denen sie stammen, `suggestions`: aktive Konten gleichen Namens; je 50, `after` ist der letzte Name der Seite, `more`). `POST /api/v1/admin/imports/names/assign` mit `{"name", "user_id"}` gibt den Versionen und Kommentaren des Namens das Konto, in einer Transaktion. Eine Seite, deren neueste Version dazugehört, zeigt das Konto unter „geändert von“. Das Wiki ordnet nie von selbst zu, und niemand wird benachrichtigt (keine Einträge mehr: `404`; ein unbekanntes oder gesperrtes Konto: `400`). `GET /api/v1/admin/imports/names/assigned?q=&before=` listet die Zuordnungen, die neuesten zuerst. `DELETE /api/v1/admin/imports/names/assigned/{id}` hebt eine auf: Ihre noch bestehenden Einträge zeigen wieder den Namen und stehen wieder bei der Person von vorher (`{"counts"}`; ein beteiligtes Plugin ist ausgeschaltet: `409`). Ein gelöschtes Konto nimmt seine Zuordnungen mit. Audit: `import.author_assign`, `import.author_unassign`. CLI: `ewiki import names`, `ewiki import name-assign NAME --user_id ID`, `ewiki import names-assigned`, `ewiki import name-unassign ID`. **Rückgängig** (Entscheidung vom 22.12.2026): `GET …/{id}/undo` nennt, was das Rückgängigmachen eines geschriebenen Laufs entfernt (`categories`: seine obersten Kategorien, `elements`, `drafts`, `files`, `comments` darin, `templates`, `redirects`, `groups`, `old_ids`), und was sich seit dem Schreiben geändert hat (`changed`, höchstens 50, je mit `kind`, `id`, `title`, `what`: `version`, `draft`, `added`, `edited`, `deleted`, `settings`, `rules`, `used`, und `at`). `POST …/{id}/undo` macht den Lauf rückgängig, solange `changed` leer ist (sonst `409`; nur `written`, `write_failed` und ein unterbrochenes `undoing`, sonst `409`): Die obersten Kategorien kommen mit allem darin in den Papierkorb, Vorlagen, Weiterleitungen (braucht das Plugin `site.seo`), alte Kennungen und die vom Lauf angelegten Gruppen werden gelöscht, jeweils mit ihrem Inhalt im Audit-Protokoll; der Lauf wird `undone` und lässt sich erneut testen und schreiben. Reaktionen, Beobachtungen und Favoriten zählen nicht als Bearbeitung. Audit: `import.undo`, `import.undone`, `import.undo.template`, `import.undo.group`, `import.undo.old_ids`, `redirect.import_undo`, `category.trash`. CLI: `ewiki import undo-preview LAUF-ID`, `ewiki import undo LAUF-ID`. **Bericht zum Herunterladen** (Entscheidung vom 22.12.2026): `GET …/{id}/report?format=csv|pdf&lang=de` liefert alles, was das Ergebnis zeigt (Inhalt der Datei, Probleme der Prüfung, Geschriebenes, noch nicht Importiertes, nicht Übernommenes, Personen, Abgelehntes, Ausgelassenes, zum Ansehen, mit Links), als Datei; Texte der Datei werden in der CSV nie zu Formeln. CLI: `ewiki import report LAUF-ID --format csv > bericht.csv`. Endet ein Schreiben (`written` oder `write_failed`), bekommt die Person, die es gestartet hat, eine Benachrichtigung (Art `import_done`) mit dem Link zum Bericht. **Aus einem Plugin** (Entscheidung vom 29.12.2026): `GET /api/v1/admin/imports/importers` listet die Importer von SDK-Plugins (`importers`: `plugin`, `name`, `label`, `description`). `GET …/importers/{plugin}/{name}` liefert das Formular eines Importers (`form`: das JSON-Schema, `params`: seine Felder, `covered` und `not_covered`: was er abdeckt und was nicht). `POST …/importers/{plugin}/{name}` mit `{"answers": {"feld": "text", …}}` prüft die Antworten gegen das Formular und startet die Lieferung (`201`, `state: delivering`, `delivery`: Plugin, Importer, Warnungen). Das Wiki baut die Datei aus den Zeilen, Dateien und dem Manifest, die das Plugin sendet. Es prüft jeden Teil (eine Zeile einer bekannten Art in der richtigen Reihenfolge, kein unbekanntes Feld, die SHA-256 jeder Datei, die Grenzen einer Import-Datei) und reiht den Probelauf ein (`queued`), oder es beendet den Lauf als `failed` mit dem Grund. Die Antworten bleiben nur, solange das Plugin liefert; sie werden nie gespeichert und stehen nie im Audit-Protokoll. Eine durch einen Neustart beendete Lieferung wird `failed` (neu starten). Eine Lieferung dauert höchstens `core.import.deliver_hours`. Audit: `import.plugin`, `import.delivered`. CLI: `ewiki import importers`, `ewiki import importer PLUGIN NAME`, `ewiki import plugin PLUGIN NAME --answers JSON`.
- **Zustand des Wikis:** `GET /api/v1/admin/status` (nur für Administratoren) liefert `version`, `updates_available` und `updates_checked_at` aus der letzten Prüfung (ohne Anfrage an GitHub), `mail_failed` und `mail_queued`, `queue_pending` und `queue_oldest` der Warteschlange für Änderungen, `login_failed_24h`, `audit_forward_errors`, `plugins_inactive` (eingeschaltet, aber nicht aktiv), `placements_missing` (Bausteine an Positionen, die ihr Template nicht hat; sie werden nicht angezeigt), `restart_pending`, `build_failed`, `license_level` und `database_level` (`ok`, `info`, `warning`, `error`). Dazu die Teile der Übersicht der Administration, jeweils nur mit dem Recht der passenden Seite: `updates` (nur mit `core.plugins.manage` und für Administratoren der ganzen Instanz: `core` aus der letzten Prüfung mit `security` und `security_notes`, `install` mit `kind` `docker`/`systemd`/leer, `image`, `origin` `published`/`self-built`, `dir` und `commands`, je `kind` und `lines`; unter Docker `timer` mit dem geprüften Zustand des Update-Helfers `scripts/update-docker.sh` – `mode`, `next_run`, `window_minutes`, `last_run`, `last_result`, `last_version`, `updated_at`, `fresh` – oder `null`, und `timer_error` `unreadable`, wenn seine Datei die Prüfung nicht besteht), `plugins` (`total`, `enabled`, `active`, `in_process`; `core.plugins.manage`), `users` (`active`, `disabled`, `invited`, `directory` mit dem letzten Lauf je Verzeichnis; `core.users.manage`), `security` (`providers` mit der Zahl nötiger Faktoren, `factors`; `core.settings.manage`) und `license` (wie `GET /api/v1/admin/license`; `core.license.manage`). Die Befehle führt das Wiki nie selbst aus. CLI: `ewiki status`.
- **Neue Einsendungen:** `GET /api/v1/x/content.forms/submissions/recent?limit=8` listet die Formulare mit Einsendungen der letzten 90 Tage, deren Einsendungen Sie sehen dürfen (`element_id`, `titles`, `last`, `unseen`), neueste zuerst. CLI: `ewiki form recent`.
- **Benachrichtigungen:** `GET /api/v1/me/inbox` listet Ihre eigenen Benachrichtigungen, die neueste zuerst: `items`, `unread` (Zahl aller ungelesenen) und `more` (es gibt ältere). Abfrageparameter: `limit` (1–200, Vorgabe 30), `before` (ID einer Benachrichtigung: nur ältere; eine ID, die nicht Ihnen gehört, ergibt eine leere Liste) und `unread=1` (nur ungelesene). Jeder Eintrag hat `id`, `kind`, `title`, `body`, `link`, `actor` (Anzeigename), `actor_id` (nur, wenn Sie diese Person öffnen dürfen), `created_at`, `read_at` und `popup`. CLI: `ewiki inbox list [--limit N] [--before ID] [--unread] --as USER`.
- **Pop-up-Benachrichtigungen:** `GET /api/v1/me/inbox/popups` listet Ihre eigenen ungelesenen Benachrichtigungen, die als Pop-up markiert sind, die älteste zuerst, höchstens `core.notify.popups` (Experteneinstellung); jede mit `id`, `title`, `body` (reiner Text, höchstens 200 und 2.000 Zeichen), `link` und `popup`. Die Oberfläche zeigt jede einmal als Dialog und markiert sie mit `POST /api/v1/me/inbox/read` als gelesen. Pop-ups entstehen im Kern und in Plugins (`notify.Message` mit `Popup`, zum Beispiel der Workflow-Schritt *Nachricht* mit `"popup": true`), nie über die API für andere Personen. CLI: `ewiki me inbox popups`.
- **Zuletzt geändert:** `GET /api/v1/recent?limit=10&category=ID` listet zuletzt geänderte Seiten, `?by=me` die zuletzt von Ihnen bearbeiteten (neueste eigene Version zuerst); immer nur, was Sie sehen dürfen.
- **Link-Vorschauen:** `GET /api/v1/link-previews?element=ID&url=…` (angemeldet) liefert `{"preview": {title, description, status}}` für eine Adresse in einem Baustein `link-preview`, der sie nur Berechtigten zeigt. Das Plugin liest sie mit Ihrer eigenen Verbindung; `null` ohne Verbindung, ohne Plugin für die Adresse oder wenn es nicht antwortet. Nur für Seiten, die Sie sehen dürfen (sonst `404`); höchstens 60 in der Minute (`429`).
- **Editor-Befehle:** `GET /api/v1/editor/commands` (angemeldet) liefert die Befehle von SDK-Plugins für das Menü „/“ (`plugin`, `name`, `labels`, `params`). `POST /api/v1/editor/commands/{plugin}/{name}` mit `{"element": ID oder 0, "selection": "…", "params": {…}}` führt einen aus und liefert `{"markdown": "…"}` zum Einfügen; gespeichert wird nichts. Das Formular wird gegen das Schema des Befehls geprüft (`400`); nur auf Seiten, die Sie bearbeiten dürfen; unbekannte Befehle `404`; höchstens 30 in der Minute (`429`).
- **Exporte in Formate von Erweiterungen:** `GET /api/v1/exports/formats` listet die Formate (`plugin`, `exporter`, `label`, `description`, `options`). `POST /api/v1/exports` mit `{"plugin", "exporter", "objects": [{"kind": "element"|"category", "id"}], "recursive", "options", "lang"}` fordert einen Export an (`202` mit `id`); jedes Element muss für Sie sichtbar sein (sonst `404`), die Optionen müssen zum Schema passen (sonst `400`), höchstens 50 Objekte und `core.plugins.sdk_exports_per_day` Exporte je Tag (sonst `429`). `GET /api/v1/me/exports` listet Ihre Exporte mit `status` (`pending`, `running`, `done`, `failed`), `GET /api/v1/me/exports/{id}/file` lädt einen fertigen herunter, nur Ihren eigenen, sieben Tage lang. **Änderungen aus dem Chat** (Entscheidung vom 29.12.2026): `GET /api/v1/me/confirmations` listet die offenen Änderungen, die Sie im Chat über ein Plugin beantragt haben; `GET /api/v1/me/confirmations/{code}` zeigt eine (Plugin, `summary` des Plugins, `action_summary` des Wikis, `method`, `path`, `body`, `expires_at`; eine andere Person, ein falscher Code oder ein beendeter Antrag: `404`). `POST …/{code}/confirm` führt sie über die API als Ihre eigene Anfrage aus (`{"status", "ok", "answer"}`; `403` `reauth_required`, wenn die Aktion eine frische Anmeldung braucht, der Antrag bleibt offen); `POST …/{code}/refuse` (`204`). Audit: `plugin.chat.request`, `plugin.chat.confirm`, `plugin.chat.refuse`, `plugin.chat.failed`, `plugin.chat.expire`. CLI: `ewiki me confirmations`, `ewiki me confirmation CODE`, `ewiki me confirm CODE`, `ewiki me refuse CODE`.
- **Kanäle von Erweiterungen für die eigenen Benachrichtigungen:** `GET /api/v1/me/notify-channels` listet sie mit `enabled` und `off_reason` (warum die Erweiterung ihn ausgeschaltet hat). `PUT /api/v1/me/notify-channels/{plugin}/{channel}` mit `{"enabled": true|false}` schaltet einen (`204`); nie mit einem Schlüssel (`403`), weil die Texte der eigenen Benachrichtigungen an die Erweiterung gehen.
- **Veröffentlichungsoptionen von Erweiterungen:** `GET /api/v1/publish-options` (angemeldet) listet sie (`key`, `plugin`, `labels`, `description`, `params`). Gewählt wird eine mit `options["<plugin>.<name>"]` beim Veröffentlichen eines Entwurfs (`POST /api/v1/drafts/{id}/publish`): ein Objekt ihrer Felder (auch als Texte, wie der Dialog sie sendet; `null` oder fehlend: nicht gewählt). Ein Wert, der nicht zu ihrem Formular passt, wird abgelehnt (`400`), auch beim Planen.
- **Inhaltsrichtlinien:** Das Speichern einer Seite (`POST /api/v1/elements`, `PUT /api/v1/elements/{id}`, Veröffentlichen eines Entwurfs, Wiederherstellen einer Fassung) oder eines Kommentars kann eine Inhaltsrichtlinie einer Erweiterung stoppen: `422` mit Code `policy_refused` oder `409` mit `policy_warning`; `detail` ist JSON mit `findings` (`plugin`, `policy`, `labels`, `refuse`, `failed`, `messages`). Dieselbe Anfrage noch einmal mit `"accept_warnings": true` speichert trotz Warnungen; die Administration überstimmt eine Ablehnung mit `"override_policy": "Begründung"` (10 bis 1000 Zeichen). Beides kommt ins Audit-Protokoll. Instanz-Administratoren lesen und setzen die Einstellungen je Richtlinie mit `GET`/`PUT /api/v1/admin/plugins/sdk/{id}/policies` (`{"policies": {Name: {off, allow_on_failure, with_person}}}`; Setzen braucht eine frische Anmeldung).
- **Listen aus Quellen von Erweiterungen:** `GET /api/v1/elements/{id}/macro/{index}` erzeugt einen Baustein *Liste aus einer Quelle* für die aufrufende Person (die Seite selbst enthält einen Platzhalter); mit `fresh=1` wird eine für sie aufbewahrte Liste neu gelesen. Instanz-Administratoren lesen und setzen mit `GET`/`PUT /api/v1/admin/plugins/sdk/{id}/source-keep`, ob solche Listen für ihre Lesenden aufbewahrt werden (`{"on": true, "seconds": 0}`; 0: bis neue Daten da sind, höchstens 2592000; Setzen braucht eine frische Anmeldung).
- **Auswahl einer Instanz:** `GET /api/v1/instances?type=&permission=&q=&lang=&limit=` listet die Seiten eines Elementtyps, auf denen Sie ein Instanz-Recht dieses Typs haben (`items` wie bei `GET /api/v1/elements`, nach Titel; `limit` Vorgabe 50, höchstens 200; `q` sucht in den Titeln). Der Dialog eines Bausteins nutzt das für eine Einstellung, die eine Instanz wählt (`x-ewiki-instance`). Ein Recht, das kein Instanz-Recht des Typs ist, gibt `400`. Beim Speichern einer Seite prüft das Wiki die gewählte Seite erneut: Jede neue Verwendung eines solchen Bausteins braucht das Recht darauf (`403`); einen Baustein eines Plugins, das gerade aus ist, kann man nicht neu einfügen (`409`). CLI: `ewiki instance list --type … --permission …`.
- **Daten für Berichte:** `GET /api/v1/data` listet die Datenarten, die Bausteine und Plugins ablegen (Schema, `complete`). Datenarten von SDK-Plugins (`opaque`, aus `element_data`) zeigen nur die Felder, die das Plugin für Berichte freigibt. Ihre Einträge gehören zum ganzen Element (`lang` leer, mit jedem `lang` gefunden), und `q` sieht nur ihre Bezeichnung an. `GET /api/v1/data/{kind}?category=ID&state=open,decided&from=2026-01-01&to=…&person=ID&ref=ID&element=ID&lang=de&q=Wort&sort=-day&limit=50&offset=0` liefert die Einträge mit `total` (jeder mit `element_id`, `category_id`, `lang`, `rev`: die Fassung, aus der er stammt, `data`); `person=me`: die eigenen Einträge (nur angemeldet); `no_day=true`: nur Einträge ohne Tag; `elements=4,9`: nur von diesen Elementen (höchstens 1000); `prefer=de`: von jeder Seite nur die Einträge einer Sprachfassung (dieser Sprache, sonst der Originalsprache der Seite; die Berichte über Aufgaben, Termine und Entscheidungen und die Kalender tun das mit der Sprache der lesenden Person, damit eine Seite in zwei Sprachen einmal erscheint); nur von Elementen, die Sie sehen dürfen, nie aus dem Papierkorb, unsichtbare mit `hidden=true`; `direct=true` ohne Unterkategorien; `sort`: `day`, `-day`, `at`, `-at`, `when`, `-when` (nach Tag, dann Uhrzeit), `num`, `-num`, `label`, `state`, `page`; höchstens 500 je Antwort. `people` liefert die Namen der Personen in Feldern vom Typ `person` (ID → Name), nur von Personen, die Sie finden dürfen (Sie selbst, alle mit `core.users.list_all`, die Mitglieder Ihrer Gruppen mit `core.users.list_own`; nie für Gäste, nie deaktivierte Benutzer). `POST /api/v1/admin/data/rebuild` mit `{"kind": "…"}` (oder `{}` für alle) baut die Daten aus den neuesten Fassungen neu auf (`core.settings.manage`). **Aufgaben in Seiten:** Aufgabenpunkte (`- [ ] …`) mit `@Name` oder Datum (`:date{value=2026-11-30}`) werden als Datenart `core.html.task` abgelegt (Felder `title`, `day`, `state` `open`/`done`, `person`, `item` = Nummer des Aufgabenpunkts auf der Seite, ab 1 in der Reihenfolge der Seite, verschachtelte mitgezählt; ein Eintrag je Person; nicht in Bausteinen, die nur manchen zeigen). `POST /api/v1/x/core.html/tasks/{id}/{n}` mit `{"rev": 4, "done": true, "lang": "de"}` hakt Aufgabenpunkt `n` ab (mit `false` wieder offen): mit dem Recht, die Seite zu bearbeiten, jede Aufgabe, als Person der Aufgabe mit `core.html.task_done_own`; `rev` muss die neueste Fassung sein (sonst `409`); ohne `lang` die Originalsprache. Gespeichert wird eine neue Fassung, die nur dieses Kästchen ändert; die Antwort ist `{rev, state}`. CLI: `ewiki tasks done ID N --json '{"rev": 4, "done": true}'`, eigene Aufgaben mit `ewiki data query core.html.task --query person=me --query state=open`.
- **Wartung:** `GET /api/v1/admin/maintenance` und `PUT /api/v1/admin/maintenance` mit `{"mode": "read_only", "message": {"de": "…"}, "until": "2026-11-23T18:00:00+01:00", "run_jobs": false}` (`mode` leer: aus; nur Administratoren). Während der Wartung beantwortet der Server Änderungen anderer mit `503` und dem Code `maintenance` (und `Retry-After`); `GET /api/v1/site` enthält `maintenance` (Modus, Text, Ende), `null`, wenn aus.
- **Zustimmung:** `GET /api/v1/me/consent` (eigene Zustimmung zur Datenschutzerklärung, dazu `purposes`: jede erfragte freiwillige Einwilligung mit `granted` true, false oder `null`), `POST /api/v1/me/consent` mit `{"kind": "privacy", "version": 1}` (nur die geltende Version, sonst `409`) oder `{"kind": "purpose", "purpose": "site.stats.personal", "version": 1, "granted": true}` (zustimmen oder ablehnen, jederzeit); `GET/PUT /api/v1/admin/consent` (Einstellungen, siehe Konfiguration `consent`; ein `PUT` ohne `purposes` lässt sie unverändert); `GET /api/v1/admin/consent/purposes` (die Zwecke, die Plugins angemeldet haben, mit ihren Einstellungen); `GET /api/v1/admin/consents?version=&purpose=&limit=&offset=` (Nachweis, auch je Zweck; `format=csv`). `GET /api/v1/site` enthält `consent` (`cookies`, `privacy`, `purposes`), `null`, wenn aus. Solange die Datenschutzerklärung nicht angenommen ist, bekommen Sitzungen `403` mit dem Code `consent_required`. Gäste schicken die Zwecke, denen sie zugestimmt haben, im Kopf `X-Ewiki-Consent`.
- **Einstellungen:** `GET /api/v1/admin/settings` und `PUT /api/v1/admin/settings` antworten mit `{config, path, locked, nodes, nodes_differ}`: `nodes` sind die Knoten, die sich in den letzten 10 Minuten gemeldet haben, mit dem Prüfwert ihrer Festwerte (`node`, `file_sum`, `seen_at`), `nodes_differ` ist wahr, wenn sie verschieden sind; `locked` nennt die Einstellungen, die `config.yaml` festlegt (und die nur dort stehen); eine Änderung daran ergibt `400`, Geheimnisse kommen maskiert (`********`, unverändert zurückgeschickt bleiben sie erhalten, solange ihr Ziel gleich bleibt). Gespeichert werden die Einstellungen in der Datenbank; `409` heißt, dass ein anderer Knoten mehr als dreimal hintereinander gleichzeitig gespeichert hat. `GET /api/v1/admin/settings/export` liefert `{file, name}` (eine Einstellungsdatei, `kind: settings`). `POST /api/v1/admin/settings/import` mit `{file, apply}` antwortet mit `{changes: [{key, old, new}], locked, skipped, applied}`; ohne `apply` ändert sich nichts. Beide brauchen das Recht `core.settings.manage`; Einzelheiten in [configuration.md](../admin/configuration.md).
- **Eigenes Konto:** `PUT /api/v1/me` ändert `display_name`, `email`, `language`, `time_zone` (ein IANA-Name, den der Server kennt, etwa `Europe/Vienna`; `""` für die Zeitzone des Wikis; `Local` und unbekannte Namen ergeben `400`) und `prefs` (Audit `user.update_self`); `GET /api/v1/auth/me` gibt sie in `user` zurück. CLI: `ewiki me update`.
- **Hinweis auf lange Sätze:** `GET /api/v1/site` enthält `readability` (`mode` `off`/`offered`/`on`, `sentence_words`, `word_letters`, `max_kb`); die Einstellung der Website ist `ui.readability` in `PUT /api/v1/admin/settings` (nur Administratoren, geprüft: `400` außerhalb der Bereiche). Die eigene Wahl ist die Einstellung `readability` (`on`, `off`, `""` = wie die Website es vorgibt) in `PUT /api/v1/me`; `GET /api/v1/me/prefs` liefert außerdem `readability` mit `site` (dem Modus) und `active` (ob der Hinweis für die Person an ist). Gezählt wird im Browser; es gibt keine Route, die dafür Text bekommt.
- **Elemente auflisten:** `GET /api/v1/elements?q=&type=&category=&recursive=1&sort=title|updated|created|type&limit=&offset=` liefert `{items, total, more}` mit `category_path` (nur sichtbare Elemente, für Administratoren alle). `total` zählt nur bis `core.request.count_ahead` (Experteneinstellung, 1000) über `offset` hinaus; `more: true` heißt, es gibt mehr. Die Abfrage der Eigenschaften (`POST /api/v1/x/core.properties/query`) zählt ihre Zeilen genauso.
- **Kurz-URLs:** `short_url` bei `POST /elements`, `PATCH /elements/{id}`, `POST/PUT /categories` (leer = entfernen). `GET /api/v1/resolve?path=kalender` liefert `{type, id}`.
- **Beobachten:** `PUT /api/v1/me/watches {"target_type": "category"|"element", "target_id": 12, "mode": "link"|"content", "recursive": true}`; Status für ein Ziel: `GET /api/v1/me/watches?target_type=element&target_id=5`.
- **Feeds:** `GET /api/v1/feeds/categories/{id}?format=atom|rss&lang=de[&content=1]` (wenn in der Kategorie eingeschaltet), Blog/FAQ unter `/api/v1/x/content.blog|content.faq/elements/{id}/feed`. Feed-Reader ohne Anmeldung verwenden einen persönlichen Feed-Schlüssel als `&token=…`: `POST /api/v1/me/feed-keys {name}` erzeugt einen und gibt ihn einmal zurück (gespeichert wird nur sein Hash). Eine Person darf mehrere haben (Experteneinstellung `core.feeds.keys_per_user`); `GET /api/v1/me/feed-keys` listet sie ohne die Schlüssel, `DELETE /api/v1/me/feed-keys/{id}` löscht einen, `DELETE /api/v1/me/feed-keys` alle. Ein Schlüssel gilt nur für Feed- und Kalender-Routen, Schlüssel lassen sich nur mit einer Sitzung erzeugen, und nie mit mehr Rechten, als die Person hat. Wer Personen verwaltet (`core.users.manage`), listet und löscht die Schlüssel eines Kontos: `GET`/`DELETE /api/v1/admin/users/{id}/feed-keys`.
- **Aufgabenlisten** (`core.tasks`): `GET /api/v1/x/core.tasks/elements/{id}/tasks?status=open,in_progress&done=1&mine=1&lang=de` gibt die Aufgaben (Seiten der Kategorie der Liste mit einem Status) nach Fälligkeit als Zeilen der Eigenschaftsabfrage zurück (`rows`, `columns`, `refs`, `total`; höchstens 500), mit `info` (`can_create`) und `can_assign`. Ohne `status` fehlen erledigte Aufgaben, außer mit `done=1`. `POST …/tasks` mit `{"title", "due", "status", "priority", "assignees", "category_id", "lang"}` legt eine Aufgabe im Auftrag der Liste an (braucht `core.tasks.write`; 201 mit `id`). Status und die anderen Werte ändern sich über `PUT /api/v1/x/core.properties/elements/{id}`. Eine Aufgabe anderen Personen zu geben oder wegzunehmen braucht auf jedem Weg `core.tasks.assign` (sonst 403); sich selbst ein- oder auszutragen nicht. Beim Ändern von Eigenschaften zählen die Rechte der Instanz, über die eine Seite angelegt wurde, wie beim Speichern. `PUT /api/v1/x/core.tasks/tasks/{id}/status` mit `{"status"}` ändert nur den Status: für alle, die die Aufgabe ändern dürfen, und für die Zuständigen mit `core.tasks.complete_assigned` ihrer Liste (die Antwort der Liste hat `can_complete_assigned`); sonst 403. CLI: `ewiki tasks list ID`, `ewiki tasks add ID`, `ewiki tasks status ID`.
- **CAMPUSonline** (`uni.campusonline`): `GET /api/v1/x/uni.campusonline/elements/{id}/courses?lang=` listet die Lehrveranstaltungen eines Elements *Lehrveranstaltungen* (`courses` mit `uid`, `code`, `title`, `type`, `semester_hours`, `credits`, `language`; `truncated`, `semester`); `GET …/courses/{uid}` gibt die Details (`sections` als bereinigtes HTML, `lecturers`) nur zu einer Lehrveranstaltung dieser Liste (sonst 404). Beides darf, wer das Element lesen darf. Nicht eingerichtet: 409. `GET …/status` und `POST …/test` brauchen `uni.campusonline.manage`. CLI: `ewiki campusonline courses ID`, `ewiki campusonline course ID UID`.
- **Quellen:** Felder wie `more_sources` (Blog, FAQ, Kalender), `sources` (Karussell) und der Makro-Parameter `source` nehmen Quellen als Text: `category:12+sub; category:7; tag:hr; type:core.html; elements:4,9; search:Urlaub; props:status = open && due <= today+7d`, je nach Stelle zusätzlich `feed:https://…` (Makro `news`), `calendar:ID` und `ical:https://…` (Kalender, Makro `events`). **Formulare** (`content.forms`): `GET …/elements/{id}/start` liefert das Token (signiert, mindestens 2 s alt, höchstens 24 h), den Zustand (`""`, `not_open`, `closed`, `sign_in`, `full`, `already`) und die vorausgefüllten Werte; `POST …/elements/{id}/submit` als `multipart/form-data` mit dem Teil `data` = `{"values": {ID: Wert}, "token": "…", "website": "", "nonce": "…"}` (`nonce` nur bei `pow_bits` aus `start`: SHA-256 von `token:nonce` beginnt mit so vielen Null-Bits; Wiederholgruppen als Liste von Objekten, Fehler dort als `GRUPPE.ZEILE.FELD`; Unterschrift als Text oder Datei `file.ID` (PNG)) und Dateien `file.FELD` (Kommentare `comment.FELD.N`) oder als JSON ohne Dateien; Antwort `201 {id, message}`, bei Fehlern `422 {"error": {"code": "invalid", "fields": [{field, code, param}]}}`. `search:` (Volltextsuche, max. 100 Treffer) und `props:` (Eigenschaften-Filter wie im Bericht, Filter durch `&&` getrennt, max. 200 Treffer; nur bei aktivem Eigenschaften-Plugin) werden mit den Rechten der Lesenden aufgelöst. Ein `-` vor einer Quelle schließt aus (`-tag:intern`), ein `+` verlangt sie zusätzlich (`+tag:top`); in JSON als `"mode": "exclude" | "require"`. `POST /api/v1/sources/preview` mit `{sources, category_id, lang}` liefert `{total, items}` (die ersten 5 Titel) mit den Rechten des Aufrufers (nur angemeldet). **Seiten von Makro-Listen:** Parameter `limit`, `paginate` (`yes`/`no`), `per_page`; `GET /api/v1/elements/{id}/macro/{index}?page=N&lang=` liefert nur dieses Makro (`{html}`), `GET /api/v1/elements/{id}?mp=INDEX-PAGE` die ganze Seite mit dieser Seite der Liste. Obergrenze: Einstellung `lists.max_items` (`PUT /api/v1/admin/settings` mit `{"lists": {"max_items": 2000}}`). Ungültige Angaben ergeben `400`. `GET /api/v1/x/content.events/calendars/{id}/events` liefert Termine weiterer Kalender (`source`, schreibgeschützt) und externe Termine (`external: true`, negative `id`) mit.
- **Website-Vorlage je Kategorie:** `PUT /api/v1/categories/{id}` mit `{"template": "theme.cms"}` (nur aktive Vorlagen-Plugins, `""` = übernehmen; Recht *Verwalten*). Kategorien liefern `template` (eigene) und `effective_template` (die geltende, `""` = Site-Vorlage); `GET /api/v1/site` listet die aktiven Vorlagen unter `templates`.
- **Rechte-Regeln:** Regeln einer Kategorie (`GET`/`POST /api/v1/categories/{id}/acl`) oder eines Elements (`GET`/`POST /api/v1/elements/{id}/acl`) ersetzen die von oben; `inherit` gibt es nicht mehr. Jede Regel liefert `granted_by` (wer sie vergeben hat, `null` = das System), `grantor_gone` (die vergebende Person wurde gelöscht), `effective` und `effective_actions` (was sie gerade gibt, höchstens was der Vergeber hat) und `limited`. `POST …/acl/adopt` kopiert die von oben geltenden Regeln (mit ihren Vergebern; `400`, wenn es schon Regeln gibt; bei einer Kategorie Recht *Verwalten*, bei einem Element *Rechte vergeben*). `DELETE /api/v1/admin/users/{id}` schreibt die Regeln, die die Person vergeben hat, vorher auf ihre aktuelle Wirkung fest (`grantor_gone`).
- **Rechte einer Seite auf einmal speichern:** `PUT /api/v1/elements/{id}/acl` mit `classification` und wahlweise `rules` speichert beides in einer Transaktion (Dialog *Rechte* einer Seite). Die Liste funktioniert wie bei Kategorien: eigene Regeln mit `id`, übernommene Regeln der Kategorie mit `from` (die `id` aus `from_category` von `GET …/acl`, nur solange die Seite keine Regeln hat), neue ohne beides; fehlende Regeln werden entfernt. Jede Regel wird geprüft wie beim Hinzufügen; niemand nimmt sich selbst das Recht, Rechte zu vergeben (`400`); eine inzwischen geänderte Liste ergibt `409`. Ohne `rules` bleiben die Regeln, wie sie sind.
- **Aufbewahrung je Kategorie und rechtliche Sperre:** `GET /api/v1/categories/{id}/retention` zeigt `own` (die hier gesetzten Werte oder `null`), `rule_from` (die Kategorie, deren Regel gilt; `0` = nur die der Website), `site`, `effective`, `legal_hold`, `legal_hold_note` und `held_by` (die Kategorie, deren Sperre gilt, sie selbst oder darüber; `0` = keine). `PUT` nimmt `{"retention": {"all_days", "daily_days", "weekly_days", "keep_days"}}` (jeder Wert optional, 0–36500; je Wert gilt der, der mehr behält), `{"inherit": true}` (Regel entfernen) und `{"legal_hold": true|false, "legal_hold_note": "…"}` (zum Setzen und Lösen ist ein Grund Pflicht; beides im Protokoll). Recht `core.settings.manage` und Sicht auf die Kategorie. `GET /api/v1/admin/retention/preview` zählt, was der nächste Lauf entfernen würde (`revisions`, `media_versions`, `trash`, `audit`, `categories`, die die Person sehen darf, `others`, `held`). CLI: `ewiki category retention get|set ID`, `ewiki retention preview`.
- **Rechte einer Kategorie auf einmal speichern:** `PUT /api/v1/categories/{id}/acl` mit `{"rules": [...]}` ersetzt die eigenen Regeln in einer Transaktion (Tab *Berechtigungen* der Einstellungen). Eine eigene Regel steht mit `id` in der Liste, eine von oben übernommene mit `from` (die `id` der geerbten Regel; nur solange es keine eigenen Regeln gibt), eine neue ohne beides (`subject_type`, `subject_id` oder `subject_name`). Eigene Regeln, die fehlen, werden entfernt. Jede Regel wird geprüft wie beim Hinzufügen und Ändern; eine unveränderte Regel behält ihren Vergeber, eine geänderte oder neue vergibt die aufrufende Person. Wird eine Regel abgelehnt, bleibt alles, wie es war (`400`). Hat sich die Liste inzwischen geändert, kommt `409`. Höchstens 500 Regeln. Die Antwort sind die gespeicherten Regeln; leer, wenn sich die Person damit selbst den Zugang genommen hat. Recht *Verwalten*. CLI: `ewiki category acl set ID --json @regeln.json`.
- **Bereiche und Einstellungen jeder Kategorie:** Bereiche sind die obersten Kategorien; ihre Adresse ist ihr Pfad oder eine Kurz-URL (kein Schlüssel mehr). Einstellungen jeder Kategorie, vererbt an die Unterkategorien: `GET`/`PUT /api/v1/categories/{id}/settings` mit `{"own_tree": true, "shortcuts": [{"label": {"de": "Formulare"}, "url": "/hr/formulare"}], "allowed_types": ["core.html"], "language": "de"}` (Navigation, Logo, Farbe und Darstellung: Teil `core.categories.look`; Typen, Makros und Sprache: Teil `core.categories.policy`; jeder Teil nur für das, was sich ändert). Als Vorlage anbieten: `PUT /api/v1/categories/{id}/template` mit `{"offered": true}` (*Verwalten*; nicht für die Kategorien *Website* und *Persönlich*). `GET /api/v1/categories/{id}` liefert dazu `space` (den Bereich der Kategorie oder `null`) und `parts`, die Teile der Verwaltung, die die aufrufende Person darf (mit *Verwalten* alle). Vorlagen: `GET /api/v1/categories/templates` (als Vorlage angebotene Kategorien, nur sichtbare); neue Kategorie aus einer Vorlage: `POST /api/v1/categories/from-template` mit `{"template_id": 5, "parent_id": 0, "titles": {"de": "Projekt X"}, "with_pages": false}` (`View` auf der Vorlage und das Recht zum Anlegen am Ziel). Vorlagen von Erweiterungen (SDK-Plugins): `GET /api/v1/categories/{id}/extension-templates` (nur wo die aufrufende Person anlegen darf), ihre Fragen als Formular `GET …/extension-templates/{template}/questions`, und `POST …/extension-templates/{template}` mit `{"answers": {…}}` (und `accept_warnings`/`override_policy` wie beim Speichern) legt an, was die Vorlage macht, ganz oder gar nicht; Antwort `201` mit `{"categories": [IDs], "elements": [IDs]}`. Archivieren: `POST /api/v1/categories/{id}/archive` mit `{"archived": true|false}` (Teil `core.categories.archive`); Kategorien liefern `archived` (auch geerbt) und `archived_at`. Export: `GET /api/v1/categories/{id}/export` (JSON Lines, Teil `core.export.category`); Import: `POST /api/v1/categories/import?parent=ID` mit der Datei als Body (`0` = neue oberste Kategorie), Antwort `{category_id, categories, elements, templates, skipped}`. Seitenvorlagen einer Kategorie (für sie und darunter): `space_id` beim Speichern, `GET /api/v1/templates?category=ID`. Persönlicher Bereich: `POST /api/v1/spaces/personal` (Berechtigung `core.spaces.personal`; `201`, wenn er angelegt wird, `200` mit dem vorhandenen) liefert die Kategorie; sie liegt in der Kategorie *Persönlich* (`personal_root`). `space` liefert `member` (eigene Rechte als Person, Gruppe oder Rolle) und `personal`. Zugriff anfordern: `POST /api/v1/access-requests` mit `{"type": "category"|"element", "id": 12, "message": "…"}` (immer `202` mit `{"sent": true}`, höchstens 10 pro Tag, sonst `429`); offene Anfragen `GET /api/v1/categories/{id}/access-requests` (Teil `core.categories.members`), beantworten `POST /api/v1/access-requests/{id}` mit `{"grant": true, "preset": "reader"|"editor"}` oder `{"grant": false}`. Einstufung: `PUT /api/v1/categories/{id}` mit `{"classification": 0..3}` (`-1` = wie darüber); Kategorien liefern `classification` und `effective_classification`. Aufrufe: `POST /api/v1/elements/{id}/view` (nur zählen, pro Seite und Tag); Auswertung: `GET /api/v1/categories/{id}/insights?days=30&lang=de` (Teil `core.insights.view`). Weitere Einstellungen: `allowed_macros` (leer = alle), `accent` (`#rrggbb`, Kontrast ≥ 4,5:1 zu Weiß, sonst `400`), `logo` (`/api/v1/files/…` oder `/api/v1/media/…`).
- **Kommentare:** `GET /api/v1/x/core.comments/elements/{id}/comments` antwortet `{"comments": […], "can_read": true, "can_comment": true}`; ohne `core.comments.read` ist die Liste leer und `can_read` ist `false`. Schreiben braucht `core.comments.write` (eine Antwort auch Lesen), den eigenen Kommentar ändern `core.comments.edit_own`, ihn löschen `core.comments.delete_own`, fremde löschen `core.comments.moderate`; `body` ist Markdown wie auf Seiten, mit Bausteinen (ein Baustein, dessen Einstellungen ein Recht brauchen, braucht es auch hier), `html` das HTML, wie es die lesende Person sieht (ids mit dem Präfix `c<id>-`, Überschriften zwei Ebenen tiefer); jeder Kommentar nennt `can_edit`, `can_delete`, `pending` (wartet auf Freigabe) und `guest`. Die Liste nennt dazu `can_moderate` und `moderated`. Freigabe: `POST /api/v1/x/core.comments/comments/{id}/approve` (`core.comments.moderate`; `409`, wenn er nicht wartet). Einstellung eines Ortes: `GET /api/v1/x/core.comments/moderation?category=ID` oder `?element=ID` antwortet `{moderated, own, from, can_change}` (`from`: `element`, `category` oder `site`); `PUT` mit `{"category_id": 3, "moderated": true}` oder `{"element_id": 7, "moderated": null}` (null: wie darüber; `core.comments.moderate`). Ganze Website: `GET`/`PUT /api/v1/x/core.comments/settings` mit `{"moderation": true}` (`core.comments.settings`). Gäste senden `{"body": "…", "name": "…"}`; zu viele werden mit `429` abgelehnt.
- **Schalter von Funktionen** (Kommentare und Reaktionen; Entscheidung vom 22.12.2026): `GET /api/v1/elements/{id}/switches` und `GET /api/v1/categories/{id}/switches` nennen je Funktion `own` (`true`, `false` oder `null` für wie darüber), `on` und `from` (`element`, `category`, `site`, wenn die Administration sie für die ganze Website ausgeschaltet hat, `default`). `PUT` mit `{"core.comments": false, "core.reactions": null}` setzt sie (Seite: *Bearbeiten*; Kategorie: *Verwalten*; Audit `feature.switch`); `400` für eine unbekannte Funktion. Wo eine Funktion aus ist, antwortet `GET /api/v1/x/core.comments/elements/{id}/comments` mit `{"comments": [], "off": true}` und die Zusammenfassung der Reaktionen mit `{"reactions": [], "off": true}`; neue Kommentare, Änderungen und Reaktionen sind `403`. Für die ganze Website schalten die Plugins sie mit `PUT /api/v1/x/core.comments/settings` bzw. `/api/v1/x/core.reactions/settings` und `{"enabled": false}` aus; darunter lässt sich dann nichts einschalten.
- **Gruppen einer Kategorie** (Teil `core.categories.members`): `GET /api/v1/categories/{id}/groups` (mit Mitgliedern), `POST /api/v1/categories/{id}/groups` mit `{"name": "Redaktion", "description": "…", "scope": "category"|"subtree"|"global"}` (`global` braucht `core.groups.publish`; `409` für einen Namen, den die Kategorie schon hat, `400` für einen Namen mit ` / `), `PUT /api/v1/category-groups/{id}` (dieselben Felder; eine engere Geltung ist `409`, solange Regeln außerhalb die Gruppe nennen), `DELETE /api/v1/category-groups/{id}` (mit den Regeln, die sie nennen), Mitglieder `PUT`/`DELETE /api/v1/category-groups/{id}/members/{user}` (`204`). Gruppen, die Regeln in einer Kategorie neben den Gruppen der Website nennen dürfen: `GET /api/v1/categories/{id}/usable-groups` (*Ansehen*). `GET /api/v1/groups` listet freigegebene Gruppen von Kategorien mit `category_id` und `category` (Titel, nur wenn die aufrufende Person die Kategorie sehen darf); die Routen unter `/api/v1/admin/groups` antworten bei Gruppen von Kategorien mit `409`.
- **Eigenschaften-Erweiterungen:** `POST /api/v1/x/core.properties/query.csv|query.xlsx` mit einer Abfrage oder dem Body von `/report` (Excel ohne Formeln, streng vertrauliche Zeilen nie); `POST …/trend` mit `{"report": {…}, "key": "status", "weeks": 12}` → `{weeks, series:[{value, values}]}`; gespeicherte Ansichten `GET|POST …/databases/{id}/views`, `DELETE …/views/{id}`; Abos `GET|POST …/subscriptions`, `DELETE …/subscriptions/{id}` (`frequency`: `daily`|`weekly`). Mit `"export_mode": "original"` (Abfrage) bzw. dem Parameter `export_mode` (Bericht, Datenbank) werden Werte mit `=` zu Formeln und CSV-Zellen nicht geschützt. Kategorien: `"watermark": "auto"|"off"|""` und `"downloads": "auto"|"allow"|""` (`""` = wie darüber).
- **Termine:** `POST /api/v1/x/content.events/calendars/{id}/events {"title", "starts_at", "ends_at", "all_day", "tz": "Europe/Vienna", "rrule": "FREQ=WEEKLY;BYDAY=MO", "registration": true, "capacity": 20, "reminders": [1440]}`; Termine eines Zeitraums mit `GET …/calendars/{id}/events?from=…&to=…` (Serien sind aufgelöst, `occurrences[].date` ist der Schlüssel für Anmeldungen; `sources` listet die weiteren Kalender, die die lesende Person sehen darf, und die Abonnements, je mit `key` (`calendar:ID`, `ical:URL`), `name`, `color` und `hidden`, aus `source_settings` des Kalenders: `[{"source": "calendar:12", "name", "color": "#rrggbb", "hidden": true}]`, nur für Quellen in `more_sources`, höchstens 30). Anmelden: `POST …/events/{id}/registrations {"occurrence": "2026-11-23"}` (`interested: true` nur für Erinnerungen).
- **Signierer der E-Mails (Administration):** `GET /api/v1/admin/mail/signer` (`plugin`: das gewählte SDK-Plugin, leer für das S/MIME-Plugin des Wikis; `send_unsigned`; `plugins`: die SDK-Plugins, die signieren können, mit bestätigtem `mail.sign`; `available`: das gewählte Plugin kann jetzt signieren). `PUT` mit `{"plugin", "send_unsigned"}` wählt (frische Anmeldung; ein Plugin, das nicht signieren kann: `400`; Audit `mail.signer`).
- **E-Mail-Warteschlange (Admin):** `GET /api/v1/admin/mail` (Status mit Zählern pro Empfänger), `GET /api/v1/admin/mail/outbox?status=failed&q=…`, `GET /api/v1/admin/mail/outbox/{id}` (mit Empfängern und letzter Serverantwort).
- **Versandgrenzen (Administration, Hauptseite):** `GET /api/v1/admin/mail/limits` (die Grenzen mit den Zählern des laufenden Zeitraums, je höchstens 20 Schlüssel), `POST` mit `{"scope": "all|sender|source", "key", "max", "warn_at", "period_seconds", "enabled", "note"}` (`201`), `PUT /api/v1/admin/mail/limits/{id}`, `DELETE …/{id}` (`204`). Änderungen brauchen eine frische Anmeldung; Audit `mail.limit.create|update|delete`. Andere Sites: `403`.

## Aktionsregister

Jede Route ist eine **Aktion** mit einem Eintrag im Aktionsregister, im Format `ewiki.plugin.v1.Action` (`sdk/proto/ewiki/plugin/v1/action.proto`). Daraus prüft das Wiki, dass jede Aktion über API, CLI und Oberfläche erreichbar ist, und baut die CLI-Befehle für Aktionen ohne handgeschriebenen Befehl.

- **Ablage:** Kern in `internal/actions/core/<bereich>.yaml`, Core-Plugins in `plugins/<plugin>/actions.yaml` (Pfade relativ zu `/api/v1/x/<plugin-id>/`, eingebunden mit `actions.Add` in `actions.go`).
- **Pflicht je Eintrag:** `id` nach der Namensraum-Regel, `category` (`CATEGORY_ACTION` oder `CATEGORY_PROTOCOL` für Aufrufe anderer Systeme), `method`, `path`, `summary` auf Deutsch **und** Englisch, genau eines von `permission`, `signed_in`, `public`, bei Aktionen `cli` und `ui` oder eine vom Projektinhaber genehmigte Ausnahme (`exceptions`).
- **Erfolgsstatus:** Jede Aktion (`CATEGORY_ACTION`) nennt `success_status`, und die Beispiele prüfen ihn exakt: `201`, wenn etwas Neues mit eigener Adresse entsteht, `202`, wenn Arbeit im Hintergrund beginnt (z. B. Plugins bauen, Neustart, Zugriffsanfrage mit Benachrichtigung), `204` ohne Inhalt, sonst `200`. `DELETE` antwortet mit `204`; ein anderer Status braucht eine beschriebene `response`.
- **Kommentar an der Route:** `// action: <id>` direkt über `s.handle(…)` bzw. `host.Handle(…)`.
- **Prüfungen:**
  - `TestActionRegister` (Stufe 1): Register und Routen stimmen überein, die Kommentare passen. Jede Route hat einen Eintrag; eine neue Route ohne Eintrag lässt die CI scheitern. Die Tabellen unter „Endpunkte“ müssen genau die Routen des Registers enthalten. Auch eine Route, die nur am Mux hängt und nicht erfasst ist (`h.RecordRoute`), fällt auf. Routen, die eine gemeinsame Hilfsfunktion anlegt, nennen ihre Aktion beim Aufruf: `// action: <id> for <METHODE> <Pfad>`.
  - `TestNoServerErrors` (Stufe 2, „kein Absturz“): Jede Route des Registers bekommt falsche Eingaben (ungültige oder zu große IDs, kaputtes JSON, falsche Typen, unsinnige Parameter), als Administrator, als angemeldete Person ohne Rechte und als Gast. Keine Antwort darf ein 5xx sein. Ausnahmen stehen mit Begründung in `notProbed`.
  - `TestActionExamples` (Stufe 2): Jedes Beispiel (`examples`) läuft über die API und über die Kommandozeile mit demselben Ergebnis (Status, `expect_json` als Teilmenge der Antwort). `given` legt vorher für jeden Weg frisch als Administrator an, worauf das Beispiel aufbaut; `${given.<Aktion>#<Beispiel>.<Feld>}` setzt Werte daraus ein, `${unique}` macht Namen eindeutig, `${unique_lang}` liefert einen freien Sprachcode für den lokalen Gebrauch (`qaa`–`qtz`). `as: self` führt das Beispiel mit einem frischen eigenen Konto aus (Aktionen am eigenen Konto); seine Vorbedingungen mit `as: self` laufen mit demselben Konto, die mit `as: other` mit einem zweiten Konto (dem von `${other.…}`). Listen und Objekte aus `${given…}` werden als JSON eingesetzt. `${self.id|name|password}` und `${other.id|name|password}` (eine weitere angemeldete Person) setzen solche Konten ein, `${ssh_key}` einen frischen öffentlichen SSH-Schlüssel, `${totp:GEHEIMNIS}` den aktuellen Code einer Authenticator-App (z. B. mit dem Geheimnis aus einer Vorbedingung). `${webauthn.create:REF}` und `${webauthn.get:REF.PFAD}` beantworten die Optionen einer Vorbedingung mit dem Software-Passkey des eigenen Kontos (Einrichten, Signieren), `${pkcs12:ADRESSE}` ist ein Zertifikat mit Schlüssel einer Test-Zertifizierungsstelle (Passwort `s`). `${mail_link:ADRESSE:PARAM}` ist PARAM des Links in der neuesten E-Mail an ADRESSE (die Beispiele versenden über einen Mailserver der Tests), `${smtp_port}` dessen Port. `requires` nennt echte Testsysteme, die ein Beispiel braucht (`actions.TestSystems`: `opensearch`, `elasticsearch`, `meilisearch`, `ldap`, `keycloak`, `collabora`, `onlyoffice`, `microsoft365`); `${system.<Name>.<Feld>}` setzt deren Adresse oder Schlüssel ein. Solche Beispiele laufen nur, wo die Systeme gestartet sind (Umgebungsvariablen `EWIKI_TEST_<NAME>_<FELD>` aus `tests/search/start.sh`, `tests/auth/start.sh` und `tests/office/start.sh`; `microsoft365` ist die öffentliche Discovery von Microsoft und läuft nur in der CI), sonst werden sie übersprungen; mit `EWIKI_TEST_EXAMPLE_SYSTEMS=opensearch,…` laufen nur sie, und die Systeme müssen laufen (CI-Jobs `search`, `auth` und `office`). `${local_plugin:ID}` legt ein frisches lokales Plugin mit dieser ID an und setzt seinen Ordner ein, `${plugin_root}` ist der Ordner dieser Plugins (für vertrauenswürdige Quellen). Bei kritischen Aktionen (`safety.recent_sign_in`) läuft der Kommandozeilen-Weg als Kommandozeile auf dem Server; vorher muss `--as` (keine Anmeldung) abgewiesen werden. `body_text` sendet einen Inhalt, der kein JSON ist (z. B. einen Export), mit dem Typ `body_type` (`application/x-ndjson`, die Vorgabe, oder `application/octet-stream` für einen Teil einer Datei); `${given.REF.$raw}` ist die ganze Antwort. Aktionen mit genehmigter Ausnahme für die Kommandozeile laufen nur über die API. `<Feld>` kann ein Pfad sein, etwa `deliveries.0.id`; bei einer Antwort ohne Inhalt (204) gelten die Felder der Anfrage. Hochladen: `form` (Textfelder) und `files` (`field`, `name`, `content_type`, `text` oder `base64`) statt `body_json`. `as: member` bekommt genau das Recht aus dem Register (global über eine Rolle, für Kategorien über eine Regel auf der Kategorie aus dem Parameter); zusätzlich muss eine Person ohne dieses Recht auf beiden Wegen abgewiesen werden. Aktionen ohne Beispiel stehen in `internal/actions/examples-missing.txt`; die Liste darf nur kürzer werden. Jede ändernde Aktion (`safety.changes`) schreibt einen Eintrag ins Audit-Protokoll (Festlegung vom 22.12.2026): `safety.audit_event` nennt ihn (mehrere mit Komma getrennt, einer davon muss geschrieben werden). Nach jedem erfolgreichen Beispiel liest der Test die Einträge der Anfrage (an ihrem User-Agent) und prüft sie. Eine Aktion ohne Eintrag steht in `internal/actions/audit-missing.txt` (die Liste darf nur kürzer werden) oder mit Begründung in `auditNotNeeded` (`internal/server/auditentries_test.go`). `EWIKI_AUDIT_REPORT=DATEI` schreibt die gesehenen Einträge je Aktion.
  - Abdeckung der Oberfläche (`tools/uicoverage`, CI-Job der Browser-Tests): Der Browser-Test schneidet jede API-Anfrage mit, die die Seiten senden (`EWIKI_E2E_UI_REQUESTS=DATEI`). Das Werkzeug ordnet sie mit denselben Mustern wie der Server den Aktionen zu. Jede Aktion mit Weg in der Oberfläche (`ui`) muss im Browser-Test mindestens einmal eine erfolgreiche Antwort (Status unter 400) bekommen; eine Ablehnung zählt nicht. Eine Anfrage, die keine Aktion beschreibt, lässt die Prüfung ebenfalls scheitern. Anfragen, die der Test selbst aus einer Seite sendet, laufen über `__e2eFetch` und zählen nicht; ein eigener Test verbietet ein ungekennzeichnetes `fetch` im Browser-Test. Noch nicht abgedeckte Aktionen stehen in `internal/actions/ui-missing.txt`; die Liste darf nur kürzer werden (`go run ./tools/uicoverage -requests DATEI -write` verkürzt sie).
  - `go run ./tools/protocheck` im Ordner `sdk`: übersetzt den Vertrag und liest alle Register-Dateien und Beispiel-Manifeste mit den echten Nachrichten (unbekannte Felder, falsche Werte und ungültiges JSON in Schemas sind Fehler).
- **Texte mit Komma** in Block-Form schreiben (`text:` mit `en:` und `de:` darunter); in der Kurzform `{en: a, b}` würde das Komma den Text trennen. Die Prüfung erkennt das.

```yaml
actions:
  - id: core.auth.password_reset
    category: CATEGORY_ACTION
    method: POST
    path: /api/v1/auth/password-reset
    summary:
      text:
        en: Ask for a link to set a new password (local accounts)
        de: Link für ein neues Passwort anfordern (lokale Konten)
    public: true
    body:
      json: '{"type": "object", "required": ["email"], "properties": {"email": {"type": "string"}}}'
    success_status: 202
    safety: {changes: true}
    cli: {command: [auth, password-reset, request]}
    ui: {entry: /password-reset}
```

## Endpunkte

### System

| Methode | Pfad |
|---|---|
| `GET` | `/readyz` |
| `GET` | `/api/v1/site` |
| `GET` | `/healthz` |

### Anmeldung & Single Sign-on

| Methode | Pfad |
|---|---|
| `GET` | `/api/v1/auth/providers` |
| `GET` | `/api/v1/auth/demo-visitor` |
| `POST` | `/api/v1/auth/login` |
| `POST` | `/api/v1/auth/logout` |
| `GET` | `/api/v1/auth/me` |
| `POST` | `/api/v1/auth/ssh/challenge` |
| `POST` | `/api/v1/auth/ssh/verify` |
| `POST` | `/api/v1/auth/verify-email` |
| `POST` | `/api/v1/auth/link/info` |
| `GET` | `/api/v1/auth/sso/{provider}/start` |
| `GET` | `/api/v1/auth/sso/{provider}/callback` |
| `POST` | `/api/v1/auth/sso/{provider}/callback` |
| `POST` | `/api/v1/auth/mfa/info` |
| `POST` | `/api/v1/auth/mfa/challenge` |
| `POST` | `/api/v1/auth/mfa/verify` |
| `POST` | `/api/v1/auth/mfa/enroll/begin` |
| `POST` | `/api/v1/auth/mfa/enroll/finish` |
| `POST` | `/api/v1/auth/passwordless/{method}/begin` |
| `POST` | `/api/v1/auth/passwordless/{method}/finish` |
| `POST` | `/api/v1/auth/register` |
| `POST` | `/api/v1/auth/register/confirm` |
| `POST` | `/api/v1/auth/password-reset` |
| `POST` | `/api/v1/auth/password-reset/confirm` |
| `GET` | `/api/v1/auth/sso/{provider}/logout` |
| `POST` | `/api/v1/auth/sso/{provider}/logout` |

### Eigenes Konto (inkl. 2FA, API-Keys, SSH)

| Methode | Pfad |
|---|---|
| `PUT` | `/api/v1/me` |
| `GET` | `/api/v1/me/prefs` |
| `GET` | `/api/v1/me/quota` |
| `PUT` | `/api/v1/scheme` |
| `PUT` | `/api/v1/me/password` |
| `GET` | `/api/v1/me/api-keys` |
| `POST` | `/api/v1/me/api-keys` |
| `DELETE` | `/api/v1/me/api-keys/{id}` |
| `PUT` | `/api/v1/me/api-keys/{id}/rate` |
| `GET` | `/api/v1/admin/api-keys` |
| `PUT` | `/api/v1/admin/api-keys/{id}/rate` |
| `GET` | `/api/v1/me/ssh-keys` |
| `POST` | `/api/v1/me/ssh-keys` |
| `DELETE` | `/api/v1/me/ssh-keys/{id}` |
| `GET` | `/api/v1/me/inbox` |
| `GET` | `/api/v1/me/inbox/popups` |
| `POST` | `/api/v1/me/inbox/read` |
| `DELETE` | `/api/v1/me/inbox/{id}` |
| `GET` | `/api/v1/me/watch-assignments` |
| `PUT` | `/api/v1/me/watch-assignments/{id}` |
| `GET` | `/api/v1/me/emails` |
| `POST` | `/api/v1/me/emails` |
| `POST` | `/api/v1/me/emails/{id}/resend` |
| `POST` | `/api/v1/me/emails/{id}/primary` |
| `DELETE` | `/api/v1/me/emails/{id}` |
| `GET` | `/api/v1/me/identities` |
| `DELETE` | `/api/v1/me/identities` |
| `POST` | `/api/v1/me/identities/link` |
| `PUT` | `/api/v1/me/alias` |
| `GET` | `/api/v1/me/notifications` |
| `PUT` | `/api/v1/me/notifications` |
| `GET` | `/api/v1/me/watches` |
| `PUT` | `/api/v1/me/watches` |
| `DELETE` | `/api/v1/me/watches/{id}` |
| `GET` | `/api/v1/me/feed-keys` |
| `POST` | `/api/v1/me/feed-keys` |
| `DELETE` | `/api/v1/me/feed-keys` |
| `DELETE` | `/api/v1/me/feed-keys/{id}` |
| `GET` | `/api/v1/me/profile` |
| `PUT` | `/api/v1/me/profile` |
| `GET` | `/api/v1/media` |
| `GET` | `/api/v1/media/files` |
| `GET` | `/api/v1/media/sources` |
| `GET` | `/api/v1/published-files/{id}` |
| `POST` | `/api/v1/media` |
| `GET` | `/api/v1/media/{id}` |
| `PATCH` | `/api/v1/media/{id}` |
| `DELETE` | `/api/v1/media/{id}` |
| `POST` | `/api/v1/media/{id}/file` |
| `POST` | `/api/v1/media/{id}/edit` |
| `GET` | `/api/v1/media/{id}/versions` |
| `DELETE` | `/api/v1/media/{id}/versions` |
| `POST` | `/api/v1/media/{id}/versions/{v}/restore` |
| `GET` | `/api/v1/media/{id}/usage` |
| `GET` | `/api/v1/media/{id}/text` |
| `GET` | `/api/v1/media/{id}/acl` |
| `GET` | `/api/v1/media/{id}/view` |
| `GET` | `/api/v1/media/{id}/download` |
| `GET` | `/api/v1/me/mfa` |
| `POST` | `/api/v1/me/mfa/{method}/begin` |
| `POST` | `/api/v1/me/mfa/{method}/finish` |
| `GET` | `/api/v1/signature-methods` |
| `GET` | `/api/v1/signature-keys` |
| `GET` | `/api/v1/signatures/{id}` |
| `GET` | `/api/v1/signatures/{id}/verify` |
| `GET` | `/api/v1/signatures/{id}/export` |
| `POST` | `/api/v1/signatures/verify` |
| `GET` | `/api/v1/media/viewers` |
| `GET` | `/api/v1/media/{id}/open` |
| `POST` | `/api/v1/media/{id}/open` |
| `GET` | `/api/v1/me/privacy` |
| `POST` | `/api/v1/me/privacy/exports` |
| `GET` | `/api/v1/me/privacy/exports` |
| `GET` | `/api/v1/me/privacy/exports/{id}/file` |
| `POST` | `/api/v1/me/privacy/erase-requests` |
| `GET` | `/api/v1/me/privacy/erase-requests` |
| `DELETE` | `/api/v1/me/privacy/erase-requests/{id}` |
| `GET` | `/api/v1/me/connections` |
| `POST` | `/api/v1/me/connections/{plugin}/{name}/start` |
| `PUT` | `/api/v1/me/connections/{plugin}/{name}/key` |
| `DELETE` | `/api/v1/me/connections/{plugin}/{name}` |
| `GET` | `/api/v1/plugins/connections/consent/{state}` |
| `POST` | `/api/v1/plugins/connections/consent/{state}` |
| `GET` | `/api/v1/plugins/connections/callback` |
| `GET` | `/api/v1/me/sessions` |
| `DELETE` | `/api/v1/me/sessions` |
| `DELETE` | `/api/v1/me/sessions/{id}` |
| `GET` | `/api/v1/me/mandates` |
| `DELETE` | `/api/v1/me/mandates/{id}` |

`PUT /api/v1/scheme` mit `{"scheme": "system"|"light"|"dark"|""}` wählt das Farbschema (`""`: Vorgabe des Templates), auch für Gäste. Es setzt das Cookie `ewiki_scheme` und speichert angemeldet zusätzlich die persönliche Einstellung `scheme` (in der CLI: `ewiki pref set scheme dark --as BENUTZER`).

### Benutzer, Gruppen, Rollen

| Methode | Pfad |
|---|---|
| `GET` | `/api/v1/admin/users` |
| `POST` | `/api/v1/admin/users` |
| `GET` | `/api/v1/admin/users/{id}` |
| `PUT` | `/api/v1/admin/users/{id}` |
| `DELETE` | `/api/v1/admin/users/{id}` |
| `GET` | `/api/v1/groups` |
| `GET` | `/api/v1/roles` |
| `GET` | `/api/v1/users/lookup` |
| `POST` | `/api/v1/admin/groups` |
| `PUT` | `/api/v1/admin/groups/{id}` |
| `DELETE` | `/api/v1/admin/groups/{id}` |
| `GET` | `/api/v1/admin/groups/{id}/members` |
| `PUT` | `/api/v1/admin/groups/{id}/members/{user}` |
| `DELETE` | `/api/v1/admin/groups/{id}/members/{user}` |
| `POST` | `/api/v1/admin/roles` |
| `PUT` | `/api/v1/admin/roles/{id}` |
| `DELETE` | `/api/v1/admin/roles/{id}` |
| `GET` | `/api/v1/admin/users/{id}/feed-keys` |
| `DELETE` | `/api/v1/admin/users/{id}/feed-keys` |
| `GET` | `/api/v1/admin/users/{id}/emails` |
| `POST` | `/api/v1/admin/users/{id}/emails` |
| `POST` | `/api/v1/admin/users/{id}/emails/{eid}/primary` |
| `DELETE` | `/api/v1/admin/users/{id}/emails/{eid}` |
| `GET` | `/api/v1/admin/users/{id}/identities` |
| `DELETE` | `/api/v1/admin/users/{id}/identities` |
| `POST` | `/api/v1/admin/users/invite` |
| `PUT` | `/api/v1/admin/users/{id}/alias` |
| `GET` | `/api/v1/admin/users/{id}/profile` |
| `PUT` | `/api/v1/admin/users/{id}/profile` |
| `GET` | `/api/v1/admin/users/{id}/sessions` |
| `DELETE` | `/api/v1/admin/users/{id}/sessions` |
| `DELETE` | `/api/v1/admin/users/{id}/sessions/{sid}` |

#### Personen (Personenseite, Menü an Namen)

`GET /api/v1/people/{id}` liefert, was der Aufrufer von einer Person sehen darf: `id`, `display_name`, `handle`, `card` (Visitenkarte: die Benutzerfelder, die der Aufrufer nach ihrer Sichtbarkeit sehen darf, und `photo` – das Foto nur nach der Foto-Regel) und `self`. `email` (die primäre bestätigte Adresse) ist nur dabei, wenn der Aufrufer sie sehen darf (Einstellung `people.email_visibility`, Recht `core.people.email`, das eigene `email_hidden` der Person). Der Aufrufer braucht `core.people.view` und öffnet nur Personen, die er finden darf (sich selbst, mit `core.users.list_all` alle, mit `core.users.list_own` die Mitglieder gemeinsamer Gruppen). Gäste bekommen `401`, Aufrufer ohne das Recht `403`, eine Person, die der Aufrufer nicht finden darf, `404` – dasselbe wie eine Person, die es nicht gibt. Jeder Aufruf zählt für die Grenze `core.people.views_per_hour` (darüber `429`; Administration ohne Grenze). CLI: `ewiki person show ID`.

**Benutzerfelder.** Die Administration legt die Felder jedes Benutzerkontos fest (Entscheidung vom 30.12.2026). Jedes Feld ist ein Platzhalter `{{person.<schlüssel>}}` (in Workflows `{{starter.<schlüssel>}}` und `{{actor.<schlüssel>}}`), lässt sich von Anmeldeanbietern übernehmen und steht auf der Visitenkarte.

| Route | Wer | Was |
|---|---|---|
| `GET /api/v1/user-fields` | angemeldet | die Felder, die nicht archiviert sind, in ihrer Reihenfolge |
| `GET /api/v1/admin/user-fields` | `core.users.manage` | alle Felder, auch die archivierten |
| `POST /api/v1/admin/user-fields` | `core.users.manage` | ein neues Feld: `key` (2 bis 40 aus `a-z`, `0-9`, `_`), `labels` und `help` je Sprache, `type` (`text`, `textarea`, `email`, `url`, `phone`, `date`, `select` mit `options`), `max_length`, `required`, `visibility` (`nobody`: nur die Person und wer Konten verwaltet, `users`, `public`), `editable_by` (`self`, `admins`), `sort`; `201` |
| `PUT /api/v1/admin/user-fields/{key}` | `core.users.manage` | ändert ein Feld (nicht seinen Schlüssel) |
| `POST /api/v1/admin/user-fields/{key}/archive`, `…/restore` | `core.users.manage` | blendet ein Feld überall aus und behält seine Werte, oder holt es zurück; `204` |
| `DELETE /api/v1/admin/user-fields/{key}` | `core.users.manage`, frische Anmeldung | löscht ein archiviertes Feld und seine Werte in allen Konten endgültig; antwortet `accounts` |

Vorgaben sind `title_before`, `first_name`, `last_name`, `title_after`, `job_title`, `department` (öffentlich), `phone`, `mobile`, `office`, `about`. `GET /api/v1/me/profile` und `GET /api/v1/admin/users/{id}/profile` liefern die Werte (`profile`), die Felder (`fields`) und welche Felder ein Anmeldeanbieter gesetzt hat (`sources`); ein solches Feld ist bei `PUT` gesperrt, ebenso für die Person ein Feld mit `editable_by: admins`. Kommandozeile: `ewiki user-fields list|add|archive|restore|purge`.

Neben Namen tragen Antworten die ID der Person nur für Aufrufer, die die Person öffnen dürfen (nur dann zeigt die Oberfläche das Menü am Namen): `updated_by_id` (Element), `author_id` (Versionen, Kommentare), `deleted_by_id` (Papierkorb), `started_by_id` und `actor_id` (Vorgänge von `workflow.process`), `id` der Mitglieder von Team-Seiten und Personen-Bausteinen, `updated_by_id` (Entwürfe), `author_id` (Listen von Seiten und Beiträgen, Termine, Formular-Einsendungen), `user_id` (Zugangsanfragen), `subject_person` und `created_by_id` (zugewiesene Beobachtungen), `open` (je `user_ids` von Reaktionen für die Verwaltung, je Zeile im Nachweis der Zustimmungen). Gäste bekommen diese IDs nie. Termine senden `created_by` nicht mehr, Formular-Einsendungen `user_id` nicht mehr. Namen neben Inhalten sind nur der Anzeigename, nie die Kennung (`benutzer@anbieter`); die Kennung steht auf der Personenseite und in der Benutzerverwaltung.

| Methode | Pfad |
|---|---|
| `GET` | `/api/v1/people/{id}` |

### SCIM 2.0 (Verzeichnisse)

Aufgerufen von Verzeichnissen wie Entra ID oder Okta mit dem Token eines SCIM-Zugangs (siehe Admin-Dokumentation).

| Methode | Pfad |
|---|---|
| `GET` | `/app/scim/v2/ServiceProviderConfig` |
| `GET` | `/app/scim/v2/ResourceTypes` |
| `GET` | `/app/scim/v2/Schemas` |
| `GET` | `/app/scim/v2/Users` |
| `POST` | `/app/scim/v2/Users` |
| `GET` | `/app/scim/v2/Users/{id}` |
| `PUT` | `/app/scim/v2/Users/{id}` |
| `PATCH` | `/app/scim/v2/Users/{id}` |
| `DELETE` | `/app/scim/v2/Users/{id}` |
| `GET` | `/app/scim/v2/Groups` |
| `POST` | `/app/scim/v2/Groups` |
| `GET` | `/app/scim/v2/Groups/{id}` |
| `PUT` | `/app/scim/v2/Groups/{id}` |
| `PATCH` | `/app/scim/v2/Groups/{id}` |
| `DELETE` | `/app/scim/v2/Groups/{id}` |

### Kategorien & Berechtigungen

**Namen statt IDs:** Wo eine Regel, das Übertragen, eine zugewiesene Beobachtung oder die Rechteübersicht eine Person, Gruppe oder Rolle mit `subject_id` nennt, geht stattdessen `subject_name`: der Benutzername (`lea`, oder mit dem Anmeldeanbieter `lea@local`), der Wiki-Benutzername, die bestätigte Haupt-Adresse, wo Sie sie sehen dürfen, oder der Name einer Gruppe oder Rolle (Groß- und Kleinschreibung egal). Gefunden werden nur Personen, Gruppen und Rollen, die Sie auflisten dürfen; jeder andere Name bekommt dieselbe Antwort wie ein Name, den es nicht gibt. Ein Name, der auf mehrere passt, wird abgelehnt: Geben Sie dann die ID an.

| Methode | Pfad |
|---|---|
| `GET` | `/api/v1/categories` |
| `GET` | `/api/v1/categories/tree` |
| `GET` | `/api/v1/categories/picker` |
| `POST` | `/api/v1/categories` |
| `GET` | `/api/v1/categories/{id}` |
| `GET` | `/api/v1/categories/{id}/overview` |
| `PUT` | `/api/v1/categories/{id}` |
| `PUT` | `/api/v1/categories/{id}/translations/{lang}` |
| `DELETE` | `/api/v1/categories/{id}` |
| `POST` | `/api/v1/categories/{id}/move` |
| `POST` | `/api/v1/categories/{id}/duplicate` |
| `POST` | `/api/v1/categories/{id}/reorder` |
| `GET` | `/api/v1/categories/{id}/acl` |
| `POST` | `/api/v1/categories/{id}/acl` |
| `PUT` | `/api/v1/categories/{id}/acl` |
| `GET` | `/api/v1/categories/{id}/retention` |
| `PUT` | `/api/v1/categories/{id}/retention` |
| `POST` | `/api/v1/categories/{id}/acl/adopt` |
| `GET` | `/api/v1/categories/{id}/access-requests` |
| `GET` | `/api/v1/categories/{id}/switches` |
| `PUT` | `/api/v1/categories/{id}/switches` |
| `GET` | `/api/v1/categories/{id}/groups` |
| `GET` | `/api/v1/categories/{id}/usable-groups` |
| `POST` | `/api/v1/categories/{id}/groups` |
| `PUT` | `/api/v1/category-groups/{id}` |
| `DELETE` | `/api/v1/category-groups/{id}` |
| `PUT` | `/api/v1/category-groups/{id}/members/{user}` |
| `DELETE` | `/api/v1/category-groups/{id}/members/{user}` |
| `POST` | `/api/v1/categories/{id}/archive` |
| `DELETE` | `/api/v1/acl/{id}` |
| `GET` | `/api/v1/categories/{id}/history` |
| `POST` | `/api/v1/categories/{id}/rollback` |
| `GET` | `/api/v1/categories/{id}/export` |
| `GET` | `/api/v1/categories/{id}/insights` |
| `POST` | `/api/v1/categories/import` |
| `PUT` | `/api/v1/acl/{id}` |
| `POST` | `/api/v1/acl/{id}/transfer` |
| `GET` | `/api/v1/categories/{id}/settings` |
| `PUT` | `/api/v1/categories/{id}/settings` |
| `PUT` | `/api/v1/categories/{id}/template` |
| `GET` | `/api/v1/categories/{id}/start-page` |
| `PUT` | `/api/v1/categories/{id}/start-page/{element}` |
| `GET` | `/api/v1/elements/{id}/rights` |
| `PUT` | `/api/v1/elements/{id}/rights` |
| `GET` | `/api/v1/elements/{id}/labels` |
| `PUT` | `/api/v1/elements/{id}/labels` |
| `GET` | `/api/v1/elements/{id}/acl` |
| `GET` | `/api/v1/elements/{id}/access-requests` |
| `PUT` | `/api/v1/elements/{id}/acl` |
| `POST` | `/api/v1/elements/{id}/acl` |
| `POST` | `/api/v1/elements/{id}/acl/adopt` |
| `PUT` | `/api/v1/element-acl/{id}` |
| `POST` | `/api/v1/element-acl/{id}/transfer` |
| `DELETE` | `/api/v1/element-acl/{id}` |
| `GET` | `/api/v1/placements` |
| `POST` | `/api/v1/placements/copy` |
| `GET` | `/api/v1/placements/{level}` |
| `PUT` | `/api/v1/placements/{level}` |
| `POST` | `/api/v1/access-requests` |
| `POST` | `/api/v1/access-requests/{id}` |
| `GET` | `/api/v1/categories/templates` |
| `POST` | `/api/v1/categories/from-template` |
| `GET` | `/api/v1/categories/{id}/extension-templates` |
| `GET` | `/api/v1/categories/{id}/extension-templates/{template}/questions` |
| `POST` | `/api/v1/categories/{id}/extension-templates/{template}` |
| `POST` | `/api/v1/spaces/personal` |

### Elemente & Versionen

| Methode | Pfad |
|---|---|
| `GET` | `/api/v1/element-types` |
| `POST` | `/api/v1/elements` |
| `POST` | `/api/v1/elements/preview` |
| `POST` | `/api/v1/sources/preview` |
| `GET` | `/api/v1/elements/batch` |
| `GET` | `/api/v1/block-options` |
| `GET` | `/api/v1/x/core.template/designs` |
| `GET` | `/api/v1/x/core.template/limits` |
| `GET` | `/api/v1/x/core.template/templates` |
| `POST` | `/api/v1/x/core.template/templates` |
| `POST` | `/api/v1/x/core.template/check` |
| `POST` | `/api/v1/x/core.template/templates/import` |
| `GET` | `/api/v1/x/core.template/templates/{key}` |
| `PUT` | `/api/v1/x/core.template/templates/{key}` |
| `DELETE` | `/api/v1/x/core.template/templates/{key}` |
| `POST` | `/api/v1/x/core.template/templates/{key}/restore` |
| `PUT` | `/api/v1/x/core.template/templates/{key}/rights` |
| `GET` | `/api/v1/x/core.template/templates/{key}/versions` |
| `GET` | `/api/v1/x/core.template/fonts` |
| `POST` | `/api/v1/x/core.template/fonts` |
| `DELETE` | `/api/v1/x/core.template/fonts/{id}` |
| `GET` | `/api/v1/x/core.template/fonts/{id}/css` |
| `GET` | `/api/v1/x/core.template/fonts/{id}/files/{n}` |
| `GET` | `/api/v1/x/core.template/templates/{key}/export` |
| `GET` | `/api/v1/elements/{id}` |
| `GET` | `/api/v1/elements/{id}/macro/{index}` |
| `PUT` | `/api/v1/elements/{id}` |
| `PATCH` | `/api/v1/elements/{id}` |
| `DELETE` | `/api/v1/elements/{id}` |
| `POST` | `/api/v1/elements/{id}/move` |
| `POST` | `/api/v1/elements/{id}/duplicate` |
| `GET` | `/api/v1/elements/{id}/revisions` |
| `GET` | `/api/v1/elements/{id}/revisions/{lang}/{rev}` |
| `GET` | `/api/v1/elements/{id}/types` |
| `PUT` | `/api/v1/elements/{id}/type` |
| `GET` | `/api/v1/elements/{id}/switches` |
| `PUT` | `/api/v1/elements/{id}/switches` |
| `GET` | `/api/v1/elements/{id}/lifecycle` |
| `PUT` | `/api/v1/elements/{id}/lifecycle` |
| `DELETE` | `/api/v1/elements/{id}/lifecycle` |
| `POST` | `/api/v1/elements/{id}/restore` |
| `POST` | `/api/v1/elements/{id}/view` |
| `GET` | `/api/v1/elements` |
| `GET` | `/api/v1/instances` |
| `GET` | `/api/v1/collab/elements/{id}/{lang}` |

### Makros

| Methode | Pfad |
|---|---|
| `GET` | `/api/v1/macros` |

### Dateien

| Methode | Pfad |
|---|---|
| `POST` | `/api/v1/files` |
| `GET` | `/api/v1/files/{hash}` |
| `GET` | `/api/v1/files/{hash}/download` |
| `GET` | `/api/v1/files/{hash}/preview` |
| `GET` | `/api/v1/files/{hash}/preview-info` |

### Papierkorb, Suche, Tags

| Methode | Pfad |
|---|---|
| `GET` | `/api/v1/trash` |
| `POST` | `/api/v1/trash/{type}/{id}/restore` |
| `DELETE` | `/api/v1/trash/{type}/{id}` |
| `GET` | `/api/v1/recent` |
| `GET` | `/api/v1/search` |
| `GET` | `/api/v1/tags` |
| `GET` | `/api/v1/data` |
| `GET` | `/api/v1/data/{kind}` |
| `GET` | `/api/v1/link-previews` |
| `GET` | `/api/v1/editor/commands` |
| `GET` | `/api/v1/publish-options` |
| `GET` | `/api/v1/me/notify-channels` |
| `PUT` | `/api/v1/me/notify-channels/{plugin}/{channel}` |
| `GET` | `/api/v1/me/acting` |
| `PUT` | `/api/v1/me/acting/{plugin}/{way}` |
| `GET` | `/api/v1/me/calendar` |
| `PUT` | `/api/v1/me/calendar` |
| `DELETE` | `/api/v1/me/calendar` |
| `PUT` | `/api/v1/me/calendar/busy` |
| `POST` | `/api/v1/calendar/busy` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/inbound` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/mail` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/mail/{mail}/retry` |
| `DELETE` | `/api/v1/admin/plugins/sdk/{id}/mail/{mail}` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/calendar` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/calendar/{entry}/retry` |
| `DELETE` | `/api/v1/admin/plugins/sdk/{id}/calendar/{entry}` |
| `GET` | `/api/v1/exports/formats` |
| `POST` | `/api/v1/exports` |
| `GET` | `/api/v1/me/confirmations` |
| `GET` | `/api/v1/me/confirmations/{code}` |
| `POST` | `/api/v1/me/confirmations/{code}/confirm` |
| `POST` | `/api/v1/me/confirmations/{code}/refuse` |
| `GET` | `/api/v1/me/exports` |
| `GET` | `/api/v1/me/exports/{id}/file` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/policies` |
| `PUT` | `/api/v1/admin/plugins/sdk/{id}/policies` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/scanner` |
| `PUT` | `/api/v1/admin/plugins/sdk/{id}/scanner` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/previews` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/source-keep` |
| `GET` | `/api/v1/plugins/views` |
| `GET` | `/api/v1/plugins/views/{id}/{view}` |
| `POST` | `/api/v1/plugins/views/{id}/{view}/check` |
| `GET` | `/api/v1/plugins/views/{id}/{view}/images/{name}` |
| `GET` | `/api/v1/plugins/views/{id}/{view}/media/{media}` |
| `GET` | `/api/v1/plugins/files/{id}/{token}` |
| `POST` | `/api/v1/plugins/macros/{id}/{macro}/settings` |
| `POST` | `/api/v1/plugins/forms/{plugin}/{form}` |
| `GET` | `/api/v1/plugins/confirm/{plugin}/{name}` |
| `POST` | `/api/v1/plugins/confirm/{plugin}/{name}` |
| `GET` | `/api/v1/media/{id}/views` |
| `GET` | `/api/v1/media/{id}/views/{plugin}/{handler}` |
| `GET` | `/api/v1/plugins/frames/{token}` |
| `PUT` | `/api/v1/admin/plugins/sdk/{id}/source-keep` |
| `POST` | `/api/v1/editor/commands/{plugin}/{name}` |
| `POST` | `/api/v1/admin/data/rebuild` |
| `GET` | `/api/v1/admin/maintenance` |
| `PUT` | `/api/v1/admin/maintenance` |
| `GET` | `/api/v1/me/consent` |
| `POST` | `/api/v1/me/consent` |
| `GET` | `/api/v1/admin/consent` |
| `PUT` | `/api/v1/admin/consent` |
| `GET` | `/api/v1/admin/consent/purposes` |
| `GET` | `/api/v1/admin/consents` |

### Übersetzungen & Sprachen

| Methode | Pfad |
|---|---|
| `GET` | `/api/v1/i18n/status` |
| `GET` | `/api/v1/i18n/{lang}` |
| `GET` | `/api/v1/admin/i18n/{lang}` |
| `PUT` | `/api/v1/admin/i18n/{lang}` |
| `GET` | `/api/v1/admin/i18n/{lang}/export` |
| `POST` | `/api/v1/admin/i18n/{lang}/import` |
| `POST` | `/api/v1/admin/languages` |
| `DELETE` | `/api/v1/admin/languages/{code}` |

### Updates

| Methode | Pfad |
|---|---|
| `GET` | `/api/v1/admin/updates` |
| `POST` | `/api/v1/admin/updates/{id}` |
| `GET` | `/api/v1/admin/status` |

### Administration

| Methode | Pfad |
|---|---|
| `GET` | `/api/v1/admin/permissions` |
| `PUT` | `/api/v1/admin/permissions/authenticated` |
| `GET` | `/api/v1/admin/settings` |
| `PUT` | `/api/v1/admin/settings` |
| `GET` | `/api/v1/admin/settings/export` |
| `POST` | `/api/v1/admin/settings/import` |
| `GET` | `/api/v1/admin/retention/preview` |
| `POST` | `/api/v1/admin/retention/run` |
| `GET` | `/api/v1/admin/plugins` |
| `PUT` | `/api/v1/admin/plugins/options` |
| `POST` | `/api/v1/admin/plugins/{id}/enable` |
| `POST` | `/api/v1/admin/plugins/{id}/disable` |
| `POST` | `/api/v1/admin/plugins/install` |
| `DELETE` | `/api/v1/admin/plugins/{id}` |
| `POST` | `/api/v1/admin/plugins/build` |
| `POST` | `/api/v1/admin/plugins/origin` |
| `GET` | `/api/v1/admin/plugins/sdk` |
| `POST` | `/api/v1/admin/plugins/sdk/package/inspect` |
| `GET` | `/api/v1/admin/plugins/sdk/keys` |
| `GET` | `/api/v1/admin/plugins/sdk/revocations` |
| `POST` | `/api/v1/admin/plugins/sdk/revocations` |
| `GET` | `/api/v1/admin/plugins/sdk/packages` |
| `POST` | `/api/v1/admin/plugins/sdk/packages` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/refuse` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/install` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/verify` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/disable` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/enable` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/rollback` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/remove` |
| `GET` | `/api/v1/admin/plugins/sdk/leftovers` |
| `POST` | `/api/v1/admin/plugins/sdk/{plugin}/data/delete` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/verify` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/outbox` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/outbox/{uid}/retry` |
| `DELETE` | `/api/v1/admin/plugins/sdk/{id}/outbox/{uid}` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/events` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/events/{event}/retry` |
| `DELETE` | `/api/v1/admin/plugins/sdk/{id}/events/{event}` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/files` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/jobs` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/jobs/{job}/run` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/mandates` |
| `DELETE` | `/api/v1/admin/mandates/{id}` |
| `GET` | `/api/v1/admin/connections` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/connections` |
| `PUT` | `/api/v1/admin/plugins/sdk/{id}/connections/{name}/client` |
| `PUT` | `/api/v1/admin/plugins/sdk/{id}/connections/{name}/key` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/connections/{name}/start` |
| `DELETE` | `/api/v1/admin/plugins/sdk/{id}/connections/{name}` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/options` |
| `PUT` | `/api/v1/admin/plugins/sdk/{id}/options` |
| `GET` | `/api/v1/x/{plugin}/{path...}` |
| `POST` | `/api/v1/x/{plugin}/{path...}` |
| `PUT` | `/api/v1/x/{plugin}/{path...}` |
| `PATCH` | `/api/v1/x/{plugin}/{path...}` |
| `DELETE` | `/api/v1/x/{plugin}/{path...}` |
| `GET` | `/api/v1/admin/plugins/sources` |
| `POST` | `/api/v1/admin/plugins/sources` |
| `DELETE` | `/api/v1/admin/plugins/sources` |
| `PUT` | `/api/v1/admin/plugins/sources/external` |
| `GET` | `/api/v1/admin/plugins/credentials` |
| `PUT` | `/api/v1/admin/plugins/credentials` |
| `DELETE` | `/api/v1/admin/plugins/credentials` |
| `POST` | `/api/v1/admin/restart` |
| `GET` | `/api/v1/admin/audit/search` |
| `GET` | `/api/v1/admin/audit/export` |
| `GET` | `/api/v1/admin/audit/settings` |
| `PUT` | `/api/v1/admin/audit/settings` |
| `POST` | `/api/v1/admin/audit/forward/test` |
| `GET` | `/api/v1/admin/watch-assignments` |
| `POST` | `/api/v1/admin/watch-assignments` |
| `PUT` | `/api/v1/admin/watch-assignments/{id}` |
| `DELETE` | `/api/v1/admin/watch-assignments/{id}` |
| `GET` | `/api/v1/admin/imports` |
| `POST` | `/api/v1/admin/imports` |
| `PUT` | `/api/v1/admin/imports/{id}/data` |
| `POST` | `/api/v1/admin/imports/path` |
| `GET` | `/api/v1/admin/imports/{id}` |
| `POST` | `/api/v1/admin/imports/{id}/check` |
| `PUT` | `/api/v1/admin/imports/{id}/answers` |
| `POST` | `/api/v1/admin/imports/{id}/test` |
| `POST` | `/api/v1/admin/imports/{id}/write` |
| `GET` | `/api/v1/admin/imports/old-ids` |
| `GET` | `/api/v1/admin/imports/importers` |
| `GET` | `/api/v1/admin/imports/importers/{plugin}/{name}` |
| `POST` | `/api/v1/admin/imports/importers/{plugin}/{name}` |
| `DELETE` | `/api/v1/admin/imports/old-ids/{system}` |
| `GET` | `/api/v1/admin/imports/names` |
| `POST` | `/api/v1/admin/imports/names/assign` |
| `GET` | `/api/v1/admin/imports/names/assigned` |
| `DELETE` | `/api/v1/admin/imports/names/assigned/{id}` |
| `GET` | `/api/v1/admin/imports/{id}/undo` |
| `POST` | `/api/v1/admin/imports/{id}/undo` |
| `GET` | `/api/v1/admin/imports/{id}/report` |
| `DELETE` | `/api/v1/admin/imports/{id}` |
| `GET` | `/api/v1/admin/mail` |
| `POST` | `/api/v1/admin/mail/test` |
| `GET` | `/api/v1/admin/mail/signer` |
| `PUT` | `/api/v1/admin/mail/signer` |
| `GET` | `/api/v1/admin/mail/outbox` |
| `GET` | `/api/v1/admin/mail/outbox/{id}` |
| `POST` | `/api/v1/admin/mail/outbox/{id}/retry` |
| `DELETE` | `/api/v1/admin/mail/outbox/{id}` |
| `GET` | `/api/v1/admin/mail/limits` |
| `POST` | `/api/v1/admin/mail/limits` |
| `PUT` | `/api/v1/admin/mail/limits/{id}` |
| `DELETE` | `/api/v1/admin/mail/limits/{id}` |
| `GET` | `/api/v1/mail/unsubscribe/{plugin}/{sub}/{mark}` |
| `POST` | `/api/v1/mail/unsubscribe/{plugin}/{sub}/{mark}` |
| `GET` | `/api/v1/admin/privacy` |
| `GET` | `/api/v1/admin/privacy/erase-requests` |
| `POST` | `/api/v1/admin/privacy/erase-requests/{id}/confirm` |
| `POST` | `/api/v1/admin/privacy/erase-requests/{id}/reject` |
| `GET` | `/api/v1/admin/privacy/erase/{user}/preview` |
| `POST` | `/api/v1/admin/privacy/erase/{user}` |
| `GET` | `/api/v1/admin/privacy/erase-plugins` |
| `GET` | `/api/v1/admin/jobs` |
| `POST` | `/api/v1/admin/jobs/{name}/run` |
| `GET` | `/api/v1/admin/cache` |
| `DELETE` | `/api/v1/admin/cache` |
| `GET` | `/api/v1/admin/webhooks` |
| `POST` | `/api/v1/admin/webhooks` |
| `PUT` | `/api/v1/admin/webhooks/options` |
| `GET` | `/api/v1/admin/webhooks/{id}` |
| `PUT` | `/api/v1/admin/webhooks/{id}` |
| `DELETE` | `/api/v1/admin/webhooks/{id}` |
| `POST` | `/api/v1/admin/webhooks/{id}/test` |
| `POST` | `/api/v1/admin/webhooks/{id}/deliveries/{did}/retry` |
| `GET` | `/api/v1/admin/database` |
| `GET` | `/api/v1/admin/license` |
| `PUT` | `/api/v1/admin/license` |
| `DELETE` | `/api/v1/admin/license` |
| `GET` | `/api/v1/admin/limits` |
| `GET` | `/api/v1/admin/secrets` |
| `POST` | `/api/v1/admin/secrets/rewrap` |
| `GET` | `/api/v1/admin/keys` |
| `GET` | `/api/v1/admin/keys/cbom` |
| `GET` | `/api/v1/admin/keys/policies` |
| `PUT` | `/api/v1/admin/keys/policies` |
| `GET` | `/api/v1/admin/keys/requests` |
| `POST` | `/api/v1/admin/keys/requests` |
| `POST` | `/api/v1/admin/keys/requests/{id}/sign` |
| `POST` | `/api/v1/admin/keys/requests/{id}/votes` |
| `POST` | `/api/v1/admin/keys/requests/{id}/cancel` |
| `POST` | `/api/v1/admin/keys/requests/{id}/emergency` |
| `GET` | `/api/v1/admin/keys/emergency` |
| `GET` | `/api/v1/admin/keys/backup` |
| `POST` | `/api/v1/admin/keys/requests/{id}/backup` |
| `POST` | `/api/v1/admin/keys/backup/test` |
| `GET` | `/api/v1/admin/keys/trust` |
| `GET` | `/api/v1/admin/keys/log` |
| `GET` | `/api/v1/admin/keys/log/verify` |
| `GET` | `/api/v1/admin/keys/log/anchor` |
| `PUT` | `/api/v1/admin/keys/log/anchor` |
| `PUT` | `/api/v1/admin/keys/log/anchor/ots` |
| `PUT` | `/api/v1/admin/keys/log/anchor/s3` |
| `POST` | `/api/v1/admin/keys/log/anchor/run` |
| `PUT` | `/api/v1/admin/limits` |
| `GET` | `/api/v1/admin/content` |
| `GET` | `/api/v1/admin/content/{type}` |
| `GET` | `/api/v1/admin/templates/usage` |
| `GET` | `/api/v1/admin/templates/wishes` |
| `POST` | `/api/v1/admin/templates/wishes` |
| `GET` | `/api/v1/admin/templates/{id}/settings` |
| `PUT` | `/api/v1/admin/templates/{id}/settings` |
| `DELETE` | `/api/v1/admin/templates/{id}/settings` |
| `POST` | `/api/v1/admin/templates/{id}/settings/preview` |
| `GET` | `/api/v1/templates/{id}/settings` |
| `GET` | `/api/v1/admin/mfa` |
| `PUT` | `/api/v1/admin/mfa` |
| `POST` | `/api/v1/admin/auth/providers/{id}/preview` |
| `GET` | `/api/v1/admin/auth/login` |
| `PUT` | `/api/v1/admin/auth/login` |
| `GET` | `/api/v1/admin/scim/clients` |
| `POST` | `/api/v1/admin/scim/clients` |
| `POST` | `/api/v1/admin/scim/clients/{id}/token` |
| `DELETE` | `/api/v1/admin/scim/clients/{id}` |
| `GET` | `/api/v1/user-fields` |
| `GET` | `/api/v1/admin/user-fields` |
| `POST` | `/api/v1/admin/user-fields` |
| `PUT` | `/api/v1/admin/user-fields/{key}` |
| `POST` | `/api/v1/admin/user-fields/{key}/archive` |
| `POST` | `/api/v1/admin/user-fields/{key}/restore` |
| `DELETE` | `/api/v1/admin/user-fields/{key}` |
| `GET` | `/api/v1/admin/demo` |
| `POST` | `/api/v1/admin/demo` |
| `DELETE` | `/api/v1/admin/demo` |
| `POST` | `/api/v1/admin/demo/rebuild` |
| `PUT` | `/api/v1/admin/demo/settings` |
| `POST` | `/api/v1/admin/reset` |

**Herkunft von Core-Plugins** (nur Instanz-Administratoren, siehe [Plugins verwalten](../admin/plugins.md#herkunft-von-core-plugins)):

- `POST /api/v1/admin/plugins/origin` mit `{"source": "…"}` prüft eine Quelle vor dem Installieren und antwortet `{"level": "official"|"organisation"|"external", "source": "…", "trusted": "…", "allowed": true}`.
- `POST /api/v1/admin/plugins/install` und `POST /api/v1/admin/updates/{id}` nehmen `"accept_external": true` an. Fehlt die Bestätigung bei einer externen Quelle, antwortet das Wiki mit 400 und dem Code `external_not_accepted`; sind externe Quellen ausgeschaltet, mit 403. Die Antwort der Installation enthält `origin` (Stufe, Quelle, Commit, wer installiert hat). `GET /api/v1/admin/plugins` liefert `origins` je Plugin-ID.
- `GET /api/v1/admin/plugins/sources` liefert `{"sources": [{"prefix", "note"}], "allow_external": true}`. `POST …/sources` mit `{"prefix", "note"}` trägt eine Quelle ein, `DELETE …/sources?prefix=…` entfernt sie, `PUT …/sources/external` mit `{"allow": false}` schaltet externe Quellen aus. Eintragen und Erlauben brauchen eine Browser-Sitzung mit Anmeldung in den letzten 15 Minuten (sonst 403 mit `reauth_required`) oder die Kommandozeile; API-Schlüssel werden abgelehnt.
- `GET /api/v1/admin/plugins/credentials` liefert die Zugangsdaten für Plugin-Quellen ohne Token: `{"credentials": [{"prefix", "username", "note", "token_set", "from_env"}]}`. `PUT …/credentials` mit `{"prefix", "username", "token", "note"}` setzt sie für alle Quellen unter einer https-Adresse (ersetzt einen Eintrag mit demselben Präfix; Benutzername ohne Angabe `x-access-token`), `DELETE …/credentials?prefix=…` entfernt sie. Das Token wird nie wieder ausgegeben, auch nicht im Audit-Protokoll. Setzen braucht eine frische Anmeldung wie oben. Verweise auf Umgebungsvariablen (`${…}`) werden abgelehnt (400); die gibt es nur in `config.yaml`.

### Plugins

| Methode | Pfad |
|---|---|
| `POST` | `/api/v1/x/auth.ldap/test` |
| `GET` | `/api/v1/x/auth.ldap/sync` |
| `POST` | `/api/v1/x/auth.ldap/sync` |
| `POST` | `/api/v1/x/auth.ldap/sync/adopt` |
| `GET` | `/api/v1/x/auth.oidc/check` |
| `GET` | `/api/v1/x/auth.shib/metadata` |
| `GET` | `/api/v1/x/auth.shib/sp-keys` |
| `POST` | `/api/v1/x/auth.shib/sp-keys/next` |
| `POST` | `/api/v1/x/auth.shib/sp-keys/switch` |
| `GET` | `/api/v1/x/content.blog/elements/{id}/posts` |
| `GET` | `/api/v1/x/content.category/elements/{id}/overview` |
| `GET` | `/api/v1/x/content.handbook/elements/{id}/chapters` |
| `GET` | `/api/v1/x/content.handbook/elements/{id}/chapters/{chapter}` |
| `GET` | `/api/v1/x/content.blog/elements/{id}/feed` |
| `GET` | `/api/v1/x/content.events/calendars/{id}/events` |
| `POST` | `/api/v1/x/content.events/calendars/{id}/events` |
| `GET` | `/api/v1/x/content.events/events/{id}` |
| `PUT` | `/api/v1/x/content.events/events/{id}` |
| `DELETE` | `/api/v1/x/content.events/events/{id}` |
| `POST` | `/api/v1/x/content.events/events/{id}/registrations` |
| `DELETE` | `/api/v1/x/content.events/events/{id}/registrations` |
| `GET` | `/api/v1/x/content.events/events/{id}/registrations` |
| `DELETE` | `/api/v1/x/content.events/events/{id}/registrations/{rid}` |
| `GET` | `/api/v1/x/content.events/me/registrations` |
| `GET` | `/api/v1/x/content.events/upcoming` |
| `PUT` | `/api/v1/x/content.events/events/{id}/occurrences/{date}` |
| `DELETE` | `/api/v1/x/content.events/events/{id}/occurrences/{date}` |
| `GET` | `/api/v1/x/content.events/calendars/{id}/ical` |
| `GET` | `/api/v1/x/content.events/events/{id}/ical` |
| `GET` | `/api/v1/x/content.faq/elements/{id}/questions` |
| `GET` | `/api/v1/x/content.faq/elements/{id}/feed` |
| `GET` | `/api/v1/x/content.team/groups` |
| `GET` | `/api/v1/x/content.team/fields` |
| `GET` | `/api/v1/x/content.team/elements/{id}/members` |
| `GET` | `/api/v1/x/core.attachment/elements/{id}/file` |
| `GET` | `/api/v1/x/core.blocks/blocks` |
| `GET` | `/api/v1/x/core.blocks/blocks/{id}/placements` |
| `GET` | `/api/v1/x/core.carousel/shown` |
| `GET` | `/api/v1/x/core.carousel/targets` |
| `GET` | `/api/v1/x/core.carousel/carousels` |
| `POST` | `/api/v1/x/core.carousel/carousels` |
| `PUT` | `/api/v1/x/core.carousel/carousels/{id}` |
| `DELETE` | `/api/v1/x/core.carousel/carousels/{id}` |
| `GET` | `/api/v1/x/core.carousel/carousels/{id}/slides` |
| `POST` | `/api/v1/x/core.carousel/carousels/{id}/slides` |
| `PUT` | `/api/v1/x/core.carousel/carousels/{id}/slides/{slide}` |
| `DELETE` | `/api/v1/x/core.carousel/carousels/{id}/slides/{slide}` |
| `PUT` | `/api/v1/x/core.carousel/carousels/{id}/order` |
| `POST` | `/api/v1/x/core.carousel/carousels/{id}/refresh` |
| `GET` | `/api/v1/x/core.comments/elements/{id}/comments` |
| `POST` | `/api/v1/x/core.comments/elements/{id}/comments` |
| `PUT` | `/api/v1/x/core.comments/comments/{id}` |
| `DELETE` | `/api/v1/x/core.comments/comments/{id}` |
| `POST` | `/api/v1/x/core.comments/comments/{id}/approve` |
| `GET` | `/api/v1/x/core.comments/moderation` |
| `PUT` | `/api/v1/x/core.comments/moderation` |
| `GET` | `/api/v1/x/core.comments/settings` |
| `PUT` | `/api/v1/x/core.comments/settings` |
| `DELETE` | `/api/v1/x/core.favorites/{type}/{id}` |
| `PUT` | `/api/v1/x/core.favorites/order` |
| `GET` | `/api/v1/x/core.favorites/` |
| `POST` | `/api/v1/x/core.favorites/` |
| `POST` | `/api/v1/x/core.html/edit-html` |
| `POST` | `/api/v1/x/core.html/tasks/{id}/{n}` |
| `POST` | `/api/v1/x/core.html/to-markdown` |
| `GET` | `/api/v1/x/core.menu/menus` |
| `GET` | `/api/v1/x/core.menu/menus/{id}` |
| `POST` | `/api/v1/x/core.menu/menus` |
| `PUT` | `/api/v1/x/core.menu/menus/{id}` |
| `DELETE` | `/api/v1/x/core.menu/menus/{id}` |
| `GET` | `/api/v1/x/core.properties/types` |
| `POST` | `/api/v1/x/core.properties/trend` |
| `GET` | `/api/v1/x/core.properties/defs` |
| `POST` | `/api/v1/x/core.properties/defs` |
| `GET` | `/api/v1/x/core.properties/elements/{id}/blocks` |
| `PUT` | `/api/v1/x/core.properties/elements/{id}/blocks/{block}` |
| `GET` | `/api/v1/x/core.properties/me/defs` |
| `POST` | `/api/v1/x/core.properties/me/defs` |
| `PUT` | `/api/v1/x/core.properties/me/defs/{id}` |
| `DELETE` | `/api/v1/x/core.properties/me/defs/{id}` |
| `PUT` | `/api/v1/x/core.properties/defs/{id}` |
| `DELETE` | `/api/v1/x/core.properties/defs/{id}` |
| `GET` | `/api/v1/x/core.properties/databases/{id}/views` |
| `POST` | `/api/v1/x/core.properties/databases/{id}/views` |
| `PUT` | `/api/v1/x/core.properties/settings/{id}` |
| `GET` | `/api/v1/x/core.properties/subscriptions` |
| `POST` | `/api/v1/x/core.properties/subscriptions` |
| `DELETE` | `/api/v1/x/core.properties/subscriptions/{id}` |
| `POST` | `/api/v1/x/core.properties/query` |
| `POST` | `/api/v1/x/core.properties/query.csv` |
| `POST` | `/api/v1/x/core.properties/query.xlsx` |
| `POST` | `/api/v1/x/core.properties/report` |
| `GET` | `/api/v1/x/core.properties/values` |
| `DELETE` | `/api/v1/x/core.properties/views/{id}` |
| `GET` | `/api/v1/x/core.properties/keys` |
| `GET` | `/api/v1/x/core.properties/elements/{id}` |
| `GET` | `/api/v1/x/core.properties/new` |
| `PUT` | `/api/v1/x/core.properties/elements/{id}` |
| `GET` | `/api/v1/x/core.properties/elements/{id}/hidden` |
| `POST` | `/api/v1/x/core.properties/elements/{id}/hidden/{key}/show` |
| `DELETE` | `/api/v1/x/core.properties/elements/{id}/hidden/{key}` |
| `GET` | `/api/v1/x/core.properties/refs` |
| `GET` | `/api/v1/x/core.properties/history/{id}` |
| `GET` | `/api/v1/x/core.reactions/{type}/{id}` |
| `GET` | `/api/v1/x/core.reactions/batch` |
| `POST` | `/api/v1/x/core.reactions/{type}/{id}` |
| `DELETE` | `/api/v1/x/core.reactions/{type}/{id}/users/{uid}` |
| `GET` | `/api/v1/x/core.reactions/settings` |
| `PUT` | `/api/v1/x/core.reactions/settings` |
| `POST` | `/api/v1/x/core.share/check` |
| `POST` | `/api/v1/x/core.share/share` |
| `GET` | `/api/v1/x/core.tasks/elements/{id}/tasks` |
| `POST` | `/api/v1/x/core.tasks/elements/{id}/tasks` |
| `PUT` | `/api/v1/x/core.tasks/tasks/{id}/status` |
| `GET` | `/api/v1/x/example.notice/tones` |
| `GET` | `/api/v1/x/macro.shell/commands` |
| `POST` | `/api/v1/x/macro.shell/commands` |
| `DELETE` | `/api/v1/x/macro.shell/commands/{hash}` |
| `POST` | `/api/v1/x/macro.shell/commands/{hash}/approve` |
| `POST` | `/api/v1/x/macro.shell/commands/{hash}/revoke` |
| `GET` | `/api/v1/x/mfa.email/me` |
| `DELETE` | `/api/v1/x/mfa.email/me` |
| `GET` | `/api/v1/x/mfa.network/me` |
| `PUT` | `/api/v1/x/mfa.network/me` |
| `GET` | `/api/v1/x/mfa.network/users/{id}` |
| `PUT` | `/api/v1/x/mfa.network/users/{id}` |
| `GET` | `/api/v1/x/mfa.totp/me` |
| `DELETE` | `/api/v1/x/mfa.totp/me` |
| `GET` | `/api/v1/x/mfa.webauthn/credentials` |
| `DELETE` | `/api/v1/x/mfa.webauthn/credentials/{id}` |
| `GET` | `/api/v1/x/signature.smime/settings` |
| `PUT` | `/api/v1/x/signature.smime/settings` |
| `GET` | `/api/v1/x/signature.smime/certs` |
| `POST` | `/api/v1/x/signature.smime/certs` |
| `GET` | `/api/v1/x/signature.smime/certs/{id}` |
| `PATCH` | `/api/v1/x/signature.smime/certs/{id}` |
| `DELETE` | `/api/v1/x/signature.smime/certs/{id}` |
| `POST` | `/api/v1/x/signature.smime/certs/{id}/revocation` |
| `GET` | `/api/v1/x/signature.smime/me` |
| `POST` | `/api/v1/x/office.collabora/test` |
| `POST` | `/api/v1/x/office.m365/test` |
| `GET` | `/api/v1/x/office.onlyoffice/file/{id}` |
| `POST` | `/api/v1/x/office.onlyoffice/callback/{id}` |
| `POST` | `/api/v1/x/office.onlyoffice/test` |
| `GET` | `/api/v1/x/search.external/status` |
| `POST` | `/api/v1/x/search.external/test` |
| `POST` | `/api/v1/x/search.external/reindex` |
| `GET` | `/api/v1/x/site.seo/status` |
| `POST` | `/api/v1/x/site.stats/hit` |
| `POST` | `/api/v1/x/site.stats/searched` |
| `GET` | `/api/v1/x/site.stats/summary` |
| `GET` | `/api/v1/x/site.stats/elements/{id}` |
| `GET` | `/api/v1/x/site.stats/elements/{id}/readers` |
| `GET` | `/api/v1/x/site.stats/export` |
| `PUT` | `/api/v1/x/site.stats/elements/{id}/public` |
| `GET` | `/api/v1/x/site.stats/instances` |
| `GET` | `/api/v1/x/site.stats/props` |
| `GET` | `/api/v1/x/site.stats/reports` |
| `GET` | `/api/v1/x/site.stats/reports/{plugin}/{report}` |
| `GET` | `/api/v1/x/site.seo/elements/{id}/meta` |
| `GET` | `/api/v1/x/site.seo/categories/{id}/meta` |
| `PUT` | `/api/v1/x/site.seo/categories/{id}/meta` |
| `GET` | `/api/v1/x/site.seo/redirects` |
| `POST` | `/api/v1/x/site.seo/redirects` |
| `POST` | `/api/v1/x/site.seo/redirects/import` |
| `DELETE` | `/api/v1/x/site.seo/redirects/{id}` |
| `GET` | `/api/v1/x/workflow.process/meta` |
| `GET` | `/api/v1/x/core.waf/status` |
| `GET` | `/api/v1/x/security.crowdsec/status` |
| `GET` | `/api/v1/x/security.crowdsec/alerts` |
| `GET` | `/api/v1/x/security.crowdsec/decisions` |
| `DELETE` | `/api/v1/x/security.crowdsec/decisions/{id}` |
| `GET` | `/api/v1/x/security.crowdsec/allowlist` |
| `PUT` | `/api/v1/x/security.crowdsec/allowlist` |
| `POST` | `/api/v1/x/chat.nextcloud/webhook` |
| `GET` | `/api/v1/x/chat.nextcloud/me` |
| `POST` | `/api/v1/x/chat.nextcloud/me/code` |
| `PUT` | `/api/v1/x/chat.nextcloud/me` |
| `DELETE` | `/api/v1/x/chat.nextcloud/me` |
| `GET` | `/api/v1/x/chat.nextcloud/status` |
| `POST` | `/api/v1/x/chat.nextcloud/test` |
| `POST` | `/api/v1/x/chat.teams/messages` |
| `GET` | `/api/v1/x/chat.teams/me` |
| `POST` | `/api/v1/x/chat.teams/me/code` |
| `PUT` | `/api/v1/x/chat.teams/me` |
| `DELETE` | `/api/v1/x/chat.teams/me` |
| `GET` | `/api/v1/x/chat.teams/status` |
| `POST` | `/api/v1/x/chat.teams/test` |
| `POST` | `/api/v1/x/call.bigbluebutton/calls` |
| `GET` | `/api/v1/x/call.bigbluebutton/calls` |
| `GET` | `/api/v1/x/call.bigbluebutton/calls/{id}/join` |
| `GET` | `/api/v1/x/call.bigbluebutton/status` |
| `POST` | `/api/v1/x/call.bigbluebutton/test` |
| `GET` | `/api/v1/x/storage.nextcloud/me` |
| `POST` | `/api/v1/x/storage.nextcloud/me/connect` |
| `POST` | `/api/v1/x/storage.nextcloud/me/connect/finish` |
| `DELETE` | `/api/v1/x/storage.nextcloud/me` |
| `GET` | `/api/v1/x/storage.nextcloud/files` |
| `POST` | `/api/v1/x/storage.nextcloud/import` |
| `POST` | `/api/v1/x/storage.nextcloud/export` |
| `POST` | `/api/v1/x/storage.nextcloud/test` |
| `GET` | `/api/v1/x/uni.campusonline/status` |
| `POST` | `/api/v1/x/uni.campusonline/test` |
| `GET` | `/api/v1/x/uni.campusonline/elements/{id}/courses` |
| `GET` | `/api/v1/x/uni.campusonline/elements/{id}/courses/{uid}` |
| `GET` | `/api/v1/x/storage.m365/me` |
| `POST` | `/api/v1/x/storage.m365/me/connect` |
| `GET` | `/api/v1/x/storage.m365/callback` |
| `DELETE` | `/api/v1/x/storage.m365/me` |
| `GET` | `/api/v1/x/storage.m365/files` |
| `POST` | `/api/v1/x/storage.m365/import` |
| `POST` | `/api/v1/x/storage.m365/export` |
| `GET` | `/api/v1/x/storage.m365/status` |
| `POST` | `/api/v1/x/storage.m365/test` |
| `GET` | `/api/v1/x/workflow.process/elements/{id}/instances` |
| `POST` | `/api/v1/x/workflow.process/elements/{id}/instances` |
| `GET` | `/api/v1/x/workflow.process/instances/{id}` |
| `GET` | `/api/v1/x/workflow.process/instances/{id}/files/{field}` |
| `POST` | `/api/v1/x/workflow.process/instances/{id}/actions` |
| `POST` | `/api/v1/x/workflow.process/instances/{id}/sign` |
| `POST` | `/api/v1/x/workflow.process/instances/{id}/cancel` |
| `POST` | `/api/v1/x/workflow.process/instances/{id}/deadline` |
| `GET` | `/api/v1/x/workflow.process/tasks` |
| `GET` | `/api/v1/x/workflow.process/elements/{id}/triggers` |
| `POST` | `/api/v1/x/workflow.process/elements/{id}/triggers/{trigger}/secret` |
| `POST` | `/api/v1/x/workflow.process/hooks/{id}/{trigger}` |
| `GET` | `/api/v1/x/workflow.process/me/deputy` |
| `PUT` | `/api/v1/x/workflow.process/me/deputy` |
| `DELETE` | `/api/v1/x/workflow.process/me/deputy` |
| `GET` | `/api/v1/x/workflow.process/links/info` |
| `POST` | `/api/v1/x/workflow.process/links/act` |
| `GET` | `/api/v1/x/workflow.process/elements/{id}/stats` |
| `GET` | `/api/v1/x/content.forms/meta` |
| `GET` | `/api/v1/x/content.forms/elements/{id}/start` |
| `POST` | `/api/v1/x/content.forms/elements/{id}/submit` |
| `GET` | `/api/v1/x/content.forms/submissions/recent` |
| `GET` | `/api/v1/x/content.forms/elements/{id}/submissions` |
| `GET` | `/api/v1/x/content.forms/elements/{id}/submissions.csv` |
| `GET` | `/api/v1/x/content.forms/elements/{id}/submissions.xlsx` |
| `GET` | `/api/v1/x/content.forms/submissions/{sid}` |
| `DELETE` | `/api/v1/x/content.forms/submissions/{sid}` |
| `GET` | `/api/v1/x/content.forms/submissions/{sid}/files/{n}` |

### Sonstige
- **Cluster-Netz** (Instanz-Administration): `GET /api/v1/instance/cluster` liefert `{mode, network, nodes}` (je Knoten `id`, `addr`, `seen_at`, `alive`, `cert_until`, `revoked_at`); `POST /api/v1/instance/cluster/tokens` erzeugt ein Token zum Beitreten (`{token, expires_at}`, 10 Minuten, einmal, nur mit frischer Anmeldung); `POST /api/v1/instance/cluster/join` `{token}` lässt diesen Knoten beitreten, nur über seine Kommandozeile (`ewiki cluster join`); `DELETE /api/v1/instance/cluster/nodes/{id}` widerruft einen Knoten (frische Anmeldung). `PUT /api/v1/instance/cluster/security` `{key_exchange, signature}` wählt die Verfahren (nur aus den Listen `key_exchanges` und `signatures` der Antwort von `GET`; frische Anmeldung); `POST /api/v1/instance/cluster/authority` erneuert die Zertifizierungsstelle mit dem Signaturverfahren der Einstellungen (frische Anmeldung).

| Methode | Pfad |
|---|---|
| `GET` | `/tls-allowed` |
| `GET` | `/api/v1/drafts` |
| `POST` | `/api/v1/drafts` |
| `GET` | `/api/v1/drafts/{id}` |
| `PUT` | `/api/v1/drafts/{id}` |
| `DELETE` | `/api/v1/drafts/{id}` |
| `POST` | `/api/v1/drafts/{id}/publish` |
| `DELETE` | `/api/v1/drafts/{id}/schedule` |
| `GET` | `/api/v1/templates` |
| `GET` | `/api/v1/templates/{id}` |
| `POST` | `/api/v1/templates` |
| `PUT` | `/api/v1/templates/{id}` |
| `POST` | `/api/v1/templates/{id}/fill` |
| `DELETE` | `/api/v1/templates/{id}` |
| `GET` | `/api/v1/permissions` |
| `GET` | `/api/v1/permissions/overview` |
| `GET` | `/api/v1/feeds/categories/{id}` |
| `GET` | `/api/v1/resolve` |
| `GET` | `/api/v1/not-found` |
| `GET` | `/api/v1/prerender` |
| `GET` | `/api/v1/wopi/files/{id}` |
| `POST` | `/api/v1/wopi/files/{id}` |
| `GET` | `/api/v1/wopi/files/{id}/contents` |
| `POST` | `/api/v1/wopi/files/{id}/contents` |
| `GET` | `/api/v1/instance/sites` |
| `POST` | `/api/v1/instance/sites` |
| `PATCH` | `/api/v1/instance/sites/{name}` |
| `DELETE` | `/api/v1/instance/sites/{name}` |
| `GET` | `/api/v1/instance/admins` |
| `POST` | `/api/v1/instance/admins` |
| `DELETE` | `/api/v1/instance/admins/{id}` |
| `GET` | `/api/v1/instance/cluster` |
| `POST` | `/api/v1/instance/cluster/tokens` |
| `POST` | `/api/v1/instance/cluster/join` |
| `DELETE` | `/api/v1/instance/cluster/nodes/{id}` |
| `PUT` | `/api/v1/instance/cluster/security` |
| `POST` | `/api/v1/instance/cluster/authority` |
