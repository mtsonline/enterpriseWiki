// Resolution of the placement of building blocks (pure: no page, no DOM).
import type { BlockOptions } from './blockoptions';

/** Kinds of positions: those of the template (site), those of an element
 * page (element-…: reading and editing it), of a category page
 * (category-…) and the columns of the own dashboard (dashboard-…). A block
 * names the kind it fits. The template brings the positions of the site
 * and of an element page; those of a category page and of the dashboard
 * are the core's (the dashboard belongs to the people, decision of the
 * project owner, 29.11.2026). */
export type PositionKind = 'site' | 'element' | 'category' | 'dashboard';

/** The areas of an element page that hold the editing (info bar,
 * formatting bar, properties, required fields, control panel): every
 * template brings them; while the page is read they are empty and take no
 * room. */
export const EDITING_POSITIONS = ['element-info', 'element-format', 'element-properties', 'element-fields', 'element-controls'] as const;

/** The positions of an element page (element-content: the main area with
 * the content, the editor while editing); where they are is the layout of
 * the template (core/pageLayout.ts). */
export const ELEMENT_POSITIONS = ['element-header', 'element-toolbar', 'element-info', 'element-format', 'element-content',
  'element-properties', 'element-aside', 'element-fields', 'element-footer', 'element-controls'] as const;

/** The positions of a category page (category-content: the main area). */
export const CATEGORY_POSITIONS = ['category-header', 'category-toolbar', 'category-content', 'category-aside', 'category-footer'] as const;

/** The positions of the own dashboard: the full width above, then three columns. */
export const DASHBOARD_POSITIONS = ['dashboard-wide', 'dashboard-1', 'dashboard-2', 'dashboard-3'] as const;

/** The positions of the core, which no template brings: those of a category
 * page and of the dashboard. */
export const CORE_POSITIONS: readonly string[] = [...CATEGORY_POSITIONS, ...DASHBOARD_POSITIONS];

/** The positions every template brings: the content of a page, its
 * toolbar (with "Edit") and the areas of the editing, so nothing typed can
 * get lost (the same list as coreplugin.RequiredPagePositions on the
 * server). */
export const REQUIRED_PAGE_POSITIONS = ['element-content', 'element-toolbar', ...EDITING_POSITIONS] as const;

export type PagePosition = (typeof ELEMENT_POSITIONS)[number] | (typeof CATEGORY_POSITIONS)[number] | (typeof DASHBOARD_POSITIONS)[number];

/** Whether an element block shows while the page is read or edited: the
 * parts of the editing ("only") while it is edited, the info bar ("also")
 * always, other blocks while it is read and, with the option on_edit ("show
 * while editing"), also while it is edited. */
export function showsWhile(block: { editing?: 'only' | 'also' }, options: BlockOptions | undefined, editing: boolean): boolean {
  if (block.editing === 'only') return editing;
  if (block.editing === 'also') return true;
  return !editing || options?.on_edit === true;
}

/** The kind of a position (by its name). */
export function kindOf(position: string): PositionKind {
  return position.startsWith('element-') ? 'element' : position.startsWith('category-') ? 'category' : position.startsWith('dashboard-') ? 'dashboard' : 'site';
}

/** One placement of a building block (see content.Placement on the server). */
export interface Placement { block: string; position: string; sort: number; required?: boolean; options?: BlockOptions; only_category_page?: boolean; no_subcategories?: boolean }
export interface PlacementLevel { level: 'template' | 'site' | 'type' | 'category' | 'category_page' | 'instance' | 'user'; target: string; /** the template the placements are for */ template?: string; placements: Placement[] }

/** Where a block appears, with the options of that placement. */
export interface ResolvedPlacement { position: string; sort: number; options?: BlockOptions }

/** What the resolution needs to know of a block. */
export interface BlockDefault { id: string; position: string; order: number; kind: PositionKind }

/** Whether a position fits a kind of blocks. */
export function positionFits(kind: PositionKind, position: string): boolean {
  return kindOf(position) === kind;
}

/** Applies levels (in order) to the default positions: a level that names a
 * block replaces its positions from above, unless a level above made it
 * required; an empty position hides it. A position that does not fit the
 * kind of the block is ignored; the level of one page (instance) arranges
 * only element blocks, that of one category page (category_page) only
 * category blocks; the own level (user) without personal placement
 * (opts.personal false) only tiles of the dashboard. */
export function resolvePlacements(levels: PlacementLevel[], blocks: BlockDefault[], opts: { personal?: boolean } = {}): Map<string, ResolvedPlacement[]> {
  const out = new Map<string, ResolvedPlacement[]>();
  const kind = new Map<string, PositionKind>();
  for (const b of blocks) {
    out.set(b.id, b.position ? [{ position: b.position, sort: b.order }] : []);
    kind.set(b.id, b.kind);
  }
  const locked = new Set<string>();
  for (const l of levels) {
    const byBlock = new Map<string, Placement[]>();
    for (const p of l.placements) byBlock.set(p.block, [...(byBlock.get(p.block) ?? []), p]);
    for (const [block, ps] of byBlock) {
      if (locked.has(block) || !out.has(block)) continue; // unknown blocks (plugin off, instance deleted) rest
      const k = kind.get(block)!;
      if ((l.level === 'instance' || l.level === 'type') && k !== 'element') continue;
      if (l.level === 'category_page' && k !== 'category') continue;
      // the own level arranges the own dashboard always, the rest only with personal placement
      if (l.level === 'user' && k !== 'dashboard' && opts.personal === false) continue;
      out.set(block, ps.filter((p) => p.position && positionFits(k, p.position)).map((p) => (p.options && Object.keys(p.options).length ? { position: p.position, sort: p.sort, options: p.options } : { position: p.position, sort: p.sort })));
      if (ps.some((p) => p.required) && (l.level === 'template' || l.level === 'site')) locked.add(block);
    }
  }
  return out;
}
