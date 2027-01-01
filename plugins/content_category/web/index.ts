// The elements that show a category (content.category): the editor (which
// category, the display of its pages, description and subcategories) and
// the widgets that load the overview with the permissions of the reader
// and show it in the views of the core.
import {
  api, categorySelect, checkbox, displayEditor, elementSelect, field, h, mount, overviewView, pick, qs, registerEditor, registerWidget, select, state, subcategoriesView, t, textArea, textInput, trustedHTML,
  type Category, type CategoryDisplay, type CategoryOverview, type EditorInstance,
} from '@ewiki/coreplugin';
import './style.css';

const BASE = 'x/content.category';

interface Body { category_id: number; display: CategoryDisplay; inherit_display?: boolean; description?: boolean; subcategories?: boolean }
interface Shown { type: string; config: Body; category: Category; overview: CategoryOverview; subcategories: Category[] }

const L = () => state.lang;
const D = () => state.site.default_language;

function createEditor(kind: 'overview' | 'pages') {
  return (container: HTMLElement, raw: unknown): EditorInstance => {
    const b = { ...(raw as Body) };
    const catBox = h('div');
    let cats: Awaited<ReturnType<typeof categorySelect>> | null = null;
    void categorySelect({ selected: b.category_id, perm: 'view', noneLabel: t('content.category.category_own') })
      .then((cs) => { cats = cs; catBox.append(cs.field(t('content.category.category'), { help: t('content.category.category_help') })); });
    const display = displayEditor(b.category_id, b.display);
    // as set in the category (with its inheritance), or a display of its own
    const inherit = checkbox(t('content.category.inherit_display'), b.inherit_display ?? false);
    const own = h('div', { hidden: inherit.input.checked }, display.el);
    inherit.input.addEventListener('change', () => { own.hidden = inherit.input.checked; });
    const desc = checkbox(t('content.category.description'), b.description ?? true);
    const subs = checkbox(t('content.category.subcategories'), b.subcategories ?? true);
    mount(container, h('div', { class: 'ewcat-editor' }, catBox,
      h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('content.category.display')), inherit.el, own),
      kind === 'overview' ? h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('content.category.overview_parts')), desc.el, subs.el) : null));
    return {
      getBody: (): Body => ({
        category_id: cats?.value() ?? b.category_id, display: display.get(), inherit_display: inherit.input.checked,
        ...(kind === 'overview' ? { description: desc.input.checked, subcategories: subs.input.checked } : {}),
      }),
    };
  };
}

/** The description and the tags of the category. */
function info(c: Category): HTMLElement | null {
  // the description is Markdown, shown as the server cleaned it
  const text = pick(c.descriptions_html ?? {}, L(), D());
  const tags = c.tags ?? [];
  if (!text && !tags.length) return null;
  return h('div', { class: 'ew-category-info' },
    text ? trustedHTML(text, 'ew-lead ew-content') : null,
    tags.length ? h('ul', { class: 'ew-tags', 'aria-label': t('common.tags') }, ...tags.map((tg) => h('li', null, h('a', { href: `/app/search?tags=${encodeURIComponent(tg)}`, class: 'ew-tag' }, `#${tg}`)))) : null);
}

/** Loads and shows the overview of the category of an element (the page
 * of the overview is the parameter p of the address, as on the page of a
 * category). */
async function widget(root: HTMLElement): Promise<void> {
  const id = Number(root.dataset.element);
  if (!id) return;
  const page = Number(new URLSearchParams(location.search).get('p') ?? '1') || 1;
  let s: Shown;
  // on the start page of a category: without what it shows in full already
  const start = root.closest('[data-start-page]') ? 1 : undefined;
  try { s = await api.get<Shown>(`${BASE}/elements/${id}/overview${qs({ lang: L(), page, start })}`); } catch { return; }
  const overview = s.type === 'content.category.overview';
  const pages = await overviewView(s.overview, s.category, s.subcategories);
  const hid = `ewcat-${id}-pages`;
  const subs = overview && s.config.subcategories && s.overview.display.view !== 'tree' ? subcategoriesView(s.category, s.subcategories) : null;
  root.replaceChildren(
    overview && s.config.description ? info(s.category) ?? '' : '',
    pages ? h('section', { class: 'ew-section', 'aria-labelledby': hid }, h('h2', { id: hid }, t('content.category.pages')), pages)
      : (!subs ? h('p', { class: 'ew-muted' }, t('content.category.empty')) : ''),
    subs ?? '');
}

