// WCAG 2.5.3 (label in name): a button whose visible text comes from one
// string and whose accessible name (ariaLabel) from another must have the
// visible text inside the accessible name, in every language, so people
// who operate it by voice can say what they see (security review round 2,
// R4: "Edit" named "Change the limit of …").
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';

const root = process.cwd();
const locales = ['de', 'en'].map((l) => [l, JSON.parse(fs.readFileSync(path.join(root, '..', 'internal', 'i18n', 'locales', l + '.json'), 'utf8')) as Record<string, string>] as const);

function sources(dir: string): string[] {
  return fs.readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
    const p = path.join(dir, e.name);
    if (e.isDirectory()) return sources(p);
    return e.name.endsWith('.ts') ? [p] : [];
  });
}

// the text of a string without its placeholders, lower case, single spaces
const plain = (s: string) => s.replace(/\{[^}]*\}/g, ' ').replace(/[„“”"«»]/g, ' ').toLowerCase().replace(/\s+/g, ' ').trim();

test('the visible text of a button is part of its accessible name', () => {
  // button(t('visible'), …, { … ariaLabel: t('name' …) … }) on one line
  const re = /button\(\s*t\('([^']+)'\)[^\n]*?ariaLabel:\s*t\('([^']+)'/g;
  const pairs = new Map<string, string>();
  for (const f of sources(path.join(root, 'src'))) {
    for (const m of fs.readFileSync(f, 'utf8').matchAll(re)) pairs.set(`${m[1]} ${m[2]}`, path.relative(root, f));
  }
  assert.ok(pairs.size > 10, `only ${pairs.size} buttons with a separate name found: the pattern no longer fits the code`);
  const bad: string[] = [];
  for (const [pair, file] of pairs) {
    const [visible, name] = pair.split(' ');
    for (const [lang, strings] of locales) {
      const v = strings[visible], n = strings[name];
      if (v === undefined || n === undefined) continue; // TestLocaleParity reports missing strings
      // the name holds the visible words in their order (placeholders and
      // quotation marks aside)
      const words = plain(v).split(' ');
      const have = plain(n);
      if (!have.includes(words.join(' '))) bad.push(`${lang} ${file}: "${v}" is not in "${n}" (${visible} / ${name})`);
    }
  }
  assert.deepEqual(bad, []);
});
