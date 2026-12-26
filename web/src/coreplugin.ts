// Frontend interface of core plugins: plugins compiled into the wiki. It
// changes together with the core (no stability promise). Core plugins import
// from "@ewiki/coreplugin" and export a register() function from
// plugins/<dir>/web/index.ts.
//
//   import { registerEditor, h } from '@ewiki/coreplugin';
//   export function register() { registerEditor('my.type', (el, body) => ...); }
//
// See docs/en/developer/plugins.md.
import { state, onChange } from './core/state';
import { onBeforeMount } from './core/router';
import { t } from './core/i18n';
import { api } from './core/api';
import { CORE_POSITIONS, ELEMENT_POSITIONS, REQUIRED_PAGE_POSITIONS, kindOf, showsWhile, resolvePlacements, type PagePosition, type PlacementLevel, type PositionKind } from './core/placement';
import type { TemplateSchema } from './core/templateSchema';
import { pageLayoutOf, type PageLayout } from './core/pageLayout';
import { applyLook, type TemplateLook } from './core/templateLook';
export { SCHEMA as BLOCK_OPTIONS_SCHEMA, optionDef, problems as optionProblems, maxColumns, contrast, readableOn, type BlockOptions, type OptionDef, type OptionGroup } from './core/blockoptions';
export { overviewView, subcategoriesView } from './views/category';
export { DISPLAY_VIEWS, displayEditor } from './components/categoryDisplay';
export { DEFAULT_PAGE_LAYOUT, PAGE_BLOCK_MIN_REM, PAGE_CONTENT_MIN_REM, blockStyle, isPageLayout, layoutPositions, pageLayoutOf, type PageBlock, type PageLayout, type PageRow } from './core/pageLayout';
export { DEVICES, MAIN, deviceSize, mediaMatches, type Device, type SchemaArea, type SchemaRow, type TemplateSchema, type WindowSize } from './core/templateSchema';
export { CORE_POSITIONS, DASHBOARD_POSITIONS, EDITING_POSITIONS, ELEMENT_POSITIONS, REQUIRED_PAGE_POSITIONS, kindOf, positionFits, resolvePlacements, type PagePosition, type Placement, type PlacementLevel, type PositionKind } from './core/placement';

import { h } from './core/dom';
import { optionsKey, shownNow, type BlockOptions } from './core/blockoptions';
import { closableFrame, styleFrame } from './core/optionframes';
export { tile } from './components/tile';
/** Live editing over the relay of the server (Yjs), loaded only when used,
 * so pages that nobody edits together do not load it. */
export const loadCollab = (): Promise<typeof import('./editor/collab')> => import('./editor/collab');
export type { Collab, Peer as CollabPeer } from './editor/collab';
export { registerTaskSection, type TaskSection } from './views/tasks';
export { logout } from './components/widgets';
export { h, mount, append, trustedHTML, uid, fmtDate, srOnly } from './core/dom';
export type { Child } from './core/dom';
export { api, ApiError, qs, uploadFile, humanSize } from './core/api';
export { newest } from './core/newest';
export type { UploadedFile } from './core/api';
export { pluginSettingsForm, loadPluginSettings, savePluginSettings, MAPPING_FIELDS } from './components/settings';
export { renderAuthProviderPage } from './components/authadmin';
export { registerMFAMethodUI, mfaCodeForm, enrollFactor } from './core/mfa';
export type { MFAMethodUI, MFAStepContext, MFAEnrollContext } from './core/mfa';
export { webauthnSupported, webauthnCreate, webauthnGet, webauthnCancelled } from './core/webauthn';
export { signatureMethods, signChallenge, openSignature } from './components/signature';
export type { SignatureMethod, SignChallenge } from './components/signature';
export type { AuthProviderPage } from './components/authadmin';
export type { SettingField } from './components/settings';
export { t, pick, uiLang, pluralForm } from './core/i18n';
export { state, onChange, isAdmin, hasPerm } from './core/state';
export { toast, announce } from './core/announce';
export { consentGiven, purposeGranted, registerConsentCategory, onConsentChange, type ConsentCategory } from './core/consent';
export { navigate, route, rerender } from './core/router';
export { applyScheme, setTemplateScheme, type Scheme } from './core/scheme';
export { BRAND, brandHeader, brandMark, licensed, licenseSeal, logosOf, poweredBy, type TemplateLogos } from './components/brand';
export { button, field, textInput, textArea, select, checkbox, openDialog, confirmDialog, formDialog, langFields, errorText, loading, pageHeader } from './components/ui';
/**
 * Saves with the answer to content policies of extensions (dialog with the reasons; null: back to the text);
 * showPropertyChanges tells the person which properties content policies set over what they entered.
 */
export { withPolicies, showPropertyChanges, type PolicyDecision } from './components/policies';
export type * from './core/types';
export { registerWidget, hydrate, claimWidgetControls, provideWidgetControls, type WidgetControl } from './core/widgets';
import { widgetControls } from './core/widgets';
export { instanceLabels } from './components/instanceLabels';
export type { TreeNode } from './components/widgets';
export { categorySelect, elementSelect, newCategory, newElement } from './components/pickers';
export type { CategorySelect, ElementSelect } from './components/pickers';
export { watchButton } from './components/watch';
export { tagInput } from './components/tags';
export { registerFileSource, registerMediumAction, type FileSource, type MediumAction, type UploadMeta } from './components/media';
export { pickMedium, uploadDialog, uploadMedium, mediaURL, mediaViewer, mediaThumb, mediaDetails, openMedium, isImage } from './components/media';
export { registerOfficeRenderer, officeButtons, officeURL, openOptions, officeAdminRender, officeReady } from './components/office';
export type { OfficeRenderer } from './components/office';
export { addressRow, feedButton, feedURL, personalLinks, advertiseFeed } from './components/feeds';
export type { WidgetFactory } from './core/widgets';
export type { MarkdownEditor, MarkdownEditorOptions, EditorMode } from './editor/editor';
export type { Peer } from './editor/collab';
export { formatAttrs, parseAttrs } from './editor/attrs';
export { textOn } from './editor/schema';
export { macroDialog, loadMacros, registerMacroParamControl, getMacroParamControl } from './editor/macros';
// where the drawing code (Excalidraw) finds its style sheet and fonts (plugin content.drawing)
export { EXCALIDRAW_BASE } from './generated/excalidraw';
export type { MacroParamContext, MacroParamControl } from './editor/macros';
export { currentCategory } from './components/widgets';
export { sourcesEditor, registerSourceKind } from './components/sources';
export type { SourceKind } from './components/sources';
export { subjectsEditor, userPicker, groupPicker, rolePicker, knownGroupsAndRoles, searchUsers, groupName, groupsAt } from './components/subjects';
export { findTime } from './components/findtime';
export { choiceList, type Choice } from './components/choicelist';
export { registerPersonAction, personName, enhancePeople, loadPerson, tParts, type Person, type PersonAction } from './components/person';
export type { Subject } from './components/subjects';
export type { MacroChoice } from './editor/macros';
export { ReadabilityHint, readabilityRules, readabilityMaxChars, debounce, domItems, textareaItems, markRanges, clearRanges, type HintItem } from './components/readability';

/** Loads the visual Markdown editor (a separate file, loaded on first use). */
export function loadMarkdownEditor(): Promise<typeof import('./editor/editor')> {
  return import('./editor/editor');
}

/** The editor of text pages for the signed-in user: own choice, else the site default. */
export function editorKind(): 'visual' | 'simple' {
  const own = state.user?.prefs?.editor;
  if (own === 'visual' || own === 'simple') return own;
  return state.site?.editor === 'simple' ? 'simple' : 'visual';
}

