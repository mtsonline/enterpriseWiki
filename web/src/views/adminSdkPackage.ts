// Reading the package of an SDK plugin (.ewp) as the wiki will, before it
// is installed: its programs, files, grants and events. Nothing is stored
// or started (installing comes with signed packages, plan P5c).
import { postForm, humanSize } from '../core/api';
import { h } from '../core/dom';
import { t } from '../core/i18n';
import { button, errorText, field } from '../components/ui';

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
