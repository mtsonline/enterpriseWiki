// Pickers for people, groups and roles (on top of choiceList: people are
// searched, groups are checkboxes or a list with a filter),
// and an editor for a list of subjects (who may see or change something).
import { api } from '../core/api';
import { h } from '../core/dom';
import { pick, t } from '../core/i18n';
import { state } from '../core/state';
import type { Group, Role } from '../core/types';
import { type Choice, choiceList } from './choicelist';
import { toast } from '../core/announce';
import { button, field, formDialog, select } from './ui';

export interface Subject { type: 'user' | 'group' | 'role' | 'authenticated' | 'guest'; id?: number }

let lists: Promise<{ groups: Group[]; roles: Role[] }> | null = null;
function groupsAndRoles() {
  lists ??= Promise.all([api.get<Group[]>('groups').catch(() => []), api.get<Role[]>('roles').catch(() => [])]).then(([groups, roles]) => ({ groups, roles }));
  return lists;
}

interface Chip { id: number; name: string; handle?: string }

/** groupName names a group; a group of a category with its category
 * ("Marketing / Editors"), so that it never looks like a group of the site
 * (a category the user may not see stays unnamed). */
export function groupName(g: Group): string {
  if (!g.category_id) return g.name;
  const cat = g.category && Object.keys(g.category).length ? pick(g.category, state.lang, state.site.default_language) : t('group.hidden_category');
  return t('group.of_category', { category: cat, name: g.name });
}

/** groupsAt returns the groups that rules in category id may name: those of
 * the site (with published groups of categories) and the groups of this
 * category and of the categories above it that apply below. */
export async function groupsAt(id: number, below = false): Promise<Group[]> {
  const [site, here] = await Promise.all([api.get<Group[]>('groups').catch(() => []),
    id > 0 ? api.get<Group[]>(`categories/${id}/usable-groups`).catch(() => []) : Promise.resolve([] as Group[])]);
  // for a new category below id: a group of id that applies only in id itself does not
  const local = below ? here.filter((g) => !(g.scope === 'category' && g.category_id === id)) : here;
  return [...local, ...site.filter((g) => !local.some((x) => x.id === g.id))];
}

/** Looks people up by name or user name (at least SEARCH_MIN letters; the server limits the answer). */
export async function searchUsers(q: string): Promise<Choice[]> {
  const res = await api.get<{ id: number; handle: string; display_name: string }[]>(`users/lookup?q=${encodeURIComponent(q)}`);
  return res.map((u) => ({ id: u.id, name: u.display_name || u.handle, detail: u.handle, handle: u.handle }));
}

/** Picks one or more users by searching (name or user name). */
export function userPicker(opts: { label: string; multiple?: boolean; initial?: Chip[]; help?: string; required?: boolean; onChange?: () => void }): { el: HTMLElement; value: () => number[]; names: () => string[]; handles: () => string[]; focus: () => void } {
  const list = choiceList({ label: opts.label, search: searchUsers, multiple: !!opts.multiple, selected: opts.initial ?? [], help: opts.help, required: opts.required, onChange: opts.onChange });
  return { el: list.el, value: list.value, names: () => list.chosen().map((x) => x.name), handles: () => list.chosen().flatMap((x) => (x.handle ? [x.handle] : [])), focus: list.focus };
}

/** Picks one or more groups (several: checkboxes or a list with a filter,
 * see choiceList). With category, also the groups of categories that apply
 * there (groupsAt); without, the groups of the site and published ones. */
export async function groupPicker(opts: { label: string; multiple?: boolean; initial?: number[]; help?: string; onChange?: () => void; category?: number }): Promise<{ el: HTMLElement; value: () => number[] }> {
  const groups = opts.category ? await groupsAt(opts.category) : (await groupsAndRoles()).groups;
  return namedPicker(groups, opts);
}

/** Picks one or more roles, like groupPicker. */
export async function rolePicker(opts: { label: string; multiple?: boolean; initial?: number[]; help?: string; onChange?: () => void }): Promise<{ el: HTMLElement; value: () => number[] }> {
  const { roles } = await groupsAndRoles();
  return namedPicker(roles, opts);
}

/** The groups and roles known to the browser (loaded once per page). */
export function knownGroupsAndRoles(): Promise<{ groups: Group[]; roles: Role[] }> { return groupsAndRoles(); }

/** nameOf names a group (groupName) or a role. */
const nameOf = (x: { id: number; name: string; category_id?: number }): string => (x.category_id ? groupName(x as Group) : x.name);

function namedPicker(items: { id: number; name: string }[], opts: { label: string; multiple?: boolean; initial?: number[]; help?: string; onChange?: () => void }): { el: HTMLElement; value: () => number[] } {
  if (!opts.multiple) {
    const s = select([{ value: '', label: '—' }, ...items.map((g) => ({ value: String(g.id), label: nameOf(g) }))], opts.initial?.[0] ? String(opts.initial[0]) : '');
    if (opts.onChange) s.addEventListener('change', opts.onChange);
    return { el: field(opts.label, s, { help: opts.help }), value: () => (s.value ? [Number(s.value)] : []) };
  }
  const list = choiceList({ label: opts.label, items: items.map((g) => ({ id: g.id, name: nameOf(g) })), selected: opts.initial, help: opts.help, onChange: opts.onChange });
  return { el: list.el, value: list.value };
}

