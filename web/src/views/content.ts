// Category and element views.
import { api, ApiError, qs } from '../core/api';
import { h, mount, trustedHTML, fmtDate, uid } from '../core/dom';
import { pick, t } from '../core/i18n';
import { guardLeave, navigate, type RouteCtx } from '../core/router';
import { hasPerm, state } from '../core/state';
import type { Category, ElementSummary, ElementTypeInfo, ElementView, Revision, SpaceInfo } from '../core/types';
import { paramControl } from '../editor/macros';
import { toast } from '../core/announce';
import { initialRulesEditor, type DraftRule } from '../components/initialRules';
import { firstInstanceRulesEditor, type FirstInstanceRule } from '../components/instanceRights';
import { tabs } from '../components/tabs';
import { button, checkbox, confirmDialog, errorText, field, formDialog, langFields, loading, openDialog, pageHeader, textArea, textInput, select } from '../components/ui';
import { markdownArea } from '../components/markdownarea';
import { moreActions } from '../components/moreActions';
import { categorySelect } from '../components/pickers';
import { breadcrumbs, can, canAnyPart, canPart, ctx, currentCategory, invalidateTree, langName, setContext, setParts, setSpace } from '../components/widgets';
import { watchButton } from '../components/watch';
import { elementRightsDialog, elementRightsNote } from '../components/elementRights';
import { shortOnlyBox, shortURLInput } from '../components/shorturl';
import { imagesOf, previewImageInput } from '../components/previewimage';
import { feedButton } from '../components/feeds';
import { activePageLayout, blockStyle, getEditor, invalidatePlacements, pagePositionContainer, registerSlot, renderCategoryExtensions, pageShown, pageShownBy, typeLabel, type EditorFactory, type EditorInstance, type PageContext, type PagePosition } from '../coreplugin';
import { firstDefaultElement, forgetFeatured, registerCategoryBlocks, setShownCategory, setSubcategoriesRender, type CategoryPage } from './category';
import { placementEditor, type DeferredPlacement } from '../components/placement';
import { switchesEditor, type SwitchesEditor } from '../components/switches';
import { expectWidgetControls, settleWidgetControls, widgetControlsClaimed } from '../core/widgets';
import { withPolicies } from '../components/policies';
import { extensionTemplatesButton } from '../components/extensiontemplates';
import { draftNotice, fillTemplate, publishDialog, publishVia, saveDraft, saveTemplateDialog, showPreview, templatePicker, type Draft, type EditorState, type Template } from '../components/publishing';
import { tagInput } from '../components/tags';
import { editFields } from '../components/editfields';
import { personName, tParts } from '../components/person';

const L = () => state.lang;
const D = () => state.site.default_language;

/** Shows an error page for API errors (401 offers login). */
/**
 * Shows the readable path (/category/…/page, / for the category Website) in
 * the address bar instead of /e/12 or /c/7, so copied links are readable
 * (the page is not reloaded).
 */
export function showReadableURL(urls: Record<string, string> | undefined, fallback?: string): void {
  const url = urls?.[L()] || fallback;
  if (!url || url === location.pathname) return;
  // only technical addresses and readable paths (e.g. after switching the language), never a chosen short URL
  if (!/^\/(e|c)\/\d+\/?$/.test(location.pathname) && !Object.values(urls ?? {}).includes(location.pathname)) return;
  history.replaceState(history.state, '', url + location.search + location.hash);
}

function accessDialog(type: string, id: number): void {
  const msg = textArea({ rows: 3 });
  msg.maxLength = 1000;
  formDialog(t('access.request'), [h('p', null, t('access.help')), field(t('access.message'), msg)], t('access.send'), async () => {
    await api.post('access-requests', { type, id, message: msg.value });
    toast(t('access.sent'));
  });
}

interface NotFoundInfo { deleted: { type: string; id: number; title: string; can_restore: boolean } | null; suggestions: { type: string; id: number; title: string; path: string }[] }

/** "Page not found" with a deleted page and probable pages (by address or former title). */
export function notFoundPage(main: HTMLElement, q: { path?: string; type?: string; id?: number }): void {
  const box = h('div');
  // signed-in readers may ask for access (the answer does not reveal whether the page exists)
  const ask = state.user && q.id && (q.type === 'category' || q.type === 'element')
    ? h('p', null, t('access.maybe'), ' ', button(t('access.request'), () => accessDialog(q.type!, q.id!), { variant: 'secondary' })) : null;
  const own = h('div');
  ownErrorText(own, state.site.not_found_element);
  mount(main, h('h1', null, t('error.not_found')), own, box, ask, h('p', null, h('a', { href: '/' }, t('nav.home'))));
  void api.get<NotFoundInfo>(`not-found${qs({ path: q.path, type: q.type, id: q.id, lang: L() })}`).then((info) => {
    const parts: HTMLElement[] = [];
    if (info.deleted) {
      parts.push(h('div', { class: 'ew-notice ew-notice--warning', role: 'status' },
        h('p', null, t('notfound.deleted', { title: info.deleted.title || '–' })),
        info.deleted.can_restore ? h('p', null, h('a', { href: '/app/trash', class: 'ew-btn ew-btn--secondary' }, t('notfound.to_trash'))) : null));
    }
    if (info.suggestions.length) {
      parts.push(h('section', { 'aria-labelledby': 'ew-nf-sugg' }, h('h2', { id: 'ew-nf-sugg' }, t('notfound.suggestions')),
        h('ul', { class: 'ew-list' }, ...info.suggestions.map((s) => h('li', null, h('a', { href: s.path || `/${s.type === 'element' ? 'e' : 'c'}/${s.id}` }, s.title))))));
    } else if (!info.deleted) {
      parts.push(h('p', null, t('notfound.search_hint'), ' ', h('a', { href: `/app/search${qs({ q: (q.path ?? '').split('/').pop()?.replace(/-/g, ' ') })}` }, t('notfound.search'))));
    }
    box.replaceChildren(...parts);
  }).catch(() => undefined);
}

/** ownErrorText puts the content of the page chosen for an error ("not
 * found", "no permission") into box, read with the rights of the reader; if
 * there is none or the reader may not see it, the standard text stays. */
function ownErrorText(box: HTMLElement, id: number | undefined): void {
  if (!id) return;
  void api.get<{ html: string }>(`elements/${id}${qs({ lang: L() })}`).then((v) => {
    if (v.html) box.replaceChildren(trustedHTML(v.html));
  }).catch(() => undefined);
}

/** loginRequired asks a guest to sign in. */
function loginRequired(main: HTMLElement): void {
  const next = encodeURIComponent(location.pathname + location.search);
  mount(main, h('h1', null, t('error.login_required')), h('p', null, t('error.login_required_text')),
    h('a', { href: `/app/login?next=${next}`, class: 'ew-btn ew-btn--primary' }, t('auth.login')));
}

export function errorPage(main: HTMLElement, e: unknown, target?: { type: string; id: number }): void {
  if (e instanceof ApiError && e.status === 401) {
    loginRequired(main);
    return;
  }
  if (e instanceof ApiError && e.status === 404 && target) {
    notFoundPage(main, target);
    return;
  }
  if (e instanceof ApiError && (e.status === 404 || e.status === 403)) {
    const text = h('div', null, h('p', null, e.message));
    ownErrorText(text, e.status === 404 ? state.site.not_found_element : state.site.forbidden_element);
    mount(main, h('h1', null, t(e.status === 404 ? 'error.not_found' : 'error.forbidden')), text, h('a', { href: '/' }, t('nav.home')));
    return;
  }
  mount(main, h('h1', null, t('error.title')), h('p', { role: 'alert' }, errorText(e)));
}

function tagList(tags: string[]): HTMLElement | null {
  if (!tags?.length) return null;
  return h('ul', { class: 'ew-tags', 'aria-label': t('common.tags') }, ...tags.map((tg) => h('li', null, h('a', { href: `/app/search?tags=${encodeURIComponent(tg)}`, class: 'ew-tag' }, `#${tg}`))));
}

// ---------------------------------------------------------------- home

export async function homeView(ctx: RouteCtx): Promise<void> {
  // the own dashboard as the start page (ui.dashboard_home); the start page
  // of the site stays at /start
  if (state.user && state.site.dashboard_home) {
    navigate('/app/dashboard', { replace: true });
    return;
  }
  await siteHomeView(ctx);
}

/** siteHomeView is the start page of the site (/start, and / unless the
 * dashboard is the start page): the page of the category Website, the root
 * (decision of the project owner, 02.12.2026) – its default elements, and
 * the top-level categories as its subcategories. */
export async function siteHomeView(ctx: RouteCtx): Promise<void> {
  await categoryView({ ...ctx, params: { ...ctx.params, id: '0' } });
}

// ---------------------------------------------------------------- category

/** Label of the classification (internal and above) on every page of the category. */
export function classificationNotice(c: Category): HTMLElement | null {
  const l = c.effective_classification ?? 0;
  if (l < 1) return null;
  return h('p', { class: `ew-classification ew-classification--${l}`, role: 'note' }, h('strong', null, t(`class.level.${l}`)), l >= 2 ? ` – ${t(`class.notice.${l}`)}` : null);
}

/** Notice on pages of archived categories (read-only). */
export function archivedNotice(c: Category): HTMLElement | null {
  if (!c.archived) return null;
  return h('p', { class: 'ew-notice ew-notice--info ew-archived', role: 'note' }, h('strong', null, t('archive.notice_title')), ' ', t('archive.notice'));
}

interface CategoryResponse {
  category: Category;
  breadcrumbs: Category[];
  elements: ElementSummary[];
  /** the space of the category (null if its top level is not visible) */
  space?: SpaceInfo | null;
}

function crumbs(bc: Category[], last?: { title: string; href?: string }, between?: { title: string; href: string }): HTMLElement {
  const items: { title: string; href?: string }[] = bc.map((c) => ({ title: pick(c.titles, L(), D()), href: `/c/${c.id}` }));
  if (between) items.push(between);
  if (last) items.push(last);
  return breadcrumbs([{ title: t('nav.home'), href: '/' }, ...items]);
}

