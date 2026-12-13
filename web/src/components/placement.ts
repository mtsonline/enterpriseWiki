// Placement of the building blocks of the interface (search, notifications,
// category tree, blocks of plugins …) at the positions of the template, for
// one level: the site, a category (its start page, on request its pages and
// subcategories), one page (instance: only the positions of the page) or
// the own person. Operated
// with buttons and selects only (no dragging, WCAG 2.5.7).
import { api } from '../core/api';
import { h, uid } from '../core/dom';
import { t } from '../core/i18n';
import { toast } from '../core/announce';
import { activeTemplate, resolveTemplate, CORE_POSITIONS, REQUIRED_PAGE_POSITIONS, invalidatePlacements, placeableBlocks, positionFits, positionLabel, refreshPositions, resolvePlacements, tileOffered, type PlaceableBlock, type Placement, type PlacementLevel, type PositionKind } from '../coreplugin';
import { hasPerm, state } from '../core/state';
import { kindOf as positions0Kind } from '../core/placement';
import { button, checkbox, errorText, field, select } from './ui';
import { optionsDialog } from './blockoptions';
import { hiddenAt, type BlockOptions } from '../core/blockoptions';
import { deviceSize, pageSchema, type Device, type PageView } from '../core/templateSchema';
import { currentDevice, deviceSwitch, schematic } from './templateSchema';

/** The default elements of a category (core.category.element/<id>). */
const FEATURED = 'core.category.element';

// pages, subs: the scope of a placement for a category (by default only
// the category itself; decision of the project owner, 30.11.2026)
interface Row { block: string; position: string; required: boolean; options?: BlockOptions; pages?: boolean; subs?: boolean }

/** placementEditor edits the placements of one level. Rows of the level
 * replace the placements from above for the same block; blocks without a
 * row keep what the levels above say ("inherited"). */
export interface PlacementEditorOptions {
  onSaved?: () => void;
  heading?: boolean;
  category?: number;
  kinds?: PositionKind[];
  /** the template whose positions are arranged (default: the one shown now) */
  templateId?: string;
  /** the positions as buttons in the schematic of the template, for a view
   * (website, category page, page, editor, dashboard) and a device; a click
   * shows what is at that position */
  schematic?: boolean;
  /** saved together with something else (the editor of a page): no own
   * button; the caller saves with saveTo, also for a page that does not
   * exist yet (target '') */
  deferSave?: boolean;
  /** one page (instance): its element type; parts of other types are left
   * out (the server refuses them as well) */
  elementType?: string;
}

/** A placement editor saved by its caller (deferSave). */
export type DeferredPlacement = HTMLElement & {
  /** whether the rows differ from the saved ones */
  changed?: () => boolean;
  /** saves the rows for the target (the id of the new page), if changed */
  saveTo?: (target: string) => Promise<void>;
};

