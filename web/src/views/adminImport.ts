// The full import of content from other systems: upload an import file
// (.ewikiimport) in parts, name one on the server (administrators of the
// instance), follow its check and read the report. The import helper
// prints the SHA-256 of the file; the wiki compares it before it reads
// anything. After the check the person answers the questions, starts a
// test run (every check of the writing, nothing written), passes over
// refusals one by one where that is allowed, and imports.
import { api, humanSize, putRaw } from '../core/api';
import { personName } from '../components/person';
import { fmtDate, h, mount } from '../core/dom';
import { t } from '../core/i18n';
import { navigate } from '../core/router';
import { hasPerm, isAdmin, isInstanceAdmin, state } from '../core/state';
import { announce, toast } from '../core/announce';
import { button, checkbox, confirmDialog, errorText, field, openDialog, pageHeader, select, textInput } from '../components/ui';
import { categorySelect } from '../components/pickers';
import { label as paramLabel, paramControl } from '../editor/macros';
import type { MacroParam } from '../core/types';
import { userPicker } from '../components/subjects';

export interface ImportRun {
  id: number; created_by: number | null; created_by_name: string; file_name: string; sha256: string; bytes: number; received: number;
  server_path?: string; progress: number;
  state: 'uploading' | 'delivering' | 'queued' | 'checking' | 'checked' | 'refused' | 'failed' | 'test_queued' | 'testing' | 'tested' | 'write_queued' | 'writing' | 'written' | 'write_failed' | 'undoing' | 'undone';
  manifest?: { source?: Record<string, string>; counts?: Record<string, number> };
  report?: { counts: Record<string, number>; losses: { what: string; count: number }[]; problems: { line?: number; ref?: string; code: string; detail?: string }[]; more: number; questions: string[] };
  answers?: ImportAnswers; result?: ImportResult;
  error?: string; created_at: string; updated_at: string; chunk_bytes: number;
  /** an import file an SDK plugin delivered */
  delivery?: { plugin: string; importer: string; warnings: string[] };
}

/** An importer of an SDK plugin. */
interface Importer { plugin: string; name: string; label: Record<string, string>; description?: Record<string, string> }

/** ImportAccept passes over a refusal of the test run: change accepts what
 * the cleaning of the wiki changes, policy a refusal by a content policy
 * (administrators only, with a reason). */
export interface ImportAccept { change?: boolean; policy?: boolean }

export interface ImportAnswers {
  target?: number | null; drafts?: boolean; trash?: boolean; gaps?: boolean; permissions?: 'target' | 'source'; inline_resolved?: boolean; skip_marks?: boolean; skip_calendars?: boolean; calendar_subscriptions?: boolean;
  show_fields?: string[]; accept?: Record<string, ImportAccept>; accept_all?: ImportAccept; override_reason?: string;
}

export interface ImportItem { line: number; ref?: string; kind: string; title?: string; code: string; detail?: string; target?: number }

export interface ImportResult {
  test: boolean; counts: Record<string, number>; later: Record<string, number>; left?: Record<string, number>;
  people: { matched: number; unmatched: string[]; more: number };
  skipped: ImportItem[]; refused: ImportItem[]; review?: ImportItem[]; more: number;
  property_types?: Record<string, string>; hidden_fields?: Record<string, number>;
}

/** OldIDSystem is what the wiki keeps of the old identifiers of one source system. */
export interface OldIDSystem {
  system: string; elements: number; categories: number; addresses: { pattern: string; kind: 'element' | 'category' }[]; first?: string; last?: string;
}

/** oldIDsSection lists the old identifiers kept by source system; an
 * administrator deletes those of a system when its old addresses are no
 * longer needed. */
function oldIDsSection(systems: OldIDSystem[]): HTMLElement {
  const rows = systems.map((s) => h('tr', { 'data-system': s.system },
    h('th', { scope: 'row' }, s.system),
    h('td', null, String(s.elements)),
    h('td', null, String(s.categories)),
    h('td', null, s.addresses.length ? h('ul', { class: 'ew-plain-list' }, ...s.addresses.map((a) => h('li', null, h('code', { class: 'ew-break' }, a.pattern), ' ', h('span', { class: 'ew-muted' }, `(${t(`import.old_ids.kind.${a.kind}`)})`)))) : t('import.old_ids.no_forms')),
    h('td', null, s.last ? fmtDate(s.last, state.lang) : '–'),
    h('td', null, button(t('import.old_ids.delete'), async () => {
      if (!(await confirmDialog(t('import.old_ids.delete_confirm', { system: s.system, n: s.elements + s.categories }), t('import.old_ids.delete'), true))) return;
      try {
        const res = await api.del<{ deleted: number }>(`admin/imports/old-ids/${encodeURIComponent(s.system)}`);
        toast(t('import.old_ids.deleted', { system: s.system, n: res?.deleted ?? 0 }));
        reload();
      } catch (e) { toast(errorText(e), 'error'); }
    }, { variant: 'link', ariaLabel: `${t('import.old_ids.delete')}: ${s.system}` }))));
  return h('section', { 'aria-labelledby': 'ew-import-oldids-h' },
    h('h2', { id: 'ew-import-oldids-h' }, t('import.old_ids.title')), h('p', null, t('import.old_ids.intro')),
    h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('import.old_ids.title')),
      h('thead', null, h('tr', null, ...[t('import.source'), t('import.old_ids.elements'), t('import.old_ids.categories'), t('import.old_ids.forms'), t('import.old_ids.last'), t('common.actions')].map((x) => h('th', { scope: 'col' }, x)))),
      h('tbody', null, ...(rows.length ? rows : [h('tr', null, h('td', { colspan: '6' }, t('import.old_ids.none')))]))));
}

/** ImportNameAccount is an account in the lists of names. */
interface ImportNameAccount { id: number; name: string; handle: string }

/** ImportName is a name of the source without an account. */
interface ImportName {
  name: string; counts: Record<string, number>; runs: { id: number; file_name: string }[]; suggestions: ImportNameAccount[];
}

/** ImportNameAssignment is a name assigned to an account. */
interface ImportNameAssignment {
  id: number; name: string; user: ImportNameAccount; counts: Record<string, number>; created_by_name: string; created_at: string;
}

/** countsText names the versions and the entries of plugins in words. */
function countsText(counts: Record<string, number>): string {
  return Object.entries(counts).filter(([, n]) => n > 0).map(([kind, n]) => t(`import.names.count.${kind}`, { n })).join(', ') || '–';
}

