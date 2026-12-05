// Core widgets placed into template positions.
import { api } from '../core/api';
import { h, uid } from '../core/dom';
import { loadMessages, pick, t } from '../core/i18n';
import { navigate, rerender } from '../core/router';
import { changed, isAdmin, hasPerm, rememberLang, setEditMode, state } from '../core/state';
import type { Category, SpaceInfo } from '../core/types';
import { announce, toast } from '../core/announce';
import { refreshPositions, setPlacementContext } from '../coreplugin';
import { button, errorText } from './ui';
import { helpShown, setHelp } from '../core/helptexts';

/** Context of the current page (set by category and element views). */
export const ctx = {
  categoryId: 0,
  /** the element page shown (0: none) */
  elementId: 0,
  path: [] as number[],
  perms: [] as string[],
  /** the parts of managing the category the user may do (all with manage) */
  parts: [] as string[],
  /** website template of the category ('' = the site template) */
  template: '',
};

export function setContext(categoryId: number, path: number[], perms: string[] | null, template = '', elementId = 0): void {
  ctx.categoryId = categoryId;
  ctx.elementId = elementId;
  // the category Website has the id 0 and the path [0]: a page in a category
  // is shown whenever there is a path (or a category other than 0)
  setPlacementContext(categoryId, elementId, categoryId > 0 || path.length > 0);
  ctx.path = path;
  ctx.perms = perms ?? [];
  ctx.parts = [];
  ctx.template = template;
}

/** setParts sets the parts of managing the category shown (Category.parts;
 * after setContext, which clears them). */
export function setParts(parts: string[] | undefined): void {
  ctx.parts = parts ?? [];
}

/** The space of the page shown (null: none or not visible). */
export let currentSpace: SpaceInfo | null = null;

export function setSpace(sp: SpaceInfo | null): void {
  currentSpace = sp;
}

/** The category of the page shown (0: none). */
export function currentCategory(): number {
  return ctx.categoryId || 0;
}

export function canEditHere(): boolean {
  return !!state.user && (isAdmin() || ctx.perms.some((p) => p !== 'view'));
}

export function can(perm: string): boolean {
  return ctx.perms.includes(perm);
}

/** canPart: the user may do one part of managing the category shown
 * (manage includes every part). The server checks it again. */
export function canPart(part: string): boolean {
  return ctx.perms.includes('manage') || ctx.parts.includes(part);
}

/** lockControls disables every control in the elements (settings the user
 * may see but not change; the server refuses them anyway). */
export function lockControls(...els: (Element | null | undefined)[]): void {
  for (const el of els) {
    el?.querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement | HTMLButtonElement>('input, select, textarea, button')
      .forEach((x) => { x.disabled = true; });
    if (el && /^(INPUT|SELECT|TEXTAREA|BUTTON)$/.test(el.tagName)) (el as HTMLInputElement).disabled = true;
  }
}

/** canAnyPart: the user may do at least one part of managing it. */
export function canAnyPart(): boolean {
  return ctx.perms.includes('manage') || ctx.parts.length > 0;
}

// ---------------------------------------------------------------- search

export function searchBox(): HTMLElement {
  const id = uid('search');
  const input = h('input', { id, type: 'search', name: 'q', class: 'ew-input ew-search-input', autocomplete: 'off', placeholder: t('search.placeholder') });
  const form = h('form', { role: 'search', class: 'ew-search', 'aria-label': t('search.label') },
    h('label', { for: id, class: 'sr-only' }, t('search.label')),
    input,
    button(t('search.submit'), () => undefined, { type: 'submit', variant: 'secondary' }),
  );
  form.addEventListener('submit', (ev) => {
    ev.preventDefault();
    const q = input.value.trim();
    if (q) navigate(`/app/search?q=${encodeURIComponent(q)}`);
  });
  const cur = new URLSearchParams(location.search).get('q');
  if (location.pathname === '/app/search' && cur) input.value = cur;
  return form;
}

// ---------------------------------------------------------------- language

/** Switches UI and content language. */
export async function setLanguage(lang: string): Promise<void> {
  try {
    await loadMessages(lang);
  } catch (e) {
    toast(errorText(e), 'error');
    return;
  }
  state.lang = lang;
  rememberLang(lang);
  changed();
  window.dispatchEvent(new Event('ewiki:relayout'));
  await rerender();
  await refreshPositions();
  document.querySelector<HTMLElement>('.ew-lang select')?.focus();
  announce(t('lang.switched', { lang: langName(lang) }));
}

