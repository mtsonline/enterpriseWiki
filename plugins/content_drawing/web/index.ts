// Drawing: the editor of the element type content.drawing and the control
// of the macro ::drawing (draw a new drawing in the page, change the one
// shown). Both open the drawing surface in a dialog; Excalidraw is loaded
// only then (canvas.ts).
import {
  api, button, confirmDialog, errorText, EXCALIDRAW_BASE, field, h, openDialog, registerEditor, registerMacroParamControl, state, t, textArea, textInput,
  type EditorInstance, type MacroParamContext,
} from '@ewiki/coreplugin';
import type { Drawn } from './canvas';
import './style.css';

const TYPE = 'content.drawing';
const MAX_ALT = 500;

interface Body { alt: string; description?: string; scene?: unknown; svg?: string; width?: number; height?: number }

// ---------------------------------------------------------------- loading

let loaded: Promise<typeof import('./canvas')> | null = null;

/** Loads the drawing code with its style sheet; the fonts come from the
 * wiki (EXCALIDRAW_ASSET_PATH), never from the servers of others. */
function loadCanvas(): Promise<typeof import('./canvas')> {
  if (!loaded) {
    (window as unknown as { EXCALIDRAW_ASSET_PATH: string }).EXCALIDRAW_ASSET_PATH = EXCALIDRAW_BASE;
    const css = new Promise<void>((resolve, reject) => {
      const link = h('link', { rel: 'stylesheet', href: `${EXCALIDRAW_BASE}index.css` }) as HTMLLinkElement;
      link.onload = () => resolve();
      link.onerror = () => reject(new Error('style'));
      document.head.append(link);
    });
    loaded = Promise.all([css, import('./canvas')]).then(([, m]) => m);
    loaded.catch(() => { loaded = null; });
  }
  return loaded;
}

const dark = () => document.documentElement.dataset.scheme === 'dark';

function base64(s: string): string {
  let bin = '';
  for (const byte of new TextEncoder().encode(s)) bin += String.fromCharCode(byte);
  return btoa(bin);
}

/** The picture of a drawing (or nothing). */
function picture(b: Body | null): HTMLElement | null {
  if (!b?.svg) return null;
  return h('img', {
    class: 'ewdraw-img', alt: b.alt, src: `data:image/svg+xml;base64,${base64(b.svg)}`,
    width: String(Math.round(b.width ?? 0) || ''), height: String(Math.round(b.height ?? 0) || ''),
  });
}

// ---------------------------------------------------------------- dialog

/**
 * Opens the drawing surface. With texts the dialog also asks for the text
 * alternative and the description (for the macro; the element editor has
 * its own fields). Resolves with the drawing and its texts, or null when
 * cancelled. Leaving with changes asks first: nothing drawn is lost by a
 * slip of Escape.
 */
function drawDialog(start: Body | null, withTexts: boolean): Promise<(Drawn & { alt: string; description: string }) | null> {
  return new Promise((resolve) => {
    let result: (Drawn & { alt: string; description: string }) | null = null;
    const surface = h('div', { class: 'ewdraw-surface' }, h('p', { class: 'ewdraw-loading', role: 'status' }, t('content.drawing.loading')));
    const alt = textInput({ value: start?.alt ?? '', maxlength: MAX_ALT, required: true });
    const desc = textArea({ value: start?.description ?? '', rows: 2 });
    const err = h('p', { class: 'ew-field-error', role: 'alert' });
    const texts = withTexts ? h('div', { class: 'ewdraw-texts' },
      field(t('content.drawing.alt'), alt, { help: t('content.drawing.alt_help'), required: true }),
      field(t('content.drawing.description'), desc, { help: t('content.drawing.description_help') })) : null;
    let canvas: import('./canvas').Canvas | null = null;
    const save = button(t('content.drawing.done'), async () => {
      err.textContent = '';
      if (!canvas) return;
      const drawn = await canvas.get();
      if (!drawn) { err.textContent = t('content.drawing.nothing'); return; }
      if (withTexts && !alt.value.trim()) { err.textContent = t('content.drawing.alt_missing'); alt.focus(); return; }
      result = { ...drawn, alt: alt.value.trim(), description: desc.value.trim() };
      d.close();
    }, { variant: 'primary', disabled: true });
    const d = openDialog(t('content.drawing.title'), h('div', { class: 'ewdraw-dialog-body' }, surface, texts, err),
      [button(t('common.cancel'), () => void ask()), save], {
        wide: true,
        onClose: () => { canvas?.destroy(); resolve(result); },
        mayClose: () => ask(false),
      });
    d.dialog.classList.add('ewdraw-dialog');
    // Escape belongs to the drawing while the focus is on the surface
    // (it ends a tool or a selection there); elsewhere in the dialog it
    // closes the dialog, after asking when something changed
    d.dialog.addEventListener('cancel', (ev) => {
      if (surface.contains(document.activeElement)) { ev.preventDefault(); ev.stopImmediatePropagation(); }
    }, { capture: true });
    async function ask(close = true): Promise<boolean> {
      const ok = !canvas?.changed() || await confirmDialog(t('content.drawing.discard'), t('content.drawing.discard_yes'), true);
      if (ok && close) d.close();
      return ok;
    }
    loadCanvas().then((m) => {
      surface.textContent = '';
      canvas = m.mountCanvas(surface, { scene: start?.scene, lang: state.lang, dark: dark(), label: t('content.drawing.surface') });
      save.disabled = false;
    }).catch(() => { surface.textContent = t('content.drawing.load_failed'); });
  });
}

