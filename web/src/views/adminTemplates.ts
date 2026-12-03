// Administration → Templates in two views, each with tabs:
//
//   - the overview (/app/admin/templates) with what is the same for all
//     templates: the cards, own fonts, the import and the trash;
//   - the edit view of one template (/app/admin/templates?edit=ID) with its
//     settings, its positions and placements and, where the template can be
//     changed, the designer.
//
// The overview shows every template as a card with its schematic for the
// device chosen (desktop, tablet, phone upright and sideways), which
// template the site uses and how many categories choose each one; "Edit"
// on a card opens the edit view. Plugins add tabs to either view and
// buttons on the cards. The tab chosen is part of the address (?tab=…), so
// a link opens the same tab again; going from one view to the other is a
// step in the history, so "back" returns to the overview.
import { api, qs } from '../core/api';
import { h, uid } from '../core/dom';
import { pick, t } from '../core/i18n';
import { toast } from '../core/announce';
import { guardLeave, navigate, pageTitlePart } from '../core/router';
import { hasPerm, state } from '../core/state';
import { slotLabel, listTemplateCardSources, listTemplateTabs, listTemplates, placeableBlocks, positionLabel, resolveTemplate, setTriedTemplate, templateLabel, triedTemplate, type TemplateCardInfo, type TemplateTab, type TemplateTabContext, type TemplateUnitPart } from '../coreplugin';
import { button, confirmDialog, errorText } from '../components/ui';
import { tabs as tabsOf } from '../components/tabs';
import { categorySelect } from '../components/pickers';
import { placementEditor } from '../components/placement';
import { settingsTab } from './templateSettings';
import { currentDevice, deviceSwitch, schematic } from '../components/templateSchema';
import type { Device } from '../core/templateSchema';

interface Tab { id: string; label: string; render: (panel: HTMLElement, ctx: TemplateTabContext) => Promise<void> | void }

/** Whether the person may open Administration → Templates. */
export function mayOpenTemplates(): boolean {
  return hasPerm('core.settings.manage') || hasPerm('core.template.design');
}

/** The templates that build a page (the preview of the designer is none of them). */
function pageTemplates(): string[] {
  return listTemplates().filter((x) => (x.layout || x.extends) && x.id !== 'core.template/preview').map((x) => x.id);
}

const ADDRESS = '/app/admin/templates';
/** The address of the edit view of a template, on one of its tabs. */
export function editAddress(template: string, tab?: string): string {
  const q = new URLSearchParams({ edit: template });
  if (tab) q.set('tab', tab);
  return `${ADDRESS}?${q}`;
}

/** The tabs a plugin added to one of the views, for this person. */
const pluginTabs = (scope: 'all' | 'template'): TemplateTab[] =>
  listTemplateTabs().filter((x) => (x.scope ?? 'all') === scope && (!x.permission || hasPerm(x.permission)));

/** The tabs of the edit view of one template: settings and positions (for
 * those who manage the settings of the site), then the tabs of plugins
 * that are available for this template. */
async function editTabs(template: string): Promise<Tab[]> {
  const own: Tab[] = hasPerm('core.settings.manage') ? [
    { id: 'settings', label: t('sitetpl.tab_settings'), render: settingsTab },
    { id: 'positions', label: t('sitetpl.tab_positions'), render: positionsTab },
    { id: 'placements', label: t('sitetpl.tab_placements'), render: placementsTab },
  ] : [];
  const extra = pluginTabs('template');
  const there = await Promise.all(extra.map(async (x) => { try { return !x.available || await x.available(template); } catch { return false; } }));
  return [...own, ...extra.filter((_, i) => there[i]).map((x) => ({ id: x.id, label: x.label(), render: x.render }))];
}

/** Whether the person can open the edit view of a template at all. */
async function mayEdit(template: string): Promise<boolean> {
  return (await editTabs(template)).length > 0;
}