export async function categoryView({ params, main }: RouteCtx): Promise<void> {
  const id = Number(params.id);
  let data: CategoryResponse;
  let subs: Category[];
  try {
    [data, subs] = await Promise.all([api.get<CategoryResponse>(`categories/${id}`), api.get<Category[]>(`categories?parent=${id}`)]);
  } catch (e) {
    setContext(0, [], []);
    errorPage(main, e, { type: 'category', id });
    return;
  }
  // the category Website is the shell of the site that everybody opens: a
  // guest who may see nothing in it is asked to sign in
  if (id === 0 && !state.user && !data.elements.length && !subs.length) {
    setContext(0, [], []);
    loginRequired(main);
    return;
  }
  const c = data.category;
  // the featured pages of this page are blocks: known before the positions fill
  const cp: CategoryPage = { category: c, elements: data.elements, subs };
  setShownCategory(cp);
  forgetFeatured();
  invalidatePlacements();
  setContext(c.id, c.path, c.permissions, c.effective_template);
  pageShown({ kind: 'category', id: c.id });
  setParts(c.parts);
  setSpace(data.space ?? null);
  showReadableURL(c.urls, c.url);
  const title = pick(c.titles, L(), D());
  // the title is a block: placed nowhere, the page keeps a heading for screen readers
  const srTitle = h('h1', { class: 'sr-only ew-sr-title' }, title);
  let view: HTMLElement | null = null;
  let header: HTMLElement | null = null;
  const heading = () => {
    if (!view || !header) return;
    if (view.querySelector('h1:not(.ew-sr-title)')) srTitle.remove();
    else if (!srTitle.isConnected) header.prepend(srTitle);
  };
  // the page of a category is built like an element page, at the positions
  // of a page the template brings (decision of the project owner,
  // 30.11.2026); its notes go to the info bar
  const parts = new Map<string, Node | null>([['notices', infoNotes(classificationNotice(c), archivedNotice(c))]]);
  const cctx: PageContext = { category: cp, parts, path: () => crumbs(data.breadcrumbs, { title }) };
  const layout = elementLayout(cctx, document.createDocumentFragment(), heading);
  header = layout.header;
  view = h('article', { class: 'ew-category' }, ...layout.nodes);
  const extensions = h('div', { class: 'ew-extensions' });
  view.append(extensions);
  mount(main, view);
  void renderCategoryExtensions(extensions, c);
  // drafts of new elements and unpublished changes (editors)
  if (state.user && (can('create') || can('edit'))) {
    void api.get<Draft[]>(`drafts${qs({ category: c.id })}`).then((ds) => {
      if (!ds.length) return;
      view.append(h('section', { class: 'ew-section ew-drafts', 'aria-labelledby': 'ew-drafts-title' },
        h('h2', { id: 'ew-drafts-title' }, t('draft.list_title')),
        h('ul', { class: 'ew-plain-list' }, ...ds.map((d) => h('li', null,
          h('a', { href: d.element_id ? `/e/${d.element_id}/edit${qs({ lang: d.lang })}` : `/app/d/${d.id}/edit` }, d.title || t('element.untitled')),
          ' ', h('span', { class: 'ew-badge' }, d.element_id ? t('draft.changes') : t('draft.new')),
          d.publish_at ? h('span', { class: 'ew-badge ew-badge--info' }, ' ', t('draft.scheduled_for', { date: fmtDate(d.publish_at, state.lang) })) : null,
          h('span', { class: 'ew-meta' }, ' ', ...tParts('draft.updated', { user: personName(d.updated_by || d.created_by, d.updated_by_id), date: fmtDate(d.updated_at, state.lang) })))))));
    }).catch(() => undefined);
  }
}

/** The buttons to manage a category (edit mode): for editors the new
 * element, for managers a new subcategory, the settings (one page with
 * tabs) and the other actions in "More actions" (decision of the project
 * owner, 03.12.2026). */
function categoryManage(cp: CategoryPage): HTMLElement | null {
  if (!state.editMode) return null;
  const c = cp.category;
  const actions: HTMLElement[] = [];
  if (can('create')) actions.push(h('a', { href: `/c/${c.id}/new`, class: 'ew-btn ew-btn--primary' }, t('element.new')));
  // templates of extensions: shown once loaded, only if there are any
  if (can('create') && !c.site) {
    const holder = h('span', { hidden: true });
    actions.push(holder);
    void extensionTemplatesButton(c.id, invalidateTree).then((b) => { if (b) holder.replaceWith(b); });
  }
  // each action with the part of managing it needs (manage includes all;
  // the server checks each again); moving stays with manage itself
  // the category Website (category 0) is the root: its subcategories are
  // the top-level categories; it is never moved, deleted or copied (the
  // server refuses it too)
  const newTop = c.site && (can('manage') || hasPerm('core.categories.create_top'));
  if (newTop || (!c.site && canPart('core.categories.content'))) {
    actions.push(button(c.site ? t('category.new_root') : t('category.new_sub'), () => newCategoryDialog(c.site ? 0 : c.id), { variant: 'secondary' }));
  }
  if (canAnyPart()) actions.push(h('a', { href: `/c/${c.id}/settings`, class: 'ew-btn ew-btn--secondary' }, t('category.settings')));
  const more = moreActions(t('common.more_actions'), [
    state.site.languages.length > 1 && canPart('core.categories.settings') ? button([t('translation.title'), c.translations_up_to_date ? null : h('span', { class: 'ew-badge ew-badge--warn' }, ` ${c.translated_percent} %`)],
      () => categoryTranslationsDialog(c), { variant: 'link', ariaLabel: `${t('translation.title')}: ${c.translated_percent} %` }) : null,
    ...(c.site ? [] : [
      canPart('core.categories.look') ? button(t('category.arrange'), () => arrangeCategoryDialog(c), { variant: 'link' }) : null,
      can('manage') ? button(t('common.move'), () => moveCategoryDialog(c), { variant: 'link' }) : null,
      canPart('core.categories.content') ? button(t('common.duplicate'), () => duplicateCategoryDialog(c), { variant: 'link' }) : null,
      canPart('core.categories.delete') ? button(t('common.delete'), () => void deleteCategory(c), { variant: 'link' }) : null,
    ]),
  ]);
  if (more) actions.push(more);
  return actions.length ? h('div', { class: 'ew-actions' }, ...actions) : null;
}

/** The placement of a category (its start page first; on request also its
 * pages and subcategories), the same as in its settings. */
function arrangeCategoryDialog(c: Category): void {
  void (async () => {
    let handle: { close: () => void } | null = null;
    const editor = await placementEditor('category', String(c.id), {
      heading: false, schematic: true, onSaved: () => { handle?.close(); forgetFeatured(); navigate(location.pathname + location.search, { replace: true }); },
    });
    handle = openDialog(t('category.arrange_title', { title: pick(c.titles, L(), D()) }), [h('p', { class: 'ew-help' }, t('category.arrange_help')), editor], [], { wide: true });
  })();
}

/** The blocks of category pages (views/category.ts) with the parts of this file. */
export function registerCategoryPageBlocks(): void {
  registerCategoryBlocks(categoryManage,
    // the description is Markdown, shown as the server cleaned it
    (cp) => [pick(cp.category.descriptions_html ?? {}, L(), D()) ? trustedHTML(pick(cp.category.descriptions_html ?? {}, L(), D()), 'ew-lead ew-content') : null, tagList(cp.category.tags)],
    // the title: that of the first default element in the content, else the
    // name of the category (decision of the project owner, 30.11.2026)
    async (cp) => h('h1', null, state.editMode ? h('span', { class: 'ew-num' }, `${cp.category.number} `) : null,
      (await firstDefaultElement())?.title ?? pick(cp.category.titles, L(), D())),
    (cp) => watchButton('category', cp.category.id, pick(cp.category.titles, L(), D())),
    (cp) => (cp.category.feed && cp.category.feed !== 'off' ? feedButton(`/api/v1/feeds/categories/${cp.category.id}`, pick(cp.category.titles, L(), D())) : null));
  setSubcategoriesRender((cp) => {
    const edit = state.editMode && can('manage');
    return h('section', { class: 'ew-section', 'aria-labelledby': 'ew-subs-title' },
      h('h2', { id: 'ew-subs-title' }, t('category.subcategories')),
      h('ul', { class: 'ew-cards' }, ...cp.subs.map((s, i) => h('li', { class: 'ew-card' },
        h('h3', null, h('a', { href: `/c/${s.id}` }, pick(s.titles, L(), D()))),
        pick(s.descriptions_html ?? {}, L(), D()) ? trustedHTML(pick(s.descriptions_html ?? {}, L(), D()), 'ew-card-desc ew-content') : null,
        h('p', { class: 'ew-meta' }, t('category.counts', { pages: s.element_count })),
        edit ? reorderButtons(cp.category.id, cp.subs, i) : null))));
  });
}

/** Up/down buttons that change the order of sibling categories. */
export function reorderButtons(parent: number, siblings: Category[], i: number): HTMLElement {
  const title = pick(siblings[i].titles, L(), D());
  const move = async (delta: number) => {
    const ids = siblings.map((x) => x.id);
    [ids[i], ids[i + delta]] = [ids[i + delta], ids[i]];
    try {
      await api.post(`categories/${parent}/reorder`, { order: ids });
      invalidateTree();
      toast(t('category.reordered'));
      navigate(location.pathname, { replace: true });
    } catch (e) {
      toast(errorText(e), 'error');
    }
  };
  return h('div', { class: 'ew-actions' },
    i > 0 ? button(t('category.move_up'), () => void move(-1), { variant: 'link', ariaLabel: t('category.move_up_named', { title }) }) : null,
    i < siblings.length - 1 ? button(t('category.move_down'), () => void move(1), { variant: 'link', ariaLabel: t('category.move_down_named', { title }) }) : null);
}

// the user menu offers a new top-level category (components/widgets.ts)
document.addEventListener('ewiki:new-top-category', () => newCategoryDialog(0));

export function newCategoryDialog(parent: number): void {
  void (async () => {
    const parentPick = await categorySelect({ selected: parent, perm: 'manage', noneLabel: hasPerm('core.categories.create_top') ? t('category.top_level') : undefined });
    const parentSel = parentPick.control;
    const titles = langFields(t('common.title'), {}, { required: true });
    const descs = langFields(t('common.description'), {}, { markdown: true });
    const tags = textInput({ name: 'tags' });
    const tagsField = field(t('common.tags'), tags, { help: t('common.tags_help') });
    // a category offered as template: structure, settings, permissions and
    // page templates (its description and tags come with it)
    let templates: Category[] = [];
    try { templates = await api.get<Category[]>('categories/templates'); } catch { /* none */ }
    const from = select([{ value: '0', label: t('space.template_none') }, ...templates.map((x) => ({ value: String(x.id), label: pick(x.titles, L(), D()) }))], '0');
    const pages = checkbox(t('space.with_pages'), false, { help: t('space.with_pages_help') });
    // the tab "Permissions" as for an existing category (decision of the
    // project owner, 03.12.2026): on the top level reading by all signed-in
    // people is filled in; a template brings its own permissions
    const rules = await initialRulesEditor((Number(parentSel.value) || 0) === 0, 'category', Number(parentSel.value) || 0);
    const fromTemplate = h('p', { class: 'ew-notice ew-notice--info', role: 'note' }, t('category.rules_from_template'));
    const sync = () => {
      const tpl = from.value !== '0'; descs.el.hidden = tpl; tagsField.hidden = tpl; pages.el.hidden = !tpl;
      rules.el.hidden = tpl; fromTemplate.hidden = !tpl;
      rules.setTopLevel((Number(parentSel.value) || 0) === 0);
    };
    parentSel.addEventListener('change', () => void rules.setPlace(Number(parentSel.value) || 0));
    from.addEventListener('change', sync);
    parentSel.addEventListener('change', sync);
    sync();
    const general = h('div', null, parentPick.field(t('category.parent')),
      templates.length ? field(t('space.from_template'), from, { help: t('space.from_template_help') }) : null, templates.length ? pages.el : null,
      titles.el, descs.el, tagsField);
    const tabbed = tabs(t('category.tabs'), [{ label: t('category.tab_general'), panel: general }, { label: t('category.tab_rights'), panel: h('div', null, rules.el, fromTemplate) }]);
    formDialog(t('category.new'), tabbed.nodes, t('common.create'), async () => {
      // the title is on the first tab: show it when it is missing
      if (!Object.values(titles.get()).some((v) => v.trim())) {
        tabbed.choose(0);
        throw new Error(t('category.title_required'));
      }
      const parentId = Number(parentSel.value) || 0;
      const c = from.value !== '0'
        ? await api.post<Category>('categories/from-template', { template_id: Number(from.value), parent_id: parentId, titles: titles.get(), with_pages: pages.input.checked })
        : await api.post<Category>('categories', {
          parent_id: parentId || null, titles: titles.get(), descriptions: descs.get(), tags: splitTags(tags.value), original_lang: L(),
          rules: rules.value().map(({ subject_type, subject_id, permissions, actions }) => ({ subject_type, subject_id, permissions, actions })),
        });
      invalidateTree();
      toast(t('category.created'));
      navigate(`/c/${c.id}`);
    }, { wide: true });
  })();
}

