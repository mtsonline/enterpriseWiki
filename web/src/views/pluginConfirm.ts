// A confirmation page of an SDK plugin: the page behind a link the plugin
// sends by e-mail (for example to confirm a newsletter sign-up). It asks
// first (mail scanners open links, so only the button changes something)
// and works for everybody, signed in or not. The texts come from the
// plugin's manifest through the wiki; the plugin's answer itself is never
// shown.

import { api } from '../core/api';
import { h, mount } from '../core/dom';
import { t } from '../core/i18n';
import { type RouteCtx } from '../core/router';
import { announce } from '../core/announce';
import { button, errorText } from '../components/ui';
import { setContext } from '../components/widgets';

interface PageTexts { title: string; text: string; button: string }
interface Result { confirmed: boolean; message: string }

export async function pluginConfirmView({ params, main }: RouteCtx): Promise<void> {
  setContext(0, [], []);
  const path = `plugins/confirm/${encodeURIComponent(params.plugin)}/${encodeURIComponent(params.name)}`;
  const token = new URLSearchParams(location.search).get('token') ?? '';
  // the token leaves the address bar (history, screenshots)
  history.replaceState(history.state, '', `/app/confirm/${encodeURIComponent(params.plugin)}/${encodeURIComponent(params.name)}`);
  const title = h('h1', null, t('pluginConfirm.title'));
  const out = h('div', { role: 'status' }, t('pluginConfirm.loading'));
  mount(main, h('div', { class: 'ew-narrow' }, title, out));
  let page: PageTexts;
  try {
    page = await api.get<PageTexts>(path);
  } catch (e) {
    out.replaceChildren(h('p', { class: 'ew-notice ew-notice--error' }, errorText(e)));
    return;
  }
  title.textContent = page.title;
  document.title = page.title;
  if (!token) {
    out.replaceChildren(h('p', { class: 'ew-notice ew-notice--error' }, t('pluginConfirm.noToken')));
    return;
  }
  const confirm = button(page.button, async () => {
    confirm.disabled = true;
    try {
      const res = await api.post<Result>(path, { token });
      const note = h('p', { class: `ew-notice ${res.confirmed ? 'ew-notice--ok' : 'ew-notice--error'}` }, res.message);
      out.replaceChildren(note);
      announce(res.message);
    } catch (e) {
      confirm.disabled = false;
      out.append(h('p', { class: 'ew-notice ew-notice--error', role: 'alert' }, errorText(e)));
    }
  }, { variant: 'primary' });
  out.replaceChildren(h('p', null, page.text), confirm);
}
