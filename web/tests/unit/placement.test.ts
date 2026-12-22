// Resolution of placements: kinds of positions and the level of one page.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { kindOf, resolvePlacements, showsWhile, type BlockDefault } from '../../src/core/placement';

const blocks: BlockDefault[] = [
  { id: 'core.search', position: 'header-tools', order: 10, kind: 'site' },
  { id: 'core.element.title', position: 'element-header', order: 10, kind: 'element' },
  { id: 'core.share', position: 'element-toolbar', order: 120, kind: 'element' },
];

test('a level of one page arranges only element blocks at element positions', () => {
  const r = resolvePlacements([
    { level: 'instance', target: '7', placements: [
      { block: 'core.search', position: '', sort: 0 },
      { block: 'core.element.title', position: '', sort: 0 },
      { block: 'core.share', position: 'element-footer', sort: 5 },
    ] },
  ], blocks);
  assert.deepEqual(r.get('core.search'), [{ position: 'header-tools', sort: 10 }], 'a page cannot hide site blocks');
  assert.deepEqual(r.get('core.element.title'), [], 'title hidden');
  assert.deepEqual(r.get('core.share'), [{ position: 'element-footer', sort: 5 }]);
});

test('a position of the wrong kind is ignored', () => {
  const r = resolvePlacements([
    { level: 'site', target: '', placements: [
      { block: 'core.search', position: 'element-footer', sort: 1 },
      { block: 'core.share', position: 'sidebar', sort: 1 },
    ] },
  ], blocks);
  assert.deepEqual(r.get('core.search'), []);
  assert.deepEqual(r.get('core.share'), []);
});

test('required on the site: lower levels (also one page) keep it', () => {
  const r = resolvePlacements([
    { level: 'site', target: '', placements: [{ block: 'core.share', position: 'element-header', sort: 1, required: true }] },
    { level: 'instance', target: '7', placements: [{ block: 'core.share', position: '', sort: 0 }] },
  ], blocks);
  assert.deepEqual(r.get('core.share'), [{ position: 'element-header', sort: 1 }]);
});

test('the parts of the editing fit every position of an element page, not those of the site', () => {
  const ed: BlockDefault[] = [{ id: 'core.editor.tags', position: 'element-fields', order: 10, kind: 'element' }];
  const r = resolvePlacements([
    { level: 'site', target: '', placements: [{ block: 'core.editor.tags', position: 'sidebar', sort: 1 }] },
    { level: 'category', target: '3', placements: [{ block: 'core.editor.tags', position: 'element-properties', sort: 1 }] },
  ], ed);
  assert.deepEqual(r.get('core.editor.tags'), [{ position: 'element-properties', sort: 1 }]);
});

test('reading or editing: the parts of the editing only while editing, other blocks with the option on_edit', () => {
  assert.equal(showsWhile({ editing: 'only' }, undefined, false), false);
  assert.equal(showsWhile({ editing: 'only' }, undefined, true), true);
  assert.equal(showsWhile({ editing: 'also' }, undefined, false), true);
  assert.equal(showsWhile({ editing: 'also' }, undefined, true), true);
  assert.equal(showsWhile({}, undefined, false), true);
  assert.equal(showsWhile({}, undefined, true), false);
  assert.equal(showsWhile({}, { on_edit: true }, true), true);
  assert.equal(showsWhile({}, { on_edit: 'yes' }, true), false, 'only a checked true');
  // only while editing (e.g. the properties above the content)
  assert.equal(showsWhile({}, { edit_only: true }, false), false);
  assert.equal(showsWhile({}, { edit_only: true }, true), true);
  assert.equal(showsWhile({}, { edit_only: true }, false, true), true, 'only while editing: also in the edit mode of the page read');
  assert.equal(showsWhile({}, undefined, false, true), true, 'other blocks: the edit mode changes nothing');
  assert.equal(showsWhile({ editing: 'also' }, { edit_only: true }, false), true, 'the info bar stays');
});

test('a category arranges its start page at the positions of a page', () => {
  // a category page has the positions of a page (decision of the project owner, 30.11.2026);
  // a position that does not fit the kind of a block is ignored
  const bl: BlockDefault[] = [
    { id: 'core.category.title', position: 'element-header', order: 10, kind: 'element' },
    { id: 'core.search', position: 'header-tools', order: 10, kind: 'site' },
  ];
  const r = resolvePlacements([
    { level: 'category', target: '4', placements: [
      { block: 'core.category.title', position: 'element-aside', sort: 5 },
      { block: 'core.search', position: 'element-content', sort: 1 },
    ] },
  ], bl);
  assert.deepEqual(r.get('core.category.title'), [{ position: 'element-aside', sort: 5 }]);
  assert.deepEqual(r.get('core.search'), []);
  assert.equal(kindOf('element-content'), 'element');
  assert.equal(kindOf('dashboard-1'), 'dashboard');
});

test('the default placement keeps the default options of a block (properties only while editing)', () => {
  const blocks: BlockDefault[] = [{ id: 'core.properties', position: 'element-header', order: 105, kind: 'element', options: { edit_only: true } }];
  assert.deepEqual(resolvePlacements([], blocks).get('core.properties'), [{ position: 'element-header', sort: 105, options: { edit_only: true } }]);
  // a level that places the block decides itself: without the option, always
  const placed = resolvePlacements([{ level: 'instance', target: '7', placements: [{ block: 'core.properties', position: 'element-header', sort: 105 }] }], blocks);
  assert.deepEqual(placed.get('core.properties'), [{ position: 'element-header', sort: 105 }]);
});
