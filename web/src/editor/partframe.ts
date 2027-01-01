// The frame of a container macro in the visual editor: the page's own HTML
// of the block (columns, cards, tabs, a panel …), rendered by the server
// like a picture (POST /api/v1/elements/preview, sanitized), with a marker
// text in each part. The editor keeps the frame around the editable parts
// and gives each part the classes of its place in the frame, so the parts
// are laid out as on the page (decision of 01.01.2027), also for blocks of
// plugins. Where the frame cannot be read (no markers, parts that are not
// side by side in one element), the editor keeps its plain layout.
import type { NodeView, ViewMutationRecord } from 'prosemirror-view';
import type { Node as PMNode } from 'prosemirror-model';
import { formatAttrs } from './attrs';

/** the marker text of part i in the Markdown sent to the server */
const marker = (i: number) => `ewe-part-slot-5c1d-${i}`;

/** the attributes a part takes from its place in the frame */
export interface CellLook { outer: Record<string, string>; inner: Record<string, string> | null }

/** A frame read from the server's HTML. */
export interface PartFrame {
  /** the frame, not editable; holds the place of the parts */
  el: HTMLElement;
  /** where the editable body goes (replaced by it) */
  slot: HTMLElement;
  /** the look of each part, by its number */
  cells: CellLook[];
  /** the elements from the frame down to the place of the parts */
  path: HTMLElement[];
}

/** The Markdown of the block with count parts holding only their markers. */
export function frameSource(name: string, params: Record<string, string>, count: number): string {
  const parts = Array.from({ length: Math.max(1, count) }, (_, i) => marker(i));
  return `:::${name}${formatAttrs(params)}\n${parts.join('\n\n---\n\n')}\n:::`;
}

// only these attributes of the page's HTML are kept on the editable parts
// and on the frame around them: the look, never ids, states or widgets
const KEEP = /^(class|style|dir|lang|data-ew-(?!widget)[a-z0-9-]+)$/;

function looks(el: Element): Record<string, string> {
  const out: Record<string, string> = {};
  for (const a of Array.from(el.attributes)) if (KEEP.test(a.name)) out[a.name] = a.value;
  return out;
}

function ancestors(el: Element, root: Element): Element[] {
  const path: Element[] = [];
  for (let x: Element | null = el; x && x !== root; x = x.parentElement) path.unshift(x);
  return path;
}

/**
 * Reads the frame from the server's HTML for count parts; null when the
 * parts cannot be placed (the plain layout of the editor stays).
 */
export function readFrame(html: string, count: number): PartFrame | null {
  const root = document.createElement('div');
  root.innerHTML = html; // rendered and sanitized by the server, like the page itself
  const slots: Element[] = [];
  const all = Array.from(root.querySelectorAll('p'));
  for (let i = 0; i < Math.max(1, count); i++) {
    const s = all.find((p) => p.textContent?.trim() === marker(i));
    if (!s) return null;
    slots.push(s);
  }
  let wrappers: Element[];
  if (slots.length === 1) {
    const w = slots[0].parentElement;
    if (!w || w === root) return null;
    wrappers = [w];
  } else {
    const paths = slots.map((s) => ancestors(s, root));
    let depth = 0;
    while (paths.every((p) => p[depth] && p[depth] === paths[0][depth])) depth++;
    wrappers = paths.map((p) => p[depth]);
    if (wrappers.some((w) => !w) || new Set(wrappers).size !== wrappers.length) return null;
    // the parts must stand next to each other, in order, in one element
    for (let i = 1; i < wrappers.length; i++) if (wrappers[i - 1].nextElementSibling !== wrappers[i]) return null;
    if (wrappers[0].parentElement === null) return null;
  }
  const cells = wrappers.map((w, i) => {
    const inner = slots[i].parentElement!;
    return { outer: looks(w), inner: inner !== w && w.contains(inner) ? looks(inner) : null };
  });
  const slot = document.createElement('div');
  wrappers[0].before(slot);
  for (const w of wrappers) w.remove();
  // what is not on the way to the parts is a picture: hidden from screen
  // readers (it repeats the parts) and not editable
  const path = new Set(ancestors(slot, root));
  for (const x of Array.from(root.querySelectorAll('*'))) {
    if (x === slot) continue;
    for (const a of Array.from(x.attributes)) if (!KEEP.test(a.name) && !['href', 'src', 'alt', 'width', 'height', 'srcset', 'sizes'].includes(a.name)) x.removeAttribute(a.name);
    // beside the way to the parts (a title, a tab name, a picture): hidden
    // with all it holds
    if (!path.has(x) && (x.parentElement === root || path.has(x.parentElement!))) {
      x.setAttribute('aria-hidden', 'true');
      x.setAttribute('inert', '');
      x.setAttribute('contenteditable', 'false');
    }
  }
  // no editing host of its own: the editor stays the one place that has
  // the focus (a nested editable element would take it); only the parts
  // beside the way down are not editable
  root.className = 'ewe-part-frame';
  return { el: root, slot, cells, path: [root, ...ancestors(slot, root)] as HTMLElement[] };
}

