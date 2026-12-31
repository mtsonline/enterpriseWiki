// Every block of the wiki survives the visual editor: Markdown -> editor ->
// Markdown gives the same text, and every setting keeps its exact value
// (decision of 30.12.2026: what is placed in the editor is saved exactly
// and shown again exactly). The blocks come from the list the wiki writes
// for the import helper (TestImportCapabilities keeps it current), so a new
// block is tested here without anyone adding a case.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parse, serialize } from '../../src/editor/markdown';
import { formatAttrs, parseAttrs } from '../../src/editor/attrs';
import wiki from '../../../tools/importhelper/capabilities/wiki.json';
import textCases from '../../../internal/content/testdata/blockoptions_text_cases.json';

interface Param { name: string; type: string; options?: string[] }
interface Macro { name: string; has_body: boolean; inline: boolean; parts: boolean; params: Param[] }

// the richest valid text of the block options (colours, picture, overlay)
const optionsText = (textCases.ok as { text: string }[]).reduce((a, b) => (b.text.length > a.length ? b.text : a), '');

/** A value for a parameter that is hard to keep: quotes, braces,
 * backslashes, line breaks and characters outside ASCII where the type
 * allows them. */
function sample(p: Param): string {
  switch (p.type) {
    case 'select': return p.options?.[p.options.length - 1] ?? 'x';
    case 'bool': return 'true';
    case 'number': return '12';
    case 'date': return '2026-12-31';
    case 'time': return '13:45';
    case 'url': return 'https://example.com/a?b=c&d=e#f';
    case 'textarea': return 'Zeile 1 "zitiert"\nZeile 2 {Klammer} \\ Ende';
    case 'custom:blockoptions': return optionsText;
    case 'text': return 'Wert mit "Anführung", {Klammer}, \\ und Ümlaut';
    default: return 'wert-1';
  }
}

function paramsOf(m: Macro): Record<string, string> {
  const out: Record<string, string> = {};
  for (const p of m.params) if (p.name) out[p.name] = sample(p);
  return out;
}

/** The Markdown of a block with every parameter set, in the form the
 * editor writes (attributes sorted, as formatAttrs does). */
function markdownOf(m: Macro): string {
  const attrs = formatAttrs(paramsOf(m));
  if (m.inline) return `Vorher :${m.name}[Beschriftung]${attrs} nachher.\n`;
  if (!m.has_body) return `::${m.name}${attrs}\n`;
  const body = m.parts
    ? 'Teil eins mit **fett**.\n\n---\n\nTeil zwei mit [Link](https://example.com).\n'
    : 'Absatz mit **fett**, *kursiv* und [Link](https://example.com).\n\n- eins\n- zwei\n';
  return `:::${m.name}${attrs}\n${body}:::\n`;
}

/** The parameters of the first block named name in Markdown text. */
function paramsIn(md: string, name: string): Record<string, string> | null {
  const at = md.indexOf(name + (md.includes(`:${name}[`) ? '[' : '{'));
  if (at < 0) return {};
  let i = md.indexOf('{', at + name.length);
  if (md.slice(at + name.length).startsWith('[')) i = md.indexOf(']{', at) + 1;
  // the attributes end at the closing brace outside quotes
  let q = false;
  for (let j = i + 1; j < md.length; j++) {
    if (q && md[j] === '\\') { j++; continue; }
    if (md[j] === '"') q = !q;
    else if (!q && md[j] === '}') return parseAttrs(md.slice(i + 1, j));
  }
  return null;
}

const macros = (wiki as { macros: Macro[] }).macros;

test('the list of blocks is there', () => {
  assert.ok(macros.length >= 70, `only ${macros.length} blocks`);
});

for (const m of macros) {
  test(`round trip of the block ${m.name}`, () => {
    const md = markdownOf(m);
    const out = serialize(parse(md));
    assert.equal(out, md, `${m.name}: the editor changed the text`);
    assert.deepEqual(paramsIn(out, m.name), paramsOf(m), `${m.name}: a setting changed`);
  });
}

test('blocks inside blocks keep their place and settings', () => {
  const md = '::::columns{options="bg_color:#0b3a6b text_color:#ffffff"}\n:::panel{title="Links \\"oben\\"" type=info}\nInnen\n:::\n\n---\n\n:::panel{type=warning}\nRechts\n:::\n::::\n';
  assert.equal(serialize(parse(md)), md);
});