/** Translation state of a category: progress per language, translate, confirm. */
function categoryTranslationsDialog(c: Category): void {
  const name = pick(c.titles, L(), D());
  const after = () => { invalidateTree(); navigate(location.pathname, { replace: true }); };
  const rows = c.translations.map((tr) => h('tr', null,
    h('th', { scope: 'row' }, langName(tr.lang)),
    h('td', null, h('span', { class: ['ew-badge', `ew-badge--${tr.status}`] }, t(`translation.${tr.status}`)),
      tr.status === 'outdated' ? h('span', { class: 'ew-help' }, ' ', t('translation.based_on', { rev: tr.based_on ?? 0 })) : null),
    h('td', { lang: tr.lang }, c.titles[tr.lang] || '–'),
    h('td', { class: 'ew-actions' },
      button(tr.status === 'missing' ? t('translation.create') : t('common.edit'), () => { dlg.close(); translateCategoryDialog(c, tr.lang, after); },
        { variant: 'link', ariaLabel: `${tr.status === 'missing' ? t('translation.create') : t('common.edit')}: ${langName(tr.lang)}` }),
      tr.status === 'outdated' ? button(t('languages.confirm'), async () => {
        try { await api.put(`categories/${c.id}/translations/${tr.lang}`, { confirm: true }); toast(t('languages.confirmed')); dlg.close(); after(); } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'link', ariaLabel: `${t('languages.confirm')}: ${langName(tr.lang)}` }) : null)));
  const dlg = openDialog(t('translation.category_title', { title: name }), h('div', null,
    h('p', null, h('progress', { max: '100', value: String(c.translated_percent), 'aria-label': t('translation.progress') }), ' ',
      t('translation.percent', { percent: c.translated_percent }), ' ',
      c.translations_up_to_date ? h('span', { class: 'ew-badge ew-badge--ok' }, t('translation.all_current')) : h('span', { class: 'ew-badge ew-badge--warn' }, t('translation.needs_work'))),
    h('p', { class: 'ew-help' }, t('translation.category_help')),
    h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('translation.title')),
      h('thead', null, h('tr', null, ...[t('common.language'), t('common.status'), t('common.title'), t('common.actions')].map((x) => h('th', { scope: 'col' }, x)))),
      h('tbody', null, ...rows))), [], { wide: true });
}

/** Translates title and description of a category into one language (original shown for reference). */
function translateCategoryDialog(c: Category, lang: string, done: () => void): void {
  const orig = c.original_lang || D();
  const title = textInput({ value: c.titles[lang] ?? '', lang, maxlength: 200 });
  const desc = markdownArea({ value: c.descriptions[lang] ?? '', rows: 4, lang });
  const isOrig = lang === orig;
  formDialog(t('translation.category_translate', { lang: langName(lang) }), [
    isOrig ? null : h('dl', { class: 'ew-facts' },
      h('dt', null, t('translation.original_in', { lang: langName(orig) })), h('dd', { lang: orig }, c.titles[orig] ?? ''),
      c.descriptions_html?.[orig] ? h('dt', null, t('common.description')) : null, c.descriptions_html?.[orig] ? h('dd', { lang: orig }, trustedHTML(c.descriptions_html[orig], 'ew-content')) : null),
    field(t('common.title'), title, { required: isOrig, help: isOrig ? undefined : t('translation.empty_removes') }),
    field(t('common.description'), desc),
  ], t('common.save'), async () => {
    await api.put(`categories/${c.id}/translations/${lang}`, { title: title.value, description: desc.value });
    toast(t('common.saved'));
    done();
  }, { wide: true });
}

export function splitTags(s: string): string[] {
  return s.split(/[,\s]+/).map((x) => x.trim()).filter(Boolean);
}

function moveCategoryDialog(c: Category): void {
  void (async () => {
    const pickTarget = await categorySelect({ selected: c.parent_id ?? 0, perm: 'create', noneLabel: hasPerm('core.categories.arrange_top') ? t('category.top_level') : undefined, exclude: c.id });
    formDialog(t('category.move_title', { title: pick(c.titles, L(), D()) }), pickTarget.field(t('category.new_parent')), t('common.move'), async () => {
      await api.post(`categories/${c.id}/move`, { parent_id: pickTarget.value() });
      invalidateTree();
      toast(t('category.moved'));
      navigate(`/c/${c.id}`);
    });
  })();
}

function duplicateCategoryDialog(c: Category): void {
  void (async () => {
    const pickTarget = await categorySelect({ selected: c.parent_id ?? 0, perm: 'create', noneLabel: hasPerm('core.categories.arrange_top') ? t('category.top_level') : undefined });
    formDialog(t('category.duplicate_title', { title: pick(c.titles, L(), D()) }),
      [h('p', null, t('category.duplicate_help')), pickTarget.field(t('category.target'))], t('common.duplicate'), async () => {
        const n = await api.post<Category>(`categories/${c.id}/duplicate`, { parent_id: pickTarget.value() });
        invalidateTree();
        toast(t('category.duplicated'));
        navigate(`/c/${n.id}`);
      });
  })();
}

async function deleteCategory(c: Category): Promise<void> {
  if (!(await confirmDialog(t('category.delete_confirm', { title: pick(c.titles, L(), D()) }), t('common.delete'), true))) return;
  try {
    await api.del(`categories/${c.id}`);
    invalidateTree();
    toast(t('category.deleted'));
    navigate(c.parent_id ? `/c/${c.parent_id}` : '/');
  } catch (e) {
    toast(errorText(e), 'error');
  }
}

// ---------------------------------------------------------------- element

function fallbackNotice(el: ElementView): HTMLElement | null {
  if (!el.fallback) return null;
  return h('p', { class: 'ew-notice-inline', role: 'note' },
    t('element.fallback', { lang: langName(el.lang), shown: langName(el.shown_lang) }), ' ',
    state.editMode && el.permissions?.includes('edit') ? h('a', { href: `/e/${el.id}/edit?lang=${el.lang}` }, t('element.translate_now')) : null);
}

function statusLabel(s: string): string {
  return t(`translation.${s}`);
}

function translationPanel(el: ElementView): HTMLElement {
  const canEdit = el.permissions?.includes('edit');
  return h('section', { class: 'ew-panel', 'aria-labelledby': 'ew-tr-title' },
    h('h2', { id: 'ew-tr-title' }, t('translation.title')),
    el.translations.length < 2 ? null : h('p', null, h('progress', { max: '100', value: String(el.translated_percent), 'aria-label': t('translation.progress') }), ' ',
      t('translation.percent', { percent: el.translated_percent }), ' ',
      el.up_to_date ? h('span', { class: 'ew-badge ew-badge--ok' }, t('translation.all_current')) : h('span', { class: 'ew-badge ew-badge--warn' }, t('translation.needs_work'))),
    h('div', { class: 'ew-table-wrap', role: 'region', 'aria-label': t('translation.title'), tabindex: '0' }, h('table', { class: 'ew-table' },
      h('caption', { class: 'sr-only' }, t('translation.title')),
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('common.language')), h('th', { scope: 'col' }, t('common.status')), h('th', { scope: 'col' }, t('common.revision')), h('th', { scope: 'col' }, h('span', { class: 'sr-only' }, t('common.actions'))))),
      h('tbody', null, ...el.translations.map((tr) => h('tr', null,
        h('th', { scope: 'row' }, langName(tr.lang)),
        h('td', null, h('span', { class: ['ew-badge', `ew-badge--${tr.status}`] }, statusLabel(tr.status)),
          tr.status === 'outdated' ? h('span', { class: 'ew-help' }, ' ', t('translation.based_on', { rev: tr.source_rev ?? 0 })) : null),
        h('td', null, tr.rev ? String(tr.rev) : '–'),
        h('td', null, canEdit ? h('a', { href: `/e/${el.id}/edit?lang=${tr.lang}` }, tr.status === 'missing' ? t('translation.create') : t('common.edit')) : null)))))));
}