// ---------------------------------------------------------------- plugin modules

export interface PluginModule {
  register?: () => void | Promise<void>;
}

export interface LoadedPlugin {
  id: string;
  mod: PluginModule;
}

export function definePluginModule(id: string, mod: PluginModule): LoadedPlugin {
  return { id, mod };
}

// ---------------------------------------------------------------- templates

export interface LayoutContext {
  /** Returns a live container for a position (re-rendered on changes). */
  position(name: string, tag?: keyof HTMLElementTagNameMap): HTMLElement;
  /** The effective values of the settings the template declared (its
   * manifest, "template_settings"; a template of data: its design); checked
   * by the server. Images are
   * { src, width, height }. */
  settings: TemplateSettingValues;
  /** Aborted when this layout is replaced (another template, a category
   * with its own template, new settings). Listeners on window, document or
   * a media query pass it (`{ signal }`), so a layout that is gone stops
   * reacting; abort listeners undo what it set outside its own elements. */
  signal: AbortSignal;
}

/** The effective values of the settings of a template, by key. */
export type TemplateSettingValues = Record<string, unknown>;

export { imageSetting, type ImageSetting } from './core/templateImages';

export interface Layout {
  root: HTMLElement;
  main: HTMLElement;
}

export interface TemplateDef {
  id: string;
  /** Base template id: everything not defined here is inherited. */
  extends?: string;
  /** CSS class added to <body> (all classes of the inheritance chain are added). */
  className?: string;
  /** Positions offered to plugins (menus, widgets). */
  positions?: string[];
  /** Builds the page skeleton. Inherited from the base template if omitted. */
  layout?: (ctx: LayoutContext) => Layout;
  /** Where the positions are for a size of window (the schematic in
   * Administration → Templates). Inherited from the base template if omitted. */
  schema?: TemplateSchema;
  /** The layout of an element page in the content (a template of data
   * designs it). Inherited from the base template if omitted; without
   * one the page has the default layout of the core. */
  pageLayout?: PageLayout;
}

const templates = new Map<string, TemplateDef>();

export function registerTemplate(def: TemplateDef): void {
  templates.set(def.id, def);
}

/** Removes a template that no longer exists (a template of data put in the trash). */
export function unregisterTemplate(id: string): void {
  templates.delete(id);
}

export interface ResolvedTemplate {
  id: string;
  classNames: string[];
  positions: string[];
  layout: (ctx: LayoutContext) => Layout;
  schema?: TemplateSchema;
  /** the layout of an element page (undefined: the default of the core) */
  pageLayout?: PageLayout;
}

/** Resolves a template with its inheritance chain. */
export function resolveTemplate(id: string, fallback = 'theme.wiki'): ResolvedTemplate | null {
  const chain: TemplateDef[] = [];
  let cur = templates.get(id) ?? templates.get(fallback);
  const seen = new Set<string>();
  while (cur && !seen.has(cur.id)) {
    seen.add(cur.id);
    chain.push(cur);
    cur = cur.extends ? templates.get(cur.extends) : undefined;
  }
  const layout = chain.find((d) => d.layout)?.layout;
  if (!layout) return null;
  // the positions a template of code brings come from its manifest (the
  // server has them with those of the templates it extends); a template of
  // data registers those of its design
  const declared = state.site.templates?.find((x) => x.id === chain[0].id)?.positions;
  return {
    id: chain[0].id,
    classNames: chain.map((d) => d.className).filter((c): c is string => !!c).reverse(),
    positions: declared?.length ? [...declared] : [...new Set(chain.flatMap((d) => d.positions ?? []))],
    layout,
    schema: chain.find((d) => d.schema)?.schema,
    pageLayout: chain.find((d) => d.pageLayout)?.pageLayout,
  };
}

export function listTemplates(): TemplateDef[] {
  return [...templates.values()];
}

let shownTemplate = '';

/** Records the template the page is shown with (set by the shell). */
export function setShownTemplate(id: string): void {
  shownTemplate = id;
}

/** The id of the template the page is shown with now. */
export function currentTemplateId(): string { return shownTemplate; }

// the effective settings per template, loaded once per page load
const tplSettings = new Map<string, TemplateSettingsState>();
const tplSettingsLoading = new Map<string, Promise<void>>();
let tplSettingsDraft: (TemplateSettingsState & { id: string }) | null = null;

/** What the server gives for the settings of a template: the effective
 * values, the CSS variables of the changed ones and their element. */
export interface TemplateSettingsState {
  values: TemplateSettingValues; look?: TemplateLook; root?: string;
  /** the preview of a draft only: why saving it would fail (a template of data checks its design with the values) */
  problem?: string;
}

/** Loads the settings of a template (the template of the site comes with
 * the site already). Failing, the template is built with its defaults. */
export function loadTemplateSettings(id: string): Promise<void> {
  if (tplSettings.has(id)) return Promise.resolve();
  const first = state.site?.template_settings;
  if (id === state.site?.template && first) {
    tplSettings.set(id, first);
    return Promise.resolve();
  }
  let p = tplSettingsLoading.get(id);
  if (!p) {
    p = api.get<TemplateSettingsState>(`templates/${encodeURIComponent(id)}/settings`)
      .then((v) => { tplSettings.set(id, v); }, () => { tplSettings.set(id, { values: {} }); });
    tplSettingsLoading.set(id, p);
  }
  return p;
}

/** Whether the settings of a template are loaded. */
export function hasTemplateSettings(id: string): boolean { return tplSettings.has(id) || tplSettingsDraft?.id === id; }

/** The settings of a template as the page uses them (a draft shown in the
 * live preview of Administration → Templates → Settings wins). */
function settingsStateOf(id: string): TemplateSettingsState {
  return tplSettingsDraft?.id === id ? tplSettingsDraft : tplSettings.get(id) ?? { values: {} };
}

/** The effective values of the settings of a template. */
export function templateSettingsOf(id: string): TemplateSettingValues { return settingsStateOf(id).values; }

/** Writes the CSS variables of the settings of a template (called by the
 * shell whenever the frame of the page is built). */
export function applyTemplateLook(id: string): void {
  const st = settingsStateOf(id);
  applyLook(st.look, st.root ?? '');
}

/** The settings of the template shown now (for blocks of a template, such as
 * the hero of the CMS template). */
export function shownTemplateSettings(): TemplateSettingValues { return templateSettingsOf(shownTemplate); }

/** Shows a draft of the settings in this window only (the live preview). */
export function setTemplateSettingsDraft(id: string, draft: TemplateSettingsState): void {
  tplSettingsDraft = { ...draft, id };
}

let previewTpl = '';
/** A template shown instead of the one that applies, only in this window (the
 * preview of the template designer). Changes nothing for anybody else. */
export function setPreviewTemplate(id: string): void { previewTpl = id; }
/** The template shown instead of the one that applies ('' = none). */
export function previewTemplate(): string { return previewTpl; }

const tryKey = () => `ewiki:try-template:${state.site?.site ?? ''}`;
/** A template someone tries only for themselves, in this browser, in place of
 * the template of the site (categories with a template of their own keep it).
 * Changes nothing for anybody else; '' = none or no longer there. */
export function triedTemplate(): string {
  let id = '';
  try { id = localStorage.getItem(tryKey()) ?? ''; } catch { /* storage unavailable: nothing tried */ }
  return id && templates.has(id) && resolveTemplate(id) ? id : '';
}
/** Tries a template in this browser ('' ends it). */
export function setTriedTemplate(id: string): void {
  try { if (id) localStorage.setItem(tryKey(), id); else localStorage.removeItem(tryKey()); } catch { /* not kept */ }
}
/** The template of the site as this browser shows it: the one tried, else the setting. */
export function siteTemplate(): string { return triedTemplate() || state.site.template; }

