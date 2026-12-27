// Views of SDK plugins, way 2 (plan-sdk-oberflaeche-ui.md;
// internal/app/sdkremoteui.go, internal/remoteui): the plugin's script runs
// in a Web Worker inside a hidden, sandboxed frame (allow-scripts only, an
// opaque origin, no network under the frame's CSP). It sends trees of
// building blocks; each tree is checked by the server
// (POST /api/v1/plugins/views/<plugin>/<view>/check) and only then drawn
// here with the wiki's own components, exactly like a tree of way 1.
// Nothing of the script ever becomes HTML of the page. Way 3 ("canvas"):
// the same, and the frame is shown, with the canvas the script draws on;
// it is hidden from assistive technology, as the tree below it is its
// accessible form (everything one can do is a button or form there).
//
// Rules for the messages of the frame: only from that frame's window and
// the opaque origin "null", only of the channel "ewiki-ui", at most
// maxMessage characters. Trees: at most one check at a time, the newest
// wins, at most one check every minGap ms. Calls: only actions of the own
// plugin the server handed out, at most maxCalls at a time and
// callsPerMinute in a minute; each goes through the wiki's API with the
// person's rights. Pictures for the canvas (way 3): only of the forms
// imageRef, at most maxImagesAtOnce at a time, imagesPerMinute in a
// minute and maxImages in all, each through the wiki's API with the
// person's session. The frame's address holds a token that is taken once.
import { api } from './api';
import { h, mount } from './dom';
import { state } from './state';
import { t } from './i18n';
import { errorText } from '../components/ui';
import { toast } from './announce';
import { onLeave } from './router';
import { callAction, draw, type PluginView, type SettingsHandler, type UINode } from './pluginviews';

const CH = 'ewiki-ui';
const EVENT = 'ewiki.event:';
const maxMessage = 1 << 20;
const minGap = 200;
const maxCalls = 4;
const callsPerMinute = 60;
/** Pictures for the canvas of way 3: at most so many loading at a time,
 * in a minute, and in all for one view. */
const maxImagesAtOnce = 4;
const imagesPerMinute = 60;
const maxImages = 32;
/** The forms of a picture the script may ask for: one of its package, a
 * file of the media library (the server checks the grant and the rights),
 * or a file of its own file area through a link it made for this person. */
const imageRef = /^(?:plugin:([a-z0-9][a-z0-9-]{0,40})|media:([1-9][0-9]{0,17})|file:([0-9a-f]{64}))$/;
/** The types of pictures a canvas draws (no SVG). */
const imageTypes = ['image/png', 'image/jpeg', 'image/webp'];
/** The bounds of the height of the frame of way 3, in CSS pixels. */
const minCanvas = 80;
const maxCanvas = 1200;

/** The message a frame may send (anything else is dropped). */
interface FrameMessage { ch: string; type: string; id?: number; tree?: unknown; action?: string; body?: unknown; height?: unknown; ref?: unknown }

