// Markdown <-> document: GitHub Flavored Markdown (markdown-it) plus macro
// directives (::leaf{...}, :::container ... :::, :inline[label]{...}).
import markdownit, { type MarkdownIt, type StateBlock, type StateCore, type StateInline, type Token } from 'markdown-it';
import { DOMParser as PMDOMParser, DOMSerializer, Fragment, type Node as PMNode } from 'prosemirror-model';
import { MarkdownParser, MarkdownSerializer, MarkdownSerializerState, defaultMarkdownSerializer } from 'prosemirror-markdown';
import { NAME, attrEnd, formatAttrs, parseAttrs } from './attrs';
import { CELL_BG, cellColorOf, imageSize, schema } from './schema';

// ---------------------------------------------------------------- markdown-it plugin

function header(s: string): { name: string; params: Record<string, string>; rest: string } | null {
  const m = NAME.exec(s);
  if (!m) return null;
  let rest = s.slice(m[0].length);
  let params: Record<string, string> = {};
  if (rest.startsWith('{')) {
    const end = attrEnd(rest);
    if (end < 0) return null;
    const p = parseAttrs(rest.slice(1, end));
    if (!p) return null;
    params = p;
    rest = rest.slice(end + 1);
  }
  return { name: m[0], params, rest };
}

function directiveBlock(state: StateBlock, startLine: number, endLine: number, silent: boolean): boolean {
  const pos = state.bMarks[startLine] + state.tShift[startLine];
  const max = state.eMarks[startLine];
  if (state.sCount[startLine] - state.blkIndent >= 4) return false;
  const line = state.src.slice(pos, max).trimEnd();
  let colons = 0;
  while (line[colons] === ':') colons++;
  if (colons < 2) return false;
  const h = header(line.slice(colons).trimStart());
  if (!h || h.rest.trim() !== '') return false;
  if (silent) return true;
  if (colons === 2) {
    const t = state.push('directive_leaf', 'div', 0);
    t.meta = { name: h.name, params: h.params };
    t.map = [startLine, startLine + 1];
    state.line = startLine + 1;
    return true;
  }
  // container: find the closing fence with exactly the same number of colons
  let next = startLine + 1;
  let closed = false;
  for (; next < endLine; next++) {
    const s = state.src.slice(state.bMarks[next] + state.tShift[next], state.eMarks[next]).trimEnd();
    if (s.length === colons && /^:+$/.test(s) && state.sCount[next] - state.blkIndent < 4) {
      closed = true;
      break;
    }
  }
  const open = state.push('directive_open', 'div', 1);
  open.meta = { name: h.name, params: h.params };
  open.block = true;
  open.map = [startLine, next];
  const oldParent = state.parentType;
  const oldLineMax = state.lineMax;
  state.parentType = 'container' as typeof state.parentType;
  state.lineMax = next;
  // the body is made of parts (the columns, tabs … of the block): a
  // horizontal rule at the top level of the body separates two parts
  state.push('macro_part_open', 'div', 1).block = true;
  const first = state.tokens.length;
  state.md.block.tokenize(state, startLine + 1, next);
  splitParts(state, first);
  state.push('macro_part_close', 'div', -1).block = true;
  state.parentType = oldParent;
  state.lineMax = oldLineMax;
  state.push('directive_close', 'div', -1).block = true;
  state.line = closed ? next + 1 : next;
  return true;
}

function directiveInline(state: StateInline, silent: boolean): boolean {
  const src = state.src;
  let pos = state.pos;
  if (src.charCodeAt(pos) !== 0x3a /* : */) return false;
  const prev = pos > 0 ? src[pos - 1] : ' ';
  if (/[\p{L}\p{N}_:/\\]/u.test(prev)) return false;
  const m = NAME.exec(src.slice(pos + 1));
  if (!m) return false;
  pos += 1 + m[0].length;
  let label = '';
  let hasLabel = false;
  if (src[pos] === '[') {
    let depth = 0;
    let end = -1;
    for (let i = pos; i < src.length; i++) {
      const c = src[i];
      if (c === '\\') { i++; continue; }
      if (c === '[') depth++;
      if (c === ']' && --depth === 0) { end = i; break; }
    }
    if (end < 0) return false;
    label = src.slice(pos + 1, end).replace(/\\\]/g, ']');
    hasLabel = true;
    pos = end + 1;
  }
  let params: Record<string, string> = {};
  if (src[pos] === '{') {
    const end = attrEnd(src.slice(pos));
    if (end < 0) return false;
    const p = parseAttrs(src.slice(pos + 1, pos + end));
    if (!p) return false;
    params = p;
    pos += end + 1;
  } else if (!hasLabel) {
    return false;
  }
  if (!silent) {
    const t = state.push('directive_inline', 'span', 0);
    t.meta = { name: m[0], params, label };
  }
  state.pos = pos;
  return true;
}

