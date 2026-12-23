// Category settings: one page with tabs (texts, appearance, transfer,
// permissions, history and rollback, placement, insights, tabs of plugins).
// The settings are one unit: Save and Cancel below every tab.
import { editorToolsField } from '../components/editorTools';
import { placementEditor, type DeferredPlacement } from '../components/placement';
import { shortOnlyBox, shortURLInput } from '../components/shorturl';
import { api } from '../core/api';
import { fmtDate, h, mount } from '../core/dom';
import { pick, pluginName, t } from '../core/i18n';
import { guardLeave, navigate, pageTitlePart, rerender, type RouteCtx } from '../core/router';
import { hasPerm, state } from '../core/state';
import { ruleEditor } from '../components/permissions';
import { type AuditEntry, type Category, type ElementSummary, type SpaceInfo, type Rule } from '../core/types';
import { toast } from '../core/announce';
import { button, checkbox, confirmDialog, errorText, field, formDialog, langFields, select, textInput } from '../components/ui';
import { tabs } from '../components/tabs';
import { permissionsSection, type SettingsSection } from './categoryRules';
import { breadcrumbs, can, canPart, ctx, invalidateTree, langName, lockControls, setContext, setParts, setSpace } from '../components/widgets';
import { errorPage, splitTags } from './content';
import { invalidatePlacements, listCategorySettingsTabs } from '../coreplugin';
import { switchesEditor } from '../components/switches';
import { appearanceSettings, insightsPanel, transferPanel } from './categoryPanels';
import { forgetFeatured, setShownCategory } from './category';
import { retentionSection } from './categoryRetention';
import { groupsPanel } from './categoryGroups';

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
  setParts(c.parts);
  setSpace(data.space ?? null);
  const title = pick(c.titles, state.lang, state.site.default_language);
  // tabs of plugins (e.g. properties) where they apply
  const extra = listCategorySettingsTabs().filter((x) => x.visible?.(c) ?? true);
  // retention and legal hold: part of the setup of the site (core.settings.manage)
  // each tab with the part of managing it needs (the parts of manage,
  // decision of the project owner, 03.12.2026); permissions: manage itself
  const ids = [...TABS.slice(0, 1), ...(appearanceAllowed() ? ['appearance'] : []), ...(transferAllowed(c) ? ['transfer'] : []),
    ...TABS.slice(1), ...(canPart('core.categories.members') && !c.site ? ['groups'] : []), ...(canPart('core.categories.look') ? ['placement'] : []), ...(can('manage') && !c.site ? ['features'] : []), ...(canPart('core.insights.view') ? ['insights'] : []),
    ...(hasPerm('core.settings.manage') ? ['retention'] : []), ...extra.map((x) => x.id)];
  const tabLabel = (tb: string) => extra.find((x) => x.id === tb)?.label() ?? t(`category.tab.${tb}`);
  const initial = Math.max(0, ids.indexOf(query.get('tab') ?? 'general'));
  // the settings are one unit (decision of the project owner, 03.12.2026):
  // the tabs only switch the view, changes in every tab stay until Save or
  // Cancel, which stand below every tab; a tab with changes says so
  const sections = new Map<string, SettingsSection>();
  const filled = new Set<string>();
  const panels = ids.map(() => h('div', { class: 'ew-tabpanel' }));
  const dirty = () => [...sections.values()].some((x) => x.dirty());
  const marks = () => ids.forEach((tb, i) => ui.setLabel(i, sections.get(tb)?.dirty() ? t('settings.tab_changed', { tab: tabLabel(tb) }) : tabLabel(tb)));
  const fill = async (i: number) => {
    const tb = ids[i];
    if (filled.has(tb)) return;
    filled.add(tb);
    const panel = panels[i];
    try {
      const sec = await renderTab(tb, panel, c, data, marks, dirty, extra);
      if (sec) sections.set(tb, sec);
    } catch (e) {
      panel.append(h('p', { role: 'alert' }, errorText(e)));
    }
  };
  const ui = tabs(t('category.settings'), ids.map((tb, i) => ({ label: tabLabel(tb), panel: panels[i] })), initial, (i) => {
    // the address names the tab, without drawing the page anew
    const q = new URLSearchParams(location.search);
    q.set('tab', ids[i]);
    window.history.replaceState(window.history.state, '', `${location.pathname}?${q}`);
    pageTitlePart(ids[i] === 'general' ? null : tabLabel(ids[i]));
    void fill(i);
  });
  const alert = h('div', { class: 'ew-form-alert', role: 'alert', tabindex: '-1' });
  const showError = (msg: string) => {
    alert.textContent = msg;
    alert.scrollIntoView({ block: 'nearest' });
    alert.focus();
  };
  let saving = false;
  const saveAll = async () => {
    if (saving) return;
    alert.textContent = '';
    const todo = ids.filter((tb) => sections.get(tb)?.dirty());
    if (!todo.length) {
      toast(t('settings.nothing_changed'));
      return;
    }
    saving = true;
    save.disabled = true;
    try {
      // one part after the other; on an error that tab is shown with the
      // message, the parts saved before show their saved state again and
      // the parts not saved yet keep their changes
      const done: string[] = [];
      for (const tb of todo) {
        try {
          await sections.get(tb)!.save();
          done.push(tb);
        } catch (e) {
          for (const d of done) {
            const i = ids.indexOf(d);
            sections.delete(d);
            filled.delete(d);
            panels[i].replaceChildren();
            await fill(i);
          }
          ui.choose(ids.indexOf(tb));
          showError(t('settings.save_failed', { tab: tabLabel(tb), error: errorText(e) }));
          marks();
          return;
        }
      }
      invalidateTree();
      toast(t('common.saved'));
      navigate(location.pathname + location.search, { replace: true, force: true });
    } finally {
      saving = false;
      save.disabled = false;
    }
  };
  const save = button(t('common.save'), () => void saveAll(), { variant: 'primary' });
  const cancel = button(t('common.cancel'), async () => {
    if (dirty() && !(await confirmDialog(t('settings.discard_confirm'), t('settings.discard'), true))) return;
    navigate(`/c/${c.id}`, { force: true });
  });
  const root = h('div', { class: 'ew-settings' }, ...ui.nodes,
    h('div', { class: 'ew-settings-actions' }, alert, h('div', { class: 'ew-form-actions' }, save, cancel)));
  // changes typed anywhere mark their tab; Enter in a form saves the whole unit
  root.addEventListener('input', marks);
  root.addEventListener('change', marks);
  // removing a row (a shortcut) changes no field: look after every click
  root.addEventListener('click', () => queueMicrotask(marks));
  root.addEventListener('submit', (ev) => {
    if (!(ev.target as HTMLElement).closest('.ew-settings-unit')) return;
    ev.preventDefault();
    void saveAll();
  });
  // a link to another tab of these settings only switches the tab
  root.addEventListener('click', (ev) => {
    const a = (ev.target as HTMLElement).closest('a');
    if (!a || ev.defaultPrevented || ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) return;
    const u = new URL(a.href, location.href);
    if (u.origin !== location.origin || u.pathname !== location.pathname) return;
    const i = ids.indexOf(u.searchParams.get('tab') ?? 'general');
    if (i < 0) return;
    ev.preventDefault();
    ui.choose(i, true);
  }, true);
  mount(main,
    breadcrumbs([{ title: t('nav.home'), href: '/' }, { title, href: `/c/${c.id}` }, { title: t('category.settings') }]),
    h('h1', null, t('category.settings_title', { title })),
    root);
  guardLeave(dirty, () => confirmDialog(t('settings.leave_confirm'), t('settings.discard'), true));
}