/** searchForm is a search for names that calls run with the text. */
function searchForm(id: string, run: (q: string) => void): HTMLElement {
  const input = textInput({ id, type: 'search', maxlength: 1000 });
  return h('form', { class: 'ew-inline-form', role: 'search', onsubmit: (ev: Event) => { ev.preventDefault(); run(input.value.trim()); } },
    field(t('import.names.search'), input, { inline: true }), button(t('import.names.search_button'), () => undefined, { type: 'submit' }));
}

/** namesSection lists the names of the source without an account, page by
 * page; each can be assigned to an account (never done on its own). */
function namesSection(): HTMLElement {
  const body = h('tbody');
  const status = h('p', { class: 'ew-muted', role: 'status' });
  const moreBtn = button(t('import.names.more'), () => void load(false), { variant: 'secondary' });
  moreBtn.hidden = true;
  let q = '';
  let after = '';
  const row = (n: ImportName) => h('tr', { 'data-name': n.name },
    h('th', { scope: 'row', class: 'ew-break' }, n.name),
    h('td', null, countsText(n.counts)),
    h('td', null, n.runs.length ? h('ul', { class: 'ew-plain-list' }, ...n.runs.map((r) => h('li', null, h('a', { href: `/app/admin/import?run=${r.id}` }, r.file_name)))) : '–'),
    h('td', null, button(t('import.names.assign'), () => assignDialog(n), { variant: 'link', ariaLabel: `${t('import.names.assign')}: ${n.name}` })));
  async function load(fresh: boolean): Promise<void> {
    if (fresh) { after = ''; body.replaceChildren(); }
    try {
      const res = await api.get<{ names: ImportName[]; more: boolean }>(`admin/imports/names?${new URLSearchParams({ q, after })}`);
      body.append(...res.names.map(row));
      if (res.names.length) after = res.names[res.names.length - 1].name;
      moreBtn.hidden = !res.more;
      if (!body.children.length) body.append(h('tr', null, h('td', { colspan: '4' }, t(q ? 'import.names.none_found' : 'import.names.none'))));
      status.textContent = fresh ? '' : t('import.names.loaded', { n: res.names.length });
    } catch (e) { toast(errorText(e), 'error'); }
  }
  void load(true);
  return h('section', { 'aria-labelledby': 'ew-import-names-h' },
    h('h2', { id: 'ew-import-names-h' }, t('import.names.title')), h('p', null, t('import.names.intro')),
    searchForm('ew-import-names-q', (v) => { q = v; void load(true); }),
    h('table', { class: 'ew-table ew-import-names' }, h('caption', { class: 'sr-only' }, t('import.names.title')),
      h('thead', null, h('tr', null, ...[t('import.names.name'), t('import.names.entries'), t('import.names.runs'), t('common.actions')].map((x) => h('th', { scope: 'col' }, x)))),
      body),
    moreBtn, status);
}

/** assignDialog chooses the account for a name (accounts of the same name
 * are offered as suggestions) and assigns it after the confirmation with
 * the numbers. */
function assignDialog(n: ImportName): void {
  const label = t('import.names.account');
  let picker = userPicker({ label, required: true });
  const slot = h('div', null, picker.el);
  const take = (u: ImportNameAccount) => {
    picker = userPicker({ label, required: true, initial: [{ id: u.id, name: u.name, handle: u.handle }] });
    slot.replaceChildren(picker.el);
    picker.focus();
  };
  const suggestions = n.suggestions.length ? h('div', null,
    h('p', null, t('import.names.suggestions')),
    h('ul', { class: 'ew-plain-list' }, ...n.suggestions.map((u) => h('li', null,
      button(t('import.names.take', { name: u.name, handle: u.handle }), () => take(u), { variant: 'link' }))))) : null;
  const dlg = openDialog(t('import.names.assign_title', { name: n.name }), h('div', null,
    h('p', null, t('import.names.assign_intro', { entries: countsText(n.counts) })), suggestions, slot,
    h('p', { class: 'ew-help' }, t('import.names.assign_hint'))),
  [button(t('common.cancel'), () => dlg.close()),
    button(t('import.names.assign'), async (ev) => {
      const user = picker.value()[0];
      if (!user) { toast(t('import.names.choose'), 'error'); picker.focus(); return; }
      if (!(await confirmDialog(t('import.names.assign_confirm', { name: n.name, account: picker.names()[0] ?? '', entries: countsText(n.counts) }), t('import.names.assign')))) return;
      const btn = ev.currentTarget as HTMLButtonElement | null;
      if (btn) btn.disabled = true;
      try {
        const res = await api.post<ImportNameAssignment>('admin/imports/names/assign', { name: n.name, user_id: user });
        dlg.close();
        toast(t('import.names.assigned_done', { name: n.name, account: res.user.name, entries: countsText(res.counts) }));
        reload();
      } catch (e) {
        if (btn) btn.disabled = false;
        toast(errorText(e), 'error');
      }
    })], { wide: true });
}

/** assignedSection lists the names assigned to accounts, the newest first;
 * an assignment can be taken back while its entries exist. */
function assignedSection(): HTMLElement {
  const body = h('tbody');
  const moreBtn = button(t('import.names.more'), () => void load(false), { variant: 'secondary' });
  moreBtn.hidden = true;
  let q = '';
  let before = 0;
  const row = (a: ImportNameAssignment) => h('tr', { 'data-assignment': String(a.id) },
    h('th', { scope: 'row', class: 'ew-break' }, a.name),
    h('td', null, personName(a.user.name, a.user.id), ' ', h('span', { class: 'ew-muted' }, `(${a.user.handle})`)),
    h('td', null, countsText(a.counts)),
    h('td', null, `${fmtDate(a.created_at, state.lang)}${a.created_by_name ? ` – ${a.created_by_name}` : ''}`),
    h('td', null, button(t('import.names.unassign'), async () => {
      if (!(await confirmDialog(t('import.names.unassign_confirm', { name: a.name, account: a.user.name }), t('import.names.unassign'), true))) return;
      try {
        const res = await api.del<{ counts: Record<string, number> }>(`admin/imports/names/assigned/${a.id}`);
        toast(t('import.names.unassigned_done', { name: a.name, entries: countsText(res?.counts ?? {}) }));
        reload();
      } catch (e) { toast(errorText(e), 'error'); }
    }, { variant: 'link', ariaLabel: `${t('import.names.unassign')}: ${a.name}` })));
  async function load(fresh: boolean): Promise<void> {
    if (fresh) { before = 0; body.replaceChildren(); }
    try {
      const params = new URLSearchParams({ q });
      if (before) params.set('before', String(before));
      const res = await api.get<{ assignments: ImportNameAssignment[]; more: boolean }>(`admin/imports/names/assigned?${params}`);
      body.append(...res.assignments.map(row));
      if (res.assignments.length) before = res.assignments[res.assignments.length - 1].id;
      moreBtn.hidden = !res.more;
      if (!body.children.length) body.append(h('tr', null, h('td', { colspan: '5' }, t('import.names.assigned_none'))));
    } catch (e) { toast(errorText(e), 'error'); }
  }
  void load(true);
  return h('section', { 'aria-labelledby': 'ew-import-assigned-h' },
    h('h2', { id: 'ew-import-assigned-h' }, t('import.names.assigned_title')), h('p', null, t('import.names.assigned_intro')),
    searchForm('ew-import-assigned-q', (v) => { q = v; void load(true); }),
    h('table', { class: 'ew-table ew-import-assigned' }, h('caption', { class: 'sr-only' }, t('import.names.assigned_title')),
      h('thead', null, h('tr', null, ...[t('import.names.name'), t('import.names.account'), t('import.names.entries'), t('import.names.assigned_at'), t('common.actions')].map((x) => h('th', { scope: 'col' }, x)))),
      body),
    moreBtn);
}