export function langName(code: string): string {
  const k = `lang.${code}`;
  const v = t(k);
  if (v !== k) return v;
  try {
    const n = new Intl.DisplayNames([state.lang || 'en'], { type: 'language' }).of(code);
    if (n && n !== code) return n.charAt(0).toLocaleUpperCase(state.lang) + n.slice(1);
  } catch { /* unknown code */ }
  return code.toUpperCase();
}

export function languageSwitcher(): HTMLElement | null {
  const langs = state.site.languages;
  if (langs.length < 2) return null;
  const id = uid('lang');
  const sel = h('select', { id, class: 'ew-input ew-lang-select' },
    ...langs.map((l) => h('option', { value: l, selected: l === state.lang, lang: l }, langName(l))));
  sel.addEventListener('change', () => void setLanguage(sel.value));
  return h('div', { class: 'ew-lang' }, h('label', { for: id }, t('lang.label')), sel);
}

// ---------------------------------------------------------------- edit mode

export function editToggle(): HTMLElement | null {
  if (!canEditHere()) return null;
  // a switch: the name stays, the switch shows on or off (a toggle button
  // with aria-pressed for screen readers)
  const b = button([
    h('span', { class: 'ew-switch', 'aria-hidden': 'true' }, h('span', { class: 'ew-switch-knob' })),
    h('span', null, t('edit.mode')),
    h('span', { class: 'ew-switch-state', 'aria-hidden': 'true' }, state.editMode ? t('edit.switch_on') : t('edit.switch_off')),
  ], () => {
    setEditMode(!state.editMode);
    void rerender();
    announce(state.editMode ? t('edit.mode_enabled') : t('edit.mode_disabled'));
  }, { variant: 'secondary', pressed: state.editMode });
  b.classList.add('ew-switch-btn');
  return b;
}

/** The "?" button: shows or hides the explanations for the person (the
 * same choice as in the profile). */
export function helpToggle(): HTMLElement {
  const b = button([h('span', { 'aria-hidden': 'true', class: 'ew-help-toggle-icon' }, '?'), h('span', { class: 'sr-only' }, t('help.toggle'))], async () => {
    const show = !helpShown();
    try {
      await setHelp(show);
    } catch (e) {
      toast(errorText(e), 'error');
      return;
    }
    b.setAttribute('aria-pressed', String(show));
    announce(show ? t('help.shown') : t('help.hidden'));
  }, { variant: 'subtle', pressed: helpShown() });
  b.classList.add('ew-help-toggle');
  b.title = t('help.toggle');
  const follow = () => { if (!b.isConnected) document.removeEventListener('ew:help', follow); else b.setAttribute('aria-pressed', String(helpShown())); };
  document.addEventListener('ew:help', follow);
  return b;
}

// ---------------------------------------------------------------- user menu

export function userMenu(): HTMLElement {
  if (!state.user) {
    const next = encodeURIComponent(location.pathname + location.search);
    return h('a', { href: `/app/login?next=${next}`, class: 'ew-btn ew-btn--primary' }, t('auth.login'));
  }
  const menuId = uid('menu');
  const items: HTMLElement[] = [
    h('li', null, h('a', { href: '/app/dashboard' }, t('nav.dashboard'))),
    h('li', null, h('a', { href: '/app/profile' }, t('nav.profile'))),
    h('li', null, h('a', { href: '/app/media' }, t('media.library'))),
    h('li', null, h('a', { href: '/app/trash' }, t('nav.trash'))),
  ];
  // the own personal space (made at the first click, in the category Personal)
  if (hasPerm('core.spaces.personal')) {
    items.splice(2, 0, h('li', null, button(t('space.personal_open'), async () => {
      try {
        const c = await api.post<{ id: number }>('spaces/personal');
        invalidateTree();
        navigate(`/c/${c.id}`);
      } catch (e) { toast(errorText(e), 'error'); }
    }, { variant: 'link' })));
  }
  // a new top-level category: also with core.categories.create_top alone
  // (the dialog lives in views/content.ts, which listens for the event)
  if (hasPerm('core.categories.create_top') || hasPerm('core.categories.admin')) {
    items.splice(items.length - 1, 0, h('li', null, button(t('category.new_root'), () => { document.dispatchEvent(new CustomEvent('ewiki:new-top-category')); }, { variant: 'link' })));
  }
  if (canOpenAdmin()) items.push(h('li', null, h('a', { href: '/app/admin' }, t('nav.admin'))));
  items.push(h('li', null, button(t('auth.logout'), () => void logout(), { variant: 'link' })));
  const list = h('ul', { id: menuId, class: 'ew-menu-list', hidden: true }, ...items);
  const name = state.user.display_name || state.user.username;
  const toggle = h('button', { type: 'button', class: 'ew-btn ew-btn--subtle ew-user-btn', 'aria-expanded': 'false', 'aria-controls': menuId },
    h('span', { class: 'ew-avatar', 'aria-hidden': 'true' }, name.slice(0, 1).toUpperCase()),
    h('span', null, name));
  const wrap = h('div', { class: 'ew-user-menu' }, toggle, list);
  const setOpen = (open: boolean) => {
    list.hidden = !open;
    toggle.setAttribute('aria-expanded', String(open));
  };
  toggle.addEventListener('click', () => setOpen(list.hidden === true));
  wrap.addEventListener('keydown', (ev) => {
    if (ev.key === 'Escape' && !list.hidden) {
      setOpen(false);
      toggle.focus();
    }
  });
  wrap.addEventListener('focusout', (ev) => {
    if (!wrap.contains(ev.relatedTarget as Node)) setOpen(false);
  });
  list.addEventListener('click', (ev) => {
    if ((ev.target as Element).closest('a,button')) setOpen(false);
  });
  return wrap;
}

