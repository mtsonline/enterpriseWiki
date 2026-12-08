// Reading the package of an SDK plugin (.ewp) as the wiki will, before it
// is installed: its programs, files, grants and events. Nothing is stored
// or started (installing comes with signed packages, plan P5c).
import { api, postForm, humanSize } from '../core/api';
import { fmtDate, h } from '../core/dom';
import { t } from '../core/i18n';
import { toast } from '../core/announce';
import { state } from '../core/state';
import { button, confirmDialog, errorText, field, formDialog, textArea, textInput } from '../components/ui';
import { requestAction } from './adminKeyApprovals';

interface PackageView {
  id: string; version: string; name: Record<string, string>; license: string; programs: Record<string, string>; database: boolean;
  grants: { key: string; reason: Record<string, string> }[]; events: string[]; permissions: string[];
  files: { path: string; size: number; sha256: string }[]; signature: { level: string; key?: string; partner?: string; expires?: string };
}

/** packageInspect is the panel for instance administrators. */
export function packageInspect(): HTMLElement {
  const lang = document.documentElement.lang || 'en';
  const input = h('input', { type: 'file', accept: '.ewp,application/x-tar' }) as HTMLInputElement;
  const result = h('div', { role: 'status', 'aria-live': 'polite' });
  const pick = (m: Record<string, string>) => m[lang] ?? m.en ?? Object.values(m)[0] ?? '';
  const show = (v: PackageView): HTMLElement => h('div', null,
    h('h3', null, `${pick(v.name) || v.id} ${v.version}`),
    h('p', { class: v.signature.level === 'unsigned' ? 'ew-notice ew-notice--warning' : 'ew-notice ew-notice--info' },
      t(`plugins.package.level_${v.signature.level}`, { partner: v.signature.partner ?? '', expires: v.signature.expires ?? '' })),
    h('dl', { class: 'ew-dl' },
      h('dt', null, t('plugins.package.id')), h('dd', null, h('code', null, v.id)),
      ...(v.signature.key ? [h('dt', null, t('plugins.package.key')), h('dd', null, h('code', { class: 'ew-break' }, v.signature.key))] : []),
      h('dt', null, t('plugins.package.license')), h('dd', null, v.license || '–'),
      h('dt', null, t('plugins.package.programs')), h('dd', null, Object.keys(v.programs).sort().join(', ')),
      h('dt', null, t('plugins.package.database')), h('dd', null, t(v.database ? 'common.yes' : 'common.no')),
      h('dt', null, t('plugins.package.grants')), h('dd', null, v.grants.length
        ? h('ul', { class: 'ew-plain-list' }, ...v.grants.map((g) => h('li', null, h('code', null, g.key), ' – ', pick(g.reason))))
        : t('plugins.package.none')),
      h('dt', null, t('plugins.package.events')), h('dd', null, v.events.length ? v.events.join(', ') : t('plugins.package.none'))),
    h('table', { class: 'ew-table' }, h('caption', null, t('plugins.package.files')),
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('plugins.package.path')), h('th', { scope: 'col' }, t('plugins.package.size')),
        h('th', { scope: 'col' }, 'SHA-256'))),
      h('tbody', null, ...v.files.map((f) => h('tr', null, h('td', null, h('code', null, f.path)), h('td', null, humanSize(f.size)),
        h('td', null, h('code', { class: 'ew-break' }, f.sha256)))))));
  const form = h('form', { class: 'ew-form', novalidate: true },
    field(t('plugins.package.file'), input, { help: t('plugins.package.file_help') }),
    h('div', { class: 'ew-form-actions' }, button(t('plugins.package.inspect'), () => undefined, { type: 'submit' })), result);
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const file = input.files?.[0];
    if (!file) { input.focus(); return; }
    try {
      const body = new FormData();
      body.append('package', file);
      result.replaceChildren(show(await postForm<PackageView>('admin/plugins/sdk/package/inspect', body)));
    } catch (e) {
      result.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
    }
  });
  return h('section', { class: 'ew-panel', 'aria-labelledby': 'pkg-h' },
    h('h2', { id: 'pkg-h' }, t('plugins.package.title')), h('p', null, t('plugins.package.help')), form);
}

interface PackageKey { key_id: string; name: string; added_at: string }

/**
 * The keys this wiki trusts for packages (level organization): listed for
 * instance administrators; adding and removing one is a request under the
 * policy of its action (confirmed at once with a signature, approved by
 * others as the policy says). The server checks the key and every right.
 */
export async function packageKeys(reload: () => Promise<void>): Promise<HTMLElement> {
  const data = await api.get<{ action: string; keys: PackageKey[]; official: string[] }>('admin/plugins/sdk/keys');
  const add = (): void => {
    const name = textInput({ name: 'name' });
    const key = textArea({ rows: 6, name: 'key' });
    formDialog(t('plugins.package_keys.add'), h('div', null,
      field(t('plugins.package_keys.name'), name, { required: true, help: t('plugins.package_keys.name_help') }),
      field(t('plugins.package_keys.key'), key, { required: true, help: t('plugins.package_keys.key_help') })), t('plugins.package_keys.add'), async () => {
      await requestAction(data.action, { add: key.value.trim(), name: name.value.trim() });
      await reload();
    }, { wide: true });
  };
  const remove = async (k: PackageKey): Promise<void> => {
    if (!(await confirmDialog(t('plugins.package_keys.remove_confirm', { name: k.name }), t('plugins.package_keys.remove')))) return;
    try {
      await requestAction(data.action, { remove: k.key_id, name: k.name });
      await reload();
    } catch (e) { toast(errorText(e), 'error'); }
  };
  return h('section', { class: 'ew-panel', 'aria-labelledby': 'pkg-keys-h' },
    h('h2', { id: 'pkg-keys-h' }, t('plugins.package_keys.title')),
    h('p', { class: 'ew-help' }, t('plugins.package_keys.help', { official: data.official.length })),
    data.keys.length ? h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('plugins.package_keys.title')),
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('plugins.package_keys.name')), h('th', { scope: 'col' }, t('plugins.package.key')),
        h('th', { scope: 'col' }, t('plugins.package_keys.added')), h('th', { scope: 'col' }, t('plugins.package_keys.actions')))),
      h('tbody', null, ...data.keys.map((k) => h('tr', null, h('td', null, k.name), h('td', null, h('code', { class: 'ew-break' }, k.key_id)),
        h('td', null, fmtDate(k.added_at, state.lang)),
        h('td', { class: 'ew-actions' }, button(t('plugins.package_keys.remove'), () => remove(k),
          { variant: 'secondary', ariaLabel: t('plugins.package_keys.remove_label', { name: k.name }) }))))))
      : h('p', null, t('plugins.package_keys.empty')),
    h('div', { class: 'ew-actions' }, button(t('plugins.package_keys.add'), add, { variant: 'secondary' })));
}
