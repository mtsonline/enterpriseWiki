// Pages and tiles of SDK plugins (views drawn by web/src/core/pluginviews.ts):
// the page /app/p/<plugin>/<view>, the lists of the pages a person may
// open (on the dashboard the plugins' own pages, in the administration of
// plugins their pages for administrators), the tiles of the dashboard
// (dashboard.tile, placed like every tile) and the tiles of the overview
// of the administration (admin.dashboard.tile), and the places beside
// content: a panel of a page (element.panel) or of the pages of a space
// (space.sidebar), placed like every part of a page, and entries of the
// menu of a page that open the view in a dialog (element.action). The
// server lists a view outside the plugin's own pages only with its grant
// ui.slot:<place> confirmed, and hands it only a page or space the person
// may see.
import { api } from '../core/api';
import { h, mount } from '../core/dom';
import { navigate, type RouteCtx } from '../core/router';
import { state } from '../core/state';
import { t } from '../core/i18n';
import { inLang, showPluginView, type PluginViewInfo } from '../core/pluginviews';
import { currentSpace, setContext } from '../components/widgets';
import { registerPageAction, registerSlot, type PageContext } from '../coreplugin';
import { button, openDialog } from '../components/ui';
import { tile } from '../components/tile';
import { tileKey } from '../core/tilekey';

/** The page of one view of an SDK plugin. */
export async function pluginPageView({ params, main }: RouteCtx): Promise<void> {
  setContext(0, [], []);
  if (!state.user) {
    navigate(`/app/login?next=${encodeURIComponent(location.pathname)}`, { replace: true });
    return;
  }
  const views = await pluginViews();
  const v = views.find((x) => x.plugin === params.plugin && x.view === params.view);
  const box = h('div', { class: 'ew-plugin-view' });
  mount(main, h('div', { class: 'ew-narrow' }, h('h1', null, v ? inLang(v.title) : t('pluginview.title')),
    h('p', { class: 'ew-help' }, t('pluginview.by', { plugin: params.plugin })), box));
  document.title = v ? inLang(v.title) : t('pluginview.title');
  await showPluginView(box, params.plugin, params.view);
}

/** The views of SDK plugins the person may open (none on errors); asked
 * once for every part of a page drawn within a few seconds. */
let viewsCache: { user: number; at: number; list: Promise<PluginViewInfo[]> } | null = null;
export async function pluginViews(): Promise<PluginViewInfo[]> {
  if (!state.user) return [];
  const user = state.user.id;
  if (!viewsCache || viewsCache.user !== user || Date.now() - viewsCache.at > 10_000) {
    viewsCache = { user, at: Date.now(), list: api.get<{ views: PluginViewInfo[] }>('plugins/views').then((r) => r.views, () => []) };
  }
  return viewsCache.list;
}

/** A list of links to the views of a place, or null without any. */
export async function pluginPagesList(slot: string, heading: string): Promise<HTMLElement | null> {
  const views = (await pluginViews()).filter((v) => v.slot === slot);
  if (!views.length) return null;
  const id = `ew-pp-${slot.replace(/\W/g, '-')}`;
  return h('section', { class: 'ew-section', 'aria-labelledby': id }, h('h2', { id }, heading),
    h('ul', { class: 'ew-plain-list' }, ...views.map((v) => h('li', null,
      h('a', { href: `/app/p/${encodeURIComponent(v.plugin)}/${encodeURIComponent(v.view)}` }, inLang(v.title))))));
}

/** The block of the tiles of SDK plugins on the dashboard; each tile is an
 * instance of it ("core.dash.plugin/<key>"). */
const TILE_BLOCK = 'core.dash.plugin';

