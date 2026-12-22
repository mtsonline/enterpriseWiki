// Drafts, preview, templates and the publish dialog of the element editors.
import { api, qs } from '../core/api';
import { fmtDate, h, trustedHTML } from '../core/dom';
import { pick, t } from '../core/i18n';
import { hasPerm, state } from '../core/state';
import { toast } from '../core/announce';
import { button, checkbox, errorText, field, formDialog, openDialog, select, textArea, textInput } from './ui';
import { categorySelect } from './pickers';
import { withPolicies } from './policies';
import { sdkPublishOptions } from './publishoptions';
import { can, currentSpace } from './widgets';
import { listPublishOptions } from '../coreplugin';
import { personName, tParts } from './person';

export interface Draft { id: number; element_id: number | null; category_id: number; type: string; lang: string; title: string; body?: unknown; tags: string[] | null; comment: string; base_rev: number; created_by: string; updated_by: string; updated_by_id?: number; updated_at: string; publish_at: string | null; fields?: Record<string, unknown> | null; via?: number | null }
/** A variable of a page template (asked for when a page is created from it). */
export interface TemplateVariable { name: string; type: 'text' | 'textarea' | 'list'; options?: string[]; required?: boolean }
export interface Template { id: number; name: string; description: string; kind?: 'page' | 'block'; type: string; lang: string; title: string; body?: unknown; tags: string[]; global: boolean; mine: boolean; space_id?: number; variables?: TemplateVariable[] }

export interface EditorState { type: string; lang: string; title: string; body: unknown; tags?: string[]; comment?: string; baseRev?: number; elementId?: number; categoryId: number; fields?: Record<string, unknown>; via?: number }

/** saveDraft stores the editor content as draft (new or existing draft). */
export async function saveDraft(draftId: number | null, s: EditorState): Promise<Draft> {
  const body = { element_id: s.elementId ?? null, category_id: s.categoryId, type: s.type, lang: s.lang, title: s.title, body: s.body, tags: s.tags ?? null, comment: s.comment ?? '', base_rev: s.baseRev ?? 0, fields: s.fields ?? null, via: s.elementId ? undefined : s.via };
  const d = draftId ? await api.put<Draft>(`drafts/${draftId}`, body) : await api.post<Draft>('drafts', body);
  toast(t('draft.saved'));
  return d;
}

/**
 * showPreview renders the editor content without publishing it (drafted:
 * the changes were just kept as a draft). Links of the preview open in a new
 * tab, so the editor with its changes stays where it is.
 */
export async function showPreview(s: EditorState, drafted = false): Promise<void> {
  const res = await api.post<{ html: string }>('elements/preview', { type: s.type, lang: s.lang, body: s.body });
  const box = h('div', { class: 'ew-preview', lang: s.lang },
    h('p', { class: 'ew-notice ew-notice--info' }, t(drafted ? 'draft.preview_note_drafted' : 'draft.preview_note'), ' ', t('draft.preview_links')),
    h('h1', null, s.title), trustedHTML(res.html));
  for (const a of box.querySelectorAll<HTMLAnchorElement>('a[href]')) {
    if (a.getAttribute('href')?.startsWith('#')) continue;
    a.target = '_blank';
    a.relList.add('noopener', 'noreferrer');
  }
  openDialog(t('draft.preview_title', { title: s.title || t('element.untitled') }), box, [], { wide: true });
}

