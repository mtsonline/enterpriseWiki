// Public forms of SDK plugins in pages (internal/app/sdkpublicforms.go):
// the server draws the form from the manifest with its button disabled;
// here the application takes it over, enables the button and sends the
// fields as JSON (with the header against cross-site requests, like every
// call). The browser names only the page and the number of the block; the
// wiki reads the block's settings from the page. Works for guests too.
import { api } from './api';
import { announce } from './announce';
import { t } from './i18n';
import { state } from './state';
import { errorText } from '../components/ui';

/** Takes over the public forms below root (each only once). */
export function hydratePublicForms(root: ParentNode): void {
  root.querySelectorAll<HTMLFormElement>('form[data-public-form]').forEach((form) => {
    const [plugin, name] = (form.dataset.publicForm ?? '').split('/');
    form.removeAttribute('data-public-form');
    const element = Number(form.dataset.element) || 0;
    const index = Number(form.dataset.index) || 0;
    const submit = form.querySelector<HTMLButtonElement>('button[type="submit"]');
    const status = form.querySelector<HTMLElement>('.ew-public-form-status');
    if (!plugin || !name || element < 1 || index < 1 || !submit || !status) return;
    const lang = form.closest<HTMLElement>('[lang]')?.getAttribute('lang') || state.lang;
    // the application checks the fields itself and says what is missing in
    // the status line (the browser's own bubbles stay without JavaScript)
    form.noValidate = true;
    status.textContent = '';
    submit.disabled = false;
    form.addEventListener('submit', (ev) => {
      ev.preventDefault();
      void send(form, submit, status, { plugin, name, element, index, lang });
    });
  });
}

interface Target { plugin: string; name: string; element: number; index: number; lang: string }

async function send(form: HTMLFormElement, submit: HTMLButtonElement, status: HTMLElement, to: Target): Promise<void> {
  const inputs = [...form.querySelectorAll<HTMLInputElement>('input[name]')];
  inputs.forEach((i) => i.removeAttribute('aria-invalid'));
  const wrong = inputs.filter((i) => !i.checkValidity());
  if (wrong.length > 0) {
    wrong.forEach((i) => i.setAttribute('aria-invalid', 'true'));
    status.textContent = t('publicForm.invalid');
    wrong[0].focus();
    return;
  }
  const fields: Record<string, string | boolean> = {};
  for (const i of inputs) {
    if (i.type === 'checkbox') fields[i.name] = i.checked;
    else if (i.value !== '' || i.required) fields[i.name] = i.value.trim();
  }
  submit.disabled = true;
  status.textContent = t('publicForm.sending');
  try {
    const res = await api.post<{ message: string }>(
      `plugins/forms/${encodeURIComponent(to.plugin)}/${encodeURIComponent(to.name)}`,
      { element: to.element, index: to.index, lang: to.lang, fields },
    );
    // the form is done: its fields go, the text of the plugin's manifest stays
    const done = document.createElement('p');
    done.className = 'ew-notice ew-notice--ok';
    done.textContent = res.message;
    form.replaceChildren(done);
    announce(res.message);
  } catch (e) {
    submit.disabled = false;
    status.textContent = errorText(e);
  }
}
