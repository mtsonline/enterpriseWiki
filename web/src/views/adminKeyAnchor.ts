// Administration → Security → Keys and certificates, parts "Time stamps"
// and "OpenTimestamps": the time-stamping authority after RFC 3161 that
// stamps every checkpoint of the key log, and the OpenTimestamps calendars
// with the Bitcoin node that checks their proofs, and the storage with
// object lock that keeps a locked copy (anchors outside the wiki, concept
// 4.7). Only the digest of a checkpoint is sent; the anchors are
// checked with the key log.
import { api } from '../core/api';
import { fmtDate, h } from '../core/dom';
import { t } from '../core/i18n';
import { hasPerm, state } from '../core/state';
import { toast } from '../core/announce';
import { button, errorText, field, select, textArea, textInput } from '../components/ui';

interface OTSStatus {
  calendars: string[]; explorers: string[]; bitcoin_rpc: string; bitcoin_rpc_user: string; bitcoin_rpc_password_set: boolean; bitcoin_chain: string;
  confirmed: number; waiting: number; open: number; last_block?: string; last_try?: string; last_error?: string;
}
interface S3Status {
  endpoint: string; region: string; bucket: string; prefix: string; access_key_id: string; secret_set: boolean; retain_days: number;
  stored: number; open: number; last?: string; last_try?: string; last_error?: string;
}
interface AnchorStatus { tsa_url: string; anchored: number; pending: number; last_anchor?: string; last_try?: string; last_error?: string; ots: OTSStatus; s3: S3Status }

/** The password field shows this when a password is set (the server keeps it). */
const secretMask = '********';
/** The public calendars of OpenTimestamps, offered as a suggestion. */
const publicCalendars = ['https://alice.btc.calendar.opentimestamps.org', 'https://bob.btc.calendar.opentimestamps.org', 'https://finney.calendar.eternitywall.com'];
/** Public block explorers with the Esplora interface, offered as a suggestion. */
const publicExplorers = ['https://blockstream.info/api', 'https://mempool.space/api'];
const lines = (v: string): string[] => v.split('\n').map((c) => c.trim()).filter(Boolean);

/** The part "Time stamps" of the key log. */
export async function anchorSection(reload: () => Promise<void>): Promise<HTMLElement> {
  const st = await api.get<AnchorStatus>('admin/keys/log/anchor');
  const manage = hasPerm('core.keys.manage');
  const status = h('p', { role: 'status' }, st.tsa_url
    ? t('keys.anchor.status', { anchored: st.anchored, pending: st.pending }) + (st.last_anchor ? ` ${t('keys.anchor.last', { date: fmtDate(st.last_anchor, state.lang) })}` : '')
    : t('keys.anchor.off'));
  const problem = st.tsa_url && st.last_error ? h('p', { class: 'ew-notice ew-notice--warning', role: 'note' }, t('keys.anchor.error', { error: st.last_error })) : null;
  const url = textInput({ type: 'url', name: 'tsa_url', value: st.tsa_url, placeholder: 'https://tsa.example.com/' });
  const form = manage ? h('form', { class: 'ew-form', novalidate: true },
    field(t('keys.anchor.url'), url, { help: t('keys.anchor.url_help') }),
    h('div', { class: 'ew-actions' },
      button(t('keys.anchor.save'), async () => {
        try {
          await api.put('admin/keys/log/anchor', { tsa_url: url.value.trim() });
          toast(t('keys.anchor.saved'));
          await reload();
        } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'primary', type: 'submit' }),
      st.tsa_url ? button(t('keys.anchor.run'), async () => {
        try {
          const r = await api.post<AnchorStatus>('admin/keys/log/anchor/run', {});
          toast(r.last_error ? t('keys.anchor.error', { error: r.last_error }) : t('keys.anchor.done', { anchored: r.anchored }), r.last_error ? 'error' : undefined);
          await reload();
        } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'secondary' }) : null)) : null;
  form?.addEventListener('submit', (ev) => ev.preventDefault());
  return h('div', null,
    h('section', { 'aria-labelledby': 'ew-keys-anchor-h' },
      h('h3', { id: 'ew-keys-anchor-h' }, t('keys.anchor.title')),
      h('p', { class: 'ew-help' }, t('keys.anchor.help')),
      status, problem, form),
    otsSection(st.ots, manage, reload),
    s3Section(st.s3, manage, reload));
}