/** saveTemplateDialog saves the editor content as template. */
export function saveTemplateDialog(s: EditorState): void {
  const name = textInput({ value: s.title, required: true, maxlength: 200 });
  const desc = textArea({ rows: 2 });
  // who may use it: only me, everybody in this category and below (its
  // managers), everybody in this space (space managers), everybody
  const sp = currentSpace?.can_manage ? currentSpace : null;
  const inCategory = s.categoryId && can('manage') && s.categoryId !== sp?.id;
  const scopes = [{ value: 'mine', label: t('template.scope_mine') },
    ...(inCategory ? [{ value: 'category', label: t('template.scope_category') }] : []),
    ...(sp ? [{ value: 'space', label: t('template.scope_space', { name: pick(sp.titles, state.lang, state.site.default_language) }) }] : []),
    ...(hasPerm('core.templates.global') ? [{ value: 'global', label: t('template.scope_all') }] : [])];
  const scope = scopes.length > 1 ? select(scopes, 'mine') : null;
  formDialog(t('template.save_title'), [field(t('common.name'), name, { required: true }), field(t('common.description'), desc),
    scope ? field(t('template.scope'), scope) : null, h('p', { class: 'ew-help' }, t('template.var_hint'))], t('common.save'), async () => {
    if (!name.value.trim()) throw new Error(t('error.title_required'));
    await api.post('templates', { name: name.value.trim(), description: desc.value, type: s.type, lang: s.lang, title: s.title, body: s.body, tags: s.tags ?? [],
      global: scope?.value === 'global', space_id: scope?.value === 'space' && sp ? sp.id : scope?.value === 'category' ? s.categoryId : 0 });
    toast(t('template.saved'));
  });
}

/**
 * fillTemplate asks for the values of the variables of a page template
 * and gives the template with them put in (by the server, as plain text);
 * null when the person cancels. A template without variables comes back
 * as it is.
 */
export function fillTemplate(tpl: Template): Promise<Template | null> {
  const vars = tpl.variables ?? [];
  if (!vars.length) return Promise.resolve(tpl);
  const controls = vars.map((v) => {
    let c: HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement;
    if (v.type === 'textarea') c = textArea({ rows: 4 });
    else if (v.type === 'list') c = select([...(v.required ? [] : [{ value: '', label: t('template.var_none') }]), ...(v.options ?? []).map((o) => ({ value: o, label: o }))], '');
    else c = textInput({ maxlength: 1000, required: v.required });
    if (v.required) c.setAttribute('aria-required', 'true');
    return { v, c };
  });
  return new Promise((resolve) => {
    let done = false;
    const dlg = formDialog(t('template.var_title', { name: tpl.name }), [
      h('p', null, t('template.var_intro')),
      ...controls.map(({ v, c }) => field(v.name, c, { required: v.required })),
    ], t('template.var_apply'), async () => {
      const values: Record<string, string> = {};
      for (const { v, c } of controls) {
        if (v.required && !c.value.trim()) { c.focus(); throw new Error(t('template.var_required', { name: v.name })); }
        values[v.name] = c.value;
      }
      const filled = await api.post<Template>(`templates/${tpl.id}/fill`, { values });
      done = true;
      resolve(filled);
    });
    dlg.dialog.addEventListener('close', () => { if (!done) resolve(null); });
  });
}

/** variablesEditor edits the settings of the variables of a template (the
 * names come from its content): type, the options of a list, required. */
function variablesEditor(vars: TemplateVariable[]): { el: HTMLElement | null; value: () => TemplateVariable[] } {
  if (!vars.length) return { el: null, value: () => [] };
  const rows = vars.map((v) => {
    const type = select([{ value: 'text', label: t('template.var_text') }, { value: 'textarea', label: t('template.var_textarea') }, { value: 'list', label: t('template.var_list') }], v.type);
    const options = textArea({ rows: 3, value: (v.options ?? []).join('\n') });
    const optField = field(t('template.var_options'), options, { help: t('template.var_options_help') });
    optField.hidden = v.type !== 'list';
    type.addEventListener('change', () => { optField.hidden = type.value !== 'list'; });
    const req = checkbox(t('template.var_required_label'), !!v.required);
    const box = h('fieldset', { class: 'ew-fieldset' }, h('legend', null, v.name), field(t('template.var_type'), type), optField, req.el);
    return { box, value: (): TemplateVariable => ({ name: v.name, type: type.value as TemplateVariable['type'], required: req.input.checked || undefined,
      options: type.value === 'list' ? options.value.split('\n').map((o) => o.trim()).filter(Boolean) : undefined }) };
  });
  return { el: h('div', null, h('h3', null, t('template.variables')), ...rows.map((r) => r.box)), value: () => rows.map((r) => r.value()) };
}

/** templatePicker offers the templates of a type; onPick receives the full template.
 * current (optional) returns what is in the editor now, so that a template can be updated from it. */