/** importAdmin is the page /app/admin/import: the list, or one run with ?run=ID. */
export async function importAdmin(panel: HTMLElement, query: URLSearchParams): Promise<void> {
  const id = Number(query.get('run'));
  if (id > 0) return importReport(panel, id);
  const [runs, old, importers] = await Promise.all([api.get<ImportRun[]>('admin/imports'), api.get<{ systems: OldIDSystem[] }>('admin/imports/old-ids'),
    api.get<{ importers: Importer[] }>('admin/imports/importers')]);
  mount(panel, pageHeader(t('import.title')), h('p', null, t('import.intro')), uploadForm(), isInstanceAdmin() ? serverForm() : null, importersSection(importers.importers),
    h('h2', null, t('import.runs')), runsTable(runs), namesSection(), assignedSection(), oldIDsSection(old.systems));
  poll(panel, runs);
}

const busy = (r: ImportRun) => ['delivering', 'queued', 'checking', 'test_queued', 'testing', 'write_queued', 'writing'].includes(r.state);
const reload = () => navigate(location.pathname + location.search, { replace: true });

/** stateText is the state of a run in words, with the progress of a check or an upload. */
function stateText(r: ImportRun): string {
  if (r.state === 'checking' || r.state === 'testing' || r.state === 'writing' || r.state === 'delivering') return t(`import.state.${r.state}_at`, { percent: Math.floor(r.progress / 10) });
  if (r.state === 'uploading') return t('import.state.uploading_at', { done: humanSize(r.received), size: humanSize(r.bytes) });
  return t(`import.state.${r.state}`);
}

function stateBadge(r: ImportRun): HTMLElement {
  const kind = ['checked', 'tested', 'written'].includes(r.state) ? 'ok' : ['refused', 'failed', 'write_failed'].includes(r.state) ? 'warn' : 'info';
  return h('span', { class: `ew-badge ew-badge--${kind}` }, stateText(r));
}

// ---------------------------------------------------------------- from a plugin

/** inLang is a text of a plugin in the language of the interface (else English). */
const inLang = (m?: Record<string, string>) => (m ? m[state.lang] || m.en || '' : '');

/** importersSection offers the importers of SDK plugins: a plugin reads
 * its source and delivers an import file, which then goes the way of an
 * uploaded one (null: no importer). */
function importersSection(list: Importer[]): HTMLElement | null {
  if (!list.length) return null;
  return h('section', { 'aria-labelledby': 'ew-import-plugins-h' },
    h('h2', { id: 'ew-import-plugins-h' }, t('import.plugins.title')), h('p', null, t('import.plugins.intro')),
    h('ul', { class: 'ew-plain-list' }, ...list.map((x) => h('li', null,
      button(t('import.plugins.open', { name: inLang(x.label) || x.name }), () => void importerDialog(x), { variant: 'secondary' }),
      x.description ? h('span', { class: 'ew-muted' }, ` ${inLang(x.description)}`) : null))));
}

/** importerDialog shows the form of an importer and what it covers, and
 * starts the delivery with the answers. */
async function importerDialog(x: Importer): Promise<void> {
  let form: { params: MacroParam[]; covered: string[]; not_covered: string[] };
  try { form = await api.get(`admin/imports/importers/${encodeURIComponent(x.plugin)}/${encodeURIComponent(x.name)}`); } catch (e) { toast(errorText(e), 'error'); return; }
  const values = (): Record<string, string> => Object.fromEntries(getters.map((g) => [g.name, g.get()]));
  const getters: { name: string; get: () => string; required?: boolean; label: string; el: HTMLElement }[] = form.params.map((p) => {
    const ctl = paramControl(p, p.default ?? '', { params: values, categoryId: 0 });
    return { name: p.name, get: ctl.get, required: p.required, label: paramLabel(p.labels) || p.name, el: ctl.el };
  });
  const list = (items: string[]) => (items.length ? h('ul', null, ...items.map((i) => h('li', null, i))) : h('p', null, '–'));
  const name = inLang(x.label) || x.name;
  const dlg = openDialog(t('import.plugins.dialog', { name }), h('div', null,
    x.description ? h('p', null, inLang(x.description)) : null,
    h('h3', null, t('import.plugins.covered')), list(form.covered),
    h('h3', null, t('import.plugins.not_covered')), list(form.not_covered),
    getters.length ? h('h3', null, t('import.plugins.answers')) : null, ...getters.map((g) => g.el),
    h('p', { class: 'ew-help' }, t('import.plugins.hint'))),
  [button(t('common.cancel'), () => dlg.close()),
    button(t('import.plugins.start'), async (ev) => {
      const answers: Record<string, string> = {};
      for (const g of getters) {
        const v = g.get().trim();
        if (g.required && !v) { toast(t('editor.macro_required', { field: g.label }), 'error'); return; }
        if (v) answers[g.name] = v;
      }
      const btn = ev.currentTarget as HTMLButtonElement | null;
      if (btn) btn.disabled = true;
      try {
        await api.post(`admin/imports/importers/${encodeURIComponent(x.plugin)}/${encodeURIComponent(x.name)}`, { answers });
        dlg.close();
        toast(t('import.plugins.started', { name }));
        reload();
      } catch (e) {
        if (btn) btn.disabled = false;
        toast(errorText(e), 'error');
      }
    }, { variant: 'primary' })], { wide: true });
}

// ---------------------------------------------------------------- upload

