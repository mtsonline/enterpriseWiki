// Category settings: texts, default page, permissions, history and rollback.
import { editorToolsField } from '../components/editorTools';
import { personName } from '../components/person';
import { placementEditor } from '../components/placement';
import { shortOnlyBox, shortURLInput } from '../components/shorturl';
import { api } from '../core/api';
import { fmtDate, h, mount } from '../core/dom';
import { pick, pluginName, t } from '../core/i18n';
import { navigate, pageTitlePart, rerender, type RouteCtx } from '../core/router';
import { state } from '../core/state';
import { loadCatalog, ruleEditor, summary, type PermDef } from '../components/permissions';
import { type AuditEntry, type Category, type ElementSummary, type Group, type SpaceInfo, type Role, type Rule } from '../core/types';
import { toast } from '../core/announce';
import { button, checkbox, confirmDialog, errorText, field, formDialog, langFields, select, textInput } from '../components/ui';
import { transferRuleDialog, userPicker } from '../components/subjects';
import { breadcrumbs, can, ctx, invalidateTree, setContext, setSpace } from '../components/widgets';
import { errorPage, splitTags } from './content';
import { invalidatePlacements, listCategorySettingsTabs } from '../coreplugin';
import { appearanceSettings, insightsPanel, transferPanel } from './categoryPanels';
import { forgetFeatured, setShownCategory } from './category';

interface CategoryResponse { category: Category; breadcrumbs: Category[]; elements: ElementSummary[]; space?: SpaceInfo | null }

const TABS = ['general', 'permissions', 'history'] as const;

export async function categorySettingsView({ params, query, main }: RouteCtx): Promise<void> {
  const id = Number(params.id);
  let data: CategoryResponse;
  try {
    data = await api.get<CategoryResponse>(`categories/${id}`);
  } catch (e) {
    errorPage(main, e);
    return;
  }
  const c = data.category;
  setContext(c.id, c.path, c.permissions, c.effective_template);
  setSpace(data.space ?? null);
  const title = pick(c.titles, state.lang, state.site.default_language);
  // tabs of plugins (e.g. properties) where they apply
  const extra = listCategorySettingsTabs().filter((x) => x.visible?.(c) ?? true);
  const ids = [...TABS.slice(0, 1), ...(can('manage') ? ['appearance', 'transfer'] : []), ...TABS.slice(1), ...(can('manage') ? ['placement', 'insights'] : []), ...extra.map((x) => x.id)];
  const tabLabel = (id: string) => extra.find((x) => x.id === id)?.label() ?? t(`category.tab.${id}`);
  const tab = ids.includes(query.get('tab') ?? '') ? query.get('tab')! : 'general';
  const panel = h('div', { class: 'ew-tabpanel', id: 'ew-tabpanel', role: 'region', 'aria-label': tabLabel(tab) });
  mount(main,
    breadcrumbs([{ title: t('nav.home'), href: '/' }, { title, href: `/c/${c.id}` }, { title: t('category.settings') }]),
    h('h1', null, t('category.settings_title', { title })),
    h('nav', { class: 'ew-tabs', 'aria-label': t('category.settings') },
      h('ul', null, ...ids.map((tb) => h('li', null, h('a', { href: `/c/${c.id}/settings?tab=${tb}`, 'aria-current': tb === tab ? 'page' : undefined }, tabLabel(tb)))))),
    panel);
  pageTitlePart(tab === 'general' ? null : tabLabel(tab));
  if (tab === 'general') general(panel, c, data.elements);
  if (tab === 'appearance' && can('manage')) await appearanceSettings(panel, c, data.breadcrumbs);
  if (tab === 'transfer' && can('manage')) transferPanel(panel, c);
  if (tab === 'insights' && can('manage')) await insightsPanel(panel, c);
  // where the building blocks appear in this category and below
  // the category Website is the general level: its placement is the one of
  // the whole website, for the template of the website (decision of the
  // project owner, 02.12.2026); the dashboard has its own page
  if (tab === 'placement' && can('manage') && c.site) {
    panel.append(h('p', { class: 'ew-help' }, t('site.placement_help')),
      await placementEditor('site', '', { schematic: true, kinds: ['site', 'element'] }));
  }
  if (tab === 'placement' && can('manage') && !c.site) {
    // the start page of this category (its default elements are offered)
    // and, on request, its pages and subcategories
    setShownCategory({ category: c, elements: data.elements, subs: [] });
    invalidatePlacements();
    panel.append(h('p', { class: 'ew-help' }, t('category.arrange_help')),
      await placementEditor('category', String(c.id), { schematic: true, onSaved: forgetFeatured }));
  }
  if (tab === 'permissions') await permissions(panel, c);
  if (tab === 'history') await history(panel, c);
  const x = extra.find((e) => e.id === tab);
  if (x) {
    try { await x.render(panel, c); } catch (e) { panel.append(h('p', { role: 'alert' }, errorText(e))); }
  }
}

