# Plugins entwickeln

Diese Seite beschreibt **Core-Plugins**: Sie werden mit dem Wiki kompiliert, laufen im Wiki-Prozess und nutzen die interne Schnittstelle `internal/coreplugin` (Go) und `@ewiki/coreplugin` (Frontend). Beide ändern sich mit dem Kern. Für Plugins anderer Anbieter gibt es ein stabiles SDK, bei dem jedes Plugin als eigener, abgeschotteter Prozess läuft; es ist noch im Aufbau und läuft vorerst im Entwicklungsmodus eines Wikis, siehe [sdk-plugins.md](sdk-plugins.md).

Ein Plugin ist ein Verzeichnis unter `plugins/` mit:

```
plugins/acme_kanban/
  plugin.json          Manifest (Pflicht)
  plugin.go            Go-Paket, registriert sich in init() (Pflicht)
  migrations/0001_*.sql  eigene Tabellen (optional)
  locales/en.json, de.json  UI-Texte (optional, en ist Referenz)
  web/index.ts         Frontend-Teil (optional), web/style.css
  *_test.go            Tests (empfohlen)
```

Vollständige Beispiele im Repository:

| Beispiel | zeigt |
|---|---|
| `plugins/example_notice` | Elementtyp, der von `core.html` erbt, eigene API-Route, Übersetzungen, Frontend-Editor, der den Basis-Editor wiederverwendet |
| `plugins/theme_cms_modern` | Template, das von einem anderen Template erbt (`theme.cms`), mit eigenen Vorgaben |
| `plugins/core_menu` | Elementtyp mit eigener API (Menüs sind Elemente, `element.go`), Wächter mit einem Recht des Plugins, Widgets an Template-Positionen, eigene Admin-Seite |
| `plugins/auth_local` | Anmeldeverfahren |

## Manifest (`plugin.json`)

```json
{
  "id": "acme.kanban",
  "name": "Kanban board",
  "version": "1.0.0",
  "description": "Agile board as element type",
  "author": "ACME",
  "repo": "github.com/acme/ewiki-kanban",
  "kinds": ["element"],
  "extends": ["core.html"],
  "frontend": true
}
```

