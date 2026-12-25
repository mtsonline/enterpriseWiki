// Reading the package of an SDK plugin (.ewp) as the wiki will, before it
// is installed: its programs, files, grants and events. Nothing is stored
// or started (installing comes with signed packages, plan P5c).
import { api, postForm, humanSize } from '../core/api';
import { fmtDate, h } from '../core/dom';
import { t } from '../core/i18n';
import { toast } from '../core/announce';
import { state } from '../core/state';
import { button, checkbox, confirmDialog, errorText, field, formDialog, textArea, textInput } from '../components/ui';
import { requestAction } from './adminKeyApprovals';
import { verifyControl, verifyReport, type VerifyResult } from '../components/sdkverify';

interface PackageView {
  id: string; version: string; name: Record<string, string>; license: string; programs: Record<string, string>; database: boolean;
  grants: { key: string; reason: Record<string, string> }[]; events: string[]; emits: { name: string; label: Record<string, string>; payload: string }[]; permissions: string[];
  files: { path: string; size: number; sha256: string }[]; signature: { level: string; key?: string; partner?: string; expires?: string; key_changed_from?: string };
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
      // the publisher's key change: both keys signed that this key follows the former one
      ...(v.signature.key_changed_from ? [h('dt', null, t('plugins.package.key_changed_from')), h('dd', null, h('code', { class: 'ew-break' }, v.signature.key_changed_from))] : []),
      h('dt', null, t('plugins.package.license')), h('dd', null, v.license || '–'),
      h('dt', null, t('plugins.package.programs')), h('dd', null, Object.keys(v.programs).sort().join(', ')),
      h('dt', null, t('plugins.package.database')), h('dd', null, t(v.database ? 'common.yes' : 'common.no')),
      h('dt', null, t('plugins.package.grants')), h('dd', null, v.grants.length
        ? h('ul', { class: 'ew-plain-list' }, ...v.grants.map((g) => h('li', null, h('code', null, g.key), ' – ', pick(g.reason))))
        : t('plugins.package.none')),
      h('dt', null, t('plugins.package.events')), h('dd', null, v.events.length ? v.events.join(', ') : t('plugins.package.none')),
      h('dt', null, t('plugins.package.emits')), h('dd', null, v.emits.length
        ? h('ul', { class: 'ew-plain-list' }, ...v.emits.map((e) => h('li', null, h('code', null, e.name), ' – ', pick(e.label),
          h('details', null, h('summary', null, t('plugins.package.payload', { name: e.name })), h('pre', { class: 'ew-code' }, e.payload)))))
        : t('plugins.package.none'))),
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
  return h('section', { class: 'ew-panel', 'aria-labelledby': 'ew-pkg-h' },
    h('h2', { id: 'ew-pkg-h' }, t('plugins.package.title')), h('p', null, t('plugins.package.help')), form);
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
  return h('section', { class: 'ew-panel', 'aria-labelledby': 'ew-pkg-keys-h' },
    h('h2', { id: 'ew-pkg-keys-h' }, t('plugins.package_keys.title')),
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

interface Revocations {
  serial: number; issued?: string; taken_at?: string; switched_off?: string[];
  entries: { plugin?: string; versions?: string[]; key?: string; reason: string }[];
}

/**
 * The revocation list of the project: what the wiki has, and taking a
 * newer one as a file (signed by the project; the server checks it and
 * switches off the installed plugins on it, their data stays).
 */
export async function packageRevocations(reload: () => Promise<void>): Promise<HTMLElement> {
  const r = await api.get<Revocations>('admin/plugins/sdk/revocations');
  const input = h('input', { type: 'file', accept: '.json,application/json' }) as HTMLInputElement;
  const status = h('div', { role: 'status', 'aria-live': 'polite' });
  const form = h('form', { class: 'ew-form', novalidate: true },
    field(t('plugins.revocations.file'), input, { help: t('plugins.revocations.file_help') }),
    h('div', { class: 'ew-form-actions' }, button(t('plugins.revocations.take'), () => undefined, { type: 'submit' })), status);
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const file = input.files?.[0];
    if (!file) { input.focus(); return; }
    try {
      const body = new FormData();
      body.append('list', file);
      const res = await postForm<Revocations>('admin/plugins/sdk/revocations', body);
      toast(res.switched_off?.length
        ? t('plugins.revocations.taken_off', { serial: res.serial, plugins: res.switched_off.join(', ') })
        : t('plugins.revocations.taken', { serial: res.serial }));
      await reload();
    } catch (e) {
      status.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
    }
  });
  const what = (e: Revocations['entries'][number]): string => e.key
    ? t('plugins.revocations.key', { key: e.key })
    : e.versions?.length ? `${e.plugin} ${e.versions.join(', ')}` : t('plugins.revocations.all_versions', { plugin: e.plugin ?? '' });
  return h('section', { class: 'ew-panel', 'aria-labelledby': 'ew-pkg-rev-h' },
    h('h2', { id: 'ew-pkg-rev-h' }, t('plugins.revocations.title')), h('p', { class: 'ew-help' }, t('plugins.revocations.help')),
    r.serial
      ? h('p', null, t('plugins.revocations.have', { serial: r.serial, issued: fmtDate(r.issued ?? '', state.lang), taken: fmtDate(r.taken_at ?? '', state.lang) }))
      : h('p', null, t('plugins.revocations.none')),
    r.entries.length ? h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('plugins.revocations.title')),
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('plugins.revocations.what')), h('th', { scope: 'col' }, t('plugins.revocations.reason')))),
      h('tbody', null, ...r.entries.map((e) => h('tr', null, h('td', null, h('code', { class: 'ew-break' }, what(e))), h('td', null, e.reason)))))
      : null,
    form);
}

