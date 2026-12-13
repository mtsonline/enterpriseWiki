// Panels of the settings of every category: "Appearance and content"
// (settings inherited by the subcategories, offered as template), "Export
// and import", "Insights"; and the dialog that imports a package.
import { api } from '../core/api';
import { toast } from '../core/announce';
import { h, uid } from '../core/dom';
import { pick, t } from '../core/i18n';
import { navigate } from '../core/router';
import { state } from '../core/state';
import type { Category, CategoryDisplay, SpaceInfo } from '../core/types';
import { button, checkbox, errorText, field, formDialog, openDialog, select, textInput } from '../components/ui';
import { can, canPart, invalidateTree, langName, lockControls } from '../components/widgets';
import { typeLabel } from '../coreplugin';
import { displayEditor } from '../components/categoryDisplay';
import { previewImageInput } from '../components/previewimage';
import { label as macroLabel, loadMacros } from '../editor/macros';
import type { MacroInfo } from '../core/types';
import type { SettingsSection } from './categoryRules';

const L = () => state.lang;
const D = () => state.site.default_language;

/** Import a package (JSON Lines from "Export") as new space (parent 0) or below a category. */
export function importDialog(parent: number): void {
  const file = h('input', { type: 'file', accept: '.jsonl,.ndjson,application/x-ndjson', required: true }) as HTMLInputElement;
  formDialog(t('space.import'), [h('p', null, t(parent ? 'space.import_below_help' : 'space.import_help')), field(t('space.import_file'), file, { required: true })], t('space.import_start'), async () => {
    const f = file.files?.[0];
    if (!f) throw new Error(t('space.import_file_missing'));
    const res = await api.post<{ category_id: number; categories: number; elements: number; templates: number; skipped: string[] }>(
      `categories/import${parent ? `?parent=${parent}` : ''}`, new Blob([f], { type: 'application/x-ndjson' }));
    invalidateTree();
    toast(t('space.imported', { categories: res.categories, elements: res.elements }));
    if (res.skipped.length) {
      openDialog(t('space.import_skipped', { n: res.skipped.length }), h('ul', { class: 'ew-plain-list' }, ...res.skipped.map((x) => h('li', null, x))));
    }
    navigate(`/c/${res.category_id}`);
  });
}

/** The tab "Export and import" of every category: the category with
 * everything below it as a package, and a package imported below it. */
export function transferPanel(panel: HTMLElement, c: Category): void {
  // the category Website is the top level: a package becomes a new top-level category
  const actions = c.site
    ? [button(t('space.import'), () => importDialog(0), { variant: 'secondary' })]
    : [canPart('core.export.category') ? h('a', { class: 'ew-btn ew-btn--secondary', href: `/api/v1/categories/${c.id}/export`, download: '' }, t('space.export')) : null,
      canPart('core.categories.content') ? button(t('space.import_below'), () => importDialog(c.id), { variant: 'secondary' }) : null];
  panel.append(h('section', { class: 'ew-section', 'aria-labelledby': 'ew-io-h' }, h('h2', { id: 'ew-io-h' }, t('space.io')),
    h('p', null, t(c.site ? 'space.import_help' : 'space.io_help')), h('div', { class: 'ew-actions' }, ...actions)));
}

interface Settings { own: SpaceInfo & { display?: CategoryDisplay; is_template?: boolean }; effective: SpaceInfo & { display?: CategoryDisplay }; from: Record<string, number>; tree_root: number }

/** The "Appearance and content" tab of every category: settings inherited
 * by the subcategories (the nearest one applies; allowed types and macros
 * can only be narrowed below). */
