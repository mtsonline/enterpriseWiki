// Leaving list mail of a plugin: the page behind the address in each
// message. It asks first (mail scanners open links, so only the button
// changes something) and works for everybody, signed in or not.

import { api } from '../core/api';
import { h, mount } from '../core/dom';
import { t } from '../core/i18n';
import { type RouteCtx } from '../core/router';
import { state } from '../core/state';
import { announce } from '../core/announce';
import { button, errorText } from '../components/ui';
import { setContext } from '../components/widgets';

interface ListState { plugin: string; name: Record<string, string>; left: boolean }

export async function unsubscribeView({ params, main }: RouteCtx): Promise<void> {
  setContext(0, [], []);
  const path = `mail/unsubscribe/${encodeURIComponent(params.plugin)}/${encodeURIComponent(params.sub)}/${encodeURIComponent(params.mark)}`;
  const out = h('div', { role: 'status' }, t('unsubscribe.checking'));
  mount(main, h('div', { class: 'ew-narrow' }, h('h1', null, t('unsubscribe.title')), out));
  // the mark leaves the address bar (history, screenshots)
  history.replaceState(history.state, '', '/app/unsubscribe');
  const nameOf = (s: ListState) => s.name[state.lang] ?? s.name.en ?? s.plugin;
  const done = (s: ListState) => {
    out.replaceChildren(h('p', { class: 'ew-notice ew-notice--ok' }, t('unsubscribe.done', { name: nameOf(s) })));
    announce(t('unsubscribe.done', { name: nameOf(s) }));
  };
  let cur: ListState;
  try {
    cur = await api.get<ListState>(path);
  } catch (e) {
    out.replaceChildren(h('p', { class: 'ew-notice ew-notice--error' }, errorText(e)));
    return;
  }
  if (cur.left) {
    done(cur);
    return;
  }
  const leave = button(t('unsubscribe.button'), async () => {
    leave.disabled = true;
    try {
      done(await api.post<ListState>(path, {}));
    } catch (e) {
      leave.disabled = false;
      out.append(h('p', { class: 'ew-notice ew-notice--error', role: 'alert' }, errorText(e)));
    }
  }, { variant: 'primary' });
  out.replaceChildren(h('p', null, t('unsubscribe.ask', { name: nameOf(cur) })), leave);
}
