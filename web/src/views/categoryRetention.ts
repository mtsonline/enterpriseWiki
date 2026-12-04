// The tab "Retention" of the category settings: how long versions are kept
// here and below (only ever longer than the site says) and the legal hold.
// Part of the unit of the settings (saved with Save below the tabs). Only
// for who may manage the settings (core.settings.manage); the server checks.
import { api } from '../core/api';
import { h, uid } from '../core/dom';
import { t } from '../core/i18n';
import { checkbox, field, textArea, textInput } from '../components/ui';
import type { Category } from '../core/types';
import type { SettingsSection } from './categoryRules';

interface RetentionValues { all_days: number; daily_days: number; weekly_days: number; keep_days: number; keep_min: number }
type Own = Partial<Pick<RetentionValues, 'all_days' | 'daily_days' | 'weekly_days' | 'keep_days'>>;
interface RetentionView {
  category_id: number;
  own: Own | null;
  rule_from: number;
  site: RetentionValues;
  effective: RetentionValues;
  legal_hold: boolean;
  legal_hold_note: string;
  held_by: number;
}

const KEYS = ['all_days', 'daily_days', 'weekly_days', 'keep_days'] as const;

export async function retentionSection(panel: HTMLElement, c: Category): Promise<SettingsSection> {
  const v = await api.get<RetentionView>(`categories/${c.id}/retention`);
  const inputs = new Map<string, HTMLInputElement>();
  const initial = (k: (typeof KEYS)[number]) => (v.own?.[k] ?? '') === '' ? '' : String(v.own?.[k]);
  const fields = KEYS.map((k) => {
    const input = textInput({ type: 'number', value: initial(k) });
    input.min = '0';
    input.max = '36500';
    input.inputMode = 'numeric';
    inputs.set(k, input);
    // what applies now when empty: the value from above or of the site
    const now = k === 'keep_days' && v.effective.keep_days === 0 ? t('retention.never') : t('retention.days', { n: v.effective[k] });
    return field(t(`retention.cat_${k}`), input, { help: t('retention.cat_now', { value: now }) });
  });
  const thinningOff = v.site.all_days === 0;
  const from = v.rule_from && v.rule_from !== c.id
    ? h('p', { class: 'ew-help' }, t('retention.cat_inherited'), ' ', h('a', { href: `/c/${v.rule_from}/settings?tab=retention` }, t('retention.cat_inherited_link')))
    : null;
  const hold = checkbox(t('retention.hold'), v.legal_hold, { help: t('retention.hold_help') });
  const note = textArea({ value: v.legal_hold_note, rows: 3 });
  note.maxLength = 2000;
  const noteField = field(t('retention.hold_note'), note, { help: t('retention.hold_note_help') });
  // setting or lifting the hold needs its own reason: the note starts empty
  hold.input.addEventListener('change', () => {
    note.value = hold.input.checked === v.legal_hold ? v.legal_hold_note : '';
  });
  const heldAbove = v.held_by && v.held_by !== c.id
    ? h('p', { class: 'ew-notice ew-notice--warning', role: 'note' }, t('retention.held_above'), ' ',
      h('a', { href: `/c/${v.held_by}/settings?tab=retention` }, t('retention.held_above_link')))
    : null;
  const hid = uid('ret');
  const lid = uid('hold');
  panel.append(
    h('section', { class: 'ew-section', 'aria-labelledby': hid },
      h('h2', { id: hid }, t('retention.cat_title')),
      h('p', { class: 'ew-help' }, t('retention.cat_help')),
      thinningOff ? h('p', { class: 'ew-notice ew-notice--info', role: 'note' }, t('retention.cat_thinning_off')) : null,
      from, ...fields),
    h('section', { class: 'ew-section', 'aria-labelledby': lid },
      h('h2', { id: lid }, t('retention.hold_title')), heldAbove, hold.el, noteField));
  const own = (): Own | null => {
    const out: Own = {};
    for (const k of KEYS) {
      const x = inputs.get(k)!.value.trim();
      if (x !== '') out[k] = Number(x);
    }
    return Object.keys(out).length ? out : null;
  };
  const ownChanged = () => JSON.stringify(own()) !== JSON.stringify(v.own && Object.keys(v.own).length ? Object.fromEntries(KEYS.filter((k) => v.own?.[k] !== undefined).map((k) => [k, v.own![k]])) : null);
  const holdChanged = () => hold.input.checked !== v.legal_hold || (v.legal_hold && note.value.trim() !== v.legal_hold_note);
  return {
    dirty: () => ownChanged() || holdChanged(),
    save: async () => {
      const body: Record<string, unknown> = {};
      if (ownChanged()) {
        const o = own();
        if (o) body.retention = o;
        else body.inherit = true;
      }
      if (holdChanged()) {
        // the reason is required (the server checks it too)
        if (!note.value.trim()) {
          note.setAttribute('aria-invalid', 'true');
          throw new Error(t('retention.hold_note_needed'));
        }
        note.removeAttribute('aria-invalid');
        body.legal_hold = hold.input.checked;
        body.legal_hold_note = note.value;
      }
      if (!Object.keys(body).length) return;
      await api.put(`categories/${c.id}/retention`, body);
    },
  };
}
