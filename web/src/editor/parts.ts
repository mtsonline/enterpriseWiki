// The parts of container macros (columns, tabs, cards …) in the editor.
// Each part is a node of its own (macro_part), so the editor can lay the
// parts out like the page. In Markdown the parts are separated by a
// horizontal rule, so a rule typed or inserted at the top level of a part
// splits the part there: the document always means what its Markdown says.
import { Fragment, type Node as PMNode } from 'prosemirror-model';
import { Plugin, PluginKey, TextSelection, type EditorState, type Transaction } from 'prosemirror-state';
import { schema } from './schema';

const nodes = schema.nodes;

/** a part holding the given blocks (an empty paragraph if there are none) */
export function part(blocks: PMNode[]): PMNode {
  return nodes.macro_part.create(null, blocks.length ? blocks : [nodes.paragraph.create()]);
}

/**
 * Splits parts at horizontal rules at their top level and gives a container
 * macro without parts an empty one. Returns null when nothing is to do.
 */
export function normalizeParts(state: EditorState): Transaction | null {
  const splits: { pos: number; node: PMNode }[] = [];
  const empty: number[] = [];
  state.doc.descendants((n, pos) => {
    if (n.type === nodes.macro_part) {
      let has = false;
      n.forEach((c) => { if (c.type === nodes.horizontal_rule) has = true; });
      if (has) splits.push({ pos, node: n });
    } else if (n.type === nodes.macro && !n.attrs.leaf && n.childCount === 0) {
      empty.push(pos);
    }
    return n.type !== nodes.paragraph && !n.isTextblock;
  });
  if (!splits.length && !empty.length) return null;
  const tr = state.tr;
  // from the end, so the positions before stay valid
  const work = [...splits.map((s) => ({ pos: s.pos, split: s.node })), ...empty.map((pos) => ({ pos, split: null as PMNode | null }))]
    .sort((a, b) => b.pos - a.pos);
  for (const w of work) {
    if (!w.split) { tr.insert(w.pos + 1, part([])); continue; }
    const groups: PMNode[][] = [[]];
    w.split.forEach((c) => { if (c.type === nodes.horizontal_rule) groups.push([]); else groups[groups.length - 1].push(c); });
    const parts = groups.map((g) => part(g));
    const selPos = tr.selection.from;
    const end = w.pos + w.split.nodeSize;
    // a rule at the end of a part leaves the cursor after it, at the start
    // of the next part: it belongs into the new empty part
    const trailing = groups[groups.length - 1].length === 0 && selPos >= end && selPos <= end + 2;
    const inside = (selPos > w.pos && selPos < end) || trailing;
    tr.replaceWith(w.pos, w.pos + w.split.nodeSize, Fragment.fromArray(parts));
    // typing "---" at the end of a part goes on in the new part
    if (inside) {
      const at = Math.min(tr.doc.content.size, w.pos + parts.slice(0, -1).reduce((s, p) => s + p.nodeSize, 0) + 2);
      try { tr.setSelection(TextSelection.near(tr.doc.resolve(at))); } catch { /* keep the mapped selection */ }
    }
  }
  return tr.docChanged ? tr : null;
}

/** keeps the parts in line with their Markdown after every change */
export const partsPlugin = new Plugin({
  key: new PluginKey('ewe-parts'),
  appendTransaction(trs, _old, state) {
    if (!trs.some((t) => t.docChanged)) return null;
    return normalizeParts(state);
  },
});

/** The number of the part at pos (from 1) and the count, or null if pos is in no part. */
export function partAt(state: EditorState, pos: number): { index: number; count: number; macroPos: number; partPos: number } | null {
  const $p = state.doc.resolve(pos);
  for (let d = $p.depth; d > 0; d--) {
    if ($p.node(d).type === nodes.macro_part) {
      return { index: $p.index(d - 1) + 1, count: $p.node(d - 1).childCount, macroPos: $p.before(d - 1), partPos: $p.before(d) };
    }
  }
  return null;
}

/**
 * Backspace or Delete in an empty part (one empty paragraph) takes the part
 * away, when the macro has another one: parts are kept apart from each
 * other (isolating), so this is how a part goes.
 */
export function removeEmptyPart(state: EditorState, dispatch?: (tr: Transaction) => void): boolean {
  const { $from, empty } = state.selection;
  if (!empty) return false;
  const at = partAt(state, $from.pos);
  if (!at || at.count < 2) return false;
  const p = state.doc.nodeAt(at.partPos)!;
  if (p.childCount !== 1 || p.firstChild!.type !== nodes.paragraph || p.firstChild!.content.size) return false;
  if (dispatch) {
    const tr = state.tr.delete(at.partPos, at.partPos + p.nodeSize);
    // the cursor goes to the end of the part before (or the start of the next)
    const to = at.index > 1 ? at.partPos - 1 : at.partPos + 1;
    tr.setSelection(TextSelection.near(tr.doc.resolve(Math.min(to, tr.doc.content.size)), at.index > 1 ? -1 : 1));
    dispatch(tr.scrollIntoView());
  }
  return true;
}
