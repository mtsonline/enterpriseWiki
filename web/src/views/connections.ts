// Connections of plugins to other services (plan-sdk-verbindungen-technik.md):
// the page where a person agrees to a sign-in at a service, the profile
// section "Connected services", and the section of an SDK plugin in the
// administration (the OAuth 2.0 client, the instance's connection). The
// wiki keeps every credential; no answer ever holds one, so nothing here
// shows one either.

import { api } from '../core/api';
import { h, mount } from '../core/dom';
import { t } from '../core/i18n';
import { type RouteCtx } from '../core/router';
import { state } from '../core/state';
import { announce, toast } from '../core/announce';
import { button, checkbox, confirmDialog, errorText, formDialog, textInput } from '../components/ui';
import { setContext } from '../components/widgets';

interface ConnectInfo { plugin: string; name: string; label: string; scopes: string[]; hosts: string[]; instance: boolean }

export interface Connection {
  plugin: string; name: string; label: string; kind: 'oauth2' | 'key'; hosts: string[];
  status: 'connected' | 'expired' | 'not_connected'; account?: string; scopes?: string[]; connected_at?: string; ready: boolean;
}

interface AdminConnection extends Connection { per_person: boolean; client_id?: string; client_secret_saved: boolean; revoke_url?: string }

/** The page of a sign-in at a service: what is asked, then agree (or not). */
export async function connectView({ params, main }: RouteCtx): Promise<void> {
  setContext(0, [], []);
  const out = h('div', { role: 'status' });
  mount(main, h('div', { class: 'ew-narrow' }, h('h1', null, t('connections.connect_title')), out));
  // the state is used once and ends within minutes
  const st = encodeURIComponent(params.state);
  let info: ConnectInfo;
  try {
    info = await api.get<ConnectInfo>(`plugins/connections/consent/${st}`);
  } catch (e) {
    out.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
    return;
  }
  const agree = button(t('connections.agree', { name: info.label }), async () => {
    try {
      const r = await api.post<{ url: string }>(`plugins/connections/consent/${st}`, {});
      announce(t('connections.leaving'));
      location.assign(r.url);
    } catch (e) { out.append(h('p', { class: 'ew-form-alert' }, errorText(e))); }
  });
  mount(out,
    h('p', null, t(info.instance ? 'connections.ask_instance' : 'connections.ask_person', { plugin: info.plugin, name: info.label })),
    h('dl', null,
      h('dt', null, t('connections.hosts')), h('dd', null, info.hosts.join(', ')),
      h('dt', null, t('connections.scopes')), h('dd', null, info.scopes.length ? info.scopes.join(', ') : t('connections.no_scopes'))),
    h('p', { class: 'ew-help' }, t('connections.kept_by_wiki')),
    h('p', null, agree, ' ', h('a', { href: info.instance ? '/app/admin/plugins' : '/app/profile' }, t('common.cancel'))));
}

/** One connection: its state and what can be done with it. */
function connectionRow(c: Connection, act: {
  start: () => Promise<void>; key: () => void; remove: () => Promise<void>;
}): HTMLElement {
  const stateText = c.status === 'connected'
    ? t('connections.connected', { date: c.connected_at ? new Date(c.connected_at).toLocaleDateString(state.lang) : '' })
    : c.status === 'expired' ? t('connections.expired') : t('connections.not_connected');
  const actions: (HTMLElement | string)[] = [];
  if (c.kind === 'oauth2' && c.status !== 'connected') {
    actions.push(c.ready ? button(t('connections.connect', { name: c.label }), () => void act.start())
      : h('span', { class: 'ew-help' }, t('connections.not_ready')));
  }
  if (c.kind === 'key') actions.push(button(t(c.status === 'connected' ? 'connections.change_key' : 'connections.enter_key', { name: c.label }), act.key));
  if (c.status !== 'not_connected') {
    actions.push(' ', button(t('connections.disconnect', { name: c.label }), () => void act.remove(), { variant: 'secondary' }));
  }
  return h('li', null,
    h('strong', null, c.label), ' ', h('span', { class: 'ew-muted' }, `(${c.plugin})`), h('br'),
    h('span', null, stateText), c.account ? h('span', null, ` · ${c.account}`) : null,
    c.scopes?.length ? h('span', { class: 'ew-help' }, ` · ${t('connections.scopes')}: ${c.scopes.join(', ')}`) : null,
    h('br'), ...actions);
}

