// The document model of the editor: GitHub Flavored Markdown plus macro
// directives and raw HTML (kept as it is).
import { Schema, type NodeSpec, type MarkSpec } from 'prosemirror-model';
import { tableNodes } from 'prosemirror-tables';
import { NAME } from './attrs';

/** Reads data-macro / data-params of a macro placeholder (pasted HTML). */
function macroAttrs(d: HTMLElement): { name: string; params: Record<string, string> } | false {
  const name = d.getAttribute('data-macro') ?? '';
  if (NAME.exec(name)?.[0] !== name) return false;
  const params: Record<string, string> = {};
  try {
    const v = JSON.parse(d.getAttribute('data-params') || '{}') as unknown;
    if (v && typeof v === 'object') for (const [k, x] of Object.entries(v)) if (typeof x === 'string' || typeof x === 'number' || typeof x === 'boolean') params[k] = String(x);
  } catch { /* no parameters */ }
  return { name, params };
}

const cellAttrs = { align: { default: null as string | null } };

/** The background colors of table cells: pairs of the palette (background
 * and text, contrast checked in light and dark, like the status labels);
 * no free colors. Stored as the class ew-cell--<color>. */
export const CELL_COLORS = ['grey', 'blue', 'green', 'yellow', 'red', 'orange', 'purple', 'teal'] as const;
const CELL_COLOR = new RegExp(`(?:^|\\s)ew-cell--(${CELL_COLORS.join('|')})(?:\\s|$)`);

/** The swatches of "More colors": each hue of the palette in five shades,
 * from very light to very dark. */
export const CELL_SWATCHES: readonly (readonly [string, readonly string[]])[] = [
  ['grey', ['#f3f4f6', '#d1d5db', '#9ca3af', '#4b5563', '#1f2937']],
  ['blue', ['#dbeafe', '#93c5fd', '#3b82f6', '#1d4ed8', '#1e3a8a']],
  ['green', ['#dcfce7', '#86efac', '#22c55e', '#15803d', '#14532d']],
  ['yellow', ['#fef9c3', '#fde047', '#eab308', '#a16207', '#713f12']],
  ['red', ['#fee2e2', '#fca5a5', '#ef4444', '#b91c1c', '#7f1d1d']],
  ['orange', ['#ffedd5', '#fdba74', '#f97316', '#c2410c', '#7c2d12']],
  ['purple', ['#f3e8ff', '#d8b4fe', '#a855f7', '#7e22ce', '#581c87']],
  ['teal', ['#ccfbf1', '#5eead4', '#14b8a6', '#0f766e', '#134e4a']],
];

/** A free background color of a cell: "#rrggbb" (see core_html/cellcolors.go). */
export const CELL_BG = /^#[0-9a-f]{6}$/i;

/** The relative luminance of "#rrggbb" (WCAG 2.2). */
function luminance(hex: string): number {
  const ch = (i: number) => { const c = parseInt(hex.slice(i, i + 2), 16) / 255; return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4; };
  return 0.2126 * ch(1) + 0.7152 * ch(3) + 0.0722 * ch(5);
}

/** The text color on a free background: black or white, whichever has more
 * contrast (at least 4.5:1 for every background; the same rule as the server). */
export function textOn(hex: string): string {
  const l = luminance(hex);
  return (l + 0.05) / 0.05 >= 1.05 / (l + 0.05) ? '#000000' : '#ffffff';
}

const addStyle = (a: Record<string, unknown>, css: string) => { a.style = a.style ? `${String(a.style)}; ${css}` : css; };

/** The color of a cell from its classes (null: none). */
export function cellColorOf(d: HTMLElement): string | null {
  return CELL_COLOR.exec(d.getAttribute('class') ?? '')?.[1] ?? null;
}

/** The largest width or height of an image in pixels (internal/markdown MaxImageWidth). */
export const MAX_IMAGE_SIZE = 4000;

/** An own anchor of a heading as Markdown takes it ({#anchor}), else null. */
export function headingAnchor(v: string | null | undefined): string | null {
  return v && /^[A-Za-z][A-Za-z0-9_-]{0,99}$/.test(v) ? v : null;
}

/** A width or height of an image as Markdown takes it ({width=N height=N}), else null. */
export function imageSize(v: string | number | null | undefined): number | null {
  const s = String(v ?? '');
  const n = Number(s);
  return /^[1-9][0-9]{0,3}$/.test(s) && n <= MAX_IMAGE_SIZE ? n : null;
}

