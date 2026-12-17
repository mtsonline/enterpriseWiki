// Administration → Security → Keys and certificates: the inventory of keys,
// certificates and secrets with the quantum traffic light (facts only,
// never a secret part; permission core.keys.view).
import { api } from '../core/api';
import { fmtDate, h, mount } from '../core/dom';
import { t } from '../core/i18n';
import { hasPerm, state } from '../core/state';
import { toast } from '../core/announce';
import { button, confirmDialog, errorText, pageHeader } from '../components/ui';
import { approvalsSection, requestAction } from './adminKeyApprovals';
import { emergencySection, useEmergencyDialog } from './adminKeyEmergency';
import { trustSection } from './adminKeyTrust';
import { backupSection } from './adminKeyBackup';
import { anchorSection } from './adminKeyAnchor';

type Light = 'green' | 'yellow' | 'red' | '';

export interface KeyItem {
  id: string; owner: string; kind: string; purpose: string; algorithm: string; store: string; protected: boolean;
  count?: number; created?: string; expires?: string; retired?: string; light: Light; advice?: string; renewable?: boolean;
}

/** The light as symbol and text: never colour alone (WCAG 1.4.1). */
function lightCell(l: Light): HTMLElement {
  const name = l || 'none';
  const symbol = { green: '●', yellow: '▲', red: '■', none: '○' }[name];
  return h('span', { class: `ew-keylight ew-keylight--${name}` }, h('span', { 'aria-hidden': 'true' }, symbol), ' ', t(`keys.light.${name}`));
}

function dates(it: KeyItem): HTMLElement {
  const lang = state.lang;
  const lines: string[] = [];
  if (it.count !== undefined) lines.push(t('keys.count', { n: it.count }));
  if (it.created) lines.push(t('keys.created', { date: fmtDate(it.created, lang) }));
  if (it.expires) lines.push(t(new Date(it.expires) < new Date() ? 'keys.expired' : 'keys.expires', { date: fmtDate(it.expires, lang) }));
  if (it.retired) lines.push(t('keys.retired', { date: fmtDate(it.retired, lang) }));
  return h('ul', { class: 'ew-plain-list' }, ...lines.map((x) => h('li', null, x)));
}

/** renewButton asks to renew a key (core.keys.manage): a request that the
 * caller confirms with a signature at once; it runs when its policy is met
 * (K3b). A new version then signs, the old one only verifies. */
function renewButton(it: KeyItem, panel: HTMLElement): HTMLElement | null {
  if (!it.renewable || !hasPerm('core.keys.manage')) return null;
  const name = it.id.split('@')[0];
  return h('div', null, button(t('keys.renew'), async () => {
    if (!(await confirmDialog(t('keys.renew_confirm', { key: name }), t('keys.renew')))) return;
    try {
      await requestAction('core.keys.renew', { name });
    } catch (e) { toast(errorText(e), 'error'); }
    await keysAdmin(panel);
  }, { variant: 'secondary', ariaLabel: t('keys.renew_label', { key: name }) }));
}

