// The elements that show a category (content.category): the editor (which
// category, the display of its pages, description and subcategories) and
// the widgets that load the overview with the permissions of the reader
// and show it in the views of the core.
import {
  api, categorySelect, checkbox, displayEditor, h, mount, overviewView, pick, qs, registerEditor, registerWidget, state, subcategoriesView, t,
  type Category, type CategoryDisplay, type CategoryOverview, type EditorInstance,
} from '@ewiki/coreplugin';
import './style.css';

const BASE = 'x/content.category';

interface Body { category_id: number; display: CategoryDisplay; description?: boolean; subcategories?: boolean }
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
    const desc = checkbox(t('content.category.description'), b.description ?? true);
    const subs = checkbox(t('content.category.subcategories'), b.subcategories ?? true);
    mount(container, h('div', { class: 'ewcat-editor' }, catBox,
      h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('content.category.display')), display.el),
      kind === 'overview' ? h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('content.category.overview_parts')), desc.el, subs.el) : null));
    return {
      getBody: (): Body => ({
        category_id: cats?.value() ?? b.category_id, display: display.get(),
        ...(kind === 'overview' ? { description: desc.input.checked, subcategories: subs.input.checked } : {}),
      }),
    };
  };
}

/** The description and the tags of the category. */
function info(c: Category): HTMLElement | null {
  const text = pick(c.descriptions, L(), D());
  const tags = c.tags ?? [];
  if (!text && !tags.length) return null;
  return h('div', { class: 'ew-category-info' },
    text ? h('p', { class: 'ew-lead' }, text) : null,
    tags.length ? h('ul', { class: 'ew-tags', 'aria-label': t('common.tags') }, ...tags.map((tg) => h('li', null, h('a', { href: `/search?tags=${encodeURIComponent(tg)}`, class: 'ew-tag' }, `#${tg}`)))) : null);
}

/** Loads and shows the overview of the category of an element (the page
 * of the overview is the parameter p of the address, as on the page of a
 * category). */
async function widget(root: HTMLElement): Promise<void> {
  const id = Number(root.dataset.element);
  if (!id) return;
  const page = Number(new URLSearchParams(location.search).get('p') ?? '1') || 1;
  let s: Shown;
  try { s = await api.get<Shown>(`${BASE}/elements/${id}/overview${qs({ lang: L(), page })}`); } catch { return; }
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

export function register(): void {
  registerEditor('content.category.overview', createEditor('overview'));
  registerEditor('content.category.pages', createEditor('pages'));
  registerWidget('category-overview', (root) => widget(root));
  registerWidget('category-pages', (root) => widget(root));
}
