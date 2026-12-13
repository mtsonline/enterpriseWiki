// The tab "Permissions" of the category settings. Adding, changing,
// removing and taking over rules only changes the table; the button Save of
// the settings saves the whole list at once (PUT /categories/{id}/acl, one
// transaction; decision of the project owner, 03.12.2026). Handing a rule
// over and answering access requests stay actions of their own, saved at
// once; they wait while the page has changes, so that nothing is saved
// halfway or lost.
import { api } from '../core/api';
import { fmtDate, h, uid } from '../core/dom';
import { t } from '../core/i18n';
import { rerender } from '../core/router';
import { state } from '../core/state';
import { toast } from '../core/announce';
import { type Category, type Group, type Role, type Rule } from '../core/types';
import { loadCatalog, ruleEditor, summary, type PermDef } from '../components/permissions';
import { personName } from '../components/person';
import { groupName, groupsAt, transferRuleDialog, userPicker } from '../components/subjects';
import { button, errorText, field, formDialog, select } from '../components/ui';
import { can, canPart } from '../components/widgets';

/** A part of the settings that is saved with the button Save of the page. */
export interface SettingsSection {
  dirty(): boolean;
  save(): Promise<void>;
}

/** A row of the table: an own rule (id), one taken over from above (from)
 * or a new one; removed rows stay visible until saving. */
interface Row {
  id?: number;
  from?: number;
  subject_type: Rule['subject_type'];
  subject_id: number | null;
  name?: string;
  permissions: number;
  actions: string[];
  /** as loaded (own rules and rules taken over) */
  base?: { permissions: number; actions: string[] };
  rule?: Rule;
  removed?: boolean;
}

type ACL = { own: Rule[]; inherited: Rule[]; users?: Record<string, { handle: string; display_name: string }> };

const sameActs = (a: string[], b: string[]) => [...a].sort().join(',') === [...b].sort().join(',');

/** permissionsSection fills the tab; changed() is told after every change of
 * the table (the tab says it has changes); pageDirty() tells whether any
 * part of the settings has changes. */
