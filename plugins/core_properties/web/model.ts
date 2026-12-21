// Types of the properties API and the display of values.
import { api, fmtDate, h, state, t, textOn, trustedHTML } from '@ewiki/coreplugin';

export const BASE = 'x/core.properties';

export interface Choice { value: string; labels?: Record<string, string>; color?: string }
export interface Options {
  choices?: Choice[]; min?: number; max?: number; decimals?: number; unit?: string; currency?: string;
  max_len?: number; pattern?: string; multiple?: boolean; prefix?: string; digits?: number; formula?: string;
}
export interface TypeDef { id: string; group: string; storage: string; options?: string[]; computed?: boolean; labels?: Record<string, string> }
export interface Subject { type: 'user' | 'group' | 'role' | 'authenticated' | 'guest'; id?: number }
export interface Def {
  id: number; category_id: number | null; key: string; labels: Record<string, string>; help: Record<string, string>; type: string; options: Options;
  required: boolean; default: unknown; element_types: string[]; group: string; position: number; show_on_page: boolean;
  view_subjects: Subject[]; edit_subjects: Subject[]; own?: boolean; inherited_from?: string; owner_id?: number;
}
export interface Shown {
  key: string; label: string; type: string; def_id: number | null; value: unknown; html?: string; options?: Options; group?: string; help?: string;
  required?: boolean; show_on_page: boolean; can_edit: boolean;
}
export interface Ref { name: string; link?: string }
export interface Props { items: Shown[]; refs: Record<string, Ref>; can_edit: boolean; can_add_free: boolean; category_id: number }

let types: Promise<{ types: TypeDef[]; palette: string[]; builtins: string[] }> | null = null;
/** the names of the types of SDK plugins (ids with a dot), by language */
const pluginLabels: Record<string, Record<string, string>> = {};
export function loadTypes(): Promise<{ types: TypeDef[]; palette: string[]; builtins: string[] }> {
  types ??= api.get<{ types: TypeDef[]; palette: string[]; builtins: string[] }>(`${BASE}/types`).then((r) => {
    for (const x of r.types) if (x.labels) pluginLabels[x.id] = x.labels;
    return r;
  });
  return types;
}

export const typeLabel = (id: string): string =>
  id.includes('.') ? pluginLabels[id]?.[state.lang] || pluginLabels[id]?.en || id : t(`props.type.${id}`);

/** A value of a type of an SDK plugin as kept: the text the plugin gave in the reader's language. */
export function pluginText(v: unknown): string {
  const x = v as { text?: Record<string, string>; value?: unknown };
  return x?.text?.[state.lang] || x?.text?.en || Object.values(x?.text ?? {})[0] || '';
}

export function choiceLabel(c: Choice | undefined, value: string): string {
  if (!c) return value;
  return c.labels?.[state.lang] || c.labels?.en || c.value;
}

const numFmt = (o: Options | undefined, style?: 'percent' | 'currency'): Intl.NumberFormat => {
  const d = o?.decimals;
  if (style === 'currency') return new Intl.NumberFormat(state.lang, { style: 'currency', currency: o?.currency || 'EUR' });
  return new Intl.NumberFormat(state.lang, d !== undefined ? { minimumFractionDigits: d, maximumFractionDigits: d } : { maximumFractionDigits: 6 });
};

/** A number as shown (unit, percent, currency). */
export function formatNumber(n: number, type: string, o?: Options): string {
  switch (type) {
    case 'currency': return numFmt(o, 'currency').format(n);
    case 'percent': return `${numFmt(o).format(n)} %`;
    case 'progress': return `${Math.round(n)} %`;
    case 'duration': return formatDuration(n);
    case 'rating': return t('props.rating_of', { n, max: o?.max ?? 5 });
  }
  const s = numFmt(o).format(n);
  return o?.unit ? `${s} ${o.unit}` : s;
}

export function formatDuration(sec: number): string {
  const d = Math.floor(sec / 86400), hh = Math.floor((sec % 86400) / 3600), m = Math.floor((sec % 3600) / 60);
  const parts = [d ? `${d} d` : '', hh ? `${hh} h` : '', m ? `${m} min` : ''].filter(Boolean);
  return parts.join(' ') || `${sec} s`;
}

export function formatDate(s: string, withTime = false): string {
  if (!s) return '';
  const d = withTime ? new Date(s) : new Date(`${s}T12:00:00`);
  if (Number.isNaN(d.getTime())) return s;
  return withTime ? fmtDate(s, state.lang) : d.toLocaleDateString(state.lang, { year: 'numeric', month: '2-digit', day: '2-digit' });
}

const refList = (kind: string, v: unknown): number[] => (Array.isArray(v) ? v : typeof v === 'number' ? [v] : []).filter((x): x is number => typeof x === 'number');

/** A value as plain text (sorting, summaries, screen readers). */
/** The text of a formatted text without its marks, in one line (reports,
 * sorting hints); the page shows it rendered by the server. */
