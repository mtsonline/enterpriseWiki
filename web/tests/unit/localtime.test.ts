import { test } from 'node:test';
import assert from 'node:assert/strict';
import { localInput } from '../../src/core/localtime';

test('a moment becomes the value of a datetime-local input in the local time zone', () => {
  const moment = new Date(2027, 0, 2, 9, 30).toISOString();
  assert.equal(localInput(moment), '2027-01-02T09:30');
  // and back: what the input gives is the same moment again
  assert.equal(new Date(localInput(moment)).toISOString(), moment);
  assert.equal(localInput('2027-12-31T23:05:00Z'), localInput(new Date(Date.UTC(2027, 11, 31, 23, 5)).toISOString()));
});

test('no valid moment gives an empty input', () => {
  assert.equal(localInput('tomorrow'), '');
  assert.equal(localInput(''), '');
});
