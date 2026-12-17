// Pages and tiles of SDK plugins (views drawn by web/src/core/pluginviews.ts):
// the page /app/p/<plugin>/<view>, the lists of the pages a person may
// open (on the dashboard the plugins' own pages, in the administration of
// plugins their pages for administrators), the tiles of the dashboard
// (dashboard.tile, placed like every tile) and the tiles of the overview
// of the administration (admin.dashboard.tile). The server lists a tile
// only with its grant ui.slot:<place> confirmed.
import { api } from '../core/api';
import { h, mount } from '../core/dom';
import { navigate, type RouteCtx } from '../core/router';
import { state } from '../core/state';
import { t } from '../core/i18n';
import { inLang, showPluginView, type PluginViewInfo } from '../core/pluginviews';
import { setContext } from '../components/widgets';
import { registerSlot } from '../coreplugin';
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

/** The views of SDK plugins the person may open (none on errors). */
export async function pluginViews(): Promise<PluginViewInfo[]> {
  if (!state.user) return [];
  try { return (await api.get<{ views: PluginViewInfo[] }>('plugins/views')).views; } catch { return []; }
}

/** A list of links to the views of a place, or null without any. */
export async function pluginPagesList(slot: string, heading: string): Promise<HTMLElement | null> {
  const views = (await pluginViews()).filter((v) => v.slot === slot);
  if (!views.length) return null;
  const id = `pp-${slot.replace(/\W/g, '-')}`;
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
