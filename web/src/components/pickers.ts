// Reusable pickers for categories and elements with filter/search and
// "create new" buttons. Used by menus, blog, FAQ, settings and other plugins
// (exported via the SDK).
import { api, qs } from '../core/api';
import { h, uid } from '../core/dom';
import { t } from '../core/i18n';
import { isAdmin, hasPerm, state } from '../core/state';
import type { ElementView } from '../core/types';
import { toast } from '../core/announce';
import { button, field, formDialog, langFields, select, textInput } from './ui';
import { categoryPath, categoryTitle, chooseCategory } from './categorytree';
import { invalidateTree, langName, type TreeNode } from './widgets';
import { typeLabel } from '../coreplugin';

/**
 * The categories of a picker (GET categories/picker): the whole tree of a
 * small wiki (complete), or in a large one the upper levels and the way to
 * the chosen category; further ones come from a search in their titles.
 */
interface PickerTree { nodes: TreeNode[]; complete: boolean }

// shared by all pickers on a page for a few seconds (per chosen category)
let tree: { at: number; around: number; p: Promise<PickerTree> } | null = null;
function getTree(around: number): Promise<PickerTree> {
  if (!tree || Date.now() - tree.at > 5000 || (tree.around !== around && !treeComplete)) {
    const p = api.get<PickerTree>(`categories/picker${qs({ around: around || undefined })}`);
    tree = { at: Date.now(), around, p };
    p.then((x) => { treeComplete = x.complete; }, () => { tree = null; });
  }
  return tree.p;
}
let treeComplete = false;

const L = () => state.lang;

/** Element types whose entries come from a category (they ask for the source). */
const SOURCE_TYPES = new Set(['content.blog', 'content.faq']);

export interface CategorySelect {
  /** the button that opens the tree and the "new category" button */
  el: HTMLElement;
  /**
   * The control: a button that names the chosen category and opens the
   * tree. Its value is the id of the chosen category ('' for none); it
   * fires "change" when the choice changes.
   */
  control: HTMLButtonElement;
  value(): number;
  set(id: number): void;
  /** reloads the name of the chosen category */
  reload(): Promise<void>;
  /** a labelled form field (label and chosen category name the button, "new category" next to it) */
  field(label: string, opts?: { help?: string; required?: boolean }): HTMLElement;
  /** names the button without a field: the name is read before the chosen category */
  label(text: string): void;
}

/**
 * A category picker (decision of the project owner of 26.12.2026): a
 * button names the chosen category with the way to it and opens the tree
 * of the categories (components/categorytree.ts), where every category of
 * a level can be reached, however many there are. perm is the permission
 * needed to choose a category ("view" to link to it, "create" to add
 * things to it). With allowCreate a button creates a new category.
 * exclude leaves out a category and everything below it (a category
 * cannot move into itself).
 */
export async function categorySelect(opts: { selected?: number; perm?: string; noneLabel?: string; allowCreate?: boolean; exclude?: number; onChange?: (id: number) => void } = {}): Promise<CategorySelect> {
  const perm = opts.perm ?? 'view';
  let selected = opts.selected ?? 0;
  // without an entry for "none" the first category that may be chosen is
  // preselected, as the list did before (in tree order)
  if (!selected && opts.noneLabel === undefined) selected = await firstCategory(perm, opts.exclude);
  const shown = h('span', { class: 'ew-catpick-value', id: uid('catval') });
  const control = h('button', { type: 'button', class: 'ew-input ew-catpick', 'aria-haspopup': 'dialog' },
    shown, h('span', { class: 'ew-catpick-open', 'aria-hidden': 'true' }, '▾')) as HTMLButtonElement;
  let label = '';
  // the name of the chosen category with the way to it
  const name = async () => {
    let text = opts.noneLabel ?? t('picker.choose_category');
    if (selected) {
      const way = await categoryPath(selected);
      text = way.length ? way.map(categoryTitle).join(' › ') : t('picker.unknown_category', { id: selected });
    }
    shown.textContent = text;
    control.value = selected ? String(selected) : '';
  };
  const change = (id: number) => {
    if (id === selected) return;
    selected = id;
    void name().then(() => {
      control.dispatchEvent(new Event('change', { bubbles: true }));
      opts.onChange?.(id);
    });
  };
  control.addEventListener('click', () => {
    void chooseCategory({ title: label || t('picker.category'), selected, perm, noneLabel: opts.noneLabel, exclude: opts.exclude })
      .then((id) => { if (id !== null) change(id); });
  });
  await name();
  const wrap = h('div', { class: 'ew-picker' }, control);
  const api_: CategorySelect = {
    el: wrap,
    control,
    value: () => selected,
    set: (id) => { selected = id; void name(); },
    reload: () => name(),
    field: (text, o = {}) => {
      label = text;
      const f = field(text, control, o);
      // the label and the chosen category name the button
      const lab = f.querySelector('label');
      const names = [shown.id];
      if (lab) {
        lab.id ||= uid('catlab');
        names.unshift(lab.id);
      }
      if (o.required) {
        // a button cannot carry aria-required: its name says it, and the
        // form checks data-required (formDialog)
        control.removeAttribute('aria-required');
        control.dataset.required = 'true';
        const req = h('span', { class: 'sr-only', id: uid('catreq') }, t('picker.required'));
        f.append(req);
        names.push(req.id);
      }
      control.setAttribute('aria-labelledby', names.join(' '));
      control.insertAdjacentElement('afterend', wrap); // wrap now holds only the button "new category"
      return f;
    },
    label: (text) => {
      label = text;
      control.prepend(h('span', { class: 'sr-only' }, `${text}: `));
    },
  };
  if (opts.allowCreate) {
    wrap.append(button(t('picker.new_category'), () => newCategory(selected, async (id) => {
      change(id);
      control.focus();
    }), { variant: 'secondary' }));
  }
  return api_;
}

