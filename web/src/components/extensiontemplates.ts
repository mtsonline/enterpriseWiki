// Templates of extensions (SDK plugins) for a category: the person chooses
// one, answers its questions (a form like the dialog of a block) and the
// wiki creates what the template makes – new categories and pages below
// the category, all at once or nothing. Content policies are answered as
// for a save (withPolicies).
import { api } from '../core/api';
import { h } from '../core/dom';
import { t, uiLang } from '../core/i18n';
import { navigate } from '../core/router';
import type { MacroParam } from '../core/types';
import { label, paramControl } from '../editor/macros';
import { withPolicies } from './policies';
import { toast } from '../core/announce';
import { button, field, formDialog, select } from './ui';

interface ExtTemplate { id: string; plugin: string; plugin_names: Record<string, string>; labels: Record<string, string>; descriptions: Record<string, string> }

const text = (m: Record<string, string> | undefined): string => (m ? m[uiLang()] || m.en || '' : '');

/** The button "From a template of an extension" for a category, or null
 * when there is none (or the person may not create there). */
export async function extensionTemplatesButton(categoryId: number, after: () => void): Promise<HTMLElement | null> {
  let list: ExtTemplate[] = [];
  try {
    list = (await api.get<{ templates: ExtTemplate[] }>(`categories/${categoryId}/extension-templates`)).templates ?? [];
  } catch {
    return null; // no right to create here: no button
  }
  if (!list.length) return null;
  return button(t('extemplates.new'), () => void openTemplateDialog(categoryId, list, after), { variant: 'secondary' });
}

/** The dialog: the template, its description, its questions. */
async function openTemplateDialog(categoryId: number, list: ExtTemplate[], after: () => void): Promise<void> {
  const choice = select(list.map((x) => ({ value: x.id, label: `${text(x.labels) || x.id} (${text(x.plugin_names) || x.plugin})` })), list[0].id);
  const about = h('p', { class: 'ew-help', 'aria-live': 'polite' });
  const questions = h('div', { 'aria-live': 'polite' });
  let getters: { name: string; get: () => string; required?: boolean; label: string }[] = [];
  const load = async () => {
    const tpl = list.find((x) => x.id === choice.value);
    about.textContent = text(tpl?.descriptions);
    questions.replaceChildren(h('p', { class: 'ew-help' }, t('common.loading')));
    getters = [];
    try {
      const r = await api.get<{ params: MacroParam[] }>(`categories/${categoryId}/extension-templates/${encodeURIComponent(choice.value)}/questions`);
      const all = () => Object.fromEntries(getters.map((g) => [g.name, g.get()]));
      const fields = (r.params ?? []).map((p) => {
        const ctl = paramControl(p, p.default ?? '', { params: all, categoryId });
        getters.push({ name: p.name, get: ctl.get, required: p.required, label: label(p.labels) || p.name });
        return ctl.el;
      });
      questions.replaceChildren(...fields);
    } catch (e) {
      questions.replaceChildren(h('p', { class: 'ew-notice ew-notice--warning', role: 'alert' }, e instanceof Error ? e.message : String(e)));
    }
  };
  choice.addEventListener('change', () => void load());
  await load();
  formDialog(t('extemplates.title'), [field(t('extemplates.template'), choice), about, questions], t('common.create'), async () => {
    const answers: Record<string, string> = {};
    for (const g of getters) {
      const v = g.get().trim();
      if (g.required && !v) throw new Error(t('editor.macro_required', { field: g.label }));
      if (v) answers[g.name] = v;
    }
    const res = await withPolicies((decision) => api.post<{ categories: number[]; elements: number[] }>(
      `categories/${categoryId}/extension-templates/${encodeURIComponent(choice.value)}`, { answers, ...decision }));
    if (!res) throw new Error(t('extemplates.not_created'));
    toast(t('extemplates.created', { categories: res.categories.length, pages: res.elements.length }));
    after();
    navigate(res.categories.length ? `/c/${res.categories[0]}` : `/c/${categoryId}`);
  }, { wide: true });
}
