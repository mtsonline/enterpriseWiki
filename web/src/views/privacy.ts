// The register of personal data (internal/privacy): in the profile, what
// the wiki keeps about the signed-in person, kind by kind, with the number
// of their entries; in the administration, the record of processing
// activities with its CSV.
import { api } from '../core/api';
import { h, mount } from '../core/dom';
import { t } from '../core/i18n';
import { state } from '../core/state';
import { errorText, pageHeader } from '../components/ui';

interface PrivacyTexts { name: string; what: string; purpose: string; basis: string; retention: string; recipients: string }
interface PrivacyKind { key: string; plugin?: string; texts: PrivacyTexts; columns?: string[]; entries?: number; enabled: boolean }

/** One kind as a description list: what, why, legal basis, how long, who receives it. */
function kindDetails(k: PrivacyKind): HTMLElement {
  const row = (label: string, value: string) => [h('dt', null, label), h('dd', null, value)];
  return h('dl', { class: 'ew-privacy-kind' },
    ...row(t('privacy.what'), k.texts.what), ...row(t('privacy.purpose'), k.texts.purpose), ...row(t('privacy.basis'), k.texts.basis),
    ...row(t('privacy.retention'), k.texts.retention), ...row(t('privacy.recipients'), k.texts.recipients));
}

/** Profile: what the wiki keeps about me. */
export async function privacySection(): Promise<HTMLElement> {
  const sec = h('section', { class: 'ew-section', 'aria-labelledby': 'pv-h' }, h('h2', { id: 'pv-h' }, t('privacy.mine_title')));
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
