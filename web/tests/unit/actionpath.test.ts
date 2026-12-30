// The path of an action of a plugin's view, filled from params.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { actionPath, pathValueOK } from '../../src/core/actionpath';

test('the {name} segments are filled and leave the body', () => {
  const got = actionPath('lists/{list}/issues/{issue}/send', { list: 'news letter', issue: 7, note: 'x' });
  assert.equal(got.path, 'lists/news%20letter/issues/7/send');
  assert.deepEqual(got.body, { note: 'x' });
  assert.deepEqual(actionPath('greetings', { a: 1 }), { path: 'greetings', body: { a: 1 } });
});

test('a value that is not one segment is refused', () => {
  for (const v of ['', '.', '..', 'a/b', 'a?b', 'a#b', '%2F', 'a\\b', 'a\tb', 'x'.repeat(201), true, null, undefined, {}, Number.NaN]) {
    assert.equal(pathValueOK(v), false, JSON.stringify(v));
  }
  for (const v of ['news', 'a-1_b.c~d', 12, 'Ä']) assert.equal(pathValueOK(v), true, String(v));
  assert.throws(() => actionPath('lists/{list}', {}));
  assert.throws(() => actionPath('lists/{list}', { list: '../admin' }));
});
