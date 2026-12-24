/**
 * The limits of sending in the administration of e-mail: at most N
 * recipients per period, for all e-mail, a sender address or a source (a
 * plugin or part of the wiki), with a warning threshold. Over a limit,
 * e-mail waits in the queue until the period allows it again. The limits
 * belong to the instance: shown and changed on the main site; changes need
 * a fresh sign-in (the server checks all of it).
 */
import { api } from '../core/api';
import { fmtDate, h } from '../core/dom';
import { t } from '../core/i18n';
import { state } from '../core/state';
import { toast } from '../core/announce';
import { button, checkbox, confirmDialog, errorText, field, formDialog, select, textInput } from '../components/ui';

/** A limit of sending as the server lists it. */
export interface MailLimit {
  id: number; scope: 'all' | 'sender' | 'source'; key: string; max: number; warn_at: number; period_seconds: number;
  enabled: boolean; note: string; usage: { key: string; window_end: string; count: number }[];
}

/** Periods offered in the form, in seconds. */
const PERIODS = [60, 3600, 86400, 604800, 2592000];

/** periodLabel names a period ("per hour"), or the seconds when it is none of the offered ones. */
function periodLabel(s: number): string {
  return PERIODS.includes(s) ? t(`mail.limits.period.${s}`) : t('mail.limits.period.seconds', { n: String(s) });
}

/** whom names what a limit counts. */
function whom(l: MailLimit): string {
  if (l.scope === 'all') return t('mail.limits.scope.all');
  return l.key ? t(`mail.limits.scope.${l.scope}_one`, { key: l.key }) : t(`mail.limits.scope.${l.scope}_each`);
}

/** limitDialog adds a limit or changes one. */
function limitDialog(l: MailLimit | null, reload: () => void): void {
  const scope = select(['all', 'sender', 'source'].map((x) => ({ value: x, label: t(`mail.limits.scope_choice.${x}`) })), l?.scope ?? 'all');
  const key = textInput({ value: l?.key ?? '', maxlength: 320 });
  const keyField = field(t('mail.limits.key'), key, { help: t('mail.limits.key_help') });
  const max = textInput({ value: l ? String(l.max) : '', type: 'number', required: true });
  const warn = textInput({ value: l?.warn_at ? String(l.warn_at) : '', type: 'number' });
  const period = select([...PERIODS, ...(l && !PERIODS.includes(l.period_seconds) ? [l.period_seconds] : [])]
    .map((s) => ({ value: String(s), label: periodLabel(s) })), String(l?.period_seconds ?? 3600));
  const enabled = checkbox(t('mail.limits.enabled'), l?.enabled ?? true);
  const note = textInput({ value: l?.note ?? '', maxlength: 500 });
  const showKey = () => { keyField.hidden = scope.value === 'all'; };
  scope.addEventListener('change', showKey);
  showKey();
  formDialog(l ? t('mail.limits.edit_title') : t('mail.limits.add_title'), [
    h('p', { class: 'ew-help' }, t('mail.limits.form_help')),
    field(t('mail.limits.scope'), scope), keyField,
    field(t('mail.limits.max'), max, { required: true, help: t('mail.limits.max_help') }),
    field(t('mail.limits.period'), period),
    field(t('mail.limits.warn_at'), warn, { help: t('mail.limits.warn_at_help') }),
    enabled.el, field(t('mail.limits.note'), note),
  ], t('common.save'), async () => {
    const body = { scope: scope.value, key: scope.value === 'all' ? '' : key.value.trim(), max: Number(max.value) || 0,
      warn_at: Number(warn.value) || 0, period_seconds: Number(period.value), enabled: enabled.input.checked, note: note.value.trim() };
    if (l) await api.put(`admin/mail/limits/${l.id}`, body);
    else await api.post('admin/mail/limits', body);
    toast(t('settings.saved'));
    reload();
  });
}

/** mailLimitsSection lists the limits with their current periods. */
export function mailLimitsSection(limits: MailLimit[], reload: () => void): HTMLElement {
  const rows = limits.map((l) => {
    const busiest = l.usage[0];
    return h('tr', null,
      h('th', { scope: 'row' }, whom(l), l.note ? h('div', { class: 'ew-help' }, l.note) : null),
      h('td', null, t('mail.limits.rule', { max: String(l.max), period: periodLabel(l.period_seconds) }),
        l.warn_at ? h('div', { class: 'ew-help' }, t('mail.limits.warn_rule', { n: String(l.warn_at) })) : null),
      h('td', null, !l.enabled ? t('mail.limits.off') : busiest
        ? h('span', null, t('mail.limits.now', { count: String(busiest.count), max: String(l.max), until: fmtDate(busiest.window_end, state.lang) }),
          busiest.key ? h('div', { class: 'ew-help' }, busiest.key) : null)
        : t('mail.limits.unused')),
      h('td', { class: 'ew-actions' },
        button(t('common.edit'), () => limitDialog(l, reload), { variant: 'link', ariaLabel: `${t('common.edit')}: ${whom(l)}` }),
        button(t('common.delete'), async () => {
          if (!(await confirmDialog(t('mail.limits.delete_confirm'), t('common.delete'), true))) return;
          try { await api.del(`admin/mail/limits/${l.id}`); toast(t('mail.limits.deleted')); reload(); } catch (e) { toast(errorText(e), 'error'); }
        }, { variant: 'link', ariaLabel: `${t('common.delete')}: ${whom(l)}` })));
  });
  return h('section', { class: 'ew-section', 'aria-labelledby': 'ew-mail-limits-h' },
    h('h2', { id: 'ew-mail-limits-h' }, t('mail.limits.title')), h('p', { class: 'ew-help' }, t('mail.limits.help')),
    h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('mail.limits.title')),
      h('thead', null, h('tr', null, ...[t('mail.limits.col.whom'), t('mail.limits.col.rule'), t('mail.limits.col.now'), t('common.actions')]
        .map((x) => h('th', { scope: 'col' }, x)))),
      h('tbody', null, ...(rows.length ? rows : [h('tr', null, h('td', { colspan: '4' }, t('mail.limits.empty')))]))),
    h('div', { class: 'ew-actions' }, button(t('mail.limits.add'), () => limitDialog(null, reload))));
}