/** Dialog: creates a category (parent preselected) and calls done with its id. */
export function newCategory(parent: number, done: (id: number) => void | Promise<void>): void {
  void (async () => {
    const parentSel = await categorySelect({ selected: parent, perm: 'manage', noneLabel: hasPerm('core.categories.create_top') ? t('category.top_level') : undefined });
    const titles = langFields(t('common.title'), {}, { required: true });
    formDialog(t('category.new'), [parentSel.field(t('category.parent')), titles.el], t('common.create'), async () => {
      const c = await api.post<{ id: number }>('categories', { parent_id: parentSel.value() || null, titles: titles.get() });
      invalidateTree();
      tree = null;
      toast(t('category.created'));
      await done(c.id);
    }, { wide: true });
  })();
}

interface Found { id: number; title: string; type: string; category_id: number; category_path: string[]; short_url: string }

export interface ElementSelect {
  el: HTMLElement;
  value(): number;
}

/**
 * Selects an element of any category: search by title (or short URL),
 * optionally narrowed to a category. With allowCreate a button creates a new
 * element.
 */
export async function elementSelect(opts: { selected?: number; allowCreate?: boolean; type?: string; onChange?: (id: number) => void } = {}): Promise<ElementSelect> {
  let selected = opts.selected ?? 0;
  const searchId = uid('elsearch');
  const q = textInput({ type: 'search', placeholder: t('picker.search_placeholder'), id: searchId });
  const list = h('select', { class: 'ew-input ew-picker-list', size: 8 }) as HTMLSelectElement;
  const listId = uid('ellist');
  list.id = listId;
  const status = h('p', { class: 'ew-help', role: 'status' });
  const cats = await categorySelect({ perm: 'view', noneLabel: t('picker.all_categories'), onChange: () => void search() });
  let current: Found | null = null;
  if (selected) {
    try {
      const v = await api.get<ElementView>(`elements/${selected}`);
      current = { id: v.id, title: v.title, type: v.type, category_id: v.category_id, category_path: [], short_url: v.short_url };
    } catch { /* deleted or hidden */ }
  }
  const label = (x: Found) => `${x.title} – ${typeLabel(x.type)}${x.category_path.length ? ` · ${x.category_path.join(' › ')}` : ''}`;
  let seq = 0;
  const search = async () => {
    const my = ++seq;
    let items: Found[] = [];
    let total = 0;
    try {
      const r = await api.get<{ items: Found[]; total: number }>(`elements${qs({ q: q.value.trim(), category: cats.value() || undefined, type: opts.type, sort: q.value.trim() ? 'title' : 'updated', limit: 50, lang: L() })}`);
      items = r.items;
      total = r.total;
    } catch { /* keep empty */ }
    if (my !== seq) return;
    list.replaceChildren();
    if (current && !items.some((x) => x.id === current!.id)) list.append(h('option', { value: String(current.id), selected: true }, label(current)));
    for (const x of items) list.append(h('option', { value: String(x.id), selected: x.id === selected }, label(x)));
    status.textContent = items.length ? (total > items.length ? t('picker.more_results', { n: items.length, total }) : t('picker.results', { n: items.length })) : t('picker.no_results');
  };
  let timer = 0;
  q.addEventListener('input', () => { clearTimeout(timer); timer = window.setTimeout(() => void search(), 250); });
  list.addEventListener('change', () => {
    selected = Number(list.value) || 0;
    opts.onChange?.(selected);
  });
  await search();
  const wrap = h('div', { class: 'ew-picker ew-picker--element' },
    field(t('picker.search'), q),
    cats.field(t('picker.in_category')),
    field(t('picker.element'), list), status);
  if (opts.allowCreate) {
    wrap.append(h('div', null, button(t('picker.new_element'), () => newElement(cats.value(), async (id) => {
      selected = id;
      current = null;
      try {
        const v = await api.get<ElementView>(`elements/${id}`);
        current = { id: v.id, title: v.title, type: v.type, category_id: v.category_id, category_path: [], short_url: v.short_url };
      } catch { /* ignore */ }
      q.value = '';
      await search();
      opts.onChange?.(id);
      list.focus();
    }), { variant: 'secondary' })));
  }
  return { el: wrap, value: () => selected };
}

