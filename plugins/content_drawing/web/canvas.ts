// The drawing surface (Excalidraw with React). This module is loaded only
// when someone draws: reading a drawing shows its SVG and loads nothing of
// this. What Excalidraw could fetch from elsewhere is switched off (fonts
// come from the wiki, no pictures, no embedded web pages, no AI), and the
// page's CSP would block it anyway.
import { Excalidraw, exportToSvg, serializeAsJSON } from '@excalidraw/excalidraw';
import { createElement } from 'react';
import { createRoot } from 'react-dom/client';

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
interface API {
  getSceneElements(): readonly { isDeleted?: boolean; version: number }[];
  getAppState(): Record<string, unknown>;
  getFiles(): Record<string, unknown>;
}

const LANGS: Record<string, string> = { de: 'de-DE', en: 'en' };

/** Mounts the drawing surface in host with an earlier scene (if any). */
export function mountCanvas(host: HTMLElement, opts: { scene?: unknown; lang: string; dark: boolean; label: string }): Canvas {
  let api: API | null = null;
  const initial = (opts.scene ?? null) as { elements?: unknown[]; appState?: Record<string, unknown> } | null;
  let startVersion = -1;
  const version = () => (api ? api.getSceneElements().reduce((n, e) => n + e.version, 0) : 0);
  const root = createRoot(host);
  root.render(createElement(Excalidraw, {
    initialData: { elements: initial?.elements ?? [], appState: { ...(initial?.appState ?? {}) }, files: {} },
    excalidrawAPI: (a: unknown) => { api = a as API; queueMicrotask(() => { startVersion = version(); }); },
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
    destroy: () => root.unmount(),
  };
}