export async function appearanceSettings(panel: HTMLElement, c: Category, ancestors: Category[]): Promise<SettingsSection | null> {
  let st: Settings;
  try {
    st = await api.get<Settings>(`categories/${c.id}/settings`);
  } catch (e) {
    panel.append(h('p', { role: 'alert' }, errorText(e)));
    return null;
  }
  const sp = st.own;
  // "inherited from": a link to the category that sets it
  const from = (key: string): HTMLElement | null => {
    const id = st.from[key];
    if (!id || id === c.id) return null;
    const a = ancestors.find((x) => x.id === id);
    return h('p', { class: 'ew-help ew-inherited' }, t('settings.inherited_from'), ' ',
      h('a', { href: `/c/${id}/settings?tab=appearance` }, a ? pick(a.titles, L(), D()) : `#${id}`));
  };
  const own = checkbox(t('space.own_tree'), sp.own_tree, { help: t('settings.own_tree_help') });
  const logo = previewImageInput(sp.logo ?? '', { label: t('space.logo'), help: t('settings.logo_help') });
  const useAccent = checkbox(t('space.accent_use'), !!sp.accent);
  const accent = textInput({ type: 'color', value: sp.accent || st.effective.accent || '#0b5cad' });
  const accentField = field(t('space.accent'), accent, { help: t('space.accent_help') });
  const syncAccent = () => { accent.disabled = !useAccent.input.checked; };
  useAccent.input.addEventListener('change', syncAccent);
  syncAccent();
  const lang = select([{ value: '', label: t('settings.language_inherit') }, ...state.site.languages.map((l) => ({ value: l, label: langName(l) }))], sp.language);
  // offered as template for new categories (not for the categories of the wiki itself)
  // (with manage itself: a template hands its settings to new categories)
  const isTpl = c.site || c.personal_root || !can('manage') ? null : checkbox(t('space.is_template'), !!sp.is_template, { help: t('space.is_template_help') });
  // shortcuts: label (UI language) and address
  const rows = h('ol', { class: 'ew-space-shortcuts' });
  const addRow = (l?: { label: Record<string, string>; url: string }) => {
    const n = rows.children.length + 1;
    const label = textInput({ value: l ? pick(l.label, L(), D()) : '', maxlength: 100 });
    const url = textInput({ value: l?.url ?? '', maxlength: 2000, placeholder: '/… https://…' });
    label.setAttribute('aria-label', t('space.shortcut_label', { n }));
    url.setAttribute('aria-label', t('space.shortcut_url', { n }));
    const li = h('li', { class: 'ew-space-shortcut' }, label, url);
    li.append(button(t('common.remove'), () => { li.remove(); rows.querySelector<HTMLElement>('input')?.focus(); }, { variant: 'link', ariaLabel: t('space.shortcut_remove', { n }) }));
    (li as HTMLElement & { get?: () => { label: Record<string, string>; url: string } | null }).get = () => {
      if (!label.value.trim() && !url.value.trim()) return null;
      return { label: { ...(l?.label ?? {}), [L()]: label.value.trim() }, url: url.value.trim() };
    };
    rows.append(li);
    return label;
  };
  sp.shortcuts.forEach((l) => addRow(l));
  // allowed macros and types (none checked = as above); only what is allowed above can be chosen
  let macros: MacroInfo[] = [];
  try { macros = await loadMacros(); } catch { /* none */ }
  const aboveMacros = st.from.allowed_macros && st.from.allowed_macros !== c.id ? st.effective.allowed_macros ?? [] : [];
  const macroBoxes = macros.filter((m) => !aboveMacros.length || aboveMacros.includes(m.name) || (sp.allowed_macros ?? []).includes(m.name))
    .sort((a, b) => macroLabel(a.labels).localeCompare(macroLabel(b.labels)))
    .map((m) => ({ id: m.name, cb: checkbox(macroLabel(m.labels) || m.name, (sp.allowed_macros ?? []).includes(m.name)) }));
  const macrosId = uid('macros');
  const aboveTypes = st.from.allowed_types && st.from.allowed_types !== c.id ? st.effective.allowed_types : [];
  const typeBoxes = state.site.element_types.filter((x) => !aboveTypes.length || aboveTypes.includes(x.id) || sp.allowed_types.includes(x.id))
    .map((x) => ({ id: x.id, cb: checkbox(typeLabel(x.id), sp.allowed_types.includes(x.id)) }));
  const typesId = uid('types');
  const display = displayFields(c.id, sp.display ?? null, st.effective.display ?? null, from('display'));
  const shortcutsSet = h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('space.shortcuts')), h('p', { class: 'ew-help' }, t('space.shortcuts_help')), rows,
    button(t('space.shortcut_add'), () => addRow().focus(), { variant: 'secondary' }));
  const typesSet = h('fieldset', { class: 'ew-fieldset', 'aria-describedby': typesId }, h('legend', null, t('space.allowed_types')),
    h('p', { class: 'ew-help', id: typesId }, t('settings.allowed_types_help')), from('allowed_types'), h('div', { class: 'ew-checks' }, ...typeBoxes.map((b) => b.cb.el)));
  const macrosSet = macroBoxes.length ? h('fieldset', { class: 'ew-fieldset', 'aria-describedby': macrosId }, h('legend', null, t('space.allowed_macros')),
    h('p', { class: 'ew-help', id: macrosId }, t('settings.allowed_macros_help')), from('allowed_macros'), h('div', { class: 'ew-checks' }, ...macroBoxes.map((b) => b.cb.el))) : null;
  const langField = field(t('space.language'), lang, { help: t('settings.language_help') });
  // the look and the rules of the category are parts of managing it of
  // their own: what the user may not change is shown locked
  const mayLook = canPart('core.categories.look');
  const mayPolicy = canPart('core.categories.policy');
  const form = h('form', { class: 'ew-form ew-settings-unit', novalidate: true },
    h('p', null, t('settings.help')),
    !mayLook || !mayPolicy ? h('p', { class: 'ew-help' }, t('category.parts_locked')) : null,
    display.el,
    own.el, from('own_tree'), logo.el, from('logo'), useAccent.el, accentField, from('accent'),
    shortcutsSet, typesSet, macrosSet ?? '',
    langField, from('language'),
    isTpl?.el ?? null);
  if (!mayLook) lockControls(display.el, own.el, logo.el, useAccent.el, accentField, shortcutsSet);
  if (!mayPolicy) lockControls(typesSet, macrosSet, langField);
  const payload = () => ({
    own_tree: own.input.checked, language: lang.value,
    shortcuts: [...rows.children].map((li) => (li as HTMLElement & { get: () => { label: Record<string, string>; url: string } | null }).get()).filter((x) => x !== null),
    allowed_types: typeBoxes.filter((b) => b.cb.input.checked).map((b) => b.id),
    allowed_macros: macroBoxes.filter((b) => b.cb.input.checked).map((b) => b.id),
    logo: logo.value(), accent: useAccent.input.checked ? accent.value : '',
    display: display.get(),
  });
  const initial = JSON.stringify(payload());
  panel.append(form);
  return {
    // a removed shortcut changes no input: compared with the state loaded
    dirty: () => JSON.stringify(payload()) !== initial || (!!isTpl && isTpl.input.checked !== !!sp.is_template),
    save: async () => {
      if (JSON.stringify(payload()) !== initial) await api.put(`categories/${c.id}/settings`, payload());
      if (isTpl && isTpl.input.checked !== !!sp.is_template) {
        await api.put(`categories/${c.id}/template`, { offered: isTpl.input.checked });
        sp.is_template = isTpl.input.checked;
      }
    },
  };
}

