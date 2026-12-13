// Minimal History API router with focus management for screen readers.
import { announce } from './announce';
import { mount } from './dom';

export interface RouteCtx {
  params: Record<string, string>;
  query: URLSearchParams;
  path: string;
  main: HTMLElement;
}

export type View = (ctx: RouteCtx) => Promise<void> | void;

interface Route {
  re: RegExp;
  keys: string[];
  view: View;
}

const routes: Route[] = [];
let mainEl: HTMLElement | null = null;
let notFound: View | null = null;
let afterNavigate: (() => void) | null = null;
let beforeRender: (() => void) | null = null;
let beforeMount: ((view: HTMLElement) => Promise<void>) | null = null;
let renderSeq = 0;
let first = true;

/** Registers a route; ":name" segments become params. Later routes win. */
export function route(pattern: string, view: View): void {
  const keys: string[] = [];
  const re = new RegExp('^' + pattern.replace(/\/:([a-zA-Z_]+)/g, (_, k) => { keys.push(k); return '/([^/]+)'; }) + '/?$');
  routes.unshift({ re, keys, view });
}

export function setNotFound(v: View): void { notFound = v; }
export function onNavigate(fn: () => void): void { afterNavigate = fn; }
/** Runs after a view is built and before it goes into the page (the
 * positions of the page are filled then, so nothing moves afterwards). */
export function onBeforeMount(fn: (view: HTMLElement) => Promise<void>): void { beforeMount = fn; }

let beforeShow: (() => Promise<void>) | null = null;
/**
 * onBeforeShow runs after a view is built and before it is shown: what the
 * frame of the page needs for it (the settings of its template) arrives
 * first, so the page is not drawn a second time while somebody types.
 */
export function onBeforeShow(fn: () => Promise<void>): void { beforeShow = fn; }

/**
 * Navigates to url (same origin). A page with unsaved changes asks first
 * (guardLeave); force: the page saved or dropped its changes itself.
 */
export function navigate(url: string, opts: { replace?: boolean; force?: boolean } = {}): void {
  const g = leave;
  if (!opts.force && g && safe(g.dirty)) {
    void g.ask().then((ok) => {
      if (!ok) return;
      if (leave === g) leave = null;
      go(url, opts);
    });
    return;
  }
  go(url, opts);
}

function go(url: string, opts: { replace?: boolean }): void {
  if (opts.replace) history.replaceState(null, '', url);
  else history.pushState(null, '', url);
  void render();
}

// the window title: the main heading of the page, the part of it shown (a
// tab) and the name of the site (WCAG 2.4.2: every view has its own title)
let headTitle = '';
let partTitle = '';
function setTitle(): void {
  const site = document.documentElement.dataset.site ?? '';
  document.title = [partTitle, headTitle, site].filter(Boolean).join(' – ');
}

/** Names the part of the page shown in the window title, e.g. the tab
 * chosen; null for the page as a whole. Ends with the next page. */
export function pageTitlePart(part: string | null): void {
  partTitle = part ?? '';
  if (headTitle) setTitle();
}

/** Re-renders the current route (e.g. after a language or login change). */
export function rerender(): Promise<void> {
  return render(true);
}

// the page asks before it is left (unsaved changes): links, back and forward
let leave: { dirty: () => boolean; ask: () => Promise<boolean> } | null = null;
let shownURL = '';

/**
 * Guards the current page: while dirty() is true, following a link of the
 * wiki or going back asks with ask() (true: leave), and closing or
 * reloading the tab asks with the browser's own question. Ends when the
 * next page is rendered.
 */
export function guardLeave(dirty: () => boolean, ask: () => Promise<boolean>): void {
  const g = { dirty, ask };
  leave = g;
  const unload = (e: BeforeUnloadEvent) => {
    if (leave !== g || !safe(dirty)) return;
    e.preventDefault();
    e.returnValue = ''; // older browsers need it to ask
  };
  window.addEventListener('beforeunload', unload);
  onLeave(() => {
    if (leave === g) leave = null;
    window.removeEventListener('beforeunload', unload);
  });
}

const safe = (f: () => boolean) => { try { return f(); } catch { return true; } };

/** A jump inside the page shown (#name): the browser scrolls there itself;
 * the page is not drawn anew (it keeps its state and the focus). A target
 * inside closed details (an expandable section, a question of a FAQ) is
 * opened; other parts (tabs) listen to hashchange. */
function jumpInPage(): void {
  shownURL = location.pathname + location.search + location.hash;
  let target: HTMLElement | null = null;
  try { target = location.hash.length > 1 ? document.getElementById(decodeURIComponent(location.hash.slice(1))) : null; } catch { target = null; }
  if (!target) return;
  let opened = false;
  for (let el: HTMLElement | null = target; el; el = el.parentElement) {
    if (el instanceof HTMLDetailsElement && !el.open) { el.open = true; opened = true; }
  }
  if (opened) target.scrollIntoView({ block: 'start' });
}

