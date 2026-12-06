// Administration → Security → Keys and certificates, part "Time stamps":
// the time-stamping authority after RFC 3161 that stamps every checkpoint
// of the key log (anchor outside the wiki, concept 4.7). Only the digest of
// a checkpoint is sent; the stamps are checked with the key log.
import { api } from '../core/api';
import { fmtDate, h } from '../core/dom';
import { t } from '../core/i18n';
import { hasPerm, state } from '../core/state';
import { toast } from '../core/announce';
import { button, errorText, field, textInput } from '../components/ui';

interface AnchorStatus { tsa_url: string; anchored: number; pending: number; last_anchor?: string; last_try?: string; last_error?: string }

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
  return h('section', { 'aria-labelledby': 'keys-anchor-h' },
    h('h3', { id: 'keys-anchor-h' }, t('keys.anchor.title')),
    h('p', { class: 'ew-help' }, t('keys.anchor.help')),
    status, problem, form);
}