export async function keysAdmin(panel: HTMLElement): Promise<void> {
  const reload = () => keysAdmin(panel);
  const emergency = await api.get<{ active: unknown }>('admin/keys/emergency');
  const res = await api.get<{ items: KeyItem[]; lights: Record<'green' | 'yellow' | 'red', number> }>('admin/keys');
  const head = ['light', 'purpose', 'algorithm', 'store', 'protected', 'dates', 'advice'];
  const table = res.items.length ? h('div', { class: 'ew-table-wrap', role: 'region', 'aria-label': t('admin.keys'), tabindex: '0' },
    h('table', { class: 'ew-table ew-keys-table' }, h('caption', { class: 'sr-only' }, t('admin.keys')),
      h('thead', null, h('tr', null, ...head.map((c) => h('th', { scope: 'col' }, t(`keys.col.${c}`))))),
      h('tbody', null, ...res.items.map((it) => h('tr', { 'data-key': it.id },
        h('td', null, lightCell(it.light)),
        h('th', { scope: 'row' }, t(it.purpose), h('br'), h('small', null, h('code', null, it.id), it.owner !== 'core' ? ` · ${t('keys.owner', { owner: it.owner })}` : '')),
        h('td', null, it.algorithm),
        h('td', null, t(`keys.store.${it.store}`)),
        h('td', null, it.store === 'none' || it.store === 'program' ? '–' : t(it.protected ? 'keys.yes' : 'keys.no')),
        h('td', null, dates(it)),
        h('td', null, it.advice ? t(it.advice) : '', renewButton(it, panel))))))) : h('p', null, t('keys.empty'));
  // the key log (K3a): the newest entries and the check of the chain
  const log = await api.get<{ seq: number; at: string; event: string; key: string; actor: string }[]>('admin/keys/log?limit=50');
  const result = h('p', { role: 'status' });
  const logPart = h('section', { 'aria-labelledby': 'ew-keys-log-h' },
    h('h2', { id: 'ew-keys-log-h' }, t('keys.log')),
    h('p', { class: 'ew-help' }, t('keys.log_help')),
    h('div', { class: 'ew-actions' }, button(t('keys.log_verify'), async () => {
      try {
        const c = await api.get<{ ok: boolean; entries: number; checkpoints: number; problem?: string; at?: number; anchors: { checked: number; problem?: string; at?: number; unchecked?: number } }>('admin/keys/log/verify');
        result.textContent = (c.ok ? t('keys.log_ok', { entries: c.entries, checkpoints: c.checkpoints })
          : t('keys.log_broken', { at: c.at ?? 0, problem: c.problem ?? '' })) + ' ' + (c.anchors.problem
          ? t('keys.anchor.broken', { at: c.anchors.at ?? 0, problem: c.anchors.problem }) : t('keys.anchor.checked', { checked: c.anchors.checked }))
          + (c.anchors.unchecked ? ' ' + t('keys.ots.unchecked', { unchecked: c.anchors.unchecked }) : '');
      } catch (e) { toast(errorText(e), 'error'); }
    }, { variant: 'secondary' })), result,
    log.length ? h('div', { class: 'ew-table-wrap', role: 'region', 'aria-label': t('keys.log'), tabindex: '0' },
      h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('keys.log')),
        h('thead', null, h('tr', null, ...['seq', 'at', 'event', 'key', 'actor'].map((c) => h('th', { scope: 'col' }, t(`keys.log_col.${c}`))))),
        h('tbody', null, ...log.map((x) => h('tr', null, h('td', null, String(x.seq)), h('td', null, fmtDate(x.at, state.lang)),
          h('td', null, t(`keys.log_event.${x.event}`)), h('th', { scope: 'row' }, h('code', null, x.key)), h('td', null, x.actor)))))) : h('p', null, t('keys.log_empty')),
    await anchorSection(reload));
  mount(panel, pageHeader(t('admin.keys')),
    h('p', null, t('keys.intro')),
    h('p', { class: 'ew-help' }, t('keys.light_help')),
    h('p', { role: 'status' }, t('keys.summary', { red: res.lights.red, yellow: res.lights.yellow, green: res.lights.green })),
    table, cbomButton(), await approvalsSection(reload, { emergency: emergency.active ? (r) => useEmergencyDialog(r, reload) : undefined }),
    await emergencySection(reload), await backupSection(reload), await trustSection(reload), logPart);
}

/** Downloads the inventory as a CBOM (CycloneDX 1.7): for the tools of the
 * organisation, facts only. */
function cbomButton(): HTMLElement {
  return h('div', { class: 'ew-actions' }, h('p', { class: 'ew-help' }, t('keys.cbom_help')), button(t('keys.cbom'), async () => {
    try {
      const bom = await api.get<unknown>('admin/keys/cbom');
      const url = URL.createObjectURL(new Blob([JSON.stringify(bom, null, 2)], { type: 'application/vnd.cyclonedx+json' }));
      const a = h('a', { href: url, download: 'ewiki-cbom.cdx.json', hidden: true });
      document.body.append(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (e) { toast(errorText(e), 'error'); }
  }));
}
