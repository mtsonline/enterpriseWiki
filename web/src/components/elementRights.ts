// Own rights of one page (element): rules that replace those of its category
// as soon as there is one, and an own classification. Shown to those who may
// give rights on the page (managers of the category, administrators, people
// with the permission "give rights" on the page).
import { api } from '../core/api';
import { personName } from './person';
import { fmtDate, h, uid } from '../core/dom';
import { state } from '../core/state';
import { t } from '../core/i18n';
import { toast } from '../core/announce';
import type { Group, Role } from '../core/types';
import { button, confirmDialog, errorText, field, formDialog, openDialog, select, type DialogHandle } from './ui';
import { instanceRightsPanel } from './instanceRights';
import { loadCatalog, ruleEditor, summary } from './permissions';
import { transferRuleDialog, userPicker } from './subjects';

interface ElementRule {
  id: number; subject_type: 'user' | 'group' | 'role' | 'guest' | 'authenticated'; subject_id: number | null; permissions: number; actions: string[];
  granted_by: number | null; grantor_gone: boolean; effective: number; effective_actions: string[]; limited: boolean;
}
interface ElementACL {
  element_id: number;
  category_id: number;
  classification: number;
  effective_classification: number;
  hidden: boolean;
  rules: ElementRule[];
  users: Record<string, { handle: string; display_name: string }>;
  mine: string[];
}

const BITS: Record<string, number> = { view: 1, edit: 2, delete: 8, grant: 32 };

type RightsTab = 'rules' | 'extra';

/** elementRightsDialog shows and changes the rights of page id in two tabs:
 * its rules and its additional permissions (those of its instance, decision
 * of the project owner, 02.12.2026). done runs after a change (e.g. to show
 * the new state of the page); tab chooses the tab shown first. */
export async function elementRightsDialog(id: number, title: string, done?: () => void, tab: RightsTab = 'rules'): Promise<void> {
  const [rules, extra] = await Promise.all([elementRulesPanel(id, title, done, () => handle), instanceRightsPanel(id)]);
  const tabs: { id: RightsTab; label: string; panel: HTMLElement }[] = [
    { id: 'rules', label: t('erights.tab_rules'), panel: rules },
    { id: 'extra', label: t('erights.tab_extra'), panel: extra }];
  const buttons: HTMLButtonElement[] = [];
  const choose = (i: number, focus: boolean) => tabs.forEach((x, k) => {
    buttons[k].setAttribute('aria-selected', String(k === i));
    buttons[k].tabIndex = k === i ? 0 : -1;
    x.panel.hidden = k !== i;
    if (focus && k === i) buttons[k].focus();
  });
  for (const [i, x] of tabs.entries()) {
    const tid = uid('ertab');
    const pid = uid('erpanel');
    const b = h('button', { type: 'button', role: 'tab', id: tid, 'aria-controls': pid, class: 'ew-tab' }, x.label) as HTMLButtonElement;
    b.addEventListener('click', () => choose(i, false));
    b.addEventListener('keydown', (ev) => {
      const n = tabs.length;
      const next = ev.key === 'ArrowRight' ? (i + 1) % n : ev.key === 'ArrowLeft' ? (i - 1 + n) % n : ev.key === 'Home' ? 0 : ev.key === 'End' ? n - 1 : -1;
      if (next < 0) return;
      ev.preventDefault();
      choose(next, true);
    });
    x.panel.setAttribute('role', 'tabpanel');
    x.panel.id = pid;
    x.panel.setAttribute('aria-labelledby', tid);
    x.panel.tabIndex = 0;
    buttons.push(b);
  }
  choose(tabs.findIndex((x) => x.id === tab), false);
  const handle = openDialog(t('erights.title', { title }), h('div', { class: 'ew-element-rights' },
    h('div', { role: 'tablist', 'aria-label': t('erights.tabs'), class: 'ew-tablist' }, ...buttons),
    ...tabs.map((x) => x.panel)), [], { wide: true });
}

/** elementRulesPanel: the rules and the classification of page id; only for
 * those who may give rights on it (else it says why). dialog is the open
 * dialog, closed and opened again after a change. */