// GFM task lists: "- [x] done" (list items whose paragraph starts with [ ] / [x])
function taskLists(state: StateCore): void {
  const toks = state.tokens;
  for (let i = 2; i < toks.length; i++) {
    const t = toks[i];
    if (t.type !== 'inline' || toks[i - 1].type !== 'paragraph_open' || toks[i - 2].type !== 'list_item_open') continue;
    const m = /^\[([ xX])\]\s+/.exec(t.content);
    if (!m) continue;
    toks[i - 2].attrSet('data-checked', m[1] === ' ' ? 'false' : 'true');
    t.content = t.content.slice(m[0].length);
    const first = t.children?.[0];
    if (first?.type === 'text') first.content = first.content.replace(/^\[([ xX])\]\s+/, '');
  }
}

/** An own anchor at the end of a heading ({#anchor}) and the size after
 * an image ({width=N height=N}, one or both), as
 * internal/markdown/attributes.go reads them: only these forms, never
 * after a backslash. */
const ANCHOR_AT_END = /[ \t]*\{#([A-Za-z][A-Za-z0-9_-]{0,99})\}[ \t]*$/;
const SIZE_AT_START = /^\{((?:width|height)=[1-9][0-9]{0,3})(?: ((?:width|height)=[1-9][0-9]{0,3}))?\}/;

function attributes(state: StateCore): void {
  const toks = state.tokens;
  for (let i = 1; i < toks.length; i++) {
    const t = toks[i];
    if (t.type !== 'inline' || !t.children) continue;
    const kids = t.children;
    if (toks[i - 1].type === 'heading_open') {
      const m = ANCHOR_AT_END.exec(t.content);
      const last = kids[kids.length - 1];
      const brace = m ? m.index + m[0].indexOf('{') : -1;
      if (m && t.content[brace - 1] !== '\\' && last?.type === 'text' && ANCHOR_AT_END.test(last.content)) {
        toks[i - 1].attrSet('data-anchor', m[1]);
        last.content = last.content.replace(ANCHOR_AT_END, '');
      }
    }
    for (let j = 0; j + 1 < kids.length; j++) {
      if (kids[j].type !== 'image' || kids[j + 1].type !== 'text') continue;
      const m = SIZE_AT_START.exec(kids[j + 1].content);
      if (!m || !t.content.includes(`)${m[0]}`)) continue;
      const size = new Map(m.slice(1).filter(Boolean).map((kv) => kv.split('=') as [string, string]));
      if (size.size !== m.slice(1).filter(Boolean).length || [...size.values()].some((v) => imageSize(v) === null)) continue;
      for (const [k, v] of size) kids[j].attrSet(k, v);
      kids[j + 1].content = kids[j + 1].content.slice(m[0].length);
    }
  }
}

/** Turns the horizontal rules at the top level of a body (the tokens from
 * first on) into the end of one part and the start of the next. */
function splitParts(state: StateBlock, first: number): void {
  let depth = 0;
  for (let i = first; i < state.tokens.length; i++) {
    const tok = state.tokens[i];
    if (depth === 0 && tok.type === 'hr') {
      const close = new state.Token('macro_part_close', 'div', -1);
      const open = new state.Token('macro_part_open', 'div', 1);
      close.block = open.block = true;
      close.level = open.level = tok.level;
      state.tokens.splice(i, 1, close, open);
      i++;
      continue;
    }
    depth += tok.nesting;
  }
}

export const md = markdownit('default', { html: true, linkify: false, breaks: false })
  .use((m: MarkdownIt) => {
    m.block.ruler.before('fence', 'directive', directiveBlock, { alt: ['paragraph', 'reference', 'blockquote', 'list'] });
    m.inline.ruler.before('emphasis', 'directive_inline', directiveInline);
    m.core.ruler.after('inline', 'task_lists', taskLists);
    m.core.ruler.after('task_lists', 'attributes', attributes);
  });

// ---------------------------------------------------------------- parser

const cellAlign = (tok: Token) => {
  const s = String(tok.attrGet('style') ?? '');
  const m = /text-align:\s*(left|center|right)/.exec(s);
  return { align: m ? m[1] : null };
};

/** What the directive rules above keep on a token (markdown-it types
 * meta as possibly null). */
interface DirectiveMeta { name: string; params: Record<string, string>; label?: string }
const metaOf = (t: { meta: unknown }): DirectiveMeta => (t.meta as DirectiveMeta | null) ?? { name: '', params: {} };

export const parser = new MarkdownParser(schema, md, {
  blockquote: { block: 'blockquote' },
  paragraph: { block: 'paragraph' },
  list_item: { block: 'list_item', getAttrs: (t) => ({ checked: t.attrGet('data-checked') === null ? null : t.attrGet('data-checked') === 'true' }) },
  bullet_list: { block: 'bullet_list', getAttrs: (_t, toks, i) => ({ tight: listIsTight(toks, i) }) },
  ordered_list: { block: 'ordered_list', getAttrs: (t, toks, i) => ({ order: Number(t.attrGet('start') ?? 1), tight: listIsTight(toks, i) }) },
  heading: { block: 'heading', getAttrs: (t) => ({ level: Number(t.tag.slice(1)), anchor: t.attrGet('data-anchor') }) },
  code_block: { block: 'code_block', noCloseToken: true },
  fence: { block: 'code_block', getAttrs: (t) => ({ params: t.info || '' }), noCloseToken: true },
  hr: { node: 'horizontal_rule' },
  image: { node: 'image', getAttrs: (t) => ({ src: t.attrGet('src'), title: t.attrGet('title') || null, alt: (t.children?.[0]?.content) || '', width: imageSize(t.attrGet('width')), height: imageSize(t.attrGet('height')) }) },
  hardbreak: { node: 'hard_break' },
  em: { mark: 'em' },
  strong: { mark: 'strong' },
  s: { mark: 'strike' },
  link: { mark: 'link', getAttrs: (t) => ({ href: t.attrGet('href'), title: t.attrGet('title') || null }) },
  code_inline: { mark: 'code', noCloseToken: true },
  html_block: { node: 'html_block', getAttrs: (t) => ({ html: t.content.replace(/\n$/, '') }) },
  html_inline: { node: 'html_inline', getAttrs: (t) => ({ html: t.content }) },
  directive_leaf: { node: 'macro', getAttrs: (t) => ({ name: metaOf(t).name, params: metaOf(t).params, leaf: true }) },
  directive: { block: 'macro', getAttrs: (t) => ({ name: metaOf(t).name, params: metaOf(t).params, leaf: false }) },
  macro_part: { block: 'macro_part' },
  directive_inline: { node: 'macro_inline', getAttrs: (t) => ({ name: metaOf(t).name, params: metaOf(t).params, label: metaOf(t).label }) },
  table: { block: 'table' },
  thead: { ignore: true },
  tbody: { ignore: true },
  tr: { block: 'table_row' },
  th: { block: 'table_header', getAttrs: cellAlign },
  td: { block: 'table_cell', getAttrs: cellAlign },
});

function listIsTight(tokens: readonly Token[], i: number): boolean {
  while (++i < tokens.length) if (tokens[i].type !== 'list_item_open') return tokens[i].hidden;
  return false;
}

/** The elements a table kept as HTML may contain to become a table of the
 * editor again without losing anything (what the editor writes itself). */
const TABLE_TAGS = new Set(['TABLE', 'THEAD', 'TBODY', 'TFOOT', 'TR', 'TH', 'TD', 'STRONG', 'B', 'EM', 'I', 'S', 'DEL', 'CODE', 'A', 'BR']);

/** Whether the editor keeps a style of such a table: the alignment, and the
 * colors of a free cell color (it writes them again from data-ew-bg). */
function styleKept(x: Element, style: string): boolean {
  const free = CELL_BG.test(x.getAttribute('data-ew-bg') ?? '');
  return style.split(';').map((d) => d.trim()).filter(Boolean).every((d) => {
    const [prop, ...rest] = d.split(':');
    const p = prop.trim().toLowerCase();
    const v = rest.join(':').trim();
    return p === 'text-align' ? /^(left|center|right)$/i.test(v) : (p === 'background-color' || p === 'color') && free;
  });
}

/** Whether the editor keeps every attribute of an element of such a table. */
function keepsAttrs(x: Element): boolean {
  for (const a of Array.from(x.attributes)) {
    const ok = a.name === 'href' || a.name === 'title' || a.name === 'rel' ? x.tagName === 'A'
      : a.name === 'colspan' || a.name === 'rowspan' ? x.tagName === 'TD' || x.tagName === 'TH'
        : a.name === 'data-ew-bg' ? (x.tagName === 'TD' || x.tagName === 'TH') && CELL_BG.test(a.value)
        : a.name === 'style' ? styleKept(x, a.value)
          : a.name === 'class' ? (x.tagName === 'TD' || x.tagName === 'TH') && /^ew-cell--[a-z]+$/.test(a.value.trim()) && cellColorOf(x as HTMLElement) !== null
            : false;
    if (!ok) return false;
  }
  return true;
}

/** A table kept as HTML (merged or colored cells) as a table of the editor,
 * so it stays editable; null when it holds more than the editor's table can
 * (lists, pictures …) or its text would change: then it stays an HTML block
 * as it is, nothing is lost. Needs a DOM (the browser). */
function tableOf(html: string): PMNode | null {
  const src = html.trim();
  if (typeof document === 'undefined' || !/^<table[\s>]/i.test(src) || !/<\/table>$/i.test(src)) return null;
  const tpl = document.createElement('template');
  tpl.innerHTML = src;
  const el = tpl.content.firstElementChild;
  if (tpl.content.childElementCount !== 1 || el?.tagName !== 'TABLE') return null;
  for (const x of [el, ...Array.from(el.querySelectorAll('*'))]) if (!TABLE_TAGS.has(x.tagName) || !keepsAttrs(x)) return null;
  const doc = PMDOMParser.fromSchema(schema).parse(tpl.content);
  const table = doc.childCount === 1 ? doc.firstChild : null;
  if (!table || table.type !== schema.nodes.table) return null;
  const norm = (s: string) => s.replace(/\s+/g, '');
  if (norm(table.textContent) !== norm(el.textContent ?? '')) return null;
  return table;
}

/** Turns the tables kept as HTML into tables of the editor (see tableOf). */
function htmlTables(n: PMNode): PMNode {
  if (n.type === schema.nodes.html_block) return tableOf(String(n.attrs.html)) ?? n;
  if (n.isTextblock || n.isLeaf || n.type === schema.nodes.table) return n;
  let changed = false;
  const kids: PMNode[] = [];
  n.forEach((c) => { const m = htmlTables(c); if (m !== c) changed = true; kids.push(m); });
  return changed ? n.copy(Fragment.fromArray(kids)) : n;
}

/** Parses Markdown into a document (never throws: falls back to text). */
export function parse(src: string): PMNode {
  try {
    return htmlTables(parser.parse(src) ?? schema.node('doc', null, [schema.node('paragraph')]));
  } catch {
    return schema.node('doc', null, [schema.node('code_block', null, src ? schema.text(src) : undefined)]);
  }
}

// ---------------------------------------------------------------- serializer

function macroDepth(n: PMNode): number {
  let d = 0;
  n.forEach((c) => { if (c.type.name === 'macro' && !c.attrs.leaf) d = Math.max(d, 1 + macroDepth(c)); else d = Math.max(d, macroDepth(c)); });
  return d;
}

function inlineOf(state: MarkdownSerializerState, node: PMNode): string {
  // renders into a scratch buffer; the pending block separator is kept
  const s = state as unknown as { out: string; closed: unknown };
  const saved = s.out, closed = s.closed;
  s.out = '';
  s.closed = null;
  state.renderInline(node);
  const out = s.out;
  s.out = saved;
  s.closed = closed;
  return out;
}

const domSer = DOMSerializer.fromSchema(schema);

function tableHTML(node: PMNode): string {
  const div = document.createElement('div');
  div.append(domSer.serializeNode(node));
  return div.innerHTML;
}

export const serializer = new MarkdownSerializer({
  ...defaultMarkdownSerializer.nodes,
  text(state, node, parent, index) {
    // a ":name[" or ":name{" in text must not become a macro; text that
    // reads like an attribute stays text: {#…} at the end of a heading,
    // {width=…} or {height=…} right after an image
    const s = state as unknown as { esc: (str: string, start?: boolean) => string };
    const orig = s.esc;
    const headingEnd = parent.type === schema.nodes.heading && index === parent.childCount - 1;
    const afterImage = index > 0 && parent.child(index - 1).type === schema.nodes.image;
    s.esc = (str: string, start?: boolean) => {
      let out = orig.call(state, str, start).replace(/(^|[^\p{L}\p{N}_:/\\]):(?=[a-z])/gu, '$1\\:');
      if (start) out = out.replace(/^(\s*):(?=:)/, '$1\\:');
      if (headingEnd) out = out.replace(/\{(#[A-Za-z][A-Za-z0-9_-]{0,99}\}[ \t]*)$/, '\\{$1');
      if (afterImage) out = out.replace(/^\{((?:width|height)=)/, '\\{$1');
      return out;
    };
    try {
      state.text(node.text ?? '', !(state as unknown as { inAutolink?: boolean }).inAutolink);
    } finally {
      s.esc = orig;
    }
  },
  heading(state, node) {
    state.write(state.repeat('#', node.attrs.level as number) + ' ');
    state.renderInline(node, false);
    if (node.attrs.anchor) state.write(` {#${node.attrs.anchor as string}}`);
    state.closeBlock(node);
  },
  image(state, node, parent, index) {
    defaultMarkdownSerializer.nodes.image(state, node, parent, index);
    const size = [node.attrs.width ? `width=${node.attrs.width as number}` : '', node.attrs.height ? `height=${node.attrs.height as number}` : ''].filter(Boolean);
    if (size.length) state.write(`{${size.join(' ')}}`);
  },
  paragraph(state, node) {
    // the blank line after the block before is written first: since
    // prosemirror-markdown 1.14.1 the text of a line is gathered before it
    // is written, and a node that writes within the line (an image, a line
    // break, a block in the line) would else put that blank line into the
    // middle of the paragraph and join the paragraph to the block before
    state.write();
    state.renderInline(node);
    state.closeBlock(node);
  },
  bullet_list(state, node) {
    state.renderList(node, '  ', () => '- ');
  },
  list_item(state, node) {
    if (node.attrs.checked !== null) state.write(node.attrs.checked ? '[x] ' : '[ ] ');
    state.renderContent(node);
  },
  macro(state, node) {
    const { name, params, leaf } = node.attrs as { name: string; params: Record<string, string>; leaf: boolean };
    if (leaf) {
      state.write('::' + name + formatAttrs(params));
      state.closeBlock(node);
      return;
    }
    const fence = ':'.repeat(3 + macroDepth(node));
    state.write(fence + name + formatAttrs(params));
    state.ensureNewLine();
    // the parts, a horizontal rule between two (like a rule in the text)
    node.forEach((part, _off, i) => {
      if (i > 0) { state.write('---'); state.closeBlock(part); }
      state.renderContent(part);
    });
    // the fence follows the content directly (no blank line)
    (state as unknown as { closed: unknown }).closed = null;
    state.ensureNewLine();
    state.write(fence);
    state.closeBlock(node);
  },
  // written by the macro around it (see macro)
  macro_part(state, node) { state.renderContent(node); },
  macro_inline(state, node) {
    const { name, params, label } = node.attrs as { name: string; params: Record<string, string>; label: string };
    state.write(':' + name + '[' + label.replace(/\]/g, '\\]') + ']' + formatAttrs(params));
  },
  html_block(state, node) {
    state.write(node.attrs.html as string);
    state.closeBlock(node);
  },
  html_inline(state, node) {
    state.write(node.attrs.html as string);
  },
  table(state, node) {
    let merged = false;
    node.descendants((c) => { if ((c.attrs.colspan ?? 1) > 1 || (c.attrs.rowspan ?? 1) > 1 || c.attrs.color || c.attrs.bg) merged = true; return !merged; });
    if (merged) {
      // GFM tables cannot merge cells nor color them: keep the table as HTML
      // (it becomes a table of the editor again when read, see htmlTables)
      state.write(tableHTML(node));
      state.closeBlock(node);
      return;
    }
    const rows: string[][] = [];
    let aligns: (string | null)[] = [];
    node.forEach((row, _o, ri) => {
      const cells: string[] = [];
      row.forEach((cell) => {
        if (ri === 0) aligns.push(cell.attrs.align as string | null);
        cells.push(inlineOf(state, cell).replace(/\n/g, '<br>').replace(/(^|[^\\])\|/g, '$1\\|').trim());
      });
      rows.push(cells);
    });
    const cols = Math.max(...rows.map((r) => r.length), 1);
    aligns = Array.from({ length: cols }, (_, i) => aligns[i] ?? null);
    const line = (r: string[]) => '| ' + Array.from({ length: cols }, (_, i) => r[i] ?? '').join(' | ') + ' |';
    state.write(line(rows[0] ?? []));
    state.ensureNewLine();
    state.write('|' + aligns.map((a) => (a === 'center' ? ' :---: |' : a === 'right' ? ' ---: |' : a === 'left' ? ' :--- |' : ' --- |')).join(''));
    for (const r of rows.slice(1)) {
      state.ensureNewLine();
      state.write(line(r));
    }
    state.closeBlock(node);
  },
  table_row() { /* written by table */ },
  table_cell() { /* written by table */ },
  table_header() { /* written by table */ },
}, {
  ...defaultMarkdownSerializer.marks,
  strike: { open: '~~', close: '~~', mixable: true, expelEnclosingWhitespace: true },
});

/** Serializes a document to Markdown. */
export function serialize(doc: PMNode): string {
  return serializer.serialize(doc, { tightLists: true }).replace(/\n{3,}/g, '\n\n').trim() + '\n';
}
