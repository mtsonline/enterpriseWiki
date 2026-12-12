// Cell colors of tables: the text on a free background is readable for
// every color (the same rule as the server, core_html/cellcolors.go), and
// the swatches of "More colors" are the hues of the palette.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { CELL_COLORS, CELL_SWATCHES, textOn } from '../../src/editor/schema';

const lum = (hex: string) => {
  const ch = (i: number) => { const c = parseInt(hex.slice(i, i + 2), 16) / 255; return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4; };
  return 0.2126 * ch(1) + 0.7152 * ch(3) + 0.0722 * ch(5);
};
const ratio = (a: number, b: number) => (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);

test('the text on a free cell color has at least 4.5:1 for every background', () => {
  const hx = (n: number) => n.toString(16).padStart(2, '0');
  for (let r = 0; r < 256; r += 17) for (let g = 0; g < 256; g += 17) for (let b = 0; b < 256; b += 17) {
    const bg = `#${hx(r)}${hx(g)}${hx(b)}`;
    const c = ratio(lum(bg), textOn(bg) === '#000000' ? 0 : 1);
    assert.ok(c >= 4.5, `${bg} with ${textOn(bg)}: ${c.toFixed(2)}`);
  }
});

test('the swatches: every hue of the palette in five shades', () => {
  assert.deepEqual(CELL_SWATCHES.map(([h]) => h), [...CELL_COLORS]);
  for (const [, shades] of CELL_SWATCHES) {
    assert.equal(shades.length, 5);
    for (const s of shades) assert.match(s, /^#[0-9a-f]{6}$/);
  }
});