const nodes: Record<string, NodeSpec> = {
  doc: { content: 'block+' },
  paragraph: { group: 'block', content: 'inline*', parseDOM: [{ tag: 'p' }], toDOM: () => ['p', 0] },
  heading: {
    // anchor: an own anchor of the heading ({#anchor} in Markdown), kept
    // as it is; in the editor only as data-anchor (an id would clash with
    // the page around it)
    group: 'block', content: 'inline*', attrs: { level: { default: 2 }, anchor: { default: null as string | null } }, defining: true,
    parseDOM: [1, 2, 3, 4, 5, 6].map((l) => ({ tag: `h${l}`, getAttrs: (d: HTMLElement) => ({ level: l, anchor: headingAnchor(d.getAttribute('data-anchor')) }) })),
    toDOM: (n) => [`h${n.attrs.level}`, n.attrs.anchor ? { 'data-anchor': n.attrs.anchor } : {}, 0],
  },
  blockquote: { group: 'block', content: 'block+', defining: true, parseDOM: [{ tag: 'blockquote' }], toDOM: () => ['blockquote', 0] },
  horizontal_rule: { group: 'block', parseDOM: [{ tag: 'hr' }], toDOM: () => ['hr'] },
  code_block: {
    group: 'block', content: 'text*', marks: '', code: true, defining: true, attrs: { params: { default: '' } },
    // the info ("go lines") from the editor (data-lang) or from rendered HTML (class language-go, data-lines)
    parseDOM: [{ tag: 'pre', preserveWhitespace: 'full', getAttrs: (d) => {
      const pre = d as HTMLElement;
      const own = pre.getAttribute('data-lang');
      if (own) return { params: own };
      const cls = [...(pre.querySelector('code')?.classList ?? [])].find((c) => c.startsWith('language-'))?.slice(9) ?? '';
      return { params: [cls || (pre.hasAttribute('data-lines') ? 'text' : ''), pre.hasAttribute('data-lines') ? 'lines' : ''].filter(Boolean).join(' ') };
    } }],
    toDOM: (n) => ['pre', { 'data-lang': n.attrs.params || null }, ['code', 0]],
  },
  bullet_list: { group: 'block', content: 'list_item+', attrs: { tight: { default: true } }, parseDOM: [{ tag: 'ul' }], toDOM: () => ['ul', 0] },
  ordered_list: {
    group: 'block', content: 'list_item+', attrs: { order: { default: 1 }, tight: { default: true } },
    parseDOM: [{ tag: 'ol', getAttrs: (d) => ({ order: Number((d as HTMLElement).getAttribute('start') ?? 1) }) }],
    toDOM: (n) => ['ol', n.attrs.order === 1 ? {} : { start: n.attrs.order }, 0],
  },
  list_item: {
    content: 'paragraph block*', defining: true, attrs: { checked: { default: null as boolean | null } },
    parseDOM: [{ tag: 'li', getAttrs: (d) => { const c = (d as HTMLElement).getAttribute('data-checked'); return { checked: c === 'true' ? true : c === 'false' ? false : null }; } }],
    toDOM: (n) => ['li', n.attrs.checked === null ? {} : { class: 'ewe-task', 'data-checked': String(n.attrs.checked) }, 0],
  },
  // raw HTML that Markdown cannot express (merged cells, figures ...)
  html_block: {
    group: 'block', atom: true, attrs: { html: { default: '' } }, selectable: true,
    toDOM: (n) => ['pre', { class: 'ewe-html', 'data-html': 'block' }, n.attrs.html],
  },
  // macros: a leaf (::name{...}) or a container with content (:::name{...})
  macro: {
    // a leaf has no content, a container at least one part
    group: 'block', content: 'macro_part*', defining: true, isolating: true,
    attrs: { name: { default: '' }, params: { default: {} as Record<string, string> }, leaf: { default: false } },
    parseDOM: [{ tag: 'div[data-macro]', priority: 60, getAttrs: (d) => { const a = macroAttrs(d as HTMLElement); return a && { ...a, leaf: !(d as HTMLElement).textContent?.trim() && !(d as HTMLElement).querySelector('img') }; } }],
    toDOM: (n) => ['div', { class: 'ewe-macro', 'data-macro': n.attrs.name }, 0],
  },
  // a part of a container macro (a column, a tab, a card …; a macro without
  // parts has one): in Markdown the parts are separated by a horizontal rule
  macro_part: {
    content: 'block+', defining: true, isolating: true,
    parseDOM: [{ tag: 'div[data-macro-part]' }],
    toDOM: () => ['div', { class: 'ewe-part', 'data-macro-part': '' }, 0],
  },
  text: { group: 'inline' },
  image: {
    // width, height: the size shown ({width=N height=N} in Markdown), null: as large as it is
    inline: true, group: 'inline', draggable: true,
    attrs: { src: {}, alt: { default: '' }, title: { default: null as string | null }, width: { default: null as number | null }, height: { default: null as number | null } },
    parseDOM: [{ tag: 'img[src]', getAttrs: (d) => ({ src: (d as HTMLElement).getAttribute('src'), alt: (d as HTMLElement).getAttribute('alt') ?? '', title: (d as HTMLElement).getAttribute('title'),
      width: imageSize((d as HTMLElement).getAttribute('width')), height: imageSize((d as HTMLElement).getAttribute('height')) }) }],
    toDOM: (n) => ['img', { src: n.attrs.src, alt: n.attrs.alt, title: n.attrs.title, width: n.attrs.width ?? undefined, height: n.attrs.height ?? undefined }],
  },
  hard_break: { inline: true, group: 'inline', selectable: false, parseDOM: [{ tag: 'br' }], toDOM: () => ['br'] },
  html_inline: {
    inline: true, group: 'inline', atom: true, attrs: { html: { default: '' } },
    toDOM: (n) => ['code', { class: 'ewe-html', 'data-html': 'inline' }, n.attrs.html],
  },
  macro_inline: {
    inline: true, group: 'inline', atom: true,
    attrs: { name: { default: '' }, params: { default: {} as Record<string, string> }, label: { default: '' } },
    parseDOM: [{ tag: 'span[data-macro]', priority: 60, getAttrs: (d) => { const a = macroAttrs(d as HTMLElement); return a && { ...a, label: (d as HTMLElement).textContent ?? '' }; } }],
    toDOM: (n) => ['span', { class: 'ewe-macro-inline', 'data-macro': n.attrs.name }, `${n.attrs.name}: ${n.attrs.label}`],
  },
  ...tableNodes({
    tableGroup: 'block', cellContent: 'inline*',
    cellAttributes: {
      align: { default: cellAttrs.align.default, getFromDOM: (d) => (d as HTMLElement).style.textAlign || null, setDOMAttr: (v, a) => { if (v) addStyle(a, `text-align: ${v}`); } },
      bg: {
        default: null,
        getFromDOM: (d) => { const v = (d as HTMLElement).getAttribute('data-ew-bg') ?? ''; return CELL_BG.test(v) ? v.toLowerCase() : null; },
        setDOMAttr: (v, a) => { if (typeof v === 'string' && CELL_BG.test(v)) { a['data-ew-bg'] = v; addStyle(a, `background-color: ${v}; color: ${textOn(v)}`); } },
      },
      color: { default: null, getFromDOM: (d) => cellColorOf(d as HTMLElement), setDOMAttr: (v, a) => { if (v && (CELL_COLORS as readonly string[]).includes(v as string)) a.class = `ew-cell--${v}`; } },
    },
  }),
};

