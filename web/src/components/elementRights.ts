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
import { type RightsPart } from './instanceRights';
import { instanceRightsPanel } from './instanceRights';
import { tabs } from './tabs';
import { loadCatalog, ruleEditor, summary } from './permissions';
import { groupName, groupsAt, transferRuleDialog, userPicker } from './subjects';

interface ElementRule {
  id: number; subject_type: 'user' | 'group' | 'role' | 'guest' | 'authenticated'; subject_id: number | null; permissions: number; actions: string[];
  granted_by: number | null; grantor_gone: boolean; effective: number; effective_actions: string[]; limited: boolean;
}
interface ElementACL {
  element_id: number;
  /** while the page has no rules: the rules of its category to take over */
  from_category: ElementRule[];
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

const sameActs = (a: string[], b: string[]) => [...a].sort().join(',') === [...b].sort().join(',');

/** elementRightsDialog shows and changes the rights of page id in two tabs:
 * its rules and its additional permissions (those of its instance, decision
 * of the project owner, 02.12.2026). The dialog is one unit (03.12.2026):
 * changes in both tabs stay until Save or Cancel, a tab with changes says
 * so, closing with changes asks. done runs after saving (e.g. to show the
 * new state of the page); tab chooses the tab shown first. */
export async function elementRightsDialog(id: number, title: string, done?: () => void, tab: RightsTab = 'rules'): Promise<void> {
  let handle: DialogHandle | null = null;
  const changed = () => marks();
  const pageDirty = () => parts.some((x) => x.dirty());
  const [rules, extra] = await Promise.all([elementRulesPanel(id, changed, pageDirty, () => { handle?.close(); if (done) done(); void elementRightsDialog(id, title, done); }), instanceRightsPanel(id)]);
  const parts: RightsPart[] = [rules, extra];
  const ids: RightsTab[] = ['rules', 'extra'];
  const labels = [t('erights.tab_rules'), t('erights.tab_extra')];
  const tabbed = tabs(t('erights.tabs'), [{ label: labels[0], panel: rules.el }, { label: labels[1], panel: extra.el }], ids.indexOf(tab));
  const marks = () => parts.forEach((x, i) => tabbed.setLabel(i, x.dirty() ? t('settings.tab_changed', { tab: labels[i] }) : labels[i]));
  const alert = h('div', { class: 'ew-form-alert', role: 'alert', tabindex: '-1' });
  const body = h('div', { class: 'ew-element-rights' }, ...tabbed.nodes);
  body.addEventListener('input', marks);
  body.addEventListener('change', marks);
  body.addEventListener('click', () => queueMicrotask(marks));
  const save = button(t('common.save'), async () => {
    alert.textContent = '';
    const todo = parts.filter((x) => x.dirty());
    if (!todo.length) { handle?.close(); return; }
    save.disabled = true;
    try {
      for (const x of todo) {
        try {
          await x.save();
        } catch (e) {
          tabbed.choose(parts.indexOf(x));
          alert.textContent = t('settings.save_failed', { tab: labels[parts.indexOf(x)], error: errorText(e) });
          alert.scrollIntoView({ block: 'nearest' });
          alert.focus();
          return;
        }
      }
      toast(t('common.saved'));
      handle?.close();
      if (done) done();
    } finally {
      save.disabled = false;
    }
  }, { variant: 'primary' });
  const ask = async () => !pageDirty() || confirmDialog(t('settings.discard_confirm'), t('settings.discard'), true);
  const cancel = button(t('common.cancel'), async () => { if (await ask()) handle?.close(); });
  handle = openDialog(t('erights.title', { title }), h('div', null, alert, body), [save, cancel], { wide: true, mayClose: ask });
}

interface Row {
  id?: number;
  from?: number;
  subject_type: ElementRule['subject_type'];
  subject_id: number | null;
  name?: string;
  permissions: number;
  actions: string[];
  base?: { permissions: number; actions: string[] };
  rule?: ElementRule;
  removed?: boolean;
}

/** elementRulesPanel: the rules and the classification of page id; only for
 * those who may give rights on it (else it says why). Changes stay in the
 * table until the dialog is saved; handing a rule over and answering access
 * requests are actions of their own (saved at once, not while changes wait;
 * reopen shows the new state). */
async function elementRulesPanel(id: number, changed: () => void, pageDirty: () => boolean, reopen: () => void): Promise<RightsPart> {
  let acl: ElementACL;
  let groups: Group[] = [];
  let roles: Role[] = [];
  let requests: { id: number; user: string; user_id?: number; message: string; created_at: string }[] = [];
  try {
    [acl, groups, roles, requests] = await Promise.all([api.get<ElementACL>(`elements/${id}/acl`), api.get<Group[]>('groups').catch(() => []), api.get<Role[]>('roles').catch(() => []),
      api.get<typeof requests>(`elements/${id}/access-requests`).catch(() => [])]);
    // the groups of the categories that apply here, too
    groups = await groupsAt(acl.category_id);
  } catch (e) {
    const el = h('p', { role: 'alert' }, errorText(e));
    return { el, dirty: () => false, save: async () => undefined };
  }
  const catalog = await loadCatalog();
  const defs = catalog.permissions;
  const mine = acl.mine.reduce((a, k) => a | (BITS[k] ?? 0), 0);
  const userName = (uid: number | null) => {
    const u = uid == null ? undefined : acl.users[String(uid)];
    return u ? (u.display_name ? `${u.display_name} (${u.handle})` : u.handle) : `#${uid}`;
  };
  const subject = (r: Pick<Row, 'subject_type' | 'subject_id' | 'name'>): string => {
    switch (r.subject_type) {
      case 'guest': return t('acl.guest');
      case 'authenticated': return t('acl.authenticated');
      case 'group': return `${t('acl.group')}: ${(() => { const g = groups.find((x) => x.id === r.subject_id); return g ? groupName(g) : r.subject_id; })()}`;
      case 'role': return `${t('acl.role')}: ${roles.find((x) => x.id === r.subject_id)?.name ?? r.subject_id}`;
      default: return `${t('acl.user')}: ${r.name ?? userName(r.subject_id)}`;
    }
  };
  const grantor = (r: ElementRule): string => r.grantor_gone ? t('acl.grantor_gone') : r.granted_by == null ? t('acl.grantor_system')
    : (() => { const u = acl.users[String(r.granted_by)]; return u ? (u.display_name || u.handle) : `#${r.granted_by}`; })();
  const fromRule = (r: ElementRule, taken: boolean): Row => {
    // only the bits of a page are taken over from the category
    const bits = taken ? r.permissions & (1 | 2 | 8) : r.permissions;
    return { ...(taken ? { from: r.id } : { id: r.id }), subject_type: r.subject_type, subject_id: r.subject_id,
      permissions: bits, actions: r.actions ?? [], base: { permissions: bits, actions: r.actions ?? [] }, rule: r };
  };
  let rows: Row[] = acl.rules.map((r) => fromRule(r, false));
  const isChanged = (r: Row) => !!r.base && (r.permissions !== r.base.permissions || !sameActs(r.actions, r.base.actions));
  const status = (r: Row): string => r.removed ? t('acl.state_removed') : !r.base ? t('acl.state_new')
    : isChanged(r) ? t('acl.state_changed') : r.from ? t('acl.state_taken') : '';

  // classification
  const cls = select([0, 1, 2, 3].map((n) => ({ value: String(n), label: n === 0 ? t('erights.class_none') : t(`class.level.${n}`) })), String(acl.classification));
  const effective = h('p', { class: 'ew-help' }, t('erights.class_effective', { level: t(`class.level.${acl.effective_classification}`) }));
  const settings = h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('erights.settings')),
    field(t('erights.classification'), cls, { help: t('erights.classification_help') }), effective);
  const rulesDirty = () => rows.length !== acl.rules.length || rows.some((r) => r.removed || !r.id || isChanged(r));
  const dirty = () => rulesDirty() || Number(cls.value) !== acl.classification;

  const captionId = uid('erules');
  const tbody = h('tbody');
  const intro = h('p', { class: 'ew-help' });
  const actions = h('div', { class: 'ew-actions' });
  const pending = h('p', { class: 'ew-help', hidden: true }, t('erights.pending'));
  const draw = () => {
    intro.textContent = t(rows.some((r) => !r.removed) ? 'erights.rules_replace' : 'erights.rules_from_category');
    tbody.replaceChildren(...(rows.length ? rows.map((r, i) => {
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
            button(t('common.edit'), () => void editRule(i), { variant: 'link', ariaLabel: t('acl.edit_rule', { subject: name }) }),
            // a saved rule that lets someone give rights can go to someone else (at once)
            r.id && r.base && (r.base.permissions & 32) ? button(t('acl.transfer'), () => {
              if (pageDirty()) { toast(t('settings.save_first'), 'error'); return; }
              void transferRuleDialog('page', r.id!, name, reopen);
            }, { variant: 'link', ariaLabel: t('acl.transfer_rule', { subject: name }) }) : null,
            button(t('common.remove'), () => {
              if (r.base) r.removed = true; else rows.splice(i, 1);
              update();
            }, { variant: 'link', ariaLabel: t('acl.remove_rule', { subject: name }) }),
          ]));
    }) : [h('tr', null, h('td', { colspan: '5' }, t('erights.no_rules')))]));
    const canAdopt = !rows.length && acl.from_category.length > 0;
    actions.replaceChildren(button(t('erights.add'), () => void addRule(), { variant: 'primary' }),
      ...(!canAdopt ? [] : [button(t('erights.adopt'), () => {
        rows = acl.from_category.filter((r) => r.permissions & 1).map((r) => fromRule(r, true));
        update();
        toast(t('acl.adopted_pending'));
      }, { variant: 'secondary' })]));
    pending.hidden = !rulesDirty();
  };
  const update = () => { draw(); changed(); };
  const table = h('table', { class: 'ew-table', 'aria-labelledby': captionId },
    h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('acl.subject')), h('th', { scope: 'col' }, t('acl.permissions')), h('th', { scope: 'col' }, t('acl.granted_by')),
      h('th', { scope: 'col' }, t('acl.state')), h('th', { scope: 'col' }, h('span', { class: 'sr-only' }, t('common.actions'))))),
    tbody);

  const editRule = async (i: number) => {
    const r = rows[i];
    const ed = await ruleEditor(r.permissions, r.actions, { guest: r.subject_type === 'guest', element: true, mine, mineActions: undefined });
    formDialog(t('acl.edit_title', { subject: subject(r) }), [ed.el, h('p', { class: 'ew-help' }, t('erights.edit_pending'))], t('common.apply'), async () => {
      const v = ed.value();
      if (!(v.permissions & 1)) throw new Error(t('erights.view_needed'));
      rows[i] = { ...r, permissions: v.permissions, actions: v.actions };
      update();
    });
  };

  const addRule = async () => {
    const type = select((['user', 'group', 'role', 'authenticated', 'guest'] as const).map((x) => ({ value: x, label: t(`acl.${x}`) })), 'user');
    const groupSel = select(groups.map((g) => ({ value: String(g.id), label: groupName(g) })));
    const roleSel = select(roles.map((o) => ({ value: String(o.id), label: o.name })));
    const user = userPicker({ label: t('acl.user') });
    const who = h('div');
    const show = () => who.replaceChildren(type.value === 'group' ? field(t('acl.group'), groupSel) : type.value === 'role' ? field(t('acl.role'), roleSel) : type.value === 'user' ? user.el : '');
    type.addEventListener('change', show);
    show();
    const ed = await ruleEditor(1, [], { element: true, mine });
    type.addEventListener('change', () => ed.setGuest(type.value === 'guest'));
    formDialog(t('erights.add'), [field(t('acl.subject_type'), type), who, ed.el, h('p', { class: 'ew-help' }, t('erights.edit_pending'))], t('acl.add'), async () => {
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
      if (!(v.permissions & 1)) throw new Error(t('erights.view_needed'));
      if (st === 'guest' && (v.permissions !== 1 || v.actions.length)) throw new Error(t('acl.guest_view_only'));
      const same = rows.find((x) => x.subject_type === st && x.subject_id === sid);
      if (same && !same.removed) throw new Error(t('instance.rule_exists'));
      if (same) {
        same.removed = false;
        same.permissions = v.permissions;
        same.actions = v.actions;
      } else {
        rows.push({ subject_type: st, subject_id: sid, name, permissions: v.permissions, actions: v.actions });
      }
      update();
    }, { wide: true });
  };

  // open access requests: answered with a rule on the page (at once)
  const reqHead = uid('ereq');
  const reqSection = requests.length ? h('section', { class: 'ew-access-requests', 'aria-labelledby': reqHead },
    h('h3', { id: reqHead }, t('access.open', { n: requests.length })),
    h('ul', { class: 'ew-plain-list' }, ...requests.map((r) => {
      const answer = async (grant: boolean, preset?: string) => {
        if (pageDirty()) { toast(t('settings.save_first'), 'error'); return; }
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

  draw();
  const el = h('div', null,
    h('p', { class: 'ew-help' }, t('erights.help')),
    reqSection,
    acl.hidden ? h('p', { class: 'ew-notice ew-notice--info', role: 'note' }, t('erights.hidden_note')) : null,
    settings,
    h('h3', { id: captionId }, t('erights.rules')),
    intro, actions, table, pending);
  return {
    el,
    dirty,
    save: async () => {
      // only the classification changed: the rules stay untouched
      const body: Record<string, unknown> = { classification: Number(cls.value) };
      if (rulesDirty()) {
        const kept = rows.filter((r) => !r.removed);
        body.rules = kept.map((r) => r.id ? { id: r.id, permissions: r.permissions, actions: r.actions }
          : r.from ? { from: r.from, permissions: r.permissions, actions: r.actions }
            : { subject_type: r.subject_type, subject_id: r.subject_id, permissions: r.permissions, actions: r.actions });
        // only the rules of the category, taken over as they are: the plain taking over
        if (kept.length && kept.every((r) => r.from && !isChanged(r)) && kept.length === acl.from_category.filter((r) => r.permissions & 1).length
          && Number(cls.value) === acl.classification) {
          await api.post(`elements/${id}/acl/adopt`);
          return;
        }
      }
      await api.put(`elements/${id}/acl`, body);
    },
  };
}

/** elementRightsNote tells people who may edit or give rights that a page
 * has rights of its own. */
export function elementRightsNote(el: { own_rules?: boolean; permissions?: string[] | null }): HTMLElement | null {
  if (!el.own_rules || !(el.permissions?.includes('edit') || el.permissions?.includes('grant'))) return null;
  return h('p', { class: 'ew-notice ew-notice--info', role: 'note' }, t('erights.note_rules'));
}