/** Asks for the key of a service (never shown again). */
function keyDialog(c: Connection, save: (key: string) => Promise<void>): void {
  const id = `ew-conn-key-${c.plugin}-${c.name}`.replace(/[^a-z0-9-]/gi, '-');
  const key = textInput({ id, type: 'password', autocomplete: 'off', required: true, maxlength: 4096 });
  formDialog(t('connections.key_title', { name: c.label }),
    h('div', null, h('label', { for: id }, t('connections.key')), key, h('p', { class: 'ew-help' }, t('connections.key_help'))),
    t('common.save'), async () => { await save(key.value); });
}

interface CalendarChoice { plugin: string; provider: string; labels: Record<string, string>; connected: boolean; chosen: boolean }

/** Profile: the services one connected plugins to, with connect, key and disconnect. */
export async function connectionsSection(): Promise<HTMLElement | null> {
  if (!state.user) return null;
  const sec = h('section', { class: 'ew-section', 'aria-labelledby': 'ew-conn-h' });
  const render = async () => {
    let list: Connection[];
    try { list = (await api.get<{ connections: Connection[] }>('me/connections')).connections; } catch (e) {
      mount(sec, h('h2', { id: 'ew-conn-h' }, t('connections.title')), h('p', { class: 'ew-form-alert' }, errorText(e)));
      return;
    }
    if (!list.length) { sec.replaceChildren(); sec.hidden = true; return; }
    // calendars of the connected services: the events one is registered for
    // are written into the one chosen (at most one)
    let calendars: CalendarChoice[] = [];
    let shareBusy = false;
    try {
      const mine = await api.get<{ calendars: CalendarChoice[]; share_busy: boolean }>('me/calendar');
      calendars = mine.calendars.filter((x) => x.connected);
      shareBusy = mine.share_busy;
    } catch { /* shown without */ }
    const lang = document.documentElement.lang || 'en';
    const calBoxes = calendars.map((x) => {
      const box = checkbox(t('connections.calendar', { name: x.labels[lang] || x.labels.en || x.provider }), x.chosen, { help: t('connections.calendar_help') });
      box.input.addEventListener('change', async () => {
        try {
          if (box.input.checked) await api.put('me/calendar', { plugin: x.plugin, provider: x.provider });
          else await api.del('me/calendar');
          toast(t('common.saved'));
          await render();
        } catch (e) {
          box.input.checked = !box.input.checked;
          toast(errorText(e), 'error');
        }
      });
      return box.el;
    });
    // with a calendar chosen: others may see when one is busy (never what), off by default
    let busyBox: HTMLElement | null = null;
    if (calendars.some((x) => x.chosen)) {
      const box = checkbox(t('connections.share_busy'), shareBusy, { help: t('connections.share_busy_help') });
      box.input.addEventListener('change', async () => {
        try {
          await api.put('me/calendar/busy', { share: box.input.checked });
          toast(t('common.saved'));
        } catch (e) {
          box.input.checked = !box.input.checked;
          toast(errorText(e), 'error');
        }
      });
      busyBox = box.el;
    }
    sec.hidden = false;
    // the routes written out (each route of the server is bound in the interface)
    const pl = (c: Connection) => encodeURIComponent(c.plugin);
    const nm = (c: Connection) => encodeURIComponent(c.name);
    mount(sec, h('h2', { id: 'ew-conn-h' }, t('connections.title')), h('p', { class: 'ew-help' }, t('connections.help')),
      h('ul', { class: 'ew-list' }, ...list.map((c) => connectionRow(c, {
        start: async () => {
          try {
            const r = await api.post<{ url: string }>(`me/connections/${pl(c)}/${nm(c)}/start`, { return_path: '/app/profile' });
            location.assign(r.url);
          } catch (e) { toast(errorText(e), 'error'); }
        },
        key: () => keyDialog(c, async (k) => {
          await api.put(`me/connections/${pl(c)}/${nm(c)}/key`, { key: k });
          toast(t('connections.saved', { name: c.label }));
          await render();
        }),
        remove: async () => {
          if (!(await confirmDialog(t('connections.disconnect_confirm', { name: c.label }), t('connections.disconnect_short'), true))) return;
          try { await api.del(`me/connections/${pl(c)}/${nm(c)}`); toast(t('connections.removed', { name: c.label })); await render(); } catch (e) { toast(errorText(e), 'error'); }
        },
      }))),
      calBoxes.length ? h('fieldset', null, h('legend', null, t('connections.calendar_legend')), ...calBoxes, busyBox) : null);
  };
  await render();
  return sec;
}