let pageTemplateOf: (() => string) | null = null;
/** Tells the core which template the page being built asks for (the shell:
 * the template of its category, '' for that of the site). */
export function setPageTemplateSource(f: () => string): void { pageTemplateOf = f; }

/** The template in use on this page (with inherited positions): the one of
 * the category, else the site template; the preview of the designer shows
 * its draft. Known while the page is built, before the shell puts the frame
 * of that template around it (the same choice the shell makes). */
export function activeTemplate(): ResolvedTemplate | null {
  if (pageTemplateOf) return resolveTemplate(previewTpl || pageTemplateOf() || siteTemplate()) ?? resolveTemplate(siteTemplate());
  return resolveTemplate(shownTemplate || (state.site?.template ?? 'theme.wiki'));
}

/** The layout of an element page with the template of this page: its own
 * or the default, with the positions it brings (see pageLayoutOf). */
export function activePageLayout(): PageLayout {
  return pageLayoutOf(activeTemplate()?.pageLayout, templateHasPosition);
}

/** Human readable name of a template position (core locale "position.<name>"). */
export function positionLabel(name: string): string {
  const k = `position.${name}`;
  const v = t(k);
  return v === k ? name : v;
}

/**
 * Choices for "where should this appear": the positions of the active
 * template (plus the current value, marked, if the template does not offer it).
 */
export function positionOptions(current?: string, exclude: string[] = ['header-tools', 'cms-nav']): { value: string; label: string }[] {
  const list = (activeTemplate()?.positions ?? ['header-nav', 'sidebar', 'footer']).filter((p) => !exclude.includes(p));
  const opts = list.map((p) => ({ value: p, label: `${positionLabel(p)} (${p})` }));
  if (current && !list.includes(current)) opts.unshift({ value: current, label: t('positions.not_in_template', { name: current }) });
  return opts;
}

/** Human readable name of a template (locale "template.<id>"). */
export function templateLabel(id: string): string {
  const k = `template.${id}`;
  const v = t(k);
  if (v !== k) return v;
  // templates offered by plugins (templates of data) bring their names
  const x = state.site?.templates?.find((y) => y.id === id) as { name?: string; names?: Record<string, string> } | undefined;
  return x?.names?.[state.lang] || x?.name || id;
}

// ---------------------------------------------------------------- positions (slots)


/** The page a block of an element page or of the editing page is rendered
 * for: the element (if there is one) and the parts of the editing page
 * (editor blocks; each part exists once and keeps its state). */
export interface PageContext { target?: PageTarget; view?: import('./core/types').ElementView; /** a reference shown (page from another category): view is the original, ref the element of this category */ ref?: import('./core/types').ElementView; parts?: Map<string, Node | null>; /** the page is being edited: the areas of the editing show their parts, the other blocks only with the option "show while editing" */ editing?: boolean; /** a category page: its data (views/category.ts) */ category?: unknown; /** the path (breadcrumbs) of the page, a new node each call */ path?: () => HTMLElement }

/** The context of an element page. */
export interface ElementContext extends PageContext { target: PageTarget; view: import('./core/types').ElementView }

export interface SlotDef {
  id: string;
  /** The kind of positions the block fits (default "site"). Element blocks
   * render only on element pages and receive the element (ctx). */
  kind?: PositionKind;
  /** Default position, or "*" for every position (render receives the name;
   * such slots are not moved). */
  position: string;
  order?: number;
  /** Name of the building block in the placement administration. */
  label?: () => string;
  /** The block is never lost: placed nowhere (of its kind), it goes to the
   * first position (the user menu, the management of an element page). */
  always?: boolean;
  /** The block exists once per page (the content of a page, a featured
   * page): only its first placement applies. */
  single?: boolean;
  /** When an element block shows: "only" while the page is edited (the
   * parts of the editing: formatting bar, required fields, saving …),
   * "also" while it is read and edited (the info bar); without it while the
   * page is read, and while it is edited when its placement has the option
   * on_edit ("show while editing"). */
  editing?: 'only' | 'also';
  /** Options of the default placement (no level places the block): e.g.
   * the page properties above the content only while editing (decision of
   * 22.12.2026; a page shows them always when its placement says so). */
  defaultOptions?: BlockOptions;
  /** Blocks that stand in for this one: placed on the page (at a position of
   * its kind), this block is left out (the title bar holds the title and
   * the path, so they are not shown twice). */
  replacedBy?: string[];
  /** Instances of the block (menus, carousels, content blocks …): each is a
   * block of its own ("<id>/<key>"; key "" is the block itself) with its
   * own default position (empty: not placed) that the placement levels can
   * change, hide or repeat. */
  instances?: () => Promise<SlotInstance[]>;
  /** Creating a new instance while placing (a menu, a carousel …): shown in
   * the placement for whoever has the permission; run asks what it needs
   * (a name) and returns the new instance, or null when cancelled. */
  create?: { label: () => string; permission: string; run: (position: string) => Promise<SlotInstance | null> };
  /** Renders the block (an instance: its key) at a position. */
  render: (position: string, key?: string, ctx?: PageContext) => Node | null | Promise<Node | null>;
}

/** An instance of a block (see SlotDef.instances). */
export interface SlotInstance { key: string; label: string; position: string; order?: number }

/** A block that can be placed: a slot or one instance of it. */
export interface PlaceableBlock { id: string; label: string; position: string; order: number; slot: SlotDef; key?: string; kind: PositionKind; always?: boolean; options?: BlockOptions }

// ---------------------------------------------------------------- placement


let placementCategory = 0;
let placementElement = 0;
// a page in a category is shown (also the category Website, id 0)
let placementInCategory = false;
let placementCache: { key: string; levels: Promise<PlacementLevel[]> } | null = null;

/** Sets the category (and element) of the page shown: their placements
 * apply. */
/** The category and the page shown now (0: none), as the placement uses them. */
export function shownPage(): { category: number; element: number } {
  return { category: placementCategory, element: placementElement };
}

export function setPlacementContext(categoryId: number, elementId = 0, inCategory = categoryId > 0): void {
  if (placementCategory === categoryId && placementElement === elementId && placementInCategory === inCategory) return;
  placementCategory = categoryId;
  placementElement = elementId;
  placementInCategory = inCategory;
  // the positions may already be filled for the previous page: fill them
  // again with the placements of this category (once per change; new
  // positions wait for it)
  refreshPending = true;
  queueMicrotask(() => void refreshPositions());
}

/** Drops the cached placements and instance lists (after they were changed). */
export function invalidatePlacements(): void {
  placementCache = null;
  blockCache = null;
}

let blockCache: Promise<PlaceableBlock[]> | null = null;

/** The blocks that can be placed: every slot except "*", and the instances
 * of slots with instances (loaded again with every refresh of the
 * positions; plugins cache their own lists). */
export function placeableBlocks(): Promise<PlaceableBlock[]> {
  if (!blockCache) {
    const p = (async () => {
      const out: PlaceableBlock[] = [];
      for (const s of slots) {
        if (s.instances) {
          let list: SlotInstance[] = [];
          try { list = await s.instances(); } catch (e) { console.error(`instances of ${s.id} failed`, e); }
          for (const i of list) out.push({ id: i.key ? `${s.id}/${i.key}` : s.id, label: i.label, position: i.position, order: i.order ?? s.order ?? 50, slot: s, key: i.key, kind: s.kind ?? 'site' });
        } else if (s.position !== '*') {
          out.push({ id: s.id, label: s.label?.() ?? s.id, position: defaultPosition(s), order: s.order ?? 50, slot: s, kind: s.kind ?? 'site', always: s.always, options: s.defaultOptions });
        }
      }
      return out;
    })();
    blockCache = p;
  }
  return blockCache;
}