function general(panel: HTMLElement, c: Category, elements: ElementSummary[]): void {
  if (!can('manage')) {
    panel.append(h('p', null, t('error.forbidden')));
    return;
  }
  // the category Website is never archived
  if (!c.site) panel.append(archiveSection(c));
  if (c.archived) return; // read-only: texts and settings stay as they are
  const titles = langFields(t('common.title'), c.titles, { required: true });
  const descs = langFields(t('common.description'), c.descriptions, { multiline: true });
  const tags = textInput({ value: c.tags.join(', ') });
  const short = shortURLInput(c.short_url);
  const only = shortOnlyBox(!!c.short_only);
  const hidden = checkbox(t('category.hidden'), !!c.hidden, { help: c.site ? t('site.hidden_help') : t('category.hidden_help') });
  // the category Website stays beside the tree
  if (c.site) hidden.input.disabled = true;
  const feed = select(['off', 'on', 'recursive'].map((v) => ({ value: v, label: t(`feed.setting_${v}`) })), c.feed ?? 'off');
  // classification: as above or a level (only a stricter one than above has an effect)
  const eff = c.effective_classification ?? 0;
  const cls = select([{ value: '-1', label: c.classification == null ? t('class.inherit', { level: t(`class.level.${eff}`) }) : t('class.inherit_plain') },
    ...[0, 1, 2, 3].map((l) => ({ value: String(l), label: t(`class.level.${l}`) }))], c.classification == null ? '-1' : String(c.classification));
  // files of confidential content: watermark and downloads (the original is always available as choice)
  const wm = select([{ value: '', label: t('protect.inherit') }, { value: 'auto', label: t('protect.wm_auto') }, { value: 'off', label: t('protect.wm_off') }], c.watermark ?? '');
  const dl = select([{ value: '', label: t('protect.inherit') }, { value: 'auto', label: t('protect.dl_auto') }, { value: 'allow', label: t('protect.dl_allow') }], c.downloads ?? '');
  // website template: inherited ('' = from above or the site template) or one of the active templates
  const tpls = state.site.templates ?? [];
  const tplName = (id: string) => pluginName(id, tpls.find((x) => x.id === id)?.name ?? id);
  const inherited = c.template ? '' : (c.effective_template || state.site.template);
  const tpl = select([{ value: '', label: inherited ? t('category.template_inherit_named', { name: tplName(inherited) }) : t('category.template_inherit') },
    ...tpls.map((x) => ({ value: x.id, label: tplName(x.id) + (x.id === state.site.template ? ` (${t('category.template_site')})` : '') })),
    ...(c.template && !tpls.some((x) => x.id === c.template) ? [{ value: c.template, label: t('category.template_inactive', { name: c.template }) }] : [])], c.template ?? '');
  // buttons of the formatting toolbar here and below (inherited from above or the site)
  // (what applies above is only known while this category inherits)
  const parentTools = c.editor_tools ? undefined : (c.effective_editor_tools ?? state.site.editor_tools ?? ['*']);
  const tools = editorToolsField(c.editor_tools, { inherit: true, inherited: parentTools });
  const alert = h('div', { class: 'ew-form-alert', role: 'alert' });
  const form = h('form', { class: 'ew-form', novalidate: true }, alert, titles.el, descs.el,
    field(t('common.tags'), tags, { help: t('common.tags_help') }),
    field(t('shorturl.label'), short, { help: t('shorturl.help', { origin: location.origin }) }), only.el, hidden.el,
    // the start page: its default elements are placements (decision of the project owner, 30.11.2026)
    h('p', { class: 'ew-help' }, t('category.start_page_help'), ' ', h('a', { href: `/c/${c.id}/settings?tab=placement` }, t('category.tab.placement'))),
    field(t('feed.setting'), feed, { help: t('feed.setting_help') }),
    field(t('category.template'), tpl, { help: t('category.template_help') }),
    tools.el,
    field(t('class.label'), cls, { help: t('class.help') }),
    field(t('protect.wm'), wm, { help: t('protect.wm_help') }),
    field(t('protect.dl'), dl, { help: t('protect.dl_help') }),
    h('div', { class: 'ew-form-actions' }, button(t('common.save'), () => undefined, { type: 'submit', variant: 'primary' })));
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    alert.textContent = '';
    try {
      const saved = await api.put<Category>(`categories/${c.id}`, { titles: titles.get(), descriptions: descs.get(), tags: splitTags(tags.value), short_url: short.value, short_only: only.input.checked, hidden: hidden.input.checked, feed: feed.value, template: tpl.value, editor_tools: tools.get(), classification: Number(cls.value), watermark: wm.value, downloads: dl.value });
      invalidateTree();
      c.template = saved.template;
      ctx.template = saved.effective_template ?? '';
      document.dispatchEvent(new CustomEvent('ewiki:template'));
      toast(t('common.saved'));
    } catch (e) {
      alert.textContent = errorText(e);
    }
  });
  panel.append(form);
}