/**
 * Administration of an SDK plugin: the client of each connection and the
 * instance's connections. With wikiOnly only the connections of the
 * instance (the connections of the wiki), for who may set those up
 * without administering plugins.
 */
export async function adminConnectionsSection(pluginID: string, wikiOnly = false): Promise<HTMLElement | null> {
  const id = encodeURIComponent(pluginID);
  const sec = h('section', { 'aria-labelledby': `ew-conn-${pluginID}` });
  const render = async (): Promise<boolean> => {
    let list: AdminConnection[];
    try { list = (await api.get<{ connections: AdminConnection[] }>(`admin/plugins/sdk/${id}/connections`)).connections; } catch (e) {
      mount(sec, h('p', { class: 'ew-form-alert' }, errorText(e)));
      return true;
    }
    if (!list.length) return false;
    const nm = (c: Connection) => encodeURIComponent(c.name);
    const client = (c: AdminConnection) => {
      const cid = `ew-conn-client-${pluginID}-${c.name}`.replace(/[^a-z0-9-]/gi, '-');
      const idIn = textInput({ id: cid, value: c.client_id ?? '', required: true, maxlength: 512, autocomplete: 'off' });
      const secIn = textInput({ id: `${cid}-s`, type: 'password', autocomplete: 'off', maxlength: 4096 });
      formDialog(t('connections.client_title', { name: c.label }), h('div', null,
        h('p', { class: 'ew-help' }, t('connections.client_help', { url: `${location.origin}/api/v1/plugins/connections/callback` })),
        h('label', { for: cid }, t('connections.client_id')), idIn,
        h('label', { for: `${cid}-s` }, t('connections.client_secret')), secIn,
        h('p', { class: 'ew-help' }, t(c.client_secret_saved ? 'connections.secret_kept' : 'connections.secret_none'))),
      t('common.save'), async () => {
        await api.put(`admin/plugins/sdk/${id}/connections/${nm(c)}/client`, { client_id: idIn.value, ...(secIn.value ? { client_secret: secIn.value } : {}) });
        toast(t('connections.client_saved', { name: c.label }));
        await render();
      });
    };
    mount(sec, h('h3', { id: `ew-conn-${pluginID}` }, t('connections.admin_title', { name: pluginID })),
      h('ul', { class: 'ew-list' }, ...list.filter((c) => !wikiOnly || !c.per_person).map((c) => {
        const row = c.per_person
          ? h('li', null, h('strong', null, c.label), ' ', h('span', { class: 'ew-help' }, t('connections.per_person')))
          : connectionRow(c, {
            start: async () => {
              try { location.assign((await api.post<{ url: string }>(`admin/plugins/sdk/${id}/connections/${nm(c)}/start`, {})).url); } catch (e) { toast(errorText(e), 'error'); }
            },
            key: () => keyDialog(c, async (k) => { await api.put(`admin/plugins/sdk/${id}/connections/${nm(c)}/key`, { key: k }); toast(t('connections.saved', { name: c.label })); await render(); }),
            remove: async () => {
              if (!(await confirmDialog(t('connections.disconnect_confirm', { name: c.label }), t('connections.disconnect_short'), true))) return;
              try { await api.del(`admin/plugins/sdk/${id}/connections/${nm(c)}`); toast(t('connections.removed', { name: c.label })); await render(); } catch (e) { toast(errorText(e), 'error'); }
            },
          });
        if (c.kind === 'oauth2' && !wikiOnly) {
          row.append(h('br'), h('span', null, c.client_id ? t('connections.client_set', { id: c.client_id }) : t('connections.client_missing')), ' ',
            button(t('connections.client_edit', { name: c.label }), () => client(c), { variant: 'secondary' }));
        }
        return row;
      })));
    return true;
  };
  return (await render()) ? sec : null;
}
