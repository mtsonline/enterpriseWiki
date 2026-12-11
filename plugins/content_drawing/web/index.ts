// Drawing: the editor of the element type content.drawing and the control
// of the macro ::drawing (draw a new drawing in the page, change the one
// shown). Both open the drawing surface in a dialog; Excalidraw is loaded
// only then (canvas.ts).
import {
  announce, api, button, confirmDialog, errorText, EXCALIDRAW_BASE, field, h, loadCollab, openDialog, registerEditor, registerMacroParamControl, state, t,
  textArea, textInput, toast, type Collab, type CollabPeer, type EditorContext, type EditorInstance, type MacroParamContext,
} from '@ewiki/coreplugin';
import type { Drawn } from './canvas';
import './style.css';

const TYPE = 'content.drawing';
/** How often changes of others are announced at most (ms). */
const NOTICE_EVERY = 10_000;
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

// ---------------------------------------------------------------- drawing together

/**
 * A room of live drawing: the connection to the others who edit the same
 * drawing (the relay of live editing, its rights and limits). It lives as
 * long as its owner (the element editor, or one change of a block), so the
 * others hear when a new version is saved.
 */
class Room {
  peers: CollabPeer[] = [];
  closed = false;
  private listeners = new Set<() => void>();
  private constructor(readonly collab: Collab, readonly markerOf: (id: number) => { color: string; shape: string }) {}

  /** The color of a person, as in the list. */
  readonly color = (id: number): string => this.markerOf(id).color;

  /** Opens the room of a drawing; null when live editing is off. */
  static async open(elementId: number, lang: string, onSaved: (rev: number, by?: string) => void): Promise<Room | null> {
    if (!state.user || state.site.collaboration === false) return null;
    const mod = await loadCollab();
    let room: Room | null = null;
    const c = new mod.Collab(mod.collabURL(elementId, lang), {
      onPeers: (peers) => {
        if (!room) return;
        const before = new Set(room.peers.map((p) => p.id));
        const now = new Set(peers.map((p) => p.id));
        for (const p of peers) if (!before.has(p.id)) announce(t('content.drawing.live_joined', { name: p.name }));
        for (const p of room.peers) if (!now.has(p.id)) announce(t('content.drawing.live_left', { name: p.name }));
        room.peers = peers;
        room.changed();
      },
      onSaved: (rev, by) => onSaved(rev, by?.name),
      onClosed: () => { if (room) { room.closed = true; room.peers = []; room.changed(); } },
    });
    room = new Room(c, mod.markerOf);
    const r = room;
    c.ready.catch(() => { r.closed = true; r.changed(); });
    return room;
  }

  /** The list of the people drawing (name, color and shape of each). */
  list(): HTMLElement {
    const ul = h('ul', { class: 'ewdraw-peers', 'aria-label': t('content.drawing.live_people') });
    let shown = false;
    const draw = () => {
      // a list of a dialog that closed stops listening
      if (shown && !ul.isConnected) { this.listeners.delete(draw); return; }
      shown ||= ul.isConnected;
      if (this.closed) { ul.replaceChildren(h('li', null, t('content.drawing.live_lost'))); return; }
      const chip = (id: number, name: string) => {
        const m = this.markerOf(id);
        // the color as a property (the CSP allows no style attributes)
        const mark = h('span', { class: 'ewdraw-peer-mark', 'aria-hidden': 'true' }, m.shape);
        mark.style.color = m.color;
        return h('li', null, mark, ' ', name);
      };
      ul.replaceChildren(chip(state.user?.id ?? 0, t('content.drawing.live_you')),
        ...(this.peers.length ? this.peers.map((p) => chip(p.id, p.name)) : [h('li', { class: 'ewdraw-peer-alone' }, t('content.drawing.live_alone'))]));
    };
    this.listeners.add(draw);
    draw();
    return ul;
  }

  private changed(): void { for (const l of this.listeners) l(); }

  private lastNotice = 0;

  /** Tells screen readers that others changed the drawing (at most every
   * NOTICE_EVERY ms, so drawing together does not flood them). */
  changedByOthers(): void {
    const now = Date.now();
    if (now - this.lastNotice < NOTICE_EVERY) return;
    this.lastNotice = now;
    announce(t('content.drawing.live_changed'));
  }

  /** Tells the others that revision rev is saved. */
  saved(rev: number): void { if (!this.closed && state.user) this.collab.saved(rev, state.user.id); }

  close(): void { this.listeners.clear(); this.collab.destroy(); }
}

// ---------------------------------------------------------------- dialog

/**
 * Opens the drawing surface. With texts the dialog also asks for the text
 * alternative and the description (for the macro; the element editor has
 * its own fields). Resolves with the drawing and its texts, or null when
 * cancelled. Leaving with changes asks first: nothing drawn is lost by a
 * slip of Escape.
 */
function drawDialog(start: Body | null, withTexts: boolean, room: Room | null): Promise<(Drawn & { alt: string; description: string }) | null> {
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
    const people = room ? room.list() : null;
    const d = openDialog(t('content.drawing.title'), h('div', { class: 'ewdraw-dialog-body' }, people, surface, texts, err),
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
      canvas = m.mountCanvas(surface, {
        scene: start?.scene, lang: state.lang, dark: dark(), label: t('content.drawing.surface'), menuLabel: t('content.drawing.menu'),
        live: room && !room.closed ? { collab: room.collab, color: room.color, changedByOthers: () => room.changedByOthers() } : undefined,
      });
      save.disabled = false;
    }).catch(() => { surface.textContent = t('content.drawing.load_failed'); });
  });
}

// ---------------------------------------------------------------- element editor

function createEditor(container: HTMLElement, raw: unknown, ctx: EditorContext): EditorInstance {
  let b: Body = { ...(raw as Body) };
  // the others who edit this drawing at the same time (existing drawings)
  let room: Promise<Room | null> | null = null;
  const joinRoom = () => (room ??= ctx.elementId
    ? Room.open(ctx.elementId, ctx.lang, (rev, by) => ctx.onRemoteSave?.(rev, by)).catch(() => null)
    : Promise.resolve(null));
  b.alt = b.alt ?? '';
  const view = h('div', { class: 'ewdraw-preview' });
  const alt = textInput({ value: b.alt, maxlength: MAX_ALT });
  const desc = textArea({ value: b.description ?? '', rows: 3 });
  const draw = button('', async () => {
    const r = await drawDialog(b, false, await joinRoom());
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
    saved: (rev: number) => { void room?.then((r) => r?.saved(rev)); },
    destroy: () => { void room?.then((r) => r?.close()); },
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
    // drawing together on an existing drawing; the room stays open until
    // the new version is saved, so the others hear of it
    const room = current ? await Room.open(current.id, state.lang, (rev, by) => {
      if (current) current.rev = rev;
      toast(t('content.drawing.live_saved_by', { name: by ?? '?' }));
    }).catch(() => null) : null;
    try {
      await change(room);
    } finally {
      room?.close();
    }
  }
  async function change(room: Room | null): Promise<void> {
    const r = await drawDialog(current?.body ?? null, true, room);
    if (!r) return;
    const body: Body = { alt: r.alt, description: r.description, scene: r.scene, svg: r.svg };
    const title = r.alt.slice(0, 200);
    try {
      if (current) {
        const put = await api.put<{ rev: number }>(`/api/v1/elements/${current.id}`, { lang: state.lang, title, body, base_rev: current.rev });
        room?.saved(put.rev);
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