export async function placementEditor(level: 'site' | 'type' | 'category' | 'instance' | 'user', target: string, opts: PlacementEditorOptions = {}): Promise<DeferredPlacement> {
  // the own level without personal placement: only the own dashboard
  const kinds: PositionKind[] | undefined = opts.kinds ?? (level === 'user' && !state.site.personal_placement ? ['dashboard'] : level === 'instance' || level === 'type' ? ['element'] : undefined);
  const kindOK = (k: PositionKind) => !kinds || kinds.includes(k);
  const tplId = opts.templateId ?? activeTemplate()?.id ?? '';
  const tpl = resolveTemplate(tplId, tplId);
  const box = h('section', { class: 'ew-placement', 'aria-labelledby': uid('pl') });
  // the level of this template: every template keeps placements of its own
  const levelURL = (to = target) => {
    const q = new URLSearchParams();
    if (to) q.set('target', to);
    if (tplId) q.set('template', tplId);
    return `placements/${level}${q.size ? `?${q}` : ''}`;
  };
  const headingId = box.getAttribute('aria-labelledby')!;
  let current: PlacementLevel;
  let resolvedAbove = new Map<string, { position: string; sort: number; options?: BlockOptions }[]>();
  let blocks: PlaceableBlock[] = [];
  try {
    // a page not created yet has no placements of its own
    current = target || level !== 'instance' ? await api.get<PlacementLevel>(levelURL()) : { level, target, placements: [] };
    // what the levels above say (to show the inherited state)
    const q = new URLSearchParams({ template: tplId });
    if (level === 'category') q.set('category', target);
    if (level === 'instance') {
      if (opts.category !== undefined) q.set('category', String(opts.category));
      if (target) q.set('element', target);
    }
    const above = await api.get<PlacementLevel[]>(`placements?${q}`);
    // one page arranges only the blocks of a page; the own dashboard only offered tiles
    // a part of the pages of another element type does not show here
    const partType = new Map((state.site?.element_parts ?? []).map((p) => [p.id, p.type ?? '']));
    const ofThisType = (id: string) => !opts.elementType || !partType.get(id) || partType.get(id) === opts.elementType;
    blocks = (await placeableBlocks()).filter((b) => kindOK(b.kind) && ofThisType(b.id) && (b.kind !== 'dashboard' || level !== 'user' || tileOffered(b.id)));
    resolvedAbove = resolvePlacements(above.filter((l) => !(l.level === level && l.target === target)), blocks, { personal: !!state.site.personal_placement });
  } catch (e) {
    box.append(h('p', { role: 'alert' }, errorText(e)));
    return box;
  }
  const nameOf = (id: string) => blocks.find((b) => b.id === id)?.label ?? id;
  // the positions of the template, of a page and of the editing page (one
  // page: only its own)
  // only the positions the template brings (also those of an element page),
  // those every template brings and those of the core (category page, dashboard)
  const positions = [...new Set([...(tpl?.positions ?? []), ...REQUIRED_PAGE_POSITIONS, ...CORE_POSITIONS])]
    .filter((p) => kindOK(positions0Kind(p)));
  const fitting = (b: PlaceableBlock) => positions.filter((p) => positionFits(b.kind, p));
  const posOptionsOf = (b: PlaceableBlock) => [...fitting(b).map((p) => ({ value: p, label: `${positionLabel(p)} (${p})` })),
    ...(b.always ? [] : [{ value: '', label: t('placement.hidden') }])];
  // own rows per block; blocks without rows are inherited
  const own = new Map<string, Row[]>();
  for (const p of current.placements) own.set(p.block, [...(own.get(p.block) ?? []), { block: p.block, position: p.position, required: !!p.required, options: p.options && Object.keys(p.options).length ? p.options : undefined, pages: !!p.include_pages, subs: !!p.include_subcategories }]);
  // order within a position: by sort of the level, else of above
  const order = new Map<string, number>();
  current.placements.forEach((p) => order.set(`${p.block}@${p.position}`, p.sort));
  const status = h('p', { class: 'sr-only', 'aria-live': 'polite' });
  const list = h('div');
  const effective = (b: string): { position: string; sort: number; options?: BlockOptions }[] => own.has(b)
    ? own.get(b)!.filter((r) => r.position).map((r) => ({ position: r.position, sort: order.get(`${b}@${r.position}`) ?? 50, options: r.options }))
    : (resolvedAbove.get(b) ?? []);
  // the scope of a placement for a category (also of a block hidden
  // there): on all its pages, in its subcategories
  const scopeOf = (b: PlaceableBlock, pos: string): HTMLElement => {
    // a default element: only on the start page of its category
    if (b.id.startsWith(`${FEATURED}/`)) return h('p', { class: 'ew-placement-scope ew-help' }, t('placement.scope_start_page'));
    const key = `${b.id}@${pos}`;
    const row = () => { takeOver(b.id); return own.get(b.id)!.find((x) => x.position === pos)!; };
    const mine = own.get(b.id)?.find((x) => x.position === pos);
    const pages = checkbox(t('placement.scope_pages'), !!mine?.pages);
    const sub = checkbox(t('placement.scope_sub'), !!mine?.subs);
    pages.input.setAttribute('aria-label', `${t('placement.scope_pages')}: ${b.label}`);
    sub.input.setAttribute('aria-label', `${t('placement.scope_sub')}: ${b.label}`);
    pages.input.dataset.key = `${key}:pages`;
    sub.input.dataset.key = `${key}:sub`;
    pages.input.addEventListener('change', () => { row().pages = pages.input.checked; status.textContent = t(pages.input.checked ? 'placement.scope_pages_on' : 'placement.scope_pages_off', { block: b.label }); draw(`${key}:pages`); });
    sub.input.addEventListener('change', () => { row().subs = sub.input.checked; status.textContent = t(sub.input.checked ? 'placement.scope_sub_on' : 'placement.scope_sub_off', { block: b.label }); draw(`${key}:sub`); });
    return h('div', { class: 'ew-placement-scope' }, pages.el, sub.el);
  };
  // "show while editing": always shown for a block of a page; the parts of
  // the editing are ticked and cannot be changed, the info bar too
  const editingBox = (b: PlaceableBlock, pos: string, key: string, o: BlockOptions | undefined): HTMLElement => {
    const fixed = !!b.slot.editing;
    const c = checkbox(t('placement.on_edit'), fixed || o?.on_edit === true, fixed ? { help: t('placement.on_edit_fixed') } : undefined);
    c.input.setAttribute('aria-label', `${t('placement.on_edit')}: ${b.label}`);
    c.input.dataset.key = `${key}:onedit`;
    c.input.disabled = fixed;
    c.input.addEventListener('change', () => {
      takeOver(b.id);
      const r = own.get(b.id)!.find((x) => x.position === pos);
      if (r) {
        const next = { ...(r.options ?? {}) };
        if (c.input.checked) next.on_edit = true; else delete next.on_edit;
        r.options = Object.keys(next).length ? next : undefined;
      }
      status.textContent = t(c.input.checked ? 'placement.on_edit_on' : 'placement.on_edit_off', { block: b.label });
      draw(`${key}:onedit`);
    });
    if (fixed) return c.el;
    // "only while editing": not shown while the page is read
    const only = checkbox(t('placement.edit_only'), o?.edit_only === true, { help: t('placement.edit_only_help') });
    only.input.setAttribute('aria-label', `${t('placement.edit_only')}: ${b.label}`);
    only.input.dataset.key = `${key}:editonly`;
    only.input.addEventListener('change', () => {
      takeOver(b.id);
      const r = own.get(b.id)!.find((x) => x.position === pos);
      if (r) {
        const next = { ...(r.options ?? {}) };
        if (only.input.checked) next.edit_only = true; else delete next.edit_only;
        r.options = Object.keys(next).length ? next : undefined;
      }
      status.textContent = t(only.input.checked ? 'placement.edit_only_on' : 'placement.edit_only_off', { block: b.label });
      draw(`${key}:editonly`);
    });
    return h('div', { class: 'ew-placement-editing' }, c.el, only.el);
  };
  // schematic: the view shown in the content, the device and the position chosen
  // a category: first its start page
  let view: PageView = level === 'category' ? 'category' : 'site';
  let device: Device = currentDevice();
  let selected = '';
  /** Whether a block belongs to the page shown in the schematic: the page
   * of a category and an element page share their positions; the parts of
   * the category (core.category.*) show only in the view of the category
   * page, the other parts of a page only in the view of a page. */
  const inView = (b: { id: string; kind?: PositionKind }): boolean => {
    if (b.kind !== 'element' || !opts.schematic) return true;
    if (view === 'category') return b.id.startsWith('core.category.');
    if (view === 'element') return !b.id.startsWith('core.category.');
    return true;
  };
  /** The blocks at one position, in their order, with their buttons. */
  const groupFor = (pos: string): { count: number; list: HTMLElement } => {
    const here = blocks.filter((b) => inView(b) && effective(b.id).some((x) => x.position === pos))
      .sort((a, b) => (effective(a.id).find((x) => x.position === pos)!.sort) - (effective(b.id).find((x) => x.position === pos)!.sort));
    const items = here.map((b, i) => {
      const inherited = !own.has(b.id);
      const key = `${b.id}@${pos}`;
      const move = (delta: number) => {
        const other = here[i + delta];
        if (!other) return;
        takeOver(b.id);
        takeOver(other.id);
        // renumber the position in steps of 10
        const ids = here.map((x) => x.id);
        [ids[i], ids[i + delta]] = [ids[i + delta], ids[i]];
        ids.forEach((id, n) => order.set(`${id}@${pos}`, (n + 1) * 10));
        status.textContent = t('placement.moved', { block: b.label, n: String(i + delta + 1) });
        draw(`${b.id}@${pos}:${delta < 0 ? 'up' : 'down'}`);
      };
      const where = select(posOptionsOf(b), pos);
      where.setAttribute('aria-label', t('placement.position_of', { block: b.label }));
      where.dataset.key = `${key}:where`;
      where.addEventListener('change', () => {
        takeOver(b.id);
        const rows = own.get(b.id)!;
        const r = rows.find((x) => x.position === pos)!;
        if (where.value === '') {
          // hidden: only an empty row when nothing else remains
          rows.splice(rows.indexOf(r), 1);
          if (!rows.some((x) => x.position)) own.set(b.id, [{ block: b.id, position: '', required: r.required }]);
        } else {
          r.position = where.value;
          order.set(`${b.id}@${where.value}`, 9999);
        }
        status.textContent = where.value ? t('placement.moved_to', { block: b.label, position: positionLabel(where.value) }) : t('placement.hidden_now', { block: b.label });
        // the schematic follows the block to its new position (and the focus with it)
        if (opts.schematic && where.value) selected = where.value;
        draw(where.value ? `${b.id}@${where.value}:where` : undefined);
      });
      const up = button('↑', () => move(-1), { variant: 'subtle', ariaLabel: t('placement.up', { block: b.label }) });
      const down = button('↓', () => move(1), { variant: 'subtle', ariaLabel: t('placement.down', { block: b.label }) });
      up.dataset.key = `${key}:up`;
      down.dataset.key = `${key}:down`;
      up.toggleAttribute('disabled', i === 0);
      down.toggleAttribute('disabled', i === here.length - 1);
      // options of this placement (look, when and for whom it is shown)
      const optsOf = () => (own.has(b.id) ? own.get(b.id)!.find((x) => x.position === pos)?.options : effective(b.id).find((x) => x.position === pos)?.options);
      const has = !!optsOf() && Object.keys(optsOf()!).length > 0;
      const optBtn = button(has ? t('bo.edit_set') : t('bo.edit'), () => optionsDialog(b.label, optsOf() ?? {}, (o) => {
        takeOver(b.id);
        const r = own.get(b.id)!.find((x) => x.position === pos);
        if (r) r.options = Object.keys(o).length ? o : undefined;
        status.textContent = Object.keys(o).length ? t('bo.changed', { block: b.label }) : t('bo.cleared', { block: b.label });
        draw(`${key}:opts`);
      }), { variant: 'subtle', ariaLabel: `${has ? t('bo.edit_set') : t('bo.edit')}: ${b.label}` });
      optBtn.dataset.key = `${key}:opts`;
      const req = level === 'site' ? checkbox(t('placement.required'), own.get(b.id)?.some((x) => x.required) ?? false, { help: t('placement.required_help') }) : null;
      req?.input.addEventListener('change', () => { takeOver(b.id); own.get(b.id)!.forEach((x) => { x.required = req.input.checked; }); });
      const scope = level === 'category' ? scopeOf(b, pos) : null;
      // a block of a page: whether it shows while the page is edited (the
      // parts of the editing always; decision of the project owner, 29.11.2026)
      const onEdit = b.kind === 'element' ? editingBox(b, pos, key, optsOf()) : null;
      // in the schematic: hidden on the device shown (option "hide on")
      const hiddenHere = opts.schematic && hiddenAt(optsOf(), deviceSize(device));
      return h('li', { class: 'ew-placement-item' },
        h('span', { class: 'ew-placement-name' }, b.label, inherited ? h('span', { class: 'ew-muted' }, ` – ${t('placement.inherited')}`) : null,
          hiddenHere ? h('span', { class: 'ew-badge' }, t('placement.hidden_on_device')) : null),
        h('span', { class: 'ew-actions' }, up, down, where, optBtn), onEdit, req?.el ?? null, scope);
    });
    return { count: items.length, list: items.length ? h('ol', { class: 'ew-placement-list' }, ...items) : h('p', { class: 'ew-muted' }, t('placement.empty')) };
  };
  /** Places block id at one more position (a block can be shown in several places). */
  const placeAt = (id: string, pos: string) => {
    takeOver(id);
    const rows = own.get(id)!.filter((x) => x.position);
    rows.push({ block: id, position: pos, required: false });
    own.set(id, rows);
    order.set(`${id}@${pos}`, 9999);
    status.textContent = t('placement.moved_to', { block: nameOf(id), position: positionLabel(pos) });
    draw();
  };
  /** Adds a block at one more position, or creates a new instance there (a
   * menu, a carousel …) for who may create one. */
  const addAt = (pos: string): HTMLElement | null => {
    const fit = blocks.filter((b) => inView(b) && positionFits(b.kind, pos) && !effective(b.id).some((x) => x.position === pos));
    const slots = [...new Set(blocks.map((b) => b.slot))].filter((sl) => sl.create && hasPerm(sl.create.permission) && positionFits(sl.kind ?? 'site', pos));
    if (!fit.length && !slots.length) return null;
    const creators = slots.map((sl) => button(sl.create!.label(), async () => {
      let inst;
      try { inst = await sl.create!.run(pos); } catch (e) { toast(errorText(e), 'error'); return; }
      if (!inst) return;
      // the new instance is a block of its own; the cached list of blocks is stale
      invalidatePlacements();
      const id = `${sl.id}/${inst.key}`;
      if (!blocks.some((b) => b.id === id)) {
        blocks.push({ id, label: inst.label, position: inst.position, order: inst.order ?? sl.order ?? 50, slot: sl, key: inst.key, kind: sl.kind ?? 'site' });
      }
      placeAt(id, pos);
    }, { variant: 'secondary' }));
    if (!fit.length) return h('div', { class: 'ew-placement-addat' }, ...creators);
    const sel = select(fit.map((b) => ({ value: b.id, label: b.label })));
    return h('div', { class: 'ew-placement-addat' }, field(t('placement.add_at', { position: positionLabel(pos) }), sel),
      button(t('placement.add_button'), () => placeAt(sel.value, pos), { variant: 'secondary' }), ...creators);
  };
  /** The schematic of the template with the positions as buttons, and below
   * it what is at the position chosen. */
  const schematicView = (): HTMLElement[] => {
    const views = (['site', 'category', 'element', 'dashboard'] as PageView[]).filter((v) => kindOK(v === 'category' ? 'element' : v));
    if (!views.includes(view)) view = views[0];
    const viewButtons = views.map((v) => {
      const b = button(t(`placement.view_${v}`), () => { view = v; draw(`view:${v}`); }, { variant: 'secondary' });
      b.setAttribute('aria-pressed', String(v === view));
      b.dataset.key = `view:${v}`;
      return b;
    });
    const vid = `${headingId}-views`;
    const posButton = (name: string, state: string): HTMLElement => {
      if (!positions.includes(name)) return h('span', { class: 'ew-sch-pos', 'data-schema-position': name, 'data-state': state }, positionLabel(name));
      const { count } = groupFor(name);
      const b = h('button', { type: 'button', class: 'ew-sch-posbtn', 'aria-pressed': String(name === selected), 'data-key': `pos:${name}`, 'data-schema-position': name, 'data-state': state },
        h('span', null, positionLabel(name)), h('span', { class: 'ew-sch-count' }, t('placement.blocks_count', { count })));
      b.addEventListener('click', () => { selected = name; draw(`pos:${name}`); });
      return b;
    };
    const chosen = selected && positions.includes(selected) ? selected : '';
    const g = chosen ? groupFor(chosen) : null;
    return [
      h('div', { class: 'ew-placement-view' }, h('span', { id: vid, class: 'ew-sch-devices-label' }, t('placement.view')),
        h('div', { role: 'group', 'aria-labelledby': vid, class: 'ew-actions' }, ...viewButtons)),
      deviceSwitch((d) => { device = d; draw(); }),
      schematic(tplId, device, { main: pageSchema(view, deviceSize(device), (p) => positions.includes(p), tpl?.pageLayout), position: posButton }),
      chosen && g ? h('section', { class: 'ew-placement-pos', 'aria-labelledby': `${headingId}-pos` },
        h('h3', { id: `${headingId}-pos` }, `${positionLabel(chosen)} (${chosen})`), g.list, addAt(chosen) ?? '')
        : h('p', { class: 'ew-help' }, t('placement.choose_position')),
    ];
  };
  const draw = (focusKey?: string) => {
    const groups = opts.schematic ? [] : positions.map((pos) => h('li', null, h('h3', null, `${positionLabel(pos)} (${pos})`), groupFor(pos).list));
    // blocks this category hides (shown above): where the hiding applies,
    // and the way back to what is inherited
    const hiddenHere = level === 'category'
      ? blocks.filter((b) => own.get(b.id)?.length && own.get(b.id)!.every((r) => !r.position) && (resolvedAbove.get(b.id) ?? []).length > 0)
      : [];
    const hiddenList = hiddenHere.length ? h('section', { class: 'ew-placement-hidden', 'aria-labelledby': `${headingId}-hidden` },
      h('h3', { id: `${headingId}-hidden` }, t('placement.hidden_here')),
      h('p', { class: 'ew-help' }, t('placement.hidden_here_help')),
      h('ul', { class: 'ew-placement-list' }, ...hiddenHere.map((b) => {
        const back = button(t('placement.unhide'), () => {
          own.delete(b.id);
          status.textContent = t('placement.unhidden', { block: b.label });
          draw();
        }, { variant: 'subtle', ariaLabel: `${t('placement.unhide')}: ${b.label}` });
        return h('li', { class: 'ew-placement-item' }, h('span', { class: 'ew-placement-name' }, b.label), h('span', { class: 'ew-actions' }, back), scopeOf(b, ''));
      }))) : null;
    // blocks not shown anywhere (hidden or at a position this template lacks)
    const elsewhere = blocks.filter((b) => !effective(b.id).some((x) => positions.includes(x.position)));
    const addSel = select(elsewhere.map((b) => ({ value: b.id, label: b.label })));
    const addPos = select([]);
    // the positions that fit the block chosen
    const addPositions = () => {
      const b = blocks.find((x) => x.id === addSel.value);
      addPos.replaceChildren(...(b ? fitting(b) : []).map((p) => h('option', { value: p }, `${positionLabel(p)} (${p})`)));
    };
    addSel.addEventListener('change', addPositions);
    addPositions();
    const add = elsewhere.length ? h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('placement.add')),
      field(t('placement.block'), addSel), field(t('placement.position'), addPos),
      button(t('placement.add_button'), () => {
        own.set(addSel.value, [{ block: addSel.value, position: addPos.value, required: false }]);
        order.set(`${addSel.value}@${addPos.value}`, 9999);
        status.textContent = t('placement.moved_to', { block: nameOf(addSel.value), position: positionLabel(addPos.value) });
        draw();
      }, { variant: 'secondary' })) : null;
    // reset: only the blocks shown here (the own level also holds the rest of the interface)
    const shownOwn = blocks.filter((b) => own.has(b.id));
    const reset = shownOwn.length ? button(t('placement.reset'), () => { for (const b of shownOwn) own.delete(b.id); status.textContent = t('placement.reset_done'); draw(); }, { variant: 'link' }) : null;
    list.replaceChildren(...(opts.schematic ? schematicView() : [h('ul', { class: 'ew-plain-list ew-placement-positions' }, ...groups)]), hiddenList ?? '', add ?? '', reset ?? '');
    if (focusKey) list.querySelector<HTMLElement>(`[data-key="${CSS.escape(focusKey)}"]:not([disabled])`)?.focus();
  };
  // a block taken over from above gets rows of its own (same positions)
  const takeOver = (b: string) => {
    if (own.has(b)) return;
    const eff = resolvedAbove.get(b) ?? [];
    own.set(b, eff.length ? eff.map((x) => { order.set(`${b}@${x.position}`, x.sort); return { block: b, position: x.position, required: false, options: x.options }; }) : [{ block: b, position: '', required: false }]);
  };
  draw();
  const rows = (): Placement[] => {
    const out: Placement[] = [];
    for (const [b, rs] of own) for (const r of rs) out.push({ block: b, position: r.position, sort: order.get(`${b}@${r.position}`) ?? 50, required: r.required || undefined, options: r.position && r.options ? r.options : undefined,
      include_pages: level === 'category' && r.pages ? true : undefined, include_subcategories: level === 'category' && r.subs ? true : undefined });
    return out;
  };
  let saved = JSON.stringify(rows());
  const store = async (to: string) => {
    const out = rows();
    await api.put(levelURL(to), { placements: out });
    saved = JSON.stringify(out);
    invalidatePlacements();
    await refreshPositions();
  };
  const save = opts.deferSave ? null : button(t('common.save'), async () => {
    try {
      await store(target);
      toast(t('placement.saved'));
      opts.onSaved?.();
    } catch (e) { toast(errorText(e), 'error'); }
  }, { variant: 'primary' });
  const result = box as DeferredPlacement;
  result.changed = () => JSON.stringify(rows()) !== saved;
  result.saveTo = async (to: string) => { if (result.changed!()) await store(to); };
  if (opts.heading === false) box.removeAttribute('aria-labelledby');
  else box.append(h('h2', { id: headingId }, t(`placement.title_${level}`)));
  box.append(h('p', { class: 'ew-help' }, t(`placement.help_${level}`)), status, list, save ? h('div', { class: 'ew-actions' }, save) : '');
  return result;
}

