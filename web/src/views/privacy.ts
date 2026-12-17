// The register of personal data (internal/privacy): in the profile, what
// the wiki keeps about the signed-in person, kind by kind, with the number
// of their entries; in the administration, the record of processing
// activities with its CSV. In the profile also the copies of one's own
// data (Art. 15/20 GDPR): ask for one, see it being built, download it.
import { api, humanSize } from '../core/api';
import { fmtDate, h, mount } from '../core/dom';
import { t } from '../core/i18n';
import { state } from '../core/state';
import { button, errorText, openDialog, pageHeader } from '../components/ui';

interface PrivacyTexts { name: string; what: string; purpose: string; basis: string; retention: string; recipients: string }
interface PrivacyExport { id: number; status: 'pending' | 'running' | 'done' | 'failed'; requested_at: string; expires_at?: string; size?: number; error?: string }
interface EraseRequest {
  id: number; user_id: number; status: 'open' | 'confirmed' | 'rejected' | 'withdrawn'; reason: string; requested_at: string;
  handle?: string; display_name?: string; decided_by?: string; decided_at?: string; decision_note?: string;
}
interface PrivacyKind { key: string; plugin?: string; texts: PrivacyTexts; columns?: string[]; entries?: number; by_site?: Record<string, number>; enabled: boolean; sdk?: boolean }

/** One kind as a description list: what, why, legal basis, how long, who receives it. */
function kindDetails(k: PrivacyKind): HTMLElement {
  const row = (label: string, value: string) => [h('dt', null, label), h('dd', null, value)];
  return h('dl', { class: 'ew-privacy-kind' },
    ...row(t('privacy.what'), k.texts.what), ...row(t('privacy.purpose'), k.texts.purpose), ...row(t('privacy.basis'), k.texts.basis),
    ...row(t('privacy.retention'), k.texts.retention), ...row(t('privacy.recipients'), k.texts.recipients));
}

/** One copy of my data: when asked for, its state, and the download when ready. */
function exportItem(e: PrivacyExport): HTMLElement {
  const asked = fmtDate(e.requested_at, state.lang);
  if (e.status === 'done') {
    return h('li', null,
      h('a', { href: `/api/v1/me/privacy/exports/${e.id}/file`, download: `personal-data-${e.id}.zip` }, t('privacy.export_download', { date: asked })),
      ' ', h('span', { class: 'ew-muted' }, t('privacy.export_until', { date: fmtDate(e.expires_at, state.lang), size: humanSize(e.size ?? 0) })));
  }
  return h('li', null, t('privacy.export_asked', { date: asked }), ' ', h('strong', null, t(`privacy.export_status_${e.status}`)),
    e.status === 'failed' && e.error ? h('span', { class: 'ew-muted' }, ' ', e.error) : null);
}

/** Profile: ask for a copy of my data and fetch it; the list updates itself while one is built. */
function exportPart(): HTMLElement {
  const list = h('ul', { class: 'ew-privacy-exports' });
  const status = h('p', { role: 'status', class: 'ew-help' });
  const ask = h('button', { type: 'button', class: 'ew-btn ew-btn--secondary' }, t('privacy.export_request')) as HTMLButtonElement;
  const part = h('div', null, h('h3', { id: 'ew-pv-export-h' }, t('privacy.export_heading')), h('p', { class: 'ew-help' }, t('privacy.export_help')), ask, status, list);
  let timer: number | undefined;
  const load = async () => {
    window.clearTimeout(timer);
    try {
      const r = await api.get<{ exports: PrivacyExport[] }>('me/privacy/exports');
      mount(list, ...r.exports.map(exportItem));
      if (!r.exports.length) mount(list, h('li', null, t('privacy.export_none')));
      const busy = r.exports.some((e) => e.status === 'pending' || e.status === 'running');
      ask.disabled = busy;
      // while a copy is built, look again now and then (only while the profile is shown)
      if (busy && part.isConnected) timer = window.setTimeout(() => void load(), 3000);
    } catch (e) {
      status.textContent = errorText(e);
    }
  };
  ask.addEventListener('click', async () => {
    ask.disabled = true;
    try {
      await api.post('me/privacy/exports', {});
      status.textContent = t('privacy.export_requested');
    } catch (e) {
      status.textContent = errorText(e);
    }
    await load();
  });
  void load();
  return part;
}