export async function templatePicker(type: string, onPick: (tpl: Template) => void, categoryId = 0, current?: () => EditorState): Promise<HTMLElement | null> {
  let list: Template[] = [];
  try { list = await api.get<Template[]>(`templates${qs({ type, category: categoryId || undefined })}`); } catch { return null; }
  if (!list.length) return null;
  const sel = select([{ value: '', label: t('template.none') }, ...list.map((x) => ({ value: String(x.id), label: `${x.name}${scopeLabel(x)}` }))], '');
  sel.addEventListener('change', async () => {
    if (!sel.value) return;
    try {
      const tpl = await fillTemplate(await api.get<Template>(`templates/${sel.value}`));
      if (!tpl) { sel.value = ''; return; }
      onPick(tpl);
      toast(t('template.applied', { name: tpl.name }));
    } catch (e) { toast(errorText(e), 'error'); }
  });
  const manage = button(t('template.manage'), () => void manageTemplates(type, categoryId, current), { variant: 'link' });
  return h('div', { class: 'ew-template-picker' }, field(t('template.label'), sel, { help: t('template.help') }), manage);
}

const scopeLabel = (x: Template) => (x.space_id ? ` (${t('template.for_space')})` : x.global ? ` (${t('template.for_all')})` : '');

export async function manageTemplates(type: string, categoryId = 0, current?: () => EditorState, kind: 'page' | 'block' = 'page'): Promise<void> {
  const list = await api.get<Template[]>(`templates${qs({ type, category: categoryId || undefined, kind })}`);
  const rows = h('ul', { class: 'ew-plain-list' });
  // changing and deleting need the same right: own template, global ones with core.templates.global, those of the space for its managers
  const mayChange = (x: Template) => x.mine || (x.global && hasPerm('core.templates.global')) || (!!x.space_id && x.space_id === currentSpace?.id && currentSpace.can_manage)
    || (!!x.space_id && x.space_id === categoryId && can('manage'));
  const edit = async (x: Template, items: Template[]) => {
    const full = await api.get<Template>(`templates/${x.id}`);
    const name = textInput({ value: full.name, required: true, maxlength: 200 });
    const desc = textArea({ rows: 2 });
    desc.value = full.description ?? '';
    const replace = current ? checkbox(t('template.replace_content'), false, { help: t('template.replace_content_help') }) : null;
    const vars = variablesEditor(full.variables ?? []);
    formDialog(t('template.edit_title', { name: full.name }), [field(t('common.name'), name, { required: true }), field(t('common.description'), desc), replace?.el ?? null, vars.el], t('common.save'), async () => {
      if (!name.value.trim()) throw new Error(t('error.title_required'));
      const now = replace?.input.checked && current ? current() : null;
      const saved = await api.put<Template>(`templates/${x.id}`, {
        name: name.value.trim(), description: desc.value, kind: full.kind ?? 'page', type: full.type, lang: now?.lang ?? full.lang,
        title: now ? now.title : full.title, body: now ? now.body : full.body, tags: now ? (now.tags ?? []) : full.tags,
        variables: vars.value(), global: full.global, space_id: full.space_id ?? 0 });
      draw(items.map((y) => (y.id === x.id ? { ...y, name: saved.name, description: saved.description } : y)));
      toast(t('template.saved'));
    });
  };
  const draw = (items: Template[]): void => { rows.replaceChildren(...items.map((x) => h('li', null, x.name, scopeLabel(x),
    mayChange(x) ? button(t('common.edit'), () => edit(x, items), { variant: 'link', ariaLabel: `${t('common.edit')}: ${x.name}` }) : null,
    mayChange(x) ? button(t('common.delete'), async () => {
      await api.del(`templates/${x.id}`);
      draw(items.filter((y) => y.id !== x.id));
      toast(t('template.deleted'));
    }, { variant: 'link', ariaLabel: `${t('common.delete')}: ${x.name}` }) : null))); };
  draw(list);
  openDialog(kind === 'block' ? t('blocktpl.manage') : t('template.manage'), list.length ? rows : h('p', null, t('blocktpl.none')));
}

