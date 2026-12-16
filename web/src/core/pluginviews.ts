// Views of SDK plugins, way 1 (plan-sdk-oberflaeche-ui.md;
// internal/app/sdkviews.go, internal/uitree): the plugin describes a view
// as a tree of building blocks, the server checks it, and here the wiki
// draws it with its own components. Nothing of the plugin becomes HTML:
// every text goes in as text, links only as the server allowed them. A
// button or form calls the action it names through the wiki
// (/api/v1/x/<plugin>/<path>, with rights, checks and audit there); after
// it the view is asked for again and drawn anew.
import { api } from './api';
import { h, mount } from './dom';
import { state } from './state';
import { t } from './i18n';
import { button, checkbox, errorText, field, select, textArea, textInput } from '../components/ui';
import { tabs } from '../components/tabs';
import { toast } from './announce';

type Text = Record<string, string>;

interface UINode {
  kind: string;
  children?: UINode[];
  text?: Text; title?: Text; label?: Text; tone?: string; level?: number; href?: string;
  items?: Text[];
  columns?: { key: string; label: Text }[];
  rows?: Record<string, string>[];
  action?: string; params?: Record<string, unknown>; variant?: string;
  fields?: { name: string; label: Text; type: string; value?: string; help?: Text; required?: boolean; options?: { value: string; label: Text }[] }[];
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
  tree: UINode;
  actions: Record<string, { method: string; path: string }>;
}

/** A view a person may open. */
export interface PluginViewInfo { plugin: string; view: string; slot: string; title: Text }

/** The text in the language of the interface, else English, else the only one. */
export function inLang(t?: Text): string {
  if (!t) return '';
  return t[state.lang] ?? t.en ?? t[''] ?? Object.values(t)[0] ?? '';
}

/** Loads the view and draws it into box (again after each action). */
export async function showPluginView(box: HTMLElement, plugin: string, view: string, params = ''): Promise<void> {
  let v: PluginView;
  try {
    const q = new URLSearchParams({ lang: state.lang });
    if (params) q.set('params', params);
    v = await api.get<PluginView>(`/api/v1/plugins/views/${encodeURIComponent(plugin)}/${encodeURIComponent(view)}?${q}`);
  } catch (e) {
    mount(box, h('p', { class: 'ew-notice ew-notice--error', role: 'alert' }, errorText(e)));
    return;
  }
  const again = () => showPluginView(box, plugin, view, params);
  mount(box, draw(v.tree, { view: v, again }));
}

interface DrawCtx { view: PluginView; again: () => Promise<void> }

/** Calls an action of the view's plugin through the wiki, then draws the view again. */
async function run(ctx: DrawCtx, action: string, body: Record<string, unknown>): Promise<void> {
  const a = ctx.view.actions[action];
  if (!a) return;
  const path = `/api/v1/x/${encodeURIComponent(ctx.view.plugin)}/${a.path}`;
  try {
    switch (a.method) {
      case 'GET': await api.get(path); break;
      case 'POST': await api.post(path, body); break;
      case 'PUT': await api.put(path, body); break;
      case 'PATCH': await api.patch(path, body); break;
      case 'DELETE': await api.del(path); break;
      default: return;
    }
    toast(t('pluginview.done'));
  } catch (e) {
    toast(errorText(e), 'error');
    return;
  }
  await ctx.again();
}

function draw(n: UINode, ctx: DrawCtx): HTMLElement {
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
      return h('p', null, button(inLang(n.label), () => run(ctx, n.action ?? '', n.params ?? {}), { variant }));
    }
    case 'form': return form(n, ctx);
    case 'tabs': return h('div', { class: 'ew-pv-tabs' }, ...tabs(inLang(n.label), (n.tabs ?? []).map((tb) => ({ label: inLang(tb.title), panel: h('div', null, ...kids(tb.children)) }))).nodes);
    case 'progress': return h('p', null, h('label', null, inLang(n.label), ' ',
      h('progress', { value: String(n.value ?? 0), max: String(n.max ?? 1) }), ` ${n.value ?? 0} / ${n.max ?? 1}`));
  }
  // the server refuses unknown kinds; this is only a safe end
  return h('p', { class: 'ew-muted' }, t('pluginview.unknown'));
}

function form(n: UINode, ctx: DrawCtx): HTMLElement {
  const read: (() => [string, unknown])[] = [];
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
    void run(ctx, n.action ?? '', Object.fromEntries(read.map((r) => r())));
  });
  return el;
}