interface HandedIn {
  id: number; plugin_id: string; version: string; level: string; state: string; reason?: string; source: string;
  submitted_at: string; view: PackageView; grants: string[]; net: string[]; allow_internal: boolean; error?: string;
  /** For a waiting package of an installed plugin: what installing it changes (plan P5d). */
  update?: { from_version: string; from_state: string; grants: string[]; net: string[]; allow_internal: boolean; migrations: string[]; newer: boolean;
    signer_changed: boolean; from_level: string };
  /** For an installed package: the previous version it can go back to. */
  rollback?: { to_id: number; to_version: string; migrations: string[]; proven: boolean };
  /** The latest check with its examples (plan P5e). */
  verify?: { result?: VerifyResult; grants?: string[]; at?: string;
    /** the probe by the program of this wiki before the update to it */
    probe?: { result: VerifyResult; version: string; at: string } };
}

/** Grants that see all data of an area (only for signed packages). */
const providerGrants = ['auth.provide', 'content.index', 'content.inspect', 'files.inspect', 'storage.provide', 'office.provide',
  'mail.sign', 'audit.export', 'analytics.read', 'ai.provide', 'federation.provide'];

/**
 * The consent to an installation: every grant and network target the
 * package asks for, each to confirm on its own (what is left out the
 * plugin does not get), grants that see all data of an area set apart.
 * For an update, what the installed version had is checked already, new
 * grants are marked, dropped ones named, and a change of stored data needs
 * its own confirmation.
 */
