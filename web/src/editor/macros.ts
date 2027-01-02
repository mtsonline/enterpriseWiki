// Macro dialog of the editor: choose a macro of an active plugin and fill in
// its parameters (GET /api/v1/macros).
import { api } from '../core/api';
import { h } from '../core/dom';
import { t, uiLang } from '../core/i18n';
import type { MacroInfo, MacroParam, MacroParts } from '../core/types';
import { button, checkbox, errorText, field, formDialog, openDialog, select, textArea, textInput } from '../components/ui';
import { showPluginView } from '../core/pluginviews';
import { currentCategory, currentSpace } from '../components/widgets';
import { FIELD_TOOLS, markdownArea } from '../components/markdownarea';

let cache: Promise<MacroInfo[]> | null = null;

/** How long a choice in the macro list must stay before its description is read (ms). */
export const MACRO_DESC_DELAY = 1200;

/** Lists the macros of active plugins (cached per page load). */
export function loadMacros(): Promise<MacroInfo[]> {
  cache ??= api.get<MacroInfo[]>('macros').catch((e: unknown) => { cache = null; throw e; });
  return cache;
}

/** The macros the space of the current page allows (all if it does not limit them). */
export function allowedMacros(ms: MacroInfo[]): MacroInfo[] {
  const allowed = currentSpace?.allowed_macros ?? [];
  return allowed.length ? ms.filter((m) => allowed.includes(m.name)) : ms;
}

/** The label of a localized map in the UI language. */
export const label = (m: Record<string, string> | undefined): string => (m ? m[uiLang()] || m.en || Object.values(m)[0] || '' : '');

export interface MacroChoice { name: string; params: Record<string, string>; hasBody: boolean; inline: boolean; parts?: MacroParts }

/** The parameter with the options of every block (content.OptionsParam): the wiki's, not the plugin's. */
const OPTIONS = 'options';

/**
 * The dialog of an SDK plugin for the settings of its block (place
 * macro.editor). It gets the settings as they stand in the page and ends
 * with the reserved action ewiki.settings; the wiki checks the values
 * against the block's schema and returns them as the page keeps them.
 * Resolves with the new parameters, null when the person cancels, and
 * undefined when the dialog is not available or the person asks for the
 * dialog built from the parameters.
 */
async function pluginMacroDialog(m: MacroInfo, current: Record<string, string>): Promise<Record<string, string> | null | undefined> {
  const [plugin, view] = (m.editor ?? '').split('/');
  const settings = Object.fromEntries(Object.entries(current).filter(([k]) => k !== OPTIONS));
  const box = h('div', { class: 'ew-plugin-view' });
  const alert = h('p', { class: 'ew-form-alert', role: 'alert', hidden: true });
  return new Promise((resolve) => {
    let result: Record<string, string> | null | undefined = null;
    const standard = button(t('editor.macro_standard_dialog'), () => { result = undefined; dlg.close(); }, { variant: 'secondary' });
    const dlg = openDialog(label(m.labels) || m.name, h('div', null, alert, box), [standard], { wide: true, onClose: () => resolve(result) });
    void showPluginView(box, plugin, view, JSON.stringify({ macro: m.name, settings }), async (values) => {
      try {
        const r = await api.post<{ params: Record<string, string> }>(`plugins/macros/${encodeURIComponent(plugin)}/${encodeURIComponent(m.name)}/settings`, { values });
        // the options of the block stay as they were
        result = current[OPTIONS] ? { ...r.params, [OPTIONS]: current[OPTIONS] } : r.params;
        dlg.close();
      } catch (e) {
        alert.hidden = false;
        alert.textContent = errorText(e);
      }
    }).then((shown) => {
      // not available (plugin stopped, settings that do not fit): the
      // dialog built from the parameters, nothing is lost
      if (!shown) { result = undefined; dlg.close(); }
    });
  });
}

/** Context of a custom parameter control: the other parameters of the dialog. */
export interface MacroParamContext {
  label: string;
  required: boolean;
  /** current values of all parameters (also of other controls) */
  params: () => Record<string, string>;
  /** the category of the page being edited (0: unknown) */
  categoryId: number;
}