/** Profile: ask for my data to be deleted, see the decision, withdraw an open request. */
function erasePart(): HTMLElement {
  const list = h('ul', { class: 'ew-privacy-erase' });
  const status = h('p', { role: 'status', class: 'ew-help' });
  const reason = h('textarea', { id: 'ew-pv-erase-reason', rows: '3', maxlength: '2000', required: '' }) as HTMLTextAreaElement;
  const ask = h('button', { type: 'submit', class: 'ew-btn ew-btn--secondary' }, t('privacy.erase_request')) as HTMLButtonElement;
  const form = h('form', { class: 'ew-form' }, h('label', { for: 'ew-pv-erase-reason' }, t('privacy.erase_reason')), reason, ask) as HTMLFormElement;
  const part = h('div', null, h('h3', null, t('privacy.erase_heading')), h('p', { class: 'ew-help' }, t('privacy.erase_help')), form, status, list);
  const load = async () => {
    try {
      const r = await api.get<{ requests: EraseRequest[] }>('me/privacy/erase-requests');
      mount(list, ...r.requests.map((e) => {
        const withdraw = e.status === 'open'
          ? h('button', { type: 'button', class: 'ew-btn ew-btn--subtle', onclick: async () => {
            try { await api.del(`me/privacy/erase-requests/${e.id}`); status.textContent = t('privacy.erase_withdrawn'); } catch (err) { status.textContent = errorText(err); }
            await load();
          } }, t('privacy.erase_withdraw'))
          : null;
        return h('li', null, t('privacy.erase_asked', { date: fmtDate(e.requested_at, state.lang) }), ' ', h('strong', null, t(`privacy.erase_status_${e.status}`)),
          e.decision_note ? h('p', null, t('privacy.erase_note_label'), ' ', e.decision_note) : null, withdraw);
      }));
      // one open request at a time
      form.hidden = r.requests.some((e) => e.status === 'open' || e.status === 'confirmed');
    } catch (e) {
      status.textContent = errorText(e);
    }
  };
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    ask.disabled = true;
    try {
      await api.post('me/privacy/erase-requests', { reason: reason.value });
      reason.value = '';
      status.textContent = t('privacy.erase_requested');
    } catch (e) {
      status.textContent = errorText(e);
    }
    ask.disabled = false;
    await load();
  });
  void load();
  return part;
}

interface EraseStep { site: string; kind: string; kind_name: string; column: string; entries: number; action: 'delete' | 'anonymize' | 'keep'; reason?: string; choice?: boolean; uncounted?: boolean }
interface ErasePlan { user: number; handle: string; steps: EraseStep[]; plugins: string[] }
interface ErasePluginState { plugin: string; user: number; state: 'open' | 'done'; attempts: number; last_error?: string; erased?: number; created_at: string; done_at?: string }

/**
 * The guided erasure of a person: the preview (per site and kind, what
 * goes, what is anonymized, what stays and why), the choice to delete
 * where rows of others depend on the person's, and the erasure itself –
 * with a confirmed request, or with a reason of the administrator.
 */
export async function eraseDialog(user: { id: number; name: string }, request: number | null, done: () => void): Promise<void> {
  const chosen = new Set<string>();
  // the plan can be long: a region of its own that scrolls and takes the
  // keyboard focus (a scrolling area must be reachable without a mouse)
  const table = h('div', { class: 'ew-erase-plan', role: 'region', tabindex: '0', 'aria-label': t('privacy.erase_preview', { name: user.name }) });
  const alert = h('p', { role: 'alert' });
  const rid = `er-why-${user.id}`;
  const reason = h('textarea', { id: rid, rows: '2', maxlength: '2000', required: request ? undefined : true }) as HTMLTextAreaElement;
  const show = async () => {
    // literal path: every route is found in the frontend (checkRouteCoverage)
    const plan = await api.get<ErasePlan>(`admin/privacy/erase/${user.id}/preview?delete=${encodeURIComponent([...chosen].join(','))}`);
    const rows = plan.steps.map((s) => {
      const cell = s.choice ? (() => {
        const sel = h('select', { 'aria-label': t('privacy.erase_choice', { kind: s.kind_name || s.kind }) },
          h('option', { value: 'anonymize' }, t('privacy.erase_action_anonymize')),
          h('option', { value: 'delete' }, t('privacy.erase_action_delete_choice'))) as HTMLSelectElement;
        sel.value = chosen.has(s.kind) ? 'delete' : 'anonymize';
        sel.addEventListener('change', () => { if (sel.value === 'delete') chosen.add(s.kind); else chosen.delete(s.kind); void show().catch((e) => { alert.textContent = errorText(e); }); });
        return sel;
      })() : t(`privacy.erase_action_${s.action}`);
      return h('tr', null, h('td', null, s.site), h('th', { scope: 'row' }, s.kind_name || s.kind, h('br'), h('code', null, s.column)),
        h('td', null, s.uncounted ? t('privacy.erase_uncounted') : String(s.entries)), h('td', null, cell, s.reason ? h('p', { class: 'ew-help' }, s.reason) : null));
    });
    mount(table,
      h('table', { class: 'ew-table' }, h('caption', null, t('privacy.erase_preview', { name: user.name })),
        h('thead', null, h('tr', null, ...[t('sites.site'), t('privacy.erase_kind'), t('privacy.erase_entries'), t('privacy.erase_action')].map((x) => h('th', { scope: 'col' }, x)))),
        h('tbody', null, ...rows)),
      plan.plugins.length ? h('p', { class: 'ew-help' }, t('privacy.erase_plugins_note', { list: plan.plugins.join(', ') })) : null);
  };
  await show();
  const run = async () => {
    alert.textContent = '';
    if (!request && !reason.value.trim()) { alert.textContent = t('privacy.erase_reason_needed'); reason.focus(); return; }
    try {
      await api.post(`admin/privacy/erase/${user.id}`, { request: request ?? undefined, reason: request ? undefined : reason.value, delete: [...chosen].join(',') });
      d.close();
      done();
    } catch (e) { alert.textContent = errorText(e); }
  };
  const d = openDialog(t('privacy.erase_title', { name: user.name }), h('div', null,
    h('p', null, t(request ? 'privacy.erase_intro_request' : 'privacy.erase_intro_reason')), table,
    request ? null : h('div', { class: 'ew-field' }, h('label', { for: rid }, t('privacy.erase_admin_reason')), reason),
    alert), [
    button(t('common.cancel'), () => d.close()),
    button(t('privacy.erase_run', { name: user.name }), () => void run(), { variant: 'danger' }),
  ], { wide: true });
}