export async function elementView({ params, main }: RouteCtx): Promise<void> {
  const id = Number(params.id);
  let el: ElementView;
  let cat: CategoryResponse;
  try {
    // ?mp=INDEX-PAGE: a page of a macro list (link of its page navigation)
    el = await api.get<ElementView>(`elements/${id}${qs({ lang: L(), mp: new URLSearchParams(location.search).get('mp') })}`);
    cat = await api.get<CategoryResponse>(`categories/${el.category_id}`);
  } catch (e) {
    setContext(0, [], []);
    errorPage(main, e, { type: 'element', id });
    return;
  }
  // a link element (content.Linker): readers go where it leads at once;
  // people who may edit it see the entry with a note (and the editing mode
  // never leaves). Only a path of the wiki or an http(s) address is followed.
  if (el.link && !state.editMode && !el.permissions?.includes('edit') && /^(https?:\/\/|\/(?![/\\]))/i.test(el.link)) {
    if (el.link.startsWith('/')) navigate(el.link, { replace: true });
    else location.replace(el.link);
    return;
  }
  // a page from another category: the page shows the original (its title,
  // content, translations and actions, with the permissions of the reader)
  // in the place of the reference, which keeps its category, path and
  // layout (decision of the project owner, 30.11.2026)
  // An element type may show other pages in its place the same way: a
  // handbook shows its chapters (registerShownPage); the trail is the step
  // between the category and the page shown (the handbook in the path).
  let ref: ElementView | undefined;
  let trail: { title: string; href: string } | undefined;
  if (el.source) {
    ref = el;
    try {
      el = await api.get<ElementView>(`elements/${el.source.id}${qs({ lang: L() })}`);
    } catch { /* gone meanwhile: the reference shows its note */ }
  } else {
    const shown = await pageShownBy(el, new URLSearchParams(location.search)).catch(() => null);
    if (shown && shown.view.id !== el.id) {
      ref = el;
      trail = shown.trail;
      el = shown.view;
    }
  }
  setContext(ref?.category_id ?? el.category_id, cat.category.path, el.permissions, cat.category.effective_template, ref?.id ?? el.id);
  pageShown({ kind: 'element', id: el.id });
  setSpace(cat.space ?? null);
  showReadableURL((ref ?? el).urls, (ref ?? el).url);
  const edit = state.editMode;
  // page views are counted per page and day only (no people)
  if (!edit) void api.post(`elements/${(ref ?? el).id}/view`).catch(() => undefined);
  const target = { type: 'element' as const, id: el.id, title: el.title, categoryId: el.category_id, elementType: el.type };
  // the content is the block core.element.body (once per page)
  const parts = new Map<string, Node | null>();
  const ectx = { target, view: el, ref, parts, path: () => crumbs([...cat.breadcrumbs, cat.category], { title: el.title }, trail) };
  // the title is a block: placed nowhere, the page keeps a heading for
  // screen readers
  const srTitle = h('h1', { class: 'sr-only ew-sr-title' }, el.title);
  let article: HTMLElement | null = null;
  let header: HTMLElement | null = null;
  const heading = () => {
    if (!article || !header) return;
    if (article.querySelector('h1:not(.ew-sr-title)')) srTitle.remove();
    else if (!srTitle.isConnected) header.prepend(srTitle);
  };
  // the widget of the page (blog, FAQ …) may hand its controls to the page
  expectWidgetControls(el.id);
  const body = trustedHTML(el.html);
  parts.set('body', body);
  // the notes on the page go to the info bar
  parts.set('notices', infoNotes(
    classificationNotice({ ...cat.category, effective_classification: Math.max(cat.category.effective_classification ?? 0, el.classification ?? 0) }),
    archivedNotice(cat.category),
    el.hidden && el.permissions?.includes('edit') ? h('p', { class: 'ew-notice ew-notice--info', role: 'note' }, t('element.hidden_note')) : null,
    el.link && el.permissions?.includes('edit') ? h('p', { class: 'ew-notice ew-notice--info', role: 'note' }, t('element.link_note')) : null,
    ref && ref.id !== el.id ? h('p', { class: 'ew-notice ew-notice--info', role: 'note' }, t('element.ref_note'), ' ',
      h('a', { href: el.url || `/e/${el.id}`, class: 'ew-btn ew-btn--secondary ew-btn--small' }, t('element.open_original'))) : null,
    elementRightsNote(el),
    fallbackNotice(el),
    edit ? translationPanel(el) : null));
  if (!widgetControlsClaimed(el.id)) settleWidgetControls(el.id);
  const layout = elementLayout(ectx, body, heading);
  header = layout.header;
  article = h('article', { class: 'ew-element', lang: el.shown_lang }, ...layout.nodes);
  mount(main, article);
  // link of an access request (?rights=1): open the rights of the page
  const r = ref ?? el;
  if (new URLSearchParams(location.search).get('rights') === '1' && r.permissions?.includes('grant')) {
    void elementRightsDialog(r.id, r.title, () => navigate(`/e/${r.id}`, { replace: true }));
  }
}

/** The notes of a page for its info bar (null without any). */
function infoNotes(...notes: (Node | null)[]): HTMLElement | null {
  const have = notes.filter((n): n is Node => !!n);
  return have.length ? h('div', { class: 'ew-page-notes' }, ...have) : null;
}

/** The layout of an element page, read or edited: the rows and areas of
 * the template (its own layout or the default of the core) with the
 * positions it brings. The content is in the page at once (widgets in it
 * start right away; the filling of the position only places blocks around
 * it). Areas with nothing in them take no room: while the page is read, the
 * areas of the editing are empty. header: the area of the title (where the
 * page keeps a heading for screen readers when no title is placed). */
function elementLayout(ctx: PageContext, content: Node, filled?: () => void): { nodes: (Node | null)[]; header: HTMLElement } {
  const layout = activePageLayout();
  let header: HTMLElement | null = null;
  const rows = layout.rows.map((r) => h('div', { class: 'ew-page-row', 'data-page-row': r.id }, ...r.blocks.map((b) => {
    const el = h('div', { class: ['ew-page-block', `ew-page-block--${b.layout === 'row' ? 'row' : 'column'}`, `ew-page-align--${b.align}`], 'data-page-block': b.id },
      ...b.positions.map((p) => {
        if (p !== 'element-content') return pagePositionContainer(p as PagePosition, ctx, filled);
        const c = pagePositionContainer('element-content', ctx, filled);
        c.append(content);
        return c;
      }));
    for (const [k, v] of Object.entries(blockStyle(b))) el.style.setProperty(k, v);
    if (b.positions.includes('element-header')) { el.classList.add('ew-page-header'); header = el; }
    return el;
  })));
  // without the title area the heading for screen readers goes to the first area
  header ??= rows[0]?.querySelector<HTMLElement>('.ew-page-block') ?? h('div');
  return { header, nodes: rows };
}

/** The blocks of the core on element pages: title, management (edit mode),
 * watching and the page information. */
export function registerElementBlocks(): void {
  // the path and the title; the title bar holds both (with a background
  // per category through its options) and stands in for them when placed
  registerSlot({ id: 'core.element.path', kind: 'element', position: 'element-header', order: 5, label: () => t('block.core.element.path'),
    replacedBy: ['core.element.titlebar'], render: (_p, _k, c) => (c?.view ? c.path?.() ?? null : null) });
  registerSlot({ id: 'core.element.title', kind: 'element', position: 'element-header', order: 10, label: () => t('block.core.element.title'),
    replacedBy: ['core.element.titlebar'], render: (_p, _k, c) => (c?.view ? h('h1', null, c.view.title) : null) });
  // the preview picture of the page (e.g. at the top of a blog post in the
  // layout of its type); the title says what the page is, so it is decoration
  registerSlot({ id: 'core.element.image', kind: 'element', position: '', order: 7, label: () => t('block.core.element.image'),
    render: (_p, _k, c) => {
      const img = c?.view?.preview_image ?? '';
      if (!img) return null;
      const src = img.includes('/') ? img : `/api/v1/files/${encodeURIComponent(img)}`;
      if (!src.startsWith('/') || src.startsWith('//')) return null; // only pictures of the wiki
      return h('figure', { class: 'ew-element-image' }, h('img', { src, alt: '', loading: 'lazy' }));
    } });
  registerSlot({ id: 'core.element.titlebar', kind: 'element', position: '', order: 8, label: () => t('block.core.element.titlebar'),
    render: (_p, _k, c) => (c?.view ? h('div', { class: 'ew-titlebar' }, c.path?.() ?? null, h('h1', null, c.view.title)) : null) });
  registerSlot({ id: 'core.element.manage', kind: 'element', position: 'element-toolbar', order: 10, always: true, label: () => t('block.core.element.manage'),
    render: (_p, _k, c) => (c?.ref && c.view ? refActions(c.ref, c.view) : c?.view ? manageActions(c.view) : null) });
  registerSlot({ id: 'core.element.watch', kind: 'element', position: 'element-toolbar', order: 20, label: () => t('block.core.element.watch'),
    render: (_p, _k, c) => (c?.view ? watchButton('element', c.view.id, c.view.title) : null) });
  // the content of the page: in the main area (blocks can go before or after it)
  registerSlot({ id: 'core.element.body', kind: 'element', position: 'element-content', order: 50, always: true, single: true, editing: 'also', label: () => t('block.core.element.body'),
    render: (_p, _k, c) => c?.parts?.get('body') ?? null });
  // the info bar: the notes on the page while it is read, the notices and
  // problems while it is edited
  registerSlot({ id: 'core.element.notices', kind: 'element', position: 'element-info', order: 10, always: true, single: true, editing: 'also', label: () => t('block.core.element.notices'),
    render: (_p, _k, c) => c?.parts?.get('notices') ?? null });
  registerSlot({ id: 'core.element.info', kind: 'element', position: 'element-footer', order: 10, label: () => t('block.core.element.info'),
    render: (_p, _k, c) => (c?.view ? elementInfo(c.view) : null) });
  // the parts of the editing, shown only while the page is edited; each
  // exists once per page (it keeps what was typed)
  // (ids written out: the documentation check finds them)
  const part = (id: string, position: PagePosition, order: number, always = false) => {
    const name = id.slice('core.editor.'.length);
    registerSlot({ id, kind: 'element', position, order, always, editing: 'only', label: () => t(`block.${id}`), render: (_p, _k, c) => c?.parts?.get(name) ?? null });
  };
  part('core.editor.title', 'element-header', 10, true);
  part('core.editor.format', 'element-format', 10, true);
  part('core.editor.tags', 'element-fields', 10);
  part('core.editor.fields', 'element-fields', 20, true); // required properties must stay reachable
  part('core.editor.original', 'element-fields', 30);
  part('core.editor.comment', 'element-fields', 40);
  part('core.editor.placement', 'element-fields', 50);
  part('core.editor.rights', 'element-fields', 60);
  part('core.editor.actions', 'element-controls', 10, true);
}

/** The page to edit or create an element: the same layout as the page
 * read (elementLayout), with the editing in the content and its parts in
 * the areas of the editing; the other blocks of the page show when placed
 * with "show while editing". */
function editorLayout(head: Node[], content: { labelId: string; box: HTMLElement }, parts: Record<string, Node | null>, page?: Partial<Pick<PageContext, 'view' | 'target' | 'path'>>): (Node | null)[] {
  // the heading and the title (type, template …) in the head of the page,
  // where the page shows its title; then formatting bar and text as before
  const title = h('div', { class: 'ew-editor-head' }, ...head);
  const body = h('div', { class: 'ew-field ew-editor-content' }, h('span', { class: 'ew-label', id: content.labelId }, t('core.html.content')), content.box);
  const ctx: PageContext = { ...page, editing: true, parts: new Map(Object.entries({ ...parts, title, body })) };
  return elementLayout(ctx, body).nodes;
}

/** Checks title, content and properties before saving: all problems at
 * once in the info bar, the focus on the first place to fix. */
function checkAll(box: HTMLElement, title: HTMLInputElement, editorBox: HTMLElement, editor: EditorInstance, fields: { el: HTMLElement; validate: () => string | null }): boolean {
  const problems: { text: string; target?: HTMLElement | null }[] = [];
  if (!title.value.trim()) problems.push({ text: t('error.title_required'), target: title });
  const inEditor = editor.validate?.();
  if (inEditor) problems.push({ text: inEditor, target: editorBox });
  const inFields = fields.validate();
  if (inFields) problems.push({ text: inFields, target: fields.el });
  showProblems(box, problems);
  box.querySelector<HTMLElement>('a')?.click();
  return !problems.length;
}

/** The problems found before saving, in the info bar: a list with a link to
 * each place, so it stays until it is fixed (WCAG 3.3.1, 3.3.3). */
function showProblems(box: HTMLElement, problems: { text: string; target?: HTMLElement | null }[]): void {
  if (!problems.length) { box.replaceChildren(); return; }
  box.replaceChildren(h('p', null, t('editor.problems')), h('ul', null, ...problems.map((p) => h('li', null, p.target
    ? h('a', { href: '#', onclick: (ev: Event) => { ev.preventDefault(); const f = p.target!.matches('input, select, textarea, [tabindex]') ? p.target! : p.target!.querySelector<HTMLElement>('input, select, textarea, [contenteditable=true], [tabindex]') ?? p.target!; f.focus(); } }, p.text)
    : p.text))));
}