/** The part "Storage with object lock": bucket, access, retention, state. */
function s3Section(o: S3Status, manage: boolean, reload: () => Promise<void>): HTMLElement {
  const on = o.endpoint !== '';
  const status = h('p', { role: 'status' }, on ? t('keys.s3.status', { stored: o.stored, open: o.open }) : t('keys.s3.off'));
  const problem = on && o.last_error ? h('p', { class: 'ew-notice ew-notice--warning', role: 'note' }, t('keys.anchor.error', { error: o.last_error })) : null;
  const endpoint = textInput({ type: 'url', name: 'endpoint', value: o.endpoint, placeholder: 'https://s3.example.com' });
  const region = textInput({ name: 'region', value: o.region, placeholder: 'us-east-1' });
  const bucket = textInput({ name: 'bucket', value: o.bucket });
  const prefix = textInput({ name: 'prefix', value: o.prefix, placeholder: 'key-log/' });
  const access = textInput({ name: 'access_key_id', value: o.access_key_id, autocomplete: 'off' });
  const secret = textInput({ type: 'password', name: 'secret_access_key', value: o.secret_set ? secretMask : '', autocomplete: 'new-password' });
  const days = textInput({ type: 'number', name: 'retain_days', value: String(o.retain_days) });
  days.min = '1';
  days.max = '36500';
  const form = manage ? h('form', { class: 'ew-form', novalidate: true },
    field(t('keys.s3.endpoint'), endpoint, { help: t('keys.s3.endpoint_help') }),
    field(t('keys.s3.region'), region),
    field(t('keys.s3.bucket'), bucket),
    field(t('keys.s3.prefix'), prefix),
    field(t('keys.s3.access'), access),
    field(t('keys.s3.secret'), secret, { help: t('keys.ots.password_help') }),
    field(t('keys.s3.days'), days, { help: t('keys.s3.days_help') }),
    h('div', { class: 'ew-actions' },
      button(t('keys.anchor.save'), async () => {
        try {
          await api.put('admin/keys/log/anchor/s3', {
            endpoint: endpoint.value.trim(), region: region.value.trim(), bucket: bucket.value.trim(), prefix: prefix.value.trim(),
            access_key_id: access.value.trim(), secret_access_key: secret.value, retain_days: Number(days.value) || 0,
          });
          toast(t('keys.s3.saved'));
          await reload();
        } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'primary', type: 'submit' }),
      on ? button(t('keys.ots.run'), async () => {
        try {
          const r = await api.post<AnchorStatus>('admin/keys/log/anchor/run', {});
          toast(r.s3.last_error ? t('keys.anchor.error', { error: r.s3.last_error }) : t('keys.s3.done', { stored: r.s3.stored }), r.s3.last_error ? 'error' : undefined);
          await reload();
        } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'secondary' }) : null)) : null;
  form?.addEventListener('submit', (ev) => ev.preventDefault());
  return h('section', { 'aria-labelledby': 'ew-keys-s3-h' },
    h('h3', { id: 'ew-keys-s3-h' }, t('keys.s3.title')),
    h('p', { class: 'ew-help' }, t('keys.s3.help')),
    status, problem, form);
}

/** The part "OpenTimestamps": calendars, what checks the proofs (explorers
 *  as the usual way, an own Bitcoin node as the other), state of the proofs. */
function otsSection(o: OTSStatus, manage: boolean, reload: () => Promise<void>): HTMLElement {
  const on = o.calendars.length > 0;
  const status = h('p', { role: 'status' }, on
    ? t('keys.ots.status', { confirmed: o.confirmed, waiting: o.waiting, open: o.open }) + (o.last_block ? ` ${t('keys.ots.last', { date: fmtDate(o.last_block, state.lang) })}` : '')
    : t('keys.ots.off'));
  const problem = on && o.last_error ? h('p', { class: 'ew-notice ew-notice--warning', role: 'note' }, t('keys.anchor.error', { error: o.last_error })) : null;
  const calendars = textArea({ name: 'calendars', value: o.calendars.join('\n'), rows: 3 });
  calendars.placeholder = publicCalendars.join('\n');
  const explorers = textArea({ name: 'explorers', value: o.explorers.join('\n'), rows: 2 });
  explorers.placeholder = publicExplorers.join('\n');
  const rpc = textInput({ type: 'url', name: 'bitcoin_rpc', value: o.bitcoin_rpc, placeholder: 'http://127.0.0.1:8332' });
  const user = textInput({ name: 'bitcoin_rpc_user', value: o.bitcoin_rpc_user, autocomplete: 'off' });
  const password = textInput({ type: 'password', name: 'bitcoin_rpc_password', value: o.bitcoin_rpc_password_set ? secretMask : '', autocomplete: 'new-password' });
  const chain = select(['main', 'test', 'testnet4', 'signet', 'regtest'].map((c) => ({ value: c, label: t(`keys.ots.chain.${c}`) })), o.bitcoin_chain, 'bitcoin_chain');
  const form = manage ? h('form', { class: 'ew-form', novalidate: true },
    field(t('keys.ots.calendars'), calendars, { help: t('keys.ots.calendars_help') }),
    h('div', { class: 'ew-actions' },
      button(t('keys.ots.suggest'), () => {
        calendars.value = publicCalendars.join('\n');
        explorers.value = publicExplorers.join('\n');
      }, { variant: 'secondary' })),
    h('h4', null, t('keys.ots.check_title')),
    field(t('keys.ots.explorers'), explorers, { help: t('keys.ots.explorers_help') }),
    field(t('keys.ots.rpc'), rpc, { help: t('keys.ots.rpc_help') }),
    field(t('keys.ots.user'), user),
    field(t('keys.ots.password'), password, { help: t('keys.ots.password_help') }),
    field(t('keys.ots.chain'), chain),
    h('div', { class: 'ew-actions' },
      button(t('keys.anchor.save'), async () => {
        try {
          await api.put('admin/keys/log/anchor/ots', {
            calendars: lines(calendars.value), explorers: lines(explorers.value),
            bitcoin_rpc: rpc.value.trim(), bitcoin_rpc_user: user.value.trim(), bitcoin_rpc_password: password.value, bitcoin_chain: chain.value,
          });
          toast(t('keys.ots.saved'));
          await reload();
        } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'primary', type: 'submit' }),
      on ? button(t('keys.ots.run'), async () => {
        try {
          const r = await api.post<AnchorStatus>('admin/keys/log/anchor/run', {});
          toast(r.ots.last_error ? t('keys.anchor.error', { error: r.ots.last_error }) : t('keys.ots.done', { confirmed: r.ots.confirmed, waiting: r.ots.waiting }), r.ots.last_error ? 'error' : undefined);
          await reload();
        } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'secondary' }) : null)) : null;
  form?.addEventListener('submit', (ev) => ev.preventDefault());
  return h('section', { 'aria-labelledby': 'ew-keys-ots-h' },
    h('h3', { id: 'ew-keys-ots-h' }, t('keys.ots.title')),
    h('p', { class: 'ew-help' }, t('keys.ots.help')),
    status, problem, form);
}
