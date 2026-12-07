// SDK plugins of the development mode (plugins.sdk_dev in config.yaml): a
// panel of the plugin administration for instance administrators. They run
// as their own process, confined, without a signature check; the panel says
// so plainly and shows why a plugin does not run.
import { api } from '../core/api';
import { h } from '../core/dom';
import { t } from '../core/i18n';

interface SdkStatus { state: string; reason?: string; message?: string; crashes: number; sandbox: string; sdk?: string }
interface SdkPlugin {
  id: string;
  version: string;
  name?: Record<string, string>;
  dev: boolean;
  program: string;
  net: string[] | null;
  allow_internal: boolean;
  error?: string;
  status?: SdkStatus;
}

const STATE_BADGE: Record<string, string> = { running: 'ok', starting: 'info', restarting: 'warn', degraded: 'warn', disabled: 'danger', stopped: 'warn' };

function stateCell(p: SdkPlugin): HTMLElement {
  if (p.error) return h('td', null, h('span', { class: 'ew-badge ew-badge--danger' }, t('plugins.sdk.not_running')), ' ', p.error);
  const s = p.status;
  if (!s) return h('td', null, t('plugins.sdk.not_here'));
  const known = s.state in STATE_BADGE;
  return h('td', null, h('span', { class: `ew-badge ew-badge--${STATE_BADGE[s.state] ?? 'info'}` }, known ? t(`plugins.sdk.state.${s.state}`) : s.state),
    s.reason ? ` ${s.reason}` : '', s.message ? ` ${s.message}` : '');
}

function sandboxCell(p: SdkPlugin): HTMLElement {
  const s = p.status?.sandbox;
  if (!s) return h('td', null, '–');
  if (s === 'off') return h('td', null, h('span', { class: 'ew-badge ew-badge--warn' }, t('plugins.sdk.sandbox_off')));
  return h('td', null, t('plugins.sdk.sandbox_landlock', { abi: s.replace('landlock-', '') }));
}

/** sdkPlugins is the panel; null when no SDK plugin is configured. */
export async function sdkPlugins(): Promise<HTMLElement | null> {
  const data = await api.get<{ plugins: SdkPlugin[] }>('admin/plugins/sdk');
  if (!data.plugins.length) return null;
  const lang = document.documentElement.lang || 'en';
  const headers = [t('common.name'), t('plugins.sdk.program'), t('plugins.sdk.state_title'), t('plugins.sdk.sandbox'), t('plugins.sdk.net')];
  return h('section', { class: 'ew-panel', 'aria-labelledby': 'sdk-h' },
    h('h2', { id: 'sdk-h' }, t('plugins.sdk.title')),
    h('p', { class: 'ew-notice ew-notice--warning' }, t('plugins.sdk.dev_notice')),
    h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('plugins.sdk.title')),
      h('thead', null, h('tr', null, ...headers.map((x) => h('th', { scope: 'col' }, x)))),
      h('tbody', null, ...data.plugins.map((p) => h('tr', null,
        h('th', { scope: 'row' }, p.name?.[lang] ?? p.name?.en ?? p.id, p.id ? h('br') : null, p.id ? h('code', null, `${p.id} ${p.version}`) : null),
        h('td', null, h('code', null, p.program)),
        stateCell(p),
        sandboxCell(p),
        h('td', null, p.net?.length ? h('ul', { class: 'ew-plain-list' }, ...p.net.map((n) => h('li', null, h('code', null, n)))) : t('plugins.sdk.no_net'),
          p.allow_internal ? h('p', { class: 'ew-help' }, t('plugins.sdk.internal_allowed')) : null))))));
}