/** The page: the overview or, with ?edit=ID, the edit view of one template. */
export async function templatesAdmin(panel: HTMLElement, query: URLSearchParams): Promise<void> {
  const ids = pageTemplates();
  let edit = query.get('edit') ?? '';
  // earlier addresses of the settings and positions (?tab=settings&t=ID)
  // lead to the edit view of that template, or of the site's template
  const tab = query.get('tab') ?? '';
  if (!edit && (tab === 'settings' || tab === 'positions' || tab === 'placements')) {
    const tpl = query.get('t') ?? '';
    edit = ids.includes(tpl) ? tpl : state.site.template;
    history.replaceState(history.state, '', editAddress(edit, tab));
  }
  // the check of the tab shown before another view opens
  let mayLeave: () => Promise<boolean> = async () => true;
  const go = (to: string) => void (async () => { if (await mayLeave()) navigate(to); })();
  const ctxBase = {
    edit: (template: string, to?: string) => go(editAddress(template, to)),
    overview: () => go(ADDRESS),
    guard: (f: () => Promise<boolean>) => { mayLeave = f; },
    leaving: () => mayLeave(),
    reset: () => { mayLeave = async () => true; },
  };
  if (!edit) {
    const tabs: Tab[] = [
      { id: 'overview', label: t('sitetpl.tab_overview'), render: overview },
      ...pluginTabs('all').map((x) => ({ id: x.id, label: x.label(), render: x.render })),
    ];
    await tabbed(panel, [h('h1', null, t('sitetpl.title')), h('p', { class: 'ew-help' }, t('sitetpl.help'))], tabs, query, { ...ctxBase, template: '' }, {});
    return;
  }
  const link = h('a', { href: ADDRESS, class: 'ew-back' }, t('sitetpl.back'));
  link.addEventListener('click', (ev) => { ev.preventDefault(); ctxBase.overview(); });
  const back = h('p', null, link);
  if (!ids.includes(edit)) {
    panel.replaceChildren(back, h('h1', null, t('sitetpl.title')), h('p', { role: 'alert' }, t('sitetpl.unknown_template')));
    return;
  }
  const tabs = await editTabs(edit);
  const name = templateLabel(edit);
  const head = [back, h('h1', null, t('sitetpl.edit_title', { name })),
    h('p', { class: 'ew-muted' }, h('code', null, edit), edit === state.site.template ? [' · ', t('sitetpl.active_site')] : null)];
  if (!tabs.length) {
    panel.replaceChildren(...head, h('p', { role: 'alert' }, t('error.forbidden')));
    return;
  }
  await editUnit(panel, head, tabs, query, ctxBase, edit);
}

/** The edit view of one template as one unit (decision of the project
 * owner, 03.12.2026): the tabs only switch the view and keep their
 * changes; a tab that changes something registers its part (ctx.unit) and
 * has no save button of its own; Save and Cancel below every tab save or
 * drop all parts; a tab with changes says so; leaving with changes asks. */
