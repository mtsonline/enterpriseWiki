// Drawing together: the shapes of the surface are shared over the relay of
// live editing (a Yjs map, one entry per shape), the pointers of the others
// over its awareness. The server keeps nothing; it relays only between the
// people who may edit the drawing. Shapes of others are checked before they
// are shown (acceptShape), as the server checks a saved drawing.
import type { Collab } from '@ewiki/coreplugin';
import { acceptShape, merge, type Shape } from './shapes';

/** What the binding needs of Excalidraw's API. */
export interface LiveAPI {
  getSceneElementsIncludingDeleted(): readonly Shape[];
  updateScene(scene: { elements?: readonly Shape[]; collaborators?: Map<string, unknown>; captureUpdate?: unknown }): void;
}

export interface Pointer { x: number; y: number; tool: 'pointer' | 'laser' }

export interface Live {
  /** The shapes changed on this surface (Excalidraw's onChange). */
  changed(shapes: readonly Shape[]): void;
  /** The pointer moved on this surface (Excalidraw's onPointerUpdate). */
  pointer(p: Pointer, button: 'up' | 'down'): void;
  stop(): void;
}

/** Pointer updates sent at most this often (ms): the relay allows 100
 * messages per second and person. */
const POINTER_EVERY = 50;

/**
 * Binds the surface (api) to the shared document of c. color gives the
 * color of a person (the same as in the list of people). never is the
 * value of Excalidraw that keeps changes of others out of the own undo;
 * changedByOthers is called when shapes of others arrive (to tell people
 * who cannot see the surface).
 */
export function bindLive(api: LiveAPI, c: Collab, color: (userId: number) => string, never: unknown, changedByOthers: () => void): Live {
  const map = c.doc.getMap<unknown>('drawing');
  const sent = new Map<string, number>();
  let ready = false;
  let stopped = false;
  let lastPointer = 0;

  /** Shares the shapes with a version the others do not have yet. */
  function push(shapes: readonly Shape[]): void {
    if (!ready || stopped) return;
    const fresh = shapes.filter((s) => (sent.get(s.id) ?? -1) < s.version);
    if (!fresh.length) return;
    c.doc.transact(() => {
      for (const s of fresh) {
        sent.set(s.id, s.version);
        map.set(s.id, JSON.parse(JSON.stringify(s)) as unknown);
      }
    });
  }

  /** Takes the shapes of others with the given ids into the surface. */
  function pull(ids: Iterable<string>): void {
    const remote: Shape[] = [];
    for (const id of ids) {
      const s = acceptShape(map.get(id));
      if (!s || s.id !== id) continue;
      remote.push(s);
      sent.set(s.id, Math.max(sent.get(s.id) ?? -1, s.version));
    }
    if (!remote.length) return;
    const r = merge(api.getSceneElementsIncludingDeleted(), remote);
    if (!r.changed) return;
    api.updateScene({ elements: r.shapes, captureUpdate: never });
    if (ready) changedByOthers();
  }

  const observer = (ev: { transaction: { local: boolean }; keysChanged: Set<string> }): void => {
    if (stopped || ev.transaction.local) return;
    pull(ev.keysChanged);
  };
  map.observe(observer);

  /** The pointers of the others for Excalidraw (only well-formed ones). */
  function showOthers(): void {
    if (stopped) return;
    const others = new Map<string, unknown>();
    for (const [client, st] of c.awareness.getStates()) {
      if (client === c.doc.clientID) continue;
      const s = st as { user?: { id?: unknown; name?: unknown }; pointer?: Partial<Pointer>; button?: unknown };
      const id = typeof s.user?.id === 'number' ? s.user.id : 0;
      const p = s.pointer;
      if (!id || !p || !Number.isFinite(p.x) || !Number.isFinite(p.y)) continue;
      const col = color(id);
      others.set(String(client), {
        id: String(id),
        username: typeof s.user?.name === 'string' ? s.user.name.slice(0, 100) : '',
        pointer: { x: p.x, y: p.y, tool: p.tool === 'laser' ? 'laser' : 'pointer' },
        button: s.button === 'down' ? 'down' : 'up',
        color: { background: col, stroke: col },
      });
    }
    api.updateScene({ collaborators: others });
  }
  c.awareness.on('change', showOthers);

  c.ready.then(() => {
    if (stopped) return;
    // take what is shared already (newer versions win), then share what
    // only this surface has: the first one starts the shared drawing from
    // the saved one, and a surface opened again in the same room never
    // replaces newer shapes with the older ones it started from
    pull(map.keys());
    ready = true;
    push(api.getSceneElementsIncludingDeleted());
    showOthers();
  }).catch(() => { /* no live drawing: draw alone */ });

  return {
    changed: push,
    pointer(p, button) {
      if (!ready || stopped) return;
      const now = Date.now();
      if (now - lastPointer < POINTER_EVERY && button === 'up') return;
      lastPointer = now;
      c.awareness.setLocalState({ ...(c.awareness.getLocalState() ?? {}), pointer: { x: p.x, y: p.y, tool: p.tool }, button });
    },
    stop() {
      stopped = true;
      map.unobserve(observer);
      c.awareness.off('change', showOthers);
    },
  };
}