/** Archive (read-only, out of navigation and search) or restore. */
function archiveSection(c: Category): HTMLElement {
  const sec = h('section', { class: 'ew-section', 'aria-labelledby': 'ew-archive-h' }, h('h2', { id: 'ew-archive-h' }, t('archive.title')));
  if (c.archived && !c.archived_at) {
    sec.append(h('p', null, t('archive.above')));
    return sec;
  }
  const on = !c.archived_at;
  sec.append(h('p', null, on ? t('archive.help') : t('archive.restore_help')),
    button(on ? t('archive.archive') : t('archive.restore'), async () => {
      if (on && !(await confirmDialog(t('archive.confirm'), t('archive.archive')))) return;
      try {
        await api.post(`categories/${c.id}/archive`, { archived: on });
        invalidateTree();
        toast(on ? t('archive.done') : t('archive.restored'));
        void rerender();
      } catch (e) {
        toast(errorText(e));
      }
    }, { variant: on ? 'secondary' : 'primary' }));
  return sec;
}

async function permissions(panel: HTMLElement, c: Category): Promise<void> {
  if (!can('manage')) {
    panel.append(h('p', null, t('error.forbidden')));
    return;
  }
  let acl: { own: Rule[]; inherited: Rule[]; users?: Record<string, { handle: string; display_name: string }> };
  let groups: Group[] = [];
  let roles: Role[] = [];
  let defs: PermDef[] = [];
  try {
    let catalog;
    [acl, groups, roles, catalog] = await Promise.all([api.get<typeof acl>(`categories/${c.id}/acl`), api.get<Group[]>('groups'), api.get<Role[]>('roles'), loadCatalog()]);
    defs = catalog.permissions;
  } catch (e) {
    panel.append(h('p', { role: 'alert' }, errorText(e)));
    return;
  }
  const users = new Map<number, string>(Object.entries(acl.users ?? {}).map(([id, u]) => [Number(id), u.display_name ? `${u.display_name} (${u.handle})` : u.handle]));
  const subject = (r: Rule): string => {
    switch (r.subject_type) {
      case 'guest': return t('acl.guest');
      case 'authenticated': return t('acl.authenticated');
      case 'group': return `${t('acl.group')}: ${groups.find((g) => g.id === r.subject_id)?.name ?? r.subject_id}`;
      case 'role': return `${t('acl.role')}: ${roles.find((x) => x.id === r.subject_id)?.name ?? r.subject_id}`;
      default: return `${t('acl.user')}: ${users.get(r.subject_id!) ?? '#' + r.subject_id}`;
    }
  };
  const grantor = (r: Rule): string => r.grantor_gone ? t('acl.grantor_gone') : r.granted_by == null ? t('acl.grantor_system') : users.get(r.granted_by) ?? `#${r.granted_by}`;
  const table = (rules: Rule[], own: boolean, caption: string) => h('table', { class: 'ew-table' },
    h('caption', null, caption),
    h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('acl.subject')), h('th', { scope: 'col' }, t('acl.permissions')), h('th', { scope: 'col' }, t('acl.granted_by')),
      own ? h('th', { scope: 'col' }, h('span', { class: 'sr-only' }, t('common.actions'))) : h('th', { scope: 'col' }, t('acl.from')))),
    h('tbody', null, ...(rules.length ? rules.map((r) => h('tr', null,
      h('th', { scope: 'row' }, subject(r)),
      // a rule never gives more than its grantor has here: say so when it gives less
      h('td', null, summary(r.permissions, r.actions ?? [], defs),
        r.limited ? h('p', { class: 'ew-help ew-rule-limited' }, r.effective ? t('acl.limited', { perms: summary(r.effective, r.effective_actions ?? [], defs), grantor: grantor(r) })
          : t('acl.limited_none', { grantor: grantor(r) })) : null),
      h('td', null, grantor(r)),
      own ? h('td', { class: 'ew-actions' }, button(t('common.edit'), () => void editRuleDialog(r, subject(r)), { variant: 'link', ariaLabel: t('acl.edit_rule', { subject: subject(r) }) }),
        // a rule that lets someone manage can go to someone else
        r.permissions & 16 ? button(t('acl.transfer'), () => void transferRuleDialog('category', r.id, subject(r), () => navigate(location.pathname + location.search, { replace: true })), { variant: 'link', ariaLabel: t('acl.transfer_rule', { subject: subject(r) }) }) : null,
        button(t('common.remove'), async () => {
        if (!(await confirmDialog(t('acl.remove_confirm', { subject: subject(r) }), t('common.remove'), true))) return;
        try {
          await api.del(`acl/${r.id}`);
          toast(t('acl.removed'));
          navigate(location.pathname + location.search, { replace: true });
        } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'link', ariaLabel: t('acl.remove_rule', { subject: subject(r) }) }))
        : h('td', null, h('a', { href: `/c/${r.category_id}/settings?tab=permissions` }, `#${r.category_id}`)))) : [h('tr', null, h('td', { colspan: '4' }, t('acl.none')))])));
  // own rules replace the inherited ones: say which apply, and offer to take
  // them over to restrict them here
  const site = c.id === 0;
  const adopt = !site && !acl.own.length && acl.inherited.some((r) => r.category_id !== 0) ? button(t('acl.adopt'), async () => {
    try {
      await api.post(`categories/${c.id}/acl/adopt`);
      toast(t('acl.adopted'));
      navigate(location.pathname + location.search, { replace: true });
    } catch (e) { toast(errorText(e), 'error'); }
  }, { variant: 'secondary' }) : null;
  panel.append(
    h('p', null, t('acl.help')),
    // the category Website: administrator permissions that apply everywhere
    h('p', { class: 'ew-notice ew-notice--info', role: 'note' }, t(site ? 'site.rules_note' : acl.own.length ? 'acl.own_replace' : 'acl.from_above')),
    (await accessRequests(c)) ?? '',
    h('div', { class: 'ew-actions' }, button(t('acl.add'), () => void addRuleDialog(c, groups, roles), { variant: 'primary' }), adopt),
    table(acl.own, true, t('acl.own_rules')),
    table(acl.inherited, false, t('acl.inherited_rules')));
}

