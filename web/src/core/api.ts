// API client. The frontend uses exactly the public REST API.

/** The language of the interface: the server answers errors in it. */
function langHeader(): Record<string, string> {
  const l = typeof document !== 'undefined' ? document.documentElement.lang : '';
  return l ? { 'Accept-Language': l } : {};
}

export class ApiError extends Error {
  /** detail: e.g. the token of a sign-in that waits for linking */
  constructor(public status: number, public code: string, message: string, public detail = '') {
    super(message);
  }
}

// Responses embedded by the guest cache into the page (<script id="ew-preload">):
// used once each, only right after the page was loaded.
let preload: Record<string, unknown> | null = null;
const loadedAt = Date.now();
try {
  const el = typeof document !== 'undefined' ? document.getElementById('ew-preload') : null;
  if (el?.textContent) preload = JSON.parse(el.textContent) as Record<string, unknown>;
  el?.remove();
} catch {
  preload = null;
}

function fromPreload(url: string): { hit: boolean; data?: unknown } {
  if (!preload || Date.now() - loadedAt > 15000) {
    preload = null;
    return { hit: false };
  }
  const u = new URL(url, location.origin);
  const key = u.pathname + u.search;
  if (!(key in preload)) return { hit: false };
  const data = preload[key];
  delete preload[key];
  return { hit: true, data };
}

/**
 * A change that gets no answer: after waitNotice seconds the user is asked
 * whether to keep waiting or to cancel. Nothing typed is lost either way:
 * the request keeps running while waiting, and cancelling leaves the page
 * (and its editor) as it is. The dialog is provided by the UI (setWaitPrompt),
 * so this module stays free of markup.
 */
export interface WaitPrompt { close: () => void }
let waitNotice = 5;
/** note: a change known to take long (api.long): only says so, with OK */
let waitPrompt: ((keepWaiting: () => void, cancel: () => void, note?: string) => WaitPrompt) | null = null;
export function setWaitNotice(seconds: number | undefined): void { if (seconds && seconds > 0) waitNotice = seconds; }
export function setWaitPrompt(fn: typeof waitPrompt): void { waitPrompt = fn; }

/** fetch for changes: asks the user after waitNotice seconds without an answer. */
async function patientFetch(url: string, init: RequestInit, note?: string): Promise<Response> {
  if (!waitPrompt || init.method === 'GET') return fetch(url, init);
  const ctl = new AbortController();
  let prompt: WaitPrompt | null = null;
  let timer = 0;
  const arm = () => {
    timer = window.setTimeout(() => {
      prompt = waitPrompt!(() => { prompt = null; if (!note) arm(); }, () => { prompt = null; ctl.abort(); }, note);
    }, waitNotice * 1000);
  };
  arm();
  try {
    return await fetch(url, { ...init, signal: ctl.signal });
  } finally {
    window.clearTimeout(timer);
    (prompt as WaitPrompt | null)?.close();
  }
}

/** extra headers of every request (set by the consent module: what a guest agreed to) */
let extraHeaders: () => Record<string, string> = () => ({});
export function setExtraHeaders(fn: () => Record<string, string>): void { extraHeaders = fn; }

async function request<T>(method: string, path: string, body?: unknown, background = false, note?: string): Promise<T> {
  const url = path.startsWith('/') ? path : `/api/v1/${path}`;
  if (method === 'GET') {
    const p = fromPreload(url);
    if (p.hit) return p.data as T;
  }
  const headers: Record<string, string> = { 'X-Requested-With': 'ewiki', Accept: 'application/json', ...langHeader(), ...extraHeaders() };
  // automatic requests (polling) do not count as activity for the idle timeout
  if (background) headers['X-Ewiki-Background'] = '1';
  const init: RequestInit = { method, headers, credentials: 'same-origin' };
  if (body instanceof Blob) {
    headers['Content-Type'] = body.type || 'application/octet-stream';
    init.body = body; // e.g. an import package as is
  } else if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  let res: Response;
  try {
    res = await patientFetch(url, init, note);
  } catch (e) {
    if ((e as Error)?.name === 'AbortError') throw new ApiError(0, 'cancelled', 'cancelled');
    throw new ApiError(0, 'network', 'network error');
  }
  if (res.status === 204) return undefined as T;
  let data: unknown = null;
  const text = await res.text();
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = null;
    }
  }
  if (!res.ok) {
    const err = (data as { error?: { code?: string; message?: string; detail?: string } } | null)?.error;
    // an answer that is not one of the wiki (a proxy, a firewall …): say so,
    // with the address and what came back, so it can be found
    if (!err?.code) throw new ApiError(res.status, 'foreign', `${res.status} ${res.statusText} · ${url}`.trim(), (text ?? '').slice(0, 120));
    throw new ApiError(res.status, err.code, err.message ?? res.statusText, err.detail ?? '');
  }
  return data as T;
}