async function editUnit(panel: HTMLElement, head: (HTMLElement | null)[], tabs: Tab[], query: URLSearchParams,
  base: Pick<TemplateTabContext, 'edit' | 'overview'>, template: string): Promise<void> {
  const parts = new Map<string, TemplateUnitPart>();
  const filled = new Set<string>();
  const panels = tabs.map(() => h('div', { class: 'ew-tabpanel' }));
  const dirty = () => [...parts.values()].some((x) => x.dirty());
  // (the tabs are built below; a tab may register its part while it is drawn)
  let ui: ReturnType<typeof tabsOf> | null = null;
  const marks = () => tabs.forEach((x, i) => ui?.setLabel(i, parts.get(x.id)?.dirty() ? t('settings.tab_changed', { tab: x.label }) : x.label));
  const params = Object.fromEntries([...query].filter(([k]) => k !== 'tab' && k !== 'edit' && k !== 't'));
  const fill = async (i: number, p: Record<string, string> = {}) => {
    const tab = tabs[i];
    if (filled.has(tab.id)) return;
    filled.add(tab.id);
    const q = new URLSearchParams({ edit: template, tab: tab.id, ...p });
    const ctx: TemplateTabContext = { template, edit: base.edit, overview: base.overview, guard: () => undefined, params: q,
      open: (x, pp) => { const j = tabs.findIndex((y) => y.id === x); if (j >= 0) { void fill(j, pp); ui?.choose(j, true); } },
      unit: (part) => { parts.set(tab.id, part); marks(); }, unitDirty: () => dirty() };
    try {
      await tab.render(panels[i], ctx);
    } catch (e) {
      panels[i].replaceChildren(h('p', { role: 'alert' }, errorText(e)));
    }
  };
  const initial = Math.max(0, tabs.findIndex((x) => x.id === (query.get('tab') ?? '')));
  ui = tabsOf(t('sitetpl.tabs'), tabs.map((x, i) => ({ label: x.label, panel: panels[i] })), initial, (i) => {
    // the address names the tab (a link opens it again), without drawing
    // anew; the address opened keeps its parameters for its first tab
    if (ui) {
      const q = new URLSearchParams({ edit: template, ...(i === 0 ? {} : { tab: tabs[i].id }) });
      history.replaceState(history.state, '', `${location.pathname}?${q}`);
    }
    pageTitlePart(i === 0 ? null : tabs[i].label);
    void fill(i, i === initial ? params : {});
  });
  const tabsUI = ui;
  const alert = h('div', { class: 'ew-form-alert', role: 'alert', tabindex: '-1' });
  const save = button(t('common.save'), async () => {
    alert.textContent = '';
    const todo = tabs.filter((x) => parts.get(x.id)?.dirty());
    if (!todo.length) { toast(t('settings.nothing_changed')); return; }
    save.disabled = true;
    try {
      for (const x of todo) {
        try {
          await parts.get(x.id)!.save();
        } catch (e) {
          tabsUI.choose(tabs.indexOf(x));
          alert.textContent = t('settings.save_failed', { tab: x.label, error: errorText(e) });
          alert.scrollIntoView({ block: 'nearest' });
          alert.focus();
          marks();
          return;
        }
      }
      // each part keeps its saved state itself (the settings draw their tab anew)
      toast(t('common.saved'));
      marks();
    } finally {
      save.disabled = false;
    }
  }, { variant: 'primary' });
  const cancel = button(t('common.cancel'), async () => {
    if (dirty() && !(await confirmDialog(t('settings.discard_confirm'), t('settings.discard'), true))) return;
    if (dirty()) navigate(location.pathname + location.search, { replace: true, force: true });
    else base.overview();
  });
  const root = h('div', { class: 'ew-settings' }, ...tabsUI.nodes,
    h('div', { class: 'ew-settings-actions' }, alert, h('div', { class: 'ew-form-actions' }, save, cancel)));
  root.addEventListener('input', marks);
  root.addEventListener('change', marks);
  root.addEventListener('click', () => queueMicrotask(marks));
  panel.replaceChildren(...head.filter((x): x is HTMLElement => !!x), root);
  // leaving the edit view (back to the overview, another page) asks first
  guardLeave(dirty, () => confirmDialog(t('settings.leave_confirm'), t('settings.discard'), true));
}

/** Tabs after a heading (WAI-ARIA tabs: arrow keys, Home and End move
 * between the tabs; only the tab chosen is in the tab order). keep holds
 * the parameters that stay in the address on every tab (the template). */
