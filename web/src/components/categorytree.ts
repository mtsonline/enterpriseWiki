// The tree of the category pickers (decision of the project owner of
// 26.12.2026): a dialog with the categories as a tree after the ARIA
// pattern "Tree View". Each level is read from the server when it is
// opened, page by page, so every category of a level can be reached
// however large the level is: the end of a loaded page is never the end of
// the list. A search in the titles shows the matches with the way to each,
// page by page as well. Keyboard: arrows, Home, End, typing a letter,
// Enter chooses; mouse: a large area to open and close a level, a click on
// a title selects it, a double click chooses it.
import { api, qs } from '../core/api';
import { h, uid } from '../core/dom';
import { pick, t } from '../core/i18n';
import { isAdmin, state } from '../core/state';
import { button, openDialog, textInput } from './ui';
import type { TreeNode } from './widgets';

/** A category as the picker answers it. */
export interface PickerNode extends TreeNode { has_children?: boolean; hidden?: boolean }

/** One answer of GET categories/picker (a level, a way or a search page). */
export interface PickerPage { nodes: PickerNode[]; complete?: boolean; more?: boolean; next?: number; matches?: number[] }

const L = () => state.lang;
const D = () => state.site.default_language;
export const categoryTitle = (n: { titles: Record<string, string> }): string => pick(n.titles, L(), D());

/** The way to a category (it and the categories above it); empty if not visible. */
export async function categoryPath(id: number): Promise<PickerNode[]> {
  if (!id) return [];
  const res = await api.get<PickerPage>(`categories/picker${qs({ path: id })}`);
  return res.nodes;
}

/** Options of the dialog. */
export interface TreeOptions {
  title: string;
  /** the category chosen so far (0: none) */
  selected: number;
  /** the permission needed to choose a category (administrators may choose every one) */
  perm: string;
  /** an entry for "no category" (value 0) on top */
  noneLabel?: string;
  /** a category left out with everything below it */
  exclude?: number;
}

/** A level of the tree as far as it is loaded. */
interface Level { items: Item[]; more: boolean; next: number; loading?: Promise<void> }

/** An entry of the tree: a category, "no category" or "load more". */
interface Item {
  kind: 'category' | 'none' | 'more';
  node?: PickerNode;
  depth: number;
  parent: number; // the category of the level (0: the top level)
  li: HTMLLIElement;
  expanded?: boolean;
  children?: Level;
}

// the most pages read while opening the way to the chosen category before
// it is shown at the top of its level (the rest of the level still comes)
const maxPathPages = 20;

/**
 * Opens the dialog and resolves with the chosen category (0 for "no
 * category"), or null when the dialog is closed without a choice.
 */