/**
 * Changes the frame cur (with the editable body in the place of its slot)
 * to look like next without moving the body: a body moved in the page
 * would lose the cursor of the person typing in it. Returns false when the
 * two frames differ in their structure (the body must move then).
 */
export function mergeFrame(cur: PartFrame, next: PartFrame, body: HTMLElement): boolean {
  if (cur.path.length !== next.path.length || cur.path.some((x, i) => x.tagName !== next.path[i].tagName)) return false;
  for (let i = 0; i < cur.path.length; i++) {
    const have = cur.path[i], want = next.path[i];
    if (i > 0) {
      for (const a of Array.from(have.attributes)) have.removeAttribute(a.name);
      for (const a of Array.from(want.attributes)) have.setAttribute(a.name, a.value);
    }
    if (i === cur.path.length - 1) break;
    // the children beside the way down: the new ones, around the one that stays
    const stay = i === cur.path.length - 2 ? body : cur.path[i + 1];
    const wantStay = next.path[i + 1];
    for (const c of Array.from(have.childNodes)) if (c !== stay) c.remove();
    const kids = Array.from(want.childNodes);
    const at = kids.indexOf(wantStay);
    stay.before(...kids.slice(0, at));
    stay.after(...kids.slice(at + 1));
  }
  cur.cells = next.cells;
  return true;
}

/** Sets the attributes of the look on el and takes away the old ones. */
export function setLook(el: HTMLElement, look: Record<string, string> | null, base: string): void {
  for (const a of Array.from(el.attributes)) if (KEEP.test(a.name)) el.removeAttribute(a.name);
  el.className = base;
  if (!look) return;
  for (const [k, v] of Object.entries(look)) {
    if (k === 'class') el.className = `${base} ${v}`;
    else el.setAttribute(k, v);
  }
}

/** the views of the parts, found from their boxes */
export const partViews = new WeakMap<Element, PartView>();

/** A part of a container macro: an outer box and the editable box in it
 * (two, because a tab or a card has a body inside its box). */
export class PartView implements NodeView {
  dom: HTMLElement;
  contentDOM: HTMLElement;
  constructor(public node: PMNode) {
    this.contentDOM = document.createElement('div');
    this.contentDOM.className = 'ewe-part-body';
    this.dom = document.createElement('div');
    this.dom.className = 'ewe-part';
    this.dom.setAttribute('data-macro-part', '');
    this.dom.append(this.contentDOM);
    partViews.set(this.dom, this);
  }
  update(node: PMNode): boolean {
    if (node.type !== this.node.type) return false;
    this.node = node;
    return true;
  }
  /** the look of its place in the frame (null: the plain layout) */
  look(cell: CellLook | null): void {
    setLook(this.dom, cell?.outer ?? null, 'ewe-part');
    setLook(this.contentDOM, cell?.inner ?? null, 'ewe-part-body');
  }
  // the editor changes only the look of the two boxes; their content is the editor's
  ignoreMutation(m: ViewMutationRecord): boolean {
    return m.type === 'attributes' && (m.target === this.dom || m.target === this.contentDOM);
  }
}