async function tabbed(panel: HTMLElement, head: (HTMLElement | null)[], tabs: Tab[], query: URLSearchParams,
  base: Omit<TemplateTabContext, 'params' | 'open'> & { leaving: () => Promise<boolean>; reset: () => void }, keep: Record<string, string>): Promise<void> {
  const buttons: HTMLButtonElement[] = [];
  const body = h('div', { role: 'tabpanel', tabindex: '0', class: 'ew-tabpanel' });
  let current = '';
  const open = async (id: string, params: Record<string, string> = {}, focus = false) => {
    if (current && !(await base.leaving())) return;
    base.reset();
    const i = Math.max(0, tabs.findIndex((x) => x.id === id));
    const tab = tabs[i];
    buttons.forEach((b, j) => { b.setAttribute('aria-selected', String(i === j)); b.tabIndex = i === j ? 0 : -1; });
    body.setAttribute('aria-labelledby', buttons[i].id);
    if (focus) buttons[i].focus();
    // the address keeps the tab and its parameters (a link opens it again);
    // the first tab without parameters is the plain address
    const q = new URLSearchParams({ ...keep, tab: tab.id, ...params });
    if (i === 0 && !Object.keys(params).length) q.delete('tab');
    history.replaceState(history.state, '', `${location.pathname}${q.size ? `?${q}` : ''}`);
    current = tab.id;
    pageTitlePart(i === 0 ? null : tab.label);
    const ctx: TemplateTabContext = { template: base.template, edit: base.edit, overview: base.overview, guard: base.guard, params: q, open: (x, p) => void open(x, p) };
    body.replaceChildren();
    try {
      await tab.render(body, ctx);
    } catch (e) {
      if (current === tab.id) body.replaceChildren(h('p', { role: 'alert' }, errorText(e)));
    }
  };
  tabs.forEach((x, i) => {
    const b = h('button', { type: 'button', role: 'tab', id: uid('tpltab'), class: 'ew-tab', 'data-tab': x.id }, x.label) as HTMLButtonElement;
    b.addEventListener('click', () => void open(x.id));
    b.addEventListener('keydown', (ev) => {
      const n = tabs.length;
      const next = ev.key === 'ArrowRight' ? (i + 1) % n : ev.key === 'ArrowLeft' ? (i - 1 + n) % n : ev.key === 'Home' ? 0 : ev.key === 'End' ? n - 1 : -1;
      if (next < 0) return;
      ev.preventDefault();
      void open(tabs[next].id, {}, true);
    });
    buttons.push(b);
  });
  panel.replaceChildren(...head.filter((x): x is HTMLElement => !!x),
    h('div', { role: 'tablist', 'aria-label': t('sitetpl.tabs'), class: 'ew-tablist' }, ...buttons), body);
  const params = Object.fromEntries([...query].filter(([k]) => k !== 'tab' && !(k in keep) && k !== 't'));
  await open(query.get('tab') ?? tabs[0].id, params);
}

/** What GET admin/templates/usage says: the template of the site, per
 * template the categories that choose it and the placements at positions
 * it does not have. */
interface TemplateUsage {
  site: string;
  categories: Record<string, number>;
  missing?: Record<string, { count: number; items: { level: string; target: string; block: string; position: string }[] | null }>;
  /** per template, how many placements it has (none: only its defaults) */
  placements?: Record<string, number>;
}

/** The names of the blocks that can be placed, by id. */
async function blockLabels(): Promise<Map<string, string>> {
  try {
    return new Map((await placeableBlocks()).map((b) => [b.id, b.label]));
  } catch {
    return new Map();
  }
}

/** The warning on a template whose placements use positions it does not
 * have: such blocks are not shown (decision of the project owner,
 * 29.11.2026). Names each (up to the server's limit) with where it is
 * placed. */
function missingWarning(m: NonNullable<TemplateUsage['missing']>[string] | undefined, labels: Map<string, string>): HTMLElement | null {
  if (!m?.count) return null;
  const where = (x: { level: string; target: string }): Node => {
    const text = t(`sitetpl.missing_level_${x.level}`, { target: x.target });
    if (x.level === 'category') return h('a', { href: `/c/${encodeURIComponent(x.target)}` }, text);
    if (x.level === 'instance') return h('a', { href: `/e/${encodeURIComponent(x.target)}` }, text);
    return document.createTextNode(text);
  };
  const items = m.items ?? [];
  return h('div', { class: 'ew-notice ew-notice--warn', role: 'note' },
    h('p', null, t('sitetpl.missing', { count: m.count })),
    items.length ? h('details', null, h('summary', null, t('sitetpl.missing_which')),
      h('ul', null, ...items.map((x) => h('li', null, labels.get(x.block) ?? x.block, ' – ', positionLabel(x.position), ' ', h('code', null, x.position), ' – ', where(x)))),
      items.length < m.count ? h('p', { class: 'ew-help' }, t('sitetpl.missing_more', { count: m.count - items.length })) : null) : null);
}