/** Registers the tiles of SDK plugins as instances of one block of the dashboard. */
export function registerPluginTiles(): void {
  const tiles = async () => (await pluginViews()).filter((v) => v.slot === 'dashboard.tile');
  registerSlot({
    id: TILE_BLOCK, kind: 'dashboard', position: 'dashboard-3', order: 60, label: () => t('block.core.dash.plugin'),
    instances: async () => (await tiles()).map((v, i) => ({ key: tileKey(v.plugin, v.view), label: inLang(v.title), position: 'dashboard-3', order: 60 + i / 100 })),
    render: async (_position, key) => {
      const v = (await tiles()).find((x) => tileKey(x.plugin, x.view) === key);
      if (!v) return null;
      return pluginTile(v);
    },
  });
}

/** A tile with a view of a plugin (drawn after the tile is in the page). */
function pluginTile(v: PluginViewInfo): HTMLElement {
  const box = h('div', { class: 'ew-plugin-view' });
  void showPluginView(box, v.plugin, v.view);
  return tile(inLang(v.title), box);
}

/** The tiles of SDK plugins for the overview of the administration (none without any). */
export async function adminPluginTiles(): Promise<HTMLElement[]> {
  return (await pluginViews()).filter((v) => v.slot === 'admin.dashboard.tile')
    .map((v) => h('div', { class: 'ew-tile ew-ov-tile' }, pluginTile(v)));
}

/** The part of pages for the panels of SDK plugins beside content; each
 * panel is an instance of it ("core.element.plugin/<key>"). */
const PANEL_BLOCK = 'core.element.plugin';

/** The parameters of a panel on the page of ctx, or null where it does not
 * show: a panel of a page only on pages, a panel of a space on the pages
 * and categories of a visible space, both only while the page is read. */
function panelParams(v: PluginViewInfo, ctx?: PageContext): Record<string, number> | null {
  if (!ctx || ctx.editing) return null;
  if (v.slot === 'element.panel') return ctx.target?.type === 'element' ? { element: ctx.target.id } : null;
  return currentSpace ? { space: currentSpace.id } : null;
}

/** Registers the panels and the menu entries of SDK plugins beside content. */
export function registerPluginPanels(): void {
  const panels = async () => (await pluginViews()).filter((v) => v.slot === 'element.panel' || v.slot === 'space.sidebar');
  registerSlot({
    id: PANEL_BLOCK, kind: 'element', position: 'element-aside', order: 80, label: () => t('block.core.element.plugin'),
    instances: async () => (await panels()).map((v, i) => ({ key: tileKey(v.plugin, v.view), label: inLang(v.title), position: 'element-aside', order: 80 + i / 100 })),
    render: async (_position, key, ctx) => {
      const v = (await panels()).find((x) => tileKey(x.plugin, x.view) === key);
      const params = v ? panelParams(v, ctx) : null;
      if (!v || !params) return null;
      const box = h('div', { class: 'ew-plugin-view' });
      const panel = h('section', { class: 'ew-plugin-panel', 'aria-label': inLang(v.title) }, h('h2', { class: 'ew-plugin-panel-title' }, inLang(v.title)), box);
      // asked only when it comes into view: a page with many panels does
      // not ask all plugins at once
      const seen = new IntersectionObserver((entries) => {
        if (!entries.some((en) => en.isIntersecting)) return;
        seen.disconnect();
        void showPluginView(box, v.plugin, v.view, JSON.stringify(params));
      });
      seen.observe(panel);
      return panel;
    },
  });
  // the menu entries of a page: one button per view, each opens a dialog
  registerPageAction({
    id: 'core.element.plugin-actions', order: 95, label: () => t('block.core.element.plugin-actions'),
    render: (target) => {
      if (target.type !== 'element') return null;
      const group = h('span', { class: 'ew-plugin-actions', hidden: true });
      void pluginViews().then((views) => {
        for (const v of views.filter((x) => x.slot === 'element.action')) {
          group.append(button(inLang(v.title), () => {
            const box = h('div', { class: 'ew-plugin-view' });
            openDialog(inLang(v.title), box, [], { wide: true });
            void showPluginView(box, v.plugin, v.view, JSON.stringify({ element: target.id }));
          }, { variant: 'secondary' }));
          group.hidden = false;
        }
      });
      return group;
    },
  });
}