/** uploadForm uploads a new import file. */
function uploadForm(): HTMLElement {
  const file = h('input', { type: 'file', accept: '.ewikiimport,application/zip', required: true }) as HTMLInputElement;
  const sum = shaInput();
  const status = h('div', { role: 'status', 'aria-live': 'polite' });
  const form = h('form', { class: 'ew-form', novalidate: true, 'aria-labelledby': 'ew-import-upload-h' },
    h('h2', { id: 'ew-import-upload-h' }, t('import.upload')),
    field(t('import.file'), file, { help: t('import.file_help'), required: true }),
    field(t('import.sha256'), sum, { help: t('import.sha256_help'), required: true }),
    h('div', { class: 'ew-form-actions' }, button(t('import.upload_button'), () => undefined, { type: 'submit', variant: 'primary' })), status);
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const f = file.files?.[0];
    if (!f) { file.focus(); return; }
    if (!/^[0-9a-fA-F]{64}$/.test(sum.value.trim())) { sum.focus(); status.replaceChildren(h('p', { class: 'ew-form-alert' }, t('import.sha256_invalid'))); return; }
    try {
      const run = await api.post<ImportRun>('admin/imports', { name: f.name, bytes: f.size, sha256: sum.value.trim() });
      await sendParts(run, f, status);
      reload();
    } catch (e) {
      status.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
    }
  });
  return form;
}

function shaInput(): HTMLInputElement {
  const sum = textInput({ maxlength: 64, autocomplete: 'off' });
  sum.spellcheck = false;
  return sum;
}

/** sendParts sends the file from where the upload stands, part by part,
 * and shows the progress (a progress bar and, every tenth, a message for
 * screen readers). */
async function sendParts(run: ImportRun, f: File, status: HTMLElement): Promise<void> {
  if (f.size !== run.bytes) throw new Error(t('import.size_differs', { size: humanSize(run.bytes) }));
  const bar = h('progress', { max: String(run.bytes), value: String(run.received), 'aria-label': t('import.upload_progress', { name: run.file_name }) }) as HTMLProgressElement;
  const words = h('span');
  status.replaceChildren(h('p', null, bar, ' ', words));
  let told = -1;
  while (run.state === 'uploading') {
    const end = Math.min(run.received + run.chunk_bytes, run.bytes);
    run = await putRaw<ImportRun>(`admin/imports/${run.id}/data?offset=${run.received}`, f.slice(run.received, end));
    bar.value = run.received;
    words.textContent = t('import.state.uploading_at', { done: humanSize(run.received), size: humanSize(run.bytes) });
    const tenth = Math.floor((run.received * 10) / run.bytes);
    if (tenth !== told) { told = tenth; announce(t('import.uploaded_percent', { percent: tenth * 10 })); }
  }
  toast(t(run.state === 'queued' ? 'import.uploaded' : `import.state.${run.state}`), run.state === 'queued' ? 'ok' : 'error');
}

/** serverForm names an import file below the import folder of config.yaml. */
function serverForm(): HTMLElement {
  const path = textInput({ maxlength: 1024, autocomplete: 'off' });
  const sum = shaInput();
  const status = h('div', { role: 'status', 'aria-live': 'polite' });
  const form = h('form', { class: 'ew-form', novalidate: true, 'aria-labelledby': 'ew-import-path-h' },
    h('h2', { id: 'ew-import-path-h' }, t('import.server')),
    field(t('import.server_path'), path, { help: t('import.server_path_help'), required: true }),
    field(t('import.sha256'), sum, { help: t('import.sha256_help'), required: true }),
    h('div', { class: 'ew-form-actions' }, button(t('import.server_button'), () => undefined, { type: 'submit' })), status);
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      await api.post<ImportRun>('admin/imports/path', { path: path.value.trim(), sha256: sum.value.trim() });
      reload();
    } catch (e) {
      status.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
    }
  });
  return form;
}

// ---------------------------------------------------------------- list

function runsTable(runs: ImportRun[]): HTMLElement {
  const rows = runs.map((r) => h('tr', { 'data-run': String(r.id) },
    h('th', { scope: 'row' }, h('a', { href: `/app/admin/import?run=${r.id}` }, r.file_name), r.server_path ? h('span', { class: 'ew-muted' }, ` (${t('import.on_server')})`) : null),
    h('td', null, humanSize(r.bytes)),
    h('td', { class: 'ew-import-state' }, stateBadge(r)),
    h('td', null, personName(r.created_by_name || t('import.someone'), r.created_by), h('br'), h('small', null, fmtDate(r.created_at, state.lang))),
    h('td', { class: 'ew-actions' }, ...runActions(r))));
  return h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('import.runs')),
    h('thead', null, h('tr', null, ...[t('import.file'), t('import.size'), t('common.status'), t('import.started'), t('common.actions')].map((x) => h('th', { scope: 'col' }, x)))),
    h('tbody', null, ...(rows.length ? rows : [h('tr', null, h('td', { colspan: '5' }, t('import.none')))])));
}

/** runActions are the buttons of a run in its state. */
function runActions(r: ImportRun): HTMLElement[] {
  const out: HTMLElement[] = [];
  if (r.state === 'uploading') out.push(button(t('import.resume'), () => resumeDialog(r), { variant: 'link', ariaLabel: `${t('import.resume')}: ${r.file_name}` }));
  if (r.state === 'checked' || r.state === 'refused' || r.state === 'failed') {
    out.push(button(t('import.recheck'), async () => {
      // the row changes in place: the forms above keep what is typed there
      try { showRun(await api.post<ImportRun>(`admin/imports/${r.id}/check`)); } catch (e) { toast(errorText(e), 'error'); }
    }, { variant: 'link', ariaLabel: `${t('import.recheck')}: ${r.file_name}` }));
  }
  if (!busy(r)) {
    out.push(button(t('common.delete'), async () => {
      if (!(await confirmDialog(t(r.server_path ? 'import.delete_confirm_server' : 'import.delete_confirm', { name: r.file_name }), t('common.delete'), true))) return;
      try {
        await api.del(`admin/imports/${r.id}`);
        toast(t('admin.deleted'));
        // the row goes, the forms above keep what is typed there
        const row = document.querySelector(`tr[data-run="${r.id}"]`);
        const next = row?.nextElementSibling?.querySelector<HTMLElement>('button, a') ?? row?.previousElementSibling?.querySelector<HTMLElement>('button, a');
        row?.remove();
        if (!document.querySelector('tr[data-run]')) reload();
        else next?.focus();
      } catch (e) { toast(errorText(e), 'error'); }
    }, { variant: 'link', ariaLabel: `${t('common.delete')}: ${r.file_name}` }));
  }
  return out;
}