/**
 * The first category in tree order that may be chosen with perm (a large
 * wiki sends the upper levels, where it usually is); 0 if none. exclude
 * leaves out a category and everything below it.
 */
async function firstCategory(perm: string, exclude?: number): Promise<number> {
  const { nodes } = await getTree(0);
  let skip = 0;
  for (const n of nodes) {
    if (skip && n.depth > skip) continue;
    skip = 0;
    if (exclude && n.id === exclude) { skip = n.depth; continue; }
    if (isAdmin() || n.permissions.includes(perm)) return n.id;
  }
  return 0;
}

/** The category new elements go to when nothing else is known. */
const defaultCategory = (): Promise<number> => firstCategory('create');

/**
 * Dialog: creates an element and calls done with its id. Only what the type
 * needs is asked: type, title, the category it is stored in (preselected;
 * it decides who may see and edit it) and, for blog and FAQ, the source of
 * the entries (a new category by default).
 */
export function newElement(category: number, done: (id: number, category: number) => void | Promise<void>, opts: { type?: string } = {}): void {
  void (async () => {
    const cats = await categorySelect({ selected: category || await defaultCategory(), perm: 'create', allowCreate: true });
    const types = state.site.element_types;
    const typeSel = select(types.map((x) => ({ value: x.id, label: typeLabel(x.id) })), opts.type ?? 'core.html');
    const title = textInput({ required: true, maxlength: 250 });
    const srcMode = select([{ value: 'new', label: t('picker.source_new') }, { value: 'existing', label: t('picker.source_existing') }], 'new');
    const srcCat = await categorySelect({ perm: 'view', allowCreate: true });
    const fSrcMode = field(t('picker.source'), srcMode, { help: t('picker.source_help') });
    const fSrcCat = srcCat.field(t('picker.source_category'));
    const help = h('p', { class: 'ew-help' });
    const sync = () => {
      const source = SOURCE_TYPES.has(typeSel.value);
      fSrcMode.hidden = !source;
      fSrcCat.hidden = !source || srcMode.value !== 'existing';
      help.textContent = source ? t('picker.new_source_help') : t('picker.new_element_help', { lang: langName(L()) });
    };
    typeSel.addEventListener('change', sync);
    srcMode.addEventListener('change', sync);
    sync();
    formDialog(t('picker.new_element'), [field(t('element.type'), typeSel), field(t('common.title'), title, { required: true }), fSrcMode, fSrcCat,
      cats.field(t('picker.store_in'), { help: t('picker.store_in_help') }), help], t('common.create'), async () => {
      let body: unknown;
      if (SOURCE_TYPES.has(typeSel.value)) {
        const empty = (types.find((x) => x.id === typeSel.value)?.empty_body ?? {}) as Record<string, unknown>;
        // category_id 0: the server creates a category named like the element
        body = { ...empty, category_id: srcMode.value === 'existing' ? srcCat.value() : 0 };
      }
      const el = await api.post<ElementView>('elements', { category_id: cats.value(), type: typeSel.value, lang: L(), title: title.value, body });
      invalidateTree();
      tree = null;
      toast(t('element.created'));
      await done(el.id, cats.value());
    }, { wide: true });
  })();
}
