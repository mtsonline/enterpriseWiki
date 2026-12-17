// BigBlueButton: the entry "Video call" in the menu on names, the open calls
// one is invited to (profile) and the admin page (settings, connection test).
import {
  api, button, errorText, fmtDate, h, mount, openDialog, pageHeader, pluginSettingsForm, registerAdminPage, registerPersonAction, registerProfileSection, state, t, toast, type Person,
} from '@ewiki/coreplugin';

const ID = 'call.bigbluebutton';
const BASE = `x/${ID}`;

interface Status { configured: boolean; may_call: boolean }
interface Call { id: number; name: string; moderator: boolean; created_at: string; expires_at: string }

// whether the entry is offered (read once per page load, after signing in)
let status: Status | null = null;
async function loadStatus(): Promise<void> {
  if (!state.user) return;
  try { status = await api.get<Status>(`${BASE}/status`); } catch { status = null; }
}

/** Starts a call with person p. The tab is opened before the request, so
 * browsers do not block it; it loses its link to this page first. */
async function call(p: Person): Promise<void> {
  const tab = window.open('', '_blank');
  if (tab) tab.opener = null;
  try {
    const c = await api.post<{ join_url: string }>(`${BASE}/calls`, { users: [p.id] });
    if (tab) {
      tab.location.href = c.join_url;
      toast(t('call.bigbluebutton.started', { name: p.display_name }));
    } else {
      // no new tab: a link to open it by hand
      const d = openDialog(t('call.bigbluebutton.title'), h('p', null, t('call.bigbluebutton.popup_blocked'), ' ',
        h('a', { href: c.join_url, target: '_blank', rel: 'noopener noreferrer' }, t('call.bigbluebutton.open'))),
      [button(t('common.close'), () => d.close())]);
    }
  } catch (e) {
    tab?.close();
    toast(errorText(e), 'error');
  }
}

/** The calls one is invited to and may still join (the link of the
 * invitation: it opens the call in a new tab). */
async function callsSection(): Promise<Node | null> {
  if (!state.user) return null;
  let calls: Call[];
  try { calls = await api.get<Call[]>(`${BASE}/calls`); } catch { return null; }
  if (!calls.length) return null;
  return h('section', { class: 'ew-subsection', id: 'ew-bbb-calls', 'aria-labelledby': 'ew-bbb-calls-title' },
    h('h2', { id: 'ew-bbb-calls-title' }, t('call.bigbluebutton.my_calls')),
    h('ul', null, ...calls.map((c) => h('li', null,
      h('a', { href: `/api/v1/${BASE}/calls/${c.id}/join?redirect=1`, target: '_blank', rel: 'noopener noreferrer' }, t('call.bigbluebutton.join', { name: c.name })),
      ' ', h('span', { class: 'ew-help' }, t('call.bigbluebutton.until', { date: fmtDate(c.expires_at, state.lang) }))))));
}

async function adminPage(el: HTMLElement): Promise<void> {
  const form = await pluginSettingsForm(ID, [
    { key: 'url', label: t('call.bigbluebutton.url'), placeholder: 'https://bbb.example.com/bigbluebutton/api', help: t('call.bigbluebutton.url_help') },
    { key: 'shared_secret', label: t('call.bigbluebutton.shared_secret'), type: 'secret' },
    { key: 'checksum', label: t('call.bigbluebutton.checksum'), type: 'select', options: [{ value: 'sha256', label: 'SHA-256' }, { value: 'sha512', label: 'SHA-512' }] },
    { key: 'insecure_http', label: t('call.bigbluebutton.insecure_http'), type: 'bool', warning: t('call.bigbluebutton.insecure_http_warning') },
  ]);
  mount(el, pageHeader(t('call.bigbluebutton.title')), h('p', null, t('call.bigbluebutton.admin_help')),
    h('div', { class: 'ew-actions' }, button(t('call.bigbluebutton.test'), async () => {
      try {
        const r = await api.post<{ version: string }>(`${BASE}/test`);
        toast(t('call.bigbluebutton.test_ok', { version: r.version }));
      } catch (e) { toast(errorText(e), 'error'); }
    })),
    form.el);
}

export function register(): void {
  void loadStatus();
  registerPersonAction({
    id: `${ID}.call`,
    label: () => t('call.bigbluebutton.call'),
    visible: (p) => !p.self && !!status?.configured && !!status.may_call,
    run: call,
  });
  registerProfileSection({ id: ID, order: 56, render: callsSection });
  registerAdminPage({ id: 'bigbluebutton', area: 'integrations', permission: `${ID}.manage`, label: () => t('call.bigbluebutton.title'), order: 72, render: adminPage });
}