/** Starts the router; main is the element views render into. */
export function start(main: HTMLElement): void {
  mainEl = main;
  // pages change their own address without a new page (a nicer address, a
  // page of a list, an open question): that address is the page shown, so a
  // later jump inside the page (#heading) is not taken for a new page
  const replace = history.replaceState.bind(history);
  history.replaceState = (data: unknown, unused: string, url?: string | URL | null) => {
    replace(data, unused, url);
    shownURL = location.pathname + location.search + location.hash;
  };
  window.addEventListener('popstate', () => {
    const g = leave;
    const to = location.pathname + location.search + location.hash;
    // a jump inside the page (#heading, a table of contents, a skip link)
    // keeps it as it is, guarded or not
    if (to.split('#')[0] === shownURL.split('#')[0]) { jumpInPage(); return; }
    if (g && safe(g.dirty)) {
      // back or forward: stay on the page until the user decided
      history.pushState(null, '', shownURL);
      void g.ask().then((ok) => { if (ok) { leave = null; go(to, {}); } });
      return;
    }
    void render();
  });
  document.addEventListener('click', (ev) => {
    if (ev.defaultPrevented || ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) return;
    const a = (ev.target as Element | null)?.closest?.('a');
    if (!a || a.target || a.hasAttribute('download') || a.getAttribute('rel')?.includes('external')) return;
    const href = a.getAttribute('href');
    if (!href || href.startsWith('#') || href.startsWith('mailto:')) return;
    const u = new URL(a.href, location.href);
    if (u.origin !== location.origin || u.pathname.startsWith('/api/')) return;
    // the same page with a #name: a jump inside it, done by the browser
    if (u.hash && u.pathname === location.pathname && u.search === location.search) return;
    ev.preventDefault();
    navigate(u.pathname + u.search + u.hash);
  });
  void render();
}

export function setMain(main: HTMLElement): void { mainEl = main; }

/** Runs before a page is rendered (e.g. to reset page context). */
export function onBeforeRender(fn: () => void): void { beforeRender = fn; }

let leaving: (() => void)[] = [];

/**
 * Registers clean-up work of the current page (e.g. cancelling a pending
 * passkey request); it runs once, before the next page is rendered.
 */
export function onLeave(fn: () => void): void { leaving.push(fn); }

/**
 * Puts the new view into the page while it is finished, invisible and out of
 * the flow (over the view shown so far, which stays until then): its widgets
 * see it in the document, and its blocks, editor and fonts arrive before
 * anybody sees it, so nothing moves afterwards.
 */
async function buildHidden(main: HTMLElement, view: HTMLElement, hook: (view: HTMLElement) => Promise<void>): Promise<void> {
  const cs = getComputedStyle(main);
  const px = (v: string) => parseFloat(v) || 0;
  const mainPos = main.style.position;
  if (cs.position === 'static') main.style.position = 'relative';
  const before = view.style.cssText;
  Object.assign(view.style, {
    position: 'absolute', visibility: 'hidden', pointerEvents: 'none',
    top: `${px(cs.paddingTop)}px`, left: `${px(cs.paddingLeft)}px`,
    width: `${main.clientWidth - px(cs.paddingLeft) - px(cs.paddingRight)}px`,
  });
  main.append(view);
  try {
    await hook(view);
  } finally {
    view.style.cssText = before;
    main.style.position = mainPos;
  }
}

async function render(keepFocus = false): Promise<void> {
  if (!mainEl) return;
  const seq = ++renderSeq;
  // feed links (<link rel="alternate">) belong to the page that added them
  document.querySelectorAll('link[data-ew-feed]').forEach((l) => l.remove());
  const path = location.pathname;
  shownURL = location.pathname + location.search + location.hash;
  const query = new URLSearchParams(location.search);
  let view: View | null = notFound;
  let params: Record<string, string> = {};
  for (const r of routes) {
    const m = r.re.exec(path);
    if (m) {
      view = r.view;
      params = Object.fromEntries(r.keys.map((k, i) => [k, decodeURIComponent(m[i + 1])]));
      break;
    }
  }
  const done = leaving;
  leaving = [];
  for (const fn of done) {
    try { fn(); } catch { /* clean-up must not stop the next page */ }
  }
  beforeRender?.();
  headTitle = '';
  partTitle = '';
  const target = document.createElement('div');
  target.className = 'ew-view';
  mainEl.setAttribute('aria-busy', 'true');
  try {
    if (view) await view({ params, query, path, main: target });
    if (seq === renderSeq && beforeShow) await beforeShow();
    if (seq === renderSeq && beforeMount) await buildHidden(mainEl, target, beforeMount);
  } finally {
    if (seq === renderSeq) mainEl.removeAttribute('aria-busy');
    else target.remove();
  }
  if (seq !== renderSeq) return; // a newer navigation started
  if (target.parentNode === mainEl) {
    // the finished view takes the place of the one shown so far
    for (const c of Array.from(mainEl.childNodes)) if (c !== target) c.remove();
  } else {
    mount(mainEl, target);
  }
  afterNavigate?.();
  const h1 = mainEl.querySelector('h1');
  const title = h1?.textContent?.trim() ?? '';
  headTitle = title;
  setTitle();
  if (!first && !keepFocus) {
    if (h1) {
      h1.setAttribute('tabindex', '-1');
      h1.focus();
    }
    announce(title);
  }
  if (!keepFocus && !location.hash) window.scrollTo(0, 0);
  first = false;
}