const marks: Record<string, MarkSpec> = {
  em: { parseDOM: [{ tag: 'i' }, { tag: 'em' }], toDOM: () => ['em', 0] },
  strong: { parseDOM: [{ tag: 'strong' }, { tag: 'b' }], toDOM: () => ['strong', 0] },
  strike: { parseDOM: [{ tag: 's' }, { tag: 'del' }], toDOM: () => ['s', 0] },
  link: {
    attrs: { href: {}, title: { default: null as string | null } }, inclusive: false,
    parseDOM: [{ tag: 'a[href]', getAttrs: (d) => ({ href: (d as HTMLElement).getAttribute('href'), title: (d as HTMLElement).getAttribute('title') }) }],
    toDOM: (m) => ['a', { href: m.attrs.href, title: m.attrs.title, rel: 'noopener noreferrer' }, 0],
  },
  code: { parseDOM: [{ tag: 'code' }], toDOM: () => ['code', 0], excludes: '_' },
};

/**
 * The format of the editor's document. It goes up whenever the structure of
 * the nodes changes (2: the parts of container macros became nodes), so
 * live editing never joins editors of two formats (browser tabs opened
 * before an update): one could not read the other's nodes.
 */
export const DOC_FORMAT = 2;

export const schema = new Schema({ nodes, marks });
