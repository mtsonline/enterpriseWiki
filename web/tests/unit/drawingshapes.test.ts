// Drawing together: shapes of others are checked before they are shown (as
// the server checks a saved drawing), and every editor comes to the same
// shapes whatever the order of the changes.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { acceptShape, merge, newer, safeLink, type Shape } from '../../../plugins/content_drawing/web/shapes';

const shape = (id: string, version: number, versionNonce = 1, more: Record<string, unknown> = {}): Shape =>
  ({ id, type: 'rectangle', version, versionNonce, ...more });

test('shapes of others: only the kinds of a drawing, safe links, no data of other applications', () => {
  assert.ok(acceptShape(shape('a', 1)));
  for (const type of ['embeddable', 'iframe', 'magicframe', 'image', 'selection', '']) {
    assert.equal(acceptShape({ ...shape('a', 1), type }), null, type);
  }
  for (const link of ['javascript:alert(1)', 'data:text/html,x', '//evil.example/', 'https://example.com/a b', 'vbscript:x', '\\\\host']) {
    assert.equal(acceptShape(shape('a', 1, 1, { link })), null, link);
  }
  assert.ok(acceptShape(shape('a', 1, 1, { link: 'https://example.com/a' })));
  assert.ok(acceptShape(shape('a', 1, 1, { link: '/c/team' })));
  assert.ok(acceptShape(shape('a', 1, 1, { link: null })));
  assert.equal(acceptShape(shape('a', 1, 1, { customData: { x: 1 } }))?.customData, undefined);
  for (const bad of [null, 1, 'x', [], { type: 'rectangle' }, { ...shape('', 1) }, { ...shape('a', 1), version: '2' }, { ...shape('a', 1), versionNonce: 1.5 }]) {
    assert.equal(acceptShape(bad), null, JSON.stringify(bad));
  }
  assert.equal(safeLink(''), true);
});

test('the newer version of a shape wins, at the same version the smaller nonce', () => {
  assert.ok(newer(shape('a', 2), shape('a', 1)));
  assert.ok(!newer(shape('a', 1), shape('a', 2)));
  assert.ok(newer(shape('a', 2, 1), shape('a', 2, 5)));
  assert.ok(!newer(shape('a', 2, 5), shape('a', 2, 1)));
  assert.ok(!newer(shape('a', 2, 1), shape('a', 2, 1)));
  assert.ok(newer(shape('a', 1), undefined));
});

test('merging gives every editor the same shapes, in any order', () => {
  const local = [shape('a', 1), shape('b', 3)];
  const remote = [shape('b', 2), shape('a', 4), shape('c', 1)];
  const r = merge(local, remote);
  assert.ok(r.changed);
  assert.deepEqual(r.shapes.map((s) => `${s.id}${s.version}`), ['a4', 'b3', 'c1']);
  assert.equal(merge(r.shapes, remote).changed, false);
  // the other way round the same versions win
  const back = merge(remote, local);
  assert.deepEqual(back.shapes.map((s) => `${s.id}${s.version}`).sort(), ['a4', 'b3', 'c1']);
  // a deletion is a newer version too
  const del = merge(r.shapes, [shape('c', 2, 1, { isDeleted: true })]);
  assert.equal(del.shapes.find((s) => s.id === 'c')?.isDeleted, true);
});
