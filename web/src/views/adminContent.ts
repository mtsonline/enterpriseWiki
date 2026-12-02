// Administration → Content (decisions of the project owner, 29./30.11.2026):
// every element type, kind of instances (menus, carousels …) and block in
// use is one entry; a click shows all its uses with name and place
// (elements, instances, placements), searchable, filterable by template
// (the active one first) and sortable. Everybody sees only what they may
// see in the wiki; the rest is only counted. Element types bring the
// arrangement of their pages (the level "type" of the placements).
import { api, qs } from '../core/api';
import { h, mount, uid } from '../core/dom';
import { t } from '../core/i18n';
import { newest } from '../core/newest';
import { hasPerm, state } from '../core/state';
import { listTemplates, listTypeAdmins, placeableBlocks, positionLabel, slotLabel, templateLabel, typeAdmin, typeLabel } from '../coreplugin';
import { button, errorText, field, pageHeader, select, textInput } from '../components/ui';
import { placementEditor } from '../components/placement';
import { elementsAdmin } from './adminElements';
import { editAddress } from './adminTemplates';
import { pageTitlePart } from '../core/router';

interface InventoryType { id: string; kind: 'element' | 'block'; uses: number; hidden: number }
interface Use {
  kind: 'element' | 'instance' | 'placement'; name: string; element_id?: number; category_id?: number; category_path?: string[];
  instance?: string; href?: string; instance_place?: string; block?: string; level?: string; target?: string; template: string; position: string;
  target_path?: string[]; target_name?: string;
}
interface UsePage { type: string; kind: 'element' | 'block'; items: Use[]; total: number; hidden: number }

const PAGE = 50;