export async function permissionsSection(panel: HTMLElement, c: Category, changed: () => void, pageDirty: () => boolean): Promise<SettingsSection | null> {
  if (!can('manage')) {
    // the part "members" alone: the open requests for access, not the rules
    const requests = canPart('core.categories.members') ? await accessRequests(c, pageDirty) : null;
    panel.append(requests ?? h('p', null, t(canPart('core.categories.members') ? 'access.none_open' : 'error.forbidden')));
    return null;
  }
  let acl: ACL;
  let groups: Group[] = [];
  let roles: Role[] = [];
  let defs: PermDef[] = [];
  try {
    let catalog;
    [acl, groups, roles, catalog] = await Promise.all([api.get<ACL>(`categories/${c.id}/acl`), groupsAt(c.id), api.get<Role[]>('roles'), loadCatalog()]);
    defs = catalog.permissions;
  } catch (e) {
    panel.append(h('p', { role: 'alert' }, errorText(e)));
    return null;
  }
  const site = c.id === 0;
  const users = new Map<number, string>(Object.entries(acl.users ?? {}).map(([id, u]) => [Number(id), u.display_name ? `${u.display_name} (${u.handle})` : u.handle]));
  const fromRule = (r: Rule, taken: boolean): Row => ({
    ...(taken ? { from: r.id } : { id: r.id }), subject_type: r.subject_type, subject_id: r.subject_id,
    permissions: r.permissions, actions: r.actions ?? [], base: { permissions: r.permissions, actions: r.actions ?? [] }, rule: r,
  });
  let rows: Row[] = acl.own.map((r) => fromRule(r, false));
  const subject = (r: Pick<Row, 'subject_type' | 'subject_id' | 'name'>): string => {
    switch (r.subject_type) {
      case 'guest': return t('acl.guest');
      case 'authenticated': return t('acl.authenticated');
      case 'group': return `${t('acl.group')}: ${(() => { const g = groups.find((x) => x.id === r.subject_id); return g ? groupName(g) : r.subject_id; })()}`;
      case 'role': return `${t('acl.role')}: ${roles.find((x) => x.id === r.subject_id)?.name ?? r.subject_id}`;
      default: return `${t('acl.user')}: ${r.name ?? users.get(r.subject_id!) ?? '#' + r.subject_id}`;
    }
  };
  const grantor = (r: Rule): string => r.grantor_gone ? t('acl.grantor_gone') : r.granted_by == null ? t('acl.grantor_system') : users.get(r.granted_by) ?? `#${r.granted_by}`;
  const isChanged = (r: Row) => !!r.base && (r.permissions !== r.base.permissions || !sameActs(r.actions, r.base.actions));
  const status = (r: Row): string => r.removed ? t('acl.state_removed') : !r.base ? t('acl.state_new')
    : isChanged(r) ? t('acl.state_changed') : r.from ? t('acl.state_taken') : '';
  const dirty = () => rows.length !== acl.own.length || rows.some((r) => r.removed || !r.id || isChanged(r));

  const note = h('p', { class: 'ew-notice ew-notice--info', role: 'note' });
  const ownBody = h('tbody');
  const ownCaption = uid('acl-own');
  const pending = h('p', { class: 'ew-help', hidden: true }, t('acl.pending_actions'));
  const adoptBox = h('div', { class: 'ew-actions' });
  const draw = () => {
    const anyOwn = rows.some((r) => !r.removed);
    note.textContent = t(site ? 'site.rules_note' : anyOwn ? 'acl.own_replace' : 'acl.from_above');
    ownBody.replaceChildren(...(rows.length ? rows.map((r, i) => {
      const name = subject(r);
      const st = status(r);
      return h('tr', { class: r.removed ? 'ew-rule-removed' : undefined },
        h('th', { scope: 'row' }, name),
        h('td', null, r.removed ? h('del', null, summary(r.permissions, r.actions, defs)) : summary(r.permissions, r.actions, defs),
          r.rule?.limited && !isChanged(r) && !r.removed ? h('p', { class: 'ew-help ew-rule-limited' }, r.rule.effective
            ? t('acl.limited', { perms: summary(r.rule.effective, r.rule.effective_actions ?? [], defs), grantor: grantor(r.rule) })
            : t('acl.limited_none', { grantor: grantor(r.rule) })) : null),
        h('td', null, r.rule && !isChanged(r) ? grantor(r.rule) : t('acl.grantor_you')),
        h('td', null, st ? h('strong', null, st) : ''),
        h('td', { class: 'ew-actions' }, r.removed
          ? button(t('acl.undo_remove'), () => { r.removed = false; update(); }, { variant: 'link', ariaLabel: t('acl.undo_remove_rule', { subject: name }) })
          : [
            button(t('common.edit'), () => void edit(i), { variant: 'link', ariaLabel: t('acl.edit_rule', { subject: name }) }),
            // handing over is its own action, saved at once: only for a saved rule
            r.id && r.base && r.base.permissions & 16 ? button(t('acl.transfer'), () => {
              if (pageDirty()) { toast(t('settings.save_first'), 'error'); return; }
              void transferRuleDialog('category', r.id!, name, () => void rerender());
            }, { variant: 'link', ariaLabel: t('acl.transfer_rule', { subject: name }) }) : null,
            button(t('common.remove'), () => {
              if (r.base) r.removed = true; else rows.splice(i, 1);
              update();
            }, { variant: 'link', ariaLabel: t('acl.remove_rule', { subject: name }) }),
          ]));
    }) : [h('tr', null, h('td', { colspan: '5' }, t('acl.none')))]));
    // take over from above: only while there are no own rules
    const canAdopt = !site && !rows.length && acl.inherited.some((r) => r.category_id !== 0);
    adoptBox.replaceChildren(button(t('acl.add'), () => void add(), { variant: 'primary' }),
      ...(!canAdopt ? [] : [button(t('acl.adopt'), () => {
        const src = acl.inherited.find((r) => r.category_id !== 0)!.category_id;
        rows = acl.inherited.filter((r) => r.category_id === src).map((r) => fromRule(r, true));
        update();
        toast(t('acl.adopted_pending'));
      }, { variant: 'secondary' })]));
    pending.hidden = !dirty();
  };
  const update = () => { draw(); changed(); };
  const edit = async (i: number) => {
    const r = rows[i];
    const ed = await ruleEditor(r.permissions, r.actions, { guest: r.subject_type === 'guest' });
    formDialog(t('acl.edit_title', { subject: subject(r) }), [ed.el, h('p', { class: 'ew-help' }, t('acl.edit_pending'))], t('common.apply'), async () => {
      const v = ed.value();
      if (!v.permissions && !v.actions.length) throw new Error(t('acl.choose_perm'));
      rows[i] = { ...r, permissions: v.permissions, actions: v.actions };
      update();
    });
  };
  const add = async () => {
    // on the category Website never for everybody (the server refuses it too)
    const type = select((site ? ['group', 'role', 'user'] : ['group', 'role', 'user', 'authenticated', 'guest']).map((x) => ({ value: x, label: t(`acl.${x}`) })), 'group');
    const groupSel = select(groups.map((g) => ({ value: String(g.id), label: groupName(g) })));
    const roleSel = select(roles.map((o) => ({ value: String(o.id), label: o.name })));
    const user = userPicker({ label: t('acl.user'), help: t('acl.user_help') });
    const who = h('div');
    const show = () => who.replaceChildren(type.value === 'group' ? field(t('acl.group'), groupSel) : type.value === 'role' ? field(t('acl.role'), roleSel) : type.value === 'user' ? user.el : h('span'));
    type.addEventListener('change', show);
    show();
    const ed = await ruleEditor(1, []);
    type.addEventListener('change', () => ed.setGuest(type.value === 'guest'));
    formDialog(t('acl.add'), [field(t('acl.subject_type'), type, site ? { help: t('acl.site_everybody') } : undefined), who, ed.el, h('p', { class: 'ew-help' }, t('acl.edit_pending'))], t('acl.add'), async () => {
      const st = type.value as Row['subject_type'];
      let sid: number | null = null;
      let name: string | undefined;
      if (st === 'group') sid = Number(groupSel.value) || null;
      if (st === 'role') sid = Number(roleSel.value) || null;
      if (st === 'user') { // named as the saved rules are: name (handle)
        sid = user.value()[0] ?? null;
        const [dn, hd] = [user.names()[0], user.handles()[0]];
        name = dn && hd && dn !== hd ? `${dn} (${hd})` : dn || hd;
      }
      if ((st === 'user' || st === 'group' || st === 'role') && !sid) throw new Error(t(st === 'user' ? 'acl.user_not_found' : 'instance.choose_subject'));
      const v = ed.value();
      if (!v.permissions && !v.actions.length) throw new Error(t('acl.choose_perm'));
      const same = rows.find((x) => x.subject_type === st && x.subject_id === sid);
      if (same && !same.removed) throw new Error(t('instance.rule_exists'));
      if (same) { // removed and added again: it is changed instead
        same.removed = false;
        same.permissions = v.permissions;
        same.actions = v.actions;
      } else {
        rows.push({ subject_type: st, subject_id: sid, name, permissions: v.permissions, actions: v.actions });
      }
      update();
    });
  };
  const inheritedTable = h('table', { class: 'ew-table' },
    h('caption', null, t('acl.inherited_rules')),
    h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('acl.subject')), h('th', { scope: 'col' }, t('acl.permissions')), h('th', { scope: 'col' }, t('acl.granted_by')), h('th', { scope: 'col' }, t('acl.from')))),
    h('tbody', null, ...(acl.inherited.length ? acl.inherited.map((r) => h('tr', null,
      h('th', { scope: 'row' }, subject({ subject_type: r.subject_type, subject_id: r.subject_id })),
      h('td', null, summary(r.permissions, r.actions ?? [], defs)),
      h('td', null, grantor(r)),
      h('td', null, h('a', { href: `/c/${r.category_id}/settings?tab=permissions` }, `#${r.category_id}`)))) : [h('tr', null, h('td', { colspan: '4' }, t('acl.none')))])));
  const requests = await accessRequests(c, pageDirty);
  panel.append(
    h('p', null, t('acl.help')),
    note,
    requests ?? '',
    adoptBox,
    h('table', { class: 'ew-table', 'aria-labelledby': ownCaption },
      h('caption', { id: ownCaption }, t('acl.own_rules')),
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('acl.subject')), h('th', { scope: 'col' }, t('acl.permissions')), h('th', { scope: 'col' }, t('acl.granted_by')),
        h('th', { scope: 'col' }, t('acl.state')), h('th', { scope: 'col' }, h('span', { class: 'sr-only' }, t('common.actions'))))),
      ownBody),
    pending,
    inheritedTable);
  draw();
  return {
    dirty,
    save: async () => {
      // only the rules from above, taken over as they are: that is the
      // plain taking over (one entry in the audit log)
      const kept = rows.filter((r) => !r.removed);
      if (kept.length && kept.every((r) => r.from && !isChanged(r)) && kept.length === acl.inherited.filter((r) => r.category_id === kept[0].rule?.category_id).length) {
        await api.post(`categories/${c.id}/acl/adopt`);
        return;
      }
      await api.put(`categories/${c.id}/acl`, {
        rules: rows.filter((r) => !r.removed).map((r) => r.id ? { id: r.id, permissions: r.permissions, actions: r.actions }
          : r.from ? { from: r.from, permissions: r.permissions, actions: r.actions }
            : { subject_type: r.subject_type, subject_id: r.subject_id, permissions: r.permissions, actions: r.actions }),
      });
    },
  };
}

