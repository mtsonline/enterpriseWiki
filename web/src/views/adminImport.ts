// The full import of content from other systems: upload an import file
// (.ewikiimport) in parts, name one on the server (administrators of the
// instance), follow its check and read the report. The import helper
// prints the SHA-256 of the file; the wiki compares it before it reads
// anything. Writing the content follows in a later step.
import { api, humanSize, putRaw } from '../core/api';
import { personName } from '../components/person';
import { fmtDate, h, mount } from '../core/dom';
import { t } from '../core/i18n';
import { navigate } from '../core/router';
import { isInstanceAdmin, state } from '../core/state';
import { announce, toast } from '../core/announce';
import { button, confirmDialog, errorText, field, pageHeader, textInput } from '../components/ui';

export interface ImportRun {
  id: number; created_by: number | null; created_by_name: string; file_name: string; sha256: string; bytes: number; received: number;
  server_path?: string; state: 'uploading' | 'queued' | 'checking' | 'checked' | 'refused' | 'failed'; progress: number;
  manifest?: { source?: Record<string, string>; counts?: Record<string, number> };
  report?: { counts: Record<string, number>; losses: { what: string; count: number }[]; problems: { line?: number; ref?: string; code: string; detail?: string }[]; more: number; questions: string[] };
  error?: string; created_at: string; updated_at: string; chunk_bytes: number;
}

/** importAdmin is the page /app/admin/import: the list, or one run with ?run=ID. */
export async function importAdmin(panel: HTMLElement, query: URLSearchParams): Promise<void> {
  const id = Number(query.get('run'));
  if (id > 0) return importReport(panel, id);
  const runs = await api.get<ImportRun[]>('admin/imports');
  mount(panel, pageHeader(t('import.title')), h('p', null, t('import.intro')), uploadForm(), isInstanceAdmin() ? serverForm() : null,
    h('h2', null, t('import.runs')), runsTable(runs));
  poll(panel, runs);
}

const busy = (r: ImportRun) => r.state === 'queued' || r.state === 'checking';
const reload = () => navigate(location.pathname + location.search, { replace: true });

/** stateText is the state of a run in words, with the progress of a check or an upload. */
function stateText(r: ImportRun): string {
  if (r.state === 'checking') return t('import.state.checking_at', { percent: Math.floor(r.progress / 10) });
  if (r.state === 'uploading') return t('import.state.uploading_at', { done: humanSize(r.received), size: humanSize(r.bytes) });
  return t(`import.state.${r.state}`);
}

function stateBadge(r: ImportRun): HTMLElement {
  const kind = r.state === 'checked' ? 'ok' : r.state === 'refused' || r.state === 'failed' ? 'warn' : 'info';
  return h('span', { class: `ew-badge ew-badge--${kind}` }, stateText(r));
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
      h('dt', null, t('import.size')), h('dd', null, humanSize(r.bytes)),
      h('dt', null, t('import.sha256')), h('dd', null, h('code', { class: 'ew-break' }, r.sha256)),
      r.manifest?.source?.system ? [h('dt', null, t('import.source')), h('dd', null, [r.manifest.source.system, r.manifest.source.format, r.manifest.source.export_type].filter(Boolean).join(' · '))] : null,
      r.server_path ? [h('dt', null, t('import.server_path')), h('dd', null, h('code', null, r.server_path))] : null,
      h('dt', null, t('import.started')), h('dd', null, personName(r.created_by_name || t('import.someone'), r.created_by), ', ', fmtDate(r.created_at, state.lang))),
    r.error ? h('p', { class: 'ew-notice ew-notice--warning' }, r.error) : null,
    Object.keys(counts).length ? h('table', { class: 'ew-table' }, h('caption', null, t('import.contents')),
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('import.kind')), h('th', { scope: 'col' }, t('import.count')))),
      h('tbody', null, ...Object.entries(counts).sort().map(([k, n]) => h('tr', null, h('th', { scope: 'row' }, t(`import.kind.${k}`)), h('td', null, String(n)))))) : null,
    rep ? problems(rep) : null,
    rep?.losses.length ? h('section', { 'aria-labelledby': 'ew-import-losses-h' }, h('h2', { id: 'ew-import-losses-h' }, t('import.losses')), h('p', null, t('import.losses_help')),
      h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('import.losses')),
        h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('import.loss')), h('th', { scope: 'col' }, t('import.count')))),
        h('tbody', null, ...rep.losses.map((l) => h('tr', null, h('th', { scope: 'row', lang: 'en' }, l.what), h('td', null, String(l.count))))))) : null,
    rep?.questions.length ? [h('h2', null, t('import.questions')), h('p', null, t('import.questions_help')),
      h('ul', null, ...rep.questions.map((q) => h('li', null, t(`import.question.${q}`))))] : null);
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