const appearanceAllowed = () => canPart('core.categories.look') || canPart('core.categories.policy');
// export: the part export; import below: arranging (the categories are created like by hand)
const transferAllowed = (c: Category) => c.site ? can('manage') : canPart('core.export.category') || canPart('core.categories.content');
const generalAllowed = () => ['core.categories.settings', 'core.categories.look', 'core.categories.policy', 'core.categories.archive'].some(canPart);

/** renderTab fills the panel of one tab; a tab that changes settings
 * returns its part of the unit (saved with the button Save). */
async function renderTab(tab: string, panel: HTMLElement, c: Category, data: CategoryResponse, changed: () => void, pageDirty: () => boolean,
  extra: ReturnType<typeof listCategorySettingsTabs>): Promise<SettingsSection | null> {
  if (tab === 'general') return general(panel, c, pageDirty);
  if (tab === 'appearance' && appearanceAllowed()) return appearanceSettings(panel, c, data.breadcrumbs);
  if (tab === 'transfer' && transferAllowed(c)) transferPanel(panel, c);
  if (tab === 'insights' && canPart('core.insights.view')) await insightsPanel(panel, c);
  if (tab === 'groups' && canPart('core.categories.members') && !c.site) await groupsPanel(panel, c);
  // comments and reactions here and below: as above, on or off (decision
  // of the project owner, 22.12.2026)
  if (tab === 'features' && can('manage') && !c.site) {
    const ed = await switchesEditor({ category: c.id, kind: 'category' });
    if (!ed) return null;
    panel.append(h('p', { class: 'ew-help' }, t('switch.category_help')), ed.el);
    return { dirty: ed.dirty, save: () => ed.saveTo(c.id) };
  }
  // where the building blocks appear in this category and below
  // the category Website is the general level: its placement is the one of
  // the whole website, for the template of the website (decision of the
  // project owner, 02.12.2026); the dashboard has its own page
  if (tab === 'placement' && canPart('core.categories.look')) {
    let ed: DeferredPlacement;
    if (c.site) {
      ed = await placementEditor('site', '', { schematic: true, kinds: ['site', 'element'], deferSave: true });
      panel.append(h('p', { class: 'ew-help' }, t('site.placement_help')), ed);
    } else {
      // the start page of this category (its default elements are offered)
      // and, on request, its pages and subcategories
      setShownCategory({ category: c, elements: data.elements, subs: [] });
      invalidatePlacements();
      ed = await placementEditor('category', String(c.id), { schematic: true, deferSave: true });
      panel.append(h('p', { class: 'ew-help' }, t('category.arrange_help')), ed);
    }
    return {
      dirty: () => ed.changed?.() ?? false,
      save: async () => {
        await ed.saveTo!(c.site ? '' : String(c.id));
        if (!c.site) forgetFeatured();
      },
    };
  }
  if (tab === 'permissions') return permissionsSection(panel, c, changed, pageDirty);
  if (tab === 'retention' && hasPerm('core.settings.manage')) return retentionSection(panel, c);
  if (tab === 'history') await history(panel, c);
  const x = extra.find((e) => e.id === tab);
  if (x) return (await x.render(panel, c)) ?? null;
  return null;
}