/** Open access requests: grant (a permission rule for the person) or
 * decline; each answer is saved at once. */
async function accessRequests(c: Category, pageDirty: () => boolean): Promise<HTMLElement | null> {
  let list: { id: number; user: string; user_id?: number; message: string; created_at: string }[] = [];
  try { list = await api.get<typeof list>(`categories/${c.id}/access-requests`); } catch { return null; }
  if (!list.length) return null;
  const sec = h('section', { class: 'ew-section ew-access-requests', 'aria-labelledby': 'ew-ar-h' }, h('h2', { id: 'ew-ar-h' }, t('access.open', { n: list.length })));
  const ul = h('ul', { class: 'ew-plain-list' });
  for (const r of list) {
    const answer = async (grant: boolean, preset?: string) => {
      if (pageDirty()) { toast(t('settings.save_first'), 'error'); return; }
      try {
        await api.post(`access-requests/${r.id}`, { grant, preset });
        toast(grant ? t('access.granted', { user: r.user }) : t('access.declined'));
        void rerender();
      } catch (e) { toast(errorText(e), 'error'); }
    };
    ul.append(h('li', { class: 'ew-access-request' },
      h('p', null, h('strong', null, personName(r.user, r.user_id)), ' · ', fmtDate(r.created_at, state.lang)),
      r.message ? h('blockquote', null, r.message) : null,
      h('div', { class: 'ew-actions', role: 'group', 'aria-label': t('access.answer_for', { user: r.user }) },
        button(t('access.grant_read'), () => void answer(true, 'reader'), { variant: 'primary', ariaLabel: `${t('access.grant_read')}: ${r.user}` }),
        button(t('access.grant_edit'), () => void answer(true, 'editor'), { variant: 'secondary', ariaLabel: `${t('access.grant_edit')}: ${r.user}` }),
        button(t('access.decline'), () => void answer(false), { variant: 'link', ariaLabel: `${t('access.decline')}: ${r.user}` }))));
  }
  sec.append(ul);
  return sec;
}