export async function logout(): Promise<void> {
  let redirect = '';
  try {
    redirect = (await api.post<{ redirect?: string } | undefined>('auth/logout'))?.redirect ?? '';
  } catch {
    /* ignore */
  }
  if (/^https?:\/\//.test(redirect)) {
    // single logout: the identity provider ends its session and sends the browser back
    window.location.assign(redirect);
    return;
  }
  state.user = null;
  setEditMode(false);
  treeCache.clear();
  changed();
  navigate('/');
  announce(t('auth.logged_out'));
}

// ---------------------------------------------------------------- category tree

export const treeCache = new Map<number, Category[]>();
const expanded = new Set<number>();

export function invalidateTree(): void {
  treeCache.clear();
}

async function children(parent: number): Promise<Category[]> {
  if (!treeCache.has(parent)) treeCache.set(parent, await api.get<Category[]>(`categories?parent=${parent}`));
  return treeCache.get(parent)!;
}

async function renderLevel(parent: number, current: number): Promise<HTMLUListElement> {
  const cats = await children(parent);
  const ul = h('ul', { class: 'ew-tree-level' }) as HTMLUListElement;
  for (const c of cats) {
    const title = pick(c.titles, state.lang, state.site.default_language);
    const isOpen = expanded.has(c.id);
    const li = h('li', { class: 'ew-tree-item' });
    const row = h('div', { class: ['ew-tree-row', c.id === current && 'is-current'] });
    if (c.has_children) {
      const tb = h('button', {
        type: 'button', class: 'ew-tree-toggle', 'aria-expanded': String(isOpen),
        'aria-label': t(isOpen ? 'tree.collapse' : 'tree.expand', { title }),
      }, h('span', { 'aria-hidden': 'true' }, isOpen ? '▾' : '▸'));
      tb.addEventListener('click', async () => {
        if (expanded.has(c.id)) expanded.delete(c.id);
        else expanded.add(c.id);
        const fresh = await renderLevel(parent, current);
        ul.replaceWith(fresh);
        fresh.querySelector<HTMLElement>(`[data-toggle-for="${c.id}"]`)?.focus();
      });
      tb.dataset.toggleFor = String(c.id);
      row.append(tb);
    } else {
      row.append(h('span', { class: 'ew-tree-spacer', 'aria-hidden': 'true' }));
    }
    row.append(h('a', { href: `/c/${c.id}`, 'aria-current': c.id === current ? 'page' : undefined },
      h('span', { class: 'ew-tree-num', 'aria-hidden': 'true' }, c.number), ' ', title));
    li.append(row);
    if (c.has_children && isOpen) li.append(await renderLevel(c.id, current));
    ul.append(li);
  }
  return ul;
}

