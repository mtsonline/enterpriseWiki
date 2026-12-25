// The check of an SDK plugin (plan P5e): its examples run on the API and
// the command line against a wiki of their own; the server reports each
// example per way. This shows that report and starts a check. The server
// decides everything; this only displays its answer.
import { h } from '../core/dom';
import { t } from '../core/i18n';
import { button, errorText } from './ui';

export interface VerifyCheck { action: string; example?: string; way?: string; state: 'passed' | 'failed' | 'not_checked'; code?: string; detail?: string }
export interface VerifyResult { passed: boolean; checks: VerifyCheck[] | null }

const BADGE: Record<string, string> = { passed: 'ok', failed: 'danger', not_checked: 'warn' };

/** verifyReport is the table of a finished check. */
export function verifyReport(res: VerifyResult, name: string): HTMLElement {
  const checks = res.checks ?? [];
  return h('div', { class: 'ew-sdk-verify' },
    h('p', { class: res.passed ? 'ew-notice ew-notice--info' : 'ew-notice ew-notice--warning' },
      t(res.passed ? 'sdkverify.passed' : 'sdkverify.failed', { name })),
    checks.length ? h('table', { class: 'ew-table' }, h('caption', null, t('sdkverify.caption', { name })),
      h('thead', null, h('tr', null, ...['action', 'example', 'way', 'state', 'detail'].map((c) => h('th', { scope: 'col' }, t(`sdkverify.col.${c}`))))),
      h('tbody', null, ...checks.map((c) => h('tr', null,
        h('td', null, h('code', null, c.action)),
        h('td', null, c.example ?? '–'),
        h('td', null, c.way ? t(`sdkverify.way.${c.way}`) : '–'),
        h('td', null, h('span', { class: `ew-badge ew-badge--${BADGE[c.state] ?? 'info'}` }, t(`sdkverify.state.${c.state}`))),
        h('td', null, c.code ? t(`sdkverify.code.${c.code}`, { detail: c.detail ?? '' }) : c.detail ?? ''))))) : null);
}

/**
 * verifyControl is a button that starts a check (run) and shows its
 * report below it, announced to screen readers when it is there. A check
 * takes a while: the button is busy until the answer comes.
 */
export function verifyControl(name: string, run: () => Promise<VerifyResult>): HTMLElement {
  const out = h('div', { role: 'status', 'aria-live': 'polite' });
  const btn = button(t('sdkverify.start'), async () => {
    btn.disabled = true;
    btn.setAttribute('aria-busy', 'true');
    out.replaceChildren(h('p', null, t('sdkverify.running', { name })));
    try {
      out.replaceChildren(verifyReport(await run(), name));
    } catch (e) {
      out.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
    } finally {
      btn.disabled = false;
      btn.removeAttribute('aria-busy');
    }
  }, { variant: 'secondary', ariaLabel: t('sdkverify.start_label', { name }) });
  return h('div', null, btn, out);
}
