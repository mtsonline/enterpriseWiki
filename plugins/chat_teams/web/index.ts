// Microsoft Teams: the admin page (settings, the messaging endpoint, state
// and test), the section of the profile (link the Teams account, what the
// notifications carry, end the link) and the entries "Call" and "Chat in
// Microsoft Teams" in the menu on names (deep links of Teams with the
// address of the person, only when the viewer may see it).
import {
  api, button, checkbox, confirmDialog, errorText, fmtDate, h, mount, pageHeader, pluginSettingsForm, registerAdminPage, registerPersonAction, registerProfileSection, state, t, toast, type Person,
} from '@ewiki/coreplugin';

const ID = 'chat.teams';
const BASE = `x/${ID}`;

interface Status { configured: boolean; linked: number; pending: number; failing: number; last_error?: string; endpoint: string }
interface Link { configured: boolean; linked: boolean; aad_object_id?: string; notify: boolean; full_text: boolean; linked_at?: string }

// ---------------------------------------------------------------- administration

async function adminPage(el: HTMLElement): Promise<void> {
  const [st, form] = await Promise.all([api.get<Status>(`${BASE}/status`), pluginSettingsForm(ID, [
    { key: 'app_id', label: t('chat.teams.app_id'), placeholder: '00000000-0000-0000-0000-000000000000' },
    { key: 'app_password', label: t('chat.teams.app_password'), type: 'secret' },
    { key: 'tenant_id', label: t('chat.teams.tenant_id'), placeholder: '00000000-0000-0000-0000-000000000000' },
    { key: 'service_urls', label: t('chat.teams.service_urls'), type: 'textarea', help: t('chat.teams.service_urls_help') },
    { key: 'openid_metadata', label: t('chat.teams.openid_metadata') },
    { key: 'token_url', label: t('chat.teams.token_url') },
    { key: 'insecure_http', label: t('chat.teams.insecure_http'), type: 'bool', warning: t('chat.teams.insecure_http_warning') },
  ])]);
  const refresh = () => void adminPage(el).catch((e) => toast(errorText(e), 'error'));
  mount(el, pageHeader(t('chat.teams.title')), h('p', null, t('chat.teams.admin_help')),
    h('p', null, t('chat.teams.endpoint')), h('pre', { class: 'ew-code' }, h('code', null, st.endpoint)),
    h('div', { class: ['ew-notice', st.configured ? (st.failing ? 'ew-notice--warning' : 'ew-notice--success') : 'ew-notice--info'], role: 'status' },
      h('p', null, st.configured ? t('chat.teams.state', { linked: st.linked, pending: st.pending, failing: st.failing }) : t('chat.teams.not_configured')),
      st.last_error ? h('p', null, t('chat.teams.last_error', { error: st.last_error })) : null),
    st.configured ? h('div', { class: 'ew-actions' }, button(t('chat.teams.test'), async () => {
      try {
        await api.post(`${BASE}/test`);
        toast(t('chat.teams.test_ok'));
      } catch (e) { toast(errorText(e), 'error'); }
      refresh();
    })) : null,
    form.el);
}

// ---------------------------------------------------------------- profile

async function profileSection(): Promise<Node | null> {
  // hidden while the administration has not set up Talk (and nothing is linked)
  try {
    const me = await api.get<Link>(`${BASE}/me`);
    if (!me.configured && !me.linked) return null;
  } catch { return null; }
  const box = h('section', { class: 'ew-subsection', id: 'ew-teams', 'aria-labelledby': 'ew-teams-title' });
  const draw = async (): Promise<void> => {
    let me: Link;
    try { me = await api.get<Link>(`${BASE}/me`); } catch (e) { box.replaceChildren(h('p', { role: 'alert' }, errorText(e))); return; }
    const parts: Node[] = [h('h2', { id: 'ew-teams-title' }, t('chat.teams.title')), h('p', null, t('chat.teams.me_help'))];
    if (!me.linked) {
      const out = h('div', { 'aria-live': 'polite' });
      parts.push(h('p', null, button(t('chat.teams.link'), async () => {
        try {
          const c = await api.post<{ command: string; expires_at: string }>(`${BASE}/me/code`);
          out.replaceChildren(h('p', null, t('chat.teams.code_help')),
            h('pre', { class: 'ew-code' }, h('code', null, c.command)),
            button(t('chat.teams.check'), () => void draw(), { variant: 'secondary' }));
        } catch (e) { out.replaceChildren(h('p', { role: 'alert' }, errorText(e))); }
      }, { variant: 'secondary' })), out);
    } else {
      const notify = checkbox(t('chat.teams.notify'), me.notify, { help: t('chat.teams.notify_help') });
      const full = checkbox(t('chat.teams.full_text'), me.full_text, { help: t('chat.teams.full_text_help') });
      const save = async (): Promise<void> => {
        try {
          await api.put(`${BASE}/me`, { notify: notify.input.checked, full_text: full.input.checked });
          toast(t('chat.teams.saved'));
        } catch (e) { toast(errorText(e), 'error'); }
      };
      notify.input.addEventListener('change', () => void save());
      full.input.addEventListener('change', () => void save());
      parts.push(h('p', null, t('chat.teams.linked', {
        date: me.linked_at ? fmtDate(me.linked_at, state.lang) : '',
      })), notify.el, full.el, h('p', null, button(t('chat.teams.unlink'), async () => {
        if (!await confirmDialog(t('chat.teams.unlink_ask'), t('chat.teams.unlink'), true)) return;
        try { await api.del(`${BASE}/me`); await draw(); } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'secondary' })));
    }
    box.replaceChildren(...parts);
  };
  await draw();
  return box;
}

// whether Teams is set up (read once per page load, after signing in)
let configured = false;
async function loadConfigured(): Promise<void> {
  if (!state.user) return;
  try { configured = (await api.get<Link>(`${BASE}/me`)).configured; } catch { configured = false; }
}

/** A deep link of Teams to the person (call or chat). */
function deepLink(kind: 'call' | 'chat', p: Person): void {
  if (!p.email) return;
  window.open(`https://teams.microsoft.com/l/${kind}/0/0?users=${encodeURIComponent(p.email)}`, '_blank', 'noopener,noreferrer');
}

export function register(): void {
  void loadConfigured();
  registerPersonAction({ id: `${ID}.call`, label: () => t('chat.teams.call'), visible: (p) => configured && !p.self && !!p.email, run: (p) => deepLink('call', p) });
  registerPersonAction({ id: `${ID}.chat`, label: () => t('chat.teams.chat'), visible: (p) => configured && !p.self && !!p.email, run: (p) => deepLink('chat', p) });
  registerAdminPage({ id: 'teams', area: 'integrations', permission: `${ID}.manage`, label: () => t('chat.teams.title'), order: 70, render: adminPage });
  registerProfileSection({ id: ID, order: 55, render: profileSection });
}