export async function categoryTree(): Promise<HTMLElement> {
  for (const id of ctx.path.slice(0, -1)) expanded.add(id);
  const sp = currentSpace?.own_tree ? currentSpace : null;
  if (sp) return spaceTree(sp);
  const nav = h('nav', { class: 'ew-tree', 'aria-label': t('tree.label') }, h('h2', { class: 'ew-tree-title' }, t('tree.title')));
  try {
    const level = await renderLevel(0, ctx.categoryId);
    if (!level.children.length) nav.append(h('p', { class: 'ew-muted' }, t('tree.empty')));
    else nav.append(level);
  } catch (e) {
    nav.append(h('p', { role: 'alert' }, errorText(e)));
  }
  return nav;
}

/** Navigation of a space with its own tree: its name, shortcuts and categories. */
async function spaceTree(sp: SpaceInfo): Promise<HTMLElement> {
  // the own navigation may start at a subcategory (settings of every category)
  const root = sp.tree_root || sp.id;
  let titles = sp.titles;
  if (root !== sp.id) {
    try { titles = (await api.get<{ category: { titles: Record<string, string> } }>(`categories/${root}`)).category.titles; } catch { /* the space name */ }
  }
  const title = pick(titles, state.lang, state.site.default_language);
  const headId = uid('space');
  const nav = h('nav', { class: 'ew-tree ew-space-nav', 'aria-labelledby': headId },
    h('h2', { class: 'ew-tree-title', id: headId }, h('a', { href: `/c/${root}`, 'aria-current': ctx.categoryId === root ? 'page' : undefined },
      sp.logo ? h('img', { class: 'ew-space-logo', src: sp.logo, alt: '' }) : null, title)));
  if (sp.shortcuts.length) {
    nav.append(h('ul', { class: 'ew-space-links', 'aria-label': t('space.shortcuts') }, ...sp.shortcuts.map((l) => {
      const ext = /^https?:/.test(l.url);
      return h('li', null, h('a', { href: l.url, rel: ext ? 'noopener noreferrer external' : undefined }, pick(l.label, state.lang, state.site.default_language)));
    })));
  }
  try {
    const level = await renderLevel(root, ctx.categoryId);
    if (level.children.length) nav.append(level);
  } catch (e) {
    nav.append(h('p', { role: 'alert' }, errorText(e)));
  }
  // the way out of the own navigation: the start page of the wiki
  nav.append(h('p', { class: 'ew-space-all' }, h('a', { href: '/' }, t('nav.home'))));
  return nav;
}

// ---------------------------------------------------------------- breadcrumbs

export function breadcrumbs(items: { title: string; href?: string }[]): HTMLElement {
  return h('nav', { class: 'ew-breadcrumbs', 'aria-label': t('nav.breadcrumbs') },
    h('ol', null, ...items.map((it, i) => h('li', null,
      it.href && i < items.length - 1 ? h('a', { href: it.href }, it.title) : h('span', { 'aria-current': 'page' }, it.title)))));
}

// ---------------------------------------------------------------- category picker

export interface TreeNode { id: number; parent_id: number | null; depth: number; titles: Record<string, string>; permissions: string[] }

/** A select listing categories where the user has perm (with "top level" for admins). */
export async function categoryPicker(perm: string, selected: number, opts: { allowRoot?: 'create' | 'arrange'; exclude?: number } = {}): Promise<HTMLSelectElement> {
  const nodes = await api.get<TreeNode[]>('categories/tree');
  const sel = h('select', { class: 'ew-input' });
  // the top level: creating there needs core.categories.create_top, moving
  // or copying there core.categories.arrange_top (both in the category administrator)
  if (opts.allowRoot && hasPerm(opts.allowRoot === 'create' ? 'core.categories.create_top' : 'core.categories.arrange_top')) sel.append(h('option', { value: '0', selected: selected === 0 }, t('category.top_level')));
  let skipDepth = 0;
  for (const n of nodes) {
    if (skipDepth && n.depth > skipDepth) continue;
    skipDepth = 0;
    if (opts.exclude && n.id === opts.exclude) {
      skipDepth = n.depth;
      continue;
    }
    const ok = isAdmin() || n.permissions.includes(perm);
    sel.append(h('option', { value: String(n.id), selected: n.id === selected, disabled: !ok },
      `${'— '.repeat(n.depth - 1)}${pick(n.titles, state.lang, state.site.default_language)}`));
  }
  return sel;
}

/** canOpenAdmin reports whether the user may open any administration page. */
export function canOpenAdmin(): boolean {
  if (!state.user) return false;
  return isAdmin() || state.managesCategories || (state.user.permissions ?? []).some((k) => !['core.share.use', 'core.mentions.use'].includes(k));
}
