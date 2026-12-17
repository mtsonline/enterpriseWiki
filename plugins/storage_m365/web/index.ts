// OneDrive and SharePoint: connecting the own Microsoft account in the
// profile (sign-in at Microsoft, back through the callback of the wiki), a
// file source of the upload dialog (choose a file in OneDrive or in a
// library of a followed SharePoint site), the action "Save to OneDrive or
// SharePoint" on a medium, and the admin page.
import {
  api, button, confirmDialog, errorText, fmtDate, h, mount, openDialog, pageHeader, pluginSettingsForm, registerAdminPage, registerFileSource,
  registerMediumAction, registerProfileSection, state, t, toast, type Medium, type UploadMeta,
} from '@ewiki/coreplugin';

const ID = 'storage.m365';
const BASE = `x/${ID}`;

interface Account { configured: boolean; connected: boolean; account_name?: string; connected_at?: string }
interface Status { configured: boolean; redirect_url: string; connected: number }
interface Entry { name: string; kind: 'drive' | 'site' | 'folder' | 'file'; location: string; size?: number }

// whether the own account is connected (read when first needed, again
// after a change in the profile)
let account: Promise<Account | null> | null = null;
function loadAccount(): Promise<Account | null> {
  account = state.user ? api.get<Account>(`${BASE}/me`).catch(() => null) : Promise.resolve(null);
  return account;
}
const connected = async (): Promise<boolean> => !!(await (account ?? loadAccount()))?.connected;

// ---------------------------------------------------------------- browsing

/**
 * A dialog that walks from the start (OneDrive, followed sites) into
 * libraries and folders. mode "file": a file is chosen; mode "folder": the
 * library or folder shown is chosen.
 */
function browse(mode: 'file' | 'folder'): Promise<Entry | null> {
  return new Promise((resolve) => {
    let result: Entry | null = null;
    const where = h('p', { 'aria-live': 'polite' });
    const list = h('ul');
    // the way from the start to the place shown
    const trail: Entry[] = [];
    const save = button(t('storage.m365.save_here'), () => { result = trail[trail.length - 1] ?? null; d.close(); }, { variant: 'primary' });
    const show = async (): Promise<void> => {
      const here = trail[trail.length - 1];
      where.textContent = t('storage.m365.location', { path: [t('storage.m365.start'), ...trail.map((e) => e.name)].join(' / ') });
      // a folder can be chosen only inside a library
      save.disabled = !here || (here.kind !== 'drive' && here.kind !== 'folder');
      list.replaceChildren(h('li', null, '…'));
      try {
        const r = await api.get<{ entries: Entry[] }>(`${BASE}/files?location=${encodeURIComponent(here?.location ?? '')}`);
        const items: Node[] = [];
        if (trail.length) items.push(h('li', null, button(t('storage.m365.up'), () => { trail.pop(); void show(); }, { variant: 'link' })));
        for (const e of r.entries) {
          if (e.kind === 'file') {
            if (mode === 'file') items.push(h('li', null, button(t('storage.m365.take', { name: e.name }), () => { result = e; d.close(); }, { variant: 'link' })));
            continue;
          }
          const label = e.kind === 'site' ? t('storage.m365.site', { name: e.name }) : t('storage.m365.open', { name: e.name });
          items.push(h('li', null, button(label, () => { trail.push(e); void show(); }, { variant: 'link' })));
        }
        if (!items.length || (items.length === 1 && trail.length)) items.push(h('li', null, t('storage.m365.empty')));
        list.replaceChildren(...items);
      } catch (e) {
        list.replaceChildren(h('li', { role: 'alert' }, errorText(e)));
      }
    };
    const actions = [button(t('common.cancel'), () => d.close())];
    if (mode === 'folder') actions.push(save);
    const d = openDialog(mode === 'file' ? t('storage.m365.choose') : t('storage.m365.save_where'), h('div', null, where, list), actions,
      { onClose: () => resolve(result) });
    void show();
  });
}

// ---------------------------------------------------------------- profile

