// Content policies of extensions (plan-sdk-inhaltsrichtlinien-technik.md):
// the server checks a page or a comment before saving it. A refusal
// (422 "policy_refused") saves nothing and the text stays in the editor; a
// warning (409 "policy_warning") saves only when the person sends it again
// accepting it; an administrator may override a refusal with a reason.
// withPolicies shows the reasons in a dialog and sends again as chosen.
import { ApiError } from '../core/api';
import { h } from '../core/dom';
import { t, uiLang } from '../core/i18n';
import { isAdmin } from '../core/state';
import { button, field, openDialog, textArea } from './ui';

/** The answer to the policies sent with a save. */
export interface PolicyDecision { accept_warnings?: boolean; override_policy?: string }

interface Finding { plugin: string; policy: string; labels: Record<string, string>; refuse: boolean; failed?: boolean; messages: string[] }

/** The findings of a policy error (none: not a policy error). */
export function policyFindings(e: unknown): Finding[] {
  if (!(e instanceof ApiError) || (e.code !== 'policy_refused' && e.code !== 'policy_warning')) return [];
  try {
    const d = JSON.parse(e.detail) as { findings?: Finding[] };
    return Array.isArray(d.findings) ? d.findings : [];
  } catch {
    return [];
  }
}

const name = (f: Finding): string => f.labels[uiLang()] || f.labels.en || `${f.plugin}/${f.policy}`;

/** The findings as a list: each policy with its messages (plain text). */
function findingList(fs: Finding[]): HTMLElement {
  return h('ul', { class: 'ew-policy-findings' }, ...fs.map((f) => h('li', null,
    h('strong', null, name(f)), ': ',
    f.failed ? t('policy.failed') : (f.messages.length ? f.messages.join(' ') : t(f.refuse ? 'policy.refused_plain' : 'policy.warned_plain')))));
}

/** Asks the person what to do about the findings: send again accepting
 * the warnings, override a refusal (administrators, with a reason), or go
 * back to the text (null). */
function askDecision(fs: Finding[]): Promise<PolicyDecision | null> {
  const refused = fs.filter((f) => f.refuse);
  return new Promise((resolve) => {
    let result: PolicyDecision | null = null;
    const reason = textArea({ rows: 3 });
    const reasonField = field(t('policy.override_reason'), reason, { help: t('policy.override_help') });
    const problem = h('p', { class: 'ew-form-alert', role: 'alert' });
    const back = button(t('policy.back'), () => d.close(), { variant: refused.length ? 'primary' : 'secondary' });
    const actions = refused.length
      ? (isAdmin() ? [back, button(t('policy.override'), () => {
        const v = reason.value.trim();
        if (v.length < 10) { problem.textContent = t('policy.override_short'); reason.focus(); return; }
        result = { override_policy: v };
        d.close();
      }, { variant: 'danger' })] : [back])
      : [back, button(t('policy.save_anyway'), () => { result = { accept_warnings: true }; d.close(); }, { variant: 'primary' })];
    const d = openDialog(t(refused.length ? 'policy.refused_title' : 'policy.warning_title'),
      h('div', null,
        h('p', null, t(refused.length ? 'policy.refused_intro' : 'policy.warning_intro')),
        findingList(refused.length ? refused : fs),
        h('p', { class: 'ew-help' }, t('policy.text_kept')),
        refused.length && isAdmin() ? [problem, reasonField] : null),
      actions, { onClose: () => resolve(result) });
  });
}

/** A property a content policy set in a save (sets_properties). */
interface PropertyChange {
  key: string; label: string; old: unknown; new: unknown; plugin: string; plugin_names: Record<string, string>; policy: string; labels: Record<string, string>;
}

/** The value of a property as text ("–" for none). */
const valueText = (v: unknown): string => (v === null || v === undefined || v === '' ? '–' : typeof v === 'string' ? v : JSON.stringify(v));

/** The properties content policies set in a save, from its answer (an
 * element, or a publication with its element). */
function propertyChanges(res: unknown): PropertyChange[] {
  const r = res as { policy_properties?: { changed?: PropertyChange[] }; element?: { policy_properties?: { changed?: PropertyChange[] } } } | null;
  const changed = r?.policy_properties?.changed ?? r?.element?.policy_properties?.changed;
  return Array.isArray(changed) ? changed : [];
}

/** Tells the person which properties content policies set, over what they
 * entered: the property, before and after, the policy and its plugin. */
export function showPropertyChanges(res: unknown): void {
  const cs = propertyChanges(res);
  if (!cs.length) return;
  const lang = uiLang();
  const items = cs.map((c) => h('li', null, t('policy.property_changed', {
    property: c.label || c.key, old: valueText(c.old), new: valueText(c.new),
    policy: c.labels[lang] || c.labels.en || c.policy, plugin: c.plugin_names[lang] || c.plugin_names.en || c.plugin,
  })));
  // the editor goes to the saved page right after: the notice stays
  const d = openDialog(t('policy.properties_title'), h('div', null, h('p', null, t('policy.properties_intro')), h('ul', null, ...items)),
    [button(t('common.ok'), () => d.close(), { variant: 'primary' })], { keepOnLeave: true });
}

/** Runs send (a save) and, when a content policy stops it, asks the
 * person and sends again with the decision. Resolves with the result, or
 * null when the person went back to the text (nothing was saved). Other
 * errors are thrown as they are. Properties the policies set are shown to
 * the person after the save. */
export async function withPolicies<T>(send: (d: PolicyDecision) => Promise<T>): Promise<T | null> {
  let decision: PolicyDecision = {};
  for (;;) {
    try {
      const res = await send(decision);
      showPropertyChanges(res);
      return res;
    } catch (e) {
      const fs = policyFindings(e);
      if (!fs.length) throw e;
      const next = await askDecision(fs);
      if (!next) return null;
      decision = { ...decision, ...next };
    }
  }
}