/** Administration: the requests to delete data; confirm, or reject with a reason. */
export async function privacyErasure(panel: HTMLElement): Promise<void> {
  const status = h('p', { role: 'status', class: 'ew-help' });
  const body = h('div');
  const load = async () => {
    const r = await api.get<{ requests: EraseRequest[] }>('admin/privacy/erase-requests');
    if (!r.requests.length) { mount(body, h('p', null, t('privacy.erasure_none'))); return; }
    mount(body, ...r.requests.map((e) => {
      const name = e.display_name || e.handle || String(e.id);
      const sec = h('section', { class: 'ew-section', 'aria-labelledby': `ew-er-${e.id}` },
        h('h2', { id: `ew-er-${e.id}` }, name, ' ', h('span', { class: 'ew-muted' }, e.handle ?? '')),
        h('dl', null, h('dt', null, t('privacy.erasure_status')), h('dd', null, t(`privacy.erase_status_${e.status}`)),
          h('dt', null, t('privacy.erasure_reason')), h('dd', null, e.reason)),
        e.decided_at ? h('p', { class: 'ew-help' }, t('privacy.erasure_decided', { who: e.decided_by || '?', date: fmtDate(e.decided_at, state.lang) })) : null,
        e.decision_note ? h('p', null, t('privacy.erase_note_label'), ' ', e.decision_note) : null);
      if (e.status === 'open') {
        const nid = `er-note-${e.id}`;
        const note = h('textarea', { id: nid, rows: '2', maxlength: '2000' }) as HTMLTextAreaElement;
        const decide = async (confirm: boolean) => {
          try {
            // literal paths: every route is found in the frontend (checkRouteCoverage)
            if (confirm) await api.post(`admin/privacy/erase-requests/${e.id}/confirm`, { note: note.value });
            else await api.post(`admin/privacy/erase-requests/${e.id}/reject`, { note: note.value });
            status.textContent = `${name}: ${t(confirm ? 'privacy.erase_status_confirmed' : 'privacy.erase_status_rejected')}`;
            await load();
          } catch (err) { status.textContent = errorText(err); }
        };
        sec.append(h('label', { for: nid }, t('privacy.erasure_reject_reason', { name })), note,
          h('div', { class: 'ew-actions' },
            h('button', { type: 'button', class: 'ew-btn ew-btn--primary', onclick: () => void decide(true) }, t('privacy.erasure_confirm', { name })),
            h('button', { type: 'button', class: 'ew-btn ew-btn--secondary', onclick: () => void decide(false) }, t('privacy.erasure_reject', { name }))));
      }
      if (e.status === 'confirmed') {
        sec.append(h('div', { class: 'ew-actions' }, button(t('privacy.erase_open', { name }), () => void eraseDialog({ id: e.user_id, name }, e.id, () => {
          status.textContent = t('privacy.erase_done', { name });
          void load();
        }).catch((err) => { status.textContent = errorText(err); }), { variant: 'danger' })));
      }
      return sec;
    }));
  };
  // what extensions still erase of erased persons
  const plugins = h('section', { class: 'ew-section', 'aria-labelledby': 'ew-er-plugins-h' });
  const loadPlugins = async () => {
    const r = await api.get<{ plugins: ErasePluginState[] }>('admin/privacy/erase-plugins');
    mount(plugins, h('h2', { id: 'ew-er-plugins-h' }, t('privacy.erase_plugins_title')),
      r.plugins.length ? h('ul', { class: 'ew-list' }, ...r.plugins.map((p) => h('li', null, h('code', null, p.plugin), ' ', `#${p.user}`, ' ',
        p.state === 'done' ? t('privacy.erase_plugin_done', { n: String(p.erased ?? 0), date: fmtDate(p.done_at ?? p.created_at, state.lang) })
          : t('privacy.erase_plugin_open', { n: String(p.attempts) }),
        p.last_error ? h('p', { class: 'ew-help' }, p.last_error) : null)))
        : h('p', null, t('privacy.erase_plugins_none')));
  };
  mount(panel, pageHeader(t('admin.erasure')), h('p', null, t('privacy.erasure_help')), status, body, plugins);
  await Promise.all([load(), loadPlugins()]);
}

