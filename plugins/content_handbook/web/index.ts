// The handbook (content.handbook): its editor (intro, sources, title page),
// the table of contents on its title page, and in the handbook the chapter
// shown in its place (the original, with its actions), the navigation and
// the way to the previous and next chapter as parts of the page. Everything
// is loaded with the permissions of the reader.
import {
  api, button, categorySelect, checkbox, elementSelect, field, h, mount, qs, registerEditor, registerShownPage, registerSlot, registerWidget, select, state, t, textArea,
  type EditorInstance, type ElementView, type PageContext,
} from '@ewiki/coreplugin';
import './style.css';

const TYPE = 'content.handbook';
const L = () => state.lang;
const BASE = 'x/content.handbook';

interface Chapter { id?: number; title: string; level: number; section?: boolean }
interface Contents { id: number; title: string; cover: boolean; chapters: Chapter[]; more?: boolean }

/** The table of contents of a handbook, once per page and language. */
const loaded = new Map<string, Promise<Contents>>();
function contents(id: number): Promise<Contents> {
  const key = `${id}|${L()}`;
  let c = loaded.get(key);
  if (!c) {
    c = api.get<Contents>(`${BASE}/elements/${id}/chapters${qs({ lang: L() })}`);
    c.catch(() => loaded.delete(key));
    loaded.set(key, c);
  }
  return c;
}

const chapterHref = (book: number, ch: number) => `/e/${book}?chapter=${ch}`;
const pages = (c: Contents) => c.chapters.filter((x): x is Chapter & { id: number } => !x.section && !!x.id);

/** The table of contents as a list (on the title page, and as navigation). */
function toc(c: Contents, current = 0): HTMLElement {
  return h('ol', { class: 'ewhb-toc' }, ...c.chapters.map((x) => h('li', { class: ['ewhb-item', `ewhb-level-${Math.min(x.level, 4)}`, x.section && 'ewhb-section'] },
    x.section || !x.id ? h('span', { class: 'ewhb-heading' }, x.title)
      : h('a', { href: chapterHref(c.id, x.id), 'aria-current': x.id === current ? 'page' : undefined }, x.title))));
}

/** The title page: its table of contents (the intro is the content above). */
async function widget(root: HTMLElement): Promise<void> {
  const id = Number(root.dataset.element);
  if (!id) return;
  let c: Contents;
  try { c = await contents(id); } catch { return; }
  const hid = `ewhb-${id}-toc`;
  mount(root, c.chapters.length
    ? h('section', { class: 'ewhb-contents', 'aria-labelledby': hid }, h('h2', { id: hid }, t('content.handbook.contents')), toc(c),
      c.more ? h('p', { class: 'ew-help' }, t('content.handbook.more')) : null)
    : h('p', { class: 'ew-muted' }, t('content.handbook.empty')));
}

/** The handbook of the page shown (itself on its title page, or the
 * handbook whose chapter is shown) and the chapter (0: the title page). */
function where(c?: PageContext): { book: number; chapter: number } | null {
  if (c?.ref?.type === TYPE) return { book: c.ref.id, chapter: c.view?.id ?? 0 };
  if (c?.view?.type === TYPE) return { book: c.view.id, chapter: 0 };
  return null;
}

/** The navigation: the chapters, the current one marked; the handbook's
 * title leads to its title page (if it has one). */
async function nav(c?: PageContext): Promise<HTMLElement | null> {
  const w = where(c);
  if (!w) return null;
  let ct: Contents;
  try { ct = await contents(w.book); } catch { return null; }
  if (!ct.chapters.length) return null;
  const hid = `ewhb-nav-${w.book}`;
  return h('nav', { class: 'ewhb-nav', 'aria-labelledby': hid },
    h('p', { class: 'ewhb-nav-title', id: hid }, ct.cover
      ? h('a', { href: `/e/${w.book}`, 'aria-current': w.chapter === 0 ? 'page' : undefined }, ct.title) : ct.title),
    toc(ct, w.chapter));
}

/** Previous and next chapter (the title page before the first chapter when
 * the handbook has one). */
async function pager(c?: PageContext): Promise<HTMLElement | null> {
  const w = where(c);
  if (!w) return null;
  let ct: Contents;
  try { ct = await contents(w.book); } catch { return null; }
  const list = pages(ct);
  interface Step { href: string; title: string }
  let prev: Step | undefined;
  let next: Step | undefined;
  const step = (x?: Chapter & { id: number }): Step | undefined => (x ? { href: chapterHref(w.book, x.id), title: x.title } : undefined);
  if (w.chapter === 0) {
    next = step(list[0]);
  } else {
    const i = list.findIndex((x) => x.id === w.chapter);
    if (i < 0) return null;
    prev = i === 0 ? (ct.cover ? { href: `/e/${w.book}`, title: ct.title } : undefined) : step(list[i - 1]);
    next = step(list[i + 1]);
  }
  if (!prev && !next) return null;
  const link = (x: Step, rel: 'prev' | 'next') => h('a', { class: `ew-pagenav-link ew-pagenav-${rel}`, href: x.href, rel },
    h('span', { class: 'ew-pagenav-label' }, t(rel === 'prev' ? 'content.handbook.prev' : 'content.handbook.next')), h('span', { class: 'ew-pagenav-title' }, x.title));
  return h('nav', { class: 'ew-pagenav', 'aria-label': t('content.handbook.pager') },
    prev ? link(prev, 'prev') : h('span'), next ? link(next, 'next') : h('span'));
}

