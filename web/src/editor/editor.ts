// The visual Markdown editor (ProseMirror). Saves GitHub Flavored Markdown
// with macro directives; a Markdown mode shows the source.
//
// Accessibility: the editing surface is a labelled multi-line textbox; the
// toolbar follows the WAI-ARIA toolbar pattern (one tab stop, arrow keys,
// Alt+F10 from the text); Tab only indents inside lists and tables, Escape
// followed by Tab always leaves the editor (no keyboard trap, WCAG 2.1.2).
import { baseKeymap, chainCommands, exitCode, joinBackward, lift, selectNodeBackward, setBlockType, toggleMark, wrapIn } from 'prosemirror-commands';
import { dropCursor } from 'prosemirror-dropcursor';
import { gapCursor } from 'prosemirror-gapcursor';
import { history, redo, undo } from 'prosemirror-history';
import { InputRule, inputRules, textblockTypeInputRule, undoInputRule, wrappingInputRule } from 'prosemirror-inputrules';
import { keymap } from 'prosemirror-keymap';
import { Fragment, Slice, type MarkType, type Node as PMNode, type NodeType, type ResolvedPos } from 'prosemirror-model';
import { liftListItem, sinkListItem, splitListItem, wrapInList } from 'prosemirror-schema-list';
import { EditorState, NodeSelection, Plugin, Selection, TextSelection, type Command, type Transaction } from 'prosemirror-state';
import { addColumnAfter, addColumnBefore, addRowAfter, addRowBefore, deleteColumn, deleteRow, deleteTable, goToNextCell, isInTable, selectedRect, setCellAttr, tableEditing } from 'prosemirror-tables';
import { dropPoint, findWrapping } from 'prosemirror-transform';
import { EditorView, type NodeView } from 'prosemirror-view';
import { api } from '../core/api';
import { state } from '../core/state';
import { currentCategory } from '../components/widgets';
import { announce, toast } from '../core/announce';
import { h, uid } from '../core/dom';
import { t, uiLang } from '../core/i18n';
import { checkbox, field, formDialog, select, textArea, textInput } from '../components/ui';
import { emojiDialog } from './emoji';
import { blockMenu as openBlockMenu, blockMenuOpen, onLongPress, type MenuItem } from './blockmenu';
import { decodeOptions, encodeOptions, type BlockOptions } from '../core/blockoptions';
import { codeLanguage, codeLanguageOptions, codeLines } from '../core/codeblocks';
import { blockTemplateSource, saveBlockTemplate } from './blocktemplates';
import { chooseBlock } from './blockpicker';
import { commandForm, runCommand, type EditorCommand } from './commands';
import { Suggest, suggestQuery, type SuggestChoice } from './suggest';
import { taskDialog } from './taskdialog';
import { isImage, mediaURL, pickMedium } from '../components/media';
import { prosemirrorToYXmlFragment, yXmlFragmentToProseMirrorRootNode, redo as yRedo, undo as yUndo, yCursorPlugin, ySyncPlugin, yUndoPlugin, yUndoPluginKey } from 'y-prosemirror';
import { formatAttrs } from './attrs';
import { Collab, collabURL, colorOf, markerOf, type Peer } from './collab';
import { TextareaBinding } from './mdlive';
import { allowedMacros, label as macroLabel, loadMacros, macroDialog, type MacroChoice } from './macros';
import { paramSummary } from './macrosummary';
import { macroPicture } from './macropreview';
import { hydrateIcons } from '../core/icons';
import type { MacroInfo, MacroParts } from '../core/types';
import { parse, serialize } from './markdown';
import { CELL_BG, CELL_COLORS, CELL_SWATCHES, MAX_IMAGE_SIZE, imageSize, schema, textOn } from './schema';
import { readabilityPlugin, refreshReadability } from './readability';
import { createLivePreview, type LivePreview } from './livepreview';
import { part, partsPlugin, removeEmptyPart } from './parts';
import { PartView, frameSource, mergeFrame, partViews, readFrame, type PartFrame } from './partframe';
import { debounce, ReadabilityHint, readabilityMaxChars, readabilityRules, textareaItems } from '../components/readability';

export type EditorMode = 'visual' | 'markdown';

/** Loads what the toolbar shows besides the editor itself (the own buttons of
 * blocks), so an editor created afterwards appears complete and does not grow
 * when it arrives. */
export function editorReady(): Promise<unknown> {
  return loadMacros().catch(() => undefined);
}

export interface MarkdownEditorOptions {
  markdown: string;
  /** Content language (lang attribute, spell checking). */
  lang: string;
  /** Id of the element labelling the editor. */
  labelId: string;
  /** Where the toolbar goes (a block of the editing page); default: above the surface. */
  toolbarHost?: HTMLElement;
  /** Buttons to show (EditorContext.tools; undefined = all). */
  tools?: string[];
  /** Initial mode (default: the user's last choice, else visual). */
  mode?: EditorMode;
  /** Called after every change of the content. */
  onChange?: () => void;
  /** Whether the live preview is offered (default true; not for short texts). */
  preview?: boolean;
  /**
   * Live editing with the other editors of the element (the Markdown
   * passed in is used if this editor is the first one).
   */
  collab?: { elementId: number; userId: number; onSaved?: (rev: number, by?: Peer) => void };
  /** The element being edited (0 or none: a page not saved yet); commands
   * of extensions are run for it with the rights of the person. */
  elementId?: number;
}

export interface MarkdownEditor {
  getMarkdown(): string;
  setMarkdown(src: string): void;
  getMode(): EditorMode;
  setMode(m: EditorMode): void;
  focus(): void;
  destroy(): void;
  /** Tells the other live editors that revision rev was saved. */
  saved(rev: number): void;
  /** State of live editing: on, this editor joined first (leader), the others. */
  live(): { on: boolean; leader: boolean; peers: Peer[] };
  /** The ProseMirror view (tests). */
  view: EditorView;
}

const MODE_KEY = 'ewiki.editor.mode';
const nodes = schema.nodes;
const marks = schema.marks;

// ---------------------------------------------------------------- helpers

/** A form dialog that resolves with the value of ok(), or null if cancelled. */
function ask<T>(title: string, fields: HTMLElement[], submit: string, ok: () => T): Promise<T | null> {
  return new Promise((resolve) => {
    let result: T | null = null;
    formDialog(title, fields, submit, async () => { result = ok(); }, { onClose: () => resolve(result) });
  });
}

function markActive(state: EditorState, type: MarkType): boolean {
  const { from, $from, to, empty } = state.selection;
  if (empty) return !!type.isInSet(state.storedMarks || $from.marks());
  return state.doc.rangeHasMark(from, to, type);
}

function ancestor($pos: ResolvedPos, pred: (n: PMNode) => boolean): { node: PMNode; pos: number; depth: number } | null {
  for (let d = $pos.depth; d > 0; d--) {
    const n = $pos.node(d);
    if (pred(n)) return { node: n, pos: $pos.before(d), depth: d };
  }
  return null;
}

const isList = (n: PMNode) => n.type === nodes.bullet_list || n.type === nodes.ordered_list;

/** Toggles a list: wraps, unwraps, or changes the type of the list around the cursor. */
function toggleList(type: NodeType, task = false): Command {
  return (state, dispatch) => {
    const list = ancestor(state.selection.$from, isList);
    const isTask = !!list && list.node.firstChild?.attrs.checked !== null;
    if (list && list.node.type === type && isTask === task) return liftListItem(nodes.list_item)(state, dispatch);
    if (list) {
      if (dispatch) {
        const tr = state.tr.setNodeMarkup(list.pos, type);
        list.node.forEach((item, off) => {
          tr.setNodeMarkup(list.pos + 1 + off, undefined, { ...item.attrs, checked: task ? (item.attrs.checked ?? false) : null });
        });
        dispatch(tr);
      }
      return true;
    }
    if (!task) return wrapInList(type)(state, dispatch);
    return wrapInList(type)(state, dispatch && ((tr) => {
      const inner = ancestor(tr.selection.$from, isList);
      if (inner) inner.node.forEach((item, off) => { tr.setNodeMarkup(inner.pos + 1 + off, undefined, { ...item.attrs, checked: false }); });
      dispatch(tr);
    }));
  };
}

function toggleWrap(type: NodeType): Command {
  return (state, dispatch) => (ancestor(state.selection.$from, (n) => n.type === type) ? lift(state, dispatch) : wrapIn(type)(state, dispatch));
}

function toggleBlock(type: NodeType, attrs?: Record<string, unknown>): Command {
  return (state, dispatch) => {
    const p = state.selection.$from.parent;
    const same = p.type === type && (!attrs || Object.entries(attrs).every(([k, v]) => p.attrs[k] === v));
    return setBlockType(same ? nodes.paragraph : type, same ? undefined : attrs)(state, dispatch);
  };
}

/** Splits a list item; new items of task lists are open tasks. */
const splitItem: Command = (state, dispatch) => {
  const item = ancestor(state.selection.$from, (n) => n.type === nodes.list_item);
  return splitListItem(nodes.list_item, item && item.node.attrs.checked !== null ? { checked: false } : undefined)(state, dispatch);
};

/** Enter in an empty list item ends the list. */
const liftEmptyItem: Command = (state, dispatch) => {
  const { $from, empty } = state.selection;
  if (!empty || $from.parent.content.size || !ancestor($from, (n) => n.type === nodes.list_item)) return false;
  return liftListItem(nodes.list_item)(state, dispatch);
};

/** Toggles "done" of the task item around the cursor. */
const toggleTask: Command = (state, dispatch) => {
  const item = ancestor(state.selection.$from, (n) => n.type === nodes.list_item && n.attrs.checked !== null);
  if (!item) return false;
  dispatch?.(state.tr.setNodeMarkup(item.pos, undefined, { ...item.node.attrs, checked: !item.node.attrs.checked }));
  return true;
};

/**
 * Inserts a block node at the selection; inside a table (cells hold text
 * only) it goes below the table instead of splitting it.
 */
function insertBlock(state: EditorState, node: PMNode): Transaction {
  const table = ancestor(state.selection.$from, (n) => n.type === nodes.table);
  if (!table) return state.tr.replaceSelectionWith(node);
  const after = table.pos + table.node.nodeSize;
  const tr = state.tr.insert(after, node);
  return tr.setSelection(TextSelection.near(tr.doc.resolve(after + node.nodeSize)));
}

/**
 * Inserts a horizontal rule and puts the cursor into the text after it (a
 * new empty paragraph if there is none): typing goes on below the line
 * instead of replacing the selected rule.
 */
const insertHr: Command = (state, dispatch) => {
  if (!dispatch) return true;
  const tr = insertBlock(state, nodes.horizontal_rule.create());
  // replacing the selection leaves the new rule selected when no text follows it
  const sel = tr.selection;
  const at = sel instanceof NodeSelection && sel.node.type === nodes.horizontal_rule ? sel.from
    : sel.$from.depth > 0 && sel.$from.before() > 0 && tr.doc.resolve(sel.$from.before()).nodeBefore?.type === nodes.horizontal_rule ? sel.$from.before() - 1 : -1;
  if (at >= 0) {
    const after = at + 1;
    const next = tr.doc.resolve(after).nodeAfter;
    if (!next || !next.isTextblock) tr.insert(after, nodes.paragraph.create());
    tr.setSelection(TextSelection.create(tr.doc, after + 1));
  }
  dispatch(tr.scrollIntoView());
  return true;
};

const insertTable: Command = (state, dispatch) => {
  if (isInTable(state)) return false;
  const cell = (type: NodeType) => type.createAndFill()!;
  const row = (type: NodeType) => nodes.table_row.create(null, [cell(type), cell(type), cell(type)]);
  const table = nodes.table.create(null, [row(nodes.table_header), row(nodes.table_cell), row(nodes.table_cell)]);
  if (dispatch) {
    const tr = state.tr.replaceSelectionWith(table);
    const at = inserted(tr, state, nodes.table);
    if (at >= 0) tr.setSelection(TextSelection.create(tr.doc, at + 3)); // table > row > cell
    dispatch(tr.scrollIntoView());
  }
  return true;
};

/** Position of the node of the given type that tr inserted at the selection of state (-1 if none). */
function inserted(tr: Transaction, _state: EditorState, type: NodeType): number {
  // the range the steps of tr wrote (in the new document)
  let lo = Infinity, hi = -1;
  tr.mapping.maps.forEach((m, i) => {
    const later = tr.mapping.slice(i + 1);
    m.forEach((_os, _oe, ns, ne) => { lo = Math.min(lo, later.map(ns, -1)); hi = Math.max(hi, later.map(ne, 1)); });
  });
  let found = -1;
  if (hi < 0) return found;
  // the first node of the type that lies wholly in it (not one around it)
  tr.doc.nodesBetween(lo, hi, (n, pos) => {
    if (found < 0 && n.type === type && pos >= lo && pos + n.nodeSize <= hi) found = pos;
    return found < 0;
  });
  return found;
}

/**
 * Takes over a collapsed DOM selection the editor has not read yet (a key
 * pressed right after End/Home or a click: the selectionchange event comes
 * later, keyboard commands would act at the old position).
 */
