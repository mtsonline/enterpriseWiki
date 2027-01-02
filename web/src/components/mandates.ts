// Mandates: what a person allowed an SDK plugin to do later in their name
// (for example a scheduled send). The profile lists the own mandates, the
// plugin administration those of one plugin; both can revoke one. The
// server checks every right again when a mandate is used, so the list only
// shows what is still open.
import { api } from '../core/api';
import { fmtDate, h } from '../core/dom';
import { t } from '../core/i18n';
import { toast } from '../core/announce';
import { state } from '../core/state';
import { button, confirmDialog, errorText } from './ui';

export interface Mandate {
  id: string; plugin: string; user_id: number; person?: string; purpose: string;
  label: Record<string, string>; not_after: string; uses_left: number; created_at: string; last_used_at?: string;
}

/** The label in the reader's language, else English, else the purpose. */
function mandateLabel(m: Mandate): string {
  return m.label?.[state.lang] || m.label?.en || m.purpose;
}

/**
 * mandatesBlock renders the open mandates of list (the own ones, or with
 * admin those of one plugin, with the person) and revokes one after a
 * confirmation. revokePath gives the address for one mandate.
 */
export async function mandatesBlock(listPath: string, revokePath: (id: string) => string, admin: boolean, caption: string): Promise<HTMLElement> {
  const box = h('div');
  const render = async () => {
    let list: Mandate[];
    try { list = await api.get<Mandate[]>(listPath) ?? []; } catch (e) { box.replaceChildren(h('p', { role: 'alert' }, errorText(e))); return; }
    const revoke = async (m: Mandate) => {
      if (!(await confirmDialog(t('mandate.revoke_confirm', { label: mandateLabel(m) }), t('mandate.revoke'), true))) return;
      try { await api.del(revokePath(m.id)); try { await render(); } finally { toast(t('mandate.revoked')); } } catch (e) { toast(errorText(e), 'error'); }
    };
    const headers = [t('mandate.what'), ...(admin ? [t('mandate.person')] : [t('mandate.plugin')]), t('mandate.until'), t('mandate.uses_left'), t('mandate.last_used'), t('common.actions')];
    const rows = list.map((m) => h('tr', null,
      h('th', { scope: 'row' }, mandateLabel(m)),
      h('td', null, admin ? (m.person || String(m.user_id)) : h('code', null, m.plugin)),
      h('td', null, fmtDate(m.not_after, state.lang)),
      h('td', null, String(m.uses_left)),
      h('td', null, m.last_used_at ? fmtDate(m.last_used_at, state.lang) : t('mandate.never')),
      h('td', null, button(t('mandate.revoke'), () => void revoke(m), { variant: 'link', ariaLabel: `${t('mandate.revoke')}: ${mandateLabel(m)}` }))));
    box.replaceChildren(h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, caption),
      h('thead', null, h('tr', null, ...headers.map((x) => h('th', { scope: 'col' }, x)))),
      h('tbody', null, ...(rows.length ? rows : [h('tr', null, h('td', { colspan: String(headers.length) }, t('mandate.none')))]))));
  };
  await render();
  return box;
}
