// Administration → Appearance → Test tables: a TEMPORARY page (wish of the
// project owner, 30.11.2026) to find the markup of data tables that screen
// readers navigate correctly in every browser (NVDA reported "edge of table"
// in Firefox for the tables of the administration). The same small table in
// several variants, each numbered; the one that works becomes the form of all
// tables. Remove this page when the tests are done.
import { h, mount, uid } from '../core/dom';
import { t } from '../core/i18n';
import { pageHeader } from '../components/ui';

const HEAD = ['testtables.col_language', 'testtables.col_progress', 'testtables.col_actions'];
const ROWS: [string, string][] = [['English', '100 %'], ['Deutsch', '99 %'], ['Français', '42 %']];

/** One variant: its number, what is different and the table itself. */
function variant(n: number, about: string, table: HTMLElement): HTMLElement {
  const id = uid('tt');
  return h('section', { class: 'ew-section', 'aria-labelledby': id },
    h('h2', { id }, t('testtables.variant', { n })), h('p', { class: 'ew-help' }, about), table);
}

function head(): HTMLElement {
  return h('thead', null, h('tr', null, ...HEAD.map((k) => h('th', { scope: 'col' }, t(k)))));
}

function body(rowHeader: boolean): HTMLElement {
  return h('tbody', null, ...ROWS.map(([lang, pct]) => h('tr', null,
    rowHeader ? h('th', { scope: 'row' }, lang) : h('td', null, lang),
    h('td', null, pct),
    h('td', null, h('a', { href: '#' }, t('testtables.translate'), h('span', { class: 'sr-only' }, ` ${lang}`))))));
}

/** The page with all variants. */
export function testTablesAdmin(panel: HTMLElement): void {
  const caption = t('testtables.caption');
  mount(panel, pageHeader(t('admin.testtables')), h('p', null, t('testtables.help')),
    // 1: as the tables of the administration today
    variant(1, t('testtables.v1'), h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, caption), head(), body(true))),
    // 2: a visible caption
    variant(2, t('testtables.v2'), h('table', { class: 'ew-table' }, h('caption', null, caption), head(), body(true))),
    // 3: no caption, named by aria-label
    variant(3, t('testtables.v3'), h('table', { class: 'ew-table', 'aria-label': caption }, head(), body(true))),
    // 4: no caption and no name at all
    variant(4, t('testtables.v4'), h('table', { class: 'ew-table' }, head(), body(true))),
    // 5: the hidden caption, but no row headers
    variant(5, t('testtables.v5'), h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, caption), head(), body(false))),
    // 6: in a scrolling region (as the wide tables)
    variant(6, t('testtables.v6'), h('div', { class: 'ew-table-wrap', role: 'region', 'aria-label': caption, tabindex: '0' },
      h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, caption), head(), body(true)))),
    // 7: plain HTML without any class of the wiki (the counter-check)
    variant(7, t('testtables.v7'), h('table', null, h('caption', null, caption), head(), body(true))),
    // 8: input fields in the cells (as the translation editor)
    variant(8, t('testtables.v8'), h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, caption), head(),
      h('tbody', null, ...ROWS.map(([lang, pct]) => h('tr', null, h('th', { scope: 'row' }, lang),
        h('td', null, h('input', { type: 'text', value: pct, 'aria-label': `${t('testtables.col_progress')}: ${lang}` })),
        h('td', null, h('a', { href: '#' }, t('testtables.translate'), h('span', { class: 'sr-only' }, ` ${lang}`)))))))));
}
