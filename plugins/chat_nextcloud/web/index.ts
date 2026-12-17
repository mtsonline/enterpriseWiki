// Nextcloud Talk: the admin page (settings, the command to install the bot,
// state and test) and the section of the profile (link the Talk account,
// what the notifications carry, end the link).
import {
  api, button, checkbox, confirmDialog, errorText, fmtDate, h, mount, pageHeader, pluginSettingsForm, registerAdminPage, registerProfileSection, state, t, toast,
} from '@ewiki/coreplugin';

const ID = 'chat.nextcloud';
const BASE = `x/${ID}`;

interface Status { configured: boolean; linked: number; pending: number; failing: number; last_error?: string; webhook: string }
interface Link { configured: boolean; linked: boolean; talk_user?: string; conversation?: string; notify: boolean; full_text: boolean; linked_at?: string }

// ---------------------------------------------------------------- administration

async function adminPage(el: HTMLElement): Promise<void> {
  const [st, form] = await Promise.all([api.get<Status>(`${BASE}/status`), pluginSettingsForm(ID, [
    { key: 'url', label: t('chat.nextcloud.url'), placeholder: 'https://cloud.example.com', help: t('chat.nextcloud.url_help') },
    { key: 'bot_secret', label: t('chat.nextcloud.bot_secret'), type: 'secret', help: t('chat.nextcloud.bot_secret_help') },
    { key: 'insecure_http', label: t('chat.nextcloud.insecure_http'), type: 'bool', warning: t('chat.nextcloud.insecure_http_warning') },
  ])]);
  const refresh = () => void adminPage(el).catch((e) => toast(errorText(e), 'error'));
  const install = `occ talk:bot:install --feature webhook --feature response "Wiki" "SECRET" "${st.webhook}"`;
  mount(el, pageHeader(t('chat.nextcloud.title')), h('p', null, t('chat.nextcloud.admin_help')),
    h('p', null, t('chat.nextcloud.install')), h('pre', { class: 'ew-code' }, h('code', null, install)),
    h('div', { class: ['ew-notice', st.configured ? (st.failing ? 'ew-notice--warning' : 'ew-notice--success') : 'ew-notice--info'], role: 'status' },
      h('p', null, st.configured ? t('chat.nextcloud.state', { linked: st.linked, pending: st.pending, failing: st.failing }) : t('chat.nextcloud.not_configured')),
      st.last_error ? h('p', null, t('chat.nextcloud.last_error', { error: st.last_error })) : null),
    st.configured ? h('div', { class: 'ew-actions' }, button(t('chat.nextcloud.test'), async () => {
      try {
        const r = await api.post<{ version: string }>(`${BASE}/test`);
        toast(t('chat.nextcloud.test_ok', { version: r.version }));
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
  const box = h('section', { class: 'ew-subsection', id: 'ew-talk', 'aria-labelledby': 'ew-talk-title' });
  const draw = async (): Promise<void> => {
    let me: Link;
    try { me = await api.get<Link>(`${BASE}/me`); } catch (e) { box.replaceChildren(h('p', { role: 'alert' }, errorText(e))); return; }
    const parts: Node[] = [h('h2', { id: 'ew-talk-title' }, t('chat.nextcloud.title')), h('p', null, t('chat.nextcloud.me_help'))];
    if (!me.linked) {
      const out = h('div', { 'aria-live': 'polite' });
      parts.push(h('p', null, button(t('chat.nextcloud.link'), async () => {
        try {
          const c = await api.post<{ command: string; expires_at: string }>(`${BASE}/me/code`);
          out.replaceChildren(h('p', null, t('chat.nextcloud.code_help')),
            h('pre', { class: 'ew-code' }, h('code', null, c.command)),
            h('p', { class: 'ew-help' }, t('chat.nextcloud.code_warning')),
            button(t('chat.nextcloud.check'), () => void draw(), { variant: 'secondary' }));
        } catch (e) { out.replaceChildren(h('p', { role: 'alert' }, errorText(e))); }
      }, { variant: 'secondary' })), out);
    } else {
      const notify = checkbox(t('chat.nextcloud.notify'), me.notify, { help: t('chat.nextcloud.notify_help') });
      const full = checkbox(t('chat.nextcloud.full_text'), me.full_text, { help: t('chat.nextcloud.full_text_help') });
      const save = async (): Promise<void> => {
        try {
          await api.put(`${BASE}/me`, { notify: notify.input.checked, full_text: full.input.checked });
          toast(t('chat.nextcloud.saved'));
        } catch (e) { toast(errorText(e), 'error'); }
      };
      notify.input.addEventListener('change', () => void save());
      full.input.addEventListener('change', () => void save());
      parts.push(h('p', null, t('chat.nextcloud.linked', {
        talk: (me.talk_user ?? '').replace(/^users\//, ''), date: me.linked_at ? fmtDate(me.linked_at, state.lang) : '', conversation: me.conversation ?? '',
      })), notify.el, full.el, h('p', null, button(t('chat.nextcloud.unlink'), async () => {
        if (!await confirmDialog(t('chat.nextcloud.unlink_ask'), t('chat.nextcloud.unlink'), true)) return;
        try { await api.del(`${BASE}/me`); await draw(); } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'secondary' })));
    }
    box.replaceChildren(...parts);
  };
  await draw();
  return box;
}

export function register(): void {
  registerAdminPage({ id: 'talk', area: 'integrations', permission: `${ID}.manage`, label: () => t('chat.nextcloud.title'), order: 70, render: adminPage });
  registerProfileSection({ id: ID, order: 55, render: profileSection });
}
