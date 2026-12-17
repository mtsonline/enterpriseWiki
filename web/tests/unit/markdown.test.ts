// Markdown round trips of the editor (parse -> serialize keeps the text).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parse, serialize } from '../../src/editor/markdown';

const same = [
  '# Title\n\nHello **bold** and *it* and ~~gone~~ and `code`.\n',
  '- one\n- two\n  - nested\n',
  '3. a\n4. b\n',
  '- [ ] open\n- [x] done\n',
  '> quote\n>\n> more\n',
  '```go\nx := 1\n```\n',
  '| A | B |\n| --- | :---: |\n| 1 | x \\| y |\n',
  '::toc{levels=3}\n',
  ':::panel{title="A note" type=info}\nText **inside**\n:::\n',
  '::::columns\n:::panel{type=info}\ninner\n:::\n\nafter\n::::\n',
  'Status :status[DONE]{color=green} ok\n',
  '![Alt text](/api/v1/media/3/view)\n',
  '[link](https://example.org "Title")\n',
  '<figure><img src="/a.png" alt="A"><figcaption>Cap</figcaption></figure>\n',
  'line one\\\nline two\n',
  'at 10:30 see \\:note and ::x\n',
  'Intro text\n\n| A | B |\n| --- | --- |\n| 1 | 2 |\n\nAfter\n',
  '- [ ] task\n\n  | A |\n  | --- |\n  | 1 |\n',
  // a node written within the line after another block (prosemirror-markdown 1.14.1)
  'Intro\n\n::include{excerpt=true page=120}\n\nReview on :date[]{value=2026-12-15}\n',
  'Intro\n\nsee ![a](/x.png) here\n',
  'Intro\n\nline\\\nnext\n',
  '> quote\n\nafter :status[OK]{color=green}\n',
  '- one\n- two ![b](/y.png)\n',
  // own anchors of headings and sizes of images (internal/markdown/attributes.go)
  '## Introduction {#intro}\n\nText\n',
  '![A](/a.png){width=200} and ![B](/b.png){width=200 height=100} and ![C](/c.png){height=80}\n',
  '### Formula \\{#x}\n',
  '![A](/a.png)\\{width=200}\n',
];

for (const src of same) {
  test(`round trip: ${JSON.stringify(src.slice(0, 40))}`, () => {
    assert.equal(serialize(parse(src)), src);
  });
}

test('text that looks like a macro is escaped', () => {
  const doc = parse('plain');
  const tr = doc.type.schema.text(':status[x]{a=b} and ::toc');
  const p = doc.type.schema.node('paragraph', null, [tr]);
  const d = doc.type.schema.node('doc', null, [p]);
  const md = serialize(d);
  assert.equal(md, '\\:status\\[x\\]{a=b} and ::toc\n');
  assert.equal(parse(md).firstChild?.firstChild?.type.name, 'text');
});

test('anchors and sizes become attributes; text that reads like one stays text', () => {
  const doc = parse('## Intro {#start}\n\n![A](/a.png){width=200 height=100}\n\n## Formula \\{#x}\n\n![B](/b.png){width=99999}\n');
  const [h, p, h2, p2] = [doc.child(0), doc.child(1), doc.child(2), doc.child(3)];
  assert.equal(h.attrs.anchor, 'start');
  assert.equal(h.textContent, 'Intro');
  assert.deepEqual([p.firstChild?.attrs.width, p.firstChild?.attrs.height], [200, 100]);
  assert.equal(h2.attrs.anchor, null);
  assert.equal(h2.textContent, 'Formula {#x}');
  assert.equal(p2.firstChild?.attrs.width, null);
  assert.equal(p2.textContent, '{width=99999}');
  // typed text after an image and at the end of a heading stays text
  const s = doc.type.schema;
  const typed = s.node('doc', null, [
    s.node('heading', { level: 2 }, [s.text('Set {#x}')]),
    s.node('paragraph', null, [s.node('image', { src: '/a.png', alt: 'A' }), s.text('{width=5} wide')]),
  ]);
  const md = serialize(typed);
  assert.equal(md, '## Set \\{#x}\n\n![A](/a.png)\\{width=5} wide\n');
  const back = parse(md);
  assert.equal(back.child(0).attrs.anchor, null);
  assert.equal(back.child(1).firstChild?.attrs.width, null);
});