export const api = {
  get: <T>(p: string) => request<T>('GET', p),
  /** GET that the server does not count as activity of the user (polling). */
  poll: <T>(p: string) => request<T>('GET', p, undefined, true),
  post: <T>(p: string, b: unknown = {}) => request<T>('POST', p, b),
  /** POST that the server does not count as activity of the user (a report of statistics). */
  beacon: <T>(p: string, b: unknown = {}) => request<T>('POST', p, b, true),
  put: <T>(p: string, b: unknown) => request<T>('PUT', p, b),
  patch: <T>(p: string, b: unknown) => request<T>('PATCH', p, b),
  del: <T>(p: string) => request<T>('DELETE', p),
  /** A change that is known to take long and runs to its end on the server
   * anyway (creating the demo): no question whether to keep waiting or to
   * cancel; after the usual time a note says that it takes a while, with OK
   * to close it, and it closes itself when the answer comes. */
  long: <T>(method: 'POST' | 'PUT' | 'DELETE', p: string, note: string, b?: unknown) => request<T>(method, p, b ?? (method === 'DELETE' ? undefined : {}), false, note),
};

/** Builds a query string, skipping empty values. */
export function qs(params: Record<string, string | number | undefined | null>): string {
  const u = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== null && v !== '') u.set(k, String(v));
  const s = u.toString();
  return s ? `?${s}` : '';
}

export interface UploadedFile {
  hash: string;
  name: string;
  mime: string;
  size: number;
}

/** Uploads a file (multipart) to /api/v1/files. */
export async function uploadFile(file: File): Promise<UploadedFile> {
  const fd = new FormData();
  fd.append('file', file, file.name);
  let res: Response;
  try {
    res = await fetch('/api/v1/files', { method: 'POST', body: fd, credentials: 'same-origin', headers: { 'X-Requested-With': 'ewiki', ...langHeader() } });
  } catch {
    throw new ApiError(0, 'network', 'network error');
  }
  const data = await res.json().catch(() => null);
  if (!res.ok) throw new ApiError(res.status, data?.error?.code ?? 'error', data?.error?.message ?? res.statusText);
  return data as UploadedFile;
}

/** Sends a file as the raw request body (e.g. translation imports); returns the JSON answer. */
export async function postRaw<T>(path: string, body: Blob, contentType = 'application/octet-stream'): Promise<T> {
  return sendRaw<T>('POST', path, body, contentType);
}

/** Sends a part of a file as the raw body of a PUT (uploads in parts); returns the JSON answer. */
export async function putRaw<T>(path: string, body: Blob): Promise<T> {
  return sendRaw<T>('PUT', path, body, 'application/octet-stream');
}

async function sendRaw<T>(method: string, path: string, body: Blob, contentType: string): Promise<T> {
  const url = path.startsWith('/') ? path : `/api/v1/${path}`;
  let res: Response;
  try {
    res = await fetch(url, { method, body, credentials: 'same-origin', headers: { 'X-Requested-With': 'ewiki', 'Content-Type': contentType, Accept: 'application/json', ...langHeader() } });
  } catch {
    throw new ApiError(0, 'network', 'network error');
  }
  const data = await res.json().catch(() => null);
  if (!res.ok) throw new ApiError(res.status, data?.error?.code ?? 'error', data?.error?.message ?? res.statusText);
  return data as T;
}

/** Sends a multipart form (e.g. a plugin package) and returns the JSON answer. */
export async function postForm<T>(path: string, body: FormData): Promise<T> {
  const url = path.startsWith('/') ? path : `/api/v1/${path}`;
  let res: Response;
  try {
    res = await fetch(url, { method: 'POST', body, credentials: 'same-origin', headers: { 'X-Requested-With': 'ewiki', Accept: 'application/json', ...langHeader() } });
  } catch {
    throw new ApiError(0, 'network', 'network error');
  }
  const data = await res.json().catch(() => null);
  if (!res.ok) throw new ApiError(res.status, data?.error?.code ?? 'error', data?.error?.message ?? res.statusText);
  return data as T;
}

/** Formats a byte count. */
export function humanSize(n: number): string {
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
  return `${i ? v.toFixed(1) : v} ${u[i]}`;
}
