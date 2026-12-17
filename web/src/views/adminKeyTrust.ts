// Administration → Security → Keys and certificates, part "Trust lists"
// (K2d): per purpose the certificate authorities the wiki trusts besides
// those of the system. Adding or removing one is a request under the
// policy of the list (requestAction: confirmed at once with a signature);
// the server checks the certificate and every permission.
import { api } from '../core/api';
import { fmtDate, h } from '../core/dom';
import { t } from '../core/i18n';
import { hasPerm, state } from '../core/state';
import { toast } from '../core/announce';
import { button, confirmDialog, errorText, field, formDialog, textArea } from '../components/ui';
import { requestAction } from './adminKeyApprovals';

interface Anchor { id: number; fingerprint: string; subject: string; not_after: string }
interface TrustList { id: string; label: string; action: string; anchors: Anchor[] }

function addDialog(l: TrustList, reload: () => Promise<void>): void {
  const area = textArea({ rows: 8, name: 'pem' });
  formDialog(t('keys.trust.add_to', { list: t(l.label) }), h('div', null,
    field(t('keys.trust.pem'), area, { required: true, help: t('keys.trust.pem_help') })), t('keys.trust.add'), async () => {
    await requestAction(l.action, { add: area.value });
    await reload();
  }, { wide: true });
}

/** The part "Trust lists": per purpose its authorities, add and remove. */
export async function trustSection(reload: () => Promise<void>): Promise<HTMLElement> {
  const { lists } = await api.get<{ lists: TrustList[] }>('admin/keys/trust');
  const manage = hasPerm('core.keys.manage');
  const one = (l: TrustList) => {
    const hid = `ew-keys-trust-${l.id.replaceAll('.', '-')}`;
    return h('section', { 'aria-labelledby': hid, 'data-trust': l.id },
      h('h3', { id: hid }, t(l.label)),
      l.anchors.length ? h('div', { class: 'ew-table-wrap', role: 'region', 'aria-labelledby': hid, tabindex: '0' },
        h('table', { class: 'ew-table' },
          h('thead', null, h('tr', null, ...['subject', 'fingerprint', 'expires', ...(manage ? ['actions'] : [])].map((c) => h('th', { scope: 'col' }, t(`keys.trust.col.${c}`))))),
          h('tbody', null, ...l.anchors.map((a) => h('tr', null,
            h('th', { scope: 'row' }, a.subject),
            h('td', null, h('code', null, a.fingerprint.match(/.{1,8}/g)?.join(' ') ?? a.fingerprint)),
            h('td', null, fmtDate(a.not_after, state.lang)),
            manage ? h('td', { class: 'ew-actions' }, button(t('keys.trust.remove'), async () => {
              if (!(await confirmDialog(t('keys.trust.remove_confirm', { subject: a.subject }), t('keys.trust.remove')))) return;
              try {
                await requestAction(l.action, { remove: a.fingerprint });
              } catch (e) { toast(errorText(e), 'error'); }
              await reload();
            }, { variant: 'secondary', ariaLabel: t('keys.trust.remove_label', { subject: a.subject }) })) : null))))) : h('p', null, t('keys.trust.empty')),
      manage ? h('div', { class: 'ew-actions' }, button(t('keys.trust.add'), () => addDialog(l, reload), { variant: 'secondary', ariaLabel: t('keys.trust.add_to', { list: t(l.label) }) })) : null);
  };
  return h('section', { 'aria-labelledby': 'ew-keys-trust-h' },
    h('h2', { id: 'ew-keys-trust-h' }, t('keys.trust.title')),
    h('p', { class: 'ew-help' }, t('keys.trust.help')),
    ...lists.map(one));
}
