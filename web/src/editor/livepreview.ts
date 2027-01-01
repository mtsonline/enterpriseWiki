// The live preview beside the editor: the page as readers will see it,
// rendered by the server from the current Markdown (POST
// /api/v1/elements/preview, with the rights of the editor) and shown in a
// frame of the width of a desktop, a tablet or a phone. The frame has the
// stylesheets of the wiki, so its media queries see that width: the
// preview of a phone is laid out like on a phone, then scaled down to fit.
//
// The frame is of the same origin and loads no script of its own: the
// editor writes the sanitized HTML of the server into it and activates the
// blocks with the code of the page (hydrate), the same as on the page.
// Links and forms do nothing in the preview, so the editor never leaves.
import { api } from '../core/api';
import { announce } from '../core/announce';
import { h } from '../core/dom';
import { t } from '../core/i18n';
import { hydrate } from '../core/widgets';

/** The widths of the views in CSS pixels (the same as in the browser tests). */
export const PREVIEW_VIEWS = [
  { id: 'desktop', width: 1280 },
  { id: 'tablet', width: 820 },
  { id: 'phone', width: 390 },
] as const;
export type PreviewView = (typeof PREVIEW_VIEWS)[number]['id'];

const VIEW_KEY = 'ewiki.editor.preview.view';
/** wait this long after the last change before asking the server */
const DELAY = 700;

export interface LivePreview {
  el: HTMLElement;
  /** shows or hides the preview (hidden: no requests) */
  show(on: boolean): void;
  shown(): boolean;
  /** the content changed: render again a little later */
  changed(): void;
  /** the view shown (tests) */
  view(): PreviewView;
  destroy(): void;
}

function savedView(): PreviewView {
  try {
    const v = localStorage.getItem(VIEW_KEY);
    return PREVIEW_VIEWS.some((x) => x.id === v) ? (v as PreviewView) : 'desktop';
  } catch { return 'desktop'; }
}

/**
 * createLivePreview builds the preview; markdown() gives the current
 * content, lang its language.
 */
export function createLivePreview(markdown: () => string, lang: string): LivePreview {
  let view = savedView();
  let on = false;
  let gone = false;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let seq = 0;
  let shownSource: string | null = null;
  let resize: ResizeObserver | null = null;

  const status = h('p', { class: 'ewe-preview-status', role: 'status' });
  const buttons = PREVIEW_VIEWS.map((v) => {
    const b = h('button', { type: 'button', class: 'ewe-tool', 'aria-pressed': String(v.id === view), 'data-view': v.id }, t(`editor.preview_${v.id}`));
    b.addEventListener('click', () => setView(v.id));
    return b;
  });
  const frame = h('iframe', { class: 'ewe-preview-frame', title: t('editor.preview_frame'), tabindex: '-1' });
  // the frame is a picture of the page: the editor stays the place to work
  frame.setAttribute('aria-hidden', 'true');
  // the frame joins the page only when the preview is first shown: every
  // frame is a document of its own, and an editor without the preview
  // should not pay for one
  const stage = h('div', { class: 'ewe-preview-stage' });
  const el = h('section', { class: 'ewe-preview', 'aria-label': t('editor.preview'), hidden: true },
    h('div', { class: 'ewe-preview-head', role: 'group', 'aria-label': t('editor.preview_views') }, ...buttons),
    status, stage);

  /** the document of the frame with the stylesheets and the theme of the wiki */
  const doc = (): Document | null => {
    const d = frame.contentDocument;
    if (!d) return null;
    if (!d.body?.dataset.ewPreview) {
      d.open();
      d.write('<!DOCTYPE html><html><head><meta charset="utf-8"></head><body data-ew-preview="1"></body></html>');
      d.close();
      for (const l of document.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]')) {
        const c = d.createElement('link');
        c.rel = 'stylesheet';
        c.href = l.href;
        d.head.append(c);
      }
      // nothing in the preview leaves the editor
      d.addEventListener('click', (e) => { if ((e.target as Element | null)?.closest?.('a[href], button, input, select, textarea, label')) e.preventDefault(); }, true);
      d.addEventListener('submit', (e) => e.preventDefault(), true);
      resize = new ResizeObserver(() => fit());
      resize.observe(d.documentElement);
    }
    // the theme and settings of the wiki (dark mode, font size …)
    const root = d.documentElement;
    for (const a of [...root.attributes]) root.removeAttribute(a.name);
    for (const a of document.documentElement.attributes) root.setAttribute(a.name, a.value);
    root.lang = lang;
    return d;
  };

  /** the frame has the width of the view and is scaled to the pane */
  const fit = () => {
    const w = PREVIEW_VIEWS.find((x) => x.id === view)!.width;
    const cs = getComputedStyle(el);
    const avail = el.clientWidth - parseFloat(cs.paddingLeft) - parseFloat(cs.paddingRight) || w;
    const scale = Math.min(1, avail / w);
    stage.style.width = `${Math.floor(w * scale)}px`;
    frame.style.width = `${w}px`;
    frame.style.transform = scale < 1 ? `scale(${scale})` : '';
    const d = frame.contentDocument;
    const height = Math.max(200, d?.documentElement.scrollHeight ?? 0);
    frame.style.height = `${height}px`;
    stage.style.height = `${Math.ceil(height * scale)}px`;
  };

  const render = async () => {
    timer = null;
    if (!on) return;
    const source = markdown();
    if (source === shownSource) return;
    const mine = ++seq;
    status.textContent = t('editor.preview_updating');
    try {
      const res = await api.post<{ html: string }>('elements/preview', { type: 'core.html', lang, body: { format: 'markdown', source } });
      if (mine !== seq || !on) return; // a newer one is on its way
      const d = doc();
      if (!d) return;
      const main = d.createElement('main');
      main.className = 'ew-content ewe-preview-content';
      main.lang = lang;
      // sanitized HTML of the server, the same as on the page
      main.innerHTML = res.html;
      d.body.replaceChildren(main);
      hydrate(main);
      shownSource = source;
      status.textContent = '';
      fit();
    } catch {
      if (mine !== seq) return;
      // the last picture stays; the next change tries again
      status.textContent = t('editor.preview_failed');
    }
  };

  const changed = () => {
    if (!on) return;
    if (timer) clearTimeout(timer);
    timer = setTimeout(() => { void render(); }, DELAY);
  };

  const setView = (v: PreviewView) => {
    view = v;
    try { localStorage.setItem(VIEW_KEY, v); } catch { /* the choice is kept for this page only */ }
    for (const b of buttons) b.setAttribute('aria-pressed', String(b.dataset.view === v));
    el.dataset.view = v;
    fit();
    announce(t('editor.preview_view_set', { view: t(`editor.preview_${v}`) }));
  };
  el.dataset.view = view;

  const paneResize = new ResizeObserver(() => { if (on) fit(); });
  paneResize.observe(el);

  return {
    el,
    show(v: boolean) {
      if (gone) return;
      on = v;
      el.hidden = !v;
      if (v && !frame.isConnected) stage.append(frame);
      if (v) { shownSource = null; void render(); } else if (timer) { clearTimeout(timer); timer = null; }
    },
    shown: () => on,
    changed,
    view: () => view,
    destroy() {
      gone = true;
      on = false;
      if (timer) clearTimeout(timer);
      resize?.disconnect();
      paneResize.disconnect();
      el.remove();
    },
  };
}
