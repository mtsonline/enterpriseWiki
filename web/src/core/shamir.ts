// Shamir's secret sharing in the browser, the same method and text form as
// internal/shamir (shared test vectors): a secret is split into n shares of
// which any k give it back; fewer than k tell nothing. The field is GF(2^8)
// with the polynomial of AES. Used by the emergency code of the key
// management: the code is made and split here, so the server never sees it.

export interface Share { k: number; x: number; y: Uint8Array }

export const MAX_SHARES = 255;

const exp = new Uint8Array(256);
const log = new Uint8Array(256);

function mulSlow(a: number, b: number): number {
  let p = 0;
  while (b) {
    if (b & 1) p ^= a;
    const hi = a & 0x80;
    a = (a << 1) & 0xff;
    if (hi) a ^= 0x1b;
    b >>= 1;
  }
  return p;
}

{
  let x = 1;
  for (let i = 0; i < 255; i++) {
    exp[i] = x;
    log[x] = i;
    x = mulSlow(x, 3);
  }
  exp[255] = exp[0];
}

function mul(a: number, b: number): number {
  return a && b ? exp[(log[a] + log[b]) % 255] : 0;
}

function div(a: number, b: number): number {
  return a ? exp[(log[a] - log[b] + 255) % 255] : 0;
}

/** Fills bytes with random values (the browser's crypto by default). */
export type RandomFill = (bytes: Uint8Array<ArrayBuffer>) => void;
const cryptoFill: RandomFill = (b) => { crypto.getRandomValues(b); };

/** Splits secret into n shares, any k of which give it back. */
export function split(secret: Uint8Array, n: number, k: number, fill: RandomFill = cryptoFill): Share[] {
  if (!(k >= 2 && k <= n && n <= MAX_SHARES) || !secret.length) throw new Error('shamir: need 2 <= k <= n <= 255 and a secret');
  const len = secret.length;
  const coef = new Uint8Array((k - 1) * len);
  fill(coef);
  const out: Share[] = [];
  for (let i = 0; i < n; i++) {
    const x = i + 1;
    const y = new Uint8Array(len);
    for (let b = 0; b < len; b++) {
      let acc = 0;
      for (let c = k - 2; c >= 0; c--) acc = mul(acc, x) ^ coef[c * len + b];
      y[b] = mul(acc, x) ^ secret[b];
    }
    out.push({ k, x, y });
  }
  return out;
}

/** Gives the secret back from at least k shares of one split. */
export function combine(shares: Share[]): Uint8Array {
  if (!shares.length) throw new Error('shamir: no shares');
  const { k } = shares[0];
  const len = shares[0].y.length;
  if (k < 2 || shares.length < k) throw new Error(`shamir: ${k} shares are needed`);
  const seen = new Set<number>();
  for (const s of shares) {
    if (s.k !== k || s.y.length !== len || s.x < 1 || seen.has(s.x)) throw new Error('shamir: the shares do not belong together');
    seen.add(s.x);
  }
  const use = shares.slice(0, k);
  const secret = new Uint8Array(len);
  use.forEach((si, i) => {
    let l = 1;
    use.forEach((sj, j) => { if (i !== j) l = mul(l, div(sj.x, sj.x ^ si.x)); });
    for (let b = 0; b < len; b++) secret[b] ^= mul(si.y[b], l);
  });
  return secret;
}

const ALPHA = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';

function base32(bytes: Uint8Array): string {
  let out = '';
  let bits = 0;
  let value = 0;
  for (const b of bytes) {
    value = (value << 8) | b;
    bits += 8;
    while (bits >= 5) {
      out += ALPHA[(value >>> (bits - 5)) & 31];
      bits -= 5;
    }
  }
  if (bits > 0) out += ALPHA[(value << (5 - bits)) & 31];
  return out;
}

function unbase32(text: string): Uint8Array | null {
  const out: number[] = [];
  let bits = 0;
  let value = 0;
  for (const ch of text) {
    const v = ALPHA.indexOf(ch);
    if (v < 0) return null;
    value = ((value << 5) | v) & 0xffff;
    bits += 5;
    if (bits >= 8) {
      out.push((value >>> (bits - 8)) & 0xff);
      bits -= 8;
    }
  }
  return new Uint8Array(out);
}

async function check(head: string): Promise<string> {
  const sum = new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(head)));
  return base32(sum).slice(0, 4);
}

/** The share as text ("EWK1-k-x-DATA…-CHECK"), as internal/shamir writes it. */
export async function shareText(s: Share): Promise<string> {
  const data = base32(s.y).match(/.{1,4}/g) ?? [];
  const head = `EWK1-${s.k}-${s.x}-${data.join('-')}`;
  return `${head}-${await check(head)}`;
}

/** Reads a share; spaces and case do not matter. Throws when mistyped. */
export async function parseShare(text: string): Promise<Share> {
  const t = text.replace(/\s+/g, '').toUpperCase();
  const parts = t.split('-');
  if (parts.length < 5 || parts[0] !== 'EWK1') throw new Error('not a share');
  const head = parts.slice(0, -1).join('-');
  if ((await check(head)) !== parts[parts.length - 1]) throw new Error('mistyped');
  const k = Number(parts[1]);
  const x = Number(parts[2]);
  const y = unbase32(parts.slice(3, -1).join(''));
  if (!Number.isInteger(k) || !Number.isInteger(x) || k < 2 || k > MAX_SHARES || x < 1 || x > MAX_SHARES || !y?.length) throw new Error('not a share');
  return { k, x, y };
}
