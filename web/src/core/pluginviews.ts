// Views of SDK plugins (plan-sdk-oberflaeche-ui.md;
// internal/app/sdkviews.go, internal/uitree). Way 1: the plugin describes
// a view as a tree of building blocks, the server checks it, and here the
// wiki draws it with its own components. Nothing of the plugin becomes
// HTML: every text goes in as text, links only as the server allowed them.
// A button or form calls the action it names through the wiki
// (/api/v1/x/<plugin>/<path>, with rights, checks and audit there); after
// it the view is asked for again and drawn anew. Way 2: the plugin's
// script builds the trees itself (remoteview.ts); they are drawn the same
// way after the server checked them.
import { api } from './api';
import { localInput } from './localtime';
import { FIELD_TOOLS, markdownArea } from '../components/markdownarea';
import { h, mount, trustedHTML } from './dom';
import { state } from './state';
import { t } from './i18n';
import { button, checkbox, errorText, field, select, setFieldError, textArea, textInput } from '../components/ui';
import { tabs } from '../components/tabs';
import { toast } from './announce';
import { showRemoteView } from './remoteview';
import { actionPath } from './actionpath';

type Text = Record<string, string>;

export interface UINode {
  kind: string;
  children?: UINode[];
  text?: Text; title?: Text; label?: Text; tone?: string; level?: number; href?: string;
  /** markdown: the HTML the server made of the plugin's Markdown, cleaned */
  html?: string;
  items?: Text[];
  columns?: { key: string; label: Text }[];
  rows?: Record<string, string>[];
  action?: string; params?: Record<string, unknown>; variant?: string;
  fields?: { name: string; label: Text; type: string; value?: string; help?: Text; required?: boolean; options?: { value: string; label: Text }[]; accept?: string[] }[];
  submit?: Text;
  tabs?: { title: Text; children: UINode[] }[];
  value?: number; max?: number;
}

/** A checked view as the server hands it out. */
export interface PluginView {
  plugin: string;
  view: string;
  slot: string;
  title: Text;
  /** "blocks" (way 1, tree is here), "remote" (way 2, frame is the address of its script's frame) or "canvas" (way 3: the same, the frame is shown) */
  way: 'blocks' | 'remote' | 'canvas';
  tree?: UINode;
  frame?: string;
  /** way 2: how long to wait for the first tree */
  start_seconds?: number;
  actions: Record<string, ViewAction>;
}

/** How the browser calls an action of a plugin. */
export interface ViewAction { method: string; path: string }

/**
 * What the reserved action ewiki.settings does (only in a block's own
 * dialog, place macro.editor): the values go to the wiki, never to the
 * plugin (the server marks the action with the method SETTINGS).
 */
export type SettingsHandler = (values: Record<string, unknown>) => Promise<void>;

/** A view a person may open. */
export interface PluginViewInfo { plugin: string; view: string; slot: string; title: Text }

/** The text in the language of the interface, else English, else the only one. */
export function inLang(t?: Text): string {
  if (!t) return '';
  return t[state.lang] ?? t.en ?? t[''] ?? Object.values(t)[0] ?? '';
}

/** Loads the view and draws it into box (again after each action); false when it could not be loaded. */
export async function showPluginView(box: HTMLElement, plugin: string, view: string, params = '', onSettings?: SettingsHandler): Promise<boolean> {
  let v: PluginView;
  try {
    const q = new URLSearchParams({ lang: state.lang });
    if (params) q.set('params', params);
    v = await api.get<PluginView>(`/api/v1/plugins/views/${encodeURIComponent(plugin)}/${encodeURIComponent(view)}?${q}`);
  } catch (e) {
    mount(box, h('p', { class: 'ew-notice ew-notice--error', role: 'alert' }, errorText(e)));
    return false;
  }
  if (v.way === 'remote' || v.way === 'canvas') {
    showRemoteView(box, v, params, onSettings);
    return true;
  }
  const again = () => showPluginView(box, plugin, view, params, onSettings);
  if (v.tree) {
    mount(box, draw(v.tree, {
      act: async (action, body) => {
        if (v.actions[action]?.method === 'SETTINGS') {
          await onSettings?.(body);
          return;
        }
        if (await run(v, action, body)) await again();
      },
    }));
  }
  return true;
}

/** A view of a plugin for a file of the media library (place file.view). */
export interface FileViewInfo { plugin: string; handler: string; label: Text }

/**
 * Loads the view of a plugin for a file and draws it into box (again after
 * each action). The server checked the file for the person and asked the
 * plugin; its answer is a tree or a view of the plugin's own that gets the
 * file ({"medium": id}).
 */