function installDialog(p: HandedIn, reload: () => Promise<void>): void {
  const lang = document.documentElement.lang || 'en';
  const pick = (m: Record<string, string>) => m[lang] ?? m.en ?? Object.values(m)[0] ?? '';
  const grants = p.view.grants.filter((g) => !g.key.startsWith('net:'));
  const targets = p.view.grants.filter((g) => g.key.startsWith('net:'));
  const up = p.update;
  const had = new Set([...(up?.grants ?? []), ...(up?.net ?? []).map((n) => `net:${n.toLowerCase()}`)]);
  const box = (key: string, text: string, reason: Record<string, string>) => {
    const isNew = !!up && !had.has(key.startsWith('net:') ? key.toLowerCase() : key);
    return checkbox(isNew ? t('plugins.packages.new_grant', { key: text }) : text, !!up && !isNew, { help: pick(reason) });
  };
  const boxes = grants.map((g) => ({ key: g.key, cb: box(g.key, g.key, g.reason) }));
  const nets = targets.map((g) => ({ key: g.key.slice(4), cb: box(g.key, g.key.slice(4), g.reason) }));
  const internal = checkbox(t('plugins.packages.allow_internal'), !!up?.allow_internal, { help: t('plugins.packages.allow_internal_help') });
  const asked = new Set(p.view.grants.map((g) => g.key.startsWith('net:') ? g.key.toLowerCase() : g.key));
  const dropped = [...had].filter((k) => !asked.has(k)).map((k) => k.startsWith('net:') ? k.slice(4) : k);
  const dataChange = checkbox(t('plugins.packages.data_change'), false);
  const changesData = !!up && up.migrations.length > 0;
  const plain = boxes.filter((b) => !providerGrants.includes(b.key));
  const provider = boxes.filter((b) => providerGrants.includes(b.key));
  const group = (legend: string, items: { cb: { el: HTMLElement } }[], note?: HTMLElement) => h('fieldset', { class: 'ew-fieldset' },
    h('legend', null, legend), note ?? null, ...items.map((b) => b.cb.el));
  formDialog(t(up ? 'plugins.packages.update_title' : 'plugins.packages.install_title', { id: p.plugin_id, version: p.version, from: up?.from_version ?? '' }), h('div', null,
    h('p', { class: p.level === 'unsigned' ? 'ew-notice ew-notice--warning' : 'ew-notice ew-notice--info' },
      t(`plugins.package.level_${p.level}`, { partner: p.view.signature.partner ?? '', expires: p.view.signature.expires ?? '' })),
    up ? h('p', null, t('plugins.packages.update_help', { from: up.from_version })) : null,
    h('p', null, t('plugins.packages.install_help')),
    dropped.length ? h('p', null, t('plugins.packages.dropped', { list: dropped.join(', ') })) : null,
    changesData ? h('div', { class: 'ew-notice ew-notice--warning' },
      h('p', null, t('plugins.packages.changes_data', { from: up.from_version, list: up.migrations.join(', ') })), dataChange.el) : null,
    p.view.database ? h('p', null, t('plugins.packages.own_database')) : null,
    plain.length ? group(t('plugins.packages.grants'), plain) : null,
    provider.length ? group(t('plugins.packages.provider_grants'), provider, h('p', { class: 'ew-notice ew-notice--warning' }, t('plugins.packages.provider_help'))) : null,
    nets.length ? group(t('plugins.packages.targets'), [...nets, { cb: internal }]) : null,
    !boxes.length && !nets.length ? h('p', null, t('plugins.packages.no_grants')) : null,
    // the check with the grants as they are ticked now
    h('h3', null, t('sdkverify.title', { name: p.plugin_id })), h('p', { class: 'ew-help' }, t('sdkverify.help')),
    verifyControl(p.plugin_id, () => api.post<VerifyResult>(`admin/plugins/sdk/packages/${p.id}/verify`,
      { grants: boxes.filter((b) => b.cb.input.checked).map((b) => b.key) }))),
  t(up ? 'plugins.packages.update' : 'plugins.packages.install'), async () => {
    if (changesData && !dataChange.input.checked) {
      dataChange.input.focus();
      throw new Error(t('plugins.packages.data_change_needed'));
    }
    let res: HandedIn;
    try {
      res = await api.post<HandedIn>(`admin/plugins/sdk/packages/${p.id}/install`, {
        grants: boxes.filter((b) => b.cb.input.checked).map((b) => b.key),
        net: nets.filter((b) => b.cb.input.checked).map((b) => b.key),
        allow_internal: nets.length > 0 && internal.input.checked,
        data_change: changesData && dataChange.input.checked,
      });
    } catch (e) {
      await reload(); // the list shows the result of the check that did not pass
      throw e;
    }
    toast(t(res.state === 'active' ? 'plugins.packages.installed' : 'plugins.packages.install_failed', { id: res.plugin_id, error: res.error ?? '' }),
      res.state === 'active' ? 'ok' : 'error');
    await reload();
  }, { wide: true });
}

