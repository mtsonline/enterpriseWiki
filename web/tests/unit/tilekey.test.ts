// The key of a tile of an SDK plugin in its block id on the dashboard.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { tileKey } from '../../src/core/tilekey';

test('a short key reads plugin and view back', () => {
  assert.equal(tileKey('example.hello', 'tile'), 'example_hello__tile');
  assert.equal(tileKey('acme.board-x', 'my-tile'), 'acme_board-x__my-tile');
});

test('different views keep different keys', () => {
  assert.notEqual(tileKey('a.b', 'c'), tileKey('a.bc', ''));
});

test('a key that would be too long is a hash, the same every time', () => {
  const k = tileKey('com.example-company.knowledge-board', 'weekly-overview');
  assert.match(k, /^x[0-9a-f]{16}$/);
  assert.equal(tileKey('com.example-company.knowledge-board', 'weekly-overview'), k);
  assert.notEqual(tileKey('com.example-company.knowledge-board', 'weekly-overview2'), k);
});

test('every key fits the block id of the server', () => {
  for (const [p, v] of [['a.b', 'c'], [`${'x'.repeat(30)}.y`, 'z'.repeat(32)]]) assert.match(tileKey(p, v), /^[a-z0-9_-]{1,40}$/);
});