/** The placement levels of the page shown (cached). */
export function currentPlacementLevels(): Promise<PlacementLevel[]> {
  return placementLevels();
}

function placementLevels(): Promise<PlacementLevel[]> {
  const tpl = activeTemplate()?.id ?? '';
  const key = `${tpl}|${placementInCategory ? placementCategory : '-'}|${placementElement}|${state.user?.id ?? 0}`;
  if (placementCache?.key !== key) {
    const q = new URLSearchParams({ template: tpl });
    if (placementInCategory) q.set('category', String(placementCategory));
    if (placementElement) q.set('element', String(placementElement));
    placementCache = { key, levels: api.get<PlacementLevel[]>(`placements?${q}`).catch(() => []) };
  }
  return placementCache.levels;
}

const slots: SlotDef[] = [];

/** The name of a registered block (also of a block with instances, such
 * as the menus), or undefined. */
export function slotLabel(id: string): string | undefined {
  const s = slots.find((x) => x.id === id);
  return s ? (s.label?.() ?? s.id) : undefined;
}
const positionEls = new Map<string, Set<HTMLElement>>();

/** Registers a widget for a template position (e.g. "header", "sidebar", "footer"). */
export function registerSlot(def: SlotDef): void {
  slots.push(def);
  slots.sort((a, b) => (a.order ?? 50) - (b.order ?? 50));
}

/** The default position of a block: for a part of an element page the one
 * its manifest names (element_parts; the server knows the same list), else
 * the one it was registered with. */
function defaultPosition(s: SlotDef): string {
  if (s.kind !== 'element') return s.position;
  const part = state.site?.element_parts?.find((p) => p.id === s.id);
  return part ? part.position : s.position;
}

/** Names every part of element pages registered here that no manifest
 * names (element_parts): a mistake of its plugin, as the server would not
 * know where it may go. Called once the site is known. */
export function checkElementParts(): void {
  const named = new Set((state.site?.element_parts ?? []).map((p) => p.id));
  for (const s of slots) {
    if (s.kind === 'element' && !named.has(s.id)) console.error(`ewiki: the part "${s.id}" of element pages is not named in element_parts of a manifest`);
  }
}

const slotOf = new WeakMap<Node, string>();

/** Path of child indexes from root to node. */
function pathTo(root: Node, node: Node): number[] {
  const path: number[] = [];
  for (let n: Node | null = node; n && n !== root; n = n.parentNode) {
    if (!n.parentNode) return [];
    path.unshift(Array.prototype.indexOf.call(n.parentNode.childNodes, n));
  }
  return path;
}

const elementCtx = new WeakMap<HTMLElement, { ctx: PageContext; filled?: () => void }>();

// ------------------------------------------------------------ options of placed blocks

const optionFrames = new WeakMap<Node, { key: string; frame: HTMLElement }>();

/** A placed block with options: a frame with the look of its options (see
 * optionframes.ts). The same node keeps its frame (nothing is moved out of
 * the page that need not be). */
function withOptions(n: Node, o: BlockOptions): Node {
  const key = optionsKey(o);
  const have = optionFrames.get(n);
  if (have && have.key === key) return have.frame;
  const body = h('div', { class: 'ew-bo-body' });
  const frame = h('div', { class: 'ew-bo' }, body);
  if (!styleFrame(frame, o)) return n; // options of an invalid form are ignored
  body.append(n);
  closableFrame(frame, o);
  optionFrames.set(n, { key, frame });
  return frame;
}

const fillGen = new WeakMap<HTMLElement, number>();
let refreshPending = false;
// the latest filling of each container, and the containers of a page that is
// built before it goes into the document (see placedFirst)
const fillDone = new WeakMap<HTMLElement, Promise<void>>();
const beforeMount = new WeakSet<HTMLElement>();
let held: Promise<unknown>[] = [];

/**
 * Lets the view being built wait for work that changes its layout (an editor
 * that loads its file, …): the view is shown when it is done, so nothing
 * moves afterwards (at most for the time placedFirst allows). Only for work
 * started while a view is built.
 */
export function holdView(p: Promise<unknown>): void {
  held.push(p.catch(() => undefined));
}

function track(el: HTMLElement, name: string): Promise<void> {
  const p = fill(el, name);
  fillDone.set(el, p);
  return p;
}

// every view waits for the blocks of its positions before it is shown
onBeforeMount((view) => placedFirst(view));

/**
 * Waits until the positions of a page built in root are filled, so the page
 * goes into the document with its toolbar, footer and blocks at once and
 * nothing moves afterwards (layout shift). A block that takes longer than
 * maxMs does not hold the page back: it appears when it is ready.
 */
export async function placedFirst(root: HTMLElement, maxMs = 1500): Promise<void> {
  const els = Array.from(root.querySelectorAll<HTMLElement>('.ew-pos')).filter((e) => elementCtx.has(e));
  for (const e of els) beforeMount.add(e);
  // the filling of the positions of a new page starts in a microtask (setPlacementContext)
  await new Promise<void>((r) => queueMicrotask(r));
  const work = held;
  held = [];
  // the fonts of the text and the headings (preloaded): text set in a fallback
  // font first would change its width when they arrive
  const cs = getComputedStyle(document.body);
  for (const f of [`1em ${cs.fontFamily}`, `700 1em ${cs.getPropertyValue('--ew-heading-font').trim() || cs.fontFamily}`]) {
    work.push(document.fonts.load(f).catch(() => undefined));
  }
  let timer = 0;
  await Promise.race([
    Promise.all([...work, ...els.map((e) => (fillDone.get(e) ?? Promise.resolve()).catch(() => undefined))]),
    new Promise<void>((r) => { timer = window.setTimeout(r, maxMs); }),
  ]);
  clearTimeout(timer);
  for (const e of els) beforeMount.delete(e);
}

/** The positions of a kind on the page shown: those the template brings
 * (also the positions of the pages come from the template) and those every
 * template brings. */
function availOf(kind: PositionKind): readonly string[] {
  return [...new Set([...REQUIRED_PAGE_POSITIONS, ...CORE_POSITIONS, ...(activeTemplate()?.positions ?? [])])].filter((p) => kindOf(p) === kind);
}

/** Whether the template shown brings a position of a page (element-…,
 * category-…, editor-…, dashboard-…): the page shows only those. */
export function templateHasPosition(position: string): boolean {
  return (REQUIRED_PAGE_POSITIONS as readonly string[]).includes(position) || CORE_POSITIONS.includes(position) || (activeTemplate()?.positions ?? []).includes(position);
}

/** The container of a position of a page, if the template shown brings it
 * (null otherwise: the page leaves it out). */
/** The keys of the instances of a block placed at a position of the page
 * shown, in their order (as the position shows them; e.g. the first default
 * element in the content of a category page gives the page its title). */
