// Administration → Security → Keys and certificates, part "Emergency code"
// (K3c). The code is made and split here, in the browser
// (core/shamir.ts): the wiki only gets its SHA-256 hash, inside a request
// under its own policy. The shares are shown once, to be printed and given
// to different people. Entering enough shares carries out a confirmed
// request without its missing approvals; the code is then spent.
import { api } from '../core/api';
import { fmtDate, h } from '../core/dom';
import { t } from '../core/i18n';
import { hasPerm, state } from '../core/state';
import { toast } from '../core/announce';
import { shareText, split } from '../core/shamir';
import { button, errorText, field, formDialog, openDialog, textArea, textInput } from '../components/ui';
import { announceRequest, castVote, type KeyRequest } from './adminKeyApprovals';

interface EmergencyState { active: { shares: number; threshold: number; created_at: string } | null; max_shares: number }

function hex(bytes: Uint8Array): string {
  return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
}

/** Shows the shares once, each on its own sheet when printed. kind names
 * the texts (keys.emergency.* or keys.backup.*). */
export function showShares(texts: string[], threshold: number, kind: 'emergency' | 'backup' = 'emergency'): void {
  const sheets = texts.map((text, i) => h('section', { class: 'ew-share-sheet' },
    h('h3', null, t(`keys.${kind}.share_of`, { n: i + 1, total: texts.length })),
    h('p', null, t(`keys.${kind}.share_note`, { k: threshold })),
    h('p', { class: 'ew-share-code' }, text)));
  const d = openDialog(t(`keys.${kind}.shares_title`), h('div', null,
    h('p', { class: 'ew-notice ew-share-intro', role: 'note' }, t(`keys.${kind}.shares_help`, { k: threshold, n: texts.length })), ...sheets), [
    button(t('keys.emergency.print'), () => {
      document.body.classList.add('ew-print-shares');
      window.addEventListener('afterprint', () => document.body.classList.remove('ew-print-shares'), { once: true });
      window.print();
    }, { variant: 'secondary' }),
    button(t('keys.emergency.shares_done'), () => d.close(), { variant: 'primary' }),
  ], { wide: true, onClose: () => document.body.classList.remove('ew-print-shares') });
}

/** Makes a new emergency code: split here, only the hash goes out. */
function makeDialog(st: EmergencyState, reload: () => Promise<void>): void {
  const n = textInput({ type: 'number', value: '5', name: 'shares' });
  n.min = '2';
  n.max = String(st.max_shares);
  const k = textInput({ type: 'number', value: '3', name: 'threshold' });
  k.min = '2';
  formDialog(t('keys.emergency.make'), h('div', null,
    h('p', { class: 'ew-help' }, t('keys.emergency.make_help')),
    field(t('keys.emergency.shares'), n, { help: t('keys.emergency.shares_field_help', { max: st.max_shares }) }),
    field(t('keys.emergency.threshold'), k, { help: t('keys.emergency.threshold_help') })), t('keys.emergency.make'), async () => {
    const shares = Number(n.value);
    const threshold = Number(k.value);
    const code = new Uint8Array(32);
    crypto.getRandomValues(code);
    const parts = split(code, shares, threshold);
    const hash = hex(new Uint8Array(await crypto.subtle.digest('SHA-256', code)));
    code.fill(0);
    const r = await api.post<KeyRequest>('admin/keys/requests', { action: 'core.keys.emergency', params: { hash, shares, threshold } });
    const after = await castVote(r, 'confirm');
    if (!after) return;
    announceRequest(after);
    showShares(await Promise.all(parts.map(shareText)), threshold);
    await reload();
  });
}

/** Asks for the shares and carries out the request r with them. */
export function useEmergencyDialog(r: KeyRequest, reload: () => Promise<void>): void {
  const area = textArea({ rows: 6, name: 'shares' });
  formDialog(t('keys.emergency.use'), h('div', null,
    h('p', { class: 'ew-help' }, t('keys.emergency.use_help')),
    field(t('keys.emergency.use_shares'), area, { required: true, help: t('keys.emergency.use_shares_help') })), t('keys.emergency.use'), async () => {
    const shares = area.value.split('\n').map((x) => x.trim()).filter(Boolean);
    const after = await api.post<KeyRequest>(`admin/keys/requests/${r.id}/emergency`, { shares });
    announceRequest(after);
    await reload();
  });
}

/** The part "Emergency code": state and the button to make a new one. */
export async function emergencySection(reload: () => Promise<void>): Promise<HTMLElement> {
  const st = await api.get<EmergencyState>('admin/keys/emergency');
  const a = st.active;
  return h('section', { 'aria-labelledby': 'ew-keys-emergency-h' },
    h('h2', { id: 'ew-keys-emergency-h' }, t('keys.emergency.title')),
    h('p', { class: 'ew-help' }, t('keys.emergency.help')),
    h('p', { role: 'status' }, a ? t('keys.emergency.active', { k: a.threshold, n: a.shares, date: fmtDate(a.created_at, state.lang) }) : t('keys.emergency.none')),
    hasPerm('core.keys.manage') ? h('div', { class: 'ew-actions' }, button(a ? t('keys.emergency.replace') : t('keys.emergency.make'), () => {
      try { makeDialog(st, reload); } catch (e) { toast(errorText(e), 'error'); }
    }, { variant: 'secondary' })) : null);
}
