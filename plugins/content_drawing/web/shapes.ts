// Shapes of a drawing that is drawn together: which shapes of others are
// taken, and which of two versions of a shape wins. Pure functions, used by
// the live drawing (live.ts) and tested on their own (shapes.test.ts).

/** The parts of a shape of Excalidraw that are looked at here. */
export interface Shape {
  id: string;
  type: string;
  version: number;
  versionNonce: number;
  isDeleted?: boolean;
  link?: string | null;
  customData?: unknown;
  [key: string]: unknown;
}

/** The kinds of shapes a drawing may hold (as CleanScene in the server). */
export const SHAPE_TYPES = new Set(['rectangle', 'ellipse', 'diamond', 'arrow', 'line', 'freedraw', 'text', 'frame']);

/** Links to web pages or into the wiki; never scripts, data or other
 * schemes (as safeLink in the server). */
export function safeLink(s: string): boolean {
  const v = s.trim();
  const low = v.toLowerCase();
  const plain = !/[\s"'<>]/.test(v);
  if (v === '') return true;
  if (low.startsWith('https://') || low.startsWith('http://')) return plain;
  if (v.startsWith('/') && !v.startsWith('//') && !v.includes('\\')) return plain;
  return false;
}

/**
 * The shape another person sent, ready to show, or null when it is not
 * allowed: only the kinds of a drawing (no embedded web pages, no
 * pictures), safe links, no data of other applications. The server checks
 * the same when the drawing is saved; this check keeps such a shape off the
 * screens of the others before that.
 */
export function acceptShape(raw: unknown): Shape | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  const s = raw as Shape;
  if (typeof s.id !== 'string' || !s.id || s.id.length > 100) return null;
  if (typeof s.type !== 'string' || !SHAPE_TYPES.has(s.type)) return null;
  if (!Number.isSafeInteger(s.version) || !Number.isSafeInteger(s.versionNonce)) return null;
  if (s.link != null && (typeof s.link !== 'string' || !safeLink(s.link))) return null;
  const shape: Shape = { ...s };
  delete shape.customData;
  return shape;
}

/** Whether version a of a shape replaces version b: the higher version
 * wins, at the same version the smaller random nonce (the rule of
 * Excalidraw, so every editor comes to the same result). */
export function newer(a: Shape, b: Shape | undefined): boolean {
  if (!b) return true;
  if (a.version !== b.version) return a.version > b.version;
  return a.versionNonce < b.versionNonce;
}

/**
 * The shapes after taking the remote ones: a remote shape replaces the local
 * one of the same id when it is newer; new ones are added at the end. The
 * order of the local shapes stays (it is their order on top of each other).
 */
export function merge(local: readonly Shape[], remote: readonly Shape[]): { shapes: Shape[]; changed: boolean } {
  const byId = new Map(local.map((s) => [s.id, s] as const));
  const out = local.slice();
  const at = new Map(local.map((s, i) => [s.id, i] as const));
  let changed = false;
  for (const r of remote) {
    const l = byId.get(r.id);
    if (!newer(r, l)) continue;
    changed = true;
    byId.set(r.id, r);
    const i = at.get(r.id);
    if (i === undefined) { at.set(r.id, out.length); out.push(r); } else out[i] = r;
  }
  return { shapes: out, changed };
}