/** The overview: a card per template with its schematic. */
async function overview(panel: HTMLElement, ctx: TemplateTabContext): Promise<void> {
  const canSite = hasPerm('core.settings.manage');
  const reload = () => ctx.open('overview');
  const [usage, ...sources] = await Promise.all([
    canSite ? api.get<TemplateUsage>('admin/templates/usage') : Promise.resolve(null),
    ...listTemplateCardSources().map((s) => s({ ...ctx, reload })),
  ]);
  const site = state.site.template;
  const useForSite = async (id: string) => {
    try {
      const s = await api.get<{ config: { ui: Record<string, unknown> } }>('admin/settings');
      await api.put('admin/settings', { ui: { ...s.config.ui, template: id } });
      toast(t('sitetpl.used_for_site', { name: templateLabel(id) }));
      // a template without placements of its own shows only its defaults:
      // offer to take over those of the template before (decision of the
      // project owner, 29.11.2026)
      const before = site;
      if (usage && !usage.placements?.[id] && (usage.placements?.[before] ?? 0) > 0
        && await confirmDialog(t('sitetpl.take_over', { name: templateLabel(id), from: templateLabel(before) }), t('sitetpl.take_over_ok'))) {
        const r = await api.post<{ copied: number; skipped: number }>('placements/copy', { from: before, to: id });
        toast(r.skipped ? t('sitetpl.taken_over_skipped', { copied: r.copied, skipped: r.skipped }) : t('sitetpl.taken_over', { count: r.copied }));
      }
      setTimeout(() => location.reload(), 600);
    } catch (e) { toast(errorText(e), 'error'); }
  };
  // templates that build a page (the preview of the designer is none of them)
  const nameOf = (id: string) => sources.map((f) => f(id)).find((x) => x)?.name ?? templateLabel(id);
  const ids = pageTemplates().sort((a, b) => Number(b === site) - Number(a === site) || nameOf(a).localeCompare(nameOf(b), state.lang));
  // the names of the blocks for the warnings about missing positions
  const labels = usage && Object.keys(usage.missing ?? {}).length ? await blockLabels() : new Map<string, string>();
  // "Edit" only where the edit view has a tab for this person
  const editable = new Set((await Promise.all(ids.map(async (id) => ((await mayEdit(id)) ? id : '')))).filter(Boolean));
  const list = h('ul', { class: 'ew-tpl-cards' });
  const draw = (device: Device) => {
    list.replaceChildren(...ids.map((id) => {
      const info: TemplateCardInfo = sources.map((f) => f(id)).find((x) => x) ?? { actions: [] };
      const name = info.name ?? templateLabel(id);
      const cats = usage?.categories[id] ?? 0;
      const hid = uid('tplc');
      const named = (label: string) => `${label}: ${name}`;
      return h('li', { class: ['ew-tpl-card', id === site && 'ew-tpl-card--site'], 'aria-labelledby': hid, 'data-template': id },
        h('h3', { id: hid }, name),
        h('div', { class: 'ew-tpl-badges' },
          id === site ? h('span', { class: 'ew-badge ew-badge--info' }, t('sitetpl.active_site')) : null,
          id === triedTemplate() ? h('span', { class: 'ew-badge' }, t('sitetpl.tried')) : null,
          cats ? h('span', { class: 'ew-badge' }, t('sitetpl.used_categories', { count: cats })) : null),
        h('p', { class: 'ew-muted' }, info.kind ?? t('sitetpl.kind_code'), ' · ', h('code', null, id)),
        missingWarning(usage?.missing?.[id], labels),
        schematic(id, device, { name }),
        h('div', { class: 'ew-actions' },
          editable.has(id) ? button(t('common.edit'), () => ctx.edit(id), { variant: 'primary', ariaLabel: named(t('common.edit')) }) : null,
          ...info.actions,
          id === site || id === triedTemplate() ? null : button(t('template_try.try'), () => { setTriedTemplate(id); location.href = '/'; }, { ariaLabel: named(t('template_try.try')) }),
          canSite && id !== site ? button(t('sitetpl.use_for_site'), () => void useForSite(id), { ariaLabel: named(t('sitetpl.use_for_site')) }) : null));
    }));
  };
  draw(currentDevice());
  panel.replaceChildren(h('p', { class: 'ew-help' }, t('sitetpl.overview_help')), h('p', { class: 'ew-help' }, t('template_try.try_help')),
    deviceSwitch(draw), list);
}