/** Profile: what the wiki keeps about me. */
export async function privacySection(): Promise<HTMLElement> {
  // id "ew-privacy": the notification that a copy is ready links here
  const sec = h('section', { class: 'ew-section', id: 'ew-privacy', 'aria-labelledby': 'ew-pv-h' }, h('h2', { id: 'ew-pv-h' }, t('privacy.mine_title')));
  try {
    const r = await api.get<{ kinds: PrivacyKind[]; disabled_sites?: string[] }>('me/privacy');
    // kinds with entries first; the others folded, they say what would be kept
    // kinds of extensions (SDK plugins) keep their data themselves: no number, listed with the others that have entries
    const withEntries = r.kinds.filter((k) => k.sdk || (k.entries ?? 0) > 0);
    const without = r.kinds.filter((k) => !k.sdk && (k.entries ?? 0) === 0);
    const item = (k: PrivacyKind) => h('details', { class: 'ew-privacy-item' },
      h('summary', null, k.texts.name || k.key, ' ', h('span', { class: 'ew-muted' }, k.sdk ? t('privacy.kept_by_plugin', { plugin: k.plugin ?? '' }) : t('privacy.entries', { n: String(k.entries ?? 0) }))),
      // with the same account on several sites: how many on each
      k.by_site && Object.keys(k.by_site).length > 1 ? h('p', { class: 'ew-help' }, t('privacy.by_site', {
        list: Object.entries(k.by_site).sort(([a], [b]) => a.localeCompare(b)).map(([s, n]) => `${s}: ${n}`).join(', ') })) : null,
      kindDetails(k));
    sec.append(h('p', { class: 'ew-help' }, t('privacy.mine_help')),
      // sites switched off still hold the person's data: counted, and named
      ...(r.disabled_sites?.length ? [h('p', { class: 'ew-help' }, t('privacy.disabled_sites', { list: r.disabled_sites.join(', ') }))] : []),
      ...withEntries.map(item));
    if (without.length) sec.append(h('h3', null, t('privacy.without_entries')), ...without.map(item));
  } catch (e) {
    sec.append(h('p', { role: 'alert' }, errorText(e)));
  }
  sec.append(exportPart(), erasePart());
  return sec;
}

/** Administration: the record of processing activities. */
export async function privacyAdmin(panel: HTMLElement): Promise<void> {
  const r = await api.get<{ kinds: PrivacyKind[] }>(`admin/privacy?lang=${encodeURIComponent(state.lang)}`);
  const csv = h('a', { href: `/api/v1/admin/privacy?format=csv&lang=${encodeURIComponent(state.lang)}`, download: 'personal-data.csv' }, t('privacy.register_csv'));
  mount(panel, pageHeader(t('admin.privacy')), h('p', null, t('privacy.register_help')), h('p', null, csv),
    ...r.kinds.map((k) => h('section', { class: 'ew-section', 'aria-labelledby': `ew-pk-${k.key}` },
      h('h2', { id: `ew-pk-${k.key}` }, k.texts.name || k.key, ' ', h('code', null, k.key)),
      k.plugin && !k.enabled ? h('p', { class: 'ew-help' }, t('privacy.plugin_off', { plugin: k.plugin })) : null,
      kindDetails(k),
      h('p', { class: 'ew-help' }, t('privacy.columns'), ' ', h('code', null, (k.columns ?? []).join(', '))))));
}
