// The first rules of a new category or element: the tab "Permissions" of
// the dialog "New category" and of the editor when it creates an element
// (decisions of the project owner, 03.12.2026). It shows the rules like the
// tab of an existing one, but keeps them until it is created; the server
// checks them like every rule.
import { api } from '../core/api';
import { h, uid } from '../core/dom';
import { t } from '../core/i18n';
import { toast } from '../core/announce';
import type { Role } from '../core/types';
import { button, field, formDialog, select } from './ui';
import { loadCatalog, ruleEditor, summary } from './permissions';
import { groupName, groupsAt, userPicker } from './subjects';

/** A rule of a category that is not created yet. */
export interface DraftRule {
  subject_type: 'user' | 'group' | 'role' | 'authenticated' | 'guest';
  subject_id: number | null;
  /** the name shown (people: from the picker) */
  name?: string;
  permissions: number;
  actions: string[];
}

/** The rules a new category gets when the tab is not touched: on the top
 * level the template Reader for all signed-in people (view and its single
 * permissions such as commenting), below none (the rules from above). */
export function defaultRules(topLevel: boolean, readerActions: string[]): DraftRule[] {
  return topLevel ? [{ subject_type: 'authenticated', subject_id: null, permissions: 1, actions: [...readerActions] }] : [];
}

export interface InitialRules {
  el: HTMLElement;
  /** the rules to send with the new category */
  value(): DraftRule[];
  /** the place of the new category changed: the defaults follow it as
   * long as nobody changed the rules */
  setTopLevel(topLevel: boolean): void;
  /** the category the rules are given in changed (a new category: its
   * parent): the groups of categories that apply there are offered */
  setPlace(category: number): Promise<void>;
}

/** initialRulesEditor builds the tab with the first rules of a new
 * category, or of a new element (kind element: the permissions of a page,
 * no rules by default, so the rules of its category apply). */