/** Open access requests: grant (a permission rule for the person) or decline. */
async function accessRequests(c: Category): Promise<HTMLElement | null> {
  let list: { id: number; user: string; user_id?: number; message: string; created_at: string }[] = [];
  try { list = await api.get<typeof list>(`categories/${c.id}/access-requests`); } catch { return null; }
  if (!list.length) return null;
  const sec = h('section', { class: 'ew-section ew-access-requests', 'aria-labelledby': 'ew-ar-h' }, h('h2', { id: 'ew-ar-h' }, t('access.open', { n: list.length })));
  const ul = h('ul', { class: 'ew-plain-list' });
  for (const r of list) {
    const answer = async (grant: boolean, preset?: string) => {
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

/** editRuleDialog changes the permissions of a rule. */
export async function editRuleDialog(r: Rule, subjectName: string, done?: () => void): Promise<void> {
  const ed = await ruleEditor(r.permissions, r.actions ?? [], { guest: r.subject_type === 'guest' });
  formDialog(t('acl.edit_title', { subject: subjectName }), [ed.el, h('p', { class: 'ew-help' }, t('acl.edit_grantor'))], t('common.save'), async () => {
    const v = ed.value();
    if (!v.permissions && !v.actions.length) throw new Error(t('acl.choose_perm'));
    await api.put(`acl/${r.id}`, v);
    toast(t('common.saved'));
    if (done) done(); else navigate(location.pathname + location.search, { replace: true });
  });
}

async function addRuleDialog(c: Category, groups: Group[], roles: Role[]): Promise<void> {
  // on the category Website never for everybody (the server refuses it too)
  const site = c.id === 0;
  const type = select((site ? ['group', 'role', 'user'] : ['group', 'role', 'user', 'authenticated', 'guest']).map((x) => ({ value: x, label: t(`acl.${x}`) })), 'group');
  const groupSel = select(groups.map((g) => ({ value: String(g.id), label: g.name })));
  const roleSel = select(roles.map((r) => ({ value: String(r.id), label: r.name })));
  const user = userPicker({ label: t('acl.user'), help: t('acl.user_help') });
  const subjectWrap = h('div');
  const showSubject = () => {
    subjectWrap.replaceChildren(
      type.value === 'group' ? field(t('acl.group'), groupSel) : type.value === 'role' ? field(t('acl.role'), roleSel)
        : type.value === 'user' ? user.el : h('span'));
  };
  type.addEventListener('change', showSubject);
  showSubject();
  const ed = await ruleEditor(1, []);
  type.addEventListener('change', () => ed.setGuest(type.value === 'guest'));
  formDialog(t('acl.add'), [field(t('acl.subject_type'), type, site ? { help: t('acl.site_everybody') } : undefined), subjectWrap, ed.el], t('acl.add'), async () => {
    let subjectId: number | null = null;
    if (type.value === 'group') subjectId = Number(groupSel.value);
    if (type.value === 'role') subjectId = Number(roleSel.value);
    if (type.value === 'user') {
      subjectId = user.value()[0] ?? null;
      if (!subjectId) throw new Error(t('acl.user_not_found'));
    }
    const v = ed.value();
    if (!v.permissions && !v.actions.length) throw new Error(t('acl.choose_perm'));
    if (type.value === 'guest' && (v.permissions & ~1 || v.actions.length)) throw new Error(t('acl.guest_view_only'));
    await api.post(`categories/${c.id}/acl`, { subject_type: type.value, subject_id: subjectId, ...v });
    toast(t('acl.added'));
    navigate(location.pathname + location.search, { replace: true });
  });
}

async function history(panel: HTMLElement, c: Category): Promise<void> {
  let entries: AuditEntry[];
  try {
    entries = await api.get<AuditEntry[]>(`categories/${c.id}/history`);
  } catch (e) {
    panel.append(h('p', { role: 'alert' }, errorText(e)));
    return;
  }
  if (can('edit') && can('delete')) {
    const at = h('input', { type: 'datetime-local', class: 'ew-input', required: true });
    const rec = checkbox(t('rollback.recursive'), true, { help: t('rollback.recursive_help') });
    // the structure is the subcategories: only together with them
    const struct = checkbox(t('rollback.structure'), false, { help: t('rollback.structure_help') });
    const syncStruct = () => {
      struct.input.disabled = !rec.input.checked;
      if (!rec.input.checked) struct.input.checked = false;
    };
    rec.input.addEventListener('change', syncStruct);
    syncStruct();
    const alert = h('div', { class: 'ew-form-alert', role: 'alert' });
    const form = h('form', { class: 'ew-form ew-panel', novalidate: true },
      h('h2', null, t('rollback.title')), h('p', null, t('rollback.help')), alert,
      field(t('rollback.at'), at, { required: true }), rec.el, struct.el,
      h('div', { class: 'ew-form-actions' }, button(t('rollback.submit'), () => undefined, { type: 'submit', variant: 'danger' })));
    form.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      alert.textContent = '';
      if (!at.value) {
        alert.textContent = t('error.required');
        at.focus();
        return;
      }
      const when = new Date(at.value);
      if (!(await confirmDialog(t('rollback.confirm', { date: fmtDate(when.toISOString(), state.lang) }), t('rollback.submit'), true))) return;
      try {
        const res = await api.post<{ categories: number; revisions: number; trashed: number; moved: number; categories_trashed: number }>(`categories/${c.id}/rollback`,
          { at: when.toISOString(), recursive: rec.input.checked, structure: struct.input.checked });
        toast(struct.input.checked
          ? t('rollback.done_structure', { categories: res.categories, revisions: res.revisions, trashed: res.trashed, moved: res.moved, categories_trashed: res.categories_trashed })
          : t('rollback.done', { categories: res.categories, revisions: res.revisions, trashed: res.trashed }));
        if (struct.input.checked) invalidateTree();
        navigate(location.pathname + location.search, { replace: true });
      } catch (e) {
        alert.textContent = errorText(e);
      }
    });
    panel.append(form);
  }
  panel.append(h('h2', null, t('category.history')), h('table', { class: 'ew-table' },
    h('caption', { class: 'sr-only' }, t('category.history')),
    h('thead', null, h('tr', null, ...[t('common.date'), t('common.author'), t('audit.action'), t('audit.object')].map((x) => h('th', { scope: 'col' }, x)))),
    h('tbody', null, ...entries.map((e) => h('tr', null,
      h('td', null, fmtDate(e.at, state.lang)), h('td', null, e.actor), h('td', null, t(`audit.${e.action}`) === `audit.${e.action}` ? e.action : t(`audit.${e.action}`)),
      h('td', null, e.entity_type === 'element' && e.entity_id ? h('a', { href: `/e/${e.entity_id}/history` }, `${t('audit.element')} #${e.entity_id}`) : `${t('audit.category')} #${e.entity_id}`))))));
}