export function markdownText(md: string): string {
  return md
    .replace(/:+[a-z][a-z0-9_.-]*(\[([^\]]*)\])?(\{[^}]*\})?/g, (_m, _l, label: string | undefined) => label ?? '')
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/<[^>]*>/g, ' ')
    .replace(/[*_~`#>|]+/g, '')
    .replace(/^\s*[-+]\s+/gm, '')
    .replace(/\s+/g, ' ')
    .trim();
}

export function plainValue(type: string, v: unknown, o: Options | undefined, refs: Record<string, Ref>): string {
  if (v === null || v === undefined || v === '') return '';
  if (type.includes('.')) return pluginText(v);
  switch (type) {
    case 'richtext': return markdownText(String(v));
    case 'boolean': return v ? t('common.yes') : t('common.no');
    case 'date': return formatDate(String(v));
    case 'datetime': return formatDate(String(v), true);
    case 'daterange': { const r = v as { from: string; to: string }; return `${formatDate(r.from)} – ${formatDate(r.to)}`; }
    case 'select': case 'status': return choiceLabel(o?.choices?.find((c) => c.value === v), String(v));
    case 'multiselect': return (v as string[]).map((x) => choiceLabel(o?.choices?.find((c) => c.value === x), x)).join(', ');
    case 'user': case 'group': case 'element': case 'category':
      return refList(type, v).map((id) => refs[`${type}:${id}`]?.name ?? t('props.hidden_ref')).join(', ');
    case 'location': { const l = v as { address: string; lat?: number; lng?: number }; return l.address || (l.lat !== undefined ? `${l.lat}, ${l.lng}` : ''); }
    case 'country': try { return new Intl.DisplayNames([state.lang], { type: 'region' }).of(String(v)) ?? String(v); } catch { return String(v); }
    case 'language': try { return new Intl.DisplayNames([state.lang], { type: 'language' }).of(String(v)) ?? String(v); } catch { return String(v); }
  }
  if (typeof v === 'number') return formatNumber(v, type, o);
  return String(v);
}

/**
 * statusBadge draws a status: a colour of the palette as its class (the
 * template maps it to accessible colours), a free colour (#rrggbb) as
 * background with black or white text, whichever contrasts more (textOn,
 * the rule of cell colours). With these two one of them always reaches at
 * least 4.58:1 (WCAG 1.4.3 asks 4.5:1). The colours are set through the style object, which the content
 * security policy allows (no style attributes in the markup).
 */
export function statusBadge(color: string | undefined, label: string): HTMLElement {
  const free = /^#[0-9a-f]{6}$/i.test(color ?? '');
  const el = h('span', { class: free ? 'ew-status ew-status--free' : `ew-status ew-status--${color || 'grey'}` }, label);
  if (free) {
    el.style.backgroundColor = color as string;
    el.style.color = textOn(color as string);
  }
  return el;
}

/** A value as shown on pages and in reports; html: a formatted text as
 * the server rendered and cleaned it for the reader (reports show its text). */
export function formatValue(type: string, v: unknown, o: Options | undefined, refs: Record<string, Ref>, html?: string): Node {
  if (v === null || v === undefined || v === '' || (Array.isArray(v) && !v.length)) return h('span', { class: 'ewprop-empty' }, '—');
  if (type.includes('.')) return h('span', {}, pluginText(v));
  switch (type) {
    case 'status': {
      const c = o?.choices?.find((x) => x.value === v);
      return statusBadge(c?.color, choiceLabel(c, String(v)));
    }
    case 'multiselect':
      return h('span', { class: 'ewprop-tags' }, ...(v as string[]).map((x) => h('span', { class: 'ew-badge' }, choiceLabel(o?.choices?.find((c) => c.value === x), x))));
    case 'url': {
      const s = String(v);
      return h('a', { href: s, rel: 'noopener noreferrer', target: s.startsWith('/') ? undefined : '_blank' }, s.replace(/^https?:\/\//, ''));
    }
    case 'email': return h('a', { href: `mailto:${String(v)}` }, String(v));
    case 'phone': return h('a', { href: `tel:${String(v).replace(/[^+0-9]/g, '')}` }, String(v));
    case 'color': return h('span', { class: 'ewprop-color' }, h('span', { class: 'ewprop-swatch', style: `background:${/^#[0-9a-f]{6}$/i.test(String(v)) ? String(v) : 'transparent'}`, 'aria-hidden': 'true' }), String(v));
    case 'date': case 'datetime': return h('time', { datetime: String(v) }, plainValue(type, v, o, {}));
    case 'progress': {
      const n = Number(v);
      return h('span', { class: 'ewprop-progress' }, h('progress', { max: '100', value: String(n), 'aria-label': `${n} %` }), ` ${n} %`);
    }
    case 'rating': {
      const n = Number(v), max = o?.max ?? 5;
      return h('span', { class: 'ewprop-rating', role: 'img', 'aria-label': t('props.rating_of', { n, max }) }, '★'.repeat(n) + '☆'.repeat(Math.max(0, max - n)));
    }
    case 'user': case 'group': case 'element': case 'category': {
      const ids = refList(type, v);
      return h('span', { class: 'ewprop-refs' }, ...ids.flatMap((id, i) => {
        const r = refs[`${type}:${id}`];
        const n: Node = r?.link ? h('a', { href: r.link }, r.name) : h('span', null, r?.name ?? t('props.hidden_ref'));
        return i ? [', ', n] : [n];
      }));
    }
    case 'media': {
      const s = String(v);
      return h('a', { href: s }, s.split('/').pop() ?? s);
    }
    case 'location': {
      const l = v as { address: string; lat?: number; lng?: number };
      const text = plainValue(type, v, o, refs);
      if (l.lat === undefined) return h('span', null, text);
      return h('a', { href: `https://www.openstreetmap.org/?mlat=${l.lat}&mlon=${l.lng}#map=16/${l.lat}/${l.lng}`, rel: 'noopener noreferrer', target: '_blank' }, text);
    }
    case 'textarea': return h('span', { class: 'ewprop-multiline' }, String(v));
    case 'richtext': return html ? trustedHTML(html, 'ew-content ewprop-richtext') : h('span', { class: 'ewprop-multiline' }, plainValue(type, v, o, refs));
  }
  return document.createTextNode(plainValue(type, v, o, refs));
}

/** Label of a built-in key. */
export function builtinLabel(key: string): string {
  return t(`props.builtin.${key}`);
}
