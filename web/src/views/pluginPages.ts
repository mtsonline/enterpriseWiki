// Pages of SDK plugins (views of way 1, drawn by web/src/core/pluginviews.ts):
// the page /app/p/<plugin>/<view>, and the lists of the pages a person may
// open (on the dashboard the plugins' own pages, in the administration of
// plugins their pages for administrators).
import { api } from '../core/api';
import { h, mount } from '../core/dom';
import { navigate, type RouteCtx } from '../core/router';
import { state } from '../core/state';
import { t } from '../core/i18n';
import { inLang, showPluginView, type PluginViewInfo } from '../core/pluginviews';
import { setContext } from '../components/widgets';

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