export async function showFileView(box: HTMLElement, medium: number, fv: FileViewInfo): Promise<void> {
  let v: PluginView;
  try {
    v = await api.get<PluginView>(`/api/v1/media/${medium}/views/${encodeURIComponent(fv.plugin)}/${encodeURIComponent(fv.handler)}?${new URLSearchParams({ lang: state.lang })}`);
  } catch (e) {
    mount(box, h('p', { class: 'ew-notice ew-notice--error', role: 'alert' }, errorText(e)));
    return;
  }
  if (v.way === 'remote' || v.way === 'canvas') {
    showRemoteView(box, v, JSON.stringify({ medium }));
    return;
  }
  if (v.tree) mount(box, draw(v.tree, { act: async (action, body) => { if (await run(v, action, body)) await showFileView(box, medium, fv); } }));
}

/** What a button or a form of a drawn tree does with its action and values. */
export interface DrawCtx { act: (action: string, body: Record<string, unknown>, kind: 'click' | 'submit') => Promise<void> }

/** Calls an action of the view's plugin through the wiki and returns its answer (an error is thrown). */
export async function callAction(plugin: string, a: ViewAction, values: Record<string, unknown>): Promise<unknown> {
  const { path: sub, body } = actionPath(a.path, values);
  const path = `/api/v1/x/${encodeURIComponent(plugin)}/${sub}`;
  switch (a.method) {
    case 'GET': return api.get(path);
    case 'POST': return api.post(path, body);
    case 'PUT': return api.put(path, body);
    case 'PATCH': return api.patch(path, body);
    case 'DELETE': return api.del(path);
  }
  throw new Error(`unknown method ${a.method}`);
}

/** Calls an action of the view and tells the person how it went; true when it worked. */
async function run(v: PluginView, action: string, body: Record<string, unknown>): Promise<boolean> {
  const a = v.actions[action];
  if (!a) return false;
  try {
    await callAction(v.plugin, a, body);
    toast(t('pluginview.done'));
    return true;
  } catch (e) {
    toast(errorText(e), 'error');
    return false;
  }
}

/** Draws a checked tree with the wiki's own components. */
export function draw(n: UINode, ctx: DrawCtx): HTMLElement {
  const kids = (list?: UINode[]) => (list ?? []).map((c) => draw(c, ctx));
  switch (n.kind) {
    case 'stack': return h('div', { class: 'ew-pv-stack' }, ...kids(n.children));
    case 'columns': return h('div', { class: 'ew-pv-columns' }, ...kids(n.children));
    case 'section': return h('section', { class: 'ew-pv-section' }, h('h3', null, inLang(n.title)), ...kids(n.children));
    case 'heading': {
      const tag = n.level === 3 ? 'h3' : n.level === 4 ? 'h4' : 'h2';
      return h(tag, null, inLang(n.text));
    }
    case 'text': return h('p', { class: n.tone === 'muted' ? 'ew-muted' : '' }, n.tone === 'strong' ? h('strong', null, inLang(n.text)) : inLang(n.text));
    case 'notice': return h('p', { class: `ew-notice ew-notice--${n.tone ?? 'info'}`, role: n.tone === 'error' ? 'alert' : 'note' }, inLang(n.text));
    case 'link': {
      const external = !(n.href ?? '').startsWith('/');
      return h('p', null, h('a', external ? { href: n.href ?? '', rel: 'noopener noreferrer', target: '_blank' } : { href: n.href ?? '' }, inLang(n.text)));
    }
    case 'list': return h('ul', null, ...(n.items ?? []).map((it) => h('li', null, inLang(it))));
    case 'table': return h('div', { class: 'ew-table-wrap' }, h('table', { class: 'ew-table' },
      h('caption', null, inLang(n.label)),
      h('thead', null, h('tr', null, ...(n.columns ?? []).map((c) => h('th', { scope: 'col' }, inLang(c.label))))),
      h('tbody', null, ...(n.rows ?? []).map((r) => h('tr', null, ...(n.columns ?? []).map((c) => h('td', null, r[c.key] ?? '')))))));
    case 'button': {
      const variant = n.variant === 'danger' ? 'danger' : n.variant === 'secondary' ? 'secondary' : 'primary';
      return h('p', null, button(inLang(n.label), () => ctx.act(n.action ?? '', n.params ?? {}, 'click'), { variant }));
    }
    case 'form': return form(n, ctx);
    case 'tabs': return h('div', { class: 'ew-pv-tabs' }, ...tabs(inLang(n.label), (n.tabs ?? []).map((tb) => ({ label: inLang(tb.title), panel: h('div', null, ...kids(tb.children)) }))).nodes);
    // Markdown of the plugin, rendered and cleaned by the server
    case 'markdown': return trustedHTML(n.html ?? '', 'ew-content ew-pv-markdown');
    case 'progress': return h('p', null, h('label', null, inLang(n.label), ' ',
      h('progress', { value: String(n.value ?? 0), max: String(n.max ?? 1) }), ` ${n.value ?? 0} / ${n.max ?? 1}`));
  }
  // the server refuses unknown kinds; this is only a safe end
  return h('p', { class: 'ew-muted' }, t('pluginview.unknown'));
}