// ---------------------------------------------------------------- element editor

function createEditor(container: HTMLElement, raw: unknown): EditorInstance {
  let b: Body = { ...(raw as Body) };
  b.alt = b.alt ?? '';
  const view = h('div', { class: 'ewdraw-preview' });
  const alt = textInput({ value: b.alt, maxlength: MAX_ALT });
  const desc = textArea({ value: b.description ?? '', rows: 3 });
  const draw = button('', async () => {
    const r = await drawDialog(b, false);
    if (r) { b = { ...b, scene: r.scene, svg: r.svg }; show(); }
  }, { variant: 'primary' });
  function show(): void {
    const img = picture(b);
    view.replaceChildren(img ?? h('p', { class: 'ewdraw-empty' }, t('content.drawing.empty')));
    draw.textContent = t(b.svg ? 'content.drawing.change' : 'content.drawing.draw');
  }
  show();
  container.replaceChildren(h('div', { class: 'ewdraw-editor' }, view, draw,
    field(t('content.drawing.alt'), alt, { help: t('content.drawing.alt_help') }),
    field(t('content.drawing.description'), desc, { help: t('content.drawing.description_help') })));
  return {
    getBody: () => ({ alt: alt.value.trim(), description: desc.value.trim(), scene: b.scene, svg: b.svg }),
    validate: () => (b.svg && !alt.value.trim() ? t('content.drawing.alt_missing') : null),
  };
}

// ---------------------------------------------------------------- macro control

interface Element { id: number; rev: number; title: string; body?: Body; permissions: string[]; type: string }

/** The control of the macro parameter "id": the drawing shown, with a
 * button to draw a new one or to change it. A new drawing is saved as an
 * element in the category of the page (like an uploaded picture). */
function drawingControl(value: string, ctx: MacroParamContext): { el: HTMLElement; get: () => string } {
  let id = Number(value) || 0;
  const view = h('div', { class: 'ewdraw-preview' });
  const err = h('p', { class: 'ew-field-error', role: 'alert' });
  const act = button(t('content.drawing.draw'), () => void edit(), { variant: 'primary' });
  let current: Element | null = null;
  async function load(): Promise<void> {
    current = null;
    if (!id) { view.replaceChildren(h('p', { class: 'ewdraw-empty' }, t('content.drawing.none'))); act.textContent = t('content.drawing.draw'); return; }
    try {
      current = await api.get<Element>(`/api/v1/elements/${id}?lang=${encodeURIComponent(state.lang)}&edit=1`);
      if (current.type !== TYPE) throw new Error('type');
      view.replaceChildren(picture(current.body ?? null) ?? h('p', { class: 'ewdraw-empty' }, t('content.drawing.empty')));
      act.textContent = t('content.drawing.change');
      act.disabled = !current.permissions.includes('edit');
    } catch {
      view.replaceChildren(h('p', { class: 'ewdraw-empty' }, t('content.drawing.missing')));
      act.textContent = t('content.drawing.draw');
    }
  }
  async function edit(): Promise<void> {
    err.textContent = '';
    const r = await drawDialog(current?.body ?? null, true);
    if (!r) return;
    const body: Body = { alt: r.alt, description: r.description, scene: r.scene, svg: r.svg };
    const title = r.alt.slice(0, 200);
    try {
      if (current) {
        await api.put(`/api/v1/elements/${current.id}`, { lang: state.lang, title, body, base_rev: current.rev });
      } else {
        if (!ctx.categoryId) { err.textContent = t('content.drawing.no_category'); return; }
        const made = await api.post<{ id: number }>('/api/v1/elements', { category_id: ctx.categoryId, type: TYPE, lang: state.lang, title, body });
        id = made.id;
      }
      await load();
    } catch (e) {
      err.textContent = errorText(e);
    }
  }
  void load();
  return { el: h('div', { class: 'ewdraw-control' }, h('span', { class: 'ew-label' }, ctx.label), view, act, err), get: () => (id ? String(id) : '') };
}

export function register(): void {
  registerEditor(TYPE, createEditor);
  registerMacroParamControl('drawing', drawingControl);
}