/** The buttons to manage an element page (edit mode only). */
function manageActions(el: ElementView): HTMLElement | null {
  if (!state.editMode) return null;
  const actions: HTMLElement[] = [];
  if (can('edit')) actions.push(h('a', { href: `/e/${el.id}/edit?lang=${L()}`, class: 'ew-btn ew-btn--primary' }, t('common.edit')));
  actions.push(h('a', { href: `/e/${el.id}/history`, class: 'ew-btn ew-btn--secondary' }, t('element.history')));
  if (can('edit')) actions.push(button(t('element.properties'), () => void tagsDialog(el), { variant: 'secondary' }));
  if (can('delete')) actions.push(button(t('common.move'), () => moveElementDialog(el), { variant: 'secondary' }));
  actions.push(button(t('common.duplicate'), () => void duplicateElement(el), { variant: 'secondary' }));
  if (can('edit')) actions.push(expiryButton(el));
  // change the type: only when the element has a compatible type (asked once in the edit mode)
  if (can('edit')) {
    const slot = h('span', { class: 'ew-actions-slot' });
    actions.push(slot);
    void api.get<{ id: string; labels: Record<string, string> }[]>(`elements/${el.id}/types`).then((list) => {
      if (list.length) slot.replaceWith(button(t('element.change_type'), () => changeTypeDialog(el, list), { variant: 'secondary' }));
      else slot.remove();
    }).catch(() => slot.remove());
  }
  if (el.permissions?.includes('grant')) {
    actions.push(button(t('erights.button'), () => void elementRightsDialog(el.id, el.title, () => navigate(location.pathname + location.search, { replace: true })), { variant: 'secondary' }));
  }
  const arrange = arrangeButton(el);
  if (arrange) actions.push(arrange);
  if (can('delete')) actions.push(button(t('common.delete'), () => void deleteElement(el), { variant: 'danger' }));
  return h('span', { class: 'ew-actions-part' }, ...actions);
}

/** The buttons of a page from another category (edit mode only): editing
 * and the history belong to the original (with the permissions there; back
 * here after saving), the rest to the reference in this category (which
 * page it shows, its properties with the box for the start page, moving,
 * deleting, its layout). */
function refActions(ref: ElementView, orig: ElementView): HTMLElement | null {
  if (!state.editMode) return null;
  const mine = (p: string) => !!ref.permissions?.includes(p);
  const actions: HTMLElement[] = [];
  if (ref.id !== orig.id) {
    if (orig.permissions?.includes('edit')) actions.push(h('a', { href: `/e/${orig.id}/edit${qs({ lang: L(), back: ref.source ? `/e/${ref.id}` : `/e/${ref.id}?chapter=${orig.id}` })}`, class: 'ew-btn ew-btn--primary' }, t('element.edit_original')));
    actions.push(h('a', { href: `/e/${orig.id}/history`, class: 'ew-btn ew-btn--secondary' }, t('element.history')));
  }
  if (mine('edit')) {
    // a reference: which page it shows; a handbook (its chapters shown here): the handbook itself
    actions.push(h('a', { href: `/e/${ref.id}/edit?lang=${L()}`, class: 'ew-btn ew-btn--secondary' }, ref.source ? t('element.ref_change') : t('element.edit_named', { title: ref.title })));
    actions.push(button(t('element.properties'), () => void tagsDialog(ref), { variant: 'secondary' }));
  }
  if (mine('delete')) actions.push(button(t('common.move'), () => moveElementDialog(ref), { variant: 'secondary' }));
  const arrange = arrangeButton(ref);
  if (arrange && mine('edit')) actions.push(arrange);
  if (ref.permissions?.includes('grant')) {
    actions.push(button(t('erights.button'), () => void elementRightsDialog(ref.id, ref.title, () => navigate(location.pathname + location.search, { replace: true })), { variant: 'secondary' }));
  }
  if (mine('delete')) actions.push(button(t('common.delete'), () => void deleteElement(ref), { variant: 'danger' }));
  return actions.length ? h('span', { class: 'ew-actions-part' }, ...actions) : null;
}

/** "Arrange page": the placement of this one page (instance level), for
 * those who may edit it (a blog, a FAQ …: manage it). */
function arrangeButton(el: ElementView): HTMLElement | null {
  if (!state.user) return null;
  const instance = !!state.site.element_types.find((x) => x.id === el.type)?.instance;
  if (!instance && !can('edit')) return null;
  const b = button(t('placement.arrange'), () => {
    void (async () => {
      let handle: { close: () => void } | null = null;
      const editor = await placementEditor('instance', String(el.id), { heading: false, category: el.category_id, elementType: el.type, onSaved: () => handle?.close() });
      handle = openDialog(t('placement.title_instance', { title: el.title }), editor, [], { wide: true });
    })();
  }, { variant: 'secondary' });
  if (instance) {
    // managing the instance is checked by the server: show the button only if allowed
    b.hidden = true;
    void api.get(`placements/instance?target=${el.id}`).then(() => { b.hidden = false; }, () => undefined);
  }
  return b;
}

/** Tags, short address, author and revision of an element page. */
function elementInfo(el: ElementView): HTMLElement {
  return h('footer', { class: 'ew-meta' },
    tagList(el.tags),
    el.short_url ? h('p', null, t('shorturl.label'), ': ', h('a', { href: `/${el.short_url}` }, `${location.host}/${el.short_url}`)) : null,
    h('p', null, ...tParts('element.updated_by', { date: fmtDate(el.updated_at, L()), user: personName(el.updated_by, el.updated_by_id) }), ' · ', t('element.revision', { rev: el.rev }), ' · ',
      h('a', { href: `/e/${el.id}/history` }, t('element.history'))));
}

async function tagsDialog(el: ElementView): Promise<void> {
  // properties of an element: tags and short URL (element pages and the default page of a category)
  const input = tagInput(el.tags.join(', '));
  const short = shortURLInput(el.short_url);
  const only = shortOnlyBox(!!el.short_only);
  const img = previewImageInput(el.preview_image ?? '', { candidates: imagesOf(el.html) });
  const hidden = checkbox(t('element.hidden'), !!el.hidden, { help: t('element.hidden_help') });
  const start = await startPageBox(el);
  formDialog(t('element.properties'), [field(t('common.tags'), input, { help: t('common.tags_help') }),
    field(t('shorturl.label'), short, { help: t('shorturl.help', { origin: location.origin }) }), only.el, hidden.el, start?.el ?? null, img.el].filter((x): x is HTMLElement => !!x), t('common.save'), async () => {
    await api.patch(`elements/${el.id}`, { tags: splitTags(input.value), short_url: short.value, short_only: only.input.checked, preview_image: img.value(), hidden: hidden.input.checked });
    await start?.save();
    toast(t('common.saved'));
    navigate(location.pathname, { replace: true });
  });
}

/** The box "Show on the category start page" (decision of the project
 * owner, 30.11.2026): a shortcut for placing the element in the content of
 * its category, for the category itself only. Its state is read from the
 * placements of the category each time (an element placed there by hand is
 * ticked, so it is never placed twice); only those who may manage the
 * category see it. */
async function startPageBox(el: ElementView): Promise<{ el: HTMLElement; save: () => Promise<void> } | null> {
  let sp: { elements: number[]; manage: boolean };
  try { sp = await api.get(`categories/${el.category_id}/start-page`); } catch { return null; }
  if (!sp.manage) return null;
  const was = sp.elements.includes(el.id);
  const box = checkbox(t('element.start_page'), was, { help: t('element.start_page_help') });
  return {
    el: box.el,
    save: async () => {
      if (box.input.checked === was) return;
      await api.put(`categories/${el.category_id}/start-page/${el.id}`, { shown: box.input.checked });
      forgetFeatured();
      invalidatePlacements();
    },
  };
}

/** Changes the type of an element to a compatible one (each language gets
 * a new version; the old versions stay). */
function changeTypeDialog(el: ElementView, list: { id: string; labels: Record<string, string> }[]): void {
  const label = (x: { id: string; labels: Record<string, string> }) => x.labels[state.lang] ?? x.labels.en ?? x.id;
  const sel = select(list.map((x) => ({ value: x.id, label: label(x) })), list[0].id);
  formDialog(t('element.change_type_title', { title: el.title }), [h('p', { class: 'ew-help' }, t('element.change_type_help')), field(t('element.change_type_to'), sel)], t('element.change_type'), async () => {
    await api.put(`elements/${el.id}/type`, { type: sel.value });
    toast(t('element.type_changed'));
    navigate(`/e/${el.id}`, { replace: true });
  });
}

interface Lifecycle { due_at: string; action: string; target_category?: number; tag?: string; notify_days: number }

/** The button "Expiry date" (decision of the project owner, 11.12.2026; the
 * first part of the lifecycle rules): its label names a date that is set. */
function expiryButton(el: ElementView): HTMLElement {
  let current: Lifecycle | null = null;
  const btn = button(t('lifecycle.button'), () => void expiryDialog(el, current, (l) => { current = l; label(); }), { variant: 'secondary' });
  const label = () => { btn.textContent = current ? t('lifecycle.button_set', { date: fmtDate(current.due_at, state.lang) }) : t('lifecycle.button'); };
  void api.get<{ lifecycle: Lifecycle | null }>(`elements/${el.id}/lifecycle`).then((r) => { current = r.lifecycle; label(); }).catch(() => undefined);
  return btn;
}

/** A local date and time for input type=datetime-local. */
const localInput = (d: Date) => new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16);

async function expiryDialog(el: ElementView, current: Lifecycle | null, done: (l: Lifecycle | null) => void): Promise<void> {
  const due = textInput({ type: 'datetime-local', value: localInput(current ? new Date(current.due_at) : new Date(Date.now() + 30 * 86400000)), required: true });
  const action = select(['hide', 'move', 'tag', 'trash'].map((v) => ({ value: v, label: t(`lifecycle.choice_${v}`) })), current?.action ?? 'hide');
  const target = await categorySelect({ selected: current?.target_category ?? el.category_id, perm: 'create' });
  const tag = textInput({ value: current?.tag ?? '' });
  const days = textInput({ type: 'number', value: String(current?.notify_days ?? 7) });
  days.min = '0';
  days.max = '365';
  const targetField = target.field(t('lifecycle.target'));
  const tagField = field(t('lifecycle.tag'), tag);
  const show = () => { targetField.hidden = action.value !== 'move'; tagField.hidden = action.value !== 'tag'; };
  action.addEventListener('change', show);
  show();
  const remove = current ? button(t('lifecycle.remove'), async () => {
    try {
      await api.del(`elements/${el.id}/lifecycle`);
      toast(t('lifecycle.removed'));
      done(null);
      dlg.close();
    } catch (e) { toast(errorText(e), 'error'); }
  }, { variant: 'danger' }) : null;
  const dlg = formDialog(t('lifecycle.title', { title: el.title }), [h('p', { class: 'ew-help' }, t('lifecycle.help')), field(t('lifecycle.due'), due, { required: true }),
    field(t('lifecycle.action'), action), targetField, tagField, field(t('lifecycle.notify_days'), days), remove ? h('p', null, remove) : null].filter((x): x is HTMLElement => !!x), t('common.save'), async () => {
    const at = new Date(due.value);
    const r = await api.put<{ lifecycle: Lifecycle }>(`elements/${el.id}/lifecycle`, {
      due_at: at.toISOString(), action: action.value, target_category: action.value === 'move' ? target.value() : 0,
      tag: action.value === 'tag' ? tag.value.trim() : '', notify_days: Number(days.value) || 0,
    });
    toast(t('lifecycle.saved'));
    done(r.lifecycle);
  });
}

