// Export and import of the settings page as a settings file (kind:
// settings): the export downloads it, the import shows first what it would
// change and changes it only when confirmed (GET /admin/settings/export,
// POST /admin/settings/import).
import { api } from '../core/api';
import { h } from '../core/dom';
import { t } from '../core/i18n';
import { toast } from '../core/announce';
import { button, errorText, field, openDialog } from '../components/ui';

interface Change { key: string; old: unknown; new: unknown }
interface ImportAnswer { changes: Change[]; locked: string[]; skipped: string[]; applied: boolean }

/** shows a value of the preview (lists and maps as JSON, nothing as –) */
const shown = (v: unknown): string => (v === undefined || v === null || v === '' ? '–' : typeof v === 'object' ? JSON.stringify(v) : String(v));

/** downloads a text as a file of the browser */
function download(name: string, text: string): void {
  const url = URL.createObjectURL(new Blob([text], { type: 'application/yaml' }));
  const a = h('a', { href: url, download: name, hidden: true });
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function keyList(title: string, keys: string[] | null | undefined): HTMLElement | null {
  if (!keys?.length) return null;
  return h('div', null, h('h3', null, title), h('ul', null, ...keys.map((k) => h('li', null, h('code', null, k)))));
}

/** The preview of an import; resolves true once the import was applied. */
function preview(file: string, ans: ImportAnswer): Promise<boolean> {
  return new Promise((resolve) => {
    let applied = false;
    const alert = h('div', { class: 'ew-form-alert', role: 'alert' });
    const table = ans.changes.length === 0
      ? h('p', null, t('settings.import_none'))
      : h('div', { class: 'ew-table-wrap', tabindex: '0', role: 'region', 'aria-label': t('settings.import_changes') },
        h('table', { class: 'ew-table' },
          h('caption', null, t('settings.import_changes')),
          h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('settings.import_setting')), h('th', { scope: 'col' }, t('settings.import_now')), h('th', { scope: 'col' }, t('settings.import_new')))),
          h('tbody', null, ...ans.changes.map((c) => h('tr', null, h('th', { scope: 'row' }, h('code', null, c.key)), h('td', null, shown(c.old)), h('td', null, shown(c.new)))))));
    const actions = [button(t('common.cancel'), () => d.close())];
    if (ans.changes.length > 0) {
      actions.push(button(t('settings.import_apply'), async () => {
        alert.textContent = '';
        try {
          const done = await api.post<ImportAnswer>('admin/settings/import', { file, apply: true });
          applied = done.applied;
          toast(t('settings.import_done', { n: done.changes.length }));
          d.close();
        } catch (e) { alert.textContent = errorText(e); }
      }, { variant: 'primary' }));
    }
    const d = openDialog(t('settings.import_preview'), h('div', null, alert, table,
      keyList(t('settings.import_locked'), ans.locked), keyList(t('settings.import_skipped'), ans.skipped)), actions,
    { wide: true, onClose: () => resolve(applied) });
  });
}

/** The part of the settings page for export and import. */
export function settingsTransfer(): HTMLElement {
  const fileInput = h('input', { type: 'file', accept: '.yaml,.yml,application/yaml,text/yaml', class: 'ew-input' }) as HTMLInputElement;
  const exportBtn = button(t('settings.export'), async () => {
    try {
      const r = await api.get<{ file: string; name: string }>('admin/settings/export');
      download(r.name, r.file);
    } catch (e) { toast(errorText(e), 'error'); }
  });
  const importBtn = button(t('settings.import'), async () => {
    const f = fileInput.files?.[0];
    if (!f) { toast(t('settings.import_choose'), 'error'); fileInput.focus(); return; }
    try {
      const file = await f.text();
      const ans = await api.post<ImportAnswer>('admin/settings/import', { file, apply: false });
      if (await preview(file, ans)) setTimeout(() => location.reload(), 800);
    } catch (e) { toast(errorText(e), 'error'); }
  });
  return h('section', { class: 'ew-panel', 'aria-labelledby': 'ew-settings-transfer' },
    h('h2', { id: 'ew-settings-transfer' }, t('settings.transfer')),
    h('p', { class: 'ew-help' }, t('settings.transfer_help')),
    h('div', { class: 'ew-form-actions' }, exportBtn),
    field(t('settings.import_file'), fileInput),
    h('div', { class: 'ew-form-actions' }, importBtn));
}