/** Starts the frame of a view of way 2 and draws the trees its script sends into box. */
export function showRemoteView(box: HTMLElement, v: PluginView, params: string, onSettings?: SettingsHandler): void {
  const status = h('p', { class: 'ew-muted', role: 'status' }, t('pluginview.loading'));
  // only a frame of the wiki's own route, with a token of its shape
  const token = (v.frame ?? '').slice((v.frame ?? '').lastIndexOf('/') + 1);
  if (!/^[0-9a-f]{64}$/.test(token) || v.frame !== `/api/v1/plugins/frames/${token}`) {
    mount(box, h('p', { class: 'ew-notice ew-notice--error', role: 'alert' }, t('pluginview.not_started')));
    return;
  }
  const content = h('div', { class: 'ew-pv-remote', tabindex: '-1' });
  const canvas = v.way === 'canvas';
  const frame = h('iframe', { sandbox: 'allow-scripts', src: `/api/v1/plugins/frames/${token}`, hidden: !canvas, class: [canvas && 'ew-pv-canvas'],
    'aria-hidden': 'true', tabindex: '-1', title: t(canvas ? 'pluginview.canvas' : 'pluginview.frame') }) as HTMLIFrameElement;
  if (canvas) mount(box, status, frame, content);
  else mount(box, status, content, frame);

  let drawn = false;
  let checking = false;
  let pending: unknown = undefined;
  let lastCheck = 0;
  let running = 0;
  const callTimes: number[] = [];
  // opaque origin: '*' is the only target; the frame is ours and cannot be navigated by the plugin
  const send = (m: Record<string, unknown>, transfer: Transferable[] = []) => frame.contentWindow?.postMessage({ ch: CH, ...m }, '*', transfer);
  const fail = (key: string) => mount(status, h('span', { class: 'ew-notice ew-notice--error', role: 'alert' }, t(key)));

  const timer = window.setTimeout(() => { if (!drawn) fail('pluginview.not_started'); }, Math.max(1, v.start_seconds ?? 2) * 1000);

  // a button or form: an event for the script, or first an action of the plugin through the wiki
  const act = async (action: string, body: Record<string, unknown>, kind: 'click' | 'submit') => {
    if (action.startsWith(EVENT)) {
      send({ type: kind, name: action.slice(EVENT.length), values: kind === 'submit' ? body : undefined });
      return;
    }
    const a = v.actions[action];
    if (!a) return;
    if (a.method === 'SETTINGS') {
      // the end of a block's own dialog: the values go to the wiki
      await onSettings?.(body);
      return;
    }
    try {
      await callAction(v.plugin, a, body);
      toast(t('pluginview.done'));
    } catch (e) {
      toast(errorText(e), 'error');
      return;
    }
    send({ type: kind, name: action, values: kind === 'submit' ? body : undefined });
  };

  const check = async () => {
    if (checking || pending === undefined) return;
    const wait = lastCheck + minGap - Date.now();
    if (wait > 0) { window.setTimeout(() => void check(), wait); return; }
    checking = true;
    const tree = pending;
    pending = undefined;
    lastCheck = Date.now();
    try {
      const r = await api.post<PluginView>(`/api/v1/plugins/views/${encodeURIComponent(v.plugin)}/${encodeURIComponent(v.view)}/check`, { tree });
      if (r.tree && box.isConnected) {
        const hadFocus = content.contains(document.activeElement);
        mount(content, draw(r.tree as UINode, { act }));
        if (!drawn) { drawn = true; mount(status); }
        if (hadFocus) content.focus();
      }
    } catch (e) {
      mount(status, h('span', { class: 'ew-notice ew-notice--error', role: 'alert' }, errorText(e)));
    } finally {
      checking = false;
    }
    void check();
  };

  const call = async (id: number, action: string, body: unknown) => {
    const now = Date.now();
    while (callTimes.length && callTimes[0] < now - 60_000) callTimes.shift();
    const a = v.actions[action];
    if (!a || running >= maxCalls || callTimes.length >= callsPerMinute || typeof body !== 'object' || body === null || Array.isArray(body)) {
      send({ type: 'result', id, ok: false, data: a ? 'too many calls' : 'unknown action' });
      return;
    }
    callTimes.push(now);
    running++;
    try {
      if (a.method === 'SETTINGS') {
        await onSettings?.(body as Record<string, unknown>);
        send({ type: 'result', id, ok: true, data: null });
        return;
      }
      send({ type: 'result', id, ok: true, data: await callAction(v.plugin, a, body as Record<string, unknown>) });
    } catch (e) {
      send({ type: 'result', id, ok: false, data: errorText(e) });
    } finally {
      running--;
    }
  };

  // a picture for the canvas: fetched with the person's session from the
  // wiki's own routes (they check the view, the grant and the rights),
  // decoded here and handed to the worker, which has no network
  let imagesLoading = 0;
  let imagesGiven = 0;
  const imageTimes: number[] = [];
  const image = async (id: number, ref: string) => {
    const now = Date.now();
    while (imageTimes.length && imageTimes[0] < now - 60_000) imageTimes.shift();
    const m = imageRef.exec(ref);
    if (!m || !canvas || imagesLoading >= maxImagesAtOnce || imageTimes.length >= imagesPerMinute || imagesGiven >= maxImages) {
      send({ type: 'image', id, ok: false, data: m ? 'too many pictures' : 'not a picture the wiki offers' });
      return;
    }
    imageTimes.push(now);
    imagesLoading++;
    try {
      const plugin = encodeURIComponent(v.plugin);
      const view = encodeURIComponent(v.view);
      // file: a link the plugin made for this person with Files.FileLink
      // (its own file area); the wiki serves it only for this plugin
      const url = m[1] ? `/api/v1/plugins/views/${plugin}/${view}/images/${m[1]}`
        : m[2] ? `/api/v1/plugins/views/${plugin}/${view}/media/${m[2]}`
        : `/api/v1/plugins/files/${plugin}/${m[3]}`;
      const res = await fetch(url, { credentials: 'same-origin', headers: { 'X-Requested-With': 'ewiki' } });
      const type = (res.headers.get('Content-Type') ?? '').split(';')[0].trim();
      if (!res.ok || !imageTypes.includes(type)) throw new Error(res.ok ? 'not a picture' : `${res.status}`);
      const bitmap = await createImageBitmap(await res.blob());
      if (!box.isConnected) { bitmap.close(); return; }
      imagesGiven++;
      send({ type: 'image', id, ok: true, bitmap }, [bitmap]);
    } catch (e) {
      send({ type: 'image', id, ok: false, data: e instanceof Error ? e.message : 'the picture cannot be loaded' });
    } finally {
      imagesLoading--;
    }
  };

  const onMessage = (ev: MessageEvent) => {
    if (ev.source !== frame.contentWindow || ev.origin !== 'null') return;
    if (!box.isConnected) { stop(); return; }
    const m = ev.data as FrameMessage;
    if (!m || typeof m !== 'object' || m.ch !== CH || typeof m.type !== 'string') return;
    switch (m.type) {
      case 'ready': {
        let p: unknown = {};
        try { p = params ? JSON.parse(params) : {}; } catch { p = {}; }
        send({ type: 'start', context: { lang: state.lang, params: p } });
        return;
      }
      case 'render': {
        let size = 0;
        try { size = JSON.stringify(m.tree ?? null).length; } catch { return; }
        if (size > maxMessage) return;
        pending = m.tree;
        void check();
        return;
      }
      case 'call':
        if (typeof m.id === 'number' && typeof m.action === 'string') void call(m.id, m.action, m.body);
        return;
      case 'image':
        if (typeof m.id === 'number' && typeof m.ref === 'string') void image(m.id, m.ref);
        return;
      case 'error':
        fail('pluginview.script_error');
        return;
      case 'height':
        // way 3: the height of the frame the script asks for, within bounds
        if (canvas && typeof m.height === 'number' && Number.isFinite(m.height)) frame.style.height = `${Math.round(Math.min(Math.max(m.height, minCanvas), maxCanvas))}px`;
        return;
    }
  };
  const stop = () => {
    window.removeEventListener('message', onMessage);
    window.clearTimeout(timer);
    frame.remove();
  };
  window.addEventListener('message', onMessage);
  onLeave(stop);
}