/** The tab "Positions" of a template: how it is built, its areas and
 * positions on each device. What is placed at the positions is the tab
 * "Placements"; the two are kept apart (decision of the project owner,
 * 29.11.2026). */
function positionsTab(panel: HTMLElement, ctx: TemplateTabContext): void {
  const box = h('div', { class: 'ew-tpl-structure' });
  const draw = (device: Device) => box.replaceChildren(schematic(ctx.template, device));
  draw(currentDevice());
  const tpl = resolveTemplate(ctx.template, ctx.template);
  panel.replaceChildren(h('p', { class: 'ew-help' }, t('sitetpl.positions_help')), deviceSwitch(draw), box,
    h('h2', null, t('sitetpl.positions_list')),
    h('ul', { class: 'ew-tpl-positions' }, ...(tpl?.positions ?? []).map((p) => h('li', null, positionLabel(p), ' ', h('code', null, p)))));
}

/** A wish of a template (GET /api/v1/admin/templates/wishes). */
interface TemplateWish {
  id?: string; block?: string; instance?: string; names?: Record<string, string>; position: string;
  plugin: string; state: 'done' | 'todo' | 'plugin_missing' | 'plugin_off' | 'position_missing'; needs_category?: boolean; placed?: string;
}

/** The default blocks a template wishes for (blocks without content and
 * empty instances at its positions) with their state, and the button
 * "Create default blocks": it creates and places what is missing on the
 * level site of this template, nothing is overwritten (decisions of the
 * project owner, 29.11.2026). A plugin that is missing or off is named
 * with a warning; who may manage plugins finds the way there. */