/** resumeDialog goes on with an interrupted upload: the same file again. */
function resumeDialog(r: ImportRun): void {
  const file = h('input', { type: 'file', accept: '.ewikiimport,application/zip' }) as HTMLInputElement;
  const status = h('div', { role: 'status', 'aria-live': 'polite' });
  const form = h('form', { class: 'ew-form', novalidate: true, 'aria-label': `${t('import.resume')}: ${r.file_name}` },
    field(t('import.resume_file', { name: r.file_name }), file, { help: t('import.resume_help', { done: humanSize(r.received), size: humanSize(r.bytes) }) }),
    h('div', { class: 'ew-form-actions' }, button(t('import.resume'), () => undefined, { type: 'submit', variant: 'primary' })), status);
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const f = file.files?.[0];
    if (!f) { file.focus(); return; }
    try {
      // where the upload stands now (another tab may have gone on)
      await sendParts(await api.get<ImportRun>(`admin/imports/${r.id}`), f, status);
      reload();
    } catch (e) {
      status.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
    }
  });
  const row = document.querySelector(`tr[data-run="${r.id}"]`);
  row?.after(h('tr', null, h('td', { colspan: '5' }, form)));
  file.focus();
}

/** poll follows runs that wait for or are in their check: their state
 * cell changes in place (focus stays), and when one is done the page
 * says so and shows its buttons. */
function poll(panel: HTMLElement, runs: ImportRun[]): void {
  let open = runs.filter(busy).map((r) => r.id);
  let running = false;
  const step = async (): Promise<void> => {
    if (!open.length || !panel.isConnected) { running = false; return; }
    const now = await api.get<ImportRun[]>('admin/imports').catch(() => null);
    if (!panel.isConnected) return;
    for (const r of now ?? []) {
      if (!open.includes(r.id)) continue;
      const row = panel.querySelector(`tr[data-run="${r.id}"]`);
      row?.querySelector('.ew-import-state')?.replaceChildren(stateBadge(r));
      if (!busy(r)) {
        const cell = row?.querySelector('.ew-actions');
        const had = cell?.contains(document.activeElement);
        cell?.replaceChildren(...runActions(r));
        if (had) (cell?.querySelector('button, a') as HTMLElement | null)?.focus();
        announce(t('import.done', { name: r.file_name, state: stateText(r) }));
      }
    }
    open = (now ?? []).filter((r) => open.includes(r.id) && busy(r)).map((r) => r.id);
    window.setTimeout(() => void step(), 3000);
  };
  followRun = (r: ImportRun) => {
    if (!open.includes(r.id)) open.push(r.id);
    if (!running) { running = true; window.setTimeout(() => void step(), 3000); }
  };
  if (open.length) { running = true; window.setTimeout(() => void step(), 3000); }
}

/** followRun adds a run to those poll follows (set by poll for the page shown). */
let followRun: (r: ImportRun) => void = () => undefined;

/** showRun shows the new state of a run in its row and follows its check. */
function showRun(r: ImportRun): void {
  const row = document.querySelector(`tr[data-run="${r.id}"]`);
  if (!row) { reload(); return; }
  row.querySelector('.ew-import-state')?.replaceChildren(stateBadge(r));
  const cell = row.querySelector('.ew-actions');
  const had = cell?.contains(document.activeElement);
  cell?.replaceChildren(...runActions(r));
  if (had) (cell?.querySelector('button, a') as HTMLElement | null)?.focus();
  if (busy(r)) followRun(r);
}

// ---------------------------------------------------------------- report

/** importReport shows one run: what the file holds and every problem of its check. */
async function importReport(panel: HTMLElement, id: number): Promise<void> {
  const r = await api.get<ImportRun>(`admin/imports/${id}`);
  const rep = r.report;
  const counts = rep?.counts ?? r.manifest?.counts ?? {};
  mount(panel, pageHeader(t('import.report_title', { name: r.file_name }), h('a', { href: '/app/admin/import', class: 'ew-btn ew-btn--secondary' }, t('import.back'))),
    h('dl', { class: 'ew-dl' },
      h('dt', null, t('common.status')), h('dd', null, h('span', { role: 'status' }, stateBadge(r))),
      r.sha256 ? [h('dt', null, t('import.size')), h('dd', null, humanSize(r.bytes)),
        h('dt', null, t('import.sha256')), h('dd', null, h('code', { class: 'ew-break' }, r.sha256))] : null,
      r.manifest?.source?.system ? [h('dt', null, t('import.source')), h('dd', null, [r.manifest.source.system, r.manifest.source.format, r.manifest.source.export_type].filter(Boolean).join(' · '))] : null,
      r.server_path ? [h('dt', null, t('import.server_path')), h('dd', null, h('code', null, r.server_path))] : null,
      h('dt', null, t('import.started')), h('dd', null, personName(r.created_by_name || t('import.someone'), r.created_by), ', ', fmtDate(r.created_at, state.lang))),
    r.error ? h('p', { class: 'ew-notice ew-notice--warning' }, r.error) : null,
    // an import file a plugin delivered: from where, and what it could not deliver
    r.delivery ? h('section', { 'aria-labelledby': 'ew-import-delivery-h' }, h('h2', { id: 'ew-import-delivery-h' }, t('import.plugins.delivered_by', { plugin: r.delivery.plugin, importer: r.delivery.importer })),
      r.delivery.warnings.length ? [h('p', null, t('import.plugins.warnings')), h('ul', null, ...r.delivery.warnings.map((w) => h('li', { lang: 'en' }, w)))] : h('p', null, t('import.plugins.no_warnings'))) : null,
    // the report to download: everything shown here, as CSV and as PDF
    r.report || r.result ? h('p', { class: 'ew-actions' },
      h('a', { href: `/api/v1/admin/imports/${r.id}/report?format=pdf&lang=${encodeURIComponent(state.lang)}`, download: '', class: 'ew-btn ew-btn--secondary' }, t('import.report_pdf')),
      h('a', { href: `/api/v1/admin/imports/${r.id}/report?format=csv&lang=${encodeURIComponent(state.lang)}`, download: '', class: 'ew-btn ew-btn--secondary' }, t('import.report_csv'))) : null,
    Object.keys(counts).length ? h('table', { class: 'ew-table' }, h('caption', null, t('import.contents')),
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('import.kind')), h('th', { scope: 'col' }, t('import.count')))),
      h('tbody', null, ...Object.entries(counts).sort().map(([k, n]) => h('tr', null, h('th', { scope: 'row' }, t(`import.kind.${k}`)), h('td', null, String(n)))))) : null,
    rep ? problems(rep) : null,
    rep?.losses.length ? h('section', { 'aria-labelledby': 'ew-import-losses-h' }, h('h2', { id: 'ew-import-losses-h' }, t('import.losses')), h('p', null, t('import.losses_help')),
      h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('import.losses')),
        h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('import.loss')), h('th', { scope: 'col' }, t('import.count')))),
        h('tbody', null, ...rep.losses.map((l) => h('tr', null, h('th', { scope: 'row', lang: 'en' }, l.what), h('td', null, String(l.count))))))) : null,
    rep?.questions.length ? [h('h2', null, t('import.questions')), h('p', null, t('import.questions_help')),
      h('ul', null, ...rep.questions.map((q) => h('li', null, t(`import.question.${q}`))))] : null,
    rep && rep.problems.every((p) => p.code !== 'structure') && r.state !== 'uploading' && r.state !== 'delivering' && r.state !== 'queued' && r.state !== 'checking' && r.state !== 'failed'
      ? await writeSection(panel, r, rep) : null,
    ['written', 'write_failed', 'undoing'].includes(r.state) ? undoSection(r) : null);
  if (busy(r)) follow(panel, id);
}