interface InsightRow { id: number; title: string; views?: number; updated_at: string }
interface Insights { days: number; pages: number; new_pages: number; views: number; counted: 'core' | 'plugin'; views_per_day: { day: string; views: number }[]; popular: InsightRow[]; downloads: number; top_downloads: InsightRow[]; stale: InsightRow[]; contributors: { name: string; versions: number }[] }

/** Evaluation of a category with everything below it (views per page and day only, no people). */
export async function insightsPanel(panel: HTMLElement, c: Category): Promise<void> {
  const period = select([7, 30, 90, 365].map((d) => ({ value: String(d), label: t('insights.days', { n: d }) })), '30');
  const box = h('div', { 'aria-live': 'polite' });
  const draw = async () => {
    let d: Insights;
    try {
      d = await api.get<Insights>(`categories/${c.id}/insights?days=${period.value}&lang=${state.lang}`);
    } catch (e) {
      box.replaceChildren(h('p', { role: 'alert' }, errorText(e)));
      return;
    }
    const max = Math.max(1, ...d.views_per_day.map((x) => x.views));
    const table = (caption: string, head: string[], rows: (string | HTMLElement)[][]) => h('table', { class: 'ew-table' },
      h('caption', null, caption), h('thead', null, h('tr', null, ...head.map((x) => h('th', { scope: 'col' }, x)))),
      h('tbody', null, ...(rows.length ? rows.map((r) => h('tr', null, ...r.map((x, i) => (i === 0 ? h('th', { scope: 'row' }, x) : h('td', null, x))))) : [h('tr', null, h('td', { colspan: String(head.length) }, t('insights.none')))])));
    const link = (r: InsightRow) => h('a', { href: `/e/${r.id}` }, r.title || `#${r.id}`);
    box.replaceChildren(
      h('ul', { class: 'ew-stats' },
        h('li', null, h('strong', null, String(d.views)), ' ', t('insights.views')),
        h('li', null, h('strong', null, String(d.pages)), ' ', t('insights.pages')),
        h('li', null, h('strong', null, String(d.new_pages)), ' ', t('insights.new_pages')),
        d.counted === 'plugin' ? h('li', null, h('strong', null, String(d.downloads)), ' ', t('insights.downloads')) : ''),
      // while the statistics plugin counts: by its rules, added to the core's earlier days
      d.counted === 'plugin' ? h('p', { class: 'ew-help' }, t('insights.counted_plugin')) : '',
      // views per day: bars with the numbers as text (also readable without the picture)
      d.views_per_day.length ? h('figure', { class: 'ew-bars' },
        h('figcaption', null, t('insights.per_day')),
        h('ol', null, ...d.views_per_day.map((x) => h('li', null,
          h('span', { class: 'ew-bars-label' }, fmtDay(x.day)),
          h('span', { class: 'ew-bars-bar', style: `--w:${Math.round((x.views / max) * 100)}%`, 'aria-hidden': 'true' }),
          h('span', { class: 'ew-bars-value' }, String(x.views)))))) : '',
      table(t('insights.popular'), [t('common.title'), t('insights.views')], d.popular.map((r) => [link(r), String(r.views ?? 0)])),
      d.counted === 'plugin' ? table(t('insights.top_downloads'), [t('common.title'), t('insights.downloads')], d.top_downloads.map((r) => [link(r), String(r.views ?? 0)])) : '',
      table(t('insights.stale'), [t('common.title'), t('insights.updated')], d.stale.map((r) => [link(r), fmtDay(r.updated_at)])),
      table(t('insights.contributors'), [t('common.name'), t('insights.versions')], d.contributors.map((x) => [x.name, String(x.versions)])));
  };
  period.addEventListener('change', () => void draw());
  panel.append(h('p', null, t('insights.help')), field(t('insights.period'), period), box);
  await draw();
}