/**
 * Packages handed in for installation (plan P5c): hand one in (it waits for
 * an administrator's decision and never becomes active by itself), see the
 * waiting and refused ones, refuse one with a reason.
 */
export async function packagesHandedIn(reload: () => Promise<void>): Promise<HTMLElement> {
  const { packages } = await api.get<{ packages: HandedIn[] }>('admin/plugins/sdk/packages');
  const input = h('input', { type: 'file', accept: '.ewp,application/x-tar' }) as HTMLInputElement;
  const status = h('div', { role: 'status', 'aria-live': 'polite' });
  const form = h('form', { class: 'ew-form', novalidate: true },
    field(t('plugins.packages.file'), input, { help: t('plugins.packages.file_help') }),
    h('div', { class: 'ew-form-actions' }, button(t('plugins.packages.submit'), () => undefined, { type: 'submit' })), status);
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const file = input.files?.[0];
    if (!file) { input.focus(); return; }
    try {
      const body = new FormData();
      body.append('package', file);
      const p = await postForm<HandedIn>('admin/plugins/sdk/packages', body);
      toast(t('plugins.packages.submitted', { id: p.plugin_id, version: p.version }));
      await reload();
    } catch (e) {
      status.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
    }
  });
  const refuse = (p: HandedIn): void => {
    const reason = textInput({ name: 'reason', maxlength: 500 });
    formDialog(t('plugins.packages.refuse_title', { id: p.plugin_id, version: p.version }), h('div', null,
      field(t('plugins.packages.reason'), reason, { required: true })), t('plugins.packages.refuse'), async () => {
      await api.post(`admin/plugins/sdk/packages/${p.id}/refuse`, { reason: reason.value.trim() });
      await reload();
    });
  };
  const toggle = async (p: HandedIn, on: boolean): Promise<void> => {
    try {
      if (on) await api.post(`admin/plugins/sdk/packages/${p.id}/enable`, {});
      else await api.post(`admin/plugins/sdk/packages/${p.id}/disable`, {});
      toast(t(on ? 'plugins.packages.enabled' : 'plugins.packages.disabled', { id: p.plugin_id }));
      await reload();
    } catch (e) { toast(errorText(e), 'error'); }
  };
  const rollback = (p: HandedIn): void => {
    const to = p.rollback?.to_version ?? '';
    formDialog(t('plugins.packages.rollback_title', { id: p.plugin_id, version: p.version, to }),
      h('p', null, t('plugins.packages.rollback_help', { version: p.version, to })), t('plugins.packages.rollback'), async () => {
        await api.post(`admin/plugins/sdk/packages/${p.id}/rollback`, {});
        toast(t('plugins.packages.rolled_back', { id: p.plugin_id, to }));
        await reload();
      });
  };
  const remove = (p: HandedIn): void => {
    formDialog(t('plugins.packages.remove_title', { id: p.plugin_id, version: p.version }),
      h('p', null, t('plugins.packages.remove_help', { id: p.plugin_id })), t('plugins.packages.remove'), async () => {
        await api.post(`admin/plugins/sdk/packages/${p.id}/remove`, {});
        toast(t('plugins.packages.removed', { id: p.plugin_id }));
        await reload();
      });
  };
  const label = (key: string, p: HandedIn) => t(key, { id: p.plugin_id, version: p.version });
  /** Going back: a button, or why it is possible only through the backup. */
  const back = (p: HandedIn): HTMLElement[] => {
    if (!p.rollback) return [];
    if (p.rollback.migrations.length && !p.rollback.proven) {
      return [h('div', { class: 'ew-help' }, t('plugins.packages.rollback_backup', { to: p.rollback.to_version }))];
    }
    const go = button(t('plugins.packages.rollback'), () => rollback(p), {
      variant: 'secondary', ariaLabel: t('plugins.packages.rollback_label', { id: p.plugin_id, to: p.rollback.to_version }) });
    // after migrations only because the check proved it: say so
    return p.rollback.migrations.length ? [h('div', { class: 'ew-help' }, t('plugins.packages.rollback_proven', { to: p.rollback.to_version })), go] : [go];
  };
  /** The check of an installed plugin, with its confirmed grants. */
  const check = (p: HandedIn): HTMLElement => verifyControl(p.plugin_id,
    () => api.post<VerifyResult>(`admin/plugins/sdk/packages/${p.id}/verify`, { grants: p.grants }));
  const actions = (p: HandedIn): HTMLElement[] => {
    switch (p.state) {
      case 'pending':
        // an update that is not newer, or signed by another key, cannot be
        // installed (the server refuses it too); the row says why
        if (p.update && (!p.update.newer || p.update.signer_changed)) {
          return [button(t('plugins.packages.refuse'), () => refuse(p), { variant: 'secondary', ariaLabel: label('plugins.packages.refuse_label', p) })];
        }
        return [button(t('plugins.packages.install'), () => installDialog(p, reload), { ariaLabel: label('plugins.packages.install_label', p) }),
          button(t('plugins.packages.refuse'), () => refuse(p), { variant: 'secondary', ariaLabel: label('plugins.packages.refuse_label', p) })];
      case 'active':
        return [button(t('plugins.packages.disable'), () => toggle(p, false), { variant: 'secondary', ariaLabel: label('plugins.packages.disable_label', p) }), ...back(p),
          button(t('plugins.packages.remove'), () => remove(p), { variant: 'secondary', ariaLabel: label('plugins.packages.remove_label', p) }), check(p)];
      case 'disabled':
        return [button(t('plugins.packages.enable'), () => toggle(p, true), { variant: 'secondary', ariaLabel: label('plugins.packages.enable_label', p) }), ...back(p),
          button(t('plugins.packages.remove'), () => remove(p), { variant: 'secondary', ariaLabel: label('plugins.packages.remove_label', p) }), check(p)];
    }
    return [];
  };
  return h('section', { class: 'ew-panel', 'aria-labelledby': 'ew-pkgs-h' },
    h('h2', { id: 'ew-pkgs-h' }, t('plugins.packages.title')), h('p', { class: 'ew-help' }, t('plugins.packages.help')), form,
    packages.length ? h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('plugins.packages.title')),
      h('thead', null, h('tr', null, ...['plugin', 'level', 'state', 'submitted', 'actions'].map((c) => h('th', { scope: 'col' }, t(`plugins.packages.col.${c}`))))),
      h('tbody', null, ...packages.map((p) => h('tr', null,
        h('td', null, h('code', null, p.plugin_id), ` ${p.version}`, p.source === 'inbox' ? h('div', { class: 'ew-help' }, t('plugins.packages.from_inbox')) : null,
          p.update ? h('div', { class: 'ew-help' }, t(p.update.newer ? 'plugins.packages.update_of' : 'plugins.packages.not_newer', { from: p.update.from_version })) : null,
          p.update?.signer_changed ? h('div', { class: 'ew-help' }, t('plugins.packages.signer_changed', { from: p.update.from_version })) : null),
        h('td', null, t(`plugins.package.level_short.${p.level}`)),
        h('td', null, h('span', null, t(`plugins.packages.state.${p.state}`)), p.reason ? h('div', { class: 'ew-help' }, p.reason) : null,
          p.error ? h('div', { class: 'ew-help' }, p.error) : null,
          // the latest check, with its results to open
          p.verify?.result ? h('details', { class: 'ew-help' },
            h('summary', null, t(p.verify.result.passed ? 'sdkverify.last_passed' : 'sdkverify.last_failed', { at: fmtDate(p.verify.at ?? '', state.lang) })),
            verifyReport(p.verify.result, p.plugin_id)) : null,
          // the probe before the update of the wiki to this version
          p.verify?.probe ? h('details', { class: 'ew-help' },
            h('summary', null, t(p.verify.probe.result.passed ? 'sdkverify.probe_passed' : 'sdkverify.probe_failed',
              { version: p.verify.probe.version, at: fmtDate(p.verify.probe.at, state.lang) })),
            verifyReport(p.verify.probe.result, p.plugin_id)) : null),
        h('td', null, fmtDate(p.submitted_at, state.lang)),
        h('td', { class: 'ew-actions' }, ...actions(p))))))
      : h('p', null, t('plugins.packages.empty')));
}