function syncSelection(v: EditorView): void {
  if (v.composing) return;
  const sel = v.dom.ownerDocument.getSelection();
  if (!sel || !sel.isCollapsed || !sel.anchorNode || !v.dom.contains(sel.anchorNode)) return;
  let pos: number;
  try { pos = v.posAtDOM(sel.anchorNode, sel.anchorOffset); } catch { return; }
  const cur = v.state.selection;
  if (pos < 0 || pos > v.state.doc.content.size || (cur.empty && cur.from === pos) || cur instanceof NodeSelection) return;
  const $pos = v.state.doc.resolve(pos);
  if (!$pos.parent.inlineContent) return;
  v.dispatch(v.state.tr.setSelection(TextSelection.create(v.state.doc, pos)));
}

/** Markdown-looking plain text (pasted text is parsed as Markdown then). */
const MD_HINT = /(^|\n)(#{1,6} |[-*+] |\d+[.)] |> |```|~~~|\|.*\||:{2,}[a-z])|\*\*\S|__\S|\[[^\]\n]+\]\([^)\n]+\)|~~\S/;

/** Attributes of an inline macro: the parameter text becomes the label. */
function inlineAttrs(c: MacroChoice, inline: boolean): { params: Record<string, string>; label?: string } {
  if (!inline) return { params: c.params };
  const { text = '', ...params } = c.params;
  return { params, label: text };
}

// ---------------------------------------------------------------- node views

type GetPos = () => number | undefined;

interface Host {
  view: () => EditorView;
  edit: (pos: number) => void;
  /** the menu of the block at pos at the point x, y (blockmenu.ts) */
  menu: (pos: number, x: number, y: number) => void;
}

/** The context menu key and Shift+F10 open the menu of a block. */
const isMenuKey = (e: KeyboardEvent) => e.key === 'ContextMenu' || (e.shiftKey && e.key === 'F10');

/** Stops the editor from handling events of controls inside node views. */
const isControl = (e: Event) => e.target instanceof Element && !!e.target.closest('.ewe-ctl');

function ctlButton(text: string, aria: string, onClick: () => void): HTMLButtonElement {
  const b = h('button', { type: 'button', class: 'ewe-ctl ewe-ctl-btn', 'aria-label': aria, title: aria }, text);
  b.addEventListener('mousedown', (e) => e.preventDefault());
  b.addEventListener('click', (e) => { e.preventDefault(); onClick(); });
  return b;
}

// what the editor knows about the macros (names, parameters, parts); views
// made before the list arrived are refreshed when it does
const macroInfos = new Map<string, MacroInfo>();
const waitingViews = new Set<{ refresh: () => void }>();
void loadMacros().then((ms) => {
  for (const m of ms) macroInfos.set(m.name, m);
  for (const v of waitingViews) v.refresh();
  waitingViews.clear();
}).catch(() => undefined);
const macroName = (name: string) => macroLabel(macroInfos.get(name)?.labels) || name;
const partsLabel = (p: MacroParts) => macroLabel(p.labels);

/** The content of part i of a new macro with parts: its title and text, or a text. */
function partBlocks(p: MacroParts, text: string): PMNode[] {
  return p.titled
    ? [nodes.heading.create({ level: 3 }, schema.text(text)), nodes.paragraph.create(null, schema.text(t('editor.macro_body')))]
    : [nodes.paragraph.create(null, schema.text(text))];
}

/** The body of a new macro with parts: two parts to fill in. */
function partsBody(p: MacroParts): PMNode[] {
  return [1, 2].map((i) => part(partBlocks(p, `${partsLabel(p)} ${i}`)));
}

/** The same as Markdown (the Markdown mode of the editor). */
function partsMarkdown(p: MacroParts): string {
  const part = (i: number) => (p.titled ? `### ${partsLabel(p)} ${i}\n\n${t('editor.macro_body')}` : `${partsLabel(p)} ${i}`);
  return `${part(1)}\n\n---\n\n${part(2)}`;
}

// the block being dragged by its head (see MacroView, handleDrop)
let blockDrag: { from: number; node: PMNode } | null = null;

// the widths a block can get by its handle (rem on the desktop; 0: full
// width), in steps, so the result fits every view (option max_width)
const WIDTHS = [16, 24, 32, 40, 48, 56, 64, 72, 0];
function widthIndex(w: number): number {
  if (!w) return WIDTHS.length - 1;
  let best = 0;
  WIDTHS.forEach((x, i) => { if (x && Math.abs(x - w) < Math.abs(WIDTHS[best] - w)) best = i; });
  return best;
}
/** the step nearest to w rem; at the right edge of the room: full width */
function nearestWidth(w: number, avail: number): number {
  if (avail && w >= avail - 1) return 0;
  const steps = WIDTHS.filter((x) => x && (!avail || x < avail));
  if (!steps.length) return 0;
  return steps.reduce((a, b) => (Math.abs(b - w) < Math.abs(a - w) ? b : a));
}
const widthText = (w: number) => (w ? t('editor.width_rem', { n: w }) : t('editor.width_full'));

// the least heights a block can get by its lower handle (rem; 0: as high as
// its content), in steps (option min_height, at most 60 like the option)
const HEIGHTS = [0, 4, 8, 12, 16, 20, 24, 32, 40, 48, 60];
/** the step nearest to h rem */
function heightIndex(hr: number): number {
  let best = 0;
  HEIGHTS.forEach((x, i) => { if (Math.abs(x - hr) < Math.abs(HEIGHTS[best] - hr)) best = i; });
  return best;
}
const heightText = (hr: number) => (hr ? t('editor.width_rem', { n: hr }) : t('editor.height_auto'));

/**
 * moveBlockAt moves the block at pos one place up (-1) or down (1) among
 * its siblings (inside the same container); it stays selected, and the move
 * is announced. Returns false at the start or end.
 */
function moveBlockAt(view: EditorView, pos: number, dir: -1 | 1): boolean {
  const { doc } = view.state;
  const $pos = doc.resolve(pos);
  const node = doc.nodeAt(pos);
  const parent = $pos.parent;
  const index = $pos.index();
  if (!node) return false;
  if (dir < 0 ? index === 0 : index >= parent.childCount - 1) {
    announce(t(dir < 0 ? 'editor.move_first' : 'editor.move_last'));
    return false;
  }
  const other = parent.child(index + dir);
  const tr = view.state.tr.delete(pos, pos + node.nodeSize);
  const target = dir < 0 ? pos - other.nodeSize : pos + other.nodeSize;
  tr.insert(target, node);
  if (NodeSelection.isSelectable(node)) tr.setSelection(NodeSelection.create(tr.doc, target));
  else tr.setSelection(TextSelection.near(tr.doc.resolve(target + 1)));
  view.dispatch(tr.scrollIntoView());
  view.focus();
  announce(t(dir < 0 ? 'editor.moved_up' : 'editor.moved_down'));
  return true;
}

/** moveBlock: the command behind Alt+ArrowUp/Down – the selected block, or
 * the block of the cursor that is directly in the page or in a block; when
 * that one cannot go further (the only text in a block), the block around
 * it moves. */
function moveBlock(dir: -1 | 1): Command {
  return (state, dispatch, view) => {
    const sel = state.selection;
    const candidates: number[] = [];
    if (sel instanceof NodeSelection && !sel.node.isInline) candidates.push(sel.from);
    const $f = sel.$from;
    for (let d = $f.depth; d >= 1; d--) {
      const up = $f.node(d - 1).type;
      // a block in the page or in a part, or a part among the parts of its block
      if (up === nodes.doc || up === nodes.macro_part || up === nodes.macro) candidates.push($f.before(d));
    }
    if (!candidates.length || !view) return false;
    const canMove = (pos: number) => {
      const $p = state.doc.resolve(pos);
      const i = $p.index();
      return dir < 0 ? i > 0 : i < $p.parent.childCount - 1;
    };
    const pos = candidates.find(canMove) ?? candidates[0];
    if (dispatch) moveBlockAt(view, pos, dir);
    return true;
  };
}

class MacroView implements NodeView {
  dom: HTMLElement;
  contentDOM?: HTMLElement;
  private title: HTMLElement;
  private info: HTMLElement;
  private addPart: HTMLButtonElement;
  private picture: HTMLElement | null = null;
  private pictureOf = '';
  private sizer: HTMLElement;
  private hsizer: HTMLElement;
  // a container: the place of its body, and the frame of the page around it
  private bodyHost: HTMLElement | null = null;
  private frame: PartFrame | null = null;
  private frameOf = '';
  constructor(private node: PMNode, private host: Host, private getPos: GetPos) {
    this.title = h('span', { class: 'ewe-macro-name' });
    this.info = h('span', { class: 'ewe-macro-params' });
    this.addPart = ctlButton('+', '', () => this.newPart());
    this.addPart.classList.add('ewe-macro-addpart');
    // moving: drag the head with the mouse, or the buttons and Alt+Arrow
    // keys (WCAG 2.5.7: never only by dragging)
    const grip = h('span', { class: 'ewe-macro-grip', 'aria-hidden': 'true', title: t('editor.macro_drag') }, '⠿');
    const head = h('div', { class: 'ewe-macro-head ewe-ctl', contenteditable: 'false', draggable: 'true' },
      grip, h('span', { 'aria-hidden': 'true' }, '⚙ '), this.title, ' ', this.info, this.addPart,
      ctlButton('↑', t('editor.move_up'), () => this.at((p) => moveBlockAt(host.view(), p, -1))),
      ctlButton('↓', t('editor.move_down'), () => this.at((p) => moveBlockAt(host.view(), p, 1))),
      ctlButton('✎', t('editor.macro_edit'), () => this.at((p) => host.edit(p))),
      ctlButton('×', t('editor.macro_remove'), () => this.at((p) => {
        const v = host.view();
        v.dispatch(v.state.tr.delete(p, p + this.node.nodeSize));
        v.focus();
        announce(t('editor.removed'));
      })));
    this.dom = h('div', { class: ['ewe-macro', node.attrs.leaf && 'ewe-macro--leaf'], role: 'group' }, head);
    // with the focus on a button of the head: the menu of this block
    head.addEventListener('keydown', (e) => {
      if (!isMenuKey(e)) return;
      e.preventDefault();
      const r = head.getBoundingClientRect();
      this.at((p) => host.menu(p, r.left + 16, r.bottom));
    });
    head.addEventListener('dragstart', (e) => {
      const p = this.getPos();
      const from = e.target instanceof Element ? e.target : (e.target as Node | null)?.parentElement;
      if (p === undefined || !e.dataTransfer || from?.closest('button')) { e.preventDefault(); return; }
      const v = host.view();
      const sel = NodeSelection.create(v.state.doc, p);
      v.dispatch(v.state.tr.setSelection(sel));
      e.dataTransfer.effectAllowed = 'move';
      e.dataTransfer.setData('text/plain', macroName(this.node.attrs.name as string));
      e.dataTransfer.setDragImage(this.dom, 12, 12);
      // the drop moves it (handleDrop); Escape or a drop elsewhere: nothing
      blockDrag = { from: p, node: this.node };
      (v as unknown as { dragging: unknown }).dragging = { slice: sel.content(), move: true, node: sel };
    });
    head.addEventListener('dragend', () => { setTimeout(() => { blockDrag = null; }, 0); });
    if (node.attrs.leaf) {
      // what the page will show; a picture only (not focusable, not clickable)
      this.picture = h('div', { class: 'ewe-macro-picture ew-content', contenteditable: 'false', inert: true, hidden: true });
      this.dom.append(this.picture);
    } else {
      this.contentDOM = h('div', { class: 'ewe-macro-body' });
      this.bodyHost = h('div', { class: 'ewe-macro-bodyhost' }, this.contentDOM);
      this.dom.append(this.bodyHost);
    }
    // the width: a handle at the right edge, by mouse or with the arrow keys
    // (a slider; saved as the option "max_width", the same as in Options)
    this.sizer = h('div', { class: 'ewe-macro-size ewe-ctl', contenteditable: 'false', role: 'slider', tabindex: '0',
      'aria-valuemin': '0', 'aria-valuemax': String(WIDTHS.length - 1), title: t('editor.width_help') });
    this.dom.append(this.sizer);
    this.sizer.addEventListener('keydown', (e) => {
      const i = widthIndex(this.width());
      const to = e.key === 'ArrowLeft' || e.key === 'ArrowDown' ? i - 1 : e.key === 'ArrowRight' || e.key === 'ArrowUp' ? i + 1
        : e.key === 'Home' ? 0 : e.key === 'End' ? WIDTHS.length - 1 : -2;
      if (to === -2) return;
      e.preventDefault();
      if (to >= 0 && to < WIDTHS.length) this.setWidth(WIDTHS[to]);
    });
    this.sizer.addEventListener('pointerdown', (e) => {
      e.preventDefault();
      this.sizer.setPointerCapture(e.pointerId);
      const left = this.dom.getBoundingClientRect().left;
      const rem = parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
      const avail = (this.dom.parentElement?.getBoundingClientRect().width ?? 0) / rem;
      let w = this.width();
      const move = (ev: PointerEvent) => {
        w = nearestWidth((ev.clientX - left) / rem, avail);
        this.dom.style.maxWidth = w ? `${w}rem` : '';
        this.sizer.setAttribute('aria-valuetext', widthText(w));
      };
      const up = () => {
        this.sizer.removeEventListener('pointermove', move);
        this.sizer.removeEventListener('pointerup', up);
        this.sizer.removeEventListener('pointercancel', up);
        this.setWidth(w);
      };
      this.sizer.addEventListener('pointermove', move);
      this.sizer.addEventListener('pointerup', up);
      this.sizer.addEventListener('pointercancel', up);
    });
    // the least height: a handle at the lower edge (a slider; saved as the
    // option "min_height", the same as in Options)
    this.hsizer = h('div', { class: 'ewe-macro-hsize ewe-ctl', contenteditable: 'false', role: 'slider', tabindex: '0',
      'aria-orientation': 'vertical', 'aria-valuemin': '0', 'aria-valuemax': String(HEIGHTS.length - 1), title: t('editor.height_help') });
    this.dom.append(this.hsizer);
    this.hsizer.addEventListener('keydown', (e) => {
      const i = heightIndex(this.optNumber('min_height'));
      const to = e.key === 'ArrowLeft' || e.key === 'ArrowDown' ? i - 1 : e.key === 'ArrowRight' || e.key === 'ArrowUp' ? i + 1
        : e.key === 'Home' ? 0 : e.key === 'End' ? HEIGHTS.length - 1 : -2;
      if (to === -2) return;
      e.preventDefault();
      if (to >= 0 && to < HEIGHTS.length) this.setHeight(HEIGHTS[to]);
    });
    this.hsizer.addEventListener('pointerdown', (e) => {
      e.preventDefault();
      this.hsizer.setPointerCapture(e.pointerId);
      const top = this.dom.getBoundingClientRect().top;
      const rem = parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
      let hr = this.optNumber('min_height');
      const move = (ev: PointerEvent) => {
        hr = HEIGHTS[heightIndex((ev.clientY - top) / rem)];
        this.dom.style.minHeight = hr ? `${hr}rem` : '';
        this.hsizer.setAttribute('aria-valuetext', heightText(hr));
      };
      const up = () => {
        this.hsizer.removeEventListener('pointermove', move);
        this.hsizer.removeEventListener('pointerup', up);
        this.hsizer.removeEventListener('pointercancel', up);
        this.setHeight(hr);
      };
      this.hsizer.addEventListener('pointermove', move);
      this.hsizer.addEventListener('pointerup', up);
      this.hsizer.addEventListener('pointercancel', up);
    });
    if (!macroInfos.size) waitingViews.add(this);
    this.render();
  }
  refresh() { this.render(); }
  /** the width on the desktop in rem (0: full width) from the options */
  private width(): number { return this.optNumber('max_width'); }
  /** a size option in rem on the desktop (0: none) */
  private optNumber(key: 'max_width' | 'min_height'): number {
    try {
      const v = decodeOptions(String((this.node.attrs.params as Record<string, string>).options ?? ''))[key];
      const n = typeof v === 'object' && v ? Number((v as Record<string, unknown>).desktop ?? 0) : Number(v ?? 0);
      return Number.isFinite(n) ? n : 0;
    } catch { return 0; }
  }
  private setWidth(w: number) {
    this.setSize('max_width', w, () => t('editor.width_set', { width: widthText(w) }));
  }
  private setHeight(hr: number) {
    this.setSize('min_height', hr, () => t('editor.height_set', { height: heightText(hr) }));
  }
  /** sets a size option for the desktop and keeps the other views */
  private setSize(key: 'max_width' | 'min_height', n: number, said: () => string) {
    const params = { ...(this.node.attrs.params as Record<string, string>) };
    let o: BlockOptions;
    try { o = decodeOptions(params.options ?? ''); } catch { announce(t('editor.size_bad_options')); return; }
    const cur = o[key];
    if (typeof cur === 'object' && cur && !Array.isArray(cur)) {
      const views = { ...(cur as Record<string, number>) };
      if (n) views.desktop = n; else delete views.desktop;
      if (Object.keys(views).length) o[key] = views as BlockOptions['max_width'];
      else delete o[key];
    } else if (n) o[key] = n;
    else delete o[key];
    const text = encodeOptions(o);
    if (text) params.options = text; else delete params.options;
    this.at((p) => {
      const v = this.host.view();
      v.dispatch(v.state.tr.setNodeMarkup(p, null, { ...this.node.attrs, params }));
      announce(said());
    });
  }
  private at(fn: (pos: number) => void) {
    const p = this.getPos();
    if (p !== undefined) fn(p);
  }
  private render() {
    const name = this.node.attrs.name as string;
    const info = macroInfos.get(name);
    const label = macroName(name);
    this.title.textContent = label;
    // the settings in words only where no picture shows the result (the
    // pencil opens them)
    this.info.textContent = this.picture && info?.picture ? '' : paramSummary(info, this.node.attrs.params as Record<string, string>, uiLang());
    // cut off with an ellipsis when long: the full text on hover
    if (this.info.textContent) this.info.title = this.info.textContent; else this.info.removeAttribute('title');
    this.dom.setAttribute('aria-label', t('editor.macro_named', { name: label }));
    this.dom.dataset.macro = name;
    const w = this.width();
    this.dom.style.maxWidth = w ? `${w}rem` : '';
    this.sizer.setAttribute('aria-label', t('editor.width_of', { name: label }));
    this.sizer.setAttribute('aria-valuenow', String(widthIndex(w)));
    this.sizer.setAttribute('aria-valuetext', widthText(w));
    const hr = this.optNumber('min_height');
    this.dom.style.minHeight = hr ? `${hr}rem` : '';
    this.hsizer.setAttribute('aria-label', t('editor.height_of', { name: label }));
    this.hsizer.setAttribute('aria-valuenow', String(heightIndex(hr)));
    this.hsizer.setAttribute('aria-valuetext', heightText(hr));
    // inline blocks and blocks without options have no width and height
    this.sizer.hidden = info !== undefined && !info.params?.some((x) => x.name === 'options');
    this.hsizer.hidden = this.sizer.hidden;
    const parts = !this.node.attrs.leaf ? info?.parts : undefined;
    this.addPart.hidden = !parts;
    this.dom.classList.toggle('ewe-macro--parts', !!parts);
    if (parts) {
      const add = t('editor.part_add', { part: partsLabel(parts) });
      this.addPart.textContent = `+ ${partsLabel(parts)}`;
      this.addPart.setAttribute('aria-label', add);
      this.addPart.title = add;
      // the rule between two parts says what it is (on the outer element:
      // a change of the editable body would make the editor read it again)
      const next = JSON.stringify(t('editor.part_next', { part: partsLabel(parts) }));
      if (this.dom.style.getPropertyValue('--ewe-part') !== next) this.dom.style.setProperty('--ewe-part', next);
    }
    if (this.picture && info?.picture) this.showPicture();
    if (this.contentDOM && info) this.showFrame();
    this.lookParts();
  }
  /** Asks for the frame of the page around the parts (see partframe.ts). */
  private showFrame() {
    const count = this.node.childCount;
    const src = frameSource(this.node.attrs.name as string, this.node.attrs.params as Record<string, string>, count);
    if (src === this.frameOf) return;
    this.frameOf = src;
    macroPicture(src, (html) => {
      if (this.frameOf !== src) return; // changed meanwhile
      this.useFrame(html ? readFrame(html, count) : null);
    });
  }
  /** Puts the body into the frame (or back into the plain layout). */
  private useFrame(next: PartFrame | null) {
    const body = this.contentDOM!;
    if (next && this.frame && mergeFrame(this.frame, next, body)) {
      this.lookParts();
      return;
    }
    const v = this.host.view();
    const sel = v.hasFocus() && body.contains(document.getSelection()?.anchorNode ?? null) ? v.state.selection : null;
    if (next) {
      this.bodyHost!.replaceChildren(next.el);
      next.slot.replaceWith(body);
    } else this.bodyHost!.replaceChildren(body);
    this.frame = next;
    this.dom.classList.toggle('ewe-macro--framed', !!next);
    this.lookParts();
    // the body moved: the cursor of the person typing goes back where it was
    if (sel) {
      try {
        const a = v.domAtPos(sel.anchor), hd = v.domAtPos(sel.head);
        document.getSelection()?.setBaseAndExtent(a.node, a.offset, hd.node, hd.offset);
      } catch { v.focus(); }
    }
  }
  /** Gives each part the look of its place in the frame. */
  private lookParts() {
    if (!this.contentDOM) return;
    const cells = this.frame?.cells ?? [];
    Array.from(this.contentDOM.children).forEach((el, i) => partViews.get(el)?.look(this.frame ? cells[Math.min(i, cells.length - 1)] ?? null : null));
  }
  private showPicture() {
    const pic = this.picture!;
    let src: string;
    try { src = serialize(nodes.doc.create(null, this.node)); } catch { return; }
    if (src === this.pictureOf) return;
    this.pictureOf = src;
    pic.classList.add('ewe-macro-picture--loading');
    macroPicture(src, (html) => {
      if (this.pictureOf !== src) return; // changed meanwhile
      pic.classList.remove('ewe-macro-picture--loading');
      pic.innerHTML = html ?? ''; // rendered and sanitized by the server, like the page itself
      hydrateIcons(pic); // the icons get their files (as on the page)
      pic.hidden = !html?.trim();
    });
  }
  /** Adds a part at the end of the body and selects its title (or text). */
  private newPart() {
    const parts = macroInfos.get(this.node.attrs.name as string)?.parts;
    const p = this.getPos();
    if (!parts || p === undefined) return;
    const v = this.host.view();
    const text = `${partsLabel(parts)} ${this.node.childCount + 1}`;
    const add = part(partBlocks(parts, text));
    const end = p + this.node.nodeSize - 1; // the end of the body
    const tr = v.state.tr.insert(end, add);
    const start = end + 2; // inside the title (or text) of the new part
    tr.setSelection(TextSelection.create(tr.doc, start, start + text.length));
    v.dispatch(tr.scrollIntoView());
    v.focus();
    announce(t('editor.part_added', { part: text }));
  }
  update(node: PMNode): boolean {
    if (node.type !== this.node.type || node.attrs.leaf !== this.node.attrs.leaf) return false;
    this.node = node;
    this.render();
    // parts drawn anew by the editor get their look after it drew them
    queueMicrotask(() => this.lookParts());
    return true;
  }
  destroy() { waitingViews.delete(this); }
  // controls are ours, but dropping a moved block onto a head is the editor's
  stopEvent(e: Event): boolean { return isControl(e) && !['dragover', 'dragenter', 'drop'].includes(e.type); }
  ignoreMutation(m: ViewMutationRecord): boolean {
    return m.type !== 'selection' && !(this.contentDOM && this.contentDOM.contains(m.target));
  }
}

type ViewMutationRecord = MutationRecord | { type: 'selection'; target: Node };

/** Inline atoms (inline macros, inline HTML) and HTML blocks: a chip with an edit button. */
class ChipView implements NodeView {
  dom: HTMLElement;
  private text: HTMLElement;
  constructor(private node: PMNode, host: Host, private getPos: GetPos) {
    const block = node.type === nodes.html_block;
    this.text = h(block ? 'pre' : 'span', { class: 'ewe-chip-text' });
    this.dom = h(block ? 'div' : 'span', { class: ['ewe-chip', block && 'ewe-chip--block', `ewe-${node.type.name}`], contenteditable: 'false' },
      this.text, ctlButton('✎', '', () => { const p = this.getPos(); if (p !== undefined) host.edit(p); }));
    this.dom.addEventListener('keydown', (e) => {
      if (!isMenuKey(e)) return;
      e.preventDefault();
      const r = this.dom.getBoundingClientRect();
      const p = this.getPos();
      if (p !== undefined) host.menu(p, r.left, r.bottom);
    });
    this.render();
  }
  private render() {
    const a = this.node.attrs;
    let txt: string, aria: string;
    if (this.node.type === nodes.macro_inline) {
      const name = macroName(a.name as string);
      txt = `⚙ ${name}${a.label ? `: ${a.label as string}` : ''}`;
      aria = t('editor.macro_edit_named', { name });
      this.dom.dataset.macro = a.name as string;
    } else {
      txt = a.html as string;
      aria = t('editor.html_edit');
      this.dom.setAttribute('aria-label', t('editor.html'));
    }
    this.text.textContent = txt;
    const btn = this.dom.querySelector('button')!;
    btn.setAttribute('aria-label', aria);
    btn.title = aria;
  }
  update(node: PMNode): boolean {
    if (node.type !== this.node.type) return false;
    this.node = node;
    this.render();
    return true;
  }
  stopEvent(e: Event): boolean { return isControl(e); }
  ignoreMutation(): boolean { return true; }
}

/** List items with a checkbox (task lists). */
class TaskItemView implements NodeView {
  dom: HTMLElement;
  contentDOM: HTMLElement;
  private box: HTMLInputElement;
  constructor(private node: PMNode, view: EditorView, getPos: GetPos) {
    this.box = h('input', { type: 'checkbox', class: 'ewe-ctl', 'aria-label': t('editor.task_done') });
    this.box.addEventListener('change', () => {
      const p = getPos();
      if (p === undefined) return;
      view.dispatch(view.state.tr.setNodeMarkup(p, undefined, { ...this.node.attrs, checked: this.box.checked }));
    });
    this.contentDOM = h('div', { class: 'ewe-task-body' });
    this.dom = h('li', { class: 'ewe-task' }, h('span', { class: 'ewe-task-box', contenteditable: 'false' }, this.box), this.contentDOM);
    this.render();
  }
  private render() {
    this.box.checked = !!this.node.attrs.checked;
    this.dom.dataset.checked = String(!!this.node.attrs.checked);
  }
  update(node: PMNode): boolean {
    if (node.type !== this.node.type || node.attrs.checked === null) return false;
    this.node = node;
    this.render();
    return true;
  }
  stopEvent(e: Event): boolean { return isControl(e); }
  ignoreMutation(m: ViewMutationRecord): boolean { return m.type !== 'selection' && !this.contentDOM.contains(m.target); }
}

// ---------------------------------------------------------------- toolbar

/** Names of the buttons for the choice of the site and categories
 * (content.EditorTools); buttons not listed have their id as name. */
const TOOL_NAMES: Record<string, string> = {
  row_before: 'table_edit', row_after: 'table_edit', col_before: 'table_edit', col_after: 'table_edit',
  row_delete: 'table_edit', col_delete: 'table_edit', table_delete: 'table_edit', cell_color: 'table_edit',
  code_settings: 'block',
};

interface Tool {
  id: string;
  icon: string;
  key: string;
  /** label (instead of the translation of key) */
  label?: string;
  shortcut?: string;
  run: (v: EditorView) => void;
  active?: (s: EditorState) => boolean;
  enabled?: (s: EditorState) => boolean;
  /** Shown only while this holds (table tools). */
  when?: (s: EditorState) => boolean;
  /** Available in Markdown mode, too. */
  markdown?: boolean;
}

const mod = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘' : 'Ctrl';
const cmdTool = (c: Command) => (v: EditorView) => { c(v.state, v.dispatch, v); v.focus(); };

// ---------------------------------------------------------------- editor

/** Creates the editor inside container. */
/** Whether pos lies inside a fenced code block of src. */
function inFence(src: string, pos: number): boolean {
  let open = false;
  for (const line of src.slice(0, pos).split('\n').slice(0, -1)) if (/^\s{0,3}(```|~~~)/.test(line)) open = !open;
  return open;
}

/** Where character pos of a text field is on the screen (a hidden copy of
 * the field measures it). */
function caretRect(ta: HTMLTextAreaElement, pos: number): { left: number; bottom: number } {
  const cs = getComputedStyle(ta);
  const copy = document.createElement('div');
  for (const p of ['font', 'lineHeight', 'letterSpacing', 'padding', 'border', 'boxSizing', 'width', 'whiteSpace', 'wordWrap', 'tabSize'] as const) copy.style[p] = cs[p];
  copy.style.position = 'absolute';
  copy.style.visibility = 'hidden';
  copy.style.whiteSpace = 'pre-wrap';
  copy.style.overflowWrap = 'break-word';
  copy.textContent = ta.value.slice(0, pos);
  const mark = document.createElement('span');
  mark.textContent = '\u200b';
  copy.append(mark);
  document.body.append(copy);
  const r = ta.getBoundingClientRect();
  const left = r.left + mark.offsetLeft - ta.scrollLeft;
  const bottom = r.top + mark.offsetTop + mark.offsetHeight - ta.scrollTop;
  copy.remove();
  return { left, bottom: Math.min(bottom, r.bottom) };
}

export function createMarkdownEditor(container: HTMLElement, opts: MarkdownEditorOptions): MarkdownEditor {
  let mode: EditorMode = opts.mode ?? (() => { try { return localStorage.getItem(MODE_KEY) === 'markdown' ? 'markdown' : 'visual'; } catch { return 'visual'; } })();
  let escaped = false;
  const helpId = uid('ewe-help');
  // the live preview beside the editor (created with the DOM below); every
  // change of the content, own or of others, renders it again
  let preview: LivePreview | null = null;
  const changed = () => { opts.onChange?.(); preview?.changed(); };

  // ------------------------------------------------ dialogs (need the view)

  const linkDialog = async (v: EditorView) => {
    const { state } = v;
    const { from, to, empty, $from } = state.selection;
    let range = { from, to };
    let href = '';
    const link = marks.link.isInSet($from.marks()) ?? (empty ? null : state.doc.rangeHasMark(from, to, marks.link) ? marks.link.create({ href: '' }) : null);
    if (link && empty) {
      // the whole link around the cursor
      const parent = $from.parent, start = $from.start();
      let s = $from.parentOffset, e = $from.parentOffset;
      parent.forEach((child, off) => {
        if (off <= $from.parentOffset && off + child.nodeSize >= $from.parentOffset && link.isInSet(child.marks)) { s = Math.min(s, off); e = Math.max(e, off + child.nodeSize); }
      });
      range = { from: start + s, to: start + e };
    }
    if (link) href = (link.attrs.href as string) || (state.doc.nodeAt(from)?.marks.find((m) => m.type === marks.link)?.attrs.href as string) || '';
    const url = textInput({ value: href, type: 'url', placeholder: 'https://' });
    const text = textInput({ value: '' });
    const fields = [field(t('editor.link_url'), url, { help: t('editor.link_help') })];
    if (range.from === range.to) fields.push(field(t('editor.link_text'), text));
    const res = await ask(t('editor.link'), fields, t('common.apply'), () => {
      const v2 = url.value.trim();
      if (v2 && !/^(https?:\/\/|mailto:|\/|#)/i.test(v2)) throw new Error(t('editor.link_invalid'));
      return { href: v2, text: text.value.trim() };
    });
    if (!res) return v.focus();
    let tr = v.state.tr;
    if (!res.href) tr = tr.removeMark(range.from, range.to, marks.link);
    else if (range.from === range.to) {
      const node = schema.text(res.text || res.href, [marks.link.create({ href: res.href })]);
      tr = tr.replaceSelectionWith(node, false);
    } else tr = tr.removeMark(range.from, range.to, marks.link).addMark(range.from, range.to, marks.link.create({ href: res.href }));
    v.dispatch(tr.scrollIntoView());
    v.focus();
  };

  const imageDialog = async (v: EditorView, pos?: number) => {
    const existing = pos === undefined ? null : v.state.doc.nodeAt(pos);
    let src = existing?.attrs.src as string | undefined;
    let alt0 = (existing?.attrs.alt as string | undefined) ?? '';
    if (!existing) {
      const m = await pickMedium();
      if (!m) return v.focus();
      if (!isImage(m)) {
        const name = m.title || m.name;
        v.dispatch(v.state.tr.replaceSelectionWith(schema.text(name, [marks.link.create({ href: `/api/v1/media/${m.id}/view` })]), false));
        return v.focus();
      }
      src = mediaURL(m);
      alt0 = m.alt;
    }
    const alt = textInput({ maxlength: 300, value: alt0 });
    // the size shown: empty is as large as the image; with one value the
    // other follows the picture
    const sizeInput = (n: unknown) => {
      const i = textInput({ type: 'number', value: n ? String(n) : '' });
      i.min = '1';
      i.max = String(MAX_IMAGE_SIZE);
      i.step = '1';
      i.inputMode = 'numeric';
      return i;
    };
    const width = sizeInput(existing?.attrs.width);
    const height = sizeInput(existing?.attrs.height);
    const res = await ask(t('editor.image'), [field(t('editor.image_alt'), alt, { required: true, help: t('editor.image_alt_help') }),
      field(t('editor.image_width'), width, { help: t('editor.image_size_help', { max: MAX_IMAGE_SIZE }) }),
      field(t('editor.image_height'), height, { help: t('editor.image_size_help', { max: MAX_IMAGE_SIZE }) })], t('common.apply'), () => {
      for (const i of [width, height]) {
        if (i.value.trim() !== '' && imageSize(i.value.trim()) === null) {
          throw new Error(t('editor.image_size_invalid', { max: MAX_IMAGE_SIZE }));
        }
      }
      return { alt: alt.value.trim(), width: imageSize(width.value.trim()), height: imageSize(height.value.trim()) };
    });
    if (res === null) return v.focus();
    const tr = existing && pos !== undefined
      ? v.state.tr.setNodeMarkup(pos, undefined, { ...existing.attrs, ...res })
      : v.state.tr.replaceSelectionWith(nodes.image.create({ src, ...res }));
    v.dispatch(tr.scrollIntoView());
    v.focus();
  };

  const htmlDialog = async (v: EditorView, pos: number) => {
    const node = v.state.doc.nodeAt(pos);
    if (!node) return;
    const ta = textArea({ value: node.attrs.html as string, rows: 10 });
    ta.classList.add('ewe-mono');
    const res = await ask(t('editor.html_edit'), [h('p', { class: 'ew-help' }, t('editor.html_help')), field(t('editor.html'), ta)], t('common.apply'), () => ta.value);
    if (res === null) return v.focus();
    const tr = res.trim() === '' ? v.state.tr.delete(pos, pos + node.nodeSize) : v.state.tr.setNodeMarkup(pos, undefined, { html: res });
    v.dispatch(tr);
    v.focus();
  };

  const macroEdit = async (v: EditorView, pos: number) => {
    const node = v.state.doc.nodeAt(pos);
    if (!node) return;
    const inline = node.type === nodes.macro_inline;
    const params = node.attrs.params as Record<string, string>;
    try {
      const c = await macroDialog({ name: node.attrs.name as string, params: inline ? { ...params, text: node.attrs.label as string } : params });
      if (c) {
        const cur = v.state.doc.nodeAt(pos);
        if (cur && cur.type === node.type) v.dispatch(v.state.tr.setNodeMarkup(pos, undefined, { ...cur.attrs, ...inlineAttrs(c, inline) }));
      }
    } catch (e) {
      toast(String((e as Error).message ?? e), 'error');
    }
    v.focus();
  };

  /** Inserts a macro (wrapping the selected blocks for macros with a body). */
  // block templates: insert one at the cursor, save the selection as one
  const snippetInsert = async (v: EditorView, id: number) => {
    const src = await blockTemplateSource(id);
    if (src === null) return mode === 'visual' ? v.focus() : textarea.focus();
    if (mode === 'markdown') {
      textarea.setRangeText(`\n${src.trim()}\n`, textarea.selectionStart, textarea.selectionEnd, 'end');
      binding?.changed();
      textarea.focus();
      changed();
      return;
    }
    const doc = parse(src);
    v.dispatch(v.state.tr.replaceSelection(new Slice(doc.content, 0, 0)).scrollIntoView());
    v.focus();
    announce(t('blocktpl.inserted'));
  };
  const snippetSave = (v: EditorView) => {
    const src = mode === 'markdown'
      ? textarea.value.slice(textarea.selectionStart, textarea.selectionEnd)
      : serialize(v.state.doc.cut(v.state.selection.from, v.state.selection.to));
    if (!src.trim()) { toast(t('blocktpl.select_first'), 'error'); return; }
    saveBlockTemplate(src);
  };
  // the selection becomes a block of its own (an element of the type Block
  // in this category) and is included here: changed once, it changes
  // wherever it is included
  const shareSelection = (v: EditorView) => {
    const from = mode === 'markdown' ? textarea.selectionStart : v.state.selection.from;
    const to = mode === 'markdown' ? textarea.selectionEnd : v.state.selection.to;
    const src = mode === 'markdown' ? textarea.value.slice(from, to) : serialize(v.state.doc.cut(from, to));
    if (!src.trim()) { toast(t('blocktpl.select_first'), 'error'); return; }
    const title = textInput({ required: true, maxlength: 200 });
    formDialog(t('editor.block_share'), [h('p', { class: 'ew-help' }, t('editor.block_share_help')), field(t('common.title'), title, { required: true })], t('common.save'), async () => {
      if (!title.value.trim()) throw new Error(t('error.title_required'));
      const el = await api.post<{ id: number }>('elements', { category_id: currentCategory(), type: 'core.block', title: title.value.trim(), lang: state.lang, body: { format: 'markdown', source: src } });
      const params = { page: String(el.id), title: 'false' };
      if (mode === 'markdown') {
        textarea.setRangeText(`\n::include${formatAttrs(params)}\n`, from, to, 'end');
        binding?.changed();
        changed();
      } else {
        // the selection may have moved while the dialog was open: replace what was chosen
        const node = nodes.macro.create({ name: 'include', params, leaf: true });
        const tr = v.state.tr.replaceRangeWith(Math.min(from, v.state.doc.content.size), Math.min(to, v.state.doc.content.size), node);
        v.dispatch(tr.scrollIntoView());
      }
      announce(t('editor.block_shared'));
    });
  };
  let shownTool: (name: string) => boolean = () => true;
  // the menu "Insert block": a block, a block template, or the selection
  // saved as a template
  const blockMenu = async (v: EditorView) => {
    const templates = shownTool('snippet');
    const hasSelection = mode === 'markdown' ? textarea.selectionStart !== textarea.selectionEnd : !v.state.selection.empty;
    let c;
    try {
      c = await chooseBlock({ macros: shownTool('macro'), templates, canSave: templates && hasSelection, canShare: hasSelection && shownTool('macro') && currentCategory() > 0 });
    } catch (e) {
      toast(String((e as Error).message ?? e), 'error');
      return;
    }
    if (!c) return mode === 'visual' ? v.focus() : textarea.focus();
    if ('macro' in c) return macroInsert(v, c.macro);
    if ('template' in c) return snippetInsert(v, c.template);
    if ('share' in c) return shareSelection(v);
    if ('task' in c) return taskInsert(v);
    snippetSave(v);
  };
  // a task item with people and a due date, written for the person
  const taskInsert = async (v: EditorView) => {
    const selected = mode === 'markdown'
      ? textarea.value.slice(textarea.selectionStart, textarea.selectionEnd)
      : v.state.doc.textBetween(v.state.selection.from, v.state.selection.to, ' ');
    const src = await taskDialog(selected.includes('\n') ? '' : selected.trim());
    if (!src) return mode === 'visual' ? v.focus() : textarea.focus();
    if (mode === 'markdown') {
      const start = textarea.selectionStart, end = textarea.selectionEnd;
      const pre = start > 0 && textarea.value[start - 1] !== '\n' ? '\n' : '';
      textarea.setRangeText(`${pre}${src}\n`, start, end, 'end');
      binding?.changed();
      textarea.focus();
      changed();
      return;
    }
    const list = parse(src).firstChild;
    if (list) v.dispatch(insertBlock(v.state, list).scrollIntoView());
    v.focus();
    announce(t('editor.task_inserted'));
  };
  // a command of an extension: its form, then the Markdown the wiki
  // returns, inserted at the cursor (or for the selection) like typed text
  const commandInsert = async (v: EditorView, c: EditorCommand) => {
    const selected = mode === 'markdown'
      ? textarea.value.slice(textarea.selectionStart, textarea.selectionEnd)
      : v.state.doc.textBetween(v.state.selection.from, v.state.selection.to, '\n');
    const params = await commandForm(c);
    if (!params) return mode === 'visual' ? v.focus() : textarea.focus();
    let md: string;
    try {
      md = await runCommand(c, opts.elementId ?? 0, selected, params);
    } catch (e) {
      toast(String((e as Error).message ?? e), 'error');
      return mode === 'visual' ? v.focus() : textarea.focus();
    }
    if (!md) return mode === 'visual' ? v.focus() : textarea.focus();
    if (mode === 'markdown') {
      textarea.setRangeText(md, textarea.selectionStart, textarea.selectionEnd, 'end');
      binding?.changed();
      textarea.focus();
      changed();
    } else {
      // a single paragraph joins the text at the cursor; blocks stay blocks
      const doc = parse(md);
      v.dispatch(v.state.tr.replaceSelection(Slice.maxOpen(doc.content)).scrollIntoView());
      v.focus();
    }
    announce(t('editor.command_inserted'));
  };
  // what a suggestion while typing leads to
  const suggestRun = (v: EditorView, c: SuggestChoice) => {
    if ('command' in c) return commandInsert(v, c.command);
    if ('macro' in c) return macroInsert(v, c.macro);
    if ('task' in c) return taskInsert(v);
    return blockMenu(v);
  };
  // suggestions of blocks while typing in the visual editor: "/" at the
  // start of a paragraph or ":name"
  let suggestAt = { from: 0, to: 0, typed: '' };
  let visualSuggest: Suggest | null = null;
  const typedInView = (st: EditorState) => {
    const sel = st.selection;
    const p = sel.$from.parent;
    if (!sel.empty || !p.isTextblock || p.type === nodes.code_block) return null;
    const q = suggestQuery(p.textBetween(0, sel.$from.parentOffset, undefined, '\ufffc'));
    return q ? { from: sel.from - q.length, to: sel.from, query: q.query, slash: q.slash, typed: `${sel.from - q.length}:${q.query}` } : null;
  };
  const suggestPlugin = new Plugin({
    view: (v) => {
      const sg = new Suggest(v.dom, (c) => {
        const { from, to } = suggestAt;
        if (to <= v.state.doc.content.size && from < to) v.dispatch(v.state.tr.delete(from, to));
        void suggestRun(v, c);
      });
      visualSuggest = sg;
      const update = (ev: EditorView) => {
        const q = mode === 'visual' && ev.hasFocus() && ev.editable ? typedInView(ev.state) : null;
        if (!q || q.typed === sg.dismissed) {
          if (!q) sg.dismissed = '';
          if (sg.open) sg.close();
          return;
        }
        suggestAt = q;
        const at = ev.coordsAtPos(q.from);
        void sg.show(q.query, at, q.slash);
      };
      return { update, destroy: () => { sg.close(); if (visualSuggest === sg) visualSuggest = null; } };
    },
    props: {
      handleKeyDown: (_v, e) => visualSuggest?.key(e, suggestAt.typed) ?? false,
      handleDOMEvents: { blur: () => { window.setTimeout(() => { if (!view.hasFocus()) visualSuggest?.close(); }, 150); return false; } },
    },
  });
  // an emoji as text (visual and Markdown mode)
  const emojiInsert = async (v: EditorView) => {
    let e: string | null;
    try {
      e = await emojiDialog();
    } catch (err) {
      toast(String((err as Error).message ?? err), 'error');
      return;
    }
    if (mode === 'markdown') {
      if (e) {
        textarea.setRangeText(e, textarea.selectionStart, textarea.selectionEnd, 'end');
        binding?.changed();
        changed();
      }
      textarea.focus();
      return;
    }
    if (e) v.dispatch(v.state.tr.insertText(e).scrollIntoView());
    v.focus();
  };
  const macroInsert = async (v: EditorView, only?: string) => {
    let c;
    const selected = mode === 'markdown'
      ? textarea.value.slice(textarea.selectionStart, textarea.selectionEnd)
      : v.state.doc.textBetween(v.state.selection.from, v.state.selection.to, ' ');
    try {
      c = await macroDialog(null, only, selected.trim() && !selected.includes('\n') ? { text: selected.trim() } : {});
    } catch (e) {
      toast(String((e as Error).message ?? e), 'error');
      return;
    }
    if (!c) return mode === 'visual' ? v.focus() : textarea.focus();
    if (mode === 'markdown') {
      const start = textarea.selectionStart, end = textarea.selectionEnd;
      const inner = textarea.value.slice(start, end).trim() || (c.parts ? partsMarkdown(c.parts) : t('editor.macro_body'));
      const head = c.name + formatAttrs(c.params);
      let snippet = c.hasBody ? `\n:::${head}\n${inner}\n:::\n` : `\n::${head}\n`;
      if (c.inline) {
        const { label, params } = inlineAttrs(c, true);
        snippet = `:${c.name}[${(label as string).replace(/\]/g, '\\]')}]${formatAttrs(params as Record<string, string>)}`;
      }
      textarea.setRangeText(snippet, start, end, 'end');
      binding?.changed();
      textarea.focus();
      changed();
      return;
    }
    const { state } = v;
    if (c.inline && state.selection.$from.parent.inlineContent) {
      v.dispatch(state.tr.replaceSelectionWith(nodes.macro_inline.create({ name: c.name, ...inlineAttrs(c, true) }), false).scrollIntoView());
      v.focus();
      return;
    }
    const attrs = { name: c.name, params: c.params, leaf: !c.hasBody };
    let tr: Transaction;
    const range = c.hasBody && !state.selection.empty ? state.selection.$from.blockRange(state.selection.$to) : null;
    const wrapping = range && findWrapping(range, nodes.macro, attrs);
    if (range && wrapping) {
      tr = state.tr.wrap(range, wrapping);
    } else {
      // a macro with parts starts with two parts to fill in
      const body = c.parts ? partsBody(c.parts) : [part([nodes.paragraph.create(null, schema.text(t('editor.macro_body')))])];
      const node = c.hasBody ? nodes.macro.create(attrs, body) : nodes.macro.create(attrs);
      tr = insertBlock(state, node);
      // select the placeholder text of the body (or put the cursor after a leaf macro)
      const at = inserted(tr, state, nodes.macro);
      // macro > part > first block > its text
      if (at >= 0 && c.hasBody) tr.setSelection(TextSelection.create(tr.doc, at + 3, at + 3 + body[0].firstChild!.textContent.length));
      else if (at >= 0) {
        // the cursor goes into a paragraph after a leaf macro (a new one at
        // the end): the next block is inserted after it, never in its place
        const after = at + node.nodeSize;
        const next = tr.doc.resolve(after).nodeAfter;
        if (!next || !next.isTextblock) {
          try { tr.insert(after, nodes.paragraph.create()); } catch { /* no paragraph allowed here */ }
        }
        tr.setSelection(TextSelection.near(tr.doc.resolve(after + 1)));
      }
    }
    v.dispatch(tr.scrollIntoView());
    v.focus();
  };

  /** Opens the edit dialog of the node at pos (macro, image, HTML). */
  const editAt = (v: EditorView, pos: number): boolean => {
    const n = v.state.doc.nodeAt(pos);
    if (!n) return false;
    if (n.type === nodes.macro || n.type === nodes.macro_inline) void macroEdit(v, pos);
    else if (n.type === nodes.image) void imageDialog(v, pos);
    else if (n.type === nodes.html_block || n.type === nodes.html_inline) void htmlDialog(v, pos);
    else return false;
    return true;
  };

  /** Enter on a selected macro/image/HTML node opens its dialog. */
  const editSelected: Command = (state, _d, v) => {
    const sel = state.selection;
    if (!(sel instanceof NodeSelection) || !v) return false;
    if (sel.node.type === nodes.macro && !sel.node.attrs.leaf) return false;
    return editAt(v, sel.from);
  };

  // ------------------------------------------------ live editing (undo is per user then)
  let live: Collab | null = null;
  let liveOn = false;
  const doUndo: Command = (s, d) => (liveOn ? yUndo(s) : undo(s, d));
  const doRedo: Command = (s, d) => (liveOn ? yRedo(s) : redo(s, d));
  const canUndo = (s: EditorState) => (liveOn ? (yUndoPluginKey.getState(s)?.undoManager?.undoStack.length ?? 0) > 0 : undo(s));
  const canRedo = (s: EditorState) => (liveOn ? (yUndoPluginKey.getState(s)?.undoManager?.redoStack.length ?? 0) > 0 : redo(s));

  // ------------------------------------------------ toolbar definition

  const tools: (Tool | '|')[] = [
    { id: 'strong', icon: 'B', key: 'editor.bold', shortcut: `${mod}+B`, run: cmdTool(toggleMark(marks.strong)), active: (s) => markActive(s, marks.strong) },
    { id: 'em', icon: 'I', key: 'editor.italic', shortcut: `${mod}+I`, run: cmdTool(toggleMark(marks.em)), active: (s) => markActive(s, marks.em) },
    { id: 'strike', icon: 'S', key: 'editor.strike', shortcut: `${mod}+Shift+X`, run: cmdTool(toggleMark(marks.strike)), active: (s) => markActive(s, marks.strike) },
    { id: 'code', icon: '`', key: 'editor.code', shortcut: `${mod}+E`, run: cmdTool(toggleMark(marks.code)), active: (s) => markActive(s, marks.code) },
    { id: 'link', icon: '🔗', key: 'editor.link', shortcut: `${mod}+K`, run: (v) => void linkDialog(v), active: (s) => markActive(s, marks.link) },
    '|',
    { id: 'bullet', icon: '•', key: 'editor.bullet', shortcut: `${mod}+Shift+8`, run: cmdTool(toggleList(nodes.bullet_list)), active: (s) => { const l = ancestor(s.selection.$from, isList); return !!l && l.node.type === nodes.bullet_list && l.node.firstChild?.attrs.checked === null; } },
    { id: 'ordered', icon: '1.', key: 'editor.ordered', shortcut: `${mod}+Shift+7`, run: cmdTool(toggleList(nodes.ordered_list)), active: (s) => ancestor(s.selection.$from, isList)?.node.type === nodes.ordered_list },
    { id: 'task', icon: '☑', key: 'editor.tasks', shortcut: `${mod}+Shift+9`, run: cmdTool(toggleList(nodes.bullet_list, true)), active: (s) => { const l = ancestor(s.selection.$from, isList); return !!l && l.node.firstChild?.attrs.checked !== null; } },
    { id: 'quote', icon: '❝', key: 'editor.quote', shortcut: `${mod}+Shift+B`, run: cmdTool(toggleWrap(nodes.blockquote)), active: (s) => !!ancestor(s.selection.$from, (n) => n.type === nodes.blockquote) },
    '|',
    { id: 'table', icon: '▦', key: 'editor.table', run: cmdTool(insertTable), enabled: (s) => insertTable(s) },
    { id: 'image', icon: '🖼', key: 'editor.image', run: (v) => void imageDialog(v) },
    { id: 'hr', icon: '—', key: 'editor.hr', run: cmdTool(insertHr) },
    { id: 'emoji', icon: '☺', key: 'editor.emoji', run: (v) => void emojiInsert(v), markdown: true },
    // one menu for blocks and block templates (the choice "macro" or
    // "snippet" of the site shows it; "snippet" adds the templates)
    { id: 'macro', icon: '⚙', key: 'editor.macro_insert', run: (v) => void blockMenu(v), markdown: true },
    '|',
    { id: 'row_before', icon: '⤒', key: 'editor.row_before', run: cmdTool(addRowBefore), when: isInTable },
    { id: 'row_after', icon: '⤓', key: 'editor.row_after', run: cmdTool(addRowAfter), when: isInTable },
    { id: 'col_before', icon: '⇤', key: 'editor.col_before', run: cmdTool(addColumnBefore), when: isInTable },
    { id: 'col_after', icon: '⇥', key: 'editor.col_after', run: cmdTool(addColumnAfter), when: isInTable },
    { id: 'row_delete', icon: '⊟', key: 'editor.row_delete', run: cmdTool(deleteRow), when: isInTable },
    { id: 'col_delete', icon: '⊠', key: 'editor.col_delete', run: cmdTool(deleteColumn), when: isInTable },
    { id: 'table_delete', icon: '✖', key: 'editor.table_delete', run: cmdTool(deleteTable), when: isInTable },
    { id: 'cell_color', icon: '◧', key: 'editor.cell_color', run: (v) => void cellColor(v), when: isInTable },
    { id: 'code_settings', icon: '{ }', key: 'editor.code_settings', run: (v) => codeSettings(v), when: (st) => st.selection.$from.parent.type === nodes.code_block },
    '|',
    { id: 'undo', icon: '↶', key: 'editor.undo', shortcut: `${mod}+Z`, run: cmdTool(doUndo), enabled: canUndo },
    { id: 'redo', icon: '↷', key: 'editor.redo', shortcut: `${mod}+Shift+Z`, run: cmdTool(doRedo), enabled: canRedo },
  ];

  // the background of the chosen cells (or of the cell at the cursor), from
  // the palette of the site
  async function cellColor(v: EditorView): Promise<void> {
    if (!isInTable(v.state)) return;
    const rect = selectedRect(v.state);
    const first = rect.table.nodeAt(rect.map.map[rect.top * rect.map.width + rect.left]);
    const firstBg = typeof first?.attrs.bg === 'string' ? first.attrs.bg : '';
    const sel = select([{ value: '', label: t('editor.cell_color_none') }, ...CELL_COLORS.map((c) => ({ value: c, label: t(`editor.cell_color_${c}`) })),
      { value: 'more', label: t('editor.cell_color_more') }], firstBg ? 'more' : String(first?.attrs.color ?? ''));
    // more colors: swatches of the hues in five shades, and any color; the
    // text color follows by itself (black or white, see textOn)
    let hex = firstBg || CELL_SWATCHES[1][1][1];
    const own = h('input', { type: 'color', value: hex, class: 'ewe-cell-own' }) as HTMLInputElement;
    const code = textInput({ value: hex, maxlength: 7 });
    const swatches: HTMLButtonElement[] = [];
    const pick = (x: string, from?: HTMLElement) => {
      hex = x.toLowerCase();
      if (from !== own) own.value = hex;
      if (from !== code) code.value = hex;
      for (const b of swatches) b.setAttribute('aria-pressed', String(b.dataset.hex === hex));
      sample.style.backgroundColor = hex;
      sample.style.color = textOn(hex);
    };
    const sample = h('p', { class: 'ewe-cell-sample', 'aria-hidden': 'true' }, t('editor.cell_color_sample'));
    const grid = h('div', { class: 'ewe-cell-swatches', role: 'group', 'aria-label': t('editor.cell_color_more') },
      ...CELL_SWATCHES.map(([hue, shades]) => h('div', { class: 'ewe-cell-swatch-row' }, ...shades.map((x, i) => {
        const b = h('button', { type: 'button', class: 'ewe-cell-swatch', 'data-hex': x, style: `background-color: ${x}`, 'aria-pressed': 'false',
          'aria-label': `${t(`editor.cell_color_${hue}`)}, ${t(`editor.cell_shade_${i + 1}`)}`, title: x }) as HTMLButtonElement;
        b.addEventListener('click', () => pick(x));
        swatches.push(b);
        return b;
      }))));
    own.addEventListener('input', () => pick(own.value, own));
    code.addEventListener('input', () => { const x = code.value.trim(); if (CELL_BG.test(x)) pick(x, code); });
    const more = h('fieldset', { class: 'ewe-cell-more' }, h('legend', null, t('editor.cell_color_more')), grid,
      h('div', { class: 'ewe-cell-own-row' }, field(t('editor.cell_color_own'), own), field(t('editor.cell_color_code'), code, { help: t('editor.cell_color_code_help') })),
      sample);
    const showMore = () => { more.hidden = sel.value !== 'more'; };
    sel.addEventListener('change', showMore);
    showMore();
    pick(hex);
    const chosen = await ask(t('editor.cell_color'), [h('p', { class: 'ew-help' }, t('editor.cell_color_help')), field(t('editor.cell_color_label'), sel), more], t('common.apply'), () => {
      if (sel.value === 'more' && !CELL_BG.test(code.value.trim())) throw new Error(t('editor.cell_color_code_invalid'));
      return sel.value === 'more' ? { color: null, bg: hex } : { color: sel.value || null, bg: null };
    });
    if (chosen === null) return;
    v.focus();
    setCellAttr('color', chosen.color)(v.state, v.dispatch);
    setCellAttr('bg', chosen.bg)(v.state, v.dispatch);
  }

  // language and line numbers of the code block at the cursor
  function codeSettings(v: EditorView): void {
    const $from = v.state.selection.$from;
    if ($from.parent.type !== nodes.code_block) return;
    const pos = $from.before();
    const info = String($from.parent.attrs.params ?? '');
    // besides the languages of code: a formula in TeX (set as MathML) and a
    // diagram from text (drawn by Mermaid)
    const first = info.trim().split(/\s+/)[0]?.toLowerCase() ?? '';
    const lang = first === 'math' || first === 'mermaid' ? first : codeLanguage(info);
    const langSel = select([{ value: '', label: t('editor.code_plain') }, { value: 'math', label: t('editor.code_math') }, { value: 'mermaid', label: t('editor.code_mermaid') }, ...codeLanguageOptions()], lang);
    const lines = checkbox(t('editor.code_lines'), codeLines(info), { help: t('editor.code_lines_help') });
    formDialog(t('editor.code_settings'), [field(t('editor.code_language'), langSel), lines.el], t('common.apply'), async () => {
      const params = [langSel.value, lines.input.checked ? 'lines' : ''].filter(Boolean).join(' ');
      // with line numbers but no language the info starts with "text"
      const next = params.startsWith('lines') ? `text ${params}` : params;
      v.dispatch(v.state.tr.setNodeMarkup(pos, undefined, { ...$from.parent.attrs, params: next }));
      v.focus();
    });
  }

  // block type select (paragraph, headings, code block)
  const blockSel = select([
    { value: '', label: '–' },
    { value: 'p', label: t('editor.paragraph') },
    ...[1, 2, 3, 4].map((l) => ({ value: `h${l}`, label: t('editor.heading', { level: l }) })),
    { value: 'code', label: t('editor.code_block') },
  ]);
  blockSel.classList.add('ewe-block');
  blockSel.setAttribute('aria-label', t('editor.block_type'));
  (blockSel.options[0] as HTMLOptionElement).disabled = true;
  blockSel.addEventListener('change', () => {
    const val = blockSel.value;
    const c = val === 'p' ? setBlockType(nodes.paragraph) : val === 'code' ? setBlockType(nodes.code_block) : setBlockType(nodes.heading, { level: Number(val.slice(1)) });
    c(view.state, view.dispatch, view);
    view.focus();
  });

  // the button names the mode it switches to
  const modeBtn = h('button', { type: 'button', class: 'ewe-tool ewe-mode' }, t('editor.to_markdown'));
  const modeLabel = (m: 'visual' | 'markdown') => { modeBtn.textContent = m === 'visual' ? t('editor.to_markdown') : t('editor.to_visual'); };
  modeBtn.addEventListener('click', () => setMode(mode === 'visual' ? 'markdown' : 'visual'));

  const toolbar = h('div', { class: 'ewe-toolbar', role: 'toolbar', 'aria-label': t('editor.toolbar') });
  const buttons: { tool: Tool; btn: HTMLButtonElement }[] = [];
  // the site or category chooses the buttons (the formatting itself stays
  // possible with shortcuts and Markdown); the mode switch always stays
  const shown = (name: string) => !opts.tools || opts.tools.includes('*') || opts.tools.includes(name);
  shownTool = shown;
  const nameOf = (id: string) => (id.startsWith('macro:') ? 'macro' : TOOL_NAMES[id] ?? id);
  if (shown('block')) toolbar.append(blockSel);
  function makeButton(tool: Tool): HTMLButtonElement {
    const text = tool.label ?? t(tool.key);
    // WCAG 2.5.3 (label in name): visible letters must be part of the accessible name
    const name = /[A-Za-z0-9]/.test(tool.icon) && (tool.icon.length > 1 || !text.toLowerCase().includes(tool.icon.toLowerCase())) ? `${tool.icon} ${text}` : text;
    const tip = tool.shortcut ? `${name} (${tool.shortcut})` : name;
    const btn = h('button', { type: 'button', class: 'ewe-tool', 'aria-label': name, title: tip, 'aria-keyshortcuts': tool.shortcut ? tool.shortcut.replace('⌘', 'Meta').replace('Ctrl', 'Control') : undefined, 'aria-pressed': tool.active ? 'false' : undefined },
      h('span', { 'aria-hidden': 'true' }, tool.icon));
    btn.addEventListener('mousedown', (e) => e.preventDefault()); // keep the selection
    btn.addEventListener('click', () => tool.run(view));
    buttons.push({ tool, btn });
    return btn;
  }
  for (const tool of tools) {
    if (tool === '|') { toolbar.append(h('span', { class: 'ewe-sep', 'aria-hidden': 'true' })); continue; }
    if (tool.id === 'macro' ? !shown('macro') && !shown('snippet') : !shown(nameOf(tool.id))) continue;
    toolbar.append(makeButton(tool));
  }
  // no two separators in a row (or at the start) when buttons are hidden
  for (const sep of Array.from(toolbar.querySelectorAll('.ewe-sep'))) {
    const prev = sep.previousElementSibling;
    if (!prev || prev.classList.contains('ewe-sep')) sep.remove();
  }
  // the live preview: shows the page beside the editor (always offered,
  // like the mode switch)
  const previewBtn = h('button', { type: 'button', class: 'ewe-tool ewe-preview-toggle', 'aria-pressed': 'false' }, t('editor.preview'));
  toolbar.append(h('span', { class: 'ewe-spacer' }), ...(opts.preview === false ? [] : [previewBtn]), modeBtn);

  // own buttons of macros (plugins declare them), after the macro button
  void loadMacros().then((ms) => {
    let after = buttons.find((b) => b.tool.id === 'macro')?.btn;
    if (!shown('macro')) return;
    for (const m of allowedMacros(ms).filter((x) => x.toolbar)) {
      const btn = makeButton({ id: `macro:${m.name}`, icon: m.toolbar!, key: '', label: macroLabel(m.labels) || m.name, run: (v) => void macroInsert(v, m.name), markdown: true });
      after?.after(btn);
      after = btn;
    }
    updateToolbar(view.state);
  }).catch(() => undefined);

  // roving tab index: one tab stop, arrow keys move inside the toolbar
  const controls = () => Array.from(toolbar.querySelectorAll<HTMLElement>('button, select')).filter((b) => !b.hidden && !(b as HTMLButtonElement).disabled);
  let current: HTMLElement = blockSel;
  const rove = () => {
    const list = controls();
    if (!list.includes(current)) current = list[0];
    for (const c of list) c.tabIndex = c === current ? 0 : -1;
  };
  toolbar.addEventListener('focusin', (e) => { if (e.target instanceof HTMLElement && e.target !== toolbar) { current = e.target; rove(); } });
  toolbar.addEventListener('keydown', (e) => {
    const list = controls();
    const i = list.indexOf(document.activeElement as HTMLElement);
    let next = -1;
    if (e.key === 'ArrowRight') next = (i + 1) % list.length;
    else if (e.key === 'ArrowLeft') next = (i - 1 + list.length) % list.length;
    else if (e.key === 'Home') next = 0;
    else if (e.key === 'End') next = list.length - 1;
    else if (e.key === 'Escape') { e.preventDefault(); focus(); return; }
    if (next < 0 || (document.activeElement instanceof HTMLSelectElement && (e.key === 'Home' || e.key === 'End'))) return;
    e.preventDefault();
    list[next].focus();
  });

  const updateToolbar = (s: EditorState) => {
    const md = mode === 'markdown';
    for (const { tool, btn } of buttons) {
      btn.hidden = (!!tool.when && (md || !tool.when(s)));
      btn.disabled = md ? !tool.markdown : (tool.enabled ? !tool.enabled(s) : false);
      if (tool.active) btn.setAttribute('aria-pressed', String(!md && tool.active(s)));
    }
    for (const sep of Array.from(toolbar.querySelectorAll<HTMLElement>('.ewe-sep'))) {
      // hide separators next to hidden groups
      let prev = sep.previousElementSibling as HTMLElement | null;
      while (prev && prev.hidden) prev = prev.previousElementSibling as HTMLElement | null;
      sep.hidden = !prev || prev.classList.contains('ewe-sep');
    }
    blockSel.disabled = md;
    modeBtn.title = liveOn && livePeers.length ? t('editor.mode_shared') : '';
    const p = s.selection.$from.parent;
    blockSel.value = p.type === nodes.paragraph ? 'p' : p.type === nodes.heading && (p.attrs.level as number) <= 4 ? `h${p.attrs.level as number}` : p.type === nodes.code_block ? 'code' : '';
    rove();
  };

  // ------------------------------------------------ keymap and plugins

  const tab = (c: Command): Command => (s, d, v) => !escaped && c(s, d, v);
  const keys: Record<string, Command> = {
    'Mod-z': doUndo, 'Shift-Mod-z': doRedo, 'Mod-y': doRedo, Backspace: chainCommands(undoInputRule, removeEmptyPart, joinBackward, selectNodeBackward), Delete: removeEmptyPart,
    'Mod-b': toggleMark(marks.strong), 'Mod-i': toggleMark(marks.em), 'Mod-Shift-x': toggleMark(marks.strike), 'Mod-e': toggleMark(marks.code),
    'Mod-k': (_s, _d, v) => { if (v) void linkDialog(v); return true; },
    'Mod-Shift-8': toggleList(nodes.bullet_list), 'Mod-Shift-7': toggleList(nodes.ordered_list), 'Mod-Shift-9': toggleList(nodes.bullet_list, true),
    'Mod-Shift-b': toggleWrap(nodes.blockquote),
    'Mod-Alt-0': setBlockType(nodes.paragraph), 'Mod-Alt-1': toggleBlock(nodes.heading, { level: 1 }), 'Mod-Alt-2': toggleBlock(nodes.heading, { level: 2 }),
    'Mod-Alt-3': toggleBlock(nodes.heading, { level: 3 }), 'Mod-Alt-4': toggleBlock(nodes.heading, { level: 4 }), 'Mod-Alt-c': toggleBlock(nodes.code_block),
    'Mod-Enter': chainCommands(toggleTask, exitCode),
    'Shift-Enter': chainCommands(exitCode, (s, d) => { d?.(s.tr.replaceSelectionWith(nodes.hard_break.create()).scrollIntoView()); return true; }),
    Enter: chainCommands(editSelected, splitItem, liftEmptyItem),
    Tab: tab(chainCommands(goToNextCell(1), sinkListItem(nodes.list_item))),
    'Shift-Tab': tab(chainCommands(goToNextCell(-1), liftListItem(nodes.list_item))),
    'Alt-ArrowUp': moveBlock(-1), 'Alt-ArrowDown': moveBlock(1),
    'Alt-F10': () => { if (!toolbar.isConnected) return false; (controls().find((c) => c.tabIndex === 0) ?? controls()[0])?.focus(); return true; },
  };

  const rules = inputRules({ rules: [
    textblockTypeInputRule(/^(#{1,6})\s$/, nodes.heading, (m) => ({ level: m[1].length })),
    wrappingInputRule(/^\s*>\s$/, nodes.blockquote),
    wrappingInputRule(/^\s*([-+*])\s$/, nodes.bullet_list),
    wrappingInputRule(/^(\d+)\.\s$/, nodes.ordered_list, (m) => ({ order: Number(m[1]) }), (m, n) => n.childCount + (n.attrs.order as number) === Number(m[1])),
    textblockTypeInputRule(/^```([\w-]*)\s$/, nodes.code_block, (m) => ({ params: m[1] })),
    new InputRule(/^---$/, (state, _m, start, end) => {
      const $s = state.doc.resolve(start);
      if ($s.parent.type !== nodes.paragraph || $s.parent.textContent !== '--') return null;
      return state.tr.replaceRangeWith($s.before(), $s.after(), nodes.horizontal_rule.create());
    }),
    // "[ ] " / "[x] " at the start of a list item makes it a task
    new InputRule(/^\[([ xX])\]\s$/, (state, m, start, end) => {
      const item = ancestor(state.doc.resolve(start), (n) => n.type === nodes.list_item);
      if (!item) return null;
      return state.tr.delete(start, end).setNodeMarkup(item.pos, undefined, { ...item.node.attrs, checked: m[1] !== ' ' });
    }),
    markRule(/(\*\*)([^*\s](?:[^*]*[^*\s])?)(\*\*)$/, marks.strong),
    markRule(/(?<![*\w])(\*)([^*\s](?:[^*]*[^*\s])?)(\*)$/, marks.em),
    markRule(/(?<![_\w])(_)([^_\s](?:[^_]*[^_\s])?)(_)$/, marks.em),
    markRule(/(~~)([^~\s](?:[^~]*[^~\s])?)(~~)$/, marks.strike),
    markRule(/(`)([^`]+)(`)$/, marks.code),
  ] });

  const escapePlugin = new Plugin({
    props: {
      handleKeyDown(v, e) {
        // a selected block: its menu with the context menu key or Shift+F10
        if (isMenuKey(e) && v.state.selection instanceof NodeSelection) {
          const sel = v.state.selection;
          const dom = v.nodeDOM(sel.from);
          if (dom instanceof HTMLElement && (dom.matches('.ewe-macro, .ewe-chip'))) {
            e.preventDefault();
            const r = dom.getBoundingClientRect();
            nodeMenu(sel.from, r.left + 16, r.top + 24);
            return true;
          }
        }
        if (e.key === 'Escape') escaped = true;
        else if (e.key !== 'Tab' && e.key !== 'Shift') escaped = false;
        syncSelection(v);
        return false;
      },
    },
  });

  // the menu of a block or of an inline block: edit, move, duplicate, delete
  const nodeMenu = (pos: number, x: number, y: number) => {
    const node = view.state.doc.nodeAt(pos);
    if (!node) return;
    const macro = node.type === nodes.macro || node.type === nodes.macro_inline;
    const name = macro ? macroName(node.attrs.name as string) : t('editor.html');
    const items: MenuItem[] = [{ label: t('editor.menu_edit'), run: () => { editAt(view, pos); } }];
    if (node.isBlock) {
      items.push({ label: t('editor.menu_up'), run: () => { moveBlockAt(view, pos, -1); view.focus(); } });
      items.push({ label: t('editor.menu_down'), run: () => { moveBlockAt(view, pos, 1); view.focus(); } });
    }
    items.push({ label: t('editor.menu_duplicate'), run: () => {
      const n = view.state.doc.nodeAt(pos);
      if (!n) return;
      view.dispatch(view.state.tr.insert(pos + n.nodeSize, n.type.create(n.attrs, n.content, n.marks)));
      view.focus();
      announce(t('editor.duplicated', { name }));
    } });
    items.push({ label: t('editor.menu_delete'), danger: true, run: () => {
      const n = view.state.doc.nodeAt(pos);
      if (!n) return;
      view.dispatch(view.state.tr.delete(pos, pos + n.nodeSize));
      view.focus();
      announce(t('editor.removed_named', { name }));
    } });
    openBlockMenu(name, items, x, y);
  };
  /** The block or inline block of a point of the editor (not its text). */
  const menuAt = (target: Element, x: number, y: number): boolean => {
    if (blockMenuOpen()) return true;
    const el = target.closest('.ewe-macro, .ewe-chip');
    if (!el || !view.dom.contains(el)) return false;
    // in the text of a block: the browser's own menu (spelling, paste …)
    const body = target.closest('.ewe-macro-body');
    if (body && el.contains(body)) return false;
    let pos = -1;
    view.state.doc.descendants((n, p) => {
      if (pos >= 0) return false;
      if (view.nodeDOM(p) === el) { pos = p; return false; }
      return true;
    });
    if (pos < 0) return false;
    nodeMenu(pos, x, y);
    return true;
  };

  const host: Host = { view: () => view, edit: (pos) => { editAt(view, pos); }, menu: (pos, x, y) => nodeMenu(pos, x, y) };

  // the hint on long sentences and words (if the site and the person want it)
  const rhRules = readabilityRules();
  const hint = rhRules ? new ReadabilityHint() : null;
  const rhMax = readabilityMaxChars();
  const rhPlugins = rhRules && hint ? [readabilityPlugin(rhRules, rhMax, hint, () => mode === 'visual')] : [];
  const rhMarkdown = debounce(() => {
    if (rhRules && hint && mode === 'markdown') { const r = textareaItems(textarea, rhRules, rhMax); hint.update(r.items, r.truncated); }
  });
  const plugins = [
    suggestPlugin, escapePlugin, rules, keymap(keys), keymap(baseKeymap), history(), dropCursor(), gapCursor(), tableEditing(), partsPlugin, ...rhPlugins,
  ];
  const livePlugins = (c: Collab) => [
    suggestPlugin, escapePlugin, rules, keymap(keys), keymap(baseKeymap),
    ySyncPlugin(c.fragment), yCursorPlugin(c.awareness, { cursorBuilder, selectionBuilder }), yUndoPlugin(),
    dropCursor(), gapCursor(), tableEditing(), partsPlugin, ...rhPlugins,
  ];

  const docOf = (src: string) => {
    const d = parse(src);
    return d.content.size ? d : schema.node('doc', null, [nodes.paragraph.create()]);
  };

  // ------------------------------------------------ DOM

  const surface = h('div', { class: 'ewe-surface' });
  const describedBy = hint ? `${helpId} ${hint.summaryId}` : helpId;
  const textarea = h('textarea', { class: 'ew-input ewe-markdown', rows: 20, 'aria-labelledby': opts.labelId, 'aria-describedby': describedBy, lang: opts.lang, spellcheck: 'true' });
  textarea.addEventListener('input', () => { changed(); rhMarkdown.run(); });
  // suggestions of blocks while typing in Markdown: "/" at the start of a
  // line or ":name"
  let mdAt = { from: 0, to: 0, typed: '' };
  const mdSuggest = new Suggest(textarea, (c) => {
    if (textarea.value.length >= mdAt.to && mdAt.from < mdAt.to) {
      textarea.setRangeText('', mdAt.from, mdAt.to, 'end');
      binding?.changed();
      changed();
    }
    void suggestRun(view, c);
  });
  const mdSuggestUpdate = () => {
    const end = textarea.selectionStart;
    const line = textarea.value.slice(textarea.value.lastIndexOf('\n', end - 1) + 1, end);
    const q = textarea.selectionStart === textarea.selectionEnd && !inFence(textarea.value, end) ? suggestQuery(line) : null;
    const typed = q ? `${end - q.length}:${q.query}` : '';
    if (!q || typed === mdSuggest.dismissed) {
      if (!q) mdSuggest.dismissed = '';
      if (mdSuggest.open) mdSuggest.close();
      return;
    }
    mdAt = { from: end - q.length, to: end, typed };
    void mdSuggest.show(q.query, caretRect(textarea, end - q.length), q.slash);
  };
  textarea.addEventListener('input', mdSuggestUpdate);
  textarea.addEventListener('keydown', (e) => { mdSuggest.key(e, mdAt.typed); });
  textarea.addEventListener('blur', () => { window.setTimeout(() => { if (document.activeElement !== textarea) mdSuggest.close(); }, 150); });
  const mdWrap = h('div', { class: 'ewe-md-wrap', hidden: true }, textarea);
  const help = h('p', { class: 'ew-help ewe-help', id: helpId });
  const liveBox = h('div', { class: 'ewe-live', hidden: true });
  preview = createLivePreview(() => (mode === 'markdown' ? textarea.value.replace(/\r\n?/g, '\n') : serialize(view.state.doc)), opts.lang);
  const work = h('div', { class: 'ewe-work' }, liveBox, surface, mdWrap, help, hint?.el ?? null);
  const root = h('div', { class: 'ewe-editor' }, opts.toolbarHost ? null : toolbar, h('div', { class: 'ewe-split' }, work, preview.el));
  const PREVIEW_KEY = 'ewiki.editor.preview';
  const showPreview = (on: boolean) => {
    preview!.show(on);
    previewBtn.setAttribute('aria-pressed', String(on));
    root.classList.toggle('ewe-editor--preview', on);
    try { localStorage.setItem(PREVIEW_KEY, on ? '1' : ''); } catch { /* kept for this page only */ }
  };
  // as the person left it (after the view exists: the preview reads it)
  queueMicrotask(() => { try { if (opts.preview !== false && localStorage.getItem(PREVIEW_KEY) === '1') showPreview(true); } catch { /* off */ } });
  previewBtn.addEventListener('click', () => { showPreview(!preview!.shown()); announce(t(preview!.shown() ? 'editor.preview_on' : 'editor.preview_off')); });
  opts.toolbarHost?.replaceChildren(toolbar);
  container.append(root);

  const view: EditorView = new EditorView(surface, {
    state: (() => {
      // the cursor at the first place for text: the collaboration keeps the
      // selection by its numbers, and a selected block there (the default
      // when a page starts with a block) is no valid text selection for it
      const doc = docOf(opts.markdown);
      return EditorState.create({ doc, plugins, selection: Selection.findFrom(doc.resolve(0), 1, true) ?? undefined });
    })(),
    attributes: {
      class: 'ew-content ewe-prose', role: 'textbox', 'aria-multiline': 'true', 'aria-labelledby': opts.labelId,
      'aria-describedby': describedBy, lang: opts.lang, spellcheck: 'true',
    },
    nodeViews: {
      macro: (n, _v, g) => new MacroView(n, host, g),
      macro_part: (n) => new PartView(n),
      macro_inline: (n, _v, g) => new ChipView(n, host, g),
      html_block: (n, _v, g) => new ChipView(n, host, g),
      html_inline: (n, _v, g) => new ChipView(n, host, g),
      list_item: (n, v, g) => (n.attrs.checked === null ? defaultItem() : new TaskItemView(n, v, g)),
    },
    handleDoubleClickOn: (v, pos, node, nodePos, _e, direct) => direct && editAt(v, nodePos),
    // a block dragged by its head: moved by the editor itself (onto the head
    // of a block: before that block, not into it; elsewhere: the nearest
    // place for a block); never copied
    handleDrop: (v, event) => {
      const drag = blockDrag;
      blockDrag = null;
      if (!drag) return false;
      const { node, from } = drag;
      if (v.state.doc.nodeAt(from) !== node) return true; // changed meanwhile: nothing
      let at = -1;
      const target = (event.target as Element | null)?.closest?.('.ewe-macro-head')?.parentElement;
      if (target) {
        v.state.doc.descendants((n, p) => {
          if (at >= 0) return false;
          if (v.nodeDOM(p) === target) { at = p; return false; }
          return true;
        });
      }
      if (at < 0) {
        const c = v.posAtCoords({ left: event.clientX, top: event.clientY });
        if (!c) return true;
        at = dropPoint(v.state.doc, c.pos, new Slice(Fragment.from(node), 0, 0)) ?? -1;
        if (at < 0) return true;
      }
      if (at >= from && at <= from + node.nodeSize) return true; // onto itself: nothing
      const tr = v.state.tr.delete(from, from + node.nodeSize);
      const pos = tr.mapping.map(at);
      tr.insert(pos, node);
      if (NodeSelection.isSelectable(node)) tr.setSelection(NodeSelection.create(tr.doc, pos));
      v.dispatch(tr.scrollIntoView());
      announce(t('editor.moved'));
      return true;
    },
    clipboardTextParser: (text, $ctx) => {
      if ($ctx.parent.type.spec.code || !MD_HINT.test(text)) {
        // plain text: one paragraph per line block
        const paras = text.replace(/\r\n?/g, '\n').split(/\n{2,}/).map((p) => nodes.paragraph.create(null, p ? schema.text(p) : undefined));
        if ($ctx.parent.type.spec.code) return new Slice(Fragment.from(schema.text(text)), 0, 0);
        return Slice.maxOpen(Fragment.from(paras));
      }
      return Slice.maxOpen(parse(text).content);
    },
    dispatchTransaction(tr) {
      const s = view.state.apply(tr);
      view.updateState(s);
      updateToolbar(s);
      if (tr.docChanged) changed();
    },
  });
  // right click or a long press on a block (not in its text): its menu
  view.dom.addEventListener('contextmenu', (e) => {
    if (e.target instanceof Element && menuAt(e.target, e.clientX, e.clientY)) e.preventDefault();
  });
  onLongPress(view.dom, (x, y, target) => menuAt(target, x, y));

  function defaultItem(): NodeView {
    const dom = document.createElement('li');
    return { dom, contentDOM: dom, update: (m: PMNode) => m.type === nodes.list_item && m.attrs.checked === null };
  }

  // ------------------------------------------------ live editing

  let livePeers: Peer[] = [];
  let binding: TextareaBinding | null = null;
  const chip = (id: number, name: string) => {
    const mk = markerOf(id);
    const sym = h('span', { class: 'ewe-peer-mark', 'aria-hidden': 'true' }, mk.shape);
    sym.style.color = mk.color;
    return h('li', { class: 'ewe-peer' }, sym, name);
  };
  // the line of live editing: the same parts while it connects and once it
  // runs, so the editor below does not move when the connection is there
  function liveLine(text: string) {
    liveBox.hidden = false;
    // everyone with the color and shape of the cursor (own one first)
    const me = opts.collab ? chip(opts.collab.userId, t('editor.live_you')) : null;
    // the room of the longest of its texts is kept (an invisible copy in the
    // same place, drawn by the CSS: not part of the text of the page)
    const longest = [t('editor.live_connecting'), t('editor.live_alone'), t('editor.live_editing')].reduce((a, b) => (b.length > a.length ? b : a));
    liveBox.replaceChildren(h('span', { class: 'ewe-live-dot', 'aria-hidden': 'true' }),
      h('span', { class: 'ewe-live-text', 'data-room': longest }, h('span', null, text)),
      h('ul', { class: 'ewe-peers', 'aria-label': t('editor.live_editors') }, me, ...livePeers.map((p) => chip(p.id, p.name))));
  }
  function showLive() {
    if (!liveOn) return;
    liveLine(livePeers.length ? t('editor.live_editing') : t('editor.live_alone'));
  }
  const bindMd = () => {
    if (live && liveOn && mode === 'markdown' && !binding) binding = new TextareaBinding(textarea, live.text, live.awareness, changed);
  };
  const unbindMd = () => { binding?.destroy(); binding = null; };
  if (opts.collab) {
    const c = new Collab(collabURL(opts.collab.elementId, opts.lang), {
      onPeers: (peers) => {
        const before = new Set(livePeers.map((p) => p.id));
        const now = new Set(peers.map((p) => p.id));
        for (const p of peers) if (!before.has(p.id)) announce(t('editor.live_joined', { name: p.name }));
        for (const p of livePeers) if (!now.has(p.id)) announce(t('editor.live_left', { name: p.name }));
        livePeers = peers;
        showLive();
        updateToolbar(view.state);
      },
      onSaved: (rev, by) => opts.collab?.onSaved?.(rev, by),
      onClosed: () => {
        // keep editing alone with the current content
        unbindMd();
        liveOn = false;
        livePeers = [];
        live = null;
        liveBox.textContent = t('editor.live_lost');
        liveBox.hidden = false;
        view.updateState(EditorState.create({ doc: view.state.doc, plugins }));
        updateToolbar(view.state);
      },
    });
    live = c;
    liveLine(t('editor.live_connecting'));
    // while live editing connects, typing goes into the local document (it
    // becomes the shared one if this editor is the first)
    const initial = view.state.doc;
    const initialMd = textarea.value;
    c.ready.then((start) => {
      const first = start === 'first' || c.fragment.length === 0;
      if (first) {
        // this editor starts the shared document, in its current mode
        const md = mode === 'markdown' ? textarea.value : null;
        prosemirrorToYXmlFragment(md === null ? view.state.doc : docOf(md), c.fragment);
        c.doc.transact(() => {
          if (md !== null) c.text.insert(0, md);
          c.meta.set('mode', mode);
        });
      } else if (!view.state.doc.eq(initial) || textarea.value !== initialMd) toast(t('editor.live_replaced'), 'error');
      liveOn = true;
      // start from the shared document itself, with the cursor near where
      // it was and at a place for text: the collaboration keeps a selection
      // by its numbers, and one inside a block would be invalid there
      const shared0 = yXmlFragmentToProseMirrorRootNode(c.fragment, schema);
      const at = Math.min(view.state.selection.from, shared0.content.size);
      const sel0 = Selection.findFrom(shared0.resolve(at), -1, true) ?? Selection.findFrom(shared0.resolve(at), 1, true) ?? undefined;
      view.updateState(EditorState.create({ schema, doc: shared0, selection: sel0, plugins: livePlugins(c) }));
      // the mode is shared: whoever switches, switches for everyone
      const shared = () => (c.meta.get('mode') === 'markdown' ? 'markdown' : 'visual');
      if (shared() !== mode) setMode(shared(), true);
      else if (mode === 'markdown') { textarea.value = c.text.toString(); bindMd(); }
      c.meta.observe((ev) => {
        if (ev.transaction.local || shared() === mode) return;
        const by = livePeers.find((p) => p.id === c.meta.get('by'));
        setMode(shared(), true, by?.name);
      });
      updateToolbar(view.state);
      // the shared document is drawn by the sync plugin after this tick
      window.setTimeout(() => { showLive(); updateToolbar(view.state); }, 50);
    }).catch(() => {
      // no live editing (not reachable, too many editors): edit alone
      live = null;
      liveBox.textContent = t('editor.live_unavailable');
    });
  }

  // ------------------------------------------------ modes

  /**
   * Switches between the visual editor and the Markdown source. With live
   * editing the mode is shared: a switch converts the shared document and
   * the others follow (remote: only the view changes).
   */
  function setMode(m: EditorMode, remote = false, by?: string) {
    if (m === mode) return;
    const c = liveOn ? live : null;
    if (m === 'markdown') {
      if (c && remote) {
        textarea.value = c.text.toString();
      } else {
        const md = serialize(view.state.doc);
        textarea.value = md;
        c?.doc.transact(() => {
          c.text.delete(0, c.text.length);
          c.text.insert(0, md);
          c.meta.set('by', opts.collab?.userId ?? 0);
          c.meta.set('mode', 'markdown');
        });
      }
    } else {
      unbindMd();
      if (!remote) {
        // (with live editing the sync plugin passes this on to the others)
        const doc = docOf(c ? c.text.toString() : textarea.value);
        view.dispatch(view.state.tr.replaceWith(0, view.state.doc.content.size, doc.content));
        c?.doc.transact(() => {
          c.meta.set('by', opts.collab?.userId ?? 0);
          c.meta.set('mode', 'visual');
        });
      }
    }
    mode = m;
    if (m === 'markdown') bindMd();
    try { localStorage.setItem(MODE_KEY, m); } catch { /* storage unavailable */ }
    surface.hidden = m === 'markdown';
    mdWrap.hidden = m !== 'markdown';
    modeLabel(m);
    help.textContent = m === 'markdown' ? t('editor.help_markdown') : t('editor.help_visual');
    updateToolbar(view.state);
    refreshHint();
    const what = m === 'markdown' ? t('editor.mode_markdown') : t('editor.mode_visual');
    if (remote) {
      if (by) announce(t('editor.mode_switched_by', { name: by, mode: what }));
      return; // the focus stays where the user is
    }
    announce(what);
    focus();
  }

  function focus() {
    if (mode === 'markdown') textarea.focus();
    else view.focus();
  }

  /** The hint for the current mode: the marks of the visual editor, or the places of the source. */
  function refreshHint() {
    if (!hint) return;
    if (mode === 'markdown') { rhMarkdown.cancel(); const r = textareaItems(textarea, rhRules!, rhMax); hint.update(r.items, r.truncated); } else refreshReadability(view);
  }

  // initial mode without announcement
  const initial = mode;
  mode = 'visual';
  help.textContent = t('editor.help_visual');
  updateToolbar(view.state);
  if (initial === 'markdown') {
    textarea.value = serialize(view.state.doc);
    mode = 'markdown';
    surface.hidden = true;
    mdWrap.hidden = false;
    modeLabel('markdown');
    help.textContent = t('editor.help_markdown');
    updateToolbar(view.state);
    refreshHint();
  }

  return {
    view,
    getMarkdown: () => (mode === 'markdown' ? textarea.value.replace(/\r\n?/g, '\n') : serialize(view.state.doc)),
    setMarkdown: (src: string) => {
      if (mode === 'markdown') { textarea.value = src; binding?.changed(); } else view.dispatch(view.state.tr.replaceWith(0, view.state.doc.content.size, docOf(src).content));
    },
    getMode: () => mode,
    setMode,
    focus,
    saved: (rev: number) => { if (liveOn && opts.collab) live?.saved(rev, opts.collab.userId); },
    live: () => ({ on: liveOn, leader: liveOn && !!live?.leader, peers: livePeers }),
    // the view first: its plugins stop listening to the shared document
    destroy: () => { rhMarkdown.cancel(); unbindMd(); preview?.destroy(); view.destroy(); live?.destroy(); root.remove(); toolbar.remove(); },
  };
}

/** The cursor of another editor: a colored line with the name. */
function cursorBuilder(user: { id?: number; name?: string }): HTMLElement {
  const color = colorOf(user.id ?? 0);
  const label = h('span', { class: 'ewe-cursor-label' }, `${markerOf(user.id ?? 0).shape} ${user.name ?? ''}`);
  label.style.backgroundColor = color;
  const el = h('span', { class: 'ewe-cursor', 'aria-hidden': 'true' }, '\u2060', label, '\u2060');
  el.style.borderColor = color;
  return el;
}

function selectionBuilder(user: { id?: number }): { style: string; class: string } {
  return { style: `background-color: ${colorOf(user.id ?? 0)}33`, class: 'ewe-remote-selection' };
}

/**
 * An input rule that applies a mark: re must match (open)(inner)(close) at
 * the end; the last character of close is the one being typed.
 */
function markRule(re: RegExp, type: MarkType): InputRule {
  return new InputRule(re, (state, m, start, end) => {
    const [, open, inner] = m;
    const $s = state.doc.resolve(start);
    if ($s.parent.type.spec.code || (type !== marks.code && state.doc.rangeHasMark(start, end, marks.code))) return null;
    const innerStart = start + open.length, innerEnd = innerStart + inner.length;
    const tr = state.tr.delete(innerEnd, end).delete(start, innerStart);
    return tr.addMark(start, start + inner.length, type.create()).removeStoredMark(type);
  });
}