export function chooseCategory(o: TreeOptions): Promise<number | null> {
  return new Promise((resolve) => {
    let result: number | null = null;
    const treeId = uid('cattree');
    const status = h('p', { class: 'sr-only', role: 'status', 'aria-live': 'polite' });
    const help = h('p', { class: 'ew-help', id: uid('cattreehelp') }, t('cattree.help'));
    const search = textInput({ type: 'search', placeholder: t('cattree.search_placeholder') });
    search.setAttribute('aria-label', t('cattree.search'));
    search.setAttribute('aria-controls', treeId);
    const tree = h('ul', { class: 'ew-cattree', role: 'tree', id: treeId, 'aria-label': o.title, 'aria-describedby': help.id }) as HTMLUListElement;
    const empty = h('p', { class: 'ew-help', hidden: true }, t('cattree.no_results'));
    const chooseBtn = button(t('cattree.choose'), () => choose(current), { variant: 'primary' });
    const d = openDialog(o.title, h('div', { class: 'ew-cattree-wrap' }, search, help, tree, empty, status),
      [button(t('common.cancel'), () => d.close()), chooseBtn],
      { wide: true, onClose: () => resolve(result) });
    d.dialog.classList.add('ew-cattree-dialog');

    const allowed = (n: PickerNode) => isAdmin() || n.permissions.includes(o.perm);
    let items: Item[] = []; // the visible entries in order
    let current: Item | null = null; // the entry with the focus (and selected)
    let mode: 'tree' | 'search' = 'tree';
    const top: Level = { items: [], more: false, next: 0 };

    // ---- drawing -------------------------------------------------------
    const entry = (kind: Item['kind'], depth: number, parent: number, node?: PickerNode): Item => {
      const li = h('li', { role: 'treeitem', tabindex: '-1', class: ['ew-cattree-item', `ew-cattree-${kind}`], 'aria-level': String(depth) }) as HTMLLIElement;
      const it: Item = { kind, node, depth, parent, li };
      li.style.setProperty('--depth', String(depth - 1));
      const twisty = h('span', { class: 'ew-cattree-twisty', 'aria-hidden': 'true' });
      const label = h('span', { class: 'ew-cattree-label' });
      if (kind === 'category' && node) {
        label.textContent = categoryTitle(node);
        if (node.hidden) label.append(h('span', { class: 'ew-cattree-note' }, ` (${t('cattree.hidden')})`));
        if (!allowed(node)) li.setAttribute('aria-disabled', 'true');
        if (node.has_children) {
          li.setAttribute('aria-expanded', 'false');
          // the whole area left of the title opens and closes the level
          twisty.addEventListener('click', (ev) => { ev.stopPropagation(); focus(it); void toggle(it); });
        }
      } else if (kind === 'none') {
        label.textContent = o.noneLabel ?? '';
      } else {
        label.textContent = t('cattree.more');
      }
      li.append(h('span', { class: 'ew-cattree-row' }, twisty, label));
      li.addEventListener('click', (ev) => { ev.stopPropagation(); focus(it); if (kind === 'more') void loadMore(it); });
      li.addEventListener('dblclick', (ev) => { ev.stopPropagation(); if (kind !== 'more') choose(it); });
      return it;
    };

    // draws the visible entries (a level shows its children when open)
    const draw = () => {
      const out: Item[] = [];
      const walk = (lv: Level) => {
        for (const it of lv.items) {
          out.push(it);
          if (it.expanded && it.children) walk(it.children);
        }
      };
      walk(top);
      items = out;
      // drawing anew takes the entries out of the page for a moment: the
      // focus stays where it was
      const hadFocus = tree.contains(document.activeElement);
      tree.replaceChildren(...out.map((x) => x.li));
      // set size and position within each level (unknown while a level has more)
      const sizes = new Map<Level, number>();
      const count = (lv: Level) => { sizes.set(lv, lv.items.filter((x) => x.kind !== 'more').length); for (const it of lv.items) if (it.children) count(it.children); };
      count(top);
      const place = (lv: Level) => {
        let i = 0;
        for (const it of lv.items) {
          if (it.kind === 'more') continue;
          it.li.setAttribute('aria-posinset', String(++i));
          it.li.setAttribute('aria-setsize', lv.more ? '-1' : String(sizes.get(lv)));
          if (it.children) place(it.children);
        }
      };
      place(top);
      empty.hidden = out.length > 0;
      if (current && !out.includes(current)) current = null;
      if (!current && out.length) select(out[0], false);
      else if (current) select(current, false);
      if (hadFocus) (current?.li ?? search).focus({ preventScroll: true });
    };

    const select = (it: Item, move = true) => {
      for (const x of items) {
        x.li.tabIndex = -1;
        x.li.removeAttribute('aria-selected');
      }
      current = it;
      it.li.tabIndex = 0;
      if (it.kind !== 'more') it.li.setAttribute('aria-selected', 'true');
      chooseBtn.disabled = !choosable(it);
      if (move) {
        it.li.focus();
        it.li.scrollIntoView({ block: 'nearest' });
      }
    };
    const focus = (it: Item) => select(it, true);
    const choosable = (it: Item | null) => !!it && (it.kind === 'none' || (it.kind === 'category' && !!it.node && allowed(it.node)));
    const choose = (it: Item | null) => {
      if (!choosable(it)) return;
      result = it!.kind === 'none' ? 0 : it!.node!.id;
      d.close();
    };

    // ---- loading -------------------------------------------------------
    const level = async (lv: Level, parent: number, depth: number, after = 0) => {
      const res = await api.get<PickerPage>(`categories/picker${qs({ parent, after: after || undefined })}`);
      lv.items = lv.items.filter((x) => x.kind !== 'more');
      const have = new Set(lv.items.map((x) => x.node?.id));
      for (const n of res.nodes) {
        if (have.has(n.id) || n.id === o.exclude) continue; // shown already (the way to the chosen one) or left out
        lv.items.push(entry('category', depth, parent, n));
      }
      lv.more = !!res.more;
      lv.next = res.next ?? 0;
      if (lv.more) lv.items.push(entry('more', depth, parent));
    };

    // the next page of a level; the focus goes to the first new entry
    const loadMore = async (it: Item) => {
      const lv = it.parent ? items.find((x) => x.node?.id === it.parent)?.children : (mode === 'search' ? searchLevel : top);
      if (!lv || lv.loading) return;
      const before = lv.items.filter((x) => x.kind !== 'more').length;
      lv.loading = mode === 'search' ? searchPage(lv, lv.next) : level(lv, it.parent, it.depth, lv.next);
      try { await lv.loading; } finally { lv.loading = undefined; }
      if (mode === 'search') top.items = searchLevel.items; // the page replaced the list
      draw();
      const added = lv.items.filter((x) => x.kind !== 'more').length - before;
      status.textContent = t('cattree.loaded', { n: added });
      const first = lv.items.filter((x) => x.kind !== 'more')[before];
      if (first) focus(first);
    };

    const toggle = async (it: Item, open = !it.expanded) => {
      if (it.kind !== 'category' || !it.node?.has_children) return;
      if (open && !it.children) {
        it.children = { items: [], more: false, next: 0 };
        it.li.setAttribute('aria-busy', 'true');
        try { await level(it.children, it.node.id, it.depth + 1); } finally { it.li.removeAttribute('aria-busy'); }
      }
      it.expanded = open;
      it.li.setAttribute('aria-expanded', String(open));
      draw();
    };

    // opens the way to the chosen category and selects it
    const openPath = async (id: number) => {
      const path = await categoryPath(id);
      let lv = top;
      let found: Item | undefined;
      for (const [i, n] of path.entries()) {
        let pages = 0;
        while (!(found = lv.items.find((x) => x.node?.id === n.id)) && lv.more && pages++ < maxPathPages) {
          await level(lv, n.parent_id ?? 0, i + 1, lv.next);
        }
        if (!found) {
          // far down a very large level: shown first, the rest still comes
          found = entry('category', i + 1, n.parent_id ?? 0, n);
          lv.items.unshift(found);
        }
        if (i < path.length - 1) {
          await toggle(found, true);
          lv = found.children!;
        }
      }
      draw();
      if (found) select(found, false);
    };

    // ---- search --------------------------------------------------------
    const searchLevel: Level = { items: [], more: false, next: 0 };
    const searchPage = async (lv: Level, after: number) => {
      const res = await api.get<PickerPage>(`categories/picker${qs({ q: search.value.trim(), after: after || undefined })}`);
      lv.items = lv.items.filter((x) => x.kind !== 'more');
      const byId = new Map(res.nodes.map((n) => [n.id, n]));
      const have = new Set(lv.items.map((x) => x.node?.id));
      for (const id of res.matches ?? []) {
        const n = byId.get(id);
        if (!n || have.has(n.id)) continue;
        if (o.exclude && wayOf(n, byId).some((x) => x.id === o.exclude)) continue;
        const it = entry('category', 1, 0, { ...n, has_children: false });
        // the way to the match, so equal titles can be told apart
        const way = wayOf(n, byId).slice(0, -1).map(categoryTitle);
        if (way.length) it.li.querySelector('.ew-cattree-label')!.append(h('span', { class: 'ew-cattree-way' }, ` – ${way.join(' › ')}`));
        lv.items.push(it);
      }
      lv.more = !!res.more;
      lv.next = res.next ?? 0;
      if (lv.more) lv.items.push(entry('more', 1, 0));
    };
    const wayOf = (n: PickerNode, byId: Map<number, PickerNode>) => {
      const out: PickerNode[] = [];
      for (let x: PickerNode | undefined = n; x; x = x.parent_id ? byId.get(x.parent_id) : undefined) out.unshift(x);
      return out;
    };
    let asked = 0;
    let timer = 0;
    let treeItems: Item[] = [];
    search.addEventListener('input', () => {
      clearTimeout(timer);
      timer = window.setTimeout(() => void runSearch(), 250);
    });
    const runSearch = async () => {
      const mine = ++asked;
      if (search.value.trim().length < 2) {
        if (mode === 'search') {
          mode = 'tree';
          top.items = treeItems;
          draw();
        }
        return;
      }
      const lv: Level = { items: [], more: false, next: 0 };
      await searchPage(lv, 0);
      if (mine !== asked) return; // a newer search is under way
      if (mode === 'tree') treeItems = top.items;
      mode = 'search';
      searchLevel.items = lv.items;
      searchLevel.more = lv.more;
      searchLevel.next = lv.next;
      top.items = searchLevel.items;
      current = null;
      draw();
      const n = lv.items.filter((x) => x.kind !== 'more').length;
      status.textContent = n ? t(lv.more ? 'cattree.found_more' : 'cattree.found', { n }) : t('cattree.no_results');
    };

    // ---- keyboard (ARIA Tree View) -------------------------------------
    tree.addEventListener('keydown', (ev) => {
      if (!current) return;
      const i = items.indexOf(current);
      const it = current;
      const go = (x: Item | undefined) => { if (x) { ev.preventDefault(); focus(x); if (x.kind === 'more') void loadMore(x); } };
      switch (ev.key) {
        case 'ArrowDown': go(items[i + 1]); break;
        case 'ArrowUp': go(items[i - 1]); break;
        case 'Home': go(items[0]); break;
        case 'End': go(items[items.length - 1]); break;
        case 'ArrowRight':
          ev.preventDefault();
          if (it.node?.has_children && !it.expanded) void toggle(it, true);
          else if (it.expanded && it.children?.items[0]) focus(it.children.items[0]);
          break;
        case 'ArrowLeft':
          ev.preventDefault();
          if (it.expanded) void toggle(it, false);
          else if (it.parent) { const p = items.find((x) => x.node?.id === it.parent); if (p) focus(p); }
          break;
        case 'Enter':
          ev.preventDefault();
          if (it.kind === 'more') void loadMore(it);
          else choose(it);
          break;
        case ' ':
          ev.preventDefault();
          if (it.kind === 'more') void loadMore(it);
          break;
        default:
          // typing a letter goes to the next visible entry starting with it
          if (ev.key.length === 1 && !ev.ctrlKey && !ev.metaKey && !ev.altKey) {
            const k = ev.key.toLocaleLowerCase();
            const order = [...items.slice(i + 1), ...items.slice(0, i + 1)];
            const x = order.find((y) => y.kind === 'category' && categoryTitle(y.node!).toLocaleLowerCase().startsWith(k));
            if (x) { ev.preventDefault(); focus(x); }
          }
      }
    });
    // from the search field the arrow down goes into the tree
    search.addEventListener('keydown', (ev) => {
      if (ev.key === 'ArrowDown' && items.length) { ev.preventDefault(); focus(current ?? items[0]); }
    });

    // ---- start -----------------------------------------------------------
    void (async () => {
      tree.setAttribute('aria-busy', 'true');
      try {
        await level(top, 0, 1);
        if (o.noneLabel !== undefined) top.items.unshift(entry('none', 1, 0));
        if (o.selected) await openPath(o.selected);
        draw();
        const sel = o.selected ? items.find((x) => x.node?.id === o.selected) : items.find((x) => x.kind === 'none');
        if (sel) select(sel, false);
      } finally {
        tree.removeAttribute('aria-busy');
      }
    })();
  });
}
