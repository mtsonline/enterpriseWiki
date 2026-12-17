// Administration → Security → Keys and certificates, part "Key backup"
// (K4b): the backup of the key file of the vault. Asking for one is a
// request under its own policy; once approved, the person who asked makes
// it here, once: a file wrapped with a recovery password (downloaded) or
// shares to print (shown once). The test run opens a backup only on the
// server's memory and checks that it holds the keys in use.
import { api } from '../core/api';
import { fmtDate, h } from '../core/dom';
import { t } from '../core/i18n';
import { hasPerm, state } from '../core/state';
import { toast } from '../core/announce';
import { button, errorText, field, formDialog, select, textArea, textInput } from '../components/ui';
import { requestAction } from './adminKeyApprovals';
import { showShares } from './adminKeyEmergency';

interface ReadyBackup { request_id: number; form: 'password' | 'shares'; shares?: number; threshold?: number; until: string }
interface BackupState {
  mode: string; key: boolean; fingerprint: string; current: boolean; here: boolean; password_min: number; max_shares: number;
  last: { form: string; fingerprint: string; created_at: string; tested_at?: string } | null;
  ready: ReadyBackup[];
}
interface MadeBackup { backup: { fingerprint: string; threshold?: number }; file?: string; shares?: string[] }

/** Downloads a text as a file. */
function download(name: string, text: string): void {
  const url = URL.createObjectURL(new Blob([text], { type: 'application/json' }));
  const a = h('a', { href: url, download: name, hidden: true });
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

/** Asks for a backup (a request, confirmed at once with a signature). */
function askDialog(st: BackupState, reload: () => Promise<void>): void {
  const form = select([{ value: 'password', label: t('keys.backup.form_password') }, { value: 'shares', label: t('keys.backup.form_shares') }], 'password', 'form');
  const n = textInput({ type: 'number', value: '5', name: 'shares' });
  n.min = '2';
  n.max = String(st.max_shares);
  const k = textInput({ type: 'number', value: '3', name: 'threshold' });
  k.min = '2';
  const split = h('div', null, field(t('keys.emergency.shares'), n, { help: t('keys.backup.shares_help', { max: st.max_shares }) }),
    field(t('keys.emergency.threshold'), k, { help: t('keys.emergency.threshold_help') }));
  const sync = () => { split.hidden = form.value !== 'shares'; };
  form.addEventListener('change', sync);
  sync();
  formDialog(t('keys.backup.ask'), h('div', null, h('p', { class: 'ew-help' }, t('keys.backup.ask_help')),
    field(t('keys.backup.form'), form), split), t('keys.backup.ask'), async () => {
    const params = form.value === 'shares' ? { form: 'shares', shares: Number(n.value), threshold: Number(k.value) } : { form: 'password' };
    await requestAction('core.keys.backup', params);
    await reload();
  });
}

/** Makes the backup of an approved request: once, shown or downloaded once. */
function makeDialog(st: BackupState, r: ReadyBackup, reload: () => Promise<void>): void {
  const pw = textInput({ type: 'password', name: 'password', autocomplete: 'new-password' });
  const again = textInput({ type: 'password', name: 'password_again', autocomplete: 'new-password' });
  const fields = r.form === 'password'
    ? h('div', null, h('p', { class: 'ew-help' }, t('keys.backup.password_help', { min: st.password_min })),
      field(t('keys.backup.password'), pw, { required: true }), field(t('keys.backup.password_again'), again, { required: true }))
    : h('p', { class: 'ew-help' }, t('keys.backup.make_shares_help', { k: r.threshold ?? 0, n: r.shares ?? 0 }));
  formDialog(t('keys.backup.make'), fields, t('keys.backup.make'), async () => {
    if (r.form === 'password') {
      if ([...pw.value].length < st.password_min) throw new Error(t('keys.backup.password_short', { min: st.password_min }));
      if (pw.value !== again.value) throw new Error(t('keys.backup.password_differs'));
    }
    const made = await api.post<MadeBackup>(`admin/keys/requests/${r.request_id}/backup`, r.form === 'password' ? { password: pw.value } : {});
    pw.value = '';
    again.value = '';
    if (made.file) {
      download(`ewiki-key-backup-${made.backup.fingerprint.slice(0, 8)}.json`, made.file);
      toast(t('keys.backup.made_file'));
    } else if (made.shares) {
      showShares(made.shares, made.backup.threshold ?? 2, 'backup');
    }
    await reload();
  });
}

/** The test run: a file with its password, or shares. */
function testDialog(reload: () => Promise<void>): void {
  const file = h('input', { type: 'file', accept: '.json,application/json', class: 'ew-input', name: 'file' }) as HTMLInputElement;
  const pw = textInput({ type: 'password', name: 'password', autocomplete: 'off' });
  const shares = textArea({ rows: 5, name: 'shares' });
  formDialog(t('keys.backup.test'), h('div', null, h('p', { class: 'ew-help' }, t('keys.backup.test_help')),
    field(t('keys.backup.test_file'), file), field(t('keys.backup.password'), pw),
    field(t('keys.backup.test_shares'), shares, { help: t('keys.emergency.use_shares_help') })), t('keys.backup.test'), async () => {
    const f = file.files?.[0];
    const body = f ? { file: await f.text(), password: pw.value } : { shares: shares.value.split('\n').map((x) => x.trim()).filter(Boolean) };
    await api.post('admin/keys/backup/test', body);
    pw.value = '';
    toast(t('keys.backup.test_ok'));
    await reload();
  });
}

/** The part "Key backup": state, asking, making and the test run. */
export async function backupSection(reload: () => Promise<void>): Promise<HTMLElement | null> {
  const st = await api.get<BackupState>('admin/keys/backup');
  if (!st.key || !st.here) return null; // mode plain without a key file, or another site
  const last = st.last;
  const manage = hasPerm('core.keys.manage');
  const status = last
    ? t('keys.backup.last', { date: fmtDate(last.created_at, state.lang), form: t(`keys.backup.form_${last.form}`), fingerprint: last.fingerprint })
    : t('keys.backup.none');
  return h('section', { 'aria-labelledby': 'ew-keys-backup-h' },
    h('h2', { id: 'ew-keys-backup-h' }, t('keys.backup.title')),
    h('p', { class: 'ew-help' }, t('keys.backup.help')),
    h('p', { role: 'status' }, status, last?.tested_at ? ` ${t('keys.backup.tested', { date: fmtDate(last.tested_at, state.lang) })}` : ''),
    st.current ? null : h('p', { class: 'ew-notice ew-notice--warning', role: 'note' }, last ? t('keys.backup.other_keys') : t('keys.advice.vault_backup')),
    ...st.ready.map((r) => h('p', null, t('keys.backup.ready', { until: fmtDate(r.until, state.lang) }), ' ',
      button(t('keys.backup.make'), () => { try { makeDialog(st, r, reload); } catch (e) { toast(errorText(e), 'error'); } }, { variant: 'primary' }))),
    manage ? h('div', { class: 'ew-actions' },
      button(t('keys.backup.ask'), () => askDialog(st, reload), { variant: 'secondary' }),
      button(t('keys.backup.test'), () => testDialog(reload), { variant: 'secondary' })) : null);
}