- `id`: eindeutig, Kleinbuchstaben, Punkte (`hersteller.name`), höchstens 64 Zeichen. Das Verzeichnis heißt üblicherweise wie die ID mit `_` statt `.`.
- `kinds` (**Pflicht**, einer oder mehrere): `element` (Elementtyp), `macro`, `auth` (Anmeldung), `mfa` (Anmeldefaktor), `signature` (Signaturverfahren), `storage` (Speicher & Cloud), `office`, `search`, `notification`, `workflow`, `menu`, `template`, `integration` (Fremdsysteme), `general`. Die Administration gruppiert die Plugins nach dem ersten Eintrag. Ein Manifest ohne oder mit unbekanntem Typ wird weder installiert noch geladen.
- `extends`: Plugins, auf denen dieses aufbaut. Ein Plugin ist nur aktiv, solange alle Basis-Plugins aktiv sind.
- `required`: kann nicht deaktiviert werden (nur für Kern-Plugins).
- `default_off`: wird mitgeliefert, ist aber aus, bis die Administration es einschaltet (`plugins.enabled`), zum Beispiel die Web Application Firewall `core.waf`.
- `frontend`: `true`, wenn `web/index.ts` existiert.
- `element_parts` {#element-parts}: die Teile von Elementseiten, die das Plugin als Bausteine mitbringt, je mit `id` (die Plugin-ID oder die Plugin-ID mit einem Namen dahinter), `position` (die Vorgabe-Position auf der Seite, eine der Positionen `element-…`; leer: nur dort, wo platziert) und optional `type` (nur auf Seiten dieses Elementtyps des Plugins). Beispiel: `{"id": "content.faq.search", "position": "element-header", "type": "content.faq"}`. Jeder Baustein der Art `element` (`registerSlot({ kind: 'element' })`, `registerWidgetControl`, `registerElementExtension`, `registerPageAction`) muss hier stehen; sonst meldet die Oberfläche einen Fehler in der Konsole. Die Oberfläche nimmt die Vorgabe-Position aus dem Manifest. Der Server kennt die Teile (`GET /api/v1/site`, `element_parts`), setzt sie nur an Positionen einer Seite und im Layout eines Elementtyps nur die dieses Typs (sonst `400`). Die Teile des Kerns stehen in `internal/content/elementparts.go`.
- `template_wishes` {#template-wishes} (nur Templates, höchstens 30): die Standard-Bausteine, die sich ein Template an seinen Positionen wünscht, nie Inhalte (Entscheidung des Projektinhabers, 29.11.2026). Jeder Wunsch ist entweder `{"block": "core.search", "position": "header-tools"}` (ein Baustein ohne Inhalt) oder `{"id": "footer-links", "instance": "core.menu", "names": {"en": "Footer links"}, "position": "footer-2"}` (eine leere Instanz: `core.menu`, `core.carousel` oder `core.blocks`, ein Inhaltsblock, der in einer Kategorie liegt; `names` sind reiner Text). Die Position muss eine des Templates sein. Unter *Administration → Templates → Platzierungen* legt der Knopf *Standard-Bausteine anlegen* an, was fehlt, und platziert es auf der Ebene Website dieses Templates; bestehende Platzierungen bleiben, eine Instanz entsteht nur einmal. Ein Plugin bietet eine Art leerer Instanzen mit `host.Content.RegisterInstanceKind` an (`Create` prüft die Rechte der aufrufenden Person, `Exists`, ob eine Instanz noch da ist). Beispiel: [`plugins/theme_cms/plugin.json`](../../../plugins/theme_cms/plugin.json). Ein Template aus Daten nennt dieselben Wünsche in seinem Design (`wishes`, im Designer unter *Standard-Bausteine*); ein Plugin, das Templates anbietet, implementiert `content.TemplateWishesSource`.
- `color_scheme` (nur Templates): `system`, `light` oder `dark`, das Farbschema, wenn die Person keines gewählt hat. Damit sagt das Template, dass seine Farben aus den Farbvariablen des Kerns kommen (hell und dunkel); der Kern setzt dann die Klasse `ewc-dark`. Ohne das Feld hat das Template nur helle Farben, und die Wahl der Person gilt dafür nicht. Mit dem Feld fügt der Kern dem Template die Einstellung *Farbschema als Vorgabe* hinzu (`color_scheme`, siehe Template-Einstellungen), mit diesem Wert als Vorgabe; ein Template meldet diese Einstellung nicht selbst an.

## Rechte (Pflicht)

Jedes Plugin, das etwas erlaubt oder verbietet, **deklariert seine Rechte im Manifest**. Nicht deklarierte Schlüssel lehnt der Kern ab (`HasPerm` liefert `false` und schreibt einen Fehler ins Log), damit Administratoren alle Rechte zentral sehen und vergeben können (*Administration → Rollen* und *→ Berechtigungen*, Kategorie-Einstellungen).

```json
"permissions": [
  { "key": "acme.kanban.create", "scope": "category", "label": "Create boards",
    "description": "Create boards and change or delete your own ones.", "presets": ["editor"] },
  { "key": "acme.kanban.admin", "scope": "category", "label": "Board administrator",
    "description": "Change and delete all boards of the category.", "presets": ["manager"],
    "implies": ["acme.kanban.create"] },
  { "key": "acme.kanban.export", "scope": "global", "label": "Export all boards", "presets": ["authenticated"] }
]
```

- `key`: beginnt mit der Plugin-ID (`acme.kanban.…`), Kleinbuchstaben, Punkte. Ein umbenannter Schlüssel ist ein neues Recht – bestehende Zuweisungen gehen verloren.
- `scope`: `category` – wird in Kategorie-Regeln vergeben und vererbt; `global` – wird Rollen zugewiesen (Administration → Rollen).
- `label`, `description`: **nur Englisch** im Manifest. Übersetzungen liefern Sie in den Locale-Dateien als `perm.<key>` und `perm.<key>_help` (siehe *UI-Texte*). `en.json` muss alle Schlüssel enthalten, die andere Sprachen übersetzen (der Test `plugins/all` prüft das).
- `presets`: in welchen Vorlagen das Recht enthalten ist. Kategorie: `reader` ⊂ `editor` ⊂ `manager` (ein Recht im Editor-Preset ist auch im Manager-Preset). Global: `authenticated` = alle angemeldeten Benutzer haben es standardmäßig (in der Administration änderbar).
- `guests` (nur Kategorie-Rechte): das Recht darf auch Gästen gegeben werden, weil es ohne Konto funktioniert (Lesen, nie Schreiben oder etwas an eigenen Dingen); mit `"presets": [..., "guest"]` steckt es in der Vorlage *Gast*. Ohne die Angabe lehnt der Server es in Regeln für Gäste ab und lässt es für Gäste bei jeder Prüfung weg.
- `implies`: wer dieses Recht hat, hat auch die genannten (z. B. *admin* → *create*).
- `group` (optional): Überschrift in der Rechte-Auswahl; Standard ist der Plugin-Name.
- `instance` (optional): der Elementtyp des Plugins, auf dessen Instanzen (ein Blog, ein Formular …) dieses Kategorie-Recht auch einzeln vergeben werden kann (*Rechte* auf der Seite der Instanz, `GET`/`PUT /api/v1/elements/{id}/rights`). Plugins mit Instanzen melden `<plugin>.manage` an (Einstellungen und Rechte der Instanz), bei einer Instanz mit Inhalten dazu die Einzelrechte `.write` (neue Inhalte), `.edit_own`, `.delete_own`, `.edit` (alle ändern, schließt `.edit_own` ein) und `.delete` (alle löschen, schließt `.delete_own` ein); geprüft wird mit `host.CanInstance` (der Kern ergänzt die Rechte aus der Kategorie: wer sie verwaltet, hat alle). Vorbild: `plugins/content_blog/plugin.json`. Hält eine Instanz Inhalte (Beiträge, Fragen …), implementiert ihr Elementtyp `content.InstanceScoper` (Kategorien und Elementtypen ihrer Inhalte); die Oberfläche legt Inhalte dann mit `via` an (`POST /api/v1/elements`, `/drafts`, `/categories` mit `"via": <Instanz-ID>`, im Editor `/c/<Kategorie>/new?type=…&via=<Instanz-ID>`), nie über eigene Routen.

Die fünf Grundrechte einer Kategorie bleiben im Kern: `view`, `edit`, `create`, `delete` (für **Elemente**) und `manage` (die **Kategorie selbst**: Texte, Einstellungen, Unterkategorien, Berechtigungen). Kategorie-Administratoren (`core.categories.admin`) haben überall `manage`, sehen aber Inhalte nur mit `view`.

**Eigenes oder alles:** Bewährt ist ein Recht zum Anlegen, mit dem man nur *eigene* Objekte ändert und löscht, und ein Admin-Recht für alle Objekte. Ändert ein Admin fremde Objekte, protokollieren Sie die Änderung ausführlich (`audit.Log(ctx, host.DB, action, entityType, id, before, after)`) und benachrichtigen den Ersteller (`host.Notify`). Vorbild: `plugins/workflow_process` (`guard.go`).

Prüfen im Go-Teil:

```go
// global
if err := host.RequirePerm(r, "acme.kanban.export"); err != nil { return nil, err } // 403
if host.HasPerm(ctx, "acme.kanban.export") { … }
// in einer Kategorie (benanntes Recht oder Grundrecht "edit")
if !host.Can(ctx, categoryID, "acme.kanban.create") { return nil, apperr.Forbidden() }
// für einen anderen Benutzer (z. B. vor einer Benachrichtigung)
host.UserCan(ctx, uid, categoryID, acl.View)
// Benutzer aus Benutzern, Gruppen und Rollen auflösen
ids, _ := host.Members(ctx, users, groups, roles)
```

Elementtypen können zusätzlich `content.Guard` implementieren: `CheckCreate(ctx, svc, categoryID)` wird vor dem Anlegen, `CheckChange(ctx, svc, el, oldBody, newBody)` vor dem Speichern, Verschieben und Löschen aufgerufen (`newBody == nil` bei Löschen/Verschieben), ebenso beim Wiederherstellen einer alten Version und beim Zurücksetzen einer Kategorie (dort wird ein abgelehntes Element übersprungen). **Auch ein neues Element** wird so geprüft: beim Anlegen (auch aus einem Entwurf oder beim Import) und beim Duplizieren mit `oldBody == nil`, `el.ID == 0` und `el.CreatedByID` = der anlegenden Person, für jede Sprache. Ein Inhalt, den eine Änderung nicht haben dürfte, darf also auch nicht neu angelegt oder kopiert werden. Beim Kopieren einer ganzen Kategorie wird in der Kategorie des Originals geprüft, und ein abgelehntes Element wird nicht mitkopiert. `el.CreatedByID` ist der Ersteller.

Im Frontend: `hasPerm('acme.kanban.export')` für globale Rechte, `el.permissions` / `category.permissions` enthält die Grundrechte und benannten Rechte der aktuellen Kategorie. Die Oberfläche blendet nur aus – entscheidend ist immer die Prüfung im Backend.

Admin-Seiten (`registerAdminPage`) geben mit `permission: 'acme.kanban.export'` an, wer sie sieht; ohne Angabe nur Administratoren. Mit `area` wählen sie, wo das Menü der Verwaltung sie aufführt: `auth` (Anmeldung), `people` (Personen und Rechte), `appearance` (Darstellung), `content` (Inhalte), `integrations` (Anbindungen), `security` (Sicherheit und Datenschutz) oder `operations` (Betrieb); ohne Angabe stehen sie unter *Erweiterungen*.

Elementtypen, deren Elemente an einer Stelle verwaltet werden (Menüs, Karussells), melden diese Verwaltung mit `registerTypeAdmin({ type, permission, render })` an: Sie erscheint unter *Administration → Inhalte → Nach Typ* über den Verwendungen des Typs, auch bevor es das erste Element gibt. Ein Baustein mit Instanzen kann beim Platzieren anbieten, eine neue anzulegen (`registerSlot({ …, create: { label, permission, run } })`; `run` liefert die neue Instanz, die gleich platziert wird).

### Erweiterungspunkte im Frontend

| Funktion | Wofür |
|---|---|
| `registerElementExtension({ id, order, label, placement: 'top' \| 'bottom', render(el) })` | Bereich einer Seite, z. B. Kommentare, Eigenschaften; ein Element-Baustein (siehe unten) mit der Vorgabe `element-footer` (mit `top`: `element-header`) |
| `registerCategoryExtension({ id, order, render(category) })` | Bereich unter dem Inhalt einer Kategorie |
| `registerOverviewColumns({ id, options(categoryId), values(ids, keys, lang) })` | weitere Spalten der Tabelle einer Kategorie-Übersicht (das Eigenschaften-Plugin bietet die Eigenschaften an); Werte nur mit den Rechten der lesenden Person |
| `registerPageAction({ id, order, label, render(target) })` | Knopf in den Aktionen einer Seite oder Kategorie (Teilen, Favorit); auf Seiten ein Element-Baustein mit der Vorgabe `element-toolbar`, auf Kategorieseiten der Baustein `core.category.action/<id>` (Punkte werden zu `_`) mit der Vorgabe `category-toolbar` |
| `registerSlot({ id, position, label, render(position) })` | Baustein an einer Position der Vorlage; `position` ist nur die Vorgabe – Verwaltung, Kategorien und (wenn erlaubt) jede Person platzieren ihn anderswo oder blenden ihn aus (*Platzierung*), deshalb folgt `id` der Namensraum-Regel (`<Plugin-ID>.<Name>`) und `label` benennt ihn dort. `position: '*'` für alle Positionen (der Baustein platziert seine Instanzen selbst, z. B. Menüs). `render` darf ein Promise liefern – `null` lässt die Position leer (wichtig, damit leere Positionen ausgeblendet bleiben). Mit `kind: 'element'` ist es ein **Element-Baustein**: Er passt nur in die Positionen einer Seite (`element-header`, `element-toolbar`, `element-content` mit dem Inhalt selbst (`core.element.body`), `element-aside`, `element-footer`; jede Vorlage hat sie) und bekommt die Seite als drittes Argument (`render(position, key, { target, view })`). Die Seite einer Kategorie nutzt dieselben Positionen; ihre Teile (z. B. `core.category.title`) sind Element-Bausteine, die nur dort erscheinen und `{ category }` bekommen. `single: true`: Den Baustein gibt es nur einmal je Seite (nur seine erste Platzierung gilt). `always: true` hält einen Baustein erreichbar: Ist er nirgends platziert, erscheint er an der ersten Position seiner Art. Eine Element-Seite wird in einem Aufbau gelesen und bearbeitet; die Teile der Bearbeitung (`kind: 'element'`, `editing: 'only'`, z. B. `core.editor.tags`) stehen in den Bereichen der Bearbeitung (`element-info`, `element-format`, `element-properties`, `element-fields`, `element-controls`) oder an jeder anderen Position der Seite, gibt es je Seite einmal, und sie behalten, was eingegeben wurde. **Kacheln des Dashboards** sind Bausteine mit `kind: 'dashboard'` (Positionen `dashboard-wide`, `dashboard-1` bis `dashboard-3`); `tile(title, content, more)` liefert den Rahmen mit Überschrift. Eine Kachel lädt ihre Daten mit den Rechten der Person und gibt ohne Anmeldung `null` zurück (Beispiel: `plugins/core_favorites`) |
| `registerWidgetControl({ id, type, key, label, position, order })` | Bedienelement eines Widgets (Suche, „Neuer Beitrag“ …) als Element-Baustein auf den Seiten des Element-Typs `type`. Auf seiner eigenen Seite ruft das Widget zu Beginn `claimWidgetControls(id, root)` auf; ist das `true`, übergibt es seine Bedienelemente mit `provideWidgetControls(id, root, { key: (page) => Node })`, statt sie selbst zu zeigen. Jeder Aufruf erzeugt ein neues Element, denn ein Baustein kann mehrfach platziert sein. In andere Seiten eingebettet, zeigt das Widget sie selbst (Beispiel: `plugins/content_blog`) |
| `registerProfileSection({ id, order, render() })` | Abschnitt in „Mein Profil“ |
| `registerPublishOption({ id, render(ctx) })` | Feld im Dialog „Veröffentlichen mit Optionen“; im Backend `host.Content.RegisterPublishOption(id, option)` mit `Apply(ctx, svc, el, value)` |
| `registerReactions(provider)` / `reactionBar(type, id, title)` / `prefetchReactions(type, ids)` | Reaktionsleiste eines Plugins (z. B. `core.reactions`) an eigenen Objekten anzeigen; ohne Plugin liefert `reactionBar` `null` |
| `registerEditField({ id, order, render(ctx) })` | Teil im Bearbeiten **jedes** Elementtyps (z. B. Eigenschaften); der Wert geht als `fields[id]` mit dem Speichern, Veröffentlichen und in Entwürfe. Im Backend `host.RegisterElementField(f)` mit `content.ElementField` (`Check` mit den Rechten des Aufrufers, `Store` in der Transaktion des Elements); `content.ElementFieldAlways` wird auch ohne gesendeten Wert geprüft (Vorgaben, berechnete Werte) |
| `registerCategorySettingsTab({ id, order, label, visible(c), render(panel, c) })` | eigener Reiter in den Kategorie-Einstellungen |
| `sourcesEditor(label, value, { categoryId, kinds, extra, help })` → `{ el, get }` | Liste beliebig vieler Quellen; ohne `kinds` alle zu Elementen aufgelösten Arten (Kategorie ± Unterkategorien, Schlagwort, Elementtyp, einzelne Elemente, Suche, Eigenschaften-Filter) plus `extra` (z. B. `['feed']`), mit `kinds` genau diese (z. B. `['calendar','ical']`); Wert im Textformat `category:12+sub; tag:hr`. Makro-Parameter vom Typ `custom:sources` bzw. `custom:sources.feeds` nutzen es automatisch. `registerSourceKind({ kind, label, element, render })` ergänzt eigene Arten. Eine eigene zu Elementen aufgelöste Art: im Go-`init` `content.RegisterElementSourceKind(kind)`, im Setup `host.Content.RegisterSourceResolver(kind, func(ctx, value, lang, limit) ([]int64, error))` (höchstens `limit` IDs = Einstellung `lists.max_items`; die Rechte prüft der Kern), im Frontend `element: true`. Quellen haben einen `Mode` (`""` = einschließen, `content.ModeExclude` = `-`, `content.ModeRequire` = `+`); `content.WithDefault(list, catID)` ergänzt die eigene Kategorie, wenn nichts eingeschlossen wird. Im Backend `content.ParseSources` / `ParseSourcesKinds`, `svc.ResolveSources(ctx, list)` → `*SourceSet` und `ListOptions{Sources: set}` (Rechte der Lesenden; eigene SQL über `content.SourceSQL(set, arg)`, nur einschränkend `svc.ResolveNarrowing` + `content.MatchSQL`). **Listen mit Seiten:** `content.ListParams(def)` an die Makro-Parameter hängen (`limit`, `paginate`, `per_page`), im Render `pg := mc.Paging(def)`, laden mit `Limit: pg.Size(), Offset: pg.Offset()` und `mc.Pager(pg, total)` ausgeben – Seitenwechsel ohne Neuladen übernimmt der Kern; externe Feeds und Kalender über `host.Feeds.Items(ctx, url, n)` bzw. `host.Feeds.Calendar(ctx, url)` (zwischengespeichert, SSRF-geschützt) |
| `registerMacroParamControl(name, (value, ctx) => ({ el, get }))` | eigenes Eingabefeld für Makro-Parameter vom Typ `custom:<name>` (Go: `content.MacroParam{Type: "custom:<name>"}`); `ctx.params()` liefert die übrigen Parameter, `ctx.categoryId` die Kategorie. `getMacroParamControl(name)` verwendet ein registriertes Feld auch in Editoren von Elementtypen; `option_labels` beschriftet Auswahlwerte je Sprache |
| `userPicker`, `groupPicker`, `subjectsEditor` | Personen/Gruppen wählen, Liste von Berechtigten (Benutzer, Gruppen, Rollen, angemeldete Personen, alle) wie `acl.Subject`; im Backend `acl.MatchesAny(subjects, principal)` |
| `registerMenuStyle({ id, label, itemFields, render(menu, helpers) })` | eigene Darstellung waagrechter Menüs (Beispiel `core.megamenu`); `itemFields: ['description']` blendet Beschreibungsfelder in der Menüverwaltung ein |
| `registerPersonAction({ id, label(person), visible?(person), run(person) })` | Eintrag im **Menü an Namen von Personen** und ein Knopf auf der Personenseite (z. B. ein Chat- oder Video-Plugin: „Anruf“). `id` trägt die Plugin-ID (`<plugin-id>.<name>`, nie `core.`); `person` ist, was die betrachtende Person sehen darf (`GET /api/v1/people/{id}`: `id`, `display_name`, `handle`, `card`, `email` nur wenn erlaubt, `self`). `visible` entscheidet je Person (nur, was die betrachtende Person tun darf; ein Fehler blendet den Eintrag aus). Der Kern bietet *Profil öffnen* und *E-Mail senden*. Eigene Namen zeigen Sie mit `personName(name, id)` (die ID nur so, wie der Server sie sendet, siehe API-Referenz „Personen“); Server-HTML mit `<span data-person="ID">Name</span>` wird mit `enhancePeople(root)` zum selben Menü. Braucht ein Eintrag Daten vom Server, prüft das Plugin sie in seiner eigenen Route mit den Rechten des Aufrufers |

Im Backend liefert `host.Content.Path(ctx, "element"|"category", id)` die lesbare Adresse (`/…`), `host.Content.Resolve(ctx, path)` löst Adressen, Kurz-URLs und frühere Adressen auf.

### Benachrichtigungen, Veröffentlichen-Optionen, Seitenaktionen

- `notify.RegisterKind("acme.kanban.assigned", "acme.kanban.kind")` deklariert eine Art von Benachrichtigung (Benutzer schalten die E-Mail dazu im Profil ab); `notify.RegisterKindOff(…)` für Arten, deren E-Mails erst eingeschaltet werden müssen (z. B. Reaktionen). Senden: `host.Notify.Send(ctx, userIDs, notify.Message{Kind: …, EntityType: "element", EntityID: id, Link: "/e/12", Text: func(lang string) (string, string) { … }})`. Der Absender selbst wird nie benachrichtigt; prüfen Sie vorher mit `UserCan`, ob der Empfänger das Ziel sehen darf.
- **Benachrichtigungen dürfen nie verloren gehen.** Zwei Wege, je nachdem, wo die Änderung gespeichert wird:
  - *Das Plugin speichert selbst* (Kommentar, Reaktion, Aufgabe …): in derselben Transaktion benachrichtigen – `host.Notify.SendQ(ctx, tx, userIDs, msg)` bzw. `host.Mail.Enqueue(ctx, tx, …)`. Fehler zurückgeben, nicht nur protokollieren: Dann wird entweder beides gespeichert oder nichts, und der Aufrufer erfährt es. Empfänger in der Transaktion mit `host.Auth.LoadPrincipalQ(ctx, tx, id)` laden (nie eine zweite Verbindung holen, solange eine gehalten wird). Erwähnungen in eigenem Text: `core_mentions.NotifyTx(ctx, tx, …)`.
  - *Das Plugin reagiert auf gespeicherte Seiten oder Kategorien:* `host.Content.OnChangeDurable("acme.kanban", func(ctx, event, entityType string, id int64) error { … })` statt `OnChange`. Der Kern schreibt jede Änderung in derselben Transaktion wie den Inhalt in die Warteschlange `change_events`, ruft den Hook nach dem Commit auf und wiederholt ihn nach einem Fehler oder Absturz, bis er `nil` liefert (nach 1, 2, 4 … Minuten, höchstens stündlich; mit den Rechten des Kontos, das die Änderung gemacht hat). Der Hook kann deshalb **mehrfach** für dieselbe Änderung laufen und muss das vertragen – z. B. „schon benachrichtigt“ und die Benachrichtigung in einer Transaktion speichern. `OnChange` bleibt für alles, was verloren gehen darf (Caches, Statistik). Speichert ein Plugin Daten eines Elements außerhalb der Revisionen (z. B. Termine eines Kalenders), meldet es die Änderung in seiner eigenen Transaktion mit `after, err := host.Content.TouchTx(ctx, tx, elementID)` und ruft `after()` nach dem Commit auf; `Touch` ohne Transaktion ist nur noch für Änderungen gedacht, deren Benachrichtigung verloren gehen darf.
- `@Erwähnungen` in eigenen Texten: `core_mentions.Notify(ctx, "acme.card", id, categoryID, title, link, text)` (tut nichts, wenn das Plugin deaktiviert ist).
- `registerPublishOption({ id, render })` fügt dem Dialog *Veröffentlichen mit Optionen* ein Feld hinzu; der Wert kommt im Backend über `content.RegisterPublishOption` an (Beispiel: `plugins/core_carousel`).
- `registerPageAction({ id, order, render(target) })` fügt einen Knopf in die Aktionen einer Seite oder Kategorie ein (Beispiel: `plugins/core_share`).

## Go-Teil

```go
package acme_kanban

import (
	"embed"
	"io/fs"
	"net/http"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
)

//go:embed plugin.json
var manifest []byte

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed locales/*.json
var locales embed.FS

type Plugin struct{}

func init() { coreplugin.Register(&Plugin{}) }

func (p *Plugin) Manifest() coreplugin.Manifest   { return coreplugin.ParseManifest(manifest) }
func (p *Plugin) Migrations() fs.FS        { s, _ := fs.Sub(migrations, "migrations"); return s }
func (p *Plugin) Locales() fs.FS           { s, _ := fs.Sub(locales, "locales"); return s }

func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterElementType(&BoardType{})
	// -> GET /api/v1/x/acme.kanban/boards/{id}
	host.Handle("GET", "/boards/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var cat int64
		if err := host.DB.QueryRow(r.Context(), `SELECT category_id FROM elements WHERE id=$1`, id).Scan(&cat); err != nil {
			return nil, apperr.NotFound("board")
		}
		if !host.ACL.Can(r.Context(), identity.From(r.Context()), cat, acl.View) {
			return nil, apperr.ErrForbidden
		}
		return map[string]any{"id": id}, nil
	})
	return nil
}
```

Wichtig:

- `Setup` wird beim Start für **jedes** kompilierte Plugin aufgerufen. Alles, was über den `Host` registriert wird (Routen, Elementtypen, Anmeldeverfahren), ist automatisch inaktiv, solange das Plugin deaktiviert ist. Routen antworten dann mit 404.
- **Berechtigungen immer selbst prüfen**: `identity.From(ctx)` liefert den Aufrufer (nil = Gast), `host.ACL.Can(...)` die Kategorie-Rechte, `coreplugin.RequireAdmin(r)` prüft Administratoren. Die Dienste in `host.Content` prüfen Berechtigungen bereits selbst.
- Handler geben `(Wert, error)` zurück. Der Wert wird als JSON gesendet, `apperr`-Fehler werden mit passendem Status gesendet. Mit `h.NoContent{}` und `h.Created{V: x}` steuern Sie Status 204 und 201.
- Migrationen heißen `NNNN_name.sql` und laufen einmal je Datenbank in einer Transaktion. Bis zum ersten Release des Wikis werden Änderungen direkt in die bestehenden Dateien geschrieben (es gibt keine alten Stände); ab dann wird eine veröffentlichte Migration nie mehr verändert, Änderungen kommen in eine neue Datei (Regeln in `CLAUDE.md`). Präfixen Sie Tabellennamen (`plugin_acme_…`).
- Einstellungen: `host.Settings()` liefert den Abschnitt `plugin_settings.<id>` (gespeichert in der Datenbank, Festwerte aus `config.yaml`). Regeln für Einstellungen einer einzelnen Instanz prüft der Wächter des Elementtyps (`content.Guard`), zum Beispiel das Karussell beim Schalter für interne Adressen.
- Für Änderungen am Inhalt schreiben Sie mit `audit.Log(...)` ins Protokoll.

### Instanzen und Zustand

Jede App (jede Site in einem Prozess) bekommt eine eigene Instanz Ihres Plugins: Das mit `coreplugin.Register` angemeldete Objekt ist nur die Vorlage. Hat die Nullform Ihres Typs nicht alles, was er braucht, liefern Sie mit `NewInstance()` eine fertige Instanz (`coreplugin.Factory`). Halten Sie Zustand im Plugin-Objekt (`p.host` aus `Setup`), nicht in Paketvariablen. Braucht Code ohne Zugriff auf die Instanz (Renderer, Hooks) sie trotzdem, nutzen Sie `coreplugin.PerSite[T]`: `Set(host, v)` in `Setup`, `Get(ctx)` beim Aufruf. Gefunden wird die Instanz der App aus dem Kontext (`identity.Scope`); sie wird entfernt, wenn die App schließt. So stören sich zwei Apps derselben Site in einem Prozess nicht (Tests, eine Kommandozeile im Server-Prozess).

### Elementtypen

```go
type ElementType interface {
	TypeID() string                                           // "acme.kanban"
	Labels() map[string]string                                // {"en": "Board", "de": "Board"}
	Normalize(body json.RawMessage) (json.RawMessage, error)  // prüfen + bereinigen vor dem Speichern
	Render(ctx context.Context, rc content.RenderContext, body json.RawMessage) (string, error) // sicheres HTML
	Text(body json.RawMessage) string                         // Klartext für die Volltextsuche
	EmptyBody() json.RawMessage                               // Inhalt eines neuen Elements
}
```

Versionierung, Übersetzungen, Papierkorb, Rechte und Suche übernimmt der Kern für jeden Elementtyp. `Render` muss sicheres HTML liefern. Verwenden Sie `core_html.Policy()` bzw. `core_html.ToHTML()` für Benutzertexte.

### Vererbung

Ein Plugin baut auf einem anderen auf, indem es dessen Typ **einbettet** und nur das Abweichende überschreibt (`plugins/example_notice/plugin.go`):

```go
type Type struct{ core_html.Type }      // erbt Normalize, Text, ...

func (t *Type) TypeID() string { return "example.notice" }
func (t *Type) Render(ctx context.Context, rc content.RenderContext, raw json.RawMessage) (string, error) {
	// eigene Darstellung, nutzt core_html.ToHTML
}
```

Tragen Sie die Basis in `extends` ein.

### Makros

Makros stehen im Seiteninhalt als `<div data-macro="name" data-params='{"key":"value"}'>Inhalt</div>` und werden bei jeder Anzeige mit den Rechten des Betrachters gerendert (innere Makros zuerst).

```go
type Macro interface {
	Name() string                      // "acme.weather"
	Labels() map[string]string         // Name im Makro-Dialog
	Description() map[string]string
	Params() []content.MacroParam      // Felder im Dialog: text, textarea, number, select, bool, url
	HasBody() bool                     // umschließt Inhalt (Boxen, Abschnitte, ...)
	Render(ctx context.Context, mc content.MacroContext) (string, error)
}
host.RegisterMacro(&Weather{})
```

Optionale Schnittstellen:

```go
func (Weather) Inline() bool    { return true } // im Text: :acme.weather[Wien]{days=3}; der Text ist der Parameter "text"
func (Weather) Toolbar() string { return "☀" }  // eigener Knopf in der Werkzeugleiste des Editors (Symbol)
// ein Makro mit Inhalt, der an Trennlinien in Teile zerfällt (Reiter, Spalten …): Der Editor beginnt
// es mit zwei Teilen und bietet „+ Tag“ zum Anfügen; Titled: die erste Überschrift eines Teils ist sein Titel
func (Forecast) Parts() content.MacroParts { return content.MacroParts{Labels: map[string]string{"en": "Day", "de": "Tag"}, Titled: true} }
```

Auswahl-Optionen ohne eigene `OptionLabels` bekommen allgemeine Namen (Größen, Ausrichtungen, Farben …), wenn sie dazugehören; alle anderen benennen Sie selbst, der Makro-Dialog zeigt nie einen bloßen Wert.

`host.RegisterPictureMacro(m)` statt `host.RegisterMacro(m)`: Der visuelle Editor zeigt das Ergebnis eines Makros ohne Inhalt schon beim Bearbeiten und zeichnet es neu, wenn sich seine Parameter ändern (`POST /api/v1/elements/preview` mit den Rechten der bearbeitenden Person). Nur für Makros, die billig sind und keine Nebenwirkungen haben – keine Anfragen an andere Server, keine Befehle, nichts wird geschrieben.

`content.Memo(ctx, key, fn)` berechnet einen Wert einmal je Darstellung einer Seite statt einmal je Makro (Schlüssel beginnen mit der Plugin-ID und nennen das Element), zum Beispiel alles, was ein Makro in jeder Zeile einer Tabelle braucht. `host.RegisterStatusProvider(p)` macht ein Plugin zur Quelle der Werte, die das Makro „status“ mit dem Parameter `property` zeigt (das tut das Plugin `core.properties`).

In Markdown steht ein Makro als Direktive: `::name{a=b}` (ohne Inhalt), `:::name{a=b}` … `:::` (mit Inhalt) oder `:name[Text]{a=b}` (im Text); gerendert wird daraus der obige Platzhalter.

`MacroContext` enthält den `RenderContext` (Element, Kategorie, Sprache, Betrachter, `Service` für Abfragen mit dessen Rechten), die Parameter, den **bereits bereinigten** Inhalt (`Body`) und die Überschriften der Seite (`Headings`). Alles andere, was das Makro ausgibt, muss es selbst maskieren (`html.EscapeString`). Links prüfen Sie mit `core_layout.SafeURL`. Fehler erscheinen als Hinweis auf der Seite, nicht als Fehlerseite. Der Makro-Dialog im Editor erscheint automatisch (`GET /api/v1/macros`).

### Arten der Zustimmung {#consent}

Fragt die Administration nach der Zustimmung zu Cookies, listet der Banner Arten auf. Ein Plugin, das über das Notwendige hinaus etwas im Browser speichert oder lädt (zum Beispiel eine Statistik), meldet eine eigene Art an und fragt vorher:

```ts
import { consentGiven, onConsentChange, registerConsentCategory, t } from '@ewiki/coreplugin';

registerConsentCategory({ id: 'acme.stats', label: () => t('acme.stats'), description: () => t('acme.stats_help') });
if (consentGiven('acme.stats')) startStats();
onConsentChange(() => { if (!consentGiven('acme.stats')) stopStats(); });
```

Die ID beginnt mit der Plugin-ID. Ohne Banner (abgeschaltet) ist `consentGiven` `false`: Das Plugin fragt dann auf eigene Weise (wie die zwei Klicks bei Einbettungen) oder tut nichts.

### Personenbezogene Daten {#personal-data}

Ein Plugin mit einer Tabelle, die eine Person nennt (Verweis auf `users(id)`, eine Spalte wie `user_id`, `created_by`, `email`), meldet sie in `Setup` an, einmal je Art personenbezogener Daten:

```go
host.RegisterPersonalData("comments", "plugin_comments.author_id:own", "plugin_comments.deleted_by:handle", "plugin_comments.author:name")
```

Eine Spalte enthält die Kennung des Kontos; `:handle` kennzeichnet eine mit dem Handle (`username@provider`), `:email` eine mit einer E-Mail-Adresse, `:name` eine mit einem Namen, wie er geschrieben wurde (angezeigt, nicht gezählt). Die Texte sind die Übersetzungen `<plugin-id>.privacy.<name>.name`, `.what`, `.purpose`, `.basis`, `.retention` und `.recipients` auf Englisch und Deutsch. Sie erscheinen im Profil jeder Person und im Verzeichnis der Verarbeitungstätigkeiten. `TestPersonalDataComplete` scheitert, solange eine Tabelle mit einer Person zu keiner Art gehört.

Ein abschließendes `:own` kennzeichnet die Spalte, über die eine Zeile der Person selbst gehört (ein Kommentar, den sie geschrieben hat, ihre Einstellungen). Eine Kopie der Daten einer Person enthält diese Zeilen vollständig. Zeilen, die über andere Spalten gefunden werden, teilt die Person mit anderen (eine Seite, die sie bearbeitet hat, ein Eintrag, den sie freigegeben hat); die Kopie enthält davon nur einen Verweis: Kennungen, Zeiten, die Art des Eintrags und die Spalte mit der Person, nie den Inhalt. Spalten mit anderen Personen werden geleert. Geheimnisse kommen nie in eine Kopie: Spalten, deren Name hash, secret, token, password, key, code und Ähnliches nennt, und eine kurze Liste weiterer (`privacy.Withheld` in `internal/privacy/withheld.go`). Benennen Sie eine Spalte mit einem Geheimnis entsprechend.

### Daten für Berichte {#data}

Bausteine und Plugins können Daten für Berichte in einer Tabelle des Kerns ablegen (`element_data`): ein Eintrag je Verwendung eines Bausteins (oder je Eintrag eines Plugins) an einem Element und einer Sprache. Berichte lesen sie mit den Rechten der lesenden Person – nur Einträge von Elementen, die sie sehen darf, nie aus dem Papierkorb, unsichtbare Elemente nur auf Wunsch.

Ein Plugin meldet zuerst eine **Datenart** mit Schema an (in `Setup`). Die Art beginnt mit der Plugin-ID; eine neue `Version` baut die Daten aus den neuesten Fassungen aller Seiten neu auf (Hintergrundaufgabe `data.rebuild`, auch `POST /api/v1/admin/data/rebuild`).

```go
host.RegisterDataKind(content.DataKind{
	Kind: "acme.risk", Version: 1, Labels: map[string]string{"en": "Risks", "de": "Risiken"},
	Fields: []content.DataField{
		{Key: "level", Type: content.DataChoice, Options: []string{"low", "high"}, Column: content.ColState, Required: true},
		{Key: "due", Type: content.DataDay, Column: content.ColDay},
		{Key: "owner", Type: content.DataPerson, Column: content.ColPerson},
		{Key: "title", Type: content.DataText, Max: 200, Column: content.ColLabel},
	},
	MaxPerElement: 100,
})
```

Feldtypen: `text`, `long`, `choice`, `day`, `time`, `number`, `bool`, `person`, `page`, `list`. Ein Feld kann zusätzlich in einer indizierten Spalte für Filter und Sortierung liegen (`state`, `day`, `at`, `person`, `num`, `ref`, `label`; je Spalte ein Feld). Jeder Eintrag wird gegen das Schema geprüft (unbekannte Felder, falsche Typen und mehr als 32 KB werden abgelehnt).

**Bausteine mit Daten** implementieren `content.DataMacro`. Beim Speichern, Wiederherstellen oder Kopieren einer Fassung findet der Kern die Verwendungen des Bausteins im Text und speichert, was `Data` liefert – in derselben Transaktion wie die Fassung, damit ein Bericht nie einen Stand zeigt, der nicht gespeichert wurde.

```go
func (Risk) DataKind() string { return "acme.risk" }
func (Risk) Data(ctx context.Context, u content.DataUse) (map[string]any, error) {
	return map[string]any{"level": u.Params["level"], "title": u.Params["title"]}, nil // nil: nichts ablegen
}
```

`DataUse` enthält die Parameter, den reinen Text und das HTML im Baustein, die Sprache und die Nummer des Bausteins auf der Seite. Bausteine in einem Baustein, der seinen Inhalt nur manchen Lesenden zeigt, legen keine Daten ab (dieser Baustein implementiert `content.ConditionalMacro`); ebenso Bausteine in Bausteinen eines abgeschalteten Plugins.

**Plugins** schreiben eigene Einträge mit `host.PutData(ctx, tx, elementID, lang, kind, idx, data)` – am besten in der Transaktion der Änderung, aus der sie folgen – und entfernen sie mit `host.DeleteData`. Das Speichern einer Seite berührt sie nicht.

**Lesen:** `Service.QueryData(ctx, content.DataQuery{Kind: …, Category: …, States: …, From: …, To: …, Person: …, Sort: "-day", Limit: 50})` (höchstens 500 je Antwort); `Complete` ist falsch, solange eine Art aufgebaut wird. API: `GET /api/v1/data` und `GET /api/v1/data/{kind}`; CLI: `ewiki data kinds`, `ewiki data query KIND`. Elementtypen mit Bausteinen in HTML implementieren `content.MacroHTMLer` (wie `core.html`).

### Dateien in eigenen Tabellen

Speichert ein Plugin Datei-Hashes außerhalb von Element-Inhalten, meldet es die Spalte an, damit die Aufräumfunktion die Dateien nicht löscht: `host.Files.AddReference("plugin_acme_items", "data")`. Ausliefern mit Rechteprüfung: `host.Files.Get` und `host.Files.Serve` (siehe `plugins/workflow_process`).

### E-Mail, Hintergrundjobs, Übersetzungen im Backend

- `host.Mail.Enqueue(ctx, tx, mail.Message{To, Cc, From, ReplyTo, Subject, Text, HTML, Source, Ref, Owner})` schreibt eine E-Mail in den Postausgang, am besten in derselben Transaktion wie die auslösende Änderung. Versand pro Empfänger, Wiederholungen ohne Limit bei vorübergehenden Fehlern, Rückläufer und der Fall „kein Mailserver“ sind Sache des Kerns. `Owner` bestimmt, wer bei endgültigen Fehlern informiert wird: 0 = die angemeldete Person, die die Nachricht auslöst, -1 = niemand (z. B. für Erinnerungen). Ist E-Mail abgeschaltet (`host.Mail.Enabled()` = false), wird nichts erzeugt. `host.Mail.Users(ctx, tx, ids)` liefert Adresse, Sprache und Benachrichtigungswünsche (`u.Wants("tasks")`).
- `host.T(ctx, lang, "acme.mail.subject", map[string]string{"name": …})` übersetzt Texte aus den Locale-Dateien des Plugins (z. B. für E-Mails in der Sprache des Empfängers).
- `host.RegisterWorker("sync", 30*time.Second, func(ctx) error)` registriert einen Hintergrundjob `<plugin-id>.sync`; er läuft nur, solange das Plugin aktiv ist, im Cluster auf einer Instanz zur selben Zeit. Verwenden Sie trotzdem `FOR UPDATE SKIP LOCKED`.
- `host.Webhooks.Emit(ctx, webhook.Event{Name: "acme.ticket_closed", CategoryID: cat, Object: webhook.Object{Type: "ticket", ID: id, Title: t, URL: "/e/12#ticket-5"}, Data: map[string]any{…}})` meldet ein Ereignis an die konfigurierten Webhooks (Warteschlange, Wiederholungen und Formate Teams/Slack/JSON übernimmt der Kern). Eigene Ereignisnamen müssen in `webhook.Events` stehen, damit Administratoren sie auswählen können; Texte für Teams/Slack kommen aus `webhook.text.<name>` (Platzhalter: `title`, `actor`, `site` und die Schlüssel aus `Data`).
- `host.RegisterSearchBackend(b)` bindet eine externe Suchmaschine an (`content.SearchBackend`, siehe `plugins/search_external`). Die Tabelle `search_changes` protokolliert jede Änderung am Suchindex.

### Grenzwerte (Limits) {#limits}

Technische Grenzen eines Plugins (Größen, Anzahlen, Wartezeiten) stehen nicht fest im Code, sondern im Manifest. Administratoren sehen und ändern sie zusammen mit denen des Kerns unter **Administration → Experteneinstellungen**.

```go
func (p *Plugin) Manifest() coreplugin.Manifest {
	return coreplugin.Manifest{ID: "acme.forms", /* … */
		Limits: []limits.Def{{Key: "acme.forms.answer_kb", Group: "requests", Unit: "kb", Default: 256, Min: 16, Max: 16384,
			Label: "Size of a form answer", Help: "Largest answer a form accepts."}}}
}

func (p *Plugin) Setup(h *coreplugin.Host) error {
	// die Route nimmt Körper bis zu diesem Grenzwert an (sonst gilt die allgemeine Grenze: 64 kB ohne Anmeldung, 1 MB mit)
	h.BodyLimit("POST", "/forms/{id}/answers", "acme.forms.answer_kb")
	h.Handle("POST", "/forms/{id}/answers", p.answer)
	return nil
}

max := h.Limit("acme.forms.answer_kb") // aktueller Wert, jederzeit
```

- Der Schlüssel beginnt mit der Plugin-ID. Einheiten: `kb`, `mb`, `bytes`, `count`, `seconds`, `per_second`, `days`.
- `Label` und `Help` sind englisch; Übersetzungen als UI-Texte `limit.<key>` und `limit.<key>.help`.
- Für Seiteninhalte den Grenzwert des Kerns verwenden: `h.BodyLimit("POST", "/…", limits.RequestContentKB)`.
- Uploads streamen (`multipart`) und mit `limits.RequestUpload` anmelden; dann gilt `storage.max_upload_mb`.

### Eingehende Nachrichten anderer Systeme und Ereignisse

- `h.Signed("POST", "/hooks/{id}")` meldet eine Route an, die andere Systeme aufrufen (eingehende Webhooks): Der Aufrufer ist dort **immer anonym** – Sitzungen und API-Keys zählen nie, ein CSRF-Header ist nicht nötig. Der Handler prüft die Signatur selbst (`hmac.Equal`, Zeitstempel gegen Wiederholungen) und antwortet bei jedem Fehler gleich (`403`). Es gelten die Größen- und Ratengrenzen für Gäste.
- `host.Webhooks.Listen(func(ctx, q, ev) error)` erhält jedes Ereignis (`element.*`, `category.*`, `comment.create`, `form.submitted`, `workflow.*`, `user.*`, `group.*` …) **in der Transaktion der Änderung** (`q`), bevor Webhooks eingereiht werden. Wer in `q` schreibt, sollte einen Savepoint nehmen (`q.(pgx.Tx).Begin`), damit ein eigener Fehler die Änderung nicht verhindert. Teures gehört in eine Warteschlange und einen Worker.

### Geheimnisse

Geheimnisse in eigenen Tabellen mit `host.Secrets.Seal(wert, secrets.AAD("tabelle", schlüssel))` speichern und mit `Open` lesen (bei `secrets.mode: plain` unverändert) und die Spalte mit `secrets.Register(secrets.Column{…})` anmelden, damit „rewrap“ sie findet. Geheimnisse im Inhalt eines Elementtyps nie im Body speichern: `Prepare` legt sie mit `secrets.PutRef` ab und schreibt nur den Verweis in den Body, `SecretRefs(body)` nennt die Verweise (sie werden beim Speichern an das Element gebunden), gelesen wird mit `secrets.GetRef(ctx, db, host.Secrets, elementID, ref)`.

### Rechte in Plugin-Routen

`host.Content.ElementCategory(ctx, elementID, acl.View)` liefert die Kategorie eines Elements und prüft dabei das Recht (404 statt 403, wenn das Element nicht sichtbar ist). `host.Content.Require(ctx, categoryID, perm)` prüft ein Recht auf einer Kategorie.

### Inhalte auflisten, Feeds, eigene Daten eines Elements

- `host.Content.ElementBody(ctx, id, lang)` liefert Typ, gespeicherten Inhalt und Kategorie eines Elements für alle, die es sehen dürfen. So lesen Elementtypen ihre Einstellungen in eigenen API-Routen.
- `host.Content.Scope(ctx, categoryID, recursive)` liefert die Kategorie und (mit `recursive`) die sichtbaren Unterkategorien. `host.Content.ListIn(ctx, content.ListOptions{Categories, Lang, Order, Tag, Limit, Offset, WithContent, Exclude})` listet deren Elemente mit Titel, Anrisstext, Autor und optional gerendertem Inhalt. `host.Content.SearchIn(ctx, q, tags, lang, limit, scope)` sucht nur in diesen Kategorien.
- Das Paket `internal/feed` schreibt Atom und RSS (`feed.Write` mit ETag und 304) und baut Einträge aus Listen (`feed.FromListing`). Persönliche Feed-Links: `host.Auth.FeedContext(r)` wertet `?token=` aus (nur für Feed- und Kalender-Routen verwenden).
- `internal/catlist` bündelt, was kategoriebasierte Elementtypen brauchen (Konfiguration mit Kategorie und Einleitung, Rechte im Bereich, Routen zum Anlegen von Einträgen und Unterkategorien, Feed). Beispiele sind `plugins/content_blog` und `plugins/content_faq`.
- Ein Elementtyp kann `content.Preparer` implementieren (`Prepare(ctx, svc, categoryID, lang, title, body)`), um einen Inhalt vor der Prüfung mit den Rechten des Aufrufers zu ergänzen. Blog und FAQ legen so die Quell-Kategorie an, wenn keine gewählt wurde (`catlist.PrepareSource`).
- Ein Elementtyp kann `content.Reference` implementieren (`Source(body) int64`): Er zeigt dann eine andere Seite. Der Kern lädt sie mit den Rechten der lesenden Person und gibt Titel und Inhalt des Originals aus, dazu `source` in der Elementansicht; die Knöpfe der Seite wirken auf das Original. Verweise stehen nicht im Suchindex und zeigen nie einen weiteren Verweis (Beispiel: `content.category.page`).
- Speichert ein Elementtyp Daten außerhalb seiner Versionen (z. B. Termine eines Kalenders), meldet er Änderungen mit `host.Content.Touch(ctx, elementID)`. Dann werden Beobachter informiert und der Gäste-Cache geleert. Änderungen über die API (POST/PUT/DELETE) leeren den Cache ohnehin.

### Anmeldeverfahren

```go
type PasswordProvider interface {
	ID() string    // z. B. "ldap" -> Identitäten heißen name@ldap
	Name() string
	Authenticate(ctx context.Context, username, password string) (*auth.ExternalIdentity, error)
}
host.RegisterAuthProvider(&MyProvider{})
```

Für Browser-Verfahren (OAuth, SAML, …) implementieren Sie `auth.RedirectProvider` (`Start`, `Callback`) und registrieren ihn mit `host.RegisterRedirectProvider`. Der Kern kümmert sich um State, Nonce und PKCE-Verifier (serverseitig gespeichert), um die Einmalverwendung, die Sitzung und den Rücksprung. Mit `Configured() bool` blenden Sie ein unkonfiguriertes Verfahren auf der Login-Seite aus. Gruppen und Rollen ordnen Sie mit `auth.MappingFromSettings(settings).Apply(identity)` zu (siehe `plugins/auth_oidc`).

**Mehrere Instanzen:** Soll ein Verfahren mehrfach einrichtbar sein, bauen Sie mit `auth.NewInstanceSet(base, host.Settings, mk)` einen Satz von Providern, einen je Eintrag in `instances` plus den Basis-Provider, und registrieren ihn mit `coreplugin.RegisterAuthInstances(host, set)` bzw. `coreplugin.RegisterRedirectInstances(host, set)`. `mk(id, settings)` erhält die Anbieter-ID (`base` oder `base-<id>`) und eine Funktion, die immer die aktuellen Einstellungen dieser Instanz liefert. `ID()` muss diese ID zurückgeben und `ExternalIdentity.Provider` auf sie setzen. Mit `Settings()` (Interface `auth.SettingsProvider`) steht die Instanz in der Vorschau zur Verfügung. Die Admin-Seite baut `renderAuthProviderPage(el, {pluginId, base, title, help, fields, extra})` aus dem Frontend-SDK: Auswahl, Anlegen und Entfernen von Instanzen, Einstellungsformular und Vorschau.

**Faktoren der Anmeldung (MFA-Plugins, Typ `mfa`):** Implementieren Sie `auth.MFAMethod` (`ID`, `DefaultFactor`, `Enrolled`, `Challenge`, `Verify`) und registrieren Sie sie mit `host.RegisterMFAMethod`. Die Faktornummer legt die Administration fest (Plugin-Einstellung `factor`, Vorschlag `DefaultFactor`); der Kern fragt die Kette ab und hält den Zustand von `Challenge` bis `Verify` serverseitig fest. Optionale Schnittstellen: `auth.MFAEnroller` (`BeginEnroll`/`FinishEnroll`: Einrichten im Profil und während einer Anmeldung, die mehr Faktoren braucht), `auth.MFASilent` (`Passes`: ohne Abfrage, z. B. Netz), `auth.MFAResetter` (Zurücksetzen durch Administratoren), `auth.MFABulk` (`EnrolledAmong` für Listen), `auth.PasswordlessMethod` (darf Faktor 1 sein und stellt die Person selbst fest) und `auth.AccessGuard` (`host.RegisterAccessGuard`: prüft jede Anmeldung und Anfrage). Ein Plugin, das jede Anfrage ansieht, bevor das Wiki sie bearbeitet (nur Kern-Plugins, zum Beispiel `core.waf`), implementiert `coreplugin.RequestFilter` (`FilterRequest(r, clientIP)`, angemeldet mit `host.RegisterRequestFilter`): Es läuft nach der Anmeldung und den Grenzen für Anfragen, darf den Inhalt lesen, muss `r.Body` aber mit denselben Bytes lesbar lassen und lehnt eine Anfrage ab, indem es einen `apperr`-Fehler zurückgibt. Eigene Endpunkte zum Ändern von Faktoren rufen `auth.RequireRecentSignIn` auf. Im Frontend fügt `registerMFAMethodUI({id, label, render, enroll, profile})` den Schritt der Anmeldung, das Einrichten und den Teil in *Mein Profil → Anmeldefaktoren* hinzu; `mfaCodeForm` und `enrollFactor` helfen dabei, `registerUserAdminField` ergänzt den Dialog „Benutzer bearbeiten“ (Beispiele: `plugins/mfa_totp`, `mfa_email`, `mfa_network`, `mfa_webauthn`). `webauthnCreate`/`webauthnGet` übernehmen die Umwandlung der WebAuthn-Optionen.

**Signaturverfahren (Plugins, Typ `signature`):** Implementieren Sie `signature.Method` (`ID` = Plugin-ID, `Level` `advanced`/`qualified`, `Label`, `Available`, `Begin` → Herausforderung `webauthn` oder `redirect`, `Finish` → Nachweis als JSON) und registrieren Sie es mit `host.RegisterSignatureMethod`; `signature.RegisterVerifier` (aus `init`) prüft den Nachweis offline, auch in `ewiki signature verify`. Wer etwas signieren lässt, ruft `host.Signatures.Begin` mit Zweck, Referenz, Anforderung und dem Datensatz (der Kern bildet daraus kanonisches JSON und SHA-256) und schließt in der eigenen Transaktion mit `Complete` ab – dessen Prüffunktion baut den Datensatz neu und vergleicht den Hash. `RegisterViewer(zweck, …)` legt fest, wer Nachweise sieht. Faktoren mit Schlüsseln (`mfa.webauthn`) bieten dafür `auth.KeySigner` an. Im Frontend: `signatureMethods`, `signChallenge`, `openSignature` (Beispiel: `plugins/signature_passkey`, Nutzung: `workflow.process`).

**E-Mails signieren und zweites Siegel:** `host.Mail.SetSigner(x)` setzt einen `mail.Signer` (`SignDetached(ctx, from, msgID, content)` → detached CMS in DER oder `nil` für unsigniert; ein Fehler hält die E-Mail im Postausgang, `mail.ErrHold` für gewolltes Anhalten). Den MIME-Rahmen (`multipart/signed`) baut der Kern. `host.Signatures.SetCMSSealer(f)` siegelt Signatur-Nachweise zusätzlich; `signature.RegisterCMSVerifier` (in `init`) prüft das Siegel auch offline. Beispiel: `plugins/signature_smime`.

**Single Logout:** Ein Browser-Verfahren kann `auth.LogoutProvider` (`LogoutURL`: Abmelden beim Anbieter) und `auth.LogoutHandler` (`HandleLogout`: Nachrichten des Anbieters an `/api/v1/auth/sso/<id>/logout`) implementieren. Die Sitzung speichert dafür `ExternalIdentity.SessionID` und `LogoutHint`. Nachrichten-IDs, die nur einmal gelten dürfen, prüft `host.Auth.ReplayCache(prefix).Consume` über alle Instanzen des Servers hinweg.

Geben Sie `auth.ErrUnknownUser` zurück, wenn der Benutzer unbekannt ist (dann wird das nächste Verfahren geprüft), und `auth.ErrBadCredentials` bei falschem Passwort. `ExternalIdentity.Groups` wird bei jedem Login als Gruppenmitgliedschaft synchronisiert.

## Frontend-Teil (`web/index.ts`)

```ts
import { api, h, registerEditor, registerSlot, registerAdminPage, registerTemplate, getEditor, t } from '@ewiki/coreplugin';
import './style.css';

export function register(): void {
  // Editor für den eigenen Elementtyp
  registerEditor('acme.kanban', (container, body, ctx) => {
    const ta = h('textarea', { class: 'ew-input', 'aria-labelledby': ctx.labelId });
    ta.value = JSON.stringify(body);
    container.append(ta);
    return { getBody: () => JSON.parse(ta.value) };
  });

  // Widget an einer Template-Position
  registerSlot({ id: 'acme.kanban.widget', position: 'sidebar', order: 30,
    render: async () => h('p', null, t('acme.kanban.hello')) });

  // Seite im Admin-Bereich (/app/admin/kanban)
  registerAdminPage({ id: 'kanban', area: 'content', label: () => t('acme.kanban.admin'),
    render: async (el) => { el.append(h('h1', null, t('acme.kanban.admin'))); } });
}
```

- Einstellungsseiten: `pluginSettingsForm('acme.kanban', [{ key: 'url', label: t('…') }, …])` erzeugt ein barrierefreies Formular, das die Einstellungen speichert (Werte, die `config.yaml` festlegt, werden nur angezeigt) (Typen `text`, `secret`, `bool`, `number`, `list`, `map`, `select`, `textarea`, `image` – Upload, gespeichert wird der SHA-256-Hash, ausgeliefert unter `/api/v1/files/{hash}` –, `color` – `#rrggbb`, `groups` – Kennungen von Gruppen, gewählt mit der Gruppenauswahl, `file` – eine hochgeladene Datei beliebiger Art, gespeichert als SHA-256; `accept` schränkt die Auswahl ein). Ein `bool`-Feld mit `disabled: true` lässt sich nicht einschalten (ausgegraut; ein eingeschaltetes bleibt bedienbar, damit man es ausschalten kann). `MAPPING_FIELDS()` ergänzt die Gruppen- und Rollen-Zuordnung.
- **Überholte Antworten verwerfen:** Wenn Sie bei jeder Eingabe eine Abfrage starten (Suche, Personensuche), schützen Sie die Anzeige mit `newest()`: einmal `const fresh = newest();` anlegen, in der Ladefunktion `const current = fresh();` und nach dem `await` `if (!current()) return;`. Sonst kann eine ältere, langsamere Antwort das Ergebnis einer neueren überschreiben.
- Dateien hochladen: `uploadFile(file)` liefert `{hash, name, mime, size}`.
- Auswahl von Kategorien und Elementen mit „Neu anlegen“: `categorySelect({ selected, perm, noneLabel, allowCreate, onChange })` (`.field(label)` liefert das beschriftete Feld), `elementSelect({ selected, allowCreate, type, onChange })` (Suche über alle Kategorien), `newCategory(parent, done)`, `newElement(category, done)`.
- `watchButton(type, id, title)` (Beobachten), `feedButton(apiPath, title)` (Feed-Dialog mit persönlichem Link) und `feedURL(path, format)` für eigene Feeds bzw. Abos.
- Das SDK (`web/src/coreplugin.ts`) stellt DOM-Helfer (`h`), API-Client (`api` mit CSRF-Header), Übersetzungen (`t`, `pick`), barrierefreie Bausteine (`field`, `textInput`, `select`, `checkbox`, `button`, `formDialog`, `confirmDialog`, `openDialog`), `toast`/`announce` und `navigate` bereit.
- Erzeugen Sie DOM mit `h()`. Verwenden Sie `innerHTML` nie für Benutzerdaten, sondern `trustedHTML()` nur für HTML, das der Server gerendert und bereinigt hat.
- **Barrierefreiheit:** Jedes Eingabefeld braucht ein Label (`field()`), Icon-Knöpfe ein `ariaLabel`, Dialoge über `formDialog`/`openDialog`. Die CI prüft alle Seiten mit axe-core auf WCAG 2.2 AA und prüft, dass kein Bedienelement von einem anderen Element verdeckt ist; Bilder brauchen eine reservierte Größe ([Prüfungen der Barrierefreiheit](security-testing.md#prüfungen-der-barrierefreiheit)).
- Editoren anderer Typen lassen sich mit `getEditor('core.html')` wiederverwenden und erweitern (siehe `example_notice/web/index.ts`).
- **Nichts bewegt sich, während eine Seite lädt:** Der Router zeigt eine Ansicht, sobald die Bausteine ihrer Positionen gezeichnet sind. Das `render` eines Bausteins liefert deshalb sein fertiges Layout (Daten vor der Rückgabe laden). Ein Editor oder Baustein, der sein Layout später fertigstellt, während die Ansicht aufgebaut wird, meldet das Promise mit `holdView(promise)` an (höchstens 1,5 s). Text, der sich später ändert, hält den Platz seiner längsten Fassung frei. Die Browser-Tests messen die Layout-Verschiebung (Grenze 0,05 je Seite).
- **Formatierungsleiste eines Editors:** Hat der Editor eine Werkzeugleiste, legt er sie in `ctx.toolbarHost` ab, wenn das angegeben ist (`ctx.toolbarHost.replaceChildren(toolbar)`), statt über seine Fläche. Die Bearbeiten-Seite platziert sie als Baustein `core.editor.format` (über dem Inhalt, in der Seitenspalte, unter dem Inhalt oder ausgeblendet). Bei einem Wechsel des Modus übergeben Sie dessen Leiste neu oder leeren den Platz, wenn der Modus keine hat. `EditorContext.tools` nennt die Knöpfe, die Website oder Kategorie zeigen (Namen wie `strong`, `link`, `table_edit`; fehlt es oder enthält es `*`, alle); `toolShown(ctx.tools, name)` prüft einen Knopf.
- **Widgets:** Ein Elementtyp kann im serverseitig gerenderten HTML einen Platzhalter `<div data-ew-widget="acme.board" data-element="42"></div>` ausgeben. `registerWidget('acme.board', async (el) => { … })` macht ihn interaktiv (siehe `workflow_process/web`).
- **Bereiche unter Seiten:** `registerElementExtension({ id, order, render: async (element) => node })`, z. B. Kommentare.
- **Eigene Seiten:** `route('/app/mein-plugin', ({ main }) => …)` registriert eine Route im Frontend. Seiten der Oberfläche liegen immer unter `/app/`: Der Rest der obersten Ebene gehört den Inhalten (ein Test weist andere Routen ab).
- Das Frontend hängt nicht an einem Framework und hat keine Laufzeit-Abhängigkeiten. Halten Sie Plugins ebenso schlank.

### Templates

```ts
registerTemplate({
  id: 'acme.theme',
  extends: 'theme.wiki',      // Layout erben ...
  className: 'acme-theme',          // ... und nur per CSS anpassen
});
```

Ein eigenes Layout liefert `layout: (ctx) => ({ root, main })` und platziert Positionen mit `ctx.position('sidebar')`. Ein Layout wird ersetzt, wenn die Seite das Template wechselt (andere Kategorie, neue Einstellungen): Empfänger an `window`, `document` oder einer Media Query bekommen `{ signal: ctx.signal }`, und was es außerhalb seiner eigenen Elemente setzt (eine Klasse an `<html>`), nimmt es in `ctx.signal.addEventListener('abort', …)` zurück. Verwenden Sie nach Möglichkeit die üblichen Namen (`top-bar`, `header-nav`, `header-tools`, `sidebar`, `sidebar-bottom`, `content-top`, `content-bottom`, `footer`, `footer-1` … `footer-4`, `hero`), damit Menüs und Blöcke beim Wechsel der Vorlage an passender Stelle bleiben; lesbare Namen kommen aus den Übersetzungen `position.<name>`, der Vorlagenname aus `template.<id>`.

**Positionen, die ein Template mitbringt:** Ein Template nennt jede Position, die es anbietet, in seinem Manifest unter `template_positions`: die seiner Bereiche (`header-tools`, `sidebar` …) und die einer Element-Seite (`element-…`), die in einem Aufbau gelesen und bearbeitet wird. Ein Template, das ein anderes erweitert (`extends`), hat auch dessen Positionen. Jedes Template bringt `element-content`, `element-toolbar` (mit „Bearbeiten“) und die Bereiche der Bearbeitung mit: `element-info` (Infoleiste: Hinweise zur Seite, Probleme vor dem Speichern), `element-format` (Formatierungsleiste), `element-properties` (Eigenschaften), `element-fields` (Pflichtfelder) und `element-controls` (Bedienfeld: Speichern); der Kernel lehnt ein Manifest ohne sie ab, damit nichts Eingegebenes verloren geht. Beim Lesen einer Seite sind die Bereiche der Bearbeitung leer und nehmen keinen Platz ein. Die Positionen einer Kategorieseite (`category-…`) und des eigenen Dashboards (`dashboard-…`) gehören dem Kern, nicht einem Template. Der Kern zeigt eine Seite nur mit den Positionen ihres Templates, die Platzierung bietet nur diese an, und der Server lehnt einen Baustein an einer anderen Position ab (`400`). `GET /api/v1/site` nennt sie je Template aus Code (`templates[].positions`). **Aufbau einer Element-Seite:** Der Kern baut eine Seite aus Zeilen mit Bereichen, jeder mit Positionen der Seite ([`web/src/core/pageLayout.ts`](../../../web/src/core/pageLayout.ts)). Ein Template gibt ihn mit `registerTemplate({ pageLayout })` vor, ein erweiterndes Template erbt ihn; ohne gilt der Aufbau des Kerns (`DEFAULT_PAGE_LAYOUT`). Die Seite nutzt nur die Positionen, die das Template mitbringt; fehlt eine Pflicht-Position, hängt der Kern sie an. Bereiche einer Zeile stehen nebeneinander, was keinen Platz hat, rückt in die nächste Zeile. Ein Bereich mit eigener Breite behält sie, der Bereich mit dem Inhalt ist mindestens 24 rem breit. Ein Template aus Daten bringt die Positionen seiner Bereiche und unter `page` den Aufbau seiner Element-Seite mit (ohne `page`: der Aufbau des Kerns mit allen Positionen). Das Template der Seite gilt schon beim Aufbau, auch wenn eine Kategorie ein eigenes hat (`activeTemplate()`). Ein Baustein einer Element-Seite erscheint beim Lesen; `registerSlot({ editing: 'only' })` zeigt ihn nur beim Bearbeiten (die Teile der Bearbeitung), `editing: 'also'` in beiden Fällen (die Infoleiste); die Option `on_edit` einer Platzierung („Beim Bearbeiten anzeigen“, in der Zeile der Platzierung) zeigt jeden anderen Baustein auch beim Bearbeiten.

Widgets können an einer festen Position (`registerSlot({ position: 'sidebar', … })`) oder an allen Positionen erscheinen (`position: '*'`, `render(position)` bekommt den Namen, siehe `core_menu` und `core_blocks`). Für Auswahllisten liefert `positionOptions()` die Positionen der aktiven Vorlage, `activeTemplate()` die Vorlage der aktuellen Seite (Kategorien können eine eigene haben; beim Wechsel baut die Shell das Gerüst neu und verschiebt den Inhalt, Positionen werden neu gefüllt – Vorlagen-CSS deshalb immer über die eigene `className` am `body` eingrenzen). Pflicht: Sprunglink zum Inhalt, Landmarken (`header`, `nav`/`aside` mit `aria-label`, `main#main[tabindex=-1]`, `footer`). Farben setzen Sie über die CSS-Variablen `--ew-*` (Kontrast ≥ 4.5:1).

**Farben in Plugins:** Bausteine und Plugins nehmen ihre Farben immer aus den Variablen `--ew-*` in `web/src/styles/base.css`, nie als feste Werte. Nur so passen sie zu jedem Template und zum dunklen Farbschema (Klasse `ewc-dark`), das dieselben Variablen mit dunklen Werten setzt. Für Zustände gibt es fertige Paare (z. B. `--ew-status-green-bg` und `--ew-status-green-text`, `--ew-danger-bg` und `--ew-danger-text`), für Teile, die in beiden Schemata dunkel bleiben, `--ew-inverse-*`. Die Kontraste beider Schemata prüft `web/tests/unit/themecolors.test.ts`. Feste Farben zählt `web/tests/unit/csscolors.test.ts`; ihre Zahl je Datei darf nur kleiner werden (`csscolors-baseline.json`). Erlaubt bleiben Schatten sowie `transparent`, `currentColor` und `inherit`.


### Einstellungen eines Templates {#template-settings}

Ein Template meldet seine Einstellungen im Manifest seines Plugins an, unter `"template_settings"`: Farben, Schriften, Logos, Texte, Links und Optionen. Die Verwaltung ändert sie unter *Administration → Templates → Bearbeiten → Einstellungen*. Dort stehen die Vorgaben, jede lässt sich zurücksetzen, und eine Live-Vorschau zeigt die Änderung. Jedes gelistete Template hat eigene Werte, auch eine Variante, die ein anderes erweitert (`extends`). Eine Variante ohne eigene Liste nutzt die Liste des erweiterten Templates, behält aber ihre eigenen Werte.

```json
"template_settings": [
  { "key": "primary_color", "kind": "color", "group": "colors", "default": "#0a3760", "contrast_on": ["#ffffff"],
    "css_vars": ["--ew-primary", "--ew-link"], "scheme": "light",
    "label": { "en": "Accent colour", "de": "Akzentfarbe" } },
  { "key": "logo", "kind": "image", "group": "logos", "role": "logo",
    "label": { "en": "Logo", "de": "Logo" }, "help": { "en": "PNG, WebP or JPEG.", "de": "PNG, WebP oder JPEG." } },
  { "key": "logo_height", "kind": "number", "group": "logos", "default": 56, "min": 24, "max": 120, "step": 1,
    "label": { "en": "Logo height (pixels)", "de": "Logo-Höhe (Pixel)" } },
  { "key": "header", "kind": "select", "group": "header", "default": "overlay", "options": ["overlay", "solid"],
    "label": { "en": "Header", "de": "Kopfbereich" },
    "option_labels": { "overlay": { "en": "Over the image", "de": "Über dem Bild" }, "solid": { "en": "Always white", "de": "Immer weiß" } } }
]
```

- **Arten:** `color` (`#rrggbb`), `font` (eine der `options`: `system`, `inter`, `poppins`, `source-sans`, `serif`, `mono`; die Verwaltung kann auch eine eigene Schrift des Template-Designers wählen), `image`, `number` (mit `min` und `max`), `select` (mit `options`), `bool`, `text` (bis `max_len` Zeichen, Vorgabe 200), `link` (ein Pfad im Wiki `/…` oder eine `https://`-Adresse).
- **Gruppen** in der Reihenfolge des Formulars: `colors`, `fonts`, `logos`, `header`, `content`, `footer`, `layout`.
- **Rollen von Logos:** `logo` (das breite Logo), `logo_on_dark`, `mark` (die Bildmarke allein, für schmale Bildschirme und kleine Stellen), `mark_on_dark`. Melden Sie jedes Logo an, das Ihr Template zeigt. Andere Bilder (ein Startbild, ein Banner) haben keine Rolle.
- **Vorgaben:** Jede Einstellung außer einem Bild braucht `default`. Ein Bild hat keine: Ohne hochgeladenes Bild zeigt das Template sein eigenes.
- **Bilder:** nur hochgeladene PNG-, WebP- und JPEG-Dateien (kein SVG: Es kann Skripte enthalten). Der Server liest ihre Größe beim Speichern.
- **Vorgabe aus einer anderen Einstellung:** `default_from` nennt eine Einstellung derselben Art und desselben Schemas, deren Wert diese übernimmt, solange keiner gespeichert ist (die Überschriften des Wiki-Templates folgen der Farbe des Texts). Ein dafür gewählter Wert gilt immer, auch einer gleich `default`.
- **Kontrast:** `contrast_on` nennt die Farben, auf denen eine Farbe steht (andere Farb-Einstellungen über ihren Schlüssel oder `#rrggbb`). Das Formular warnt, solange der Kontrast unter 4,5:1 liegt, und das Speichern lehnt eine geänderte Farbe darunter ab und nennt die nächste Farbe, die reicht (dieselbe Prüfung wie bei Templates aus Daten). Die Vorgaben eines Templates müssen sie bestehen.
- **CSS-Variablen:** `css_vars` nennt die CSS-Variablen, in die eine Farbe, Schrift oder Zahl geschrieben wird (eine Zahl mit ihrer Einheit `unit`: `px`, `rem`, `em` oder `%`); `scheme` beschränkt sie auf das helle (`light`) oder dunkle (`dark`) Farbschema. Der Kern setzt sie, solange der Wert von der Vorgabe abweicht. So behält das Template ohne Änderung sein eigenes Aussehen und braucht keinen Code dafür. Ohne `template_look_root` gelten sie für `<body>` (die Variablen `--ew-*` des Kerns), mit ihm (eine Klasse, etwa `".ewcms-app"`) für das Element, an dem das Template seine eigenen Variablen festlegt. Ändert sich `--ew-primary`, leitet der Kern `--ew-primary-hover` ab.
- **Vorgabe-Bilder:** `default_src` nennt das Bild, das das Template mitbringt (im Formular als Vorgabe gezeigt); ein Template aus Daten nennt sein hochgeladenes Logo (`/api/v1/files/HASH`).
- **Geprüft im Server:** Jeder Wert wird vor dem Speichern gegen die Beschreibung geprüft (`internal/tplsettings`). Eine fehlerhafte Liste verhindert den Start des Plugins. Gespeicherte Werte, die das Template nicht mehr anmeldet oder die nicht mehr passen, bleiben weg.

Das Layout bekommt die wirksamen Werte im Feld settings seines Kontexts (Bilder als `{ src, width, height }`; `imageSetting(v)` liefert so ein Bild oder `null`). Bausteine eines Templates, die später gezeichnet werden (etwa ein Startbild an einer Position), lesen sie mit `shownTemplateSettings()`. Geben Sie jedem Bild `width` und `height`, damit es seinen Platz vor dem Laden reserviert:

```ts
layout: (ctx) => {
  const logo = imageSetting(ctx.settings.logo);
  const brand = logo ? h('img', { src: logo.src, width: logo.width, height: logo.height, alt: state.site.name }) : brandHeader('acme-logo', 44);
  // …
}
```

**Templates eines Plugins, die selbst keine Plugins sind** (wie die Templates aus Daten von `core.template`, IDs `plugin-id/…`), melden ihre Einstellungen im Code an: Die `content.TemplateSource` des Plugins setzt auch `content.TemplateSettingsSource` um. `TemplateSettings(ctx, id)` gibt die Beschreibung zurück und eine Prüfung der wirksamen Werte, die vor jedem Speichern läuft (400 mit ihrem Text) und in der Vorschau (die Antwort nennt ihn dann in `problem`). Die Templates aus Daten beschreiben ihre Werte des Designs mit dem Design als Vorgabe und prüfen das Design mit den Werten wie ein gespeichertes (`plugins/core_template/settings.go`); im Browser macht die Engine aus den Werten die Tokens (`plugins/core_template/web/settings.ts`). In der Adresse steht der `/` einer solchen ID als `%2F`.

Die Live-Vorschau fragt `POST /api/v1/admin/templates/{id}/settings/preview` nach den Werten und CSS-Variablen eines Entwurfs (geprüft, nicht gespeichert). Die Werte kommen von `GET /api/v1/templates/{id}/settings` (die des Website-Templates gleich mit `/api/v1/site`). Die Verwaltung ändert sie mit `PUT` und `DELETE /api/v1/admin/templates/{id}/settings` oder `ewiki templates settings set|reset`.

## UI-Texte

`locales/en.json` (Referenz) und weitere Sprachen enthalten flache Schlüssel. Präfixen Sie sie mit der Plugin-ID:

```json
{ "acme.kanban.hello": "Hello {name}" }
```

Im Code: `t('acme.kanban.hello', { name })`.

**Pluralformen:** Texte mit Anzahl bekommen je CLDR-Pluralform einen Schlüssel mit Endung `_zero`, `_one`, `_two`, `_few`, `_many` oder `_other` (`_other` ist Pflicht). Englisch und Deutsch brauchen `_one` und `_other`, andere Sprachen ergänzen ihre Formen (Polnisch `_few`, `_many`). Der Parameter `count` (oder `n`) wählt die Form – im Frontend über `Intl.PluralRules`, im Backend über die CLDR-Regeln von `golang.org/x/text`:

```json
{ "acme.kanban.cards_one": "{n} card", "acme.kanban.cards_other": "{n} cards" }
```

```ts
t('acme.kanban.cards', { n: list.length })          // "1 card", "3 cards"
```

```go
host.T(ctx, lang, "acme.kanban.cards", map[string]string{"n": strconv.Itoa(n)})
```

Verwenden Sie diese Endungen nicht für andere Zwecke (`…_other` würde als Pluralform gelesen). Für Ordnungszahlen wie „Schritt {n}“ genügt ein einfacher Schlüssel.

**`en.json` ist Pflicht**, sobald ein Plugin Locale-Dateien mitbringt (sonst startet es nicht); weitere Sprachen dürfen nur Schlüssel enthalten, die es in `en.json` gibt. Kern und mitgelieferte Plugins liefern Englisch und Deutsch. Fehlende Übersetzungen erscheinen im Admin-Bereich mit Fortschrittsanzeige (auch je Plugin) und können dort ergänzt oder als JSON, XLIFF 2.0 oder PO exportiert und wieder importiert werden. Ändern Sie in einem Update einen englischen Text, werden die in der Administration gemachten Übersetzungen dieses Textes als *veraltet* markiert.

**Einfache Sprache:** kurze, klare Sätze; Deutsch spricht die Lesenden mit „Sie“ an (`TestGermanFormal`). `TestReadability` (`internal/i18n`) prüft alle Oberflächentexte und Meldungen des Servers in beiden Sprachen: höchstens 20 Wörter je Satz (ein Satz endet mit `.` `!` `?` `;` oder `:`; Platzhalter, Code, Adressen und Pfade zählen als ein Wort) und höchstens 22 Buchstaben je Wort (ein längeres zusammengesetztes Wort liest sich getrennt besser: „Stand der Übersetzung“ statt „Übersetzungsfortschritt“). Ältere lange Sätze stehen in `internal/i18n/testdata/readability-baseline.json`; die Liste wird nur kürzer.

### Beschriftungen je Instanz {#instance-labels}

Elementtypen mit Instanz-Rechten (ein Blog, eine FAQ …) können jede Instanz die Texte ihrer Bedienelemente ändern lassen: Die Schlüssel stehen in `plugin.json` unter `"instance_labels"` (sie müssen in `en.json` vorhanden sein; keine Plural-Texte). Die Texte einer Instanz werden als UI-Texte mit dem Schlüssel `<key>@<plugin>/<instanz>` in jeder aktiven Sprache gespeichert – nie in der Instanz selbst – und fallen auf den Text des Plugins zurück. Wer die Instanz verwaltet, ändert sie unter *Beschriftungen* auf der Seite (`GET`/`PUT /api/v1/elements/{id}/labels`); wer alle Übersetzungen verwaltet, sieht und ändert sie auch in der Übersetzungsliste, im Export und Import – aber nur für Instanzen, die er sehen darf. Im Frontend liefert `instanceLabels(id)` die Nachschlage-Funktion:

```ts
const tl = await instanceLabels(id);
button(tl('acme.board.new_card'), add);
```

Sie gehören nicht zu den Texten, die alle laden (`/api/v1/i18n/{lang}`); so bleiben die Beschriftungen einer Instanz in einer geschützten Kategorie geschützt.

## Bauen, testen, veröffentlichen

```bash
go run ./tools/genplugins     # Plugin in plugins/all/zz_generated.go aufnehmen
./scripts/build.sh
go test ./plugins/acme_kanban/
EWIKI_TEST_DATABASE_URL=… go test ./internal/server/   # prüft u. a., dass jede API-Route im Frontend genutzt wird
```

Veröffentlichen: ein Git-Repository, dessen Wurzel das Plugin-Verzeichnis ist (`plugin.json` im Root), mit Versions-Tags (`v1.0.0`). Installation: `ewiki plugin install github.com/acme/ewiki-kanban --ref v1.0.0` oder über den Katalog.

Das Go-Paket des Plugins gehört zum Modul `github.com/mtsonline/enterprisewiki` und ist damit ein Core-Plugin: Imports aus `internal/…` sind erlaubt, auch `internal/coreplugin`. Diese Schnittstelle ändert sich mit dem Kern und hat **keine Stabilitätszusage**. Plugins, die über Versionen des Wikis hinweg stabil laufen sollen, werden künftig als eigener Prozess über das stabile SDK gebaut (Verzeichnis `sdk/`, eigenes Modul unter Apache-2.0, im Aufbau).

### Eigenschaften in eigenen Plugins

`core_properties` stellt `Query`/`Run` (Filter, Sortierung, Gruppen mit den Rechten des Aufrufers), `ParseSources`, `ParseFilters`, `QueryOf(params)` und `RenderTable(ctx, query)` bereit (Beispiel: `plugins/content_propdb`). Über die API: `POST /api/v1/x/core.properties/query` (Zeilen oder Gruppen), `…/report` (Parameter des Makros), `…/query.csv`, `GET/PUT …/elements/{id}` (Werte: `{"values": {…}, "free": {key: {type, label}}}`), `…/defs` (Definitionen), `…/history/{id}`.