/** Edits a list of subjects (users, groups, roles, all signed-in people, everybody). */
export async function subjectsEditor(legend: string, help: string, initial: Subject[], names: Record<string, string> = {}): Promise<{ el: HTMLElement; value: () => Subject[] }> {
  const { groups, roles } = await groupsAndRoles();
  const list = h('ul', { class: 'ew-subjects' });
  const rows: { value: () => Subject | null }[] = [];
  const addRow = (s: Subject) => {
    const type = select((['group', 'role', 'user', 'authenticated', 'guest'] as const).map((x) => ({ value: x, label: t(`acl.${x}`) })), s.type);
    type.setAttribute('aria-label', t('acl.subject_type'));
    const groupSel = select(groups.map((g) => ({ value: String(g.id), label: groupName(g) })), s.type === 'group' ? String(s.id) : undefined);
    groupSel.setAttribute('aria-label', t('acl.group'));
    const roleSel = select(roles.map((r) => ({ value: String(r.id), label: r.name })), s.type === 'role' ? String(s.id) : undefined);
    roleSel.setAttribute('aria-label', t('acl.role'));
    const user = userPicker({ label: t('acl.user'), initial: s.type === 'user' && s.id ? [{ id: s.id, name: names[`user:${s.id}`] ?? `#${s.id}` }] : [] });
    const who = h('span', { class: 'ew-subject-who' });
    const show = () => who.replaceChildren(type.value === 'group' ? groupSel : type.value === 'role' ? roleSel : type.value === 'user' ? user.el : '');
    type.addEventListener('change', show);
    show();
    const entry = {
      value: (): Subject | null => {
        switch (type.value) {
          case 'group': return groupSel.value ? { type: 'group', id: Number(groupSel.value) } : null;
          case 'role': return roleSel.value ? { type: 'role', id: Number(roleSel.value) } : null;
          case 'user': { const id = user.value()[0]; return id ? { type: 'user', id } : null; }
          default: return { type: type.value as Subject['type'] };
        }
      },
    };
    const row: HTMLElement = h('li', { class: 'ew-subject' }, type, who,
      button(t('common.remove'), () => { row.remove(); rows.splice(rows.indexOf(entry), 1); }, { variant: 'subtle' }));
    rows.push(entry);
    list.append(row);
  };
  initial.forEach(addRow);
  const add = button(t('acl.add_subject'), () => addRow({ type: 'group', id: groups[0]?.id }), { variant: 'secondary' });
  return {
    el: h('fieldset', { class: 'ew-fieldset' }, h('legend', null, legend), h('p', { class: 'ew-help' }, help), list, add),
    value: () => rows.map((r) => r.value()).filter((x): x is Subject => x !== null),
  };
}

/** One person, group or role, or all signed-in people (guests optional): a
 * type and, for people, groups and roles, whom. The lists show only what
 * the caller may see (the server checks it again). */
export async function subjectChooser(opts: { guest?: boolean; initial?: Subject['type'] } = {}): Promise<{ el: HTMLElement; value: () => { subject_type: string; subject_id: number | null } | null }> {
  const { groups, roles } = await groupsAndRoles();
  const kinds = (['user', 'group', 'role', 'authenticated', ...(opts.guest ? ['guest'] : [])] as const);
  const type = select(kinds.map((x) => ({ value: x, label: t(`acl.${x}`) })), opts.initial ?? 'user');
  const groupSel = select(groups.map((g) => ({ value: String(g.id), label: groupName(g) })));
  const roleSel = select(roles.map((r) => ({ value: String(r.id), label: r.name })));
  const user = userPicker({ label: t('acl.user'), help: t('acl.user_help') });
  const wrap = h('div');
  const show = () => wrap.replaceChildren(
    type.value === 'group' ? field(t('acl.group'), groupSel) : type.value === 'role' ? field(t('acl.role'), roleSel)
      : type.value === 'user' ? user.el : h('span'));
  type.addEventListener('change', show);
  show();
  return {
    el: h('div', { class: 'ew-subject-chooser' }, field(t('acl.subject_type'), type), wrap),
    value: () => {
      switch (type.value) {
        case 'group': return groupSel.value ? { subject_type: 'group', subject_id: Number(groupSel.value) } : null;
        case 'role': return roleSel.value ? { subject_type: 'role', subject_id: Number(roleSel.value) } : null;
        case 'user': { const id = user.value()[0]; return id ? { subject_type: 'user', subject_id: id } : null; }
        default: return { subject_type: type.value, subject_id: null };
      }
    },
  };
}

/** "Transfer management": a rule of a category or of a page goes with the
 * same permissions to another person, group or role. */
export async function transferRuleDialog(of: 'category' | 'page', ruleId: number, subjectName: string, done: () => void): Promise<void> {
  const who = await subjectChooser();
  formDialog(t('acl.transfer_title', { subject: subjectName }), [h('p', { class: 'ew-help' }, t('acl.transfer_help')), who.el], t('acl.transfer'), async () => {
    const to = who.value();
    if (!to) throw new Error(t('acl.user_not_found'));
    if (of === 'page') await api.post(`element-acl/${ruleId}/transfer`, to);
    else await api.post(`acl/${ruleId}/transfer`, to);
    toast(t('acl.transferred'));
    done();
  });
}