/** The page Administration → Content: the tabs "By type" and "All elements". */
export async function contentAdmin(panel: HTMLElement, query: URLSearchParams): Promise<void> {
  const tabs = [{ id: 'types', label: t('inventory.tab_types') }, { id: 'all', label: t('inventory.tab_all') }];
  const body = h('div', { role: 'tabpanel', tabindex: '0', class: 'ew-tabpanel' });
  const buttons: HTMLButtonElement[] = [];
  const open = async (id: string, params: Record<string, string> = {}, focus = false) => {
    const i = Math.max(0, tabs.findIndex((x) => x.id === id));
    buttons.forEach((b, j) => { b.setAttribute('aria-selected', String(i === j)); b.tabIndex = i === j ? 0 : -1; });
    body.setAttribute('aria-labelledby', buttons[i].id);
    if (focus) buttons[i].focus();
    const q = new URLSearchParams(i === 0 ? params : { tab: tabs[i].id });
    history.replaceState(history.state, '', `${location.pathname}${q.size ? `?${q}` : ''}`);
    pageTitlePart(i === 0 ? null : tabs[i].label);
    body.replaceChildren();
    try {
      if (tabs[i].id === 'all') await elementsAdmin(body, { heading: false });
      else if (params.type) await typeView(body, params.type, params.template);
      else await typesList(body, (type) => void open('types', { type }));
    } catch (e) {
      body.replaceChildren(h('p', { role: 'alert' }, errorText(e)));
    }
  };
  tabs.forEach((x, i) => {
    const b = h('button', { type: 'button', role: 'tab', id: uid('cnttab'), class: 'ew-tab', 'data-tab': x.id }, x.label) as HTMLButtonElement;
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
  mount(panel, pageHeader(t('admin.elements')), h('p', null, t('inventory.help')),
    h('div', { role: 'tablist', 'aria-label': t('inventory.tabs'), class: 'ew-tablist' }, ...buttons), body);
  const params: Record<string, string> = {};
  for (const k of ['type', 'template']) {
    const v = query.get(k);
    if (v) params[k] = v;
  }
  await open(query.get('tab') === 'all' ? 'all' : 'types', params);
}

/** The name of a type: an element type, a kind of instances or a block. */
function typeName(id: string, kind: string): string {
  return kind === 'element' ? typeLabel(id) : slotLabel(id) ?? id;
}

/** The default positions of the blocks (without instances): a block with
 * one is in use wherever no placement changes it, also without any row of
 * placements. */
async function defaultPositions(): Promise<Map<string, string>> {
  try {
    return new Map((await placeableBlocks()).filter((b) => !b.key && b.position && b.position !== '*').map((b) => [b.id, b.position]));
  } catch {
    return new Map();
  }
}

/** The list of the types in use, with a filter by name. */
async function typesList(body: HTMLElement, choose: (type: string) => void): Promise<void> {
  const [types, defaults] = await Promise.all([api.get<InventoryType[]>('admin/content'), defaultPositions()]);
  // blocks only at their default position are in use too
  for (const id of defaults.keys()) if (!types.some((x) => x.id === id)) types.push({ id, kind: 'block', uses: 0, hidden: 0 });
  // types managed here (menus, carousels …) also before the first one exists
  for (const a of listTypeAdmins()) if (hasPerm(a.permission) && !types.some((x) => x.id === a.type)) types.push({ id: a.type, kind: 'element', uses: 0, hidden: 0 });
  const q = textInput({ type: 'search' });
  const tbody = h('tbody');
  const status = h('p', { role: 'status', class: 'ew-help' });
  const rows = types.map((x) => ({ ...x, name: typeName(x.id, x.kind) }));
  rows.sort((a, b) => a.name.localeCompare(b.name, state.lang));
  const draw = () => {
    const words = q.value.trim().toLocaleLowerCase(state.lang);
    const shown = rows.filter((x) => !words || x.name.toLocaleLowerCase(state.lang).includes(words) || x.id.includes(words));
    tbody.replaceChildren(...shown.map((x) => h('tr', null,
      h('th', { scope: 'row' }, h('a', { href: `/app/admin/elements?${new URLSearchParams({ type: x.id })}`, onclick: (ev: MouseEvent) => { ev.preventDefault(); choose(x.id); } }, x.name),
        ' ', h('code', { class: 'ew-meta' }, x.id)),
      h('td', null, t(`inventory.kind_${x.kind}`)),
      h('td', null, x.hidden ? t('inventory.uses_more', { n: x.uses, more: x.hidden }) : String(x.uses),
        defaults.has(x.id) ? h('span', { class: 'ew-meta' }, ' · ', t('inventory.default_short')) : null))));
    status.textContent = t('inventory.types_count', { n: shown.length });
  };
  q.addEventListener('input', draw);
  draw();
  body.replaceChildren(h('div', { class: 'ew-filters', role: 'search' }, field(t('inventory.filter_types'), q)), status,
    h('div', { class: 'ew-table-wrap', role: 'region', 'aria-label': t('inventory.types'), tabindex: '0' },
      h('table', { class: 'ew-table ew-table--compact' }, h('caption', { class: 'sr-only' }, t('inventory.types')),
        h('thead', null, h('tr', null, ...[t('inventory.col_type'), t('inventory.col_kind'), t('inventory.col_uses')].map((x) => h('th', { scope: 'col' }, x)))), tbody)));
}

/** The templates that can be chosen (as in the administration of the templates). */
function templateIds(): string[] {
  return listTemplates().filter((x) => (x.layout || x.extends) && x.id !== 'core.template/preview').map((x) => x.id);
}

function templateSelect(value: string, all: boolean): HTMLSelectElement {
  const ids = templateIds();
  if (value && !ids.includes(value)) ids.push(value);
  return select([...(all ? [{ value: '', label: t('inventory.all_templates') }] : []), ...ids.map((id) => ({ value: id, label: templateLabel(id) }))], value);
}

/** Where a use is: the category, the page, the template, the site … as a link
 * to the place where it is managed. */
function placeOf(u: Use): Node {
  const link = (href: string, text: string) => h('a', { href }, text);
  // (an element of the category Website, id 0: its page is the root)
  if (u.kind === 'element') return u.category_id ? link(`/c/${u.category_id}`, (u.category_path ?? []).join(' › ')) : link('/', t('inventory.place_site'));
  if (u.kind === 'instance') return document.createTextNode(u.instance_place ? positionLabel(u.instance_place) : '–');
  switch (u.level) {
    case 'template': return link(editAddress(u.target ?? '', 'placements'), t('inventory.place_template', { name: templateLabel(u.target ?? '') }));
    case 'site': return link(editAddress(u.template, 'placements'), t('inventory.place_site'));
    case 'type': return link(`/app/admin/elements?${new URLSearchParams({ type: u.target ?? '' })}`, t('inventory.place_type', { name: typeLabel(u.target ?? '') }));
    case 'category': return link(`/c/${u.target}/settings?tab=placement`, (u.target_path ?? []).join(' › ') || `#${u.target}`);
    case 'instance': return link(`/e/${u.target}`, u.target_name || `#${u.target}`);
    case 'user': return document.createTextNode(t('inventory.place_user'));
  }
  return document.createTextNode(u.level ?? '');
}

/** The name of a use: the element or instance, else the block. */
function nameOf(u: Use): Node {
  if (u.element_id) return h('a', { href: `/e/${u.element_id}` }, u.name || `#${u.element_id}`);
  if (u.instance) return u.href ? h('a', { href: u.href }, u.name || `#${u.instance}`) : document.createTextNode(u.name || `#${u.instance}`);
  return document.createTextNode(slotLabel(u.block ?? '') ?? u.block ?? '');
}

/** One type: its uses and, for element types, the arrangement of its pages. */
async function typeView(body: HTMLElement, type: string, template?: string): Promise<void> {
  const active = state.site.template ?? 'theme.wiki';
  const def = (await defaultPositions()).get(type);
  const q = textInput({ type: 'search' });
  const tpl = templateSelect(template ?? active, true);
  const sort = select(['name', 'place', 'template', 'position'].map((v) => ({ value: v, label: t(`inventory.sort_${v}`) })), 'name');
  const results = h('div', { class: 'ew-admin-results' });
  const status = h('p', { role: 'status', class: 'ew-help' });
  const more = h('p', { class: 'ew-help' });
  const name = h('span', null, type);
  const heading = h('h2', null, name, ' ', h('code', { class: 'ew-meta' }, type));
  const layout = h('div');
  // the management of the elements of the type, when a plugin brings one
  const admin = typeAdmin(type);
  const manage = admin && hasPerm(admin.permission) ? h('div', { class: 'ew-type-admin' }) : null;
  let offset = 0;
  let timer = 0;
  let kind = '';
  const fresh = newest();
  const load = async () => {
    const current = fresh();
    let p: UsePage;
    try {
      p = await api.get<UsePage>(`admin/content/${encodeURIComponent(type)}${qs({ template: tpl.value, q: q.value.trim(), sort: sort.value, limit: PAGE, offset, lang: state.lang })}`);
    } catch (e) {
      if (current()) mount(results, h('p', { role: 'alert' }, errorText(e)));
      return;
    }
    if (!current()) return;
    if (kind !== p.kind) {
      kind = p.kind;
      name.textContent = typeName(type, p.kind);
      if (p.kind === 'element' && hasPerm('core.settings.manage')) await layoutSection(layout, type, tpl.value || active);
    }
    status.textContent = p.total ? t('elements.range', { from: offset + 1, to: offset + p.items.length, total: p.total }) : t('inventory.none');
    more.textContent = p.hidden ? t('inventory.more', { n: p.hidden }) : '';
    mount(results, p.items.length ? h('div', { class: 'ew-table-wrap', role: 'region', 'aria-label': t('inventory.uses'), tabindex: '0' },
      h('table', { class: 'ew-table ew-table--compact' }, h('caption', { class: 'sr-only' }, t('inventory.uses')),
        h('thead', null, h('tr', null, ...[t('inventory.col_name'), t('inventory.col_place'), t('inventory.col_position'), t('inventory.col_template')].map((x) => h('th', { scope: 'col' }, x)))),
        h('tbody', null, ...p.items.map((u) => h('tr', null,
          h('th', { scope: 'row' }, nameOf(u), u.kind === 'placement' ? null : h('span', { class: 'ew-meta' }, ' · ', t(`inventory.use_${u.kind}`))),
          h('td', null, placeOf(u)),
          h('td', null, u.kind !== 'placement' ? '–' : u.position ? positionLabel(u.position) : t('inventory.position_hidden')),
          h('td', null, u.template ? templateLabel(u.template) : '–')))))) : null,
    p.total > PAGE ? h('nav', { class: 'ew-pager', 'aria-label': t('elements.pages') },
      offset > 0 ? button(t('elements.previous'), () => { offset = Math.max(0, offset - PAGE); void load(); }, { variant: 'secondary' }) : null,
      offset + PAGE < p.total ? button(t('elements.next'), () => { offset += PAGE; void load(); }, { variant: 'secondary' }) : null) : null);
  };
  q.addEventListener('input', () => { clearTimeout(timer); timer = window.setTimeout(() => { offset = 0; void load(); }, 250); });
  tpl.addEventListener('change', () => {
    offset = 0;
    const u = new URLSearchParams({ type, ...(tpl.value !== active ? { template: tpl.value } : {}) });
    history.replaceState(history.state, '', `${location.pathname}?${u}`);
    void load();
  });
  sort.addEventListener('change', () => { offset = 0; void load(); });
  const hid = uid('uses');
  const mid = uid('manage');
  body.replaceChildren(h('p', null, h('a', { href: '/app/admin/elements' }, t('inventory.back'))), heading,
    ...(manage ? [h('section', { class: 'ew-section', 'aria-labelledby': mid }, h('h3', { id: mid }, t('inventory.manage')), manage)] : []),
    h('section', { class: 'ew-section', 'aria-labelledby': hid }, h('h3', { id: hid }, t('inventory.uses')),
      h('div', { class: 'ew-filters', role: 'search' }, field(t('inventory.search'), q), field(t('inventory.template'), tpl), field(t('elements.sort'), sort)),
      def ? h('p', { class: 'ew-help' }, t('inventory.default', { position: positionLabel(def) })) : null,
      status, results, more),
    layout);
  if (admin && manage) {
    try { await admin.render(manage); } catch (e) { mount(manage, h('p', { role: 'alert' }, errorText(e))); }
  }
  await load();
}

/** The arrangement of the pages of an element type (level "type") for one
 * template, the active one chosen first (decision 16 of 30.11.2026). */
async function layoutSection(box: HTMLElement, type: string, template: string): Promise<void> {
  const hid = uid('tl');
  const tpl = templateSelect(template, false);
  const editor = h('div');
  const show = async () => {
    editor.replaceChildren(await placementEditor('type', type, { heading: false, templateId: tpl.value }));
  };
  tpl.addEventListener('change', () => void show());
  box.replaceChildren(h('section', { class: 'ew-section', 'aria-labelledby': hid },
    h('h3', { id: hid }, t('inventory.layout')), h('p', { class: 'ew-help' }, t('placement.types_help')),
    field(t('inventory.layout_template'), tpl), editor));
  await show();
}