export type MacroParamControl = (value: string, ctx: MacroParamContext) => { el: HTMLElement; get: () => string };

const customControls = new Map<string, MacroParamControl>();

/** Registers a control for macro parameters of type custom:<name>. */
export function registerMacroParamControl(name: string, f: MacroParamControl): void {
  customControls.set(name, f);
}

/** A registered control (e.g. for editors of element types with the same settings). */
export function getMacroParamControl(name: string): MacroParamControl | undefined {
  return customControls.get(name);
}

/** A control for one parameter (also the fields of element types of SDK plugins). */
export function paramControl(p: MacroParam, value: string, ctx: Omit<MacroParamContext, 'label' | 'required'>): { el: HTMLElement; get: () => string } {
  const name = label(p.labels) || p.name;
  if (p.type.startsWith('custom:')) {
    const f = customControls.get(p.type.slice(7));
    if (f) return f(value, { ...ctx, label: name, required: !!p.required });
  }
  switch (p.type) {
    case 'select': {
      const s = select((p.options ?? []).map((o) => ({ value: o, label: label(p.option_labels?.[o]) || o })), value || p.default);
      return { el: field(name, s, { required: p.required }), get: () => s.value };
    }
    case 'bool': {
      const c = checkbox(name, value === 'true');
      return { el: c.el, get: () => String(c.input.checked) };
    }
    case 'textarea': {
      const ta = textArea({ value, rows: 4 });
      ta.classList.add('ewe-mono');
      return { el: field(name, ta, { required: p.required }), get: () => ta.value };
    }
    case 'instance': {
      // a page of a type the person may use (the server checks it again
      // when the page is saved); a chosen page stays even if the list no
      // longer offers it, so nothing is lost
      const s = select([{ value: '', label: t('editor.instance_loading') }], value);
      s.required = !!p.required;
      s.setAttribute('aria-busy', 'true');
      const q = new URLSearchParams({ type: p.instance?.type ?? '', permission: p.instance?.permission ?? '', lang: uiLang(), limit: '200' });
      void api.get<{ items: { id: number; title: string; category_path: string[] }[] }>(`instances?${q}`).then((res) => {
        const opts = [{ value: '', label: res.items.length ? t('editor.instance_choose') : t('editor.instance_none') },
          ...res.items.map((e) => ({ value: String(e.id), label: [...e.category_path, e.title].join(' › ') }))];
        if (value && !res.items.some((e) => String(e.id) === value)) opts.push({ value, label: t('editor.instance_kept', { n: value }) });
        s.replaceChildren(...opts.map((o) => h('option', { value: o.value }, o.label)));
        s.value = value;
      }).catch(() => {
        s.replaceChildren(h('option', { value }, value ? t('editor.instance_kept', { n: value }) : t('editor.instance_none')));
      }).finally(() => s.removeAttribute('aria-busy'));
      return { el: field(name, s, { required: p.required }), get: () => s.value };
    }
    case 'markdown': {
      // written with the editor of the wiki (it keeps the Markdown in the textarea)
      const ta = markdownArea({ value, rows: 4, tools: FIELD_TOOLS });
      return { el: field(name, ta, { required: p.required }), get: () => ta.value };
    }
    default: {
      // a password (format "password", e.g. the access to the source of an
      // importer) is not shown on the screen and not offered for saving
      const i = textInput({ value, type: p.type === 'number' || p.type === 'date' || p.type === 'time' || p.type === 'password' ? p.type : 'text', required: p.required,
        placeholder: p.type === 'url' ? 'https://' : undefined, autocomplete: p.type === 'password' ? 'new-password' : undefined });
      return { el: field(name, i, { required: p.required }), get: () => i.value };
    }
  }
}

/**
 * Opens the macro dialog. existing pre-fills it for editing; only (pre-)
 * selects a macro for new insertions (toolbar buttons of macro plugins);
 * preset pre-fills parameters of a new macro (e.g. the selected text).
 * Resolves with the choice, or null if the dialog was cancelled.
 */
