// Permissions of one instance of a plugin (a blog, a FAQ …): the own ones
// for everybody, all rules for those who manage the instance.
import { api } from '../core/api';
import { h, uid } from '../core/dom';
import { t } from '../core/i18n';
import { state } from '../core/state';
import { toast } from '../core/announce';
import type { Role } from '../core/types';
import { button, checkbox, errorText, field, select } from './ui';
import { elementRightsDialog } from './elementRights';
import { groupName, groupsAt, userPicker } from './subjects';
import { loadCatalog } from './permissions';

interface PermDef { key: string; label: string; description?: string }
interface Rule { subject_type: 'user' | 'group' | 'role' | 'authenticated'; subject_id: number | null; actions: string[]; name?: string }
interface Rights { type: string; category_id: number; available: PermDef[]; mine: string[]; manage: boolean; rules?: Rule[] }

// the wiki's text of a permission, else the one it was declared with (an
// SDK plugin's permission has no key in the wiki's texts: t returns the key)
const text = (key: string, fallback: string) => { const v = t(key); return v === key ? fallback : v; };
const label = (d: PermDef) => text(`perm.${d.key}`, d.label);
const help = (d: PermDef) => text(`perm.${d.key}_help`, d.description ?? '');

/** A part of the dialog Rights: its content and, when it changes
 * something, its changes (saved with the button Save of the dialog). */
export interface RightsPart { el: HTMLElement; dirty(): boolean; save(): Promise<void> }

const readOnly = (el: HTMLElement): RightsPart => ({ el, dirty: () => false, save: async () => undefined });

/** instanceRightsPanel: the additional permissions of element id (the
 * permissions of its instance: a blog, a form …), for the tab "Additional
 * permissions" beside the rules of the element. Its own for everybody, all
 * rules for those who manage the instance (saved with the dialog); a type
 * without such permissions says so. */
export async function instanceRightsPanel(id: number): Promise<RightsPart> {
  let r: Rights;
  try { r = await api.get<Rights>(`elements/${id}/rights`); } catch (e) { return readOnly(h('p', { role: 'alert' }, errorText(e))); }
  if (!r.available.length) return readOnly(h('p', null, t('instance.rights_no_extra')));
  if (!r.manage) {
    return readOnly(h('div', null,
      h('p', null, r.mine.length ? t('instance.rights_mine') : t('instance.rights_none')),
      r.mine.length ? h('ul', null, ...r.available.filter((d) => r.mine.includes(d.key)).map((d) => h('li', null, label(d)))) : null));
  }
  // the groups that rules in the category of the instance may name
  const [groups, roles] = await Promise.all([groupsAt(r.category_id), api.get<Role[]>('roles').catch(() => [])]);
  const subjectName = (x: Rule) => x.subject_type === 'authenticated' ? t('acl.authenticated')
    : `${t(`acl.${x.subject_type}`)}: ${x.name || (x.subject_type === 'group' ? (() => { const g = groups.find((y) => y.id === x.subject_id); return g ? groupName(g) : undefined; })() : x.subject_type === 'role' ? roles.find((o) => o.id === x.subject_id)?.name : '') || `#${x.subject_id}`}`;
  const rows: { rule: Rule; boxes: Map<string, HTMLInputElement> }[] = [];
  const list = h('div', { class: 'ew-instance-rules' });
  const draw = () => list.replaceChildren(...(rows.length ? rows.map((row) => {
    const legendId = uid('rule');
    return h('fieldset', { class: 'ew-fieldset', 'aria-labelledby': legendId },
      h('legend', { id: legendId }, subjectName(row.rule)),
      ...r.available.map((d) => {
        const cb = checkbox(label(d), row.rule.actions.includes(d.key), { help: help(d) });
        // nobody grants what they do not have themselves
        cb.input.disabled = !r.mine.includes(d.key);
        row.boxes.set(d.key, cb.input);
        return cb.el;
      }),
      button(t('instance.remove_rule'), () => { rows.splice(rows.indexOf(row), 1); draw(); },
        { variant: 'subtle', ariaLabel: t('acl.remove_rule', { subject: subjectName(row.rule) }) }));
  }) : [h('p', null, t('acl.none'))]));
  for (const rule of r.rules ?? []) rows.push({ rule, boxes: new Map() });
  draw();
  // add a rule for a person, group, role or all signed-in people
  const type = select((['group', 'role', 'user', 'authenticated'] as const).map((x) => ({ value: x, label: t(`acl.${x}`) })), 'group');
  const groupSel = select(groups.map((g) => ({ value: String(g.id), label: groupName(g) })));
  const roleSel = select(roles.map((o) => ({ value: String(o.id), label: o.name })));
  const user = userPicker({ label: t('acl.user') });
  const who = h('div');
  const show = () => who.replaceChildren(type.value === 'group' ? field(t('acl.group'), groupSel) : type.value === 'role' ? field(t('acl.role'), roleSel) : type.value === 'user' ? user.el : '');
  type.addEventListener('change', show);
  show();
  const add = button(t('instance.add_rule'), () => {
    const st = type.value as Rule['subject_type'];
    const sid = st === 'group' ? Number(groupSel.value) || null : st === 'role' ? Number(roleSel.value) || null : st === 'user' ? user.value()[0] ?? null : null;
    if (st !== 'authenticated' && !sid) { toast(t(st === 'user' ? 'acl.user_not_found' : 'instance.choose_subject'), 'error'); return; }
    if (rows.some((x) => x.rule.subject_type === st && x.rule.subject_id === sid)) { toast(t('instance.rule_exists'), 'error'); return; }
    rows.push({ rule: { subject_type: st, subject_id: sid, actions: [], name: st === 'user' ? user.names()[0] : undefined }, boxes: new Map() });
    draw();
    toast(t('instance.rule_added_choose'));
  }, { variant: 'secondary' });
  const adder = h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('instance.add_rule')), field(t('acl.subject_type'), type), who, add);
  const value = () => rows.map((row) => ({ subject_type: row.rule.subject_type, subject_id: row.rule.subject_id,
    actions: r.available.map((d) => d.key).filter((k) => row.boxes.get(k)?.checked ?? row.rule.actions.includes(k)) }));
  const initial = JSON.stringify(value());
  return {
    el: h('div', null, h('p', { class: 'ew-help' }, t('instance.rights_help')), list, adder),
    dirty: () => JSON.stringify(value()) !== initial,
    save: async () => {
      const rules = value();
      if (rules.some((x) => !x.actions.length)) throw new Error(t('acl.choose_perm'));
      await api.put(`elements/${id}/rights`, { rules });
    },
  };
}

