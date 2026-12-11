// The settings of a template of data in the browser: the values of
// Administration → Templates → Settings become the tokens of its design
// (the server describes and checks them: ../settings.go). Kept apart from
// the engine so the unit tests can run it without the wiki around it.
import type { Design, Palette } from './engine';
import limitsFile from '../limits.json';

const HEADINGS: string[] = limitsFile.headings;
const HEADING_STYLES: string[] = limitsFile.heading_styles;
/** The positions of the pages a template of data can bring. */
export const PAGE_POSITIONS: readonly string[] = limitsFile.page_positions;

/** The colours of a palette (the keys of Palette, in the order of the form). */
export const PALETTE_KEYS = ['bg', 'bg_subtle', 'text', 'heading', 'text_muted', 'border', 'primary', 'on_primary', 'link', 'focus', 'header_bg', 'header_text', 'footer_bg', 'footer_text'] as const;

const HEX = /^#[0-9a-fA-F]{6}$/;

/** A design with the values that came after it was saved, as the server
 * fills them (design.go normalize): the colour of headings is the text
 * colour, the headings have their normal size and style. A stored design keeps its
 * look; the object given is not changed. Fields of earlier forms that are
 * gone (page_positions, before the layout of the page) are left out, so a
 * design changed in the designer can be saved. */
export function normalized(d: Design): Design {
  if (!d || typeof d !== 'object' || !d.tokens || typeof d.tokens !== 'object') return d;
  const k = d.tokens;
  const pal = (p: Palette): Palette => (p && typeof p === 'object' && !p.heading ? { ...p, heading: p.text } : p);
  const { page_positions: _gone, ...rest } = d as Design & { page_positions?: unknown };
  return { ...rest, tokens: { ...pal(k), ...(k.dark ? { dark: pal(k.dark) } : {}), headings: k.headings || 'normal', heading_style: k.heading_style || 'plain' } as typeof k };
}

/** All positions a template of data brings: those of its areas and those of
 * its element page (the same list as the server, design.go Positions). */
export function designPositions(d: Design): string[] {
  // without a layout of its own: the default of the core, with all of them
  const page = Array.isArray(d.page?.rows) ? d.page.rows.flatMap((r) => r.blocks.flatMap((b) => b.positions)) : [...PAGE_POSITIONS];
  return [...d.rows.flatMap((r) => r.blocks.flatMap((b) => [...b.positions, ...(b.after ?? [])])), ...page];
}
const FONT = /^[a-z0-9][a-z0-9-]{0,47}$/;

/** The design with the effective values of its settings as its tokens
 * (Administration → Templates → Settings; the same keys as on the server,
 * settings.go: the colours by their names, dark_… for the dark ones, the
 * fonts, scale, radius and content_width). The server checked the values;
 * a value of another form is left out here too, and designCSS writes only
 * checked forms. Logos stay in the values (see brandOf). */
export function withSettings(d: Design, values: Record<string, unknown> | undefined): Design {
  if (!values) return d;
  const pal = (p: Palette, prefix: string): Palette => {
    const out = { ...p };
    for (const k of PALETTE_KEYS) {
      const v = values[prefix + k];
      if (typeof v === 'string' && HEX.test(v)) out[k] = v;
    }
    return out;
  };
  // a font is the key of a font of the wiki or own-ID (never written raw into CSS)
  const str = (k: string, cur: string) => (typeof values[k] === 'string' && FONT.test(values[k] as string) ? values[k] as string : cur);
  const n = (k: string, cur: number) => (typeof values[k] === 'number' && Number.isFinite(values[k]) ? values[k] as number : cur);
  const k = d.tokens;
  return {
    ...d,
    tokens: {
      ...k, ...pal(k, ''), ...(k.dark ? { dark: pal(k.dark, 'dark_') } : {}),
      font: str('font', k.font), heading_font: str('heading_font', k.heading_font),
      headings: HEADINGS.includes(values.headings as string) ? values.headings as string : k.headings,
      heading_style: HEADING_STYLES.includes(values.heading_style as string) ? values.heading_style as string : k.heading_style,
      scale: n('scale', k.scale), radius: n('radius', k.radius), content_width: n('content_width', k.content_width),
    },
  };
}
