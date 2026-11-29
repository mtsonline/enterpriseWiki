// The layout of an element page (core/pageLayout.ts): the default, the
// positions a template brings, what a layout not checked yet becomes, and
// the numbers shared with the server (limits.json of core.template).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { DEFAULT_PAGE_LAYOUT, PAGE_BLOCK_MIN_REM, PAGE_CONTENT_MIN_REM, blockStyle, layoutPositions, pageLayoutOf, type PageLayout } from '../../src/core/pageLayout';
import { ELEMENT_POSITIONS, REQUIRED_PAGE_POSITIONS } from '../../src/core/placement';
import { pageSchema } from '../../src/core/templateSchema';
import limits from '../../../plugins/core_template/limits.json';

test('the default layout has every position of a page once', () => {
  const got = layoutPositions(DEFAULT_PAGE_LAYOUT);
  assert.equal(new Set(got).size, got.length);
  assert.deepEqual([...got].sort(), [...ELEMENT_POSITIONS].sort());
});

test('the numbers of the layout are those the server checks with', () => {
  assert.equal(limits.page_block_min_rem, PAGE_BLOCK_MIN_REM);
  assert.equal(limits.page_content_min_rem, PAGE_CONTENT_MIN_REM);
  assert.deepEqual([...limits.page_positions].sort(), [...ELEMENT_POSITIONS].sort());
});

test('a page shows only the positions its template brings; empty areas and rows are left out', () => {
  const l = pageLayoutOf(undefined, (p) => p !== 'element-aside' && p !== 'element-footer');
  assert.ok(!layoutPositions(l).includes('element-aside'));
  assert.ok(!l.rows.some((r) => r.id === 'foot'), 'the row of the foot is gone');
  assert.deepEqual(l.rows.find((r) => r.id === 'main')?.blocks.find((b) => b.id === 'side')?.positions, ['element-properties']);
});

test('a layout without a required position (a draft not checked) still has it, at the end', () => {
  const draft: PageLayout = { rows: [{ id: 'one', blocks: [{ id: 'all', positions: ['element-content', 'element-content', 'sidebar', 'element-header'], width: 0, layout: 'column', align: 'start' }] }] };
  const l = pageLayoutOf(draft, () => true);
  const got = layoutPositions(l);
  assert.deepEqual(got.slice(0, 2), ['element-content', 'element-header'], 'each position once, none of the frame');
  for (const p of REQUIRED_PAGE_POSITIONS) assert.ok(got.includes(p), p);
  assert.equal(l.rows.at(-1)?.id, 'required');
});

test('the CSS of an area: only numbers, the content needs more room', () => {
  const [body, side] = DEFAULT_PAGE_LAYOUT.rows[2].blocks;
  assert.deepEqual(blockStyle(body), { '--ew-pb-flex': `999 1 ${PAGE_CONTENT_MIN_REM}rem`, '--ew-pb-min': `min(${PAGE_CONTENT_MIN_REM}rem, 100%)` });
  assert.deepEqual(blockStyle(side), { '--ew-pb-flex': '1 0 min(20rem, 100%)', '--ew-pb-min': 'min(20rem, 100%)' });
  assert.equal(blockStyle({ ...side, height: 12 })['--ew-pb-height'], '12rem');
  // a value of another form never gets in
  const bad = blockStyle({ ...side, width: '1px; color: red' as unknown as number, height: -3 });
  assert.equal(bad['--ew-pb-height'], undefined);
  assert.ok(!Object.values(bad).some((v) => v.includes('red')));
});

test('the schematic of a page follows its layout and stacks where the areas have no room', () => {
  const wide = pageSchema('element', { width: 1280, height: 800 });
  const narrow = pageSchema('element', { width: 390, height: 844 });
  const main = (rows: ReturnType<typeof pageSchema>) => rows.find((r) => r.areas.some((a) => a.positions.includes('element-content')))!;
  assert.equal(main(wide).columns, undefined, 'side by side on the desktop');
  assert.equal(main(narrow).columns, 1, 'one below the other on the phone');
  assert.deepEqual(wide.flatMap((r) => r.areas.flatMap((a) => a.positions)), layoutPositions(DEFAULT_PAGE_LAYOUT));
});
