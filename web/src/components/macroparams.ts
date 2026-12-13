// Controls for macro parameters that name a page, a category or a page
// template (custom:page, custom:category, custom:template): people choose by
// title instead of typing numbers. The value stays the number.
import { api } from '../core/api';
import { h } from '../core/dom';
import { t } from '../core/i18n';
import type { MacroParamControl } from '../editor/macros';
import { button, errorText, field, select } from './ui';
import { mediaURL, pickMedium } from './media';
import { categorySelect, elementSelect } from './pickers';
import { groupPicker, userPicker } from './subjects';
import { currentCategory } from './widgets';
import type { Template } from './publishing';

const num = (v: string): number => (/^[1-9][0-9]{0,17}$/.test(v.trim()) ? Number(v.trim()) : 0);

/** A box filled once the picker is loaded; until then the old value counts. */
function later(value: string, label: string, make: () => Promise<{ el: HTMLElement; get: () => string }>): { el: HTMLElement; get: () => string } {
  const box = h('div', { class: 'ew-macro-param', role: 'group', 'aria-label': label }, h('p', { class: 'ew-help' }, t('common.loading')));
  let get = () => value;
  make().then((c) => { box.replaceChildren(c.el); get = c.get; })
    .catch((e: unknown) => { box.replaceChildren(h('p', { role: 'alert' }, errorText(e))); });
  return { el: box, get: () => get() };
}

export const pageControl: MacroParamControl = (value, ctx) => later(value, ctx.label, async () => {
  const s = await elementSelect({ selected: num(value) });
  return { el: h('fieldset', { class: 'ew-fieldset' }, h('legend', null, ctx.label), s.el), get: () => (s.value() ? String(s.value()) : '') };
});

export const categoryControl: MacroParamControl = (value, ctx) => later(value, ctx.label, async () => {
  const s = await categorySelect({ selected: num(value), noneLabel: t('macro.this_category') });
  return { el: s.field(ctx.label, { required: ctx.required }), get: () => (s.value() ? String(s.value()) : '') };
});

export const templateControl: MacroParamControl = (value, ctx) => later(value, ctx.label, async () => {
  const list = await api.get<Template[]>(`templates${ctx.categoryId ? `?category=${ctx.categoryId}` : ''}`);
  const opts = [{ value: '', label: t('template.none') }, ...list.map((x) => ({ value: String(x.id), label: x.name }))];
  if (num(value) && !list.some((x) => String(x.id) === value.trim())) opts.push({ value: value.trim(), label: `#${value.trim()}` });
  const sel = select(opts, value.trim());
  return { el: field(ctx.label, sel, { required: ctx.required, help: t('macro.template_help') }), get: () => sel.value };
});

/** A picture of the wiki (image blocks): a path of a file or a medium of the
 * library, chosen in the media library or typed; the server checks it. */
export const imageControl: MacroParamControl = (value, ctx) => {
  const i = h('input', { class: 'ew-input', value, placeholder: '/api/v1/media/…/view' }) as HTMLInputElement;
  const pick = button(t('bo.pick_image'), async () => {
    const m = await pickMedium({ type: 'image' });
    if (m) i.value = mediaURL(m);
  }, { variant: 'subtle' });
  return { el: h('div', null, field(ctx.label, i, { required: ctx.required, help: t('bo.file_help') }), pick), get: () => i.value.trim() };
};

/** A person of the wiki (people blocks): found by name; the value is the number. */
export const userControl: MacroParamControl = (value, ctx) => {
  const id = num(value);
  const p = userPicker({ label: ctx.label, initial: id ? [{ id, name: `#${id}` }] : [], required: ctx.required });
  return { el: p.el, get: () => { const v = p.value(); return v.length ? String(v[v.length - 1]) : ''; } };
};

/** A group (people blocks): the groups the person may list. */
export const groupControl: MacroParamControl = (value, ctx) => later(value, ctx.label, async () => {
  // the groups that apply where the page lies
  const g = await groupPicker({ label: ctx.label, initial: num(value) ? [num(value)] : [], category: currentCategory() });
  return { el: g.el, get: () => (g.value()[0] ? String(g.value()[0]) : '') };
});