/** follow updates the state of a run in its check in place and shows the
 * whole report when the check is done. */
function follow(panel: HTMLElement, id: number): void {
  window.setTimeout(async () => {
    if (!panel.isConnected) return;
    const now = await api.get<ImportRun>(`admin/imports/${id}`).catch(() => null);
    if (!panel.isConnected || !now) return;
    if (busy(now)) {
      panel.querySelector('dd[role="status"]')?.replaceChildren(stateBadge(now));
      follow(panel, id);
      return;
    }
    announce(t('import.done', { name: now.file_name, state: stateText(now) }));
    await importReport(panel, id).catch(() => undefined);
  }, 3000);
}

/** ImportUndoPlan is what undoing a run removes, or what changed after its writing. */
interface ImportUndoPlan {
  categories: { id: number; title: string }[]; elements: number; drafts: number; files: number; comments: number;
  templates: { id: number; title: string }[]; redirects: number; groups: { id: number; title: string }[]; old_ids: number;
  changed: { kind: string; id: number; title?: string; what: string; at?: string }[];
}

/** undoSection offers to undo a written run (decision of 22.12.2026): as a
 * whole while nothing it wrote was edited; the dialog shows what goes, or
 * what changed. */
function undoSection(r: ImportRun): HTMLElement {
  return h('section', { 'aria-labelledby': 'ew-import-undo-h' },
    h('h2', { id: 'ew-import-undo-h' }, t('import.undo.title')),
    h('p', null, t('import.undo.intro')),
    button(t('import.undo.open'), () => void undoDialog(r), { ariaLabel: `${t('import.undo.open')}: ${r.file_name}` }));
}

/** undoDialog shows what undoing removes and undoes after the confirmation. */
async function undoDialog(r: ImportRun): Promise<void> {
  let plan: ImportUndoPlan;
  try { plan = await api.get<ImportUndoPlan>(`admin/imports/${r.id}/undo`); } catch (e) { toast(errorText(e), 'error'); return; }
  const titled = (list: { id: number; title: string }[]) => h('ul', null, ...list.map((x) => h('li', null, x.title || `#${x.id}`)));
  if (plan.changed.length) {
    const what = (c: ImportUndoPlan['changed'][number]) => {
      const link = c.kind === 'element' || c.kind === 'comment' || c.kind === 'property' ? `/e/${c.id}` : c.kind === 'category' || c.kind === 'rules' ? `/c/${c.id}` : '';
      const name = c.title || `#${c.id}`;
      return h('li', null, t(`import.undo.kind.${c.kind}`), ': ', link && c.id ? h('a', { href: link }, name) : name, ' – ', t(`import.undo.what.${c.what}`),
        c.at ? ` (${fmtDate(c.at, state.lang)})` : '');
    };
    const dlg = openDialog(t('import.undo.title'), h('div', null,
      h('p', { class: 'ew-notice ew-notice--warning' }, t('import.undo.changed')),
      h('ul', { class: 'ew-import-undo-changed' }, ...plan.changed.map(what))),
    [button(t('common.close'), () => dlg.close())]);
    return;
  }
  const dlg = openDialog(t('import.undo.title'), h('div', null,
    h('p', null, t('import.undo.confirm_intro')),
    plan.categories.length ? [h('h3', null, t('import.undo.categories')), titled(plan.categories),
      h('p', null, t('import.undo.contents', { elements: plan.elements, drafts: plan.drafts, files: plan.files, comments: plan.comments }))] : null,
    plan.templates.length ? [h('h3', null, t('import.undo.templates')), titled(plan.templates)] : null,
    plan.groups.length ? [h('h3', null, t('import.undo.groups')), titled(plan.groups)] : null,
    plan.redirects || plan.old_ids ? h('p', null, t('import.undo.addresses', { redirects: plan.redirects, old_ids: plan.old_ids })) : null,
    h('p', null, t('import.undo.trash_hint'))),
  [button(t('common.cancel'), () => dlg.close()),
    button(t('import.undo.confirm'), async (ev) => {
      const btn = ev.currentTarget as HTMLButtonElement | null;
      if (btn) btn.disabled = true;
      try {
        await api.post(`admin/imports/${r.id}/undo`);
        dlg.close();
        toast(t('import.undo.done', { name: r.file_name }));
        reload();
      } catch (e) {
        if (btn) btn.disabled = false;
        toast(errorText(e), 'error');
      }
    }, { variant: 'danger' })], { wide: true });
}

function problems(rep: NonNullable<ImportRun['report']>): HTMLElement {
  if (!rep.problems.length) return h('p', { class: 'ew-notice ew-notice--info' }, t('import.no_problems'));
  return h('section', { 'aria-labelledby': 'ew-import-problems-h' },
    h('h2', { id: 'ew-import-problems-h' }, t('import.problems', { n: rep.problems.length + rep.more })),
    h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('import.problems', { n: rep.problems.length + rep.more })),
      h('thead', null, h('tr', null, ...[t('import.line'), t('import.ref'), t('import.problem'), t('import.detail')].map((x) => h('th', { scope: 'col' }, x)))),
      h('tbody', null, ...rep.problems.map((p) => h('tr', null,
        h('td', null, p.line ? String(p.line) : '–'), h('td', null, p.ref ? h('code', null, p.ref) : '–'),
        h('td', null, t(`import.problem.${p.code}`)), h('td', null, p.detail ? h('code', { class: 'ew-break' }, p.detail) : '–'))))),
    rep.more ? h('p', null, t('import.more_problems', { n: rep.more })) : null);
}

// ---------------------------------------------------------------- writing

/** Codes of refusals that may be passed over, and who may do it. */
const passable = (code: string): keyof ImportAccept | null => code === 'changed' ? 'change' : code === 'policy' && isAdmin() ? 'policy' : null;

/** writeSection holds the answers, the test run and the writing of a run:
 * the answers are saved and tested together; what the test run refused
 * can be passed over one by one or all of a kind, which asks for a new
 * test run before the import. */