export async function placedKeys(slotId: string, position: string): Promise<string[]> {
  const blocks = await placeableBlocks();
  const placed = resolvePlacements(await placementLevels(), blocks, { personal: !!state.site.personal_placement });
  const out: { key: string; sort: number }[] = [];
  for (const b of blocks) {
    if (b.slot.id !== slotId || !b.key) continue;
    const ps = placed.get(b.id) ?? [];
    for (const p of b.slot.single ? ps.slice(0, 1) : ps) {
      if (p.position === position && shownNow(p.options, Date.now(), !!state.user, state.lang)) out.push({ key: b.key, sort: p.sort });
    }
  }
  return out.sort((a, b) => a.sort - b.sort).map((x) => x.key);
}

export function pagePosition(name: PagePosition, ctx: PageContext, filled?: () => void): HTMLElement | null {
  return templateHasPosition(name) ? pagePositionContainer(name, ctx, filled) : null;
}

async function fill(el: HTMLElement, name: string): Promise<void> {
  // only the latest filling of a container applies (an older one may finish later)
  const gen = (fillGen.get(el) ?? 0) + 1;
  fillGen.set(el, gen);
  const nodes: Node[] = [];
  const blocks = await placeableBlocks();
  const placed = resolvePlacements(await placementLevels(), blocks, { personal: !!state.site.personal_placement });
  const tplPositions = activeTemplate()?.positions ?? [];
  const ec = elementCtx.get(el);
  const kind = kindOf(name);
  if (kind !== 'site' && !ec) return; // positions of a page belong to that page
  const here: { s: SlotDef; id: string; key?: string; sort: number; options?: BlockOptions }[] = [];
  if (kind === 'site') for (const s of slots) if (s.position === '*' && !s.instances) here.push({ s, id: s.id, sort: s.order ?? 50 });
  for (const b of blocks) {
    if (b.kind !== kind) continue;
    let ps = placed.get(b.id) ?? [];
    // blocks that must stay reachable (the user menu, the management of a
    // page …) never get lost: if one is nowhere in this template (or page),
    // it goes to the first position of the template (on a page: its default)
    if (b.always) {
      const avail = availOf(kind);
      if (!ps.some((p) => avail.includes(p.position))) ps = [{ position: kind === 'site' ? (tplPositions[0] ?? b.position) : b.position, sort: b.order }];
    }
    // a part of the editing exists once (it keeps what was typed), so does
    // the content of a page: only the first placement
    if (b.slot.editing || b.slot.single) ps = ps.slice(0, 1);
    // tiles the administration does not offer are on no dashboard
    if (kind === 'dashboard' && !tileOffered(b.id)) continue;
    // a block that stands in for this one is placed on the page: leave it out
    if (b.slot.replacedBy?.some((r) => (placed.get(r) ?? []).some((p) => availOf(kind).includes(p.position)))) continue;
    for (const p of ps) {
      if (p.position !== name) continue;
      // reading or editing the page: the parts of the editing only while it
      // is edited, other blocks while it is edited only when so placed
      if (kind === 'element' && !showsWhile(b.slot, p.options, !!ec?.ctx.editing, state.editMode)) continue;
      // options may show a block only to some, at some times, in some languages (display only)
      if (!shownNow(p.options, Date.now(), !!state.user, state.lang)) continue;
      here.push({ s: b.slot, id: b.id, key: b.key, sort: p.sort, options: p.options });
    }
  }
  here.sort((a, b) => a.sort - b.sort);
  // render all at once (each block loads its own data)
  const rendered = await Promise.all(here.map(async ({ s, id, key, options }) => {
    try {
      const n0 = await s.render(name, key, ec?.ctx);
      const n = n0 && options && Object.keys(options).length ? withOptions(n0, options) : n0;
      // a tile of the dashboard: a frame (moving it with the mouse takes the frame)
      if (n && kind === 'dashboard') return { id, n: h('div', { class: 'ew-tile', 'data-block': id }, n) };
      return { id, n };
    } catch (e) {
      console.error(`slot ${id} failed`, e);
      return { id, n: null };
    }
  }));
  for (const { id, n } of rendered) {
    if (n) {
      slotOf.set(n, id);
      nodes.push(n);
    }
  }
  // Keep the keyboard focus on the same control when a position is
  // re-rendered (e.g. the language selector after switching the language).
  const active = document.activeElement;
  let restore: { slot: string; path: number[] } | null = null;
  if (active && el.contains(active)) {
    const top = Array.from(el.childNodes).find((c) => c.contains(active));
    const slot = top && slotOf.get(top);
    if (top && slot) restore = { slot, path: pathTo(top, active) };
  }
  // newer filling, or the page was left (a page still being built is not in the document yet)
  if (fillGen.get(el) !== gen || (!el.isConnected && ec && !beforeMount.has(el))) return;
  reconcile(el, nodes);
  if (restore) {
    let n: Node | undefined = nodes.find((x) => slotOf.get(x) === restore!.slot);
    for (const i of restore.path) n = n?.childNodes[i];
    if (n instanceof HTMLElement) n.focus();
  }
  ec?.filled?.();
}

/** Puts nodes as the children of el, moving only what is not in place: a
 * node that stays (the content of a page with its editor) is not taken out
 * of the page. */
function reconcile(el: HTMLElement, nodes: Node[]): void {
  const keep = new Set(nodes);
  for (const c of Array.from(el.childNodes)) if (!keep.has(c)) c.remove();
  nodes.forEach((n, i) => {
    const at = el.childNodes[i];
    if (at !== n) el.insertBefore(n, at ?? null);
  });
}

/** Creates a live position container. */
export function positionContainer(name: string, tag: keyof HTMLElementTagNameMap = 'div'): HTMLElement {
  const el = document.createElement(tag);
  el.className = `ew-pos ew-pos--${name}`;
  el.dataset.position = name;
  el.dataset.label = positionLabel(name);
  if (!positionEls.has(name)) positionEls.set(name, new Set());
  positionEls.get(name)!.add(el);
  void track(el, name);
  return el;
}

/** Whether the administration offers a tile for the own dashboard
 * (ui.dashboard_tiles; empty = all). */
export function tileOffered(id: string): boolean {
  const offered = state.site.dashboard_tiles ?? [];
  return offered.length === 0 || offered.includes(id);
}

/** Creates a live position of an element page (element-header …) or of the
 * editing page (editor-header …) for the page shown; filled is called after
 * every filling. */
export function pagePositionContainer(name: PagePosition, ctx: PageContext, filled?: () => void): HTMLElement {
  const el = document.createElement('div');
  el.className = `ew-pos ew-pos--${name}`;
  el.dataset.position = name;
  el.dataset.label = positionLabel(name);
  // a group of buttons, a side column: named only when there is something in it
  const toolbar = name === 'element-toolbar';
  const role = toolbar ? 'group' : name === 'element-aside' || name === 'element-properties' ? 'complementary' : '';
  const label = toolbar ? t('common.actions') : positionLabel(name);
  elementCtx.set(el, {
    ctx, filled: () => {
      if (role && el.childNodes.length) {
        el.setAttribute('role', role);
        el.setAttribute('aria-label', label);
      } else {
        el.removeAttribute('role');
        el.removeAttribute('aria-label');
      }
      filled?.();
    },
  });
  if (!positionEls.has(name)) positionEls.set(name, new Set());
  positionEls.get(name)!.add(el);
  if (!refreshPending) void track(el, name);
  return el;
}

/** Re-renders all positions (after navigation, login, language change). */
export function refreshPositions(): Promise<void> {
  refreshPending = false;
  blockCache = null; // instances may have changed (a new menu …)
  const jobs: Promise<void>[] = [];
  for (const [name, els] of positionEls) {
    for (const el of els) {
      // a new container not yet in the page is filled too (it waited for this)
      if (!el.isConnected && fillGen.has(el)) els.delete(el);
      else jobs.push(track(el, name));
    }
  }
  return Promise.all(jobs).then(() => undefined);
}