async function profileSection(): Promise<Node | null> {
  const first = await loadAccount();
  if (!first || (!first.configured && !first.connected)) return null;
  const box = h('section', { class: 'ew-subsection', id: 'ew-m365-files', 'aria-labelledby': 'ew-m365-files-title' });
  // the result of a sign-in at Microsoft (the callback sends the person here)
  const params = new URLSearchParams(location.search);
  const result = params.get(ID);
  if (result) {
    params.delete(ID);
    history.replaceState(history.state, '', `${location.pathname}${params.size ? `?${params}` : ''}${location.hash}`);
  }
  const draw = async (): Promise<void> => {
    const a = await loadAccount();
    const parts: Node[] = [h('h2', { id: 'ew-m365-files-title' }, t('storage.m365.title')), h('p', null, t('storage.m365.me_help'))];
    if (result && ['connected', 'denied', 'expired', 'failed'].includes(result)) {
      parts.push(h('p', { role: result === 'connected' ? 'status' : 'alert' }, t(`storage.m365.result_${result}`)));
    }
    if (a?.connected) {
      parts.push(h('p', null, t('storage.m365.connected', { account: a.account_name ?? '', date: a.connected_at ? fmtDate(a.connected_at, state.lang) : '' })),
        h('p', null, button(t('storage.m365.disconnect'), async () => {
          if (!await confirmDialog(t('storage.m365.disconnect_ask'), t('storage.m365.disconnect'), true)) return;
          try { await api.del(`${BASE}/me`); await draw(); } catch (e) { toast(errorText(e), 'error'); }
        }, { variant: 'secondary' })));
    } else {
      parts.push(h('p', { class: 'ew-help' }, t('storage.m365.connect_help')), h('p', null, button(t('storage.m365.connect'), async () => {
        try {
          const r = await api.post<{ login_url: string }>(`${BASE}/me/connect`);
          location.assign(r.login_url);
        } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'secondary' })));
    }
    box.replaceChildren(...parts);
  };
  await draw();
  return box;
}

// ---------------------------------------------------------------- admin

async function adminPage(el: HTMLElement): Promise<void> {
  const [st, form] = await Promise.all([api.get<Status>(`${BASE}/status`), pluginSettingsForm(ID, [
    { key: 'tenant_id', label: t('storage.m365.tenant_id'), placeholder: '00000000-0000-0000-0000-000000000000' },
    { key: 'client_id', label: t('storage.m365.client_id'), placeholder: '00000000-0000-0000-0000-000000000000' },
    { key: 'client_secret', label: t('storage.m365.client_secret'), type: 'secret' },
    { key: 'login_url', label: t('storage.m365.login_url'), placeholder: 'https://login.microsoftonline.com' },
    { key: 'graph_url', label: t('storage.m365.graph_url'), placeholder: 'https://graph.microsoft.com/v1.0' },
    { key: 'insecure_http', label: t('storage.m365.insecure_http'), type: 'bool', warning: t('storage.m365.insecure_http_warning') },
  ])]);
  mount(el, pageHeader(t('storage.m365.title')), h('p', null, t('storage.m365.admin_help')), h('p', null, t('storage.m365.admin_steps')),
    h('p', null, h('strong', null, t('storage.m365.redirect')), ' ', h('code', null, st.redirect_url)),
    h('p', null, t('storage.m365.connected_count', { count: st.connected })),
    h('div', { class: 'ew-actions' }, button(t('storage.m365.test'), async () => {
      try {
        await api.post(`${BASE}/test`);
        toast(t('storage.m365.test_ok'));
      } catch (e) { toast(errorText(e), 'error'); }
    })),
    form.el);
}

export function register(): void {
  registerFileSource({
    id: `${ID}.files`,
    label: () => t('storage.m365.source'),
    available: connected,
    choose: async () => {
      const e = await browse('file');
      return e ? { name: e.name, ref: e.location } : null;
    },
    importTo: (ref: string, meta: UploadMeta) => api.post<Medium>(`${BASE}/import`, { ...meta, location: ref }),
  });
  registerMediumAction({
    id: `${ID}.save`,
    label: () => t('storage.m365.save'),
    visible: async (m) => !m.view_only && await connected(),
    run: async (m) => {
      const dir = await browse('folder');
      if (!dir) return;
      const r = await api.post<{ name: string }>(`${BASE}/export`, { media_id: m.id, location: dir.location });
      toast(t('storage.m365.saved', { name: r.name }));
    },
  });
  registerProfileSection({ id: ID, order: 58, render: profileSection });
  registerAdminPage({ id: 'm365-files', area: 'integrations', permission: `${ID}.manage`, label: () => t('storage.m365.title'), order: 75, render: adminPage });
}