function form(n: UINode, ctx: DrawCtx): HTMLElement {
  // each field gives its value; a file is read when the form is sent
  const read: (() => [string, unknown] | Promise<[string, unknown]>)[] = [];
  // required fields the browser cannot check itself (the editor of a Markdown field)
  const needed: { ta: HTMLTextAreaElement; label: string }[] = [];
  const controls = (n.fields ?? []).map((f) => {
    const label = inLang(f.label);
    const help = inLang(f.help) || undefined;
    switch (f.type) {
      case 'bool': {
        const c = checkbox(label, f.value === 'true', { name: f.name, help });
        read.push(() => [f.name, c.input.checked]);
        return c.el;
      }
      case 'select': {
        const s = select((f.options ?? []).map((o) => ({ value: o.value, label: inLang(o.label) })), f.value, f.name);
        s.required = !!f.required;
        read.push(() => [f.name, s.value]);
        return field(label, s, { help, required: f.required });
      }
      case 'textarea': {
        const a = textArea({ value: f.value, name: f.name });
        a.required = !!f.required;
        read.push(() => [f.name, a.value]);
        return field(label, a, { help, required: f.required });
      }
      case 'markdown': {
        // written with the editor of the wiki; the plugin gets the Markdown
        const a = markdownArea({ value: f.value, tools: FIELD_TOOLS });
        a.name = f.name;
        if (f.required) needed.push({ ta: a, label });
        read.push(() => [f.name, a.value]);
        return field(label, a, { help, required: f.required });
      }
      case 'datetime': {
        // a moment: shown and chosen in the reader's time zone, sent to the
        // plugin as a moment in UTC (RFC 3339), so no zone is guessed
        const i = textInput({ value: f.value ? localInput(f.value) : '', name: f.name, type: 'datetime-local', required: f.required });
        read.push(() => [f.name, i.value ? new Date(i.value).toISOString() : '']);
        const zone = t('pluginview.datetime_zone', { zone: Intl.DateTimeFormat().resolvedOptions().timeZone });
        return field(label, i, { help: [help, zone].filter(Boolean).join(' '), required: f.required });
      }
      case 'file': {
        // one file, sent as {name, type, data}; the server checks its type,
        // its content and its size, and runs the upload scanners
        const i = h('input', { type: 'file', name: f.name, accept: (f.accept ?? []).join(',') || undefined }) as HTMLInputElement;
        i.required = !!f.required;
        read.push(async () => {
          const file = i.files?.[0];
          return [f.name, file ? { name: file.name, type: file.type || 'application/octet-stream', data: await base64Of(file) } : null];
        });
        return field(label, i, { help, required: f.required });
      }
      default: {
        const i = textInput({ value: f.value, name: f.name, type: f.type === 'number' ? 'number' : f.type === 'date' ? 'date' : 'text', required: f.required });
        read.push(() => [f.name, f.type === 'number' && i.value !== '' ? Number(i.value) : i.value]);
        return field(label, i, { help, required: f.required });
      }
    }
  });
  const el = h('form', { class: 'ew-form', 'aria-label': inLang(n.label) },
    h('fieldset', null, h('legend', null, inLang(n.label)), ...controls),
    h('div', { class: 'ew-form-actions' }, button(inLang(n.submit), () => undefined, { type: 'submit', variant: 'primary' })));
  el.addEventListener('submit', (ev) => {
    ev.preventDefault();
    if (!el.reportValidity()) return;
    for (const { ta, label } of needed) {
      setFieldError(ta, ta.value.trim() ? '' : t('editor.field_required', { name: label }));
    }
    const empty = needed.find(({ ta }) => !ta.value.trim());
    if (empty) {
      (empty.ta.nextElementSibling?.querySelector<HTMLElement>('.ewe-prose') ?? empty.ta).focus();
      return;
    }
    // the params name what the form is for (an instance, for example); the
    // server made sure no field has one of their names
    void Promise.all(read.map((r) => r())).then((values) =>
      ctx.act(n.action ?? '', { ...(n.params ?? {}), ...Object.fromEntries(values) }, 'submit'));
  });
  return el;
}

/** the content of a file in Base64, for the JSON body of an action */
async function base64Of(file: File): Promise<string> {
  const bytes = new Uint8Array(await file.arrayBuffer());
  let bin = '';
  for (let i = 0; i < bytes.length; i += 0x8000) bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(bin);
}