onChange(() => void refreshPositions());

// ---------------------------------------------------------------- element editors

export interface EditorContext {
  /** Where the editor puts its formatting toolbar (a block of the editing
   * page that can be moved or hidden); without it the toolbar stays above
   * the editing surface. */
  toolbarHost?: HTMLElement;
  /** Buttons of the formatting toolbar to show (names as in
   * content.EditorTools; undefined or ['*'] = all). Hiding a button does
   * not forbid the formatting (shortcuts and Markdown keep working). */
  tools?: string[];
  lang: string;
  type: string;
  /** Label id to reference from the editing surface (aria-labelledby). */
  labelId: string;
  /** Id of the element being edited (undefined while creating). */
  elementId?: number;
  /** Id of the draft of a new element being edited (undefined otherwise). */
  draftId?: number;
  /** Live editing: another editor saved revision rev (the base of the next save). */
  onRemoteSave?: (rev: number, by?: string) => void;
}

export interface EditorInstance {
  getBody(): unknown;
  /** Returns an error message if the content is invalid. */
  validate?(): string | null;
  /** The host saved revision rev (live editing tells the other editors). */
  saved?(rev: number): void;
  destroy?(): void;
}

export type EditorFactory = (container: HTMLElement, body: unknown, ctx: EditorContext) => EditorInstance;

const editors = new Map<string, EditorFactory>();

/** Whether the toolbar shows button tool (see EditorContext.tools). */
export function toolShown(tools: string[] | undefined, tool: string): boolean {
  return !tools || tools.includes('*') || tools.includes(tool);
}

/** Registers the editor of an element type. */
export function registerEditor(type: string, factory: EditorFactory): void {
  editors.set(type, factory);
}

/** Returns the editor of a type (plugins can wrap the editor of a base type). */
export function getEditor(type: string): EditorFactory | undefined {
  return editors.get(type);
}

// ---------------------------------------------------------------- admin pages

/**
 * The areas of the administration menu, in their order. A page without an
 * area (plugins written before) is listed under 'extensions'.
 */
export const ADMIN_AREAS = ['overview', 'auth', 'people', 'appearance', 'content', 'integrations', 'security', 'operations', 'extensions'] as const;
export type AdminArea = typeof ADMIN_AREAS[number];

export interface AdminPage {
  id: string;
  label: () => string;
  /** where the page is listed in the administration menu (default 'extensions') */
  area?: AdminArea;
  order?: number;
  /** global permission needed for the page (declared in plugin.json); default: administrators only */
  permission?: string;
  render: (container: HTMLElement) => Promise<void> | void;
}

const adminPages: AdminPage[] = [];

/** What a tab of Administration → Templates gets: the parameters of the
 * address (?tab=…&…), a way to open another tab of the same view, and the
 * ways between the views: the overview with the tabs for all templates, and
 * the edit view of one template (?edit=ID) with its own tabs. */
export interface TemplateTabContext {
  params: URLSearchParams;
  open: (tab: string, params?: Record<string, string>) => void;
  /** the template of the edit view; empty in the overview */
  template: string;
  /** opens the edit view of a template, on a tab of it (default: the first) */
  edit: (template: string, tab?: string) => void;
  /** back to the overview of all templates */
  overview: () => void;
  /** the edit view of a template is one unit (decision of the project
   * owner, 03.12.2026): a tab that changes something registers its part
   * here and has no save button of its own; Save and Cancel below every
   * tab save or drop all parts. Undefined in the overview. */
  unit?: (part: TemplateUnitPart) => void;
  /** whether any part of the unit has changes: an immediate action (reset
   * all, restore a version) refuses then. Undefined in the overview. */
  unitDirty?: () => boolean;
}

/** A part of the edit view of a template saved with its button Save. */
export interface TemplateUnitPart {
  /** whether the part has changes not saved yet */
  dirty(): boolean;
  /** saves the changes; throws with a message the person can act on */
  save(): Promise<void>;
}

/** A tab of Administration → Templates added by a plugin. A tab for all
 * templates (fonts, import, trash) is in the overview; a tab of one
 * template (designer) is in its edit view, for the templates it is
 * available for. */
export interface TemplateTab {
  id: string;
  label: () => string;
  order?: number;
  /** global permission needed for the tab */
  permission?: string;
  /** "template": a tab of the edit view of one template (default "all") */
  scope?: 'all' | 'template';
  /** for tabs of one template: whether the tab is there for this template */
  available?: (template: string) => Promise<boolean> | boolean;
  render: (panel: HTMLElement, ctx: TemplateTabContext) => Promise<void> | void;
}

const templateTabs: TemplateTab[] = [];

/** Adds a tab to Administration → Templates. */
export function registerTemplateTab(tab: TemplateTab): void {
  templateTabs.push(tab);
  templateTabs.sort((a, b) => (a.order ?? 50) - (b.order ?? 50));
}

export function listTemplateTabs(): TemplateTab[] {
  return [...templateTabs];
}

/** What a plugin adds to the card of a template in the overview: the kind
 * of the template, its current name (also of a template made after the
 * page was loaded) and buttons (copy, edit …); null for templates it does
 * not know. */
export interface TemplateCardInfo { name?: string; kind?: string; actions: (HTMLElement | null)[] }
/** Loads what a plugin needs once per drawing of the overview. */
export type TemplateCardSource = (ctx: TemplateTabContext & { reload: () => void }) => Promise<(id: string) => TemplateCardInfo | null>;

const templateCardSources: TemplateCardSource[] = [];

/** Adds kinds and buttons to the cards of the overview of templates. */
export function registerTemplateCards(source: TemplateCardSource): void {
  templateCardSources.push(source);
}

export function listTemplateCardSources(): TemplateCardSource[] {
  return [...templateCardSources];
}

export interface UserAdminField {
  id: string;
  /** A part of the dialog "edit user" (administrators); save runs after the core data was saved. */
  render: (userID: number) => { el: HTMLElement; save: () => Promise<void> };
}

const userAdminFields: UserAdminField[] = [];

/** Adds a part to the dialog "edit user" (e.g. allowed networks). */
export function registerUserAdminField(f: UserAdminField): void {
  userAdminFields.push(f);
}

export function listUserAdminFields(): UserAdminField[] {
  return userAdminFields;
}

/** Adds a page to the administration area (/app/admin/<id>). */
export function registerAdminPage(p: AdminPage): void {
  adminPages.push(p);
  adminPages.sort((a, b) => (a.order ?? 50) - (b.order ?? 50));
}

export function listAdminPages(): AdminPage[] {
  return adminPages;
}

/** The management of the elements of one type in Administration →
 * Content → By type (menus, carousels …: decision of the project owner,
 * 01.12.2026); listed there also before the first one exists. */
export interface TypeAdmin {
  /** the element type */
  type: string;
  /** global permission needed to manage them (declared in plugin.json) */
  permission: string;
  /** renders the management (new, edit, delete …) below the heading of the type */
  render: (box: HTMLElement) => Promise<void> | void;
}

const typeAdmins: TypeAdmin[] = [];

/** Registers the management of an element type (see TypeAdmin). */
export function registerTypeAdmin(a: TypeAdmin): void {
  typeAdmins.push(a);
}

/** The management of an element type, if a plugin registered one. */
export function typeAdmin(type: string): TypeAdmin | undefined {
  return typeAdmins.find((a) => a.type === type);
}

/** Every registered management of an element type. */
export function listTypeAdmins(): TypeAdmin[] {
  return typeAdmins;
}

