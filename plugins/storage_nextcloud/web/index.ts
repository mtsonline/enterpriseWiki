// Nextcloud Files: connecting the own Nextcloud in the profile (Login Flow
// v2), a file source of the upload dialog (choose a file in the folders of
// Nextcloud), the action "Save to Nextcloud" on a medium, and the admin page.
import {
  api, button, confirmDialog, errorText, fmtDate, h, mount, openDialog, pageHeader, pluginSettingsForm, registerAdminPage, registerFileSource,
  registerMediumAction, registerProfileSection, state, t, toast, type Medium, type UploadMeta,
} from '@ewiki/coreplugin';

const ID = 'storage.nextcloud';
const BASE = `x/${ID}`;

interface Account { configured: boolean; connected: boolean; login_name?: string; connected_at?: string }
interface Entry { name: string; path: string; folder: boolean; size: number; mime?: string }

// whether the own Nextcloud is connected (read when first needed, again
// after a change in the profile)
let account: Promise<Account | null> | null = null;
function loadAccount(): Promise<Account | null> {
  account = state.user ? api.get<Account>(`${BASE}/me`).catch(() => null) : Promise.resolve(null);
  return account;
}
const connected = async (): Promise<boolean> => !!(await (account ?? loadAccount()))?.connected;

// ---------------------------------------------------------------- browsing

/**
 * A dialog that walks the folders of the own Nextcloud. mode "file": a file
 * is chosen; mode "folder": the folder shown is chosen.
 */
function browse(mode: 'file' | 'folder'): Promise<Entry | null> {
  return new Promise((resolve) => {
    let result: Entry | null = null;
    const where = h('p', { 'aria-live': 'polite' });
    const list = h('ul', { class: 'ewsn-list' });
    let current = '/';
    const show = async (dir: string): Promise<void> => {
      list.replaceChildren(h('li', null, '…'));
      try {
        const r = await api.get<{ path: string; entries: Entry[] }>(`${BASE}/files?path=${encodeURIComponent(dir)}`);
        current = r.path;
        where.textContent = t('storage.nextcloud.location', { path: current });
        const items: Node[] = [];
        if (current !== '/') {
          const up = current.slice(0, current.lastIndexOf('/')) || '/';
          items.push(h('li', null, button(t('storage.nextcloud.up'), () => void show(up), { variant: 'link' })));
        }
        for (const e of r.entries) {
          if (e.folder) items.push(h('li', null, button(t('storage.nextcloud.folder', { name: e.name }), () => void show(e.path), { variant: 'link' })));
          else if (mode === 'file') {
            items.push(h('li', null, button(t('storage.nextcloud.take', { name: e.name }), () => { result = e; d.close(); }, { variant: 'link' })));
          }
        }
        if (!items.length) items.push(h('li', null, t('storage.nextcloud.empty')));
        list.replaceChildren(...items);
      } catch (e) {
        list.replaceChildren(h('li', { role: 'alert' }, errorText(e)));
      }
    };
    const actions = [button(t('common.cancel'), () => d.close())];
    if (mode === 'folder') {
      actions.push(button(t('storage.nextcloud.save_here'), () => { result = { name: current, path: current, folder: true, size: 0 }; d.close(); }, { variant: 'primary' }));
    }
    const d = openDialog(mode === 'file' ? t('storage.nextcloud.choose') : t('storage.nextcloud.save_where'), h('div', null, where, list), actions,
      { onClose: () => resolve(result) });
    void show('/');
  });
}

// ---------------------------------------------------------------- profile

