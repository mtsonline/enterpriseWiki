// The settings of a template of data in the browser: their values become
// the tokens of the design (the server checked them; a value of another
// form is still left out, so nothing else can reach the CSS).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { normalized, withSettings } from '../../../plugins/core_template/web/settings';
import { cssSafe } from '../../../plugins/core_template/web/room';
import type { Design } from '../../../plugins/core_template/web/engine';
import wiki from '../../../plugins/core_template/examples/wiki.json';

const design = wiki as unknown as Design;

test('the values of the settings become the tokens of the design', () => {
  const d = withSettings(design, { primary: '#1a3a6b', font: 'serif', scale: 110, radius: 2, content_width: 70 });
  assert.equal(d.tokens.primary, '#1a3a6b');
  assert.equal(d.tokens.font, 'serif');
  assert.deepEqual([d.tokens.scale, d.tokens.radius, d.tokens.content_width], [110, 2, 70]);
  assert.notEqual(design.tokens.primary, '#1a3a6b', 'the design itself stays as it is');
  assert.deepEqual(withSettings(design, undefined), design);
  assert.deepEqual(withSettings(design, {}).tokens, design.tokens);
});

test('values of another form are left out', () => {
  const d = withSettings(design, { primary: 'red;}body{display:none', scale: 'big', radius: Infinity, text: '#12345' });
  assert.deepEqual(d.tokens, design.tokens);
  assert.equal(withSettings(design, { font: 'x;}' }).tokens.font, design.tokens.font);
  assert.ok(cssSafe(withSettings(design, { primary: '#1a3a6b', font: 'serif' })));
});

test('the dark colours go into the dark palette only', () => {
  const dark = { ...design, tokens: { ...design.tokens, dark: { ...design.tokens } } } as Design;
  const d = withSettings(dark, { dark_primary: '#abcdef' });
  assert.equal(d.tokens.dark?.primary, '#abcdef');
  assert.equal(d.tokens.primary, design.tokens.primary);
  const light = structuredClone(design);
  delete light.tokens.dark;
  assert.equal(withSettings(light, { dark_primary: '#abcdef' }).tokens.dark, undefined, 'no dark colours without a dark palette');
});

test('the colour and the size of headings: from the settings, only of a checked form (the CSS: browser test)', () => {
  const d = withSettings(design, { heading: '#0f172a', headings: 'large' });
  assert.equal(d.tokens.heading, '#0f172a');
  assert.equal(d.tokens.headings, 'large');
  assert.equal(withSettings(design, { headings: 'huge' }).tokens.headings, design.tokens.headings, 'an unknown size is left out');
});

test('a design saved before headings had a colour and a size keeps its look', () => {
  const old = structuredClone(design) as unknown as { tokens: Record<string, unknown> & { dark?: Record<string, unknown> } };
  delete old.tokens.heading;
  delete old.tokens.headings;
  if (old.tokens.dark) delete old.tokens.dark.heading;
  const d = normalized(old as unknown as Design);
  assert.equal(d.tokens.heading, design.tokens.text);
  assert.equal(d.tokens.dark?.heading, design.tokens.dark?.text);
  assert.equal(d.tokens.headings, 'normal');
  assert.equal((old.tokens as Record<string, unknown>).heading, undefined, 'the design given is not changed');
  assert.ok(cssSafe(d), 'its CSS can be written');
});

test('the style of headings: from the settings, only one of the styles offered', () => {
  assert.equal(withSettings(design, { heading_style: 'bar' }).tokens.heading_style, 'bar');
  assert.equal(withSettings(design, { heading_style: 'x;}' }).tokens.heading_style, design.tokens.heading_style, 'an unknown style is left out');
  const old = structuredClone(design) as unknown as { tokens: Record<string, unknown> };
  delete old.tokens.heading_style;
  assert.equal(normalized(old as unknown as Design).tokens.heading_style, 'plain', 'a design saved before keeps plain headings');
  assert.equal(cssSafe({ ...design, tokens: { ...design.tokens, heading_style: 'shadow' } }), false, 'an unknown style never reaches the CSS');
});