/** The editor of the subcategories list (category or top level, depth, layout, pages). */
interface SubsBody { intro: { format: string; source: string }; category_id: number; depth: number; layout: string; descriptions: boolean; elements: boolean; max_elements: number; mine?: boolean }

function createSubsEditor(container: HTMLElement, raw: unknown): EditorInstance {
  const b = { ...(raw as SubsBody) };
  b.intro = b.intro ?? { format: 'markdown', source: '' };
  const catBox = h('div');
  let cats: Awaited<ReturnType<typeof categorySelect>> | null = null;
  void categorySelect({ selected: b.category_id, perm: 'view', noneLabel: t('content.category.subs_top_level') })
    .then((cs) => { cats = cs; catBox.append(cs.field(t('content.category.subs_category'), { help: t('content.category.subs_category_help') })); });
  const depth = select([1, 2, 3, 4, 5].map((d) => ({ value: String(d), label: String(d) })), String(b.depth || 1));
  const layout = select(['cards', 'list'].map((v) => ({ value: v, label: t(`content.category.subs_layout_${v}`) })), b.layout);
  const desc = checkbox(t('content.category.subs_descriptions'), b.descriptions);
  const els = checkbox(t('content.category.subs_elements'), b.elements);
  const mine = checkbox(t('content.category.subs_mine'), !!b.mine, { help: t('content.category.subs_mine_help') });
  const max = textInput({ type: 'number', value: String(b.max_elements || 5) });
  const fmt = select([{ value: 'markdown', label: 'Markdown' }, { value: 'html', label: 'HTML' }], b.intro.format);
  const intro = textArea({ value: b.intro.source, rows: 3 });
  mount(container, h('div', { class: 'ewo-editor' },
    h('fieldset', null, h('legend', null, t('content.category.subs_source')), catBox, field(t('content.category.subs_depth'), depth, { help: t('content.category.subs_depth_help') }), mine.el),
    h('fieldset', null, h('legend', null, t('content.category.subs_display')), field(t('content.category.subs_layout'), layout), desc.el, els.el, field(t('content.category.subs_max_elements'), max)),
    h('fieldset', null, h('legend', null, t('content.category.subs_intro')), field(t('content.category.subs_format'), fmt), field(t('content.category.subs_intro_text'), intro))));
  return {
    getBody: () => ({
      intro: { format: fmt.value, source: intro.value }, category_id: cats?.value() ?? b.category_id, depth: Number(depth.value), layout: layout.value,
      descriptions: desc.input.checked, elements: els.input.checked, max_elements: Number(max.value) || 5, mine: mine.input.checked,
    }),
  };
}

/** The editor of a page from another category: the page it shows (any
 * page the person may view; the server refuses references and blocks). */
function createRefEditor(container: HTMLElement, raw: unknown): EditorInstance {
  let id = Number((raw as { element_id?: number } | null)?.element_id) || 0;
  const box = h('div');
  mount(container, h('div', { class: 'ewo-editor' }, h('fieldset', null, h('legend', null, t('content.category.ref_source')),
    h('p', { class: 'ew-help' }, t('content.category.ref_help')), box)));
  void elementSelect({ selected: id, onChange: (v) => { id = v; } }).then((s) => box.append(s.el));
  return { getBody: () => ({ element_id: id }) };
}

export function register(): void {
  registerEditor('content.category.page', createRefEditor);
  registerEditor('content.category.overview', createEditor('overview'));
  registerEditor('content.category.pages', createEditor('pages'));
  registerEditor('content.category.subcategories', createSubsEditor);
  registerWidget('category-overview', (root) => widget(root));
  registerWidget('category-pages', (root) => widget(root));
}
