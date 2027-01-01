// The parts of container macros are nodes of their own in the editor
// (decision of 01.01.2027): the Markdown stays the same, a horizontal rule
// at the top level of a body separates two parts.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { EditorState, TextSelection } from 'prosemirror-state';
import { parse, serialize } from '../../src/editor/markdown';
import { normalizeParts, part, removeEmptyPart } from '../../src/editor/parts';
import { schema } from '../../src/editor/schema';

const nodes = schema.nodes;

test('the parts of a body become part nodes, the Markdown stays the same', () => {
  const src = ':::columns\nLeft\n\n---\n\nMiddle\n\n---\n\nRight\n:::';
  const doc = parse(src);
  const macro = doc.firstChild!;
  assert.equal(macro.type, nodes.macro);
  assert.equal(macro.childCount, 3);
  macro.forEach((c) => assert.equal(c.type, nodes.macro_part));
  assert.deepEqual([0, 1, 2].map((i) => macro.child(i).textContent), ['Left', 'Middle', 'Right']);
  assert.equal(serialize(doc).trim(), src);
});

test('a rule inside a nested block stays a rule of that block', () => {
  const src = ':::tabs\n### One\n\n> quoted\n>\n> ***\n>\n> more\n\n---\n\n### Two\n\ntext\n:::';
  const doc = parse(src);
  assert.equal(doc.firstChild!.childCount, 2, 'the rule in the quote separates nothing');
  assert.equal(serialize(doc).trim(), src.replace('***', '---'));
});

test('nested macros keep their own parts and fences', () => {
  const src = '::::columns\n:::tabs\n### A\n\nx\n\n---\n\n### B\n\ny\n:::\n\n---\n\nRight\n::::';
  const doc = parse(src);
  const outer = doc.firstChild!;
  assert.equal(outer.childCount, 2);
  const inner = outer.child(0).firstChild!;
  assert.equal(inner.type, nodes.macro);
  assert.equal(inner.childCount, 2);
  assert.equal(serialize(doc).trim(), src);
});

test('a macro without parts has one part; an empty body one empty part', () => {
  const panel = parse(':::panel{type=info}\nHello\n:::').firstChild!;
  assert.equal(panel.childCount, 1);
  const empty = parse(':::panel\n:::').firstChild!;
  assert.equal(empty.childCount, 1);
  assert.equal(empty.firstChild!.firstChild!.type, nodes.paragraph);
  assert.equal(parse('::toc').firstChild!.childCount, 0, 'a leaf has no parts');
});

test('a rule inserted at the top level of a part splits the part', () => {
  const macro = nodes.macro.create({ name: 'columns', params: {}, leaf: false }, [
    nodes.macro_part.create(null, [
      nodes.paragraph.create(null, schema.text('a')), nodes.horizontal_rule.create(), nodes.paragraph.create(null, schema.text('b')),
    ]),
    part([nodes.paragraph.create(null, schema.text('c'))]),
  ]);
  const state = EditorState.create({ doc: nodes.doc.create(null, [macro]) });
  const tr = normalizeParts(state);
  assert.ok(tr, 'something to do');
  const out = tr.doc.firstChild!;
  assert.deepEqual([0, 1, 2].map((i) => out.child(i).textContent), ['a', 'b', 'c']);
  assert.equal(normalizeParts(state.apply(tr)), null, 'nothing left to do');
});

test('a container macro that lost all parts gets an empty one', () => {
  const macro = nodes.macro.create({ name: 'panel', params: {}, leaf: false });
  const state = EditorState.create({ doc: nodes.doc.create(null, [macro, nodes.paragraph.create()]) });
  const tr = normalizeParts(state);
  assert.ok(tr);
  assert.equal(tr.doc.firstChild!.childCount, 1);
});

test('typing a rule at the end of a part goes on in a new empty part', () => {
  const macro = nodes.macro.create({ name: 'columns', params: {}, leaf: false }, [
    nodes.macro_part.create(null, [nodes.paragraph.create(null, schema.text('Left')), nodes.paragraph.create(null, schema.text('--'))]),
    part([nodes.paragraph.create(null, schema.text('Mid'))]),
  ]);
  const doc = nodes.doc.create(null, [macro]);
  let state = EditorState.create({ doc, selection: TextSelection.create(doc, 11) });
  // what the input rule for "---" does: the paragraph becomes a rule
  const $s = state.doc.resolve(9);
  state = state.apply(state.tr.replaceRangeWith($s.before(), $s.after(), nodes.horizontal_rule.create()));
  const tr = normalizeParts(state)!;
  const out = tr.doc.firstChild!;
  assert.deepEqual([0, 1, 2].map((i) => out.child(i).textContent), ['Left', '', 'Mid']);
  const $c = tr.doc.resolve(tr.selection.from);
  assert.equal($c.node($c.depth - 1), out.child(1), 'the cursor is in the new part');
});

test('Backspace in an empty part takes it away, the last part stays', () => {
  const two = nodes.macro.create({ name: 'columns', params: {}, leaf: false }, [part([nodes.paragraph.create(null, schema.text('a'))]), part([])]);
  let doc = nodes.doc.create(null, [two]);
  // macro 0, part 1, para 2 ("a" 3), part 6, para 7 (empty, cursor 8)
  let state = EditorState.create({ doc, selection: TextSelection.create(doc, 8) });
  let out: import('prosemirror-state').Transaction | undefined;
  assert.equal(removeEmptyPart(state, (tr) => { out = tr; }), true);
  assert.equal(out!.doc.firstChild!.childCount, 1);
  assert.equal(out!.selection.from, 4, 'at the end of the part before');
  const one = nodes.macro.create({ name: 'panel', params: {}, leaf: false }, [part([])]);
  doc = nodes.doc.create(null, [one]);
  state = EditorState.create({ doc, selection: TextSelection.create(doc, 3) });
  assert.equal(removeEmptyPart(state), false, 'the only part stays');
});
