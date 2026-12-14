// Personal properties in the profile (plan "Umschaltbarer Status", part 1):
// one's own statuses with choices and colours. Only their owner places
// them on a page; everyone who reads the page sees the value with name and
// colour. The server checks all of it; this is the list and the dialog.
import { api, button, confirmDialog, errorText, field, formDialog, h, langFields, state, t, textInput, toast } from '@ewiki/coreplugin';
import { BASE, choiceLabel, type Def } from './model';
import { choicesEditor } from './defs';

interface PersonalResponse { defs: Def[]; palette: string[]; prefix: string; max: number }

const name = (d: Def): string => d.labels[state.lang] || d.labels.en || Object.values(d.labels)[0] || d.key;

/** The dialog to define (or change) a personal status. */
function personalDialog(r: PersonalResponse, existing: Def | null, done: () => void): void {
  const key = textInput({ value: existing ? existing.key.slice(r.prefix.length) : '', maxlength: 63 - r.prefix.length, required: true });
  if (existing) key.disabled = true;
  const labels = langFields(t('props.personal_name'), existing?.labels ?? {}, { required: true });
  const choices = choicesEditor(existing?.options.choices ?? [{ value: 'open', labels: {}, color: 'grey' }], r.palette, true);
  formDialog(existing ? t('props.personal_edit', { name: name(existing) }) : t('props.personal_new'), [
    field(t('props.key'), key, { required: true, help: t('props.key_help') }), labels.el, choices.el,
  ], existing ? t('common.save') : t('props.define'), async () => {
    const body = { key: key.value.trim(), labels: labels.get(), type: 'status', options: { choices: choices.value() } };
    if (existing) await api.put(`${BASE}/me/defs/${existing.id}`, body);
    else await api.post(`${BASE}/me/defs`, body);
    toast(t('common.saved'));
    done();
  });
}

/** Profile: my personal statuses. */
export async function personalSection(): Promise<HTMLElement> {
  const sec = h('section', { class: 'ew-section', 'aria-labelledby': 'ewprop-personal-h' }, h('h2', { id: 'ewprop-personal-h' }, t('props.personal_title')));
  const list = h('ul', { class: 'ewprop-personal' });
  const actions = h('p');
  const load = async (): Promise<void> => {
    let r: PersonalResponse;
    try {
      r = await api.get<PersonalResponse>(`${BASE}/me/defs`);
    } catch (e) {
      list.replaceChildren(h('li', { role: 'alert' }, errorText(e)));
      return;
    }
    list.replaceChildren(...(r.defs.length ? r.defs.map((d) => h('li', null,
      h('strong', null, name(d)), ' ',
      ...(d.options.choices ?? []).map((c) => h('span', { class: `ew-status ew-status--${c.color || 'grey'}` }, choiceLabel(c, c.value))),
      ' ', button(t('props.personal_change', { name: name(d) }), () => personalDialog(r, d, () => void load()), { variant: 'subtle' }),
      button(t('props.personal_delete', { name: name(d) }), async () => {
        if (!(await confirmDialog(t('props.personal_delete_confirm', { name: name(d) })))) return;
        try { await api.del(`${BASE}/me/defs/${d.id}`); await load(); } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'subtle' }))) : [h('li', null, t('props.personal_none'))]));
    actions.replaceChildren(r.defs.length < r.max ? button(t('props.personal_new'), () => personalDialog(r, null, () => void load()), { variant: 'secondary' }) : '');
  };
  sec.append(h('p', { class: 'ew-help' }, t('props.personal_help')), list, actions);
  await load();
  return sec;
}