async function elementRulesPanel(id: number, title: string, done: (() => void) | undefined, dialog: () => DialogHandle): Promise<HTMLElement> {
  let acl: ElementACL;
  let groups: Group[] = [];
  let roles: Role[] = [];
  let requests: { id: number; user: string; user_id?: number; message: string; created_at: string }[] = [];
  try {
    [acl, groups, roles, requests] = await Promise.all([api.get<ElementACL>(`elements/${id}/acl`), api.get<Group[]>('groups').catch(() => []), api.get<Role[]>('roles').catch(() => []),
      api.get<typeof requests>(`elements/${id}/access-requests`).catch(() => [])]);
  } catch (e) {
    return h('p', { role: 'alert' }, errorText(e));
  }
  const catalog = await loadCatalog();
  const defs = catalog.permissions;
  const mine = acl.mine.reduce((a, k) => a | (BITS[k] ?? 0), 0);
  const subject = (r: ElementRule): string => {
    switch (r.subject_type) {
      case 'guest': return t('acl.guest');
      case 'authenticated': return t('acl.authenticated');
      case 'group': return `${t('acl.group')}: ${groups.find((g) => g.id === r.subject_id)?.name ?? r.subject_id}`;
      case 'role': return `${t('acl.role')}: ${roles.find((x) => x.id === r.subject_id)?.name ?? r.subject_id}`;
      default: {
        const u = acl.users[String(r.subject_id)];
        return `${t('acl.user')}: ${u ? (u.display_name ? `${u.display_name} (${u.handle})` : u.handle) : `#${r.subject_id}`}`;
      }
    }
  };
  const reopen = () => { dialog().close(); if (done) done(); void elementRightsDialog(id, title, done); };

  // classification
  const cls = select([0, 1, 2, 3].map((n) => ({ value: String(n), label: n === 0 ? t('erights.class_none') : t(`class.level.${n}`) })), String(acl.classification));
  const effective = h('p', { class: 'ew-help' }, t('erights.class_effective', { level: t(`class.level.${acl.effective_classification}`) }));
  const settingsForm = h('form', { class: 'ew-form', novalidate: true },
    h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('erights.settings')),
      field(t('erights.classification'), cls, { help: t('erights.classification_help') }),
      effective,
      button(t('common.save'), () => undefined, { variant: 'secondary', type: 'submit' })));
  settingsForm.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      await api.put(`elements/${id}/acl`, { classification: Number(cls.value) });
      toast(t('common.saved'));
      reopen();
    } catch (e) {
      toast(errorText(e), 'error');
    }
  });

  // rules
  const grantor = (r: ElementRule): string => r.grantor_gone ? t('acl.grantor_gone') : r.granted_by == null ? t('acl.grantor_system')
    : (() => { const u = acl.users[String(r.granted_by)]; return u ? (u.display_name || u.handle) : `#${r.granted_by}`; })();
  const rows = acl.rules.length ? acl.rules.map((r) => h('tr', null,
    h('th', { scope: 'row' }, subject(r)),
    h('td', null, summary(r.permissions, r.actions ?? [], defs),
      r.limited ? h('p', { class: 'ew-help ew-rule-limited' }, r.effective ? t('acl.limited', { perms: summary(r.effective, r.effective_actions ?? [], defs), grantor: grantor(r) })
        : t('acl.limited_none', { grantor: grantor(r) })) : null),
    h('td', null, grantor(r)),
    h('td', { class: 'ew-actions' },
      button(t('common.edit'), () => void editRule(r), { variant: 'link', ariaLabel: t('acl.edit_rule', { subject: subject(r) }) }),
      // a rule that lets someone give rights can go to someone else
      r.permissions & 32 ? button(t('acl.transfer'), () => void transferRuleDialog('page', r.id, subject(r), reopen), { variant: 'link', ariaLabel: t('acl.transfer_rule', { subject: subject(r) }) }) : null,
      button(t('common.remove'), async () => {
        if (!(await confirmDialog(t('acl.remove_confirm', { subject: subject(r) }), t('common.remove'), true))) return;
        try {
          await api.del(`element-acl/${r.id}`);
          toast(t('acl.removed'));
          reopen();
        } catch (e) {
          toast(errorText(e), 'error');
        }
      }, { variant: 'link', ariaLabel: t('acl.remove_rule', { subject: subject(r) }) }))))
    : [h('tr', null, h('td', { colspan: '4' }, t('erights.no_rules')))];
  const captionId = uid('erules');
  const table = h('table', { class: 'ew-table', 'aria-labelledby': captionId },
    h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('acl.subject')), h('th', { scope: 'col' }, t('acl.permissions')), h('th', { scope: 'col' }, t('acl.granted_by')),
      h('th', { scope: 'col' }, h('span', { class: 'sr-only' }, t('common.actions'))))),
    h('tbody', null, ...rows));

  const editRule = async (r: ElementRule) => {
    const ed = await ruleEditor(r.permissions, r.actions ?? [], { guest: r.subject_type === 'guest', element: true, mine, mineActions: undefined });
    formDialog(t('acl.edit_title', { subject: subject(r) }), [ed.el], t('common.save'), async () => {
      const v = ed.value();
      if (!(v.permissions & 1)) throw new Error(t('erights.view_needed'));
      await api.put(`element-acl/${r.id}`, v);
      toast(t('common.saved'));
      reopen();
    });
  };

  const addRule = async () => {
    const type = select((['user', 'group', 'role', 'authenticated', 'guest'] as const).map((x) => ({ value: x, label: t(`acl.${x}`) })), 'user');
    const groupSel = select(groups.map((g) => ({ value: String(g.id), label: g.name })));
    const roleSel = select(roles.map((o) => ({ value: String(o.id), label: o.name })));
    const user = userPicker({ label: t('acl.user') });
    const who = h('div');
    const show = () => who.replaceChildren(type.value === 'group' ? field(t('acl.group'), groupSel) : type.value === 'role' ? field(t('acl.role'), roleSel) : type.value === 'user' ? user.el : '');
    type.addEventListener('change', show);
    show();
    const ed = await ruleEditor(1, [], { element: true, mine });
    type.addEventListener('change', () => ed.setGuest(type.value === 'guest'));
    formDialog(t('erights.add'), [field(t('acl.subject_type'), type), who, ed.el], t('acl.add'), async () => {
      const st = type.value;
      const sid = st === 'group' ? Number(groupSel.value) || null : st === 'role' ? Number(roleSel.value) || null : st === 'user' ? user.value()[0] ?? null : null;
      if ((st === 'user' || st === 'group' || st === 'role') && !sid) throw new Error(t(st === 'user' ? 'acl.user_not_found' : 'instance.choose_subject'));
      const v = ed.value();
      if (!(v.permissions & 1)) throw new Error(t('erights.view_needed'));
      if (st === 'guest' && (v.permissions !== 1 || v.actions.length)) throw new Error(t('acl.guest_view_only'));
      await api.post(`elements/${id}/acl`, { subject_type: st, subject_id: sid, ...v });
      toast(t('acl.added'));
      reopen();
    }, { wide: true });
  };

  // open access requests: answered with a rule on the page
  const reqHead = uid('ereq');
  const reqSection = requests.length ? h('section', { class: 'ew-access-requests', 'aria-labelledby': reqHead },
    h('h3', { id: reqHead }, t('access.open', { n: requests.length })),
    h('ul', { class: 'ew-plain-list' }, ...requests.map((r) => {
      const answer = async (grant: boolean, preset?: string) => {
        try {
          await api.post(`access-requests/${r.id}`, { grant, preset });
          toast(grant ? t('access.granted', { user: r.user }) : t('access.declined'));
          reopen();
        } catch (e) {
          toast(errorText(e), 'error');
        }
      };
      return h('li', { class: 'ew-access-request' },
        h('p', null, h('strong', null, personName(r.user, r.user_id)), ' · ', fmtDate(r.created_at, state.lang)),
        r.message ? h('blockquote', null, r.message) : null,
        h('div', { class: 'ew-actions', role: 'group', 'aria-label': t('access.answer_for', { user: r.user }) },
          button(t('access.grant_read'), () => void answer(true, 'reader'), { variant: 'primary', ariaLabel: `${t('access.grant_read')}: ${r.user}` }),
          (mine & 2) ? button(t('access.grant_edit'), () => void answer(true, 'editor'), { variant: 'secondary', ariaLabel: `${t('access.grant_edit')}: ${r.user}` }) : null,
          button(t('access.decline'), () => void answer(false), { variant: 'link', ariaLabel: `${t('access.decline')}: ${r.user}` })));
    }))) : null;

  return h('div', null,
    h('p', { class: 'ew-help' }, t('erights.help')),
    reqSection,
    acl.hidden ? h('p', { class: 'ew-notice ew-notice--info', role: 'note' }, t('erights.hidden_note')) : null,
    settingsForm,
    h('h3', { id: captionId }, t('erights.rules')),
    h('p', { class: 'ew-help' }, t(acl.rules.length ? 'erights.rules_replace' : 'erights.rules_from_category')),
    table,
    h('div', { class: 'ew-actions' },
      button(t('erights.add'), () => void addRule(), { variant: 'primary' }),
      acl.rules.length ? null : button(t('erights.adopt'), async () => {
        try {
          await api.post(`elements/${id}/acl/adopt`);
          toast(t('acl.adopted'));
          reopen();
        } catch (e) {
          toast(errorText(e), 'error');
        }
      }, { variant: 'secondary' })));
}

/** elementRightsNote tells people who may edit or give rights that a page
 * has rights of its own. */
export function elementRightsNote(el: { own_rules?: boolean; permissions?: string[] | null }): HTMLElement | null {
  if (!el.own_rules || !(el.permissions?.includes('edit') || el.permissions?.includes('grant'))) return null;
  return h('p', { class: 'ew-notice ew-notice--info', role: 'note' }, t('erights.note_rules'));
}
