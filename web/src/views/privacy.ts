// The register of personal data (internal/privacy): in the profile, what
// the wiki keeps about the signed-in person, kind by kind, with the number
// of their entries; in the administration, the record of processing
// activities with its CSV. In the profile also the copies of one's own
// data (Art. 15/20 GDPR): ask for one, see it being built, download it.
import { api, humanSize } from '../core/api';
import { fmtDate, h, mount } from '../core/dom';
import { t } from '../core/i18n';
import { state } from '../core/state';
import { errorText, pageHeader } from '../components/ui';

interface PrivacyTexts { name: string; what: string; purpose: string; basis: string; retention: string; recipients: string }
interface PrivacyExport { id: number; status: 'pending' | 'running' | 'done' | 'failed'; requested_at: string; expires_at?: string; size?: number; error?: string }
interface PrivacyKind { key: string; plugin?: string; texts: PrivacyTexts; columns?: string[]; entries?: number; enabled: boolean }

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
  const part = h('div', null, h('h3', { id: 'pv-export-h' }, t('privacy.export_heading')), h('p', { class: 'ew-help' }, t('privacy.export_help')), ask, status, list);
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

/** Profile: what the wiki keeps about me. */
export async function privacySection(): Promise<HTMLElement> {
  // id "privacy": the notification that a copy is ready links here
  const sec = h('section', { class: 'ew-section', id: 'privacy', 'aria-labelledby': 'pv-h' }, h('h2', { id: 'pv-h' }, t('privacy.mine_title')));
  try {
    const r = await api.get<{ kinds: PrivacyKind[] }>('me/privacy');
    // kinds with entries first; the others folded, they say what would be kept
    const withEntries = r.kinds.filter((k) => (k.entries ?? 0) > 0);
    const without = r.kinds.filter((k) => (k.entries ?? 0) === 0);
    const item = (k: PrivacyKind) => h('details', { class: 'ew-privacy-item' },
      h('summary', null, k.texts.name || k.key, ' ', h('span', { class: 'ew-muted' }, t('privacy.entries', { n: String(k.entries ?? 0) }))),
      kindDetails(k));
    sec.append(h('p', { class: 'ew-help' }, t('privacy.mine_help')), ...withEntries.map(item));
    if (without.length) sec.append(h('h3', null, t('privacy.without_entries')), ...without.map(item));
  } catch (e) {
    sec.append(h('p', { role: 'alert' }, errorText(e)));
  }
  sec.append(exportPart());
  return sec;
}

/** Administration: the record of processing activities. */
export async function privacyAdmin(panel: HTMLElement): Promise<void> {
  const r = await api.get<{ kinds: PrivacyKind[] }>(`admin/privacy?lang=${encodeURIComponent(state.lang)}`);
  const csv = h('a', { href: `/api/v1/admin/privacy?format=csv&lang=${encodeURIComponent(state.lang)}`, download: 'personal-data.csv' }, t('privacy.register_csv'));
  mount(panel, pageHeader(t('admin.privacy')), h('p', null, t('privacy.register_help')), h('p', null, csv),
    ...r.kinds.map((k) => h('section', { class: 'ew-section', 'aria-labelledby': `pk-${k.key}` },
      h('h2', { id: `pk-${k.key}` }, k.texts.name || k.key, ' ', h('code', null, k.key)),
      k.plugin && !k.enabled ? h('p', { class: 'ew-help' }, t('privacy.plugin_off', { plugin: k.plugin })) : null,
      kindDetails(k),
      h('p', { class: 'ew-help' }, t('privacy.columns'), ' ', h('code', null, (k.columns ?? []).join(', '))))));
}