async function profileSection(): Promise<Node | null> {
  const first = await loadAccount();
  if (!first || (!first.configured && !first.connected)) return null;
  const box = h('section', { class: 'ew-subsection', id: 'nextcloud-files', 'aria-labelledby': 'nextcloud-files-title' });
  const draw = async (): Promise<void> => {
    const a = await loadAccount();
    const parts: Node[] = [h('h2', { id: 'nextcloud-files-title' }, t('storage.nextcloud.title')), h('p', null, t('storage.nextcloud.me_help'))];
    if (a?.connected) {
      parts.push(h('p', null, t('storage.nextcloud.connected', { login: a.login_name ?? '', date: a.connected_at ? fmtDate(a.connected_at, state.lang) : '' })),
        h('p', null, button(t('storage.nextcloud.disconnect'), async () => {
          if (!await confirmDialog(t('storage.nextcloud.disconnect_ask'), t('storage.nextcloud.disconnect'), true)) return;
          try { await api.del(`${BASE}/me`); await draw(); } catch (e) { toast(errorText(e), 'error'); }
        }, { variant: 'secondary' })));
    } else {
      const out = h('div', { 'aria-live': 'polite' });
      parts.push(h('p', null, button(t('storage.nextcloud.connect'), async () => {
        const tab = window.open('', '_blank');
        if (tab) tab.opener = null;
        try {
          const r = await api.post<{ login_url: string }>(`${BASE}/me/connect`);
          if (tab) tab.location.href = r.login_url;
          out.replaceChildren(h('p', null, t('storage.nextcloud.connect_help')),
            tab ? '' : h('p', null, t('storage.nextcloud.popup_blocked'), ' ', h('a', { href: r.login_url, target: '_blank', rel: 'noopener noreferrer' }, t('storage.nextcloud.open_login'))),
            button(t('storage.nextcloud.finish'), async () => {
              try {
                const f = await api.post<{ connected: boolean }>(`${BASE}/me/connect/finish`);
                if (f.connected) await draw(); else toast(t('storage.nextcloud.pending'));
              } catch (e) { toast(errorText(e), 'error'); }
            }, { variant: 'primary' }));
        } catch (e) {
          tab?.close();
          out.replaceChildren(h('p', { role: 'alert' }, errorText(e)));
        }
      }, { variant: 'secondary' })), out);
    }
    box.replaceChildren(...parts);
  };
  await draw();
  return box;
}

// ---------------------------------------------------------------- admin

async function adminPage(el: HTMLElement): Promise<void> {
  const form = await pluginSettingsForm(ID, [
    { key: 'url', label: t('storage.nextcloud.url'), placeholder: 'https://cloud.example.com', help: t('storage.nextcloud.url_help') },
    { key: 'insecure_http', label: t('storage.nextcloud.insecure_http'), type: 'bool', warning: t('storage.nextcloud.insecure_http_warning') },
  ]);
  mount(el, pageHeader(t('storage.nextcloud.title')), h('p', null, t('storage.nextcloud.admin_help')),
    h('div', { class: 'ew-actions' }, button(t('storage.nextcloud.test'), async () => {
      try {
        const r = await api.post<{ version: string }>(`${BASE}/test`);
        toast(t('storage.nextcloud.test_ok', { version: r.version }));
      } catch (e) { toast(errorText(e), 'error'); }
    })),
    form.el);
}

export function register(): void {
  registerFileSource({
    id: `${ID}.files`,
    label: () => t('storage.nextcloud.source'),
    available: connected,
    choose: async () => {
      const e = await browse('file');
      return e ? { name: e.name, ref: e.path } : null;
    },
    importTo: (ref: string, meta: UploadMeta) => api.post<Medium>(`${BASE}/import`, { ...meta, path: ref }),
  });
  registerMediumAction({
    id: `${ID}.save`,
    label: () => t('storage.nextcloud.save'),
    visible: async (m) => !m.view_only && await connected(),
    run: async (m) => {
      const dir = await browse('folder');
      if (!dir) return;
      const r = await api.post<{ path: string }>(`${BASE}/export`, { media_id: m.id, folder: dir.path });
      toast(t('storage.nextcloud.saved', { path: r.path }));
    },
  });
  registerProfileSection({ id: ID, order: 57, render: profileSection });
  registerAdminPage({ id: 'nextcloud-files', area: 'integrations', permission: `${ID}.manage`, label: () => t('storage.nextcloud.title'), order: 74, render: adminPage });
}