/** Element type label in the current language. */
export function typeLabel(id: string): string {
  const ti = state.site?.element_types.find((x) => x.id === id);
  return ti ? (ti.labels[state.lang] || ti.labels.en || id) : id;
}

// ---------------------------------------------------------------- element extensions

export interface ElementExtension {
  id: string;
  order?: number;
  /** Name in the placement administration. */
  label?: () => string;
  /** Rendered below the content of an element page (e.g. comments), or above it with placement "top" (e.g. page properties); editing: on the page of the editor. */
  render: (el: import('./core/types').ElementView, ctx: { editing: boolean }) => Node | null | Promise<Node | null>;
  placement?: 'top' | 'bottom';
  /** Options of its default placement (see SlotDef.defaultOptions). */
  defaultOptions?: BlockOptions;
}

const elementExtensions: ElementExtension[] = [];

/** Registers a control of a widget (search, "new post" …) as an element
 * block of the pages of its element type: on its own page the widget hands
 * the control over (provideWidgetControls under key); there it can be
 * moved, hidden or repeated like any block. */
export function registerWidgetControl(c: { id: string; type: string; key: string; label: () => string; position: (typeof ELEMENT_POSITIONS)[number]; order?: number }): void {
  registerSlot({ id: c.id, kind: 'element', position: c.position, order: c.order ?? 50, label: c.label,
    render: async (_p, _k, ctx) => {
      if (!ctx?.view || ctx.view.type !== c.type) return null;
      return (await widgetControls(ctx.view.id))[c.key]?.({ title: ctx.view.title }) ?? null;
    } });
}

/** Adds a section to every element page: an element block (id of the
 * extension) at element-footer, or element-header with placement "top". */
export function registerElementExtension(x: ElementExtension): void {
  elementExtensions.push(x);
  elementExtensions.sort((a, b) => (a.order ?? 50) - (b.order ?? 50));
  registerSlot({ id: x.id, kind: 'element', position: x.placement === 'top' ? 'element-header' : 'element-footer', order: 100 + (x.order ?? 50), label: x.label ?? (() => x.id), defaultOptions: x.defaultOptions, render: (_p, _k, ctx) => (ctx?.view ? extensionOnce(x, ctx.view, !!ctx.editing) : null) });
}

/** The sections of the page shown, per page view: the positions of a page
 * are filled again after the navigation (blocks such as the editor title
 * appear then), and a section must not load its data a second time for it.
 * A new language or another person draws it anew. */
const extensionSections = new WeakMap<object, Map<string, Promise<Node | null>>>();

function extensionOnce(x: ElementExtension, view: import('./core/types').ElementView, editing: boolean): Promise<Node | null> {
  const m = extensionSections.get(view) ?? new Map<string, Promise<Node | null>>();
  extensionSections.set(view, m);
  const key = `${x.id}|${state.lang}|${state.user?.id ?? 0}|${editing}`;
  let p = m.get(key);
  if (!p) {
    p = Promise.resolve(x.render(view, { editing }));
    // a failed section may be tried again with the next filling
    p.catch(() => m.delete(key));
    m.set(key, p);
  }
  return p;
}

/** Renders all element extensions into container. */
export async function renderElementExtensions(container: HTMLElement, el: import('./core/types').ElementView, top?: HTMLElement): Promise<void> {
  for (const x of elementExtensions) {
    try {
      const n = await x.render(el, { editing: false });
      const target = x.placement === 'top' && top ? top : container;
      if (n && target.isConnected) target.append(n);
    } catch (e) {
      console.error(`element extension ${x.id} failed`, e);
    }
  }
}

// ---------------------------------------------------------------- category extensions

export interface CategoryExtension {
  id: string;
  order?: number;
  /** Rendered below the content of a category page (e.g. reactions). */
  render: (c: import('./core/types').Category) => Node | null | Promise<Node | null>;
}

const categoryExtensions: CategoryExtension[] = [];

/** Adds a section below every category page. */
export function registerCategoryExtension(x: CategoryExtension): void {
  categoryExtensions.push(x);
  categoryExtensions.sort((a, b) => (a.order ?? 50) - (b.order ?? 50));
}

/** Renders all category extensions into container. The page of a
 * category is built before it is put into the document, so the container
 * may not be connected yet: the sections go into it all the same (a page
 * left meanwhile is dropped with them). */
export async function renderCategoryExtensions(container: HTMLElement, c: import('./core/types').Category): Promise<void> {
  for (const x of categoryExtensions) {
    try {
      const n = await x.render(c);
      if (n) container.append(n);
    } catch (e) {
      console.error(`category extension ${x.id} failed`, e);
    }
  }
}

// ---------------------------------------------------------------- category settings tabs

/** A tab of the category settings (e.g. properties, appearance). visible
 * decides from the category (its permissions) whether the tab is shown.
 * render may return a part of the settings (dirty, save): it is then
 * saved with Save below every tab like the tabs of the core (the
 * settings are one unit); without, the tab acts on its own. */
export interface CategorySettingsTab {
  id: string;
  order?: number;
  label: () => string;
  visible?: (c: import('./core/types').Category) => boolean;
  render: (panel: HTMLElement, c: import('./core/types').Category) => Promise<CategorySettingsPart | void> | CategorySettingsPart | void;
}

/** A part of the category settings a plugin tab adds to the unit. */
export interface CategorySettingsPart { dirty: () => boolean; save: () => Promise<void> }

const categoryTabs: CategorySettingsTab[] = [];

export function registerCategorySettingsTab(x: CategorySettingsTab): void {
  categoryTabs.push(x);
  categoryTabs.sort((a, b) => (a.order ?? 50) - (b.order ?? 50));
}

export function listCategorySettingsTabs(): CategorySettingsTab[] {
  return categoryTabs;
}

// ---------------------------------------------------------------- profile sections

export interface ProfileSection {
  id: string;
  order?: number;
  /** A section of "My profile" (e.g. favorites); null hides it. */
  render: () => Node | null | Promise<Node | null>;
}

const profileSections: ProfileSection[] = [];

/** Adds a section to the profile page. */
export function registerProfileSection(x: ProfileSection): void {
  profileSections.push(x);
  profileSections.sort((a, b) => (a.order ?? 50) - (b.order ?? 50));
}

/** Renders the profile sections of plugins. */
export async function renderProfileSections(): Promise<Node[]> {
  const out: Node[] = [];
  for (const x of profileSections) {
    try {
      const n = await x.render();
      if (n) out.push(n);
    } catch (e) {
      console.error(`profile section ${x.id} failed`, e);
    }
  }
  return out;
}

// ---------------------------------------------------------------- menu styles (e.g. mega menu)

/** A menu item as given to menu styles (resolved for the viewer). */
export interface MenuItem {
  label: Record<string, string>;
  description?: Record<string, string>;
  href?: string;
  new_tab?: boolean;
  submenu?: boolean;
  children?: MenuItem[];
}

export interface MenuStyle {
  id: string;
  label: () => string;
  /** extra item fields the administration offers for this style */
  itemFields?: ('description')[];
  /** renders a menu (horizontal positions); link() renders an item link like the default menus */
  render: (menu: { id: number; name: string; items: MenuItem[] }, helpers: { label: (it: MenuItem) => string; link: (it: MenuItem) => HTMLElement }) => HTMLElement;
}

const menuStyles = new Map<string, MenuStyle>();

/** Registers a style for horizontal menus (plugins such as core.megamenu). */
export function registerMenuStyle(s: MenuStyle): void {
  menuStyles.set(s.id, s);
}

export function listMenuStyles(): MenuStyle[] {
  return [...menuStyles.values()];
}