async function writeSection(panel: HTMLElement, r: ImportRun, rep: NonNullable<ImportRun['report']>): Promise<HTMLElement> {
  const ans = r.answers ?? {};
  const running = busy(r);
  const target = await categorySelect({ selected: ans.target ?? 0, perm: 'create', noneLabel: hasPerm('core.categories.create_top') ? t('category.top_level') : undefined });
  const drafts = checkbox(t('import.answer.drafts'), !!ans.drafts, { help: t('import.answer.drafts_help') });
  const trash = checkbox(t('import.answer.trash'), !!ans.trash, { help: t('import.answer.trash_help') });
  const needs = rep.problems.some((p) => p.code === 'need');
  const gaps = checkbox(t('import.answer.gaps'), !!ans.gaps, { help: t('import.answer.gaps_help') });
  const inline = checkbox(t('import.answer.inline_resolved'), !!ans.inline_resolved, { help: t('import.answer.inline_resolved_help') });
  // watches, favorites and likes of the people: carried over unless left out
  const hasMarks = ['watch', 'favorite', 'like'].some((k) => (rep.counts[k] ?? 0) > 0);
  const marks = checkbox(t('import.answer.marks'), !ans.skip_marks, { help: t('import.answer.marks_help') });
  const hasCalendars = (rep.counts.calendar ?? 0) > 0;
  const calendars = checkbox(t('import.answer.calendars'), !ans.skip_calendars, { help: t('import.answer.calendars_help') });
  const subscriptions = checkbox(t('import.answer.calendar_subscriptions'), !!ans.calendar_subscriptions, { help: t('import.answer.calendar_subscriptions_help') });
  // fields the source did not show (from the last test run): kept for the
  // editors of their page unless shown here
  const hidden = Object.entries(r.result?.hidden_fields ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const shown = new Set(ans.show_fields ?? []);
  const fields = hidden.map(([name, n]) => ({ name, cb: checkbox(t('import.answer.show_field', { name, n }), shown.has(name)) }));
  // names chosen earlier keep their answer until the test run names the field again
  const showFields = (): string[] => [...new Set([...[...shown].filter((n) => !hidden.some(([x]) => x === n)), ...fields.filter((f) => f.cb.input.checked).map((f) => f.name)])].sort();
  const rights = select(['target', 'source'].map((v) => ({ value: v, label: t(`import.answer.permissions.${v}`) })), ans.permissions ?? 'target');
  const res = r.result;
  const status = h('div', { role: 'status', 'aria-live': 'polite' });
  // the choices on the refusals of the last test run
  const accept: Record<string, ImportAccept> = structuredClone(ans.accept ?? {});
  const all: ImportAccept = { ...(ans.accept_all ?? {}) };
  const reason = textInput({ value: ans.override_reason ?? '', maxlength: 1000 });
  const answers = (): ImportAnswers => ({
    target: target.value(), drafts: drafts.input.checked, trash: trash.input.checked, gaps: needs && gaps.input.checked, permissions: rights.value as 'target' | 'source', inline_resolved: inline.input.checked,
    skip_marks: hasMarks && !marks.input.checked,
    skip_calendars: hasCalendars && !calendars.input.checked, calendar_subscriptions: rep.questions.includes('calendar_subscriptions') && subscriptions.input.checked, show_fields: showFields(), accept, accept_all: all, override_reason: reason.value.trim(),
  });
  const saved = JSON.stringify(answers());
  const importBtn = button(t('import.write_button'), async () => {
    if (!(await confirmDialog(t('import.write_confirm', { name: r.file_name }), t('import.write_button')))) return;
    try { await api.post<ImportRun>(`admin/imports/${r.id}/write`); await importReport(panel, r.id); } catch (e) { status.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e))); }
  }, { variant: 'primary', disabled: r.state !== 'tested' && r.state !== 'write_failed' });
  const changed = (): void => {
    // the import goes with the answers of its test run only
    const differ = JSON.stringify(answers()) !== saved;
    importBtn.disabled = differ || (r.state !== 'tested' && r.state !== 'write_failed');
    status.replaceChildren(differ ? h('p', null, t('import.answers_changed')) : '');
  };
  for (const c of [target.control, drafts.input, trash.input, gaps.input, rights, inline.input, marks.input, calendars.input, subscriptions.input, reason, ...fields.map((f) => f.cb.input)]) c.addEventListener('change', changed);
  const testBtn = button(t('import.test_button'), async () => {
    if (Object.values(answers().accept ?? {}).some((a) => a.policy) || all.policy) {
      if (!reason.value.trim()) { reason.focus(); status.replaceChildren(h('p', { class: 'ew-form-alert' }, t('import.reason_needed'))); return; }
    }
    try {
      await api.put<ImportRun>(`admin/imports/${r.id}/answers`, answers());
      await api.post<ImportRun>(`admin/imports/${r.id}/test`);
      await importReport(panel, r.id);
    } catch (e) { status.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e))); }
  }, { variant: r.state === 'tested' ? 'secondary' : 'primary' });

  const form = h('form', { class: 'ew-form', novalidate: true, 'aria-labelledby': 'ew-import-write-h', onsubmit: (ev: Event) => ev.preventDefault() },
    target.field(t('import.answer.target'), { help: t('import.answer.target_help'), required: true }),
    drafts.el, trash.el, rep.questions.includes('inline_comments') ? inline.el : null, hasMarks ? marks.el : null, hasCalendars ? calendars.el : null, rep.questions.includes('calendar_subscriptions') ? subscriptions.el : null, field(t('import.answer.permissions'), rights, { help: t('import.answer.permissions_help') }), needs ? gaps.el : null,
    fields.length ? h('fieldset', null, h('legend', null, t('import.answer.show_fields')), h('p', { class: 'ew-help' }, t('import.answer.show_fields_help')), ...fields.map((f) => f.cb.el)) : null);
  return h('section', { 'aria-labelledby': 'ew-import-write-h', class: 'ew-import-write' },
    h('h2', { id: 'ew-import-write-h' }, t('import.write')),
    h('p', null, t('import.write_help')),
    form,
    res ? resultView(r, res, accept, all, reason, changed) : null,
    running ? null : h('div', { class: 'ew-form-actions' }, testBtn, importBtn), status);
}