function moveElementDialog(el: ElementView): void {
  void (async () => {
    const pickTarget = await categorySelect({ selected: el.category_id, perm: 'create' });
    formDialog(t('element.move_title', { title: el.title }), pickTarget.field(t('category.target')), t('common.move'), async () => {
      await api.post(`elements/${el.id}/move`, { category_id: pickTarget.value() });
      toast(t('element.moved'));
      navigate(`/e/${el.id}`, { replace: true });
    });
  })();
}

async function duplicateElement(el: ElementView): Promise<void> {
  // a page with rights of its own: copy them too (otherwise everybody in the
  // category could read the copy)
  if (el.own_rules) {
    const withRights = checkbox(t('erights.copy_with'), true, { help: t('erights.copy_with_help') });
    formDialog(t('common.duplicate'), [withRights.el], t('common.duplicate'), async () => {
      const n = await api.post<ElementSummary>(`elements/${el.id}/duplicate`, { category_id: 0, with_rights: withRights.input.checked });
      toast(t('element.duplicated'));
      navigate(`/e/${n.id}`);
    });
    return;
  }
  try {
    const n = await api.post<ElementSummary>(`elements/${el.id}/duplicate`, { category_id: 0 });
    toast(t('element.duplicated'));
    navigate(`/e/${n.id}`);
  } catch (e) {
    toast(errorText(e), 'error');
  }
}

async function deleteElement(el: ElementView): Promise<void> {
  if (!(await confirmDialog(t('element.delete_confirm', { title: el.title }), t('common.delete'), true))) return;
  try {
    await api.del(`elements/${el.id}`);
    toast(t('element.deleted'));
    navigate(`/c/${el.category_id}`);
  } catch (e) {
    toast(errorText(e), 'error');
  }
}

// ---------------------------------------------------------------- editing

function jsonEditor(container: HTMLElement, body: unknown, labelId: string): EditorInstance {
  const ta = h('textarea', { class: 'ew-input ew-code', rows: 16, 'aria-labelledby': labelId });
  ta.value = JSON.stringify(body ?? {}, null, 2);
  container.append(ta);
  return {
    getBody: () => JSON.parse(ta.value),
    validate: () => { try { JSON.parse(ta.value); return null; } catch { return t('editor.invalid_json'); } },
  };
}

/**
 * sdkTypeEditor edits an element type of an SDK plugin: the editor of the
 * type of the core it builds on, and below it a form of its fields built
 * from the schema the server gives (no code of the plugin in the browser).
 */
function sdkTypeEditor(info: ElementTypeInfo): EditorFactory | undefined {
  const base = info.extends ? getEditor(info.extends) : undefined;
  if (!base) return undefined;
  return (container, body, ctx) => {
    const b = (body ?? {}) as { format?: string; source?: string; fields?: Record<string, unknown> };
    const pageBox = h('div');
    const fieldsBox = h('fieldset', { class: 'ew-sdk-fields' }, h('legend', null, t('editor.type_fields', { name: pick(info.labels, L(), D()) || info.id })));
    container.append(pageBox, fieldsBox);
    const inner = base(pageBox, { format: b.format ?? 'markdown', source: b.source ?? '' }, { ...ctx, type: info.extends ?? ctx.type });
    const getters: { name: string; required: boolean; label: string; get: () => string }[] = [];
    const values = () => Object.fromEntries(getters.map((g) => [g.name, g.get()]));
    for (const p of info.fields ?? []) {
      const v = b.fields?.[p.name];
      const c = paramControl(p, v === undefined || v === null ? (p.default ?? '') : String(v), { params: values, categoryId: 0 });
      getters.push({ name: p.name, required: !!p.required, label: pick(p.labels, L(), D()) || p.name, get: c.get });
      fieldsBox.append(c.el);
    }
    return {
      getBody: () => ({ ...(inner.getBody() as Record<string, unknown>), fields: values() }),
      validate: () => inner.validate?.() ?? (getters.find((g) => g.required && !g.get().trim()) ? t('editor.field_required', { name: getters.find((g) => g.required && !g.get().trim())!.label }) : null),
      saved: (rev) => inner.saved?.(rev),
      destroy: () => inner.destroy?.(),
    };
  };
}

function mountEditor(container: HTMLElement, type: string, body: unknown, lang: string, labelId: string, toolbarHost: HTMLElement, tools: string[] | undefined, elementId?: number, onRemoteSave?: (rev: number, by?: string) => void): EditorInstance {
  const info = state.site.element_types?.find((x) => x.id === type);
  const f = getEditor(type) ?? (info?.extends ? sdkTypeEditor(info) : undefined);
  toolbarHost.replaceChildren(); // the toolbar of an editor mounted before
  return f ? f(container, body, { lang, type, labelId, elementId, onRemoteSave, toolbarHost, tools }) : jsonEditor(container, body, labelId);
}

/** The buttons of the formatting toolbar for a category (its choice, else the site's). */
function toolsOf(c: { effective_editor_tools?: string[] | null } | undefined): string[] | undefined {
  return c?.effective_editor_tools ?? state.site.editor_tools ?? undefined;
}

/** editorActions are the buttons of the element editors. Ctrl+S (Cmd+S on
 * a Mac) saves a draft, like the button, instead of the browser's dialog to
 * save the page; it never publishes. A draft is saved once at a time, also
 * when the keys are pressed again quickly. */
function editorActions(opts: { cancelHref: string; publishLabel: string; onDraft: () => Promise<void> | void; onPreview: () => void; onTemplate: () => void; onOptions: () => void }): HTMLElement {
  let saving = false;
  const draft = async () => {
    if (saving) return;
    saving = true;
    try { await opts.onDraft(); } finally { saving = false; }
  };
  const draftButton = button(t('draft.save'), () => void draft(), { variant: 'secondary' });
  draftButton.setAttribute('aria-keyshortcuts', 'Control+S Meta+S');
  const box = h('div', { class: 'ew-form-actions' },
    button(opts.publishLabel, () => undefined, { type: 'submit', variant: 'primary' }),
    button(t('publish.with_options'), opts.onOptions, { variant: 'secondary' }),
    draftButton,
    button(t('draft.preview'), opts.onPreview, { variant: 'secondary' }),
    button(t('template.save'), opts.onTemplate, { variant: 'secondary' }),
    h('a', { href: opts.cancelHref, class: 'ew-btn ew-btn--subtle' }, t('common.cancel')));
  const onKey = (ev: KeyboardEvent) => {
    if (!box.isConnected) { window.removeEventListener('keydown', onKey, true); return; }
    if (ev.key.toLowerCase() !== 's' || !(ev.ctrlKey || ev.metaKey) || ev.altKey || ev.shiftKey) return;
    ev.preventDefault();
    // a dialog in front (e.g. the question before leaving) has its own buttons
    if (ev.repeat || document.querySelector('dialog[open]')) return;
    void draft();
  };
  window.addEventListener('keydown', onKey, true);
  return box;
}

/**
 * Keeps unsaved changes of an editor: leaving the page by a link or the
 * back button asks first (save as draft, discard, keep editing); closing
 * the tab asks with the browser's question. What counts as unchanged is the
 * content right before the first input of the person in the form (editors
 * settle their content after mounting, live editing brings the text of
 * others); mark() takes the current content as saved (after saving a
 * draft), reset() waits for the next input again (a draft was loaded).
 */
function keepChanges(form: HTMLElement, current: () => EditorState, saveAsDraft: () => Promise<void>): { mark: () => void; reset: () => void; dirty: () => boolean } {
  const snap = () => { const c = current(); return JSON.stringify([c.title, c.body, c.tags, c.fields]); };
  let saved: string | null = null;
  const mark = () => { try { saved = snap(); } catch { saved = null; } };
  const dirty = () => saved !== null && snap() !== saved;
  // before the first change is made (capture: before the editor handles it)
  const first = () => { if (saved === null) mark(); };
  for (const ev of ['beforeinput', 'keydown', 'pointerdown', 'paste', 'drop']) form.addEventListener(ev, first, true);
  guardLeave(dirty, () => new Promise<boolean>((resolve) => {
    let leave = false;
    const d = openDialog(t('editor.leave_title'), h('p', null, t('editor.leave_text')), [
      button(t('editor.leave_draft'), async () => {
        try { await saveAsDraft(); leave = true; d.close(); } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'primary' }),
      button(t('editor.leave_discard'), () => { leave = true; d.close(); }, { variant: 'danger' }),
      button(t('editor.leave_stay'), () => d.close()),
    ], { onClose: () => resolve(leave) });
    d.dialog.setAttribute('role', 'alertdialog');
  }));
  return { mark, reset: () => { saved = null; }, dirty };
}