export async function initialRulesEditor(topLevel: boolean, kind: 'category' | 'element' = 'category', category = 0): Promise<InitialRules> {
  const element = kind === 'element';
  // the groups that rules there may name: those of the site and, for a page,
  // those of its category; for a new category those of its parent that apply below
  const usable = (cat: number) => groupsAt(cat, !element);
  const [first, roles, catalog] = await Promise.all([usable(category), api.get<Role[]>('roles').catch(() => []), loadCatalog()]);
  let groups = first;
  const defs = catalog.permissions;
  const readerActions = catalog.presets.reader?.actions ?? [];
  let rules = element ? [] : defaultRules(topLevel, readerActions);
  let top = topLevel;
  let touched = false;
  const subject = (r: DraftRule): string => {
    switch (r.subject_type) {
      case 'guest': return t('acl.guest');
      case 'authenticated': return t('acl.authenticated');
      case 'group': return `${t('acl.group')}: ${(() => { const g = groups.find((x) => x.id === r.subject_id); return g ? groupName(g) : r.subject_id; })()}`;
      case 'role': return `${t('acl.role')}: ${roles.find((x) => x.id === r.subject_id)?.name ?? r.subject_id}`;
      default: return `${t('acl.user')}: ${r.name ?? `#${r.subject_id}`}`;
    }
  };
  const note = h('p', { class: 'ew-notice ew-notice--info', role: 'note' });
  const captionId = uid('irules');
  const body = h('tbody');
  const draw = () => {
    note.textContent = t(element ? 'erights.first_note' : top ? 'category.rules_top_note' : 'category.rules_sub_note');
    body.replaceChildren(...(rules.length ? rules.map((r, i) => h('tr', null,
      h('th', { scope: 'row' }, subject(r)),
      h('td', null, summary(r.permissions, r.actions, defs)),
      h('td', { class: 'ew-actions' },
        button(t('common.edit'), () => void edit(i), { variant: 'link', ariaLabel: t('acl.edit_rule', { subject: subject(r) }) }),
        button(t('common.remove'), () => { touched = true; rules.splice(i, 1); draw(); }, { variant: 'link', ariaLabel: t('acl.remove_rule', { subject: subject(r) }) })))) :
      [h('tr', null, h('td', { colspan: '3' }, t(element ? 'erights.first_none' : top ? 'category.rules_none_top' : 'category.rules_none_sub')))]));
  };
  const edit = async (i: number) => {
    const r = rules[i];
    const ed = await ruleEditor(r.permissions, r.actions, { guest: r.subject_type === 'guest', element });
    formDialog(t('acl.edit_title', { subject: subject(r) }), [ed.el], t('common.apply'), async () => {
      const v = ed.value();
      if (!v.permissions && !v.actions.length) throw new Error(t('acl.choose_perm'));
      if (element && !(v.permissions & 1)) throw new Error(t('erights.view_needed'));
      if (r.subject_type === 'guest' && (v.permissions & ~1 || v.actions.length)) throw new Error(t('acl.guest_view_only'));
      touched = true;
      rules[i] = { ...r, permissions: v.permissions, actions: v.actions };
      draw();
    });
  };
  const add = async () => {
    const type = select(['group', 'role', 'user', 'authenticated', 'guest'].map((x) => ({ value: x, label: t(`acl.${x}`) })), 'group');
    const groupSel = select(groups.map((g) => ({ value: String(g.id), label: groupName(g) })));
    const roleSel = select(roles.map((o) => ({ value: String(o.id), label: o.name })));
    const user = userPicker({ label: t('acl.user'), help: t('acl.user_help') });
    const who = h('div');
    const show = () => who.replaceChildren(type.value === 'group' ? field(t('acl.group'), groupSel) : type.value === 'role' ? field(t('acl.role'), roleSel) : type.value === 'user' ? user.el : h('span'));
    type.addEventListener('change', show);
    show();
    const ed = await ruleEditor(1, [], { element });
    // guests: only view (the server allows nothing else)
    type.addEventListener('change', () => ed.setGuest(type.value === 'guest'));
    formDialog(t('acl.add'), [field(t('acl.subject_type'), type), who, ed.el], t('acl.add'), async () => {
      const st = type.value as DraftRule['subject_type'];
      let sid: number | null = null;
      let name: string | undefined;
      if (st === 'group') sid = Number(groupSel.value) || null;
      if (st === 'role') sid = Number(roleSel.value) || null;
      if (st === 'user') { sid = user.value()[0] ?? null; name = user.names()[0]; }
      if ((st === 'user' || st === 'group' || st === 'role') && !sid) throw new Error(t(st === 'user' ? 'acl.user_not_found' : 'instance.choose_subject'));
      if (rules.some((x) => x.subject_type === st && x.subject_id === sid)) throw new Error(t('instance.rule_exists'));
      const v = ed.value();
      if (!v.permissions && !v.actions.length) throw new Error(t('acl.choose_perm'));
      if (element && !(v.permissions & 1)) throw new Error(t('erights.view_needed'));
      if (st === 'guest' && (v.permissions & ~1 || v.actions.length)) throw new Error(t('acl.guest_view_only'));
      touched = true;
      rules.push({ subject_type: st, subject_id: sid, name, permissions: v.permissions, actions: v.actions });
      draw();
    });
  };
  const el = h('div', { class: 'ew-initial-rules' },
    h('p', { class: 'ew-help' }, t(element ? 'erights.first_help' : 'category.rules_help')),
    note,
    h('table', { class: 'ew-table', 'aria-labelledby': captionId },
      h('caption', { id: captionId }, t(element ? 'erights.first_caption' : 'category.rules_caption')),
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('acl.subject')), h('th', { scope: 'col' }, t('acl.permissions')),
        h('th', { scope: 'col' }, h('span', { class: 'sr-only' }, t('common.actions'))))),
      body),
    h('div', { class: 'ew-actions' }, button(t('acl.add'), () => void add(), { variant: 'secondary' })));
  draw();
  return {
    el,
    value: () => rules.map((r) => ({ ...r })),
    setTopLevel(v: boolean) {
      if (element || v === top) return;
      top = v;
      if (!touched) rules = defaultRules(v, readerActions);
      draw();
    },
    async setPlace(cat: number) {
      groups = await usable(cat);
      // a group chosen before that does not apply at the new place goes (the server would refuse it)
      const before = rules.length;
      rules = rules.filter((r) => r.subject_type !== 'group' || groups.some((g) => g.id === r.subject_id));
      if (rules.length !== before) toast(t('group.removed_not_here'));
      draw();
    },
  };
}