interface Leftover { plugin_id: string; database: boolean; files: boolean; settings: boolean; events: number; account: boolean }

/** What SDK plugins that are not installed left behind, and deleting it
 * after a backup (instance administrators; the server checks everything). */
export async function packageLeftovers(reload: () => Promise<void>): Promise<HTMLElement> {
  const list = await api.get<Leftover[]>('admin/plugins/sdk/leftovers');
  const del = (x: Leftover): void => {
    const confirm = textInput({ name: 'confirm', autocomplete: 'off' });
    const own = checkbox(t('plugins.leftovers.own_backup'), false, { help: t('plugins.leftovers.own_backup_help') });
    own.el.hidden = true;
    formDialog(t('plugins.leftovers.delete_title', { id: x.plugin_id }), h('div', null,
      h('p', null, t('plugins.leftovers.delete_help', { id: x.plugin_id })),
      field(t('plugins.leftovers.confirm', { id: x.plugin_id }), confirm, { required: true }), own.el), t('plugins.leftovers.delete'), async () => {
      try {
        const res = await api.post<{ backup: string[] }>(`admin/plugins/sdk/${encodeURIComponent(x.plugin_id)}/data/delete`,
          { confirm: confirm.value.trim(), own_backup: own.input.checked });
        toast(res.backup.length ? t('plugins.leftovers.deleted_backup', { id: x.plugin_id, files: res.backup.join(', ') }) : t('plugins.leftovers.deleted', { id: x.plugin_id }));
      } catch (e) {
        // pg_dump is missing: the administrator may confirm an own backup
        if (errorText(e).includes('pg_dump')) own.el.hidden = false;
        throw e;
      }
      await reload();
    });
  };
  const what = (x: Leftover): string => [x.database ? t('plugins.leftovers.database') : '', x.files ? t('plugins.leftovers.files') : '',
    x.settings ? t('plugins.leftovers.settings') : '', x.events ? t('plugins.leftovers.events', { n: x.events }) : '',
    x.account ? t('plugins.leftovers.account') : ''].filter(Boolean).join(', ');
  return h('section', { class: 'ew-panel', 'aria-labelledby': 'ew-leftovers-h' },
    h('h2', { id: 'ew-leftovers-h' }, t('plugins.leftovers.title')), h('p', { class: 'ew-help' }, t('plugins.leftovers.help')),
    list.length ? h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('plugins.leftovers.title')),
      h('thead', null, h('tr', null, ...['plugin', 'what', 'actions'].map((c) => h('th', { scope: 'col' }, t(`plugins.leftovers.col.${c}`))))),
      h('tbody', null, ...list.map((x) => h('tr', null, h('td', null, h('code', null, x.plugin_id)), h('td', null, what(x)),
        h('td', { class: 'ew-actions' }, button(t('plugins.leftovers.delete'), () => del(x), {
          variant: 'secondary', ariaLabel: t('plugins.leftovers.delete_label', { id: x.plugin_id }) }))))))
      : h('p', null, t('plugins.leftovers.empty')));
}
