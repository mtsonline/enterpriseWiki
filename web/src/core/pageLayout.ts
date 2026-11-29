// The layout of an element page inside the content of the template: rows
// of areas, each with positions of the page (pure: no page, no DOM). A
// template of data designs it (core.template, design "page"); a template of
// code and a design without one use the default layout. The page is read
// and edited in this one layout: the areas of the editing are empty while
// it is read and take no room then.
import { ELEMENT_POSITIONS, REQUIRED_PAGE_POSITIONS } from './placement';

/** An area of a page: positions of the page side by side or one below the other. */
export interface PageBlock {
  id: string;
  /** positions of the page (element-…), in order */
  positions: string[];
  /** width in rem; 0: the rest of the row */
  width: number;
  /** as wide as its content (width 0) */
  fit?: boolean;
  /** the lowest height in rem while it shows something; 0 or none: as high as its content */
  height?: number;
  layout: 'row' | 'column';
  align: 'start' | 'center' | 'end' | 'between';
}
/** A row of areas side by side; what has no room goes to the next line. */
export interface PageRow { id: string; blocks: PageBlock[] }
export interface PageLayout { rows: PageRow[] }

/** The least width of an area beside others (rem); the area with the
 * content of the page needs PAGE_CONTENT_MIN_REM. The same numbers as
 * limits.json of core.template (page_block_min_rem, page_content_min_rem;
 * a unit test compares them). */
export const PAGE_BLOCK_MIN_REM = 8;
export const PAGE_CONTENT_MIN_REM = 24;

/** The default layout: the title with the tools, the info bar, the
 * formatting bar, the content and the required fields beside a side column
 * with the properties, then the foot and the control panel. */
export const DEFAULT_PAGE_LAYOUT: PageLayout = {
  rows: [
    { id: 'head', blocks: [{ id: 'head', positions: ['element-header', 'element-toolbar'], width: 0, layout: 'row', align: 'between' }] },
    { id: 'info', blocks: [{ id: 'info', positions: ['element-info'], width: 0, layout: 'column', align: 'start' }] },
    { id: 'main', blocks: [
      { id: 'body', positions: ['element-format', 'element-content', 'element-fields'], width: 0, layout: 'column', align: 'start' },
      { id: 'side', positions: ['element-properties', 'element-aside'], width: 20, layout: 'column', align: 'start' },
    ] },
    { id: 'foot', blocks: [{ id: 'foot', positions: ['element-footer'], width: 0, layout: 'column', align: 'start' }] },
    { id: 'controls', blocks: [{ id: 'controls', positions: ['element-controls'], width: 0, layout: 'column', align: 'start' }] },
  ],
};

/** The positions of a layout, in order. */
export function layoutPositions(l: PageLayout): string[] {
  return l.rows.flatMap((r) => r.blocks.flatMap((b) => b.positions));
}

/** Whether a value has the shape of a layout (the server checked the rest). */
export function isPageLayout(x: unknown): x is PageLayout {
  const l = x as PageLayout;
  return !!l && typeof l === 'object' && Array.isArray(l.rows) && l.rows.every((r) => !!r && typeof r === 'object' && typeof r.id === 'string' && Array.isArray(r.blocks)
    && r.blocks.every((b) => !!b && typeof b === 'object' && typeof b.id === 'string' && Array.isArray(b.positions) && b.positions.every((p) => typeof p === 'string')));
}

/** The layout a page is built with: the one of the template, else the
 * default, with only the positions the template brings (has) and only
 * positions of an element page, each once. A required position missing in
 * it (a layout not checked, e.g. a draft) goes to the end, so nothing of the
 * editing can get lost; areas and rows left empty are left out. */
export function pageLayoutOf(layout: unknown, has: (position: string) => boolean): PageLayout {
  const src = isPageLayout(layout) ? layout : DEFAULT_PAGE_LAYOUT;
  const seen = new Set<string>();
  const known = ELEMENT_POSITIONS as readonly string[];
  const rows: PageRow[] = [];
  for (const r of src.rows) {
    const blocks: PageBlock[] = [];
    for (const b of r.blocks) {
      const positions: string[] = [];
      for (const p of b.positions) {
        if (!known.includes(p) || seen.has(p) || !has(p)) continue;
        seen.add(p);
        positions.push(p);
      }
      if (positions.length) blocks.push({ ...b, positions });
    }
    if (blocks.length) rows.push({ id: r.id, blocks });
  }
  const missing = (REQUIRED_PAGE_POSITIONS as readonly string[]).filter((p) => !seen.has(p));
  if (missing.length) rows.push({ id: 'required', blocks: [{ id: 'required', positions: [...missing], width: 0, layout: 'column', align: 'start' }] });
  return { rows };
}

/** The values for the CSS of an area (custom properties, set through the
 * style object of the element, never as text): how it grows and shrinks in
 * its row, its least width and its lowest height. An area with a width of
 * its own keeps it beside others and takes the whole line when it is alone
 * on it; the others share the rest. Only numbers go in. */
export function blockStyle(b: PageBlock): Record<string, string> {
  const n = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) && v > 0 ? Math.round(v) : 0);
  const width = n(b.width);
  const min = b.positions.includes('element-content') ? PAGE_CONTENT_MIN_REM : PAGE_BLOCK_MIN_REM;
  const out: Record<string, string> = width > 0
    ? { '--ew-pb-flex': `1 0 min(${width}rem, 100%)`, '--ew-pb-min': `min(${width}rem, 100%)` }
    : b.fit ? { '--ew-pb-flex': '1 0 auto', '--ew-pb-min': '0px' }
      : { '--ew-pb-flex': `999 1 ${min}rem`, '--ew-pb-min': `min(${min}rem, 100%)` };
  const height = n(b.height);
  if (height) out['--ew-pb-height'] = `${height}rem`;
  return out;
}