/** A chapter in the place of the handbook (?chapter=ID): the original page,
 * loaded only when it is one of its chapters for the reader; without a
 * title page the handbook opens its first chapter. */
async function shownChapter(el: ElementView, query: URLSearchParams): Promise<{ view: ElementView; trail: { title: string; href: string } } | null> {
  let ch = Number(query.get('chapter')) || 0;
  if (!ch) {
    let ct: Contents;
    try { ct = await contents(el.id); } catch { return null; }
    if (ct.cover) return null;
    ch = pages(ct)[0]?.id ?? 0;
    if (!ch) return null;
    const q = new URLSearchParams(location.search);
    q.set('chapter', String(ch));
    history.replaceState(history.state, '', `${location.pathname}?${q}${location.hash}`);
  }
  const view = await api.get<ElementView>(`${BASE}/elements/${el.id}/chapters/${ch}${qs({ lang: L() })}`);
  return { view, trail: { title: el.title, href: `/e/${el.id}` } };
}

interface Source { kind: 'category' | 'page'; id: number; subcategories?: boolean }
interface Body { intro: { format: string; source: string }; sources: Source[]; cover?: boolean }

/** The editor: the sources in their order (categories with or without
 * their subcategories, single pages), the title page and its intro. */
function createEditor(container: HTMLElement, raw: unknown): EditorInstance {
  const b = (raw ?? {}) as Partial<Body>;
  const sources: Source[] = [...(b.sources ?? [{ kind: 'category', id: 0, subcategories: true }])];
  const list = h('ol', { class: 'ewhb-sources' });
  const status = h('p', { class: 'sr-only', 'aria-live': 'polite' });
  const draw = () => {
    list.replaceChildren(...sources.map((s, i) => {
      const item = h('li', { class: 'ewhb-source' });
      const label = `${t(s.kind === 'page' ? 'content.handbook.source_page' : 'content.handbook.source_category')} ${i + 1}`;
      const pickBox = h('div');
      if (s.kind === 'category') {
        void categorySelect({ selected: s.id, perm: 'view', noneLabel: t('content.handbook.own_category'), onChange: (v: number) => { s.id = v; } })
          .then((cs) => pickBox.append(cs.field(label)));
        const subs = checkbox(t('content.handbook.with_subcategories'), !!s.subcategories);
        subs.input.addEventListener('change', () => { s.subcategories = subs.input.checked; });
        item.append(pickBox, subs.el);
      } else {
        void elementSelect({ selected: s.id, onChange: (v: number) => { s.id = v; } }).then((es) => pickBox.append(h('fieldset', null, h('legend', null, label), es.el)));
        item.append(pickBox);
      }
      const move = (d: number) => {
        const j = i + d;
        if (j < 0 || j >= sources.length) return;
        [sources[i], sources[j]] = [sources[j], sources[i]];
        draw();
        status.textContent = label;
      };
      item.append(h('div', { class: 'ew-actions', role: 'group', 'aria-label': label },
        i > 0 ? button(t('content.handbook.up'), () => move(-1), { variant: 'secondary' }) : null,
        i < sources.length - 1 ? button(t('content.handbook.down'), () => move(1), { variant: 'secondary' }) : null,
        sources.length > 1 ? button(t('content.handbook.remove'), () => { sources.splice(i, 1); draw(); }, { variant: 'secondary' }) : null));
      return item;
    }));
  };
  draw();
  const cover = checkbox(t('content.handbook.with_cover'), !!b.cover, { help: t('content.handbook.with_cover_help') });
  const fmt = select([{ value: 'markdown', label: 'Markdown' }, { value: 'html', label: 'HTML' }], b.intro?.format ?? 'markdown');
  const intro = textArea({ value: b.intro?.source ?? '', rows: 4 });
  mount(container, h('div', { class: 'ewo-editor' },
    h('fieldset', null, h('legend', null, t('content.handbook.sources')), h('p', { class: 'ew-help' }, t('content.handbook.sources_help')), list, status,
      h('div', { class: 'ew-actions' },
        button(t('content.handbook.add_category'), () => { sources.push({ kind: 'category', id: 0, subcategories: true }); draw(); }, { variant: 'secondary' }),
        button(t('content.handbook.add_page'), () => { sources.push({ kind: 'page', id: 0 }); draw(); }, { variant: 'secondary' }))),
    h('fieldset', null, h('legend', null, t('content.handbook.cover')), cover.el,
      field(t('content.handbook.format'), fmt), field(t('content.handbook.intro'), intro))));
  return {
    getBody: () => ({ intro: { format: fmt.value, source: intro.value }, sources: sources.map((s) => ({ ...s })), cover: cover.input.checked }),
  };
}

export function register(): void {
  registerEditor(TYPE, createEditor);
  registerWidget('handbook', (root) => widget(root));
  registerShownPage(TYPE, shownChapter);
  // the parts of the handbook: on its pages (title page and chapters) only
  registerSlot({ id: 'content.handbook.nav', kind: 'element', position: 'element-aside', order: 5, label: () => t('content.handbook.block_nav'), render: (_p, _k, c) => nav(c) });
  registerSlot({ id: 'content.handbook.pager', kind: 'element', position: 'element-footer', order: 5, label: () => t('content.handbook.block_pager'), render: (_p, _k, c) => pager(c) });
}