export async function editElementView({ params, query, main }: RouteCtx): Promise<void> {
  const id = Number(params.id);
  const lang = query.get('lang') || L();
  let el: ElementView;
  try {
    el = await api.get<ElementView>(`elements/${id}${qs({ lang, edit: 1 })}`);
  } catch (e) {
    errorPage(main, e);
    return;
  }
  // the category chooses the buttons of the formatting toolbar; its path
  // and template arrange the page (also when the editor is opened directly)
  const category = await api.get<CategoryResponse>(`categories/${el.category_id}`).then((c) => c.category, () => undefined);
  const tools = toolsOf(category);
  if (!el.permissions?.includes('edit')) {
    errorPage(main, new ApiError(403, 'forbidden', t('error.forbidden')));
    return;
  }
  setContext(el.category_id, category?.path ?? ctx.path, el.permissions, category?.effective_template ?? ctx.template);
  const isNewTranslation = el.fallback;
  let baseRev = isNewTranslation ? 0 : el.rev;
  // live editing: the others saved, the next save builds on that revision
  const liveNote = h('p', { class: 'ew-notice ew-notice--info', role: 'status' });
  const remoteSave = (rev: number, by?: string) => {
    baseRev = rev;
    liveNote.textContent = by ? t('editor.live_saved_by', { name: by, rev }) : t('editor.live_saved', { rev });
    if (!liveNote.isConnected) notices.append(liveNote);
  };
  const title = textInput({ value: el.title, required: true, maxlength: 250, lang });
  // tags belong to the element (all languages)
  const tags = tagInput(el.tags.join(', '));
  const comment = textInput({ maxlength: 500 });
  const labelId = uid('content');
  const editorBox = h('div', { class: 'ew-editor-box', lang });
  const alert = h('div', { class: 'ew-form-alert', role: 'alert' });
  const notices = h('div');
  let draftId: number | null = null;
  let editor: EditorInstance;
  const fields = editFields({ type: el.type, categoryId: el.category_id, elementId: id, lang });
  const placement = editorPlacement({ elementId: id, categoryId: el.category_id, type: el.type });
  const current = (): EditorState => ({ type: el.type, lang, title: title.value, body: editor.getBody(), tags: splitTags(tags.value), comment: comment.value, baseRev, elementId: id, categoryId: el.category_id, fields: fields.values() });
  const valid = (): boolean => checkAll(alert, title, editorBox, editor, fields);
  const run = async (fn: () => Promise<void>) => { try { await fn(); } catch (e) { showProblems(alert, [{ text: errorText(e) }]); } };
  const formatHost = h('div', { class: 'ew-format-host' });
  const original = el.original_lang !== lang ? h('details', { class: 'ew-original' }, h('summary', null, t('element.show_original', { lang: langName(el.original_lang) })), h('div', { 'data-original': '1' }, loading())) : null;
  const form = h('form', { class: 'ew-form ew-edit-form', novalidate: true }, ...editorLayout(
    [h('h1', null, t(isNewTranslation ? 'element.translate_title' : 'element.edit_title', { title: el.title, lang: langName(lang) })),
      field(t('common.title'), title, { required: true })],
    { labelId, box: editorBox },
    {
      // the info bar: problems before saving, the notices of the editing
      notices: h('div', { class: 'ew-editor-notices' }, alert,
        isNewTranslation ? h('p', { class: 'ew-notice-inline', role: 'note' }, t('element.translation_start', { lang: langName(el.shown_lang) })) : null, notices),
      format: formatHost,
      tags: field(t('common.tags'), tags, { help: t('common.tags_help') }),
      fields: fields.el,
      original,
      comment: field(t('element.comment'), comment, { help: t('element.comment_help') }),
      placement: placement.el,
      actions: editorActions({
      cancelHref: backTo(id), publishLabel: t('publish.now_button'),
      onDraft: () => valid() ? run(async () => { draftId = (await saveDraft(draftId, current())).id; keep.mark(); }) : undefined,
      // a preview with changes keeps them as a draft first: nothing is lost
      onPreview: () => {
        if (valid()) void run(async () => {
          let drafted = false;
          if (keep.dirty()) { draftId = (await saveDraft(draftId, current())).id; keep.mark(); drafted = true; }
          await showPreview(current(), drafted);
        });
      },
      onTemplate: () => { if (valid()) saveTemplateDialog(current()); },
      onOptions: () => {
        if (!valid()) return;
        void run(async () => {
          const c = await publishDialog(current(), false);
          if (!c) return;
          // the placement first: if it fails, the page stays open with all that was typed
          await placement.saveTo(id);
          const res = await publishVia(draftId, current(), c);
          if (res.cancelled) { draftId = res.draftId; return; }
          editor.destroy?.();
          if (!res.scheduled) toast(t('common.saved'));
          navigate(backTo(id), { force: true });
        });
      },
      }),
    },
    // the blocks of the page placed with "show while editing" get the page
    { view: el, target: { type: 'element', id: el.id, title: el.title, categoryId: el.category_id, elementType: el.type } }));
  mount(main, form);
  editor = mountEditor(editorBox, el.type, el.body, lang, labelId, formatHost, tools, el.id, remoteSave);
  const keep = keepChanges(form, current, async () => { draftId = (await saveDraft(draftId, current())).id; });
  void draftNotice(id, lang, (d) => {
    draftId = d.id;
    title.value = d.title;
    comment.value = d.comment;
    if (d.tags) tags.value = d.tags.join(', ');
    if (d.fields && Object.keys(d.fields).length) fields.reload(d.fields);
    editor.destroy?.();
    editorBox.replaceChildren();
    editor = mountEditor(editorBox, el.type, d.body, lang, labelId, formatHost, tools, el.id, remoteSave);
    keep.reset(); // the draft is saved already: changes count from the next input
    toast(t('draft.loaded'));
  }).then((n) => { if (n) notices.append(n); });
  const orig = original?.querySelector<HTMLElement>('[data-original]');
  if (orig) {
    api.get<ElementView>(`elements/${id}${qs({ lang: el.original_lang })}`).then((o) => mount(orig, h('h2', null, o.title), trustedHTML(o.html))).catch(() => mount(orig, ''));
  }
  form.addEventListener('submit', (ev) => {
    ev.preventDefault();
    if (!valid()) return;
    void run(async () => {
      await placement.saveTo(id);
      const saved = await withPolicies((decision) => api.put<ElementView>(`elements/${id}`, { lang, title: title.value, body: editor.getBody(), tags: splitTags(tags.value), comment: comment.value, base_rev: baseRev, fields: fields.values(), ...decision }));
      if (!saved) return; // back to the text: nothing saved
      editor.saved?.(saved.rev);
      if (draftId) await api.del(`drafts/${draftId}`).catch(() => undefined); // published directly: the draft is obsolete
      editor.destroy?.();
      toast(t('common.saved'));
      navigate(backTo(id), { force: true });
    });
  });
}

/** The part "Placement" of the editing: where the title, buttons and
 * sections of this page stand (its own level, as "Arrange page"), saved
 * together with the page; for a new page once it exists. Shown to those who
 * may arrange the page (a type with permissions of its own, a blog …: who
 * manages it; others: who edits it; the server checks it on saving). Built
 * when opened. */
/** The permissions of a new element in the editor (decision of the project
 * owner, 03.12.2026): the tabs "Permissions" (its first own rules, for
 * whoever manages the category) and "Additional permissions" (of a new
 * instance; the creator manages it anyway). Nothing is shown when neither
 * applies. value() is sent with the element. */
async function newElementRights(type: string): Promise<{ el: HTMLElement | null; value: () => { rules?: DraftRule[]; instance_rules?: FirstInstanceRule[] } }> {
  const instance = !!state.site.element_types.find((x) => x.id === type)?.instance;
  const manage = can('manage');
  if (!state.user || (!manage && !instance)) return { el: null, value: () => ({}) };
  const [rules, extra] = await Promise.all([manage ? initialRulesEditor(false, 'element', currentCategory()) : null, firstInstanceRulesEditor(type, currentCategory())]);
  const tabbed = tabs(t('erights.tabs'), [
    { label: t('erights.tab_rules'), panel: rules ? rules.el : h('p', null, t('erights.first_not_allowed')) },
    { label: t('erights.tab_extra'), panel: extra.el }]);
  const el = h('details', { class: 'ew-editor-rights' }, h('summary', null, t('erights.editor_tab')), ...tabbed.nodes);
  return {
    el,
    value: () => {
      const r = rules?.value().map(({ subject_type, subject_id, permissions, actions }) => ({ subject_type, subject_id, permissions, actions })) ?? [];
      const i = extra.value();
      return { ...(r.length ? { rules: r as DraftRule[] } : {}), ...(i.length ? { instance_rules: i } : {}) };
    },
  };
}

function editorPlacement(page: { elementId: number | null; categoryId: number; type: string }): { el: HTMLElement | null; saveTo: (id: number) => Promise<void> } {
  const none = { el: null, saveTo: async (_id: number) => undefined };
  const instance = !!state.site.element_types.find((x) => x.id === page.type)?.instance;
  // a new page of such a type: only who manages the category manages it from the start
  if (!state.user || (page.elementId === null && instance && !can('manage'))) return none;
  let editor: DeferredPlacement | null = null;
  const box = h('div');
  const el = h('details', { class: 'ew-editor-placement' }, h('summary', null, t('placement.editor_tab')),
    h('p', { class: 'ew-help' }, t('placement.editor_help')), box);
  el.addEventListener('toggle', () => {
    if (!el.open || editor || box.childElementCount) return;
    box.append(loading());
    void placementEditor('instance', page.elementId ? String(page.elementId) : '', { heading: false, category: page.categoryId, elementType: page.type, deferSave: true })
      .then((p) => { editor = p; box.replaceChildren(p); });
  });
  if (page.elementId && instance) {
    // managing the instance is checked by the server: show it only if allowed
    el.hidden = true;
    void api.get(`placements/instance?target=${page.elementId}`).then(() => { el.hidden = false; }, () => undefined);
  }
  // comments and reactions of this page: as the category, on or off
  // (stored with the page, for a new page once it exists)
  let sw: SwitchesEditor | null = null;
  const swBox = h('details', { class: 'ew-editor-switches' }, h('summary', null, t('switch.editor_tab')), h('p', { class: 'ew-help' }, t('switch.editor_help')));
  swBox.hidden = true;
  void switchesEditor({ element: page.elementId, category: page.categoryId }).then((x) => {
    if (!x) return;
    sw = x;
    swBox.append(x.el);
    swBox.hidden = false;
  });
  return {
    el: h('div', null, el, swBox),
    saveTo: async (id) => {
      if (editor) await editor.saveTo!(String(id));
      if (sw) await sw.saveTo(id);
    },
  };
}

/** Where the editor of a page goes back to: the page, or – edited from a
 * page from another category or a handbook (?back=) – that page, the start
 * page of its category or the chapter of the handbook; only such local
 * addresses (no way to other sites). */
function backTo(id: number): string {
  const back = new URLSearchParams(location.search).get('back') ?? '';
  return /^\/(e|c)\/[1-9][0-9]{0,18}(\?chapter=[1-9][0-9]{0,18})?$/.test(back) ? back : `/e/${id}`;
}

export async function newElementView(rc: RouteCtx): Promise<void> {
  await newOrDraftView(rc, null);
}

/** draftEditView edits the draft of a new element (/app/d/:id/edit). */
export async function draftEditView(rc: RouteCtx): Promise<void> {
  let d: Draft;
  try {
    d = await api.get<Draft>(`drafts/${rc.params.id}`);
  } catch (e) {
    errorPage(rc.main, e);
    return;
  }
  if (d.element_id) {
    navigate(`/e/${d.element_id}/edit${qs({ lang: d.lang })}`, { replace: true });
    return;
  }
  await newOrDraftView({ ...rc, params: { id: String(d.category_id) } }, d);
}

