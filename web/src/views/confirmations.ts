// Changes asked for in chat through a plugin (internal/app/chatconfirm.go):
// the page /app/chat-confirm/<code> where the person confirms or refuses one,
// signed in as always, and the list of open ones in the profile. Nothing
// happens before the person confirms here.
import { api } from '../core/api';
import { fmtDate, h, mount } from '../core/dom';
import { t } from '../core/i18n';
import type { RouteCtx } from '../core/router';
import { state } from '../core/state';
import { setContext } from '../components/widgets';
import { announce } from '../core/announce';
import { button, errorText } from '../components/ui';

/** A change asked for in chat, as the wiki shows it. */
interface ChatConfirmation {
  id: number; plugin: string; action: string; method: string; path: string; body?: unknown; summary: string; status: string;
  action_summary: Record<string, string>; created_at: string; expires_at: string;
}

const inLang = (m: Record<string, string>) => m[state.lang] || m.en || '';

/** confirmView is the page /app/chat-confirm/:code. */
export async function confirmView({ params, main }: RouteCtx): Promise<void> {
  setContext(0, [], []);
  const out = h('div', { role: 'status', 'aria-live': 'polite' });
  mount(main, h('div', { class: 'ew-narrow' }, h('h1', null, t('confirm.title')), out));
  const code = encodeURIComponent(params.code);
  let c: ChatConfirmation;
  try {
    c = await api.get<ChatConfirmation>(`me/confirmations/${code}`);
  } catch (e) {
    out.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
    return;
  }
  const done = (text: string) => { mount(out, h('p', null, text)); announce(text); };
  const fail = (e: unknown) => out.append(h('p', { class: 'ew-form-alert', role: 'alert' }, errorText(e)));
  const confirm = button(t('confirm.confirm'), async () => {
    confirm.disabled = true;
    try {
      const r = await api.post<{ ok: boolean; status: number }>(`me/confirmations/${code}/confirm`, {});
      done(r.ok ? t('confirm.done') : t('confirm.failed', { status: String(r.status) }));
    } catch (e) { confirm.disabled = false; fail(e); }
  }, { variant: 'primary' });
  const refuse = button(t('confirm.refuse'), async () => {
    try {
      await api.post(`me/confirmations/${code}/refuse`, {});
      done(t('confirm.refused'));
    } catch (e) { fail(e); }
  });
  mount(out,
    h('p', null, t('confirm.intro', { plugin: c.plugin })),
    h('dl', { class: 'ew-dl' },
      h('dt', null, t('confirm.plugin_says')), h('dd', { lang: '' }, c.summary),
      h('dt', null, t('confirm.wiki_says')), h('dd', null, inLang(c.action_summary) || c.action),
      h('dt', null, t('confirm.request')), h('dd', null, h('code', { class: 'ew-break' }, `${c.method} ${c.path}`)),
      c.body !== undefined && c.body !== null ? [h('dt', null, t('confirm.input')), h('dd', null, h('pre', { class: 'ew-code', tabindex: '0' }, JSON.stringify(c.body, null, 2)))] : null,
      h('dt', null, t('confirm.until')), h('dd', null, fmtDate(c.expires_at, state.lang))),
    h('p', { class: 'ew-help' }, t('confirm.rights')),
    h('p', { class: 'ew-actions' }, confirm, ' ', refuse));
}

/** confirmationsSection lists the open changes asked for in chat (null: none). */
export async function confirmationsSection(): Promise<HTMLElement | null> {
  const list = (await api.get<{ confirmations: ChatConfirmation[] }>('me/confirmations').catch(() => ({ confirmations: [] }))).confirmations;
  if (!list.length) return null;
  return h('section', { class: 'ew-section', 'aria-labelledby': 'ew-confirmations-h' },
    h('h2', { id: 'ew-confirmations-h' }, t('confirm.open_title')),
    h('p', { class: 'ew-help' }, t('confirm.open_help')),
    h('ul', null, ...list.map((c) => h('li', null, `${c.summary} (${c.plugin}, ${t('confirm.until_short', { date: fmtDate(c.expires_at, state.lang) })})`))));
}