/** The tab General: texts, address, visibility, template, toolbar,
 * classification and file protection (formerly also the dialog "Edit"). */
function general(panel: HTMLElement, c: Category, pageDirty: () => boolean): SettingsSection | null {
  if (!generalAllowed()) {
    panel.append(h('p', null, t('error.forbidden')));
    return null;
  }
  // which groups of fields the user may change (the server checks each)
  const mayText = canPart('core.categories.settings');
  const mayLook = canPart('core.categories.look');
  const mayPolicy = canPart('core.categories.policy');
  // the category Website is never archived
  if (!c.site && canPart('core.categories.archive')) panel.append(archiveSection(c, pageDirty));
  if (c.archived) return null; // read-only: texts and settings stay as they are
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
  const orig = select(state.site.languages.map((l) => ({ value: l, label: langName(l) })), c.original_lang || state.site.default_language);
  const origField = state.site.languages.length > 1 ? field(t('translation.original_lang'), orig, { help: t('translation.original_lang_help') }) : null;
  const tagsField = field(t('common.tags'), tags, { help: t('common.tags_help') });
  const shortField = field(t('shorturl.label'), short, { help: t('shorturl.help', { origin: location.origin }) });
  const feedField = field(t('feed.setting'), feed, { help: t('feed.setting_help') });
  const tplField = field(t('category.template'), tpl, { help: t('category.template_help') });
  const clsField = field(t('class.label'), cls, { help: t('class.help') });
  const wmField = field(t('protect.wm'), wm, { help: t('protect.wm_help') });
  const dlField = field(t('protect.dl'), dl, { help: t('protect.dl_help') });
  const textEls = [titles.el, descs.el, origField, tagsField, shortField, only.el, hidden.el, feedField];
  const policyEls = [tools.el, clsField, wmField, dlField];
  const locked = !mayText || !mayLook || !mayPolicy;
  const form = h('form', { class: 'ew-form ew-settings-unit', novalidate: true },
    locked ? h('p', { class: 'ew-help' }, t('category.parts_locked')) : null,
    titles.el, descs.el, origField, tagsField, shortField, only.el, hidden.el,
    // the start page: its default elements are placements (decision of the project owner, 30.11.2026)
    h('p', { class: 'ew-help' }, t('category.start_page_help'), ' ', h('a', { href: `/c/${c.id}/settings?tab=placement` }, t('category.tab.placement'))),
    feedField, tplField, ...policyEls);
  if (!mayText) lockControls(...textEls);
  if (!mayLook) lockControls(tplField);
  if (!mayPolicy) lockControls(...policyEls);
  // only the groups the user may change are sent: each needs its part
  const payload = () => ({
    ...(mayText ? { titles: titles.get(), descriptions: descs.get(), tags: splitTags(tags.value), short_url: short.value, short_only: only.input.checked,
      hidden: hidden.input.checked, feed: feed.value, original_lang: orig.value } : {}),
    ...(mayLook ? { template: tpl.value } : {}),
    ...(mayPolicy ? { editor_tools: tools.get(), classification: Number(cls.value), watermark: wm.value, downloads: dl.value } : {}),
  });
  const initial = JSON.stringify(payload());
  panel.append(form);
  return {
    // a choice that cannot be saved (no toolbar button) counts as a change: Save says why
    dirty: () => { try { return JSON.stringify(payload()) !== initial; } catch { return true; } },
    save: async () => {
      const saved = await api.put<Category>(`categories/${c.id}`, payload());
      c.template = saved.template;
      ctx.template = saved.effective_template ?? '';
      document.dispatchEvent(new CustomEvent('ewiki:template'));
    },
  };
}


/** Archive (read-only, out of navigation and search) or restore. */
function archiveSection(c: Category, pageDirty: () => boolean): HTMLElement {
  const sec = h('section', { class: 'ew-section', 'aria-labelledby': 'ew-archive-h' }, h('h2', { id: 'ew-archive-h' }, t('archive.title')));
  if (c.archived && !c.archived_at) {
    sec.append(h('p', null, t('archive.above')));
    return sec;
  }
  const on = !c.archived_at;
  sec.append(h('p', null, on ? t('archive.help') : t('archive.restore_help')),
    button(on ? t('archive.archive') : t('archive.restore'), async () => {
      // an action of its own, saved at once: not while settings wait
      if (pageDirty()) { toast(t('settings.save_first'), 'error'); return; }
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

