// Shamir's secret sharing in the browser reads and writes the same shares
// as internal/shamir (the vector is shared with shamir_test.go).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { combine, parseShare, shareText, split } from '../../src/core/shamir';

const secret = new TextEncoder().encode('enterprise wiki emergency code!!');
const shares = [
  'EWK1-3-1-YWHN-IBOS-2AJM-TE6F-ICL4-SC6J-YDC4-3BOS-A7CY-5Q6Z-YDBQ-7REF-IGAQ-RWKU',
  'EWK1-3-2-5FRS-P6NL-NCU7-W5AY-VY5X-XLVZ-HEJP-MO2O-VCVV-KCXI-KBG6-5ICA-46XA-QQW4',
  'EWK1-3-3-JGBY-PGIL-ZDEV-XFFY-Z3N5-XTQZ-3GZF-NW7O-ZAF3-LKSI-WDWY-4AFA-Q4HA-V4YU',
  'EWK1-3-4-C4A7-ELPF-K6ZV-6IAH-ASCX-F3WI-G45W-364N-32AL-K6KF-LLYG-TPP2-VZMQ-Q4VP',
  'EWK1-3-5-W7QV-ETKF-67J7-7QFH-MRS5-FDTI-26N4-2GZN-XYQF-LWPF-XJIA-SHI2-Z34Q-MVJF',
];
const vectorFill = (b: Uint8Array) => { for (let i = 0; i < b.length; i++) b[i] = (i * 37 + 11) & 0xff; };

test('the shared vector: same shares as the server, any three give the secret', async () => {
  const made = split(secret, 5, 3, vectorFill);
  assert.deepEqual(await Promise.all(made.map(shareText)), shares);
  const read = await Promise.all([shares[4], shares[1], shares[2]].map((s) => parseShare(s.toLowerCase().replaceAll('-', ' - '))));
  assert.deepEqual(combine(read), secret);
});

test('every window of k shares gives the secret; fewer do not', () => {
  const s = new Uint8Array(32);
  crypto.getRandomValues(s);
  for (const [n, k] of [[2, 2], [3, 2], [5, 3], [10, 10], [255, 2]]) {
    const sh = split(s, n, k);
    for (let start = 0; start + k <= n; start += Math.max(1, Math.floor(n / 7))) assert.deepEqual(combine(sh.slice(start, start + k)), s);
    assert.throws(() => combine(sh.slice(0, k - 1)));
  }
  assert.throws(() => split(s, 3, 1));
  assert.throws(() => split(s, 2, 3));
  assert.throws(() => split(s, 256, 2));
});

test('a mistyped share is noticed', async () => {
  await assert.rejects(parseShare(shares[0].replace('YWHN', 'YWHM')));
  await assert.rejects(parseShare('hello'));
});
