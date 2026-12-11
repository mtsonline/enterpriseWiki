// The drawing surface (Excalidraw with React). This module is loaded only
// when someone draws: reading a drawing shows its SVG and loads nothing of
// this. What Excalidraw could fetch from elsewhere is switched off (fonts
// come from the wiki, no pictures, no embedded web pages, no AI), and the
// page's CSP would block it anyway.
import { CaptureUpdateAction, Excalidraw, exportToSvg, serializeAsJSON } from '@excalidraw/excalidraw';
import type { Collab } from '@ewiki/coreplugin';
import { createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { bindLive, type Live, type LiveAPI } from './live';
import type { Shape } from './shapes';

/** What a drawing stores: the scene (to change it later) and its picture. */
export interface Drawn { scene: unknown; svg: string }

export interface Canvas {
  /** The drawing as it is now; null when nothing is drawn. */
  get(): Promise<Drawn | null>;
  /** Whether anything changed since the canvas was opened. */
  changed(): boolean;
  destroy(): void;
}

// Excalidraw's API object, only what is used here.
interface API extends LiveAPI {
  getSceneElements(): readonly { isDeleted?: boolean; version: number }[];
  getAppState(): Record<string, unknown>;
  getFiles(): Record<string, unknown>;
}

const LANGS: Record<string, string> = { de: 'de-DE', en: 'en' };

/** Drawing together: the shared document and the color of a person. */
export interface LiveOptions {
  collab: Collab;
  color: (userId: number) => string;
  /** Shapes of others arrived. */
  changedByOthers: () => void;
}

/** Mounts the drawing surface in host with an earlier scene (if any); with
 * live, the others who edit the drawing draw on it at the same time. */
export function mountCanvas(host: HTMLElement, opts: { scene?: unknown; lang: string; dark: boolean; label: string; menuLabel: string; live?: LiveOptions }): Canvas {
  let api: API | null = null;
  let live: Live | null = null;
  const initial = (opts.scene ?? null) as { elements?: unknown[]; appState?: Record<string, unknown> } | null;
  let startVersion = -1;
  const version = () => (api ? api.getSceneElements().reduce((n, e) => n + e.version, 0) : 0);
  const root = createRoot(host);
  root.render(createElement(Excalidraw, {
    initialData: { elements: initial?.elements ?? [], appState: { ...(initial?.appState ?? {}) }, files: {} },
    excalidrawAPI: (a: unknown) => {
      api = a as API;
      queueMicrotask(() => { startVersion = version(); });
      if (opts.live && !live) live = bindLive(api, opts.live.collab, opts.live.color, CaptureUpdateAction.NEVER, opts.live.changedByOthers);
    },
    isCollaborating: !!opts.live,
    onChange: (elements: readonly Shape[]) => live?.changed(elements),
    onPointerUpdate: (p: { pointer: { x: number; y: number; tool: 'pointer' | 'laser' }; button: 'up' | 'down' }) => live?.pointer(p.pointer, p.button),
    langCode: LANGS[opts.lang] ?? 'en',
    theme: opts.dark ? 'dark' : 'light',
    aiEnabled: false,
    validateEmbeddable: false,
    UIOptions: {
      tools: { image: false },
      canvasActions: { loadScene: false, saveToActiveFile: false, export: false, saveAsImage: false, toggleTheme: false },
    },
  } as never));
  // the surface is an application inside the page: its name for screen readers
  host.setAttribute('role', 'application');
  host.setAttribute('aria-label', opts.label);
  const unfix = fixNames(host, opts.menuLabel);
  return {
    async get() {
      if (!api) return null;
      const elements = api.getSceneElements().filter((e) => !e.isDeleted);
      if (!elements.length) return null;
      const appState = api.getAppState();
      const svg = await exportToSvg({
        elements: elements as never, appState: { ...appState, exportBackground: true, exportWithDarkMode: false } as never, files: {}, exportPadding: 10,
      });
      return { scene: JSON.parse(serializeAsJSON(elements as never, appState as never, {}, 'local')), svg: svg.outerHTML };
    },
    changed: () => startVersion >= 0 && version() !== startVersion,
    destroy: () => { unfix(); live?.stop(); root.unmount(); },
  };
}

/**
 * Gives two controls of Excalidraw the accessible names WCAG asks for
 * (4.1.2 and 2.5.3), also after Excalidraw draws them anew: the button of
 * the main menu has only an icon (it gets a name), and the button that
 * resets the zoom shows "100 %" but is named "Reset zoom" (the name moves
 * to its tooltip, so the name is what one sees).
 */
function fixNames(host: HTMLElement, menu: string): () => void {
  const fix = (): void => {
    for (const b of host.querySelectorAll<HTMLElement>('.main-menu-trigger:not([aria-label])')) b.setAttribute('aria-label', menu);
    for (const b of host.querySelectorAll<HTMLElement>('.reset-zoom-button[aria-label]')) {
      const tip = b.getAttribute('aria-label') ?? '';
      b.removeAttribute('aria-label');
      if (!b.title) b.title = tip;
    }
  };
  const mo = new MutationObserver(fix);
  mo.observe(host, { subtree: true, childList: true, attributes: true, attributeFilter: ['aria-label'] });
  fix();
  return () => mo.disconnect();
}