async function wishesSection(template: string, done: () => void, unsaved?: () => boolean): Promise<HTMLElement | null> {
  if (!hasPerm('core.settings.manage')) return null;
  let wishes: TemplateWish[];
  try { wishes = await api.get<TemplateWish[]>(`admin/templates/wishes${qs({ template })}`); } catch { return null; }
  if (!wishes.length) return null;
  const labels = await blockLabels();
  const nameOf = (w: TemplateWish) => (w.instance
    ? t('sitetpl.wish_instance', { kind: slotLabel(w.instance) ?? w.instance, name: pick(w.names ?? {}, state.lang, state.site.default_language) })
    : labels.get(w.block ?? '') ?? slotLabel(w.block ?? '') ?? w.block ?? '');
  const hid = uid('wishes');
  const item = (w: TemplateWish) => h('li', { class: 'ew-tpl-wish' },
    h('span', null, nameOf(w)), ' – ', positionLabel(w.position), ' ', h('code', null, w.position), ' ',
    h('span', { class: ['ew-badge', w.state === 'done' ? 'ew-badge--ok' : w.state === 'todo' ? 'ew-badge--info' : 'ew-badge--warn'] }, t(`sitetpl.wish_${w.state}`, { plugin: w.plugin })),
    (w.state === 'plugin_off' || w.state === 'plugin_missing') && hasPerm('core.plugins.manage')
      ? [' ', h('a', { href: '/app/admin/plugins' }, t('sitetpl.wish_to_plugins'))] : null);
  const open = wishes.filter((w) => w.state === 'todo');
  const needsCategory = open.some((w) => w.needs_category && !w.placed);
  const cat = needsCategory ? await categorySelect({ perm: 'create' }) : null;
  const create = button(t('sitetpl.wishes_create'), async () => {
    // an immediate action: unsaved changes of the edit view come first
    if (unsaved?.()) { toast(t('settings.save_first'), 'error'); return; }
    const what = open.map((w) => `${nameOf(w)} (${positionLabel(w.position)})`).join(', ');
    if (!(await confirmDialog(t('sitetpl.wishes_confirm', { what }), t('sitetpl.wishes_create')))) return;
    try {
      const r = await api.post<{ created: string[]; placed: string[]; skipped: TemplateWish[] }>('admin/templates/wishes', { template, category_id: cat?.value() ?? 0 });
      toast(t('sitetpl.wishes_done', { created: r.created.length, placed: r.placed.length, skipped: r.skipped.length }));
      done();
    } catch (e) {
      toast(errorText(e));
    }
  }, { variant: 'primary' });
  create.toggleAttribute('disabled', !open.length);
  return h('section', { class: 'ew-section ew-tpl-wishes', 'aria-labelledby': hid },
    h('h2', { id: hid }, t('sitetpl.wishes')),
    h('p', { class: 'ew-help' }, t('sitetpl.wishes_help')),
    h('ul', { class: 'ew-plain-list' }, ...wishes.map(item)),
    cat ? cat.field(t('sitetpl.wishes_category'), { help: t('sitetpl.wishes_category_help') }) : '',
    open.length ? create : h('p', { class: 'ew-help' }, t('sitetpl.wishes_all_done')));
}

/** The tab "Placements" of a template: what is placed at its positions on
 * the whole website while this template is shown. Every template keeps its
 * own placements; categories and pages can change them for themselves.
 * Then a link to the arrangement of each element type (Administration →
 * Content) and to the dashboard (Appearance → Dashboard), which are the same
 * for every template. */
async function placementsTab(panel: HTMLElement, ctx: TemplateTabContext): Promise<void> {
  // the blocks of this template at positions it does not have
  let warning: HTMLElement | null = null;
  if (hasPerm('core.settings.manage')) {
    const usage = await api.get<TemplateUsage>('admin/templates/usage').catch(() => null);
    const m = usage?.missing?.[ctx.template];
    if (m?.count) warning = missingWarning(m, await blockLabels());
  }
  // in the edit view the placements are a part of the unit (ctx.unit):
  // no own save button; Save below the tabs stores them
  const editor = await placementEditor('site', '', { schematic: true, templateId: ctx.template, kinds: ['site', 'element'], deferSave: !!ctx.unit });
  ctx.unit?.({ dirty: () => editor.changed?.() ?? false, save: async () => { await editor.saveTo?.(''); } });
  panel.replaceChildren(h('p', { class: 'ew-help' }, t('sitetpl.placements_help')), warning ?? '',
    await wishesSection(ctx.template, () => void placementsTab(panel, ctx), ctx.unitDirty) ?? '',
    editor,
    // the arrangement of each element type is in its view under Administration → Content (decision 16 of 30.11.2026)
    h('h2', null, t('sitetpl.placements_types')), h('p', { class: 'ew-help' }, t('sitetpl.placements_types_moved'), ' ', h('a', { href: '/app/admin/elements' }, t('sitetpl.placements_types_link'))),
    // the dashboard is the same for every template: Appearance → Dashboard (decision 17 of 30.11.2026)
    h('h2', null, t('sitetpl.dashboard')), h('p', { class: 'ew-help' }, t('sitetpl.dashboard_moved'), ' ', h('a', { href: '/app/admin/dashboard' }, t('admin.dashboard'))));
}