export async function macroDialog(existing: { name: string; params: Record<string, string> } | null, only?: string, preset: Record<string, string> = {}): Promise<MacroChoice | null> {
  const macros = allowedMacros(await loadMacros()).sort((a, b) => label(a.labels).localeCompare(label(b.labels)));
  if (!macros.length) throw new Error(t('editor.macro_none'));
  const initial = existing?.name ?? only ?? macros[0].name;
  if (!macros.some((m) => m.name === initial)) throw new Error(t('editor.macro_unknown', { name: initial }));
  // a block with a dialog of its plugin's own: that dialog first; the one
  // built from the parameters below when it is not available or wanted
  const own = macros.find((m) => m.name === initial && m.editor);
  if (own && (existing || only)) {
    const params = await pluginMacroDialog(own, existing?.params ?? {});
    if (params !== undefined) return params && { name: own.name, params, hasBody: own.has_body, inline: !!own.inline, parts: own.parts };
  }
  const pickSel = select(macros.map((m) => ({ value: m.name, label: label(m.labels) || m.name })), initial);
  // a block chosen in the menu (or by its own button) stays chosen
  if (existing || only) pickSel.disabled = true;
  // the description is shown, but not announced on every arrow key: a
  // screen reader hears the name of the macro, and the description only
  // when the choice stays a moment (live region inside the dialog, so it is
  // heard while the modal dialog hides the rest of the page)
  const desc = h('p', { class: 'ew-help', id: `ewe-macro-desc-${Date.now()}` });
  const spoken = h('p', { class: 'sr-only ewe-macro-spoken', 'aria-live': 'polite', 'aria-atomic': 'true' });
  let speakTimer = 0;
  const paramBox = h('div', { class: 'ewe-macro-params' });
  let getters: { name: string; get: () => string; required?: boolean; label: string }[] = [];
  const show = () => {
    const m = macros.find((x) => x.name === pickSel.value);
    if (!m) return;
    desc.textContent = label(m.description);
    // macros with parts: how to add and fill them in the editor
    if (m.parts && !existing) desc.textContent += ' ' + t(m.parts.titled ? 'editor.parts_help_titled' : 'editor.parts_help', { part: label(m.parts.labels) });
    getters = [];
    const all = () => Object.fromEntries(getters.map((g) => [g.name, g.get()]));
    paramBox.replaceChildren(...(m.params ?? []).map((p) => {
      const c = paramControl(p, existing?.name === m.name ? (existing.params[p.name] ?? '') : (preset[p.name] ?? p.default ?? ''), { params: all, categoryId: currentCategory() });
      getters.push({ name: p.name, get: c.get, required: p.required, label: label(p.labels) || p.name });
      return c.el;
    }));
    if (!(m.params ?? []).length) paramBox.append(h('p', { class: 'ew-muted' }, t('editor.macro_no_params')));
  };
  // on focus the description follows the name (after the value)
  const pickField = field(t('editor.macro'), pickSel);
  pickSel.setAttribute('aria-describedby', `${pickSel.getAttribute('aria-describedby') ?? ''} ${desc.id}`.trim());
  pickSel.addEventListener('change', () => {
    show();
    spoken.textContent = '';
    window.clearTimeout(speakTimer);
    speakTimer = window.setTimeout(() => { spoken.textContent = desc.textContent ?? ''; }, MACRO_DESC_DELAY);
  });
  show();
  return new Promise((resolve) => {
    let result: MacroChoice | null = null;
    formDialog(existing ? t('editor.macro_edit') : t('editor.macro_insert'),
      [pickField, desc, spoken, paramBox], existing ? t('common.apply') : t('editor.macro_insert'), async () => {
        const m = macros.find((x) => x.name === pickSel.value)!;
        const params: Record<string, string> = {};
        for (const g of getters) {
          const v = g.get().trim();
          if (g.required && !v) throw new Error(t('editor.macro_required', { field: g.label }));
          if (v) params[g.name] = v;
        }
        result = { name: m.name, params, hasBody: m.has_body, inline: !!m.inline, parts: m.parts };
      }, { wide: true, onClose: () => { window.clearTimeout(speakTimer); resolve(result); } });
  });
}
