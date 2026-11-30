// The fields of the display of the pages of a category: view, order,
// pages per page, subcategories, excerpts, the date of the timeline and the
// further columns of the table. Used by the settings of a category and by
// the elements that show a category (content.category).
import { h } from '../core/dom';
import { t } from '../core/i18n';
import type { CategoryDisplay } from '../core/types';
import { checkbox, field, select, textInput } from './ui';
import { listOverviewColumns } from '../coreplugin';

/** The displays of the overview (the same list as content.DisplayViews). */
export const DISPLAY_VIEWS = ['list', 'cards', 'tiles', 'tree', 'handbook', 'table', 'accordion', 'tabs', 'az', 'timeline', 'all'] as const;

/** The fields of a display (categoryId: whose further columns are offered). */
export function displayEditor(categoryId: number, base: CategoryDisplay): { el: HTMLElement; get: () => CategoryDisplay } {
  const viewName = (v: string) => t(`display.view.${v}`);
  const view = select(DISPLAY_VIEWS.map((v) => ({ value: v, label: viewName(v) })), base.view);
  // the timeline: by the date of the change or of the creation
  const date = select(['updated', 'created'].map((v) => ({ value: v, label: t(`display.date.${v}`) })), base.date ?? 'updated');
  const dateField = field(t('display.date'), date);
  // the table: further columns offered by plugins (e.g. properties)
  const chosen = new Set(base.columns ?? []);
  const colBoxes: { key: string; input: HTMLInputElement }[] = [];
  const colList = h('div', { class: 'ew-checkbox-list' });
  const colField = h('fieldset', { class: 'ew-fieldset ew-subfield' }, h('legend', null, t('display.columns')),
    h('p', { class: 'ew-help' }, t('display.columns_help')), colList);
  void (async () => {
    const opts: { key: string; label: string }[] = [];
    for (const p of listOverviewColumns()) {
      try { for (const o of await p.options(categoryId)) if (!opts.some((x) => x.key === o.key)) opts.push(o); } catch { /* none */ }
    }
    // chosen keys that are not offered any more stay chosen (and visible)
    for (const k of chosen) if (!opts.some((x) => x.key === k)) opts.push({ key: k, label: k });
    if (!opts.length) { colList.append(h('p', { class: 'ew-muted' }, t('display.columns_none'))); return; }
    for (const o of opts) {
      const cb = checkbox(o.label, chosen.has(o.key));
      colBoxes.push({ key: o.key, input: cb.input });
      colList.append(cb.el);
    }
  })();
  const sort = select(['manual', 'title', 'updated', 'created'].map((v) => ({ value: v, label: t(`display.sort.${v}`) })), base.sort);
  const size = textInput({ type: 'number', value: String(base.page_size || ''), placeholder: t('display.page_size_default') });
  size.min = '0';
  size.max = '1000';
  const subs = checkbox(t('display.subcategories'), base.subcategories, { help: t('display.subcategories_help') });
  const excerpt = checkbox(t('display.excerpt'), base.excerpt);
  // the handbook: the page of the category as its title page (off by default)
  const cover = checkbox(t('display.cover'), base.cover ?? false, { help: t('display.cover_help') });
  const el = h('div', { class: 'ew-subfield' },
    field(t('display.view'), view, { help: t('display.view_help') }), field(t('display.sort'), sort),
    field(t('display.page_size'), size, { help: t('display.page_size_help') }), subs.el, excerpt.el, cover.el, dateField, colField);
  const sync = () => {
    dateField.hidden = view.value !== 'timeline';
    colField.hidden = view.value !== 'table';
    cover.el.hidden = view.value !== 'handbook';
    // the index goes by title and the timeline by its date: no order to choose
    sort.disabled = view.value === 'az' || view.value === 'timeline';
  };
  view.addEventListener('change', sync);
  sync();
  return {
    el,
    get: () => ({
      view: view.value as CategoryDisplay['view'], sort: sort.value as CategoryDisplay['sort'], page_size: Number(size.value) || 0,
      subcategories: subs.input.checked, excerpt: excerpt.input.checked, date: date.value as 'updated' | 'created',
      // until the offered columns are loaded, the chosen ones stay
      ...(view.value === 'handbook' && cover.input.checked ? { cover: true } : {}),
      columns: colBoxes.length ? colBoxes.filter((c) => c.input.checked).map((c) => c.key) : [...chosen],
    }),
  };
}