/** instanceRightsButton: page action for elements with permissions of their own. */
export function instanceRightsButton(target: { type: 'element' | 'category'; id: number; title: string; elementType?: string }): HTMLElement | null {
  if (target.type !== 'element' || !state.user) return null;
  const info = state.site.element_types.find((x) => x.id === target.elementType);
  if (!info?.instance) return null;
  // the permissions of the element with the tab of the additional ones open
  return button(t('instance.rights'), () => void elementRightsDialog(target.id, target.title, undefined, 'extra'), { variant: 'secondary' });
}

export interface FirstInstanceRule { subject_type: Rule['subject_type']; subject_id: number | null; actions: string[] }

/** firstInstanceRulesEditor: the additional permissions of a new instance
 * of type (the tab "Additional permissions" of the editor when it creates
 * an element). The creator manages it in any case; the rules here are for
 * others. A type without such permissions says so. */
export async function firstInstanceRulesEditor(type: string, category = 0): Promise<{ el: HTMLElement; value(): FirstInstanceRule[] }> {
  const catalog = await loadCatalog();
  const available = catalog.permissions.filter((d) => d.instance === type);
  if (!available.length) return { el: h('p', null, t('instance.rights_no_extra')), value: () => [] };
  const [groups, roles] = await Promise.all([groupsAt(category), api.get<Role[]>('roles').catch(() => [])]);
  const subjectName = (x: Rule) => x.subject_type === 'authenticated' ? t('acl.authenticated')
    : `${t(`acl.${x.subject_type}`)}: ${x.name || (x.subject_type === 'group' ? (() => { const g = groups.find((y) => y.id === x.subject_id); return g ? groupName(g) : undefined; })() : x.subject_type === 'role' ? roles.find((o) => o.id === x.subject_id)?.name : '') || `#${x.subject_id}`}`;
  const rows: { rule: Rule; boxes: Map<string, HTMLInputElement> }[] = [];
  const list = h('div', { class: 'ew-instance-rules' });
  const draw = () => list.replaceChildren(...(rows.length ? rows.map((row) => {
    const legendId = uid('rule');
    return h('fieldset', { class: 'ew-fieldset', 'aria-labelledby': legendId },
      h('legend', { id: legendId }, subjectName(row.rule)),
      ...available.map((d) => {
        const cb = checkbox(label(d), row.boxes.get(d.key)?.checked ?? false, { help: help(d) });
        row.boxes.set(d.key, cb.input);
        return cb.el;
      }),
      button(t('instance.remove_rule'), () => { rows.splice(rows.indexOf(row), 1); draw(); },
        { variant: 'subtle', ariaLabel: t('acl.remove_rule', { subject: subjectName(row.rule) }) }));
  }) : [h('p', null, t('instance.first_none'))]));
  draw();
  const type2 = select((['group', 'role', 'user', 'authenticated'] as const).map((x) => ({ value: x, label: t(`acl.${x}`) })), 'group');
  const groupSel = select(groups.map((g) => ({ value: String(g.id), label: groupName(g) })));
  const roleSel = select(roles.map((o) => ({ value: String(o.id), label: o.name })));
  const user = userPicker({ label: t('acl.user') });
  const who = h('div');
  const show = () => who.replaceChildren(type2.value === 'group' ? field(t('acl.group'), groupSel) : type2.value === 'role' ? field(t('acl.role'), roleSel) : type2.value === 'user' ? user.el : '');
  type2.addEventListener('change', show);
  show();
  const add = button(t('instance.add_rule'), () => {
    const st = type2.value as Rule['subject_type'];
    const sid = st === 'group' ? Number(groupSel.value) || null : st === 'role' ? Number(roleSel.value) || null : st === 'user' ? user.value()[0] ?? null : null;
    if (st !== 'authenticated' && !sid) { toast(t(st === 'user' ? 'acl.user_not_found' : 'instance.choose_subject'), 'error'); return; }
    if (rows.some((x) => x.rule.subject_type === st && x.rule.subject_id === sid)) { toast(t('instance.rule_exists'), 'error'); return; }
    rows.push({ rule: { subject_type: st, subject_id: sid, actions: [], name: st === 'user' ? user.names()[0] : undefined }, boxes: new Map() });
    draw();
    toast(t('instance.rule_added_choose'));
  }, { variant: 'secondary' });
  const el = h('div', null, h('p', { class: 'ew-help' }, t('instance.first_help')), list,
    h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('instance.add_rule')), field(t('acl.subject_type'), type2), who, add));
  return {
    el,
    value: () => rows.map((row) => ({ subject_type: row.rule.subject_type, subject_id: row.rule.subject_id,
      actions: available.map((d) => d.key).filter((k) => row.boxes.get(k)?.checked) })),
  };
}
