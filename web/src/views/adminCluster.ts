// Administration → Cluster (instance administrators): the nodes of the
// cluster network, a token for a new node and revoking a node
// (plan-cluster-relay-technik.md). A node joins on its own command line
// (ewiki cluster join TOKEN): its key never leaves it.
import { api } from '../core/api';
import { fmtDate, h, mount } from '../core/dom';
import { t } from '../core/i18n';
import { toast } from '../core/announce';
import { navigate } from '../core/router';
import { state } from '../core/state';
import { button, checkbox, confirmDialog, errorText, field, openDialog, pageHeader, select } from '../components/ui';

interface ClusterNode { id: number; addr: string; seen_at: string | null; alive: boolean; cert_until: string; created_at: string; revoked_at: string | null }
interface ClusterSecurity { key_exchange: string[]; signature: string; key_exchanges: string[]; signatures: string[] }
interface ClusterState { mode: string; network: boolean; nodes: ClusterNode[]; security: ClusterSecurity; authority: { signature: string; since: string | null } }

const reload = () => navigate(location.pathname + location.search, { replace: true });

function nodeState(n: ClusterNode): string {
  if (n.revoked_at) return t('cluster.revoked');
  return n.alive ? t('cluster.alive') : t('cluster.gone');
}

export async function clusterAdmin(panel: HTMLElement): Promise<void> {
  const st = await api.get<ClusterState>('instance/cluster');
  const rows = st.nodes.map((n) => h('tr', null,
    h('th', { scope: 'row' }, `#${n.id}`),
    h('td', null, n.addr),
    h('td', null, nodeState(n)),
    h('td', null, n.seen_at ? fmtDate(n.seen_at, state.lang) : '–'),
    h('td', null, n.revoked_at ? '–' : fmtDate(n.cert_until, state.lang)),
    h('td', null, n.revoked_at ? null : button(t('cluster.revoke'), async () => {
      if (!(await confirmDialog(t('cluster.revoke_confirm', { node: `#${n.id} (${n.addr})` }), t('cluster.revoke'), true))) return;
      try { await api.del(`instance/cluster/nodes/${n.id}`); toast(t('cluster.revoked_done')); reload(); } catch (e) { toast(errorText(e), 'error'); }
    }, { variant: 'link', ariaLabel: `${t('cluster.revoke')}: #${n.id} ${n.addr}` }))));
  const token = button(t('cluster.token'), async () => {
    try {
      const r = await api.post<{ token: string; expires_at: string }>('instance/cluster/tokens', {});
      // shown once: only its hash is stored
      const code = h('code', { class: 'ew-secret' }, `ewiki cluster join ${r.token}`);
      const dlg = openDialog(t('cluster.token_title'), h('div', null,
        h('p', null, t('cluster.token_help', { until: fmtDate(r.expires_at, state.lang) })), h('p', null, code)),
      [button(t('common.close'), () => dlg.close(), { variant: 'primary' })]);
    } catch (e) { toast(errorText(e), 'error'); }
  }, { variant: 'primary' });
  mount(panel, pageHeader(t('admin.cluster'), token),
    h('p', null, st.network ? t('cluster.help') : t('cluster.off')),
    st.nodes.length ? h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('cluster.nodes')),
      h('thead', null, h('tr', null, ...[t('cluster.node'), t('cluster.addr'), t('cluster.state'), t('cluster.seen'), t('cluster.cert_until'), t('common.actions')].map((x) => h('th', { scope: 'col' }, x)))),
      h('tbody', null, ...rows)) : h('p', null, t('cluster.none')),
    securityForm(st));
}

/** The methods of the network: key exchanges (in the order of the list)
 * and the signature method, which takes effect with a new authority. */
function securityForm(st: ClusterState): HTMLElement {
  const kex = st.security.key_exchanges.map((k) => ({ k, box: checkbox(k, st.security.key_exchange.includes(k)) }));
  const sig = select(st.security.signatures.map((s) => ({ value: s, label: s })), st.security.signature);
  const save = button(t('common.save'), async () => {
    const chosen = kex.filter((x) => x.box.input.checked).map((x) => x.k);
    if (!chosen.length) { toast(t('cluster.kex_none'), 'error'); return; }
    try { await api.put('instance/cluster/security', { key_exchange: chosen, signature: sig.value }); toast(t('cluster.security_saved')); reload(); } catch (e) { toast(errorText(e), 'error'); }
  }, { variant: 'primary' });
  const current = st.authority.signature;
  const renew = button(t('cluster.authority_renew'), async () => {
    if (!(await confirmDialog(t('cluster.authority_renew_confirm', { sig: st.security.signature }), t('cluster.authority_renew'), true))) return;
    try { await api.post('instance/cluster/authority', {}); toast(t('cluster.authority_renewed')); reload(); } catch (e) { toast(errorText(e), 'error'); }
  });
  return h('section', { 'aria-labelledby': 'ew-cluster-security' },
    h('h2', { id: 'ew-cluster-security' }, t('cluster.security')),
    h('p', null, t('cluster.security_help')),
    h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('cluster.kex')), ...kex.map((x) => x.box.el)),
    field(t('cluster.signature'), sig, { help: t('cluster.signature_help') }),
    h('div', { class: 'ew-form-actions' }, save),
    h('h3', null, t('cluster.authority')),
    h('p', null, current ? t('cluster.authority_current', { sig: current, since: st.authority.since ? fmtDate(st.authority.since, state.lang) : '–' }) : t('cluster.authority_none')),
    current && current !== st.security.signature ? h('p', { role: 'note', class: 'ew-help' }, t('cluster.authority_differs', { sig: st.security.signature })) : null,
    current ? h('div', { class: 'ew-form-actions' }, renew) : null);
}
