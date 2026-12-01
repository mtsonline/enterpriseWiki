// Administration → Appearance → Dashboard (decision 17 of the project owner,
// 30.11.2026): everything about the dashboard of the people in one place –
// the tiles everybody gets by default and the required ones (placements of
// the site at the dashboard positions, the same for every template), the
// tiles people may add themselves, and whether the dashboard is the start
// page after signing in.
import { api } from '../core/api';
import { toast } from '../core/announce';
import { h } from '../core/dom';
import { t } from '../core/i18n';
import { state } from '../core/state';
import { placementEditor } from '../components/placement';
import { button, checkbox, errorText } from '../components/ui';
import { offeredTilesForm } from './dashboard';

export async function dashboardAdmin(panel: HTMLElement): Promise<void> {
  const s = await api.get<{ config: { ui: Record<string, unknown> & { dashboard_home?: boolean } } }>('admin/settings');
  const home = checkbox(t('settings.dashboard_home'), !!s.config.ui.dashboard_home, { help: t('settings.dashboard_home_help') });
  const saveHome = button(t('common.save'), async () => {
    try {
      // the settings as they are now, only this one changed
      const now = await api.get<{ config: { ui: Record<string, unknown> } }>('admin/settings');
      await api.put('admin/settings', { ui: { ...now.config.ui, dashboard_home: home.input.checked } });
      state.site.dashboard_home = home.input.checked;
      toast(t('common.saved'));
    } catch (e) { toast(errorText(e), 'error'); }
  }, { variant: 'primary' });
  panel.replaceChildren(
    h('h1', null, t('admin.dashboard')),
    h('p', { class: 'ew-help' }, t('dashadmin.help')),
    h('section', { class: 'ew-section', 'aria-labelledby': 'ew-dash-tiles' },
      h('h2', { id: 'ew-dash-tiles' }, t('dashadmin.tiles')),
      h('p', { class: 'ew-help' }, t('dashadmin.tiles_help')),
      await placementEditor('site', '', { kinds: ['dashboard'], heading: false })),
    h('section', { class: 'ew-section', 'aria-labelledby': 'ew-dash-offered' },
      h('h2', { id: 'ew-dash-offered' }, t('dashboard.offered')),
      await offeredTilesForm()),
    h('section', { class: 'ew-section', 'aria-labelledby': 'ew-dash-home' },
      h('h2', { id: 'ew-dash-home' }, t('dashadmin.home')),
      home.el, h('div', { class: 'ew-actions' }, saveHome)));
}