async function newOrDraftView({ params, query, main }: RouteCtx, draft: Draft | null): Promise<void> {
  const catId = Number(params.id);
  let cat: CategoryResponse;
  try {
    cat = await api.get<CategoryResponse>(`categories/${catId}`);
  } catch (e) {
    errorPage(main, e);
    return;
  }
  setContext(catId, cat.category.path, cat.category.permissions, cat.category.effective_template);
  setSpace(cat.space ?? null);
  // on behalf of an instance (a blog, a FAQ …): its permissions apply, the server checks them
  const via = draft?.via ?? (Number(query.get('via')) || 0);
  if (!can('create') && !draft && !via) {
    errorPage(main, new ApiError(403, 'forbidden', t('error.forbidden')));
    return;
  }
  let types = state.site.element_types;
  try { types = await api.get<typeof types>('element-types'); } catch { /* use site info */ }
  // the space may limit the element types
  const allowed = cat.space?.allowed_types ?? [];
  if (allowed.length) types = types.filter((x) => allowed.includes(x.id) || x.id === draft?.type);
  const typeId = draft?.type ?? (query.get('type') && types.some((x) => x.id === query.get('type')) ? query.get('type')! : (types.find((x) => x.id === 'core.html')?.id ?? types[0]?.id));
  const typeSel = select(types.map((x) => ({ value: x.id, label: typeLabel(x.id) })), typeId);
  if (draft || via) typeSel.disabled = true;
  typeSel.addEventListener('change', () => navigate(`/c/${catId}/new${qs({ type: typeSel.value, return: query.get('return') ?? undefined })}`, { replace: true }));
  const lang = draft?.lang ?? L();
  const title = textInput({ required: true, maxlength: 250, value: draft?.title ?? '' });
  const tags = tagInput(draft?.tags?.join(', ') ?? '');
  const labelId = uid('content');
  const editorBox = h('div', { class: 'ew-editor-box' });
  const alert = h('div', { class: 'ew-form-alert', role: 'alert' });
  const tplBox = h('div');
  let draftId: number | null = draft?.id ?? null;
  let editor: EditorInstance;
  const ret = query.get('return');
  const back = ret?.startsWith('/') && !ret.startsWith('//') ? ret : `/c/${catId}`;
  const fields = editFields({ type: typeId, categoryId: catId, elementId: null, lang }, draft?.fields);
  const placement = editorPlacement({ elementId: null, categoryId: catId, type: typeId });
  const rights = await newElementRights(typeId);
  const current = (): EditorState => ({ type: typeId, lang, title: title.value, body: editor.getBody(), tags: splitTags(tags.value), categoryId: catId, fields: fields.values(), via: via || undefined });
  const valid = (): boolean => checkAll(alert, title, editorBox, editor, fields);
  const run = async (fn: () => Promise<void>) => { try { await fn(); } catch (e) { showProblems(alert, [{ text: errorText(e) }]); } };
  const draftNow = async () => {
    const d = await saveDraft(draftId, current());
    if (!draftId) history.replaceState(null, '', `/app/d/${d.id}/edit`);
    draftId = d.id;
    keep.mark();
  };
  const finish = async (elementId?: number, scheduled?: string) => {
    // the page exists now: its placement (the page is kept if this fails)
    if (elementId) await placement.saveTo(elementId).catch((e: unknown) => toast(t('placement.not_saved', { error: errorText(e) }), 'error'));
    editor.destroy?.();
    invalidateTree();
    if (scheduled) { navigate(`/c/${catId}`, { force: true }); return; }
    toast(t('element.created'));
    navigate(ret && ret.startsWith('/') && !ret.startsWith('//') ? ret : `/e/${elementId}`, { force: true });
  };
  const formatHost = h('div', { class: 'ew-format-host' });
  const form = h('form', { class: 'ew-form ew-edit-form', novalidate: true }, ...editorLayout(
    [crumbs([...cat.breadcrumbs, cat.category], { title: draft ? t('draft.label') : t('element.new') }),
      h('h1', null, draft ? t('draft.edit_new', { title: draft.title }) : t('element.new_in', { title: pick(cat.category.titles, L(), D()) })),
      field(t('element.type'), typeSel), tplBox, field(t('common.title'), title, { required: true })],
    { labelId, box: editorBox },
    {
      // the info bar: problems before saving, the notices of the editing
      notices: h('div', { class: 'ew-editor-notices' }, alert,
        draft?.publish_at ? h('p', { class: 'ew-notice ew-notice--info' }, t('draft.scheduled_for', { date: fmtDate(draft.publish_at, state.lang) }), ' ',
          button(t('draft.unschedule'), async () => { await api.del(`drafts/${draft.id}/schedule`); toast(t('draft.unscheduled')); navigate(location.pathname, { replace: true }); }, { variant: 'link' }),
          ' ', t('draft.schedule_ends_on_change')) : null),
      format: formatHost,
      tags: field(t('common.tags'), tags, { help: t('common.tags_help') }),
      fields: fields.el,
      original: null,
      comment: null,
      placement: placement.el,
      rights: rights.el,
      actions: h('div', null, editorActions({
      cancelHref: back, publishLabel: t('publish.now_button'),
      onDraft: () => valid() ? run(async () => { await draftNow(); }) : undefined,
      // a preview with changes keeps them as a draft first: nothing is lost
      onPreview: () => {
        if (valid()) void run(async () => {
          const drafted = keep.dirty();
          if (drafted) await draftNow();
          await showPreview(current(), drafted);
        });
      },
      onTemplate: () => { if (valid()) saveTemplateDialog(current()); },
      onOptions: () => {
        if (!valid()) return;
        void run(async () => {
          const c = await publishDialog(current(), true);
          if (!c) return;
          const res = await publishVia(draftId, current(), c, rights.value());
          if (res.cancelled) { draftId = res.draftId; return; }
          await finish(res.elementId, res.scheduled);
        });
      },
      }),
      draft ? h('p', null, button(t('draft.discard'), async () => {
        await api.del(`drafts/${draft.id}`);
        toast(t('draft.discarded'));
        navigate(back, { force: true });
      }, { variant: 'danger' })) : null),
    }));
  mount(main, form);
  const empty = draft?.body ?? types.find((x) => x.id === typeId)?.empty_body ?? {};
  editor = mountEditor(editorBox, typeId, empty, lang, labelId, formatHost, toolsOf(cat.category));
  const keep = keepChanges(form, current, draftNow);
  if (!draft) {
    const applyTemplate = (tpl: Template) => {
      if (!title.value.trim()) title.value = tpl.title;
      if (!tags.value.trim()) tags.value = tpl.tags.join(', ');
      editor.destroy?.();
      editorBox.replaceChildren();
      editor = mountEditor(editorBox, typeId, tpl.body, lang, labelId, formatHost, toolsOf(cat.category));
    };
    void templatePicker(typeId, applyTemplate, catId, current).then((p) => { if (p) tplBox.append(p); });
    // template=ID: the button "New page from a template" of a page
    const tplId = query.get('template') ?? '';
    if (/^[1-9][0-9]{0,17}$/.test(tplId)) {
      try {
        const got = await api.get<Template>(`templates/${tplId}`);
        const tpl = got.type === typeId && (got.kind ?? 'page') === 'page' ? await fillTemplate(got) : null;
        if (tpl) { applyTemplate(tpl); toast(t('template.applied', { name: tpl.name })); }
      } catch (e) { alert.textContent = errorText(e); }
    }
  }
  form.addEventListener('submit', (ev) => {
    ev.preventDefault();
    if (!valid()) return;
    void run(async () => {
      if (draftId) {
        const res = await publishVia(draftId, current(), { categoryId: catId, at: null, notify: true, options: {} }, rights.value());
        if (res.cancelled) { draftId = res.draftId; return; }
        await finish(res.elementId);
        return;
      }
      const el = await withPolicies((decision) => api.post<ElementView>('elements', { category_id: catId, type: typeId, lang, title: title.value, body: editor.getBody(), tags: splitTags(tags.value), fields: fields.values(), via: via || undefined, ...rights.value(), ...decision }));
      if (!el) return; // back to the text: nothing saved
      await finish(el.id);
    });
  });
}

// ---------------------------------------------------------------- history

export async function historyView({ params, query, main }: RouteCtx): Promise<void> {
  const id = Number(params.id);
  const lang = query.get('lang') ?? '';
  let el: ElementView;
  let revs: Revision[];
  try {
    [el, revs] = await Promise.all([api.get<ElementView>(`elements/${id}${qs({ lang: L() })}`), api.get<Revision[]>(`elements/${id}/revisions${qs({ lang })}`)]);
  } catch (e) {
    errorPage(main, e);
    return;
  }
  // the path and template of its category (also when opened directly)
  const category = await api.get<CategoryResponse>(`categories/${el.category_id}`).then((c) => c.category, () => undefined);
  setContext(el.category_id, category?.path ?? ctx.path, el.permissions, category?.effective_template ?? ctx.template);
  const canEdit = el.permissions?.includes('edit');
  const filter = select([{ value: '', label: t('history.all_languages') }, ...state.site.languages.map((l) => ({ value: l, label: langName(l) }))], lang);
  filter.addEventListener('change', () => navigate(`/e/${id}/history${qs({ lang: filter.value })}`, { replace: true }));
  const latest = new Map<string, number>();
  for (const r of revs) latest.set(r.lang, Math.max(latest.get(r.lang) ?? 0, r.rev));
  mount(main,
    breadcrumbs([{ title: t('nav.home'), href: '/' }, { title: el.title, href: `/e/${id}` }, { title: t('element.history') }]),
    pageHeader(t('history.title', { title: el.title })),
    field(t('common.language'), filter, { inline: true }),
    h('table', { class: 'ew-table' },
      h('caption', { class: 'sr-only' }, t('history.title', { title: el.title })),
      h('thead', null, h('tr', null, ...[t('common.language'), t('common.revision'), t('common.date'), t('common.author'), t('element.comment'), t('common.actions')].map((x) => h('th', { scope: 'col' }, x)))),
      h('tbody', null, ...revs.map((r) => h('tr', null,
        h('td', null, langName(r.lang)),
        h('th', { scope: 'row' }, String(r.rev), latest.get(r.lang) === r.rev ? h('span', { class: 'ew-badge ew-badge--ok' }, ' ', t('history.current')) : null),
        h('td', null, fmtDate(r.created_at, L())),
        h('td', null, personName(r.author, r.author_id)),
        h('td', null, r.comment || (r.restored_from ? t('history.restored_from', { rev: r.restored_from }) : '')),
        h('td', { class: 'ew-actions' },
          button(t('common.view'), () => void showRevision(id, r), { variant: 'link', ariaLabel: t('history.view_rev', { rev: r.rev, lang: langName(r.lang) }) }),
          canEdit && latest.get(r.lang) !== r.rev ? button(t('history.restore'), () => void restoreRevision(id, r), { variant: 'link', ariaLabel: t('history.restore_rev', { rev: r.rev, lang: langName(r.lang) }) }) : null))))));
}

async function showRevision(id: number, r: Revision): Promise<void> {
  try {
    const full = await api.get<Revision>(`elements/${id}/revisions/${r.lang}/${r.rev}`);
    openDialog(t('history.rev_title', { rev: r.rev, lang: langName(r.lang) }), h('div', { lang: r.lang }, h('h3', null, full.title), trustedHTML(full.html ?? '')), [], { wide: true });
  } catch (e) {
    toast(errorText(e), 'error');
  }
}

async function restoreRevision(id: number, r: Revision): Promise<void> {
  if (!(await confirmDialog(t('history.restore_confirm', { rev: r.rev, lang: langName(r.lang) }), t('history.restore')))) return;
  try {
    if (!(await withPolicies((decision) => api.post(`elements/${id}/restore`, { lang: r.lang, rev: r.rev, ...decision })))) return;
    toast(t('history.restored'));
    navigate(location.pathname + location.search, { replace: true });
  } catch (e) {
    toast(errorText(e), 'error');
  }
}
