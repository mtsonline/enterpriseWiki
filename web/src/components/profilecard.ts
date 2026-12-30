// Business card: the user fields the administration defines (with the
// profile photo), as a form used in the profile and by administrators.
import { api, uploadFile } from '../core/api';
import { h, uid } from '../core/dom';
import { t } from '../core/i18n';
import { toast } from '../core/announce';
import { state } from '../core/state';
import { button, checkbox, errorText, field, select, textArea, textInput } from './ui';

/** A field of every user account (GET /api/v1/user-fields). */
export interface UserField {
  key: string;
  labels: Record<string, string>;
  help: Record<string, string>;
  type: 'text' | 'textarea' | 'email' | 'url' | 'phone' | 'date' | 'select';
  options: { value: string; labels: Record<string, string> }[];
  max_length: number;
  required: boolean;
  visibility: 'nobody' | 'users' | 'public';
  editable_by: 'self' | 'admins';
  sort: number;
  builtin: boolean;
  archived_at?: string;
}

/** The label of a field in the language of the interface: its own, the
 * translation of a builtin field, or its English label. */
export function fieldLabel(f: Pick<UserField, 'key' | 'labels' | 'builtin'>): string {
  return f.labels[state.lang] || (f.builtin ? t(`profile.card_${f.key}`) : '') || f.labels.en || f.key;
}

const autocomplete: Record<string, string> = { job_title: 'organization-title', first_name: 'given-name', last_name: 'family-name',
  title_before: 'honorific-prefix', title_after: 'honorific-suffix', phone: 'tel', mobile: 'tel' };

/** The input of one field; locked when a sign-in provider sets it or only
 * administrators may change it. */
function fieldInput(f: UserField, value: string, locked: boolean): HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement {
  let el: HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement;
  if (f.type === 'textarea') el = textArea({ value, rows: 4 });
  else if (f.type === 'select') el = select([{ value: '', label: t('profile.field_none') }, ...f.options.map((o) => ({ value: o.value, label: o.labels[state.lang] || o.labels.en || o.value }))], value);
  else el = textInput({ value, maxlength: f.max_length, required: f.required, autocomplete: autocomplete[f.key],
    type: f.type === 'phone' ? 'tel' : f.type === 'text' ? 'text' : f.type });
  if (f.type === 'textarea') (el as HTMLTextAreaElement).maxLength = f.max_length;
  el.disabled = locked;
  return el;
}

/** Builds the form; path is "me/profile" or "admin/users/ID/profile". */
export async function profileCardForm(path: string, name: string): Promise<HTMLElement> {
  const data = await api.get<{ profile: Record<string, string>; fields: UserField[]; sources?: Record<string, string>; photo_policy?: { default: string; max: string; fixed: boolean }; email_policy?: { visibility: string; hide_allowed: boolean } }>(path);
  const admin = path.startsWith('admin/');
  const pol = data.photo_policy ?? { default: 'users', max: 'public', fixed: false };
  const order = ['nobody', 'users', 'public'];
  const vis = select([{ value: '', label: t('photo.vis.default', { level: t(`photo.vis.${pol.default}`) }) },
    ...order.filter((v) => order.indexOf(v) <= order.indexOf(pol.max)).map((v) => ({ value: v, label: t(`photo.vis.${v}`) }))], data.profile.photo_visibility ?? '');
  vis.disabled = pol.fixed;
  const p = { ...data.profile };
  const inputs = data.fields.map((f) => {
    const source = data.sources?.[f.key];
    const locked = Boolean(source) || (f.editable_by === 'admins' && !admin);
    const help = source ? t('profile.field_from', { provider: source }) : f.editable_by === 'admins' && !admin ? t('profile.field_admins') : (f.help[state.lang] || f.help.en || (f.builtin && f.key === 'about' ? t('profile.card_about_help') : ''));
    return { f, locked, help, input: fieldInput(f, p[f.key] ?? '', locked) };
  });
  // the own e-mail address hidden from other people (if the administration allows it)
  const hideMail = data.email_policy?.hide_allowed ? checkbox(t('profile.email_hidden'), p.email_hidden === 'true', { help: t('profile.email_hidden_help') }) : null;
  const preview = h('div', { class: 'ew-card-photo' });
  const drawPhoto = () => preview.replaceChildren(p.photo
    ? h('img', { src: `/api/v1/files/${p.photo}`, alt: t('profile.photo_of', { name }) })
    : h('span', { class: 'ew-avatar ew-avatar--large', 'aria-hidden': 'true' }, (name || '?').slice(0, 1).toUpperCase()));
  drawPhoto();
  const fileId = uid('photo');
  const file = h('input', { type: 'file', id: fileId, accept: 'image/png,image/jpeg,image/gif,image/webp', class: 'sr-only' }) as HTMLInputElement;
  file.addEventListener('change', async () => {
    const f = file.files?.[0];
    if (!f) return;
    try {
      const up = await uploadFile(f);
      p.photo = up.hash;
      drawPhoto();
      toast(t('profile.photo_uploaded'));
    } catch (e) { toast(errorText(e), 'error'); }
  });
  const alert = h('div', { class: 'ew-form-alert', role: 'alert' });
  const form = h('form', { class: 'ew-form ew-card-form', novalidate: true }, alert,
    h('div', { class: 'ew-card-photo-row' }, preview,
      h('div', null, h('label', { for: fileId, class: 'ew-btn ew-btn--secondary' }, t('profile.photo_choose')), file,
        button(t('profile.photo_remove'), () => { p.photo = ''; drawPhoto(); }, { variant: 'link' }),
        h('p', { class: 'ew-help' }, t('profile.photo_help')),
        field(t('photo.vis.label'), vis, { help: pol.fixed ? t('photo.vis.fixed', { level: t(`photo.vis.${pol.default}`) }) : t('photo.vis.help') }))),
    h('div', { class: 'ew-card-grid' }, ...inputs.filter((x) => x.f.type !== 'textarea').map((x) => field(fieldLabel(x.f), x.input, { help: x.help || undefined, required: x.f.required }))),
    ...inputs.filter((x) => x.f.type === 'textarea').map((x) => field(fieldLabel(x.f), x.input, { help: x.help || undefined, required: x.f.required })),
    hideMail?.el ?? null,
    h('div', { class: 'ew-form-actions' }, button(t('common.save'), () => undefined, { type: 'submit', variant: 'primary' })));
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    alert.textContent = '';
    try {
      await api.put(path, { ...Object.fromEntries(inputs.filter((x) => !x.locked).map((x) => [x.f.key, x.input.value])), photo: p.photo ?? '', ...(hideMail ? { email_hidden: hideMail.input.checked ? 'true' : '' } : {}), ...(pol.fixed ? {} : { photo_visibility: vis.value }) });
      toast(t('common.saved'));
    } catch (e) { alert.textContent = errorText(e); }
  });
  return form;
}