/** resultView is the report of the test run or the writing. */
function resultView(r: ImportRun, res: ImportResult, accept: Record<string, ImportAccept>, all: ImportAccept, reason: HTMLInputElement, changed: () => void): HTMLElement {
  const kinds = Object.entries(res.counts).sort();
  const later = Object.entries(res.later).sort();
  const total = res.refused.length + res.skipped.length + res.more;
  return h('section', { 'aria-labelledby': 'ew-import-result-h' },
    h('h3', { id: 'ew-import-result-h' }, t(res.test ? 'import.result_test' : 'import.result_written')),
    h('p', { class: `ew-notice ew-notice--${res.refused.length ? 'warning' : 'info'}` },
      t(res.test ? 'import.result_test_summary' : 'import.result_written_summary', { n: kinds.reduce((a, [, n]) => a + n, 0), refused: res.refused.length, skipped: res.skipped.length + res.more })),
    kinds.length ? h('table', { class: 'ew-table' }, h('caption', null, t(res.test ? 'import.would_write' : 'import.written_counts')),
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('import.kind')), h('th', { scope: 'col' }, t('import.count')))),
      h('tbody', null, ...kinds.map(([k, n]) => h('tr', null, h('th', { scope: 'row' }, t(`import.kind.${k}`)), h('td', null, String(n)))))) : null,
    leftView(res.left ?? {}),
    typesView(res.property_types ?? {}),
    later.length ? h('p', null, t('import.later', { kinds: later.map(([k, n]) => `${t(`import.kind.${k}`)} (${n})`).join(', ') })) : null,
    h('p', null, t('import.people', { matched: res.people.matched, unmatched: res.people.unmatched.length + res.people.more })),
    res.people.unmatched.length ? h('details', null, h('summary', null, t('import.people_unmatched')), h('p', null, t('import.people_unmatched_help')),
      h('ul', null, ...res.people.unmatched.map((n) => h('li', null, n)))) : null,
    res.refused.length ? refusedTable(r, res.refused, accept, all, reason, changed) : null,
    res.review?.length ? h('details', null, h('summary', null, t('import.review', { n: res.review.length })), h('p', null, t('import.review_help')),
      itemsTable(t('import.review', { n: res.review.length }), res.review, null)) : null,
    res.skipped.length ? h('details', null, h('summary', null, t('import.skipped', { n: res.skipped.length })),
      itemsTable(t('import.skipped', { n: res.skipped.length }), res.skipped, null)) : null,
    res.more ? h('p', null, t('import.more_items', { n: res.more })) : null,
    total === 0 && res.test ? h('p', null, t('import.nothing_refused')) : null);
}

/** typesView lists the type the import found for each key of the
 * properties (a date, a person, a page, else formatted text). */
function typesView(types: Record<string, string>): HTMLElement | null {
  const entries = Object.entries(types).sort(([a], [b]) => a.localeCompare(b));
  if (!entries.length) return null;
  const label = (type: string): string => { const k = `props.type.${type}`; const v = t(k); return v === k ? type : v; };
  return h('details', null, h('summary', null, t('import.property_types', { n: entries.length })), h('p', null, t('import.property_types_help')),
    h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('import.property_types', { n: entries.length })),
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('import.property_key')), h('th', { scope: 'col' }, t('import.property_type')))),
      h('tbody', null, ...entries.map(([k, v]) => h('tr', null, h('th', { scope: 'row' }, h('code', null, k)), h('td', null, label(v)))))));
}

/** leftView names the watches, favorites and likes not carried over,
 * counted by kind and reason (they are personal and many, so not listed). */
function leftView(left: Record<string, number>): HTMLElement | null {
  const entries = Object.entries(left).filter(([, n]) => n > 0).sort();
  if (!entries.length) return null;
  return h('div', null, h('p', null, t('import.left')),
    h('ul', null, ...entries.map(([key, n]) => {
      const [kind, reason] = key.split('.');
      return h('li', null, t(`import.left.${reason}`, { kind: t(`import.kind.${kind}`), n }));
    })));
}

/** refusedTable lists what the test run refused; a refusal that may be
 * passed over has a box, and above the table one box passes over all of a
 * kind. Passing over a content policy needs a reason. */
function refusedTable(r: ImportRun, items: ImportItem[], accept: Record<string, ImportAccept>, all: ImportAccept, reason: HTMLInputElement, changed: () => void): HTMLElement {
  const test = r.result?.test;
  const kinds = (['change', 'policy'] as const).filter((k) => items.some((i) => passable(i.code) === k));
  const boxes: Record<string, HTMLInputElement[]> = { change: [], policy: [] };
  const allBoxes = test ? kinds.map((k) => {
    const c = checkbox(t(`import.accept_all.${k}`), !!all[k]);
    c.input.addEventListener('change', () => {
      all[k] = c.input.checked;
      for (const b of boxes[k]) { b.disabled = c.input.checked; }
      changed();
    });
    return c.el;
  }) : [];
  const reasonField = test && kinds.includes('policy') ? field(t('import.override_reason'), reason, { help: t('import.override_reason_help') }) : null;
  const choose = (it: ImportItem): HTMLElement | string => {
    const k = passable(it.code);
    if (!test || !k || !it.ref) return '–';
    const ref = it.ref;
    const c = checkbox(t(`import.accept.${k}`), !!accept[ref]?.[k]);
    c.input.disabled = !!all[k];
    c.input.setAttribute('aria-label', `${t(`import.accept.${k}`)}: ${it.title || ref}`);
    boxes[k].push(c.input);
    c.input.addEventListener('change', () => {
      const a = { ...(accept[ref] ?? {}), [k]: c.input.checked };
      if (a.change || a.policy) accept[ref] = a; else delete accept[ref];
      changed();
    });
    return c.el;
  };
  return h('section', { 'aria-labelledby': 'ew-import-refused-h' },
    h('h3', { id: 'ew-import-refused-h' }, t('import.refused', { n: items.length })),
    test ? h('p', null, t('import.refused_help')) : null,
    ...allBoxes, reasonField,
    itemsTable(t('import.refused', { n: items.length }), items, test ? choose : null));
}

/** itemsTable lists entries of a result, with a column of choices. */
function itemsTable(caption: string, items: ImportItem[], choose: ((it: ImportItem) => HTMLElement | string) | null): HTMLElement {
  const cols = [t('import.line'), t('import.ref'), t('import.title_col'), t('import.problem'), t('import.detail')];
  if (choose) cols.push(t('import.choice'));
  return h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, caption),
    h('thead', null, h('tr', null, ...cols.map((x) => h('th', { scope: 'col' }, x)))),
    h('tbody', null, ...items.map((it) => h('tr', null,
      h('td', null, it.line ? String(it.line) : '–'),
      h('td', null, it.target ? h('a', { href: `/e/${it.target}` }, h('code', null, it.ref ?? String(it.target))) : it.ref ? h('code', null, it.ref) : '–'),
      h('td', null, it.title || '–'), h('td', null, t(`import.item.${it.code}`)),
      h('td', null, it.detail ? h('span', { class: 'ew-break', lang: 'en' }, it.detail) : '–'),
      choose ? h('td', null, choose(it)) : null))));
}