// ---------------------------------------------------------------- reactions (provided by a plugin)

/** A plugin that shows reactions (e.g. core.reactions) on pages, categories and comments. */
export interface ReactionsProvider {
  /** loads the reactions of many targets at once (e.g. all comments of a page) */
  prefetch: (type: string, ids: number[]) => Promise<void>;
  /** the reaction bar of a target, or null */
  render: (type: string, id: number, title: string) => HTMLElement | null;
}

let reactionsProvider: ReactionsProvider | null = null;

export function registerReactions(p: ReactionsProvider): void {
  reactionsProvider = p;
}

/** Reaction bar of a target (null without a reactions plugin). */
export function reactionBar(type: string, id: number, title: string): HTMLElement | null {
  return reactionsProvider?.render(type, id, title) ?? null;
}

/** Loads the reactions of many targets before reactionBar is called for them. */
export async function prefetchReactions(type: string, ids: number[]): Promise<void> {
  if (reactionsProvider && ids.length) await reactionsProvider.prefetch(type, ids).catch(() => undefined);
}

// ---------------------------------------------------------------- macros (for editors)

export type { MacroParam, MacroInfo } from './core/types';

// ---------------------------------------------------------------- publish options

/** PublishOption adds a choice to the publish dialog (e.g. "show as news").
 * render returns null when the option does not apply; the value is sent to
 * the server as options[id] and applied by the plugin's content.PublishOption. */
export interface PublishOption {
  id: string;
  render: (ctx: { categoryId: number; type: string; elementId: number | null; lang: string }) => Promise<{ el: HTMLElement; value: () => unknown } | null>;
}

const publishOptions: PublishOption[] = [];

export function registerPublishOption(o: PublishOption): void {
  publishOptions.push(o);
}

export function listPublishOptions(): PublishOption[] {
  return publishOptions;
}

// ---------------------------------------------------------------- edit fields

/** EditField adds a part to the editing of elements of every type (e.g.
 * properties). Its value is sent as fields[id] when saving, publishing and
 * in drafts, and stored by the plugin's content.ElementField in the
 * transaction of the element. render returns null when it does not apply;
 * initial is the value of a draft (if any). */
export interface EditFieldContext { type: string; categoryId: number; elementId: number | null; lang: string; initial?: unknown }
export interface EditField {
  id: string;
  order?: number;
  render: (ctx: EditFieldContext) => Promise<{ el: HTMLElement; value: () => unknown; validate?: () => string | null } | null>;
}

const editFields: EditField[] = [];

export function registerEditField(f: EditField): void {
  editFields.push(f);
  editFields.sort((a, b) => (a.order ?? 50) - (b.order ?? 50));
}

export function listEditFields(): EditField[] {
  return editFields;
}

// ---------------------------------------------------------------- page actions

/** A page an element shows in its place (a chapter of a handbook): view is
 * that page (loaded with the permissions of the reader), trail the step
 * between the category and it in the path (the handbook). */
export interface ShownPage { view: import('./core/types').ElementView; trail?: { title: string; href: string } }

const shownPages = new Map<string, (el: import('./core/types').ElementView, query: URLSearchParams) => Promise<ShownPage | null>>();

/** registerShownPage lets an element type show another page in its place,
 * like a page from another category: the page shows that page (title,
 * content and actions on it) in the path and layout of the element, whose
 * own buttons stay (edit mode). null: the element itself. */
export function registerShownPage(type: string, fn: (el: import('./core/types').ElementView, query: URLSearchParams) => Promise<ShownPage | null>): void {
  shownPages.set(type, fn);
}

/** The page an element shows in its place (null: itself). */
export async function pageShownBy(el: import('./core/types').ElementView, query: URLSearchParams): Promise<ShownPage | null> {
  const fn = shownPages.get(el.type);
  return fn ? fn(el, query) : null;
}

/** PageTarget is the page an action is for; elementType only for elements. */
export interface PageTarget { type: 'element' | 'category'; id: number; title: string; categoryId: number; elementType?: string }

/** PageAction adds a button to the actions of element and category pages
 * (e.g. "Share"); render returns null when it does not apply. */
export interface PageAction {
  id: string;
  order?: number;
  /** Name in the placement administration. */
  label?: () => string;
  render: (target: PageTarget) => HTMLElement | null;
}

const pageActions: PageAction[] = [];

/** Registers a page action. On element pages it is an element block (id of
 * the action, default position element-toolbar) that can be moved, hidden
 * or repeated; on category pages it is the category block
 * core.category.action/<id with "_" for ".">. */
export function registerPageAction(a: PageAction): void {
  pageActions.push(a);
  pageActions.sort((x, y) => (x.order ?? 50) - (y.order ?? 50));
  registerSlot({ id: a.id, kind: 'element', position: 'element-toolbar', order: 100 + (a.order ?? 50), label: a.label ?? (() => a.id), render: (_p, _k, ctx) => (ctx?.target ? a.render(ctx.target) : null) });
}

/** Further columns for the table of a category overview (the view
 * "table"), e.g. the properties of the pages. A provider offers its keys
 * and gives the values of the pages shown, with the rights of the reader;
 * what the reader may not see stays empty. */
export interface OverviewColumns {
  id: string;
  /** keys to choose in the display settings of a category */
  options(categoryId: number): Promise<{ key: string; label: string }[]>;
  /** the labels of the keys and their values (as text) for these pages */
  values(ids: number[], keys: string[], lang: string): Promise<{ columns: { key: string; label: string }[]; values: Map<number, Record<string, string>> }>;
}
const overviewColumns: OverviewColumns[] = [];

/** registerOverviewColumns adds columns for the table of category overviews. */
export function registerOverviewColumns(p: OverviewColumns): void {
  overviewColumns.push(p);
}

/** listOverviewColumns returns the providers of table columns. */
export function listOverviewColumns(): readonly OverviewColumns[] {
  return overviewColumns;
}

/** pageActionList returns the registered page actions (in order). */
export function pageActionList(): readonly PageAction[] {
  return pageActions;
}

/** pageActionButtons renders the registered page actions for a target. */
export function pageActionButtons(target: PageTarget): HTMLElement[] {
  const out: HTMLElement[] = [];
  for (const a of pageActions) {
    try {
      const el = a.render(target);
      if (el) out.push(el);
    } catch { /* a broken plugin must not break the page */ }
  }
  return out;
}
export { iconURL } from './core/icons';

/** A page shown to a reader: an element or a category (with the site's start page, category 0). */
export interface PageShown { kind: 'element' | 'category'; id: number }

const pageShownListeners: ((p: PageShown) => void)[] = [];

/** onPageShown runs fn each time a reader is shown an element or a category (e.g. statistics). */
export function onPageShown(fn: (p: PageShown) => void): void {
  pageShownListeners.push(fn);
}

/** A search the reader made, with the number of results. */
export interface Searched { query: string; results: number }

const searchedListeners: ((s: Searched) => void)[] = [];

/** onSearched runs fn after each search with a term (e.g. statistics). */
export function onSearched(fn: (s: Searched) => void): void {
  searchedListeners.push(fn);
}

/** searched tells the listeners; a failing listener never breaks the search. */
export function searched(s: Searched): void {
  for (const fn of searchedListeners) {
    try { fn(s); } catch (e) { console.error('search listener', e); }
  }
}

/** pageShown tells the listeners; a failing listener never breaks the page. */
export function pageShown(p: PageShown): void {
  for (const fn of pageShownListeners) {
    try { fn(p); } catch (e) { console.error('page shown listener', e); }
  }
}
