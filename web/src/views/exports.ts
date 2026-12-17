// Exports of pages in formats of SDK plugins (internal/app/sdkexports.go):
// in the menu of a page or category "Export", a dialog to choose the
// format and its options; the export is made in the background and the
// person is told when it is ready; in the profile one's exports with the
// download (only the person, for a few days).
import { api, humanSize } from '../core/api';
import { fmtDate, h, mount } from '../core/dom';
import { t } from '../core/i18n';
import { state } from '../core/state';
import { button, checkbox, errorText, field, openDialog, select, textArea, textInput } from '../components/ui';
import { toast } from '../core/announce';
import { registerPageAction, type PageTarget } from '../coreplugin';

type Text = Record<string, string>;
interface Option { name: string; labels: Text; type: string; required?: boolean; options?: string[]; option_labels?: Record<string, Text>; default?: string }
interface Format { plugin: string; exporter: string; label: Text; description?: Text; options: Option[] }
interface Export { id: number; plugin: string; exporter: string; status: 'pending' | 'running' | 'done' | 'failed'; requested_at: string; expires_at?: string; name?: string; size?: number; error?: string }

const inLang = (x?: Text) => (x ? x[state.lang] ?? x.en ?? Object.values(x)[0] ?? '' : '');

/** The formats of the plugins (none on errors). */
async function formats(): Promise<Format[]> {
  try { return (await api.get<{ formats: Format[] }>('exports/formats')).formats; } catch { return []; }
}

/** The dialog to export a page or a category. */
async function exportDialog(target: PageTarget): Promise<void> {
  const list = await formats();
  if (!list.length) return;
  const status = h('p', { role: 'status', class: 'ew-help' });
  const choose = select(list.map((f, i) => ({ value: String(i), label: inLang(f.label) })), '0', 'export-format');
  const desc = h('p', { class: 'ew-help' });
  const opts = h('div');
  let read: (() => [string, unknown])[] = [];
  const showOptions = () => {
    const f = list[Number(choose.value)];
    desc.textContent = inLang(f?.description);
    read = [];
    mount(opts, ...(f?.options ?? []).map((o) => {
      const label = inLang(o.labels);
      if (o.type === 'bool') {
        const c = checkbox(label, o.default === 'true', { name: o.name });
        read.push(() => [o.name, c.input.checked]);
        return c.el;
      }
      if (o.type === 'select') {
        const s = select((o.options ?? []).map((v) => ({ value: v, label: inLang(o.option_labels?.[v]) || v })), o.default, o.name);
        read.push(() => [o.name, s.value]);
        return field(label, s, { required: o.required });
      }
      if (o.type === 'textarea') {
        const ta = textArea({ name: o.name, value: o.default ?? '', rows: 4 });
        ta.required = !!o.required;
        read.push(() => [o.name, ta.value]);
        return field(label, ta, { required: o.required });
      }
      const kind = ['number', 'date', 'time', 'url'].includes(o.type) ? o.type : 'text';
      const i = textInput({ name: o.name, value: o.default, type: kind, required: o.required });
      read.push(() => [o.name, kind === 'number' && i.value !== '' ? Number(i.value) : i.value]);
      return field(label, i, { required: o.required });
    }));
  };
  choose.addEventListener('change', showOptions);
  showOptions();
  const sub = target.type === 'category' ? checkbox(t('export.recursive'), true, { name: 'recursive' }) : null;
  const form = h('form', { class: 'ew-form', 'aria-label': t('export.title') },
    field(t('export.format'), choose), desc, opts, sub?.el ?? null, status);
  let dlg: { close: () => void } | null = null;
  const start = button(t('export.start'), async () => {
    if (!(form as HTMLFormElement).reportValidity()) return;
    const f = list[Number(choose.value)];
    // leave out empty texts: an option not given takes its default
    const options = Object.fromEntries(read.map((r) => r()).filter(([, v]) => v !== ''));
    try {
      await api.post('exports', { plugin: f.plugin, exporter: f.exporter, objects: [{ kind: target.type, id: target.id }],
        recursive: sub?.input.checked ?? false, options, lang: state.lang });
      toast(t('export.started'));
      dlg?.close();
    } catch (e) {
      status.textContent = errorText(e);
    }
  }, { variant: 'primary' });
  dlg = openDialog(t('export.title'), form, [start]);
}

/** Registers "Export" in the menu of pages and categories (only with formats). */
export function registerExports(): void {
  registerPageAction({
    id: 'core.element.export', order: 96, label: () => t('export.title'),
    render: (target) => {
      // known with the site: the button is there at once or not at all,
      // so nothing moves while the page loads
      if (!state.user || !state.site?.export_formats) return null;
      return button(t('export.title'), () => { void exportDialog(target); }, { variant: 'secondary' });
    },
  });
}

/** One export: when asked for, its state, and the download when ready. */
function exportItem(e: Export): HTMLElement {
  const asked = fmtDate(e.requested_at, state.lang);
  if (e.status === 'done') {
    return h('li', null,
      h('a', { href: `/api/v1/me/exports/${e.id}/file`, download: e.name ?? '' }, t('export.download', { name: e.name ?? '', date: asked })),
      ' ', h('span', { class: 'ew-muted' }, t('export.until', { date: fmtDate(e.expires_at, state.lang), size: humanSize(e.size ?? 0) })));
  }
  return h('li', null, t('export.asked', { date: asked }), ' ', h('strong', null, t(`export.status_${e.status}`)),
    e.status === 'failed' && e.error ? h('span', { class: 'ew-muted' }, ' ', e.error) : null);
}

/** Profile: my exports; the list updates itself while one is made. */
export async function exportsSection(): Promise<HTMLElement | null> {
  const r = await api.get<{ exports: Export[] }>('me/exports').catch(() => null);
  if (!r || (!r.exports.length && !state.site?.export_formats)) return null;
  const list = h('ul', { class: 'ew-exports' });
  const sec = h('section', { class: 'ew-section', id: 'ew-exports', 'aria-labelledby': 'ew-ex-h' }, h('h2', { id: 'ew-ex-h' }, t('export.mine')),
    h('p', { class: 'ew-help' }, t('export.mine_help')), list);
  let timer: number | undefined;
  const show = (exports: Export[]) => {
    mount(list, ...(exports.length ? exports.map(exportItem) : [h('li', null, t('export.none'))]));
    window.clearTimeout(timer);
    // while one is made, look again now and then (only while the profile is shown)
    if (exports.some((e) => e.status === 'pending' || e.status === 'running')) {
      timer = window.setTimeout(() => {
        if (!sec.isConnected) return;
        void api.get<{ exports: Export[] }>('me/exports').then((x) => show(x.exports), () => undefined);
      }, 3000);
    }
  };
  show(r.exports);
  return sec;
}