/** draftNotice offers to load an existing draft of an element (language). */
export async function draftNotice(elementId: number, lang: string, onLoad: (d: Draft) => void): Promise<HTMLElement | null> {
  let list: Draft[] = [];
  try { list = await api.get<Draft[]>(`drafts${qs({ element: elementId })}`); } catch { return null; }
  const d = list.find((x) => x.lang === lang);
  if (!d) return null;
  const box = h('div', { class: 'ew-notice ew-notice--info', role: 'status' },
    h('p', null, ...tParts('draft.exists', { user: personName(d.updated_by || d.created_by, d.updated_by_id), date: fmtDate(d.updated_at, state.lang) }),
      d.publish_at ? h('strong', null, ' ', t('draft.scheduled_for', { date: fmtDate(d.publish_at, state.lang) })) : null),
    h('div', { class: 'ew-actions' },
      button(t('draft.load'), async () => { const full = await api.get<Draft>(`drafts/${d.id}`); onLoad(full); box.remove(); }, { variant: 'primary' }),
      button(t('draft.discard'), async () => { await api.del(`drafts/${d.id}`); box.remove(); toast(t('draft.discarded')); }, { variant: 'secondary' })));
  return box;
}

export interface PublishChoice { categoryId: number; at: string | null; notify: boolean; options: Record<string, unknown> }

/** publishDialog asks where and when to publish (new elements: target category). */
export async function publishDialog(s: EditorState, isNew: boolean): Promise<PublishChoice | null> {
  const target = isNew ? await categorySelect({ selected: s.categoryId, perm: 'create' }) : null;
  const when = select([{ value: 'now', label: t('publish.now') }, { value: 'later', label: t('publish.later') }], 'now');
  const at = textInput({ type: 'datetime-local' });
  const atField = field(t('publish.at'), at, { help: t('publish.at_help') });
  atField.hidden = true;
  when.addEventListener('change', () => { atField.hidden = when.value !== 'later'; });
  const notify = checkbox(t('publish.notify'), true, { help: t('publish.notify_help') });
  const plugins: { id: string; value: () => unknown }[] = [];
  const pluginEls: HTMLElement[] = [];
  for (const o of [...listPublishOptions(), ...(await sdkPublishOptions())]) {
    const r = await o.render({ categoryId: s.categoryId, type: s.type, elementId: s.elementId ?? null, lang: s.lang });
    if (r) { plugins.push({ id: o.id, value: r.value }); pluginEls.push(r.el); }
  }
  return new Promise((resolve) => {
    let done = false;
    const dlg = formDialog(t('publish.title'), [
      target ? target.field(t('publish.category')) : null,
      field(t('publish.when'), when), atField, notify.el, ...pluginEls,
    ], t('publish.submit'), async () => {
      let iso: string | null = null;
      if (when.value === 'later') {
        if (!at.value) throw new Error(t('publish.at_required'));
        const d = new Date(at.value);
        if (Number.isNaN(d.getTime()) || d.getTime() < Date.now()) throw new Error(t('publish.at_future'));
        iso = d.toISOString();
      }
      const options: Record<string, unknown> = {};
      for (const p of plugins) { const v = p.value(); if (v !== undefined && v !== null) options[p.id] = v; }
      done = true;
      resolve({ categoryId: target ? target.value() || s.categoryId : s.categoryId, at: iso, notify: notify.input.checked, options });
    });
    dlg.dialog.addEventListener('close', () => { if (!done) resolve(null); });
  });
}

/** publishVia saves a draft and publishes it with the chosen options.
 * When the person goes back to the text after a content policy stopped
 * it, cancelled is set: nothing is published and the draft (draftId)
 * keeps the text. */
export async function publishVia(draftId: number | null, s: EditorState, c: PublishChoice, first: Record<string, unknown> = {}): Promise<{ elementId?: number; scheduled?: string; draftId: number; cancelled?: boolean }> {
  const d = await saveDraft(draftId, s);
  // first: the first rules of a new element (rules, instance_rules)
  const res = await withPolicies((decision) => api.post<{ element?: { id: number }; scheduled?: string }>(`drafts/${d.id}/publish`,
    { category_id: c.categoryId, at: c.at, notify: c.notify, options: c.options, ...first, ...decision }));
  if (!res) return { draftId: d.id, cancelled: true };
  if (res.scheduled) toast(t('publish.scheduled', { date: fmtDate(res.scheduled, state.lang) }));
  return { elementId: res.element?.id, scheduled: res.scheduled, draftId: d.id };
}