const fmtDay = (iso: string) => new Date(iso.length === 10 ? `${iso}T12:00:00` : iso).toLocaleDateString(state.lang);

/** The display of the pages of a category: as above or an own choice
 * (view, order, pages per page, subcategories, excerpts). */
function displayFields(categoryId: number, own: CategoryDisplay | null, effective: CategoryDisplay | null, inheritedFrom: HTMLElement | null): { el: HTMLElement; get: () => CategoryDisplay | undefined } {
  const base: CategoryDisplay = own ?? effective ?? { view: 'list', sort: 'manual', page_size: 0, subcategories: false, excerpt: true };
  const viewName = (v: string) => t(`display.view.${v}`);
  const mode = select([{ value: 'inherit', label: t('display.inherit', { view: viewName((effective ?? base).view) }) }, { value: 'own', label: t('display.own') }], own ? 'own' : 'inherit');
  const details = displayEditor(categoryId, base);
  const sync = () => { details.el.hidden = mode.value !== 'own'; };
  mode.addEventListener('change', sync);
  sync();
  const el = h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('display.title')),
    h('p', { class: 'ew-help' }, t('display.help')), field(t('display.mode'), mode), inheritedFrom, details.el);
  // undefined: as above (the server keeps no own display)
  return { el, get: () => (mode.value === 'own' ? details.get() : undefined) };
}
