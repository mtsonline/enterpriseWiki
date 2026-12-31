// Administration: users, groups, roles, plugins, settings, languages, audit.
import { adminConnectionsSection } from './connections';
import { KIND_ORDER } from './pluginKinds';
import { editorToolsField } from '../components/editorTools';
import { profileCardForm } from '../components/profilecard';
import { personName } from '../components/person';
import { contentAdmin } from './adminContent';
import { dashboardAdmin } from './adminDashboard';
import { websiteAdmin } from './adminWebsite';
import { webhooksAdmin } from './adminWebhooks';
import { licenseSeal } from '../components/brand';
import { licenseAdmin, licenseNotice, type LicenseStatus } from './adminLicense';
import { importAdmin } from './adminImport';
import { keysAdmin } from './adminKeys';
import { limitsAdmin } from './adminLimits';
import { mailLimitsSection, type MailLimit } from './adminMailLimits';
import { overviewAdmin } from './adminOverview';
import { dataAdmin } from './adminData';
import { consentAdmin } from './adminConsent';
import { eraseDialog, privacyAdmin, privacyErasure } from './privacy';
import { maintenanceAdmin } from './adminMaintenance';
import { loginPageAdmin } from './adminLogin';
import { databaseFacts, databaseNotice, type DatabaseStatus } from './adminDatabase';
import { elementSelect } from '../components/pickers';
import { api, qs } from '../core/api';
import { fmtDate, h, mount } from '../core/dom';
import { pick, pluginName, t } from '../core/i18n';
import { navigate, type RouteCtx } from '../core/router';
import { canTranslateAny, hasPerm, isAdmin, isInstanceAdmin, state } from '../core/state';
import { globalEditor, loadCatalog, permLabel } from '../components/permissions';
import { permissionsAdmin } from './adminPermissions';
import { auditAdmin } from './adminAudit';
import { adminIdentityDialog, inviteDialog, scimAdmin, userFieldsAdmin } from './identity';
import type { Group, MediaViewers, Quota, Role } from '../core/types';
import { quotaText } from '../components/quota';
import { groupName } from '../components/subjects';
import { toast } from '../core/announce';
import { button, checkbox, confirmDialog, errorText, field, formDialog, openDialog, pageHeader, select, textArea, textInput } from '../components/ui';
import { lockedNote } from '../components/settings';
import { settingsTransfer } from './adminSettingsTransfer';
import { langName, setContext } from '../components/widgets';
import { previewImageInput } from '../components/previewimage';
import { mayOpenTemplates, templatesAdmin } from './adminTemplates';
import { ADMIN_AREAS, listAdminPages, listTemplates, listUserAdminFields, templateLabel, type AdminArea } from '../coreplugin';
import { errorPage } from './content';
import { watchesAdmin } from './adminWatches';
import { languagesAdmin } from './adminLanguages';
import { sitesAdmin } from './adminSites';
import { clusterAdmin } from './adminCluster';
import { askFactor, mfaAdmin } from './adminMFA';
import { askExternal, confirmInstall, isExternalRefusal, originBadge, originDetails, trustedSources, sourceCredentials, type Origin } from './adminPluginOrigin';
import { sdkPlugins } from './adminSdkPlugins';
import { packageInspect, packageKeys, packageLeftovers, packageRevocations, packagesHandedIn } from './adminSdkPackage';

interface User { id: number; username: string; provider: string; handle: string; display_name: string; email: string; language: string; disabled: boolean; locked_until: string | null; created_at: string; last_login_at: string | null; groups: number[]; roles: number[]; alias: string | null; alias_source: string; mfa: boolean; upload_quota_mb?: number | null; upload?: Quota }

const CORE_SECTIONS = ['overview', 'users', 'userfields', 'mfa', 'scim', 'groups', 'roles', 'permissions', 'elements', 'website', 'plugins', 'connections', 'updates', 'settings', 'limits', 'data', 'consent', 'privacy', 'erasure', 'mail', 'webhooks', 'cache', 'templates', 'dashboard', 'languages', 'audit', 'keys', 'watches', 'import', 'license', 'sites', 'cluster', 'maintenance', 'demo'];

/** global permission of each administration page ('' = category managers too) */
const SECTION_PERMS: Record<string, string> = {
  users: 'core.users.manage', userfields: 'core.users.manage', scim: 'core.users.manage', mfa: 'core.settings.manage', groups: 'core.groups.manage', roles: 'core.roles.manage', permissions: '',
  elements: 'core.elements.admin', plugins: 'core.plugins.manage', connections: 'core.plugins.connections.shared.manage', updates: 'core.plugins.manage', settings: 'core.settings.manage', dashboard: 'core.settings.manage', website: 'core.settings.manage', limits: 'core.settings.manage', data: 'core.settings.manage', consent: 'core.settings.manage', privacy: 'core.settings.manage', erasure: 'core.users.manage',
  mail: 'core.mail.manage', webhooks: 'core.webhooks.manage', cache: 'core.system.manage', languages: 'core.i18n.manage',
  audit: 'core.audit.view', keys: 'core.keys.view', watches: 'core.watches.assign', import: 'core.import.run', license: 'core.license.manage',
};

/** the area of the administration menu of each page of the core */
const CORE_AREAS: Record<string, AdminArea> = {
  overview: 'overview',
  mfa: 'auth', scim: 'auth',
  users: 'people', userfields: 'people', groups: 'people', roles: 'people', permissions: 'people', watches: 'people',
  templates: 'appearance', dashboard: 'appearance', languages: 'appearance',
  elements: 'content', website: 'content', data: 'content', import: 'content', demo: 'content',
  webhooks: 'integrations', mail: 'integrations', connections: 'integrations',
  audit: 'security', keys: 'security', consent: 'security', privacy: 'security', erasure: 'security',
  settings: 'operations', limits: 'operations', cache: 'operations', plugins: 'operations', updates: 'operations',
  license: 'operations', sites: 'operations', cluster: 'operations', maintenance: 'operations',
};

/** adminSections lists the administration pages the user may open, each with its area of the menu. */
export function adminSections(): { id: string; label: string; area: AdminArea }[] {
  const core = CORE_SECTIONS.filter((s) => {
    const k = SECTION_PERMS[s];
    if (s === 'languages') return canTranslateAny();
    if (s === 'templates') return mayOpenTemplates();
    if (s === 'sites' || s === 'cluster') return isInstanceAdmin();
    if (s === 'overview' || s === 'demo' || s === 'maintenance') return isAdmin();
    // license and plugin installation concern the whole instance
    // the accounts belong to the instance: their fields are set on the main site
    if (s === 'scim' || s === 'userfields') return hasPerm(k) && (state.site.site === 'main' || isInstanceAdmin());
    if (s === 'license' || s === 'updates') return hasPerm(k) && (state.site.site === 'main' || isInstanceAdmin());
    return k === '' ? !!state.user && (isAdmin() || hasPerm('core.categories.admin') || state.managesCategories) : hasPerm(k);
  }).map((s) => ({ id: s, label: t(`admin.${s}`), area: CORE_AREAS[s] ?? 'operations' }));
  const plugin = listAdminPages().filter((p) => (p.permission ? hasPerm(p.permission) : isAdmin())).map((p) => ({ id: p.id, label: p.label(), area: p.area ?? 'extensions' }));
  // in the order of the areas; within an area core pages first, as listed
  return ADMIN_AREAS.flatMap((a) => [...core, ...plugin].filter((p) => p.area === a));
}

/** The menu of the administration: a bar with the overview first and one
 * button per area; each button opens a panel with the pages of its area
 * (WAI-ARIA disclosure navigation: Escape closes and returns to the
 * button, the arrow keys move along the bar, leaving the menu closes it).
 * The page shows only what is chosen. */
function adminMenu(pages: { id: string; label: string; area: AdminArea }[], current: string): HTMLElement {
  const nav = h('nav', { class: 'ew-adminnav', 'aria-label': t('admin.title') });
  const tops: HTMLElement[] = [];
  const panels: { button: HTMLButtonElement; panel: HTMLElement }[] = [];
  const close = (except?: HTMLButtonElement) => {
    for (const x of panels) {
      if (x.button === except) continue;
      x.button.setAttribute('aria-expanded', 'false');
      x.panel.hidden = true;
    }
  };
  const items = ADMIN_AREAS.flatMap((a) => {
    const here = pages.filter((p) => p.area === a);
    if (!here.length) return [];
    // the overview is a page of its own: a link, the first item of the bar
    if (a === 'overview') {
      return here.map((p) => {
        const link = h('a', { href: `/app/admin/${p.id}`, class: 'ew-adminnav-top', 'aria-current': p.id === current ? 'page' : undefined }, p.label);
        tops.push(link);
        return h('li', null, link);
      });
    }
    const id = `ew-admin-area-${a}`;
    const isCurrent = here.some((p) => p.id === current);
    const button = h('button', { type: 'button', id: `${id}-button`, class: ['ew-adminnav-top', isCurrent && 'ew-adminnav-top--current'], 'aria-expanded': 'false', 'aria-controls': id },
      t(`admin.area.${a}`), isCurrent ? h('span', { class: 'sr-only' }, ` (${t('admin.current_area')})`) : null,
      h('span', { class: 'ew-adminnav-caret', 'aria-hidden': 'true' })) as HTMLButtonElement;
    const panel = h('div', { id, class: 'ew-adminnav-panel', hidden: true },
      h('ul', { 'aria-labelledby': button.id }, ...here.map((p) => h('li', null, h('a', { href: `/app/admin/${p.id}`, 'aria-current': p.id === current ? 'page' : undefined }, p.label)))));
    button.addEventListener('click', () => {
      const open = button.getAttribute('aria-expanded') !== 'true';
      close(button);
      button.setAttribute('aria-expanded', String(open));
      panel.hidden = !open;
    });
    panels.push({ button, panel });
    tops.push(button);
    return [h('li', { class: 'ew-adminnav-item' }, button, panel)];
  });
  nav.addEventListener('keydown', (ev) => {
    const at = tops.indexOf(document.activeElement as HTMLElement);
    if (ev.key === 'Escape') {
      const open = panels.find((x) => !x.panel.hidden);
      if (open) {
        ev.preventDefault();
        close();
        open.button.focus();
      } else if (nav.classList.contains('is-open')) {
        // narrow windows: Escape closes the bar too
        ev.preventDefault();
        nav.querySelector<HTMLButtonElement>('.ew-adminnav-toggle')?.click();
        nav.querySelector<HTMLButtonElement>('.ew-adminnav-toggle')?.focus();
      }
    } else if (at >= 0 && (ev.key === 'ArrowRight' || ev.key === 'ArrowLeft' || ev.key === 'Home' || ev.key === 'End')) {
      ev.preventDefault();
      const n = tops.length;
      const next = ev.key === 'Home' ? 0 : ev.key === 'End' ? n - 1 : (at + (ev.key === 'ArrowRight' ? 1 : -1) + n) % n;
      tops[next].focus();
    }
  });
  // following a link closes the menu at once (the new page is drawn after it loads)
  nav.addEventListener('click', (ev) => { if ((ev.target as Element).closest('.ew-adminnav-panel a')) close(); });
  // leaving the menu (focus or a click elsewhere) closes it
  nav.addEventListener('focusout', (ev) => { if (!nav.contains(ev.relatedTarget as Node | null)) close(); });
  const outside = (ev: MouseEvent) => {
    if (!nav.isConnected) { document.removeEventListener('click', outside); return; }
    if (!nav.contains(ev.target as Node)) close();
  };
  document.addEventListener('click', outside);
  // narrow windows: the bar itself is closed behind one button that names the page
  const bar = h('ul', { class: 'ew-adminnav-bar', id: 'ew-adminnav-bar' }, ...items);
  const here = pages.find((p) => p.id === current)?.label ?? '';
  const toggle = h('button', { type: 'button', class: 'ew-adminnav-toggle ew-btn ew-btn--secondary', 'aria-expanded': 'false', 'aria-controls': bar.id },
    h('span', { 'aria-hidden': 'true' }, '☰'), h('span', null, here ? `${t('admin.menu')}: ${here}` : t('admin.menu'))) as HTMLButtonElement;
  toggle.addEventListener('click', () => {
    const open = toggle.getAttribute('aria-expanded') !== 'true';
    toggle.setAttribute('aria-expanded', String(open));
    nav.classList.toggle('is-open', open);
    if (!open) close();
  });
  nav.append(toggle, bar, licenseSeal('ew-admin-seal', 48) ?? '');
  return nav;
}

const reload = () => navigate(location.pathname + location.search, { replace: true });

export async function adminView({ params, query, main }: RouteCtx): Promise<void> {
  setContext(0, [], []);
  if (!state.user) {
    navigate(`/app/login?next=${encodeURIComponent(location.pathname)}`, { replace: true });
    return;
  }
  // the placement became a tab of the templates (links and bookmarks keep working)
  if (params.section === 'placement') {
    navigate('/app/admin/templates?tab=placements', { replace: true });
    return;
  }
  // menus and carousels are elements, managed under Content → By type
  // (decision of the project owner, 01.12.2026; links and bookmarks keep working)
  const byType: Record<string, string> = { menus: 'core.menu', carousels: 'core.carousel' };
  if (params.section && byType[params.section]) {
    navigate(`/app/admin/elements?${new URLSearchParams({ type: byType[params.section] })}`, { replace: true });
    return;
  }
  const pages = adminSections();
  const section = params.section ?? pages[0]?.id ?? 'users';
  if (!pages.some((p) => p.id === section)) {
    mount(main, h('h1', null, t('error.forbidden')));
    return;
  }
  const panel = h('div');
  const notice = h('div');
  mount(main, h('div', { class: 'ew-admin' }, adminMenu(pages, section), h('div', { class: 'ew-admin-panel' }, notice, panel)));
  // problems with the license on every administration page (not on the license page itself)
  // and problems with the PostgreSQL version (end of support)
  void Promise.all([
    section === 'license' || section === 'overview' || !hasPerm('core.license.manage') ? null : api.get<LicenseStatus>('admin/license').catch(() => null),
    section === 'settings' || !hasPerm('core.system.manage') ? null : api.get<DatabaseStatus>('admin/database').catch(() => null),
  ]).then(([lic, db]) => {
    const items = [lic && (lic.level === 'warning' || lic.level === 'error') ? licenseNotice(lic) : null, db ? databaseNotice(db) : null].filter(Boolean) as HTMLElement[];
    if (items.length) mount(notice, ...items);
  });
  try {
    switch (section) {
      case 'overview': await overviewAdmin(panel); break;
      case 'users': await users(panel, query); break;
      case 'scim': await scimAdmin(panel); break;
      case 'userfields': await userFieldsAdmin(panel); break;
      case 'mfa': await mfaAdmin(panel); break;
      case 'groups': await groups(panel); break;
      case 'roles': await roles(panel); break;
      case 'permissions': await permissionsAdmin(panel, query); break;
      case 'plugins': await plugins(panel); break;
      case 'connections': await wikiConnectionsAdmin(panel); break;
      case 'updates': await updates(panel, false); break;
      case 'settings': await settings(panel); break;
      case 'mail': await mailAdmin(panel, query); break;
      case 'elements': await contentAdmin(panel, query); break;
      case 'webhooks': await webhooksAdmin(panel); break;
      case 'cache': await cacheAdmin(panel); break;
      case 'templates': await templatesAdmin(panel, query); break;
      case 'languages': await languagesAdmin(panel, query); break;
      case 'audit': await auditAdmin(panel, query); break;
      case 'watches': await watchesAdmin(panel); break;
      case 'keys': await keysAdmin(panel); break;
      case 'license': await licenseAdmin(panel); break;
      case 'import': await importAdmin(panel, query); break;
      case 'limits': await limitsAdmin(panel); break;
      case 'data': await dataAdmin(panel); break;
      case 'consent': await consentAdmin(panel); break;
      case 'privacy': await privacyAdmin(panel); break;
      case 'erasure': await privacyErasure(panel); break;
      case 'sites': await sitesAdmin(panel); break;
      case 'cluster': await clusterAdmin(panel); break;
      case 'maintenance': await maintenanceAdmin(panel); break;
      case 'demo': await demoAdmin(panel); break;
      case 'dashboard': await dashboardAdmin(panel); break;
      case 'website': websiteAdmin(panel); break;
      default: {
        const p = listAdminPages().find((x) => x.id === section);
        if (p) await p.render(panel);
        else mount(panel, h('h1', null, t('error.not_found')));
      }
    }
  } catch (e) {
    errorPage(panel, e);
  }
}

/** sharedEditable: users, groups and role definitions are shared by all
 * sites; on further sites only instance administrators change them (sites
 * with own accounts manage them themselves). */
function sharedEditable(): boolean {
  return state.site.site === 'main' || state.site.separate_accounts === true || isInstanceAdmin();
}

function sharedNotice(): HTMLElement | null {
  return sharedEditable() ? null : h('p', { class: 'ew-notice' }, t('sites.shared_notice'));
}

function table(caption: string, headers: string[], rows: HTMLElement[], emptyText: string): HTMLElement {
  return h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, caption),
    h('thead', null, h('tr', null, ...headers.map((x) => h('th', { scope: 'col' }, x)))),
    h('tbody', null, ...(rows.length ? rows : [h('tr', null, h('td', { colspan: String(headers.length) }, emptyText))])));
}

// ---------------------------------------------------------------- users

async function users(panel: HTMLElement, query: URLSearchParams): Promise<void> {
  const q = query.get('q') ?? '';
  const [list, gs, rs] = await Promise.all([api.get<User[]>(`admin/users${qs({ q })}`), api.get<Group[]>('groups'), api.get<Role[]>('roles')]);
  const search = textInput({ value: q, type: 'search' });
  const sf = h('form', { role: 'search', class: 'ew-inline-form', 'aria-label': t('admin.user_search') }, field(t('admin.user_search'), search, { inline: true }), button(t('search.submit'), () => undefined, { type: 'submit' }));
  sf.addEventListener('submit', (ev) => { ev.preventDefault(); navigate(`/app/admin/users${qs({ q: search.value })}`); });
  const name = (ids: number[], all: { id: number; name: string }[]) => ids.map((id) => all.find((x) => x.id === id)?.name ?? `#${id}`).join(', ');
  mount(panel, pageHeader(t('admin.users'), sharedEditable() ? button(t('admin.user_create'), () => userDialog(null, gs, rs), { variant: 'primary' }) : null,
    sharedEditable() ? button(t('invite.title'), () => inviteDialog(gs, rs, reload), { variant: 'secondary' }) : null), sharedNotice(), sf,
    table(t('admin.users'), [t('admin.handle'), t('profile.display_name'), t('admin.groups'), t('admin.roles'), t('admin.last_login'), t('common.status'), t('common.actions')],
      list.map((u) => h('tr', null,
        h('th', { scope: 'row' }, u.handle, u.alias ? h('span', { class: 'ew-muted' }, ` (${u.alias})`) : null, u.mfa ? h('span', { class: 'ew-badge ew-badge--ok' }, ' MFA') : null), h('td', null, personName(u.display_name, !u.disabled && hasPerm('core.people.view') ? u.id : null)), h('td', null, name(u.groups, gs)), h('td', null, name(u.roles, rs)),
        h('td', null, u.last_login_at ? fmtDate(u.last_login_at, state.lang) : '–'),
        h('td', null, u.provider === 'invite' ? h('span', { class: 'ew-badge ew-badge--info' }, t('invite.pending')) : u.disabled ? h('span', { class: 'ew-badge ew-badge--warn' }, t('admin.disabled')) : (u.locked_until && new Date(u.locked_until) > new Date() ? h('span', { class: 'ew-badge ew-badge--warn' }, t('admin.locked')) : h('span', { class: 'ew-badge ew-badge--ok' }, t('admin.active')))),
        h('td', { class: 'ew-actions' },
          button(t('common.edit'), async () => {
            try { userDialog(await api.get<User>(`admin/users/${u.id}`), gs, rs); } catch (e) { toast(errorText(e), 'error'); }
          }, { variant: 'link', ariaLabel: t('admin.edit_named', { name: u.handle }) }),
          sharedEditable() ? button(t('identity.admin_title'), () => void adminIdentityDialog(u.id, u.handle).catch((e) => toast(errorText(e), 'error')),
            { variant: 'link', ariaLabel: `${t('identity.admin_title')}: ${u.handle}` }) : null,
          button(t('profile.card_title'), async () => {
            try {
              openDialog(`${t('profile.card_title')}: ${u.display_name || u.handle}`, await profileCardForm(`admin/users/${u.id}/profile`, u.display_name || u.handle), [], { wide: true });
            } catch (e) { toast(errorText(e), 'error'); }
          }, { variant: 'link', ariaLabel: `${t('profile.card_title')}: ${u.handle}` }),
          u.id !== state.user?.id ? button(t('common.delete'), () => void deleteUserDialog(u, reload),
            { variant: 'link', ariaLabel: t('admin.delete_named', { name: u.handle }) }) : null,
          // the guided erasure: the person's data on every site, then the account (with a reason)
          u.id !== state.user?.id ? button(t('privacy.erase_person'), () => void eraseDialog({ id: u.id, name: u.handle }, null, reload).catch((e) => toast(errorText(e), 'error')),
            { variant: 'link', ariaLabel: t('privacy.erase_person_named', { name: u.handle }) }) : null))), t('admin.no_users')));
}

/** Asks before deleting a person. The rules they gave stay as they are
 * (the server fixes them at what they give now). */
async function deleteUserDialog(u: { id: number; handle: string }, reload: () => void): Promise<void> {
  if (!(await confirmDialog(t('admin.user_delete_confirm', { name: u.handle }), t('common.delete'), true))) return;
  try { await api.del(`admin/users/${u.id}`); toast(t('admin.deleted')); reload(); } catch (e) { toast(errorText(e), 'error'); }
}

function membership(label: string, all: { id: number; name: string }[], selected: number[]): { el: HTMLElement; get: () => number[] } {
  const boxes = all.map((x) => ({ id: x.id, cb: checkbox(x.name, selected.includes(x.id)) }));
  return { el: h('fieldset', null, h('legend', null, label), ...(boxes.length ? boxes.map((b) => b.cb.el) : [h('p', { class: 'ew-muted' }, '–')])), get: () => boxes.filter((b) => b.cb.input.checked).map((b) => b.id) };
}

function userDialog(u: User | null, gs: Group[], rs: Role[]): void {
  const username = textInput({ value: u?.username ?? '', required: true, autocomplete: 'off' });
  const display = textInput({ value: u?.display_name ?? '' });
  const alias = textInput({ value: u?.alias ?? '', autocomplete: 'off', maxlength: 64 });
  const email = textInput({ value: u?.email ?? '', type: 'email' });
  const pw = textInput({ type: 'password', autocomplete: 'new-password' });
  const g = membership(t('admin.groups'), gs, u?.groups ?? []);
  const r = membership(t('admin.roles'), rs, u?.roles ?? []);
  const disabled = checkbox(t('admin.disabled'), u?.disabled ?? false);
  const unlock = checkbox(t('admin.unlock'), false);
  const resetMFA = checkbox(t('admin.reset_mfa'), false, { help: t('admin.reset_mfa_help') });
  // the account's own upload quota (empty: from its roles or the default);
  // only administrators set it
  const quota = quotaInput(u?.upload_quota_mb);
  // parts of plugins (e.g. allowed networks)
  const extra = u ? listUserAdminFields().map((f) => f.render(u.id)) : [];
  const shared = sharedEditable();
  const fields = u && !shared
    ? [h('p', null, h('strong', null, u.handle), ' – ', u.display_name), sharedNotice(), r.el]
    : u
    ? [h('p', null, h('strong', null, u.handle)), field(t('profile.display_name'), display),
      field(t('alias.label'), alias, { help: u.alias_source ? t('alias.managed', { provider: u.alias_source }) : t('alias.help') }), field(t('profile.email'), email),
      u.provider === 'local' ? field(t('admin.new_password'), pw, { help: t('admin.new_password_help') }) : null, g.el, r.el, disabled.el, unlock.el,
      u.mfa ? resetMFA.el : null,
      field(t('quota.account'), quota, { help: `${u.upload ? `${quotaText(u.upload)} ` : ''}${t('quota.account_help')}` }), ...extra.map((x) => x.el)]
    : [field(t('auth.username'), username, { required: true }), field(t('profile.display_name'), display), field(t('profile.email'), email),
      field(t('auth.password'), pw, { required: true, help: t('profile.password_rules') }), g.el, r.el];
  formDialog(u ? t('admin.user_edit') : t('admin.user_create'), fields, t('common.save'), async () => {
    if (u && !shared) {
      await api.put(`admin/users/${u.id}`, { roles: r.get() });
    } else if (u) {
      if (alias.value.trim() !== (u.alias ?? '')) await api.put(`admin/users/${u.id}/alias`, { alias: alias.value.trim() });
      const q = quotaValue(quota);
      await api.put(`admin/users/${u.id}`, { display_name: display.value, email: email.value, groups: g.get(), roles: r.get(), disabled: disabled.input.checked, unlock: unlock.input.checked, password: pw.value || undefined, reset_mfa: resetMFA.input.checked,
        ...(isAdmin() && q !== (u.upload_quota_mb ?? null) ? { upload_quota_mb: q ?? -1 } : {}) });
      for (const x of extra) await x.save();
    } else {
      await api.post('admin/users', { username: username.value, password: pw.value, display_name: display.value, email: email.value, groups: g.get(), roles: r.get() });
    }
    toast(t('common.saved'));
    reload();
  }, { wide: true });
}

// ---------------------------------------------------------------- groups & roles

async function groups(panel: HTMLElement): Promise<void> {
  const [gs, rs] = await Promise.all([api.get<Group[]>('groups'), api.get<Role[]>('roles')]);
  const dialog = (g: Group | null) => {
    const name = textInput({ value: g?.name ?? '', required: true });
    const desc = textInput({ value: g?.description ?? '' });
    const r = membership(t('admin.roles'), rs, g?.roles ?? []);
    formDialog(g ? t('admin.group_edit') : t('admin.group_create'), [field(t('common.name'), name, { required: true }), field(t('common.description'), desc), r.el], t('common.save'), async () => {
      const body = { name: name.value, description: desc.value, roles: r.get() };
      if (g) await api.put(`admin/groups/${g.id}`, body);
      else await api.post('admin/groups', body);
      toast(t('common.saved'));
      reload();
    });
  };
  mount(panel, pageHeader(t('admin.groups'), sharedEditable() ? button(t('admin.group_create'), () => dialog(null), { variant: 'primary' }) : null), sharedNotice(), h('p', null, t('admin.groups_help')),
    table(t('admin.groups'), [t('common.name'), t('common.description'), t('admin.source'), t('admin.members'), t('admin.roles'), t('common.actions')],
      gs.map((g) => h('tr', null, h('th', { scope: 'row' }, groupName(g)), h('td', null, g.description), h('td', null, g.category_id ? t(`group.scope.${g.scope}`) : g.source ?? ''), h('td', null, String(g.members ?? '–')),
        h('td', null, (g.roles ?? []).map((id) => rs.find((r) => r.id === id)?.name ?? id).join(', ')),
        // a group of a category is managed in its category
        g.category_id ? h('td', { class: 'ew-actions' }, h('a', { href: `/c/${g.category_id}/settings?tab=groups`, 'aria-label': t('group.manage_in_category_named', { name: groupName(g) }) }, t('group.manage_in_category'))) : h('td', { class: 'ew-actions' },
          button(t('admin.show_members'), () => void membersDialog(g, reload), { variant: 'link', ariaLabel: t('admin.members_of', { name: g.name }) }),
          button(t('common.edit'), () => dialog(g), { variant: 'link', ariaLabel: t('admin.edit_named', { name: g.name }) }),
          button(t('common.delete'), async () => {
            if (!(await confirmDialog(t('admin.group_delete_confirm', { name: g.name }), t('common.delete'), true))) return;
            try { await api.del(`admin/groups/${g.id}`); reload(); } catch (e) { toast(errorText(e), 'error'); }
          }, { variant: 'link', ariaLabel: t('admin.delete_named', { name: g.name }) })))), t('admin.no_groups')));
}

/** Members of a group: add and remove single people (all sources; the
 * same guards as when editing a person apply on the server). */
async function membersDialog(g: { id: number; name: string }, reload: () => void): Promise<void> {
  let ids: number[], us: User[];
  try {
    [ids, us] = await Promise.all([api.get<number[]>(`admin/groups/${g.id}/members`), api.get<User[]>('admin/users?limit=500')]);
  } catch (e) { toast(errorText(e), 'error'); return; }
  const body = h('div');
  const status = h('p', { role: 'status', class: 'sr-only' });
  const name = (id: number) => us.find((u) => u.id === id)?.handle ?? `#${id}`;
  const draw = () => {
    const others = us.filter((u) => !ids.includes(u.id));
    const pick = select([{ value: '', label: t('admin.member_choose') }, ...others.map((u) => ({ value: String(u.id), label: u.handle }))], '');
    body.replaceChildren(
      ids.length ? h('ul', { class: 'ew-member-list' }, ...ids.map((id) => h('li', null, name(id), ' ',
        button(t('admin.member_remove'), async () => {
          try {
            await api.del(`admin/groups/${g.id}/members/${id}`);
            ids = ids.filter((x) => x !== id);
            status.textContent = t('admin.member_removed', { name: name(id) });
            draw();
            body.querySelector<HTMLElement>('select')?.focus();
          } catch (e) { toast(errorText(e), 'error'); }
        }, { variant: 'link', ariaLabel: t('admin.member_remove_named', { name: name(id) }) })))) : h('p', null, t('admin.no_members')),
      sharedEditable() ? h('form', {
        class: 'ew-form ew-inline-form',
        onsubmit: async (ev: Event) => {
          ev.preventDefault();
          const id = Number(pick.value);
          if (!id) return;
          try {
            await api.put(`admin/groups/${g.id}/members/${id}`, {});
            ids = [...ids, id];
            status.textContent = t('admin.member_added', { name: name(id) });
            draw();
            body.querySelector<HTMLElement>('select')?.focus();
          } catch (e) { toast(errorText(e), 'error'); }
        },
      }, field(t('admin.member_add'), pick), button(t('admin.member_add'), () => undefined, { type: 'submit', variant: 'secondary' })) : '');
  };
  draw();
  const d = openDialog(t('admin.members_of', { name: g.name }), h('div', null, body, status),
    [button(t('common.close'), () => { d.close(); reload(); }, { variant: 'primary' })]);
}

async function roles(panel: HTMLElement): Promise<void> {
  const [rs, cat, defs] = await Promise.all([api.get<Role[]>('roles'), loadCatalog(), api.get<{ authenticated: string[] }>('admin/permissions')]);
  const mine = isAdmin() ? null : (state.user?.permissions ?? []);
  const label = (k: string) => { const d = cat.permissions.find((x) => x.key === k); return d ? permLabel(d) : k; };
  const dialog = async (r: Role | null) => {
    const name = textInput({ value: r?.name ?? '', required: true });
    const desc = textInput({ value: r?.description ?? '' });
    const adm = checkbox(t('admin.is_admin'), r?.is_admin ?? false, { help: t('admin.is_admin_help') });
    if (!isAdmin()) adm.input.disabled = true;
    const perms = await globalEditor(r?.permissions ?? [], mine);
    const quota = quotaInput(r?.upload_quota_mb);
    const permBox = h('fieldset', null, h('legend', null, t('admin.role_permissions')), h('p', { class: 'ew-help' }, t('admin.role_permissions_help')), perms.el);
    const sync = () => { permBox.hidden = adm.input.checked; };
    adm.input.addEventListener('change', sync);
    sync();
    formDialog(r ? t('admin.role_edit') : t('admin.role_create'), [field(t('common.name'), name, { required: true }), field(t('common.description'), desc), adm.el, permBox,
      field(t('quota.role'), quota, { help: t('quota.role_help') })], t('common.save'), async () => {
      const body = { name: name.value, description: desc.value, is_admin: adm.input.checked, permissions: perms.value(), ...(isAdmin() ? { upload_quota_mb: quotaValue(quota) ?? -1 } : {}) };
      if (r) await api.put(`admin/roles/${r.id}`, body);
      else await api.post('admin/roles', body);
      toast(t('common.saved'));
      reload();
    });
  };
  const defaultsDialog = async () => {
    const ed = await globalEditor(defs.authenticated, mine);
    formDialog(t('admin.default_permissions'), [h('p', null, t('admin.default_permissions_help')), ed.el], t('common.save'), async () => {
      await api.put('admin/permissions/authenticated', { permissions: ed.value() });
      toast(t('common.saved'));
      reload();
    });
  };
  mount(panel, pageHeader(t('admin.roles'), sharedEditable() ? button(t('admin.role_create'), () => void dialog(null), { variant: 'primary' }) : null), sharedNotice(), h('p', null, t('admin.roles_help')),
    table(t('admin.roles'), [t('common.name'), t('common.description'), t('admin.role_permissions'), t('admin.members'), t('common.actions')],
      rs.map((r) => h('tr', null, h('th', { scope: 'row' }, r.name), h('td', null, r.description),
        h('td', null, r.is_admin ? h('strong', null, t('admin.is_admin')) : ((r.permissions ?? []).map(label).join(', ') || '–')), h('td', null, String(r.members ?? '–')),
        h('td', { class: 'ew-actions' },
          button(t('common.edit'), () => void dialog(r), { variant: 'link', ariaLabel: t('admin.edit_named', { name: r.name }) }),
          button(t('common.delete'), async () => {
            if (!(await confirmDialog(t('admin.role_delete_confirm', { name: r.name }), t('common.delete'), true))) return;
            try { await api.del(`admin/roles/${r.id}`); reload(); } catch (e) { toast(errorText(e), 'error'); }
          }, { variant: 'link', ariaLabel: t('admin.delete_named', { name: r.name }) })))), t('admin.no_roles')),
    h('section', { class: 'ew-panel', 'aria-labelledby': 'ew-defperm-h' }, h('h2', { id: 'ew-defperm-h' }, t('admin.default_permissions')),
      h('p', null, t('admin.default_permissions_help')),
      h('p', null, defs.authenticated.map(label).join(', ') || '–'),
      button(t('common.edit'), () => void defaultsDialog(), { variant: 'secondary', ariaLabel: `${t('common.edit')}: ${t('admin.default_permissions')}` })));
}

// ---------------------------------------------------------------- plugins

interface PluginInfo { id: string; name: string; version: string; description: string; author: string; kinds: string[]; extends: string[]; required: boolean; enabled: boolean; active: boolean; missing: string[]; dependents: string[] }
interface PluginsResponse {
  installed: PluginInfo[];
  catalog: { id: string; name: string; repo: string; ref?: string; description?: string }[];
  pending: { id: string; action: string; version: string }[];
  build: { running: boolean; ok: boolean; started_at: string | null; finished_at: string | null; log: string };
  can_build: boolean;
  build_unavailable: '' | 'lite' | 'toolchain';
  mode: 'source' | 'full' | 'lite';
  plugins_dir: string;
  restart_pending: boolean;
  auto_restart_on_drop: boolean;
  cluster: boolean;
  removable: string[];
  origins: Record<string, Origin>;
}

/** waitForRestart reloads the page once the server answers again after a restart. */
function waitForRestart(): void {
  let seenDown = false;
  const tick = async () => {
    try {
      const r = await fetch('/readyz', { cache: 'no-store' });
      if (r.ok && seenDown) { location.reload(); return; }
      if (!r.ok) seenDown = true;
    } catch { seenDown = true; }
    setTimeout(() => void tick(), 2000);
  };
  setTimeout(() => void tick(), 1000);
}

/** followBuild polls the build of a plugin change; it restarts automatically when it succeeded. */
function followBuild(reload: () => void): void {
  const tick = async () => {
    try {
      const d = await api.get<PluginsResponse>('admin/plugins');
      if (d.build.running) { setTimeout(() => void tick(), 3000); return; }
      if (!d.build.ok) { toast(t('plugins.build_failed'), 'error'); reload(); return; }
      toast(t('plugins.restarting'));
      waitForRestart();
    } catch { waitForRestart(); } // the server is already restarting
  };
  setTimeout(() => void tick(), 2000);
}

/** Makes a template the active one (the setting ui.template). */
async function useTemplate(id: string): Promise<void> {
  try {
    const s = await api.get<Settings>('admin/settings');
    await api.put('admin/settings', { ui: { ...s.config.ui, template: id } });
    toast(t('plugins.template_switched', { name: templateLabel(id) }));
    setTimeout(() => location.reload(), 600);
  } catch (e) { toast(errorText(e), 'error'); }
}


async function plugins(panel: HTMLElement): Promise<void> {
  const data = await api.get<PluginsResponse>('admin/plugins');
  const installedIds = new Set(data.installed.map((p) => p.id));
  const toggle = async (p: PluginInfo, on: boolean) => {
    try {
      const id = encodeURIComponent(p.id);
      // a factor of the sign-in: as which factor it is asked
      if (on && p.kinds.includes('mfa') && !(await askFactor(p.id))) return;
      if (on) await api.post(`admin/plugins/${id}/enable`);
      else await api.post(`admin/plugins/${id}/disable`);
      toast(t(on ? 'plugins.enabled_msg' : 'plugins.disabled_msg', { name: p.name }));
      setTimeout(() => location.reload(), 600); // reload frontend so plugin UI parts follow
    } catch (e) { toast(errorText(e), 'error'); }
  };
  const install = async (source: string, ref = '') => {
    try {
      const ok = await confirmInstall(source);
      if (!ok) return;
      const res = await api.post<{ id: string; version: string; upgrade: boolean; building: boolean }>('admin/plugins/install', { source, ref, accept_external: ok.acceptExternal });
      if (res.building) {
        toast(t(res.upgrade ? 'plugins.upgraded_building' : 'plugins.installed_building', { id: res.id, version: res.version }));
        followBuild(reload);
        reload();
        return;
      }
      toast(t(res.upgrade ? 'plugins.upgraded' : 'plugins.installed', { id: res.id, version: res.version }));
      reload();
    } catch (e) { toast(errorText(e), 'error'); }
  };
  const lite = data.build_unavailable === 'lite';
  const sources = isInstanceAdmin() ? await trustedSources(reload) : null;
  const credentials = isInstanceAdmin() ? await sourceCredentials(reload) : null;
  const sdk = isInstanceAdmin() ? await sdkPlugins() : null;
  const pkgInspect = isInstanceAdmin() ? packageInspect() : null;
  const pkgKeys = isInstanceAdmin() ? await packageKeys(async () => reload()) : null;
  const pkgRevocations = isInstanceAdmin() ? await packageRevocations(async () => reload()) : null;
  const pkgHandedIn = isInstanceAdmin() ? await packagesHandedIn(async () => reload()) : null;
  const pkgLeftovers = isInstanceAdmin() ? await packageLeftovers(async () => reload()) : null;
  const removable = new Set(data.removable);
  const src = textInput({ placeholder: 'github.com/owner/repo' });
  const ref = textInput({ placeholder: 'v1.0.0' });
  const inf = h('form', { class: 'ew-form ew-panel', novalidate: true }, h('h2', null, t('plugins.install_title')),
    lite ? h('p', { class: 'ew-notice ew-notice--info', id: 'ew-lite-hint' }, t('plugins.lite_hint')) : h('p', null, t('plugins.install_help')),
    h('fieldset', { class: 'ew-fieldset-plain', disabled: lite, 'aria-describedby': lite ? 'ew-lite-hint' : undefined },
      h('legend', { class: 'sr-only' }, t('plugins.install_title')),
      field(t('plugins.source'), src, { required: true, help: t('plugins.source_help') }), field(t('plugins.ref'), ref),
      h('div', { class: 'ew-form-actions' }, button(t('plugins.install'), () => undefined, { type: 'submit', variant: 'primary' }))));
  inf.addEventListener('submit', (ev) => { ev.preventDefault(); if (src.value.trim()) void install(src.value.trim(), ref.value.trim()); });
  const b = data.build;
  const autoDrop = checkbox(t('plugins.auto_restart_on_drop'), data.auto_restart_on_drop, { help: t('plugins.auto_restart_on_drop_help') });
  autoDrop.input.addEventListener('change', async () => {
    try { await api.put('admin/plugins/options', { auto_restart_on_drop: autoDrop.input.checked }); toast(t('common.saved')); } catch (e) { toast(errorText(e), 'error'); }
  });
  const restartBtn = () => button(t('plugins.restart'), async () => {
    if (!(await confirmDialog(t(data.cluster ? 'plugins.restart_confirm_cluster' : 'plugins.restart_confirm'), t('plugins.restart')))) return;
    try { await api.post('admin/restart'); toast(t('plugins.restarting')); waitForRestart(); } catch (e) { toast(errorText(e), 'error'); }
  }, { variant: data.restart_pending ? 'primary' : 'secondary' });
  const buildBox = h('section', { class: 'ew-panel', 'aria-labelledby': 'ew-build-h' }, h('h2', { id: 'ew-build-h' }, t('plugins.build_title')),
    data.can_build ? h('p', { class: 'ew-help' }, t(`plugins.mode.${data.mode}`), data.cluster && data.mode === 'full' ? ' ' + t('plugins.mode_cluster') : '') : null,
    data.restart_pending && !b.running ? h('p', { class: 'ew-notice ew-notice--warning', role: 'status' }, t('plugins.restart_pending')) : null,
    data.pending.length ? h('div', null, h('p', null, t('plugins.pending')), h('ul', null, ...data.pending.map((c) => h('li', null, `${t('plugins.action.' + c.action)}: ${c.id} ${c.version}`)))) : h('p', null, t('plugins.no_pending')),
    data.can_build
      ? h('div', { class: 'ew-actions' },
        button(t('plugins.build'), async () => { try { await api.post('admin/plugins/build'); toast(t('plugins.build_started')); setTimeout(reload, 1500); } catch (e) { toast(errorText(e), 'error'); } }, { variant: data.restart_pending ? 'secondary' : 'primary', disabled: b.running }),
        data.restart_pending || b.ok ? restartBtn() : null)
      : h('p', { class: 'ew-help' }, t(lite ? 'plugins.lite_hint' : 'plugins.cannot_build')),
    data.can_build ? h('div', null, autoDrop.el, h('p', { class: 'ew-help' }, t('plugins.drop_help', { dir: data.plugins_dir }))) : null,
    b.started_at ? h('p', { role: 'status' }, b.running ? t('plugins.build_running') : (b.ok ? t('plugins.build_ok') : t('plugins.build_failed'))) : null,
    b.log ? h('details', null, h('summary', null, t('plugins.build_log')), h('pre', { class: 'ew-code', tabindex: '0' }, b.log)) : null);
  mount(panel, pageHeader(t('admin.plugins')), h('p', null, t('plugins.help')),
    // grouped by the type of the plugin (first kind)
    ...KIND_ORDER.filter((k) => data.installed.some((p) => (p.kinds[0] ?? 'general') === k)).map((k) => h('section', { class: 'ew-section', 'aria-labelledby': `ew-pk-${k}` },
      h('h2', { id: `ew-pk-${k}` }, t(`plugins.group.${k}`)),
      table(t(`plugins.group.${k}`), [t('common.name'), t('plugins.version'), t('plugins.origin.column'), t('plugins.kinds'), t('plugins.extends'), t('common.status'), t('common.actions')],
      data.installed.filter((p) => (p.kinds[0] ?? 'general') === k).map((p) => h('tr', null,
        h('th', { scope: 'row' }, h('span', null, pluginName(p.id, p.name)), h('br'), h('code', null, p.id), h('p', { class: 'ew-help' }, p.description)),
        h('td', null, p.version), h('td', null, originBadge(data.origins?.[p.id]), originDetails(data.origins?.[p.id])), h('td', null, p.kinds.map((k) => t(`plugins.kind.${k}`)).join(', ')),
        h('td', null, p.extends.join(', ') || '–', p.missing.length ? h('p', { class: 'ew-field-error' }, t('plugins.missing', { ids: p.missing.join(', ') })) : null),
        h('td', null, p.required ? h('span', { class: 'ew-badge ew-badge--info' }, t('plugins.required')) : null, ' ',
          p.active ? h('span', { class: 'ew-badge ew-badge--ok' }, t('plugins.active')) : h('span', { class: 'ew-badge ew-badge--warn' }, p.enabled ? t('plugins.inactive_deps') : t('plugins.inactive')),
          p.kinds.includes('template') ? h('p', { class: 'ew-help' }, p.id === state.site.template
            ? h('strong', null, t('plugins.template_in_use')) : t('plugins.template_available')) : null),
        h('td', { class: 'ew-actions' },
          p.kinds.includes('template') && p.active && p.id !== state.site.template && listTemplates().some((x) => x.id === p.id)
            ? button(t('plugins.use_template'), () => void useTemplate(p.id), { variant: 'link', ariaLabel: `${t('plugins.use_template')}: ${pluginName(p.id, p.name)}` }) : null,
          p.required ? null : (p.enabled
            ? button(t('plugins.disable'), () => void toggle(p, false), { variant: 'link', ariaLabel: t('plugins.disable_named', { name: pluginName(p.id, p.name) }) })
            : button(t('plugins.enable'), () => void toggle(p, true), { variant: 'link', ariaLabel: t('plugins.enable_named', { name: pluginName(p.id, p.name) }) })),
          p.required || !removable.has(p.id) ? null : button(t('plugins.remove'), async () => {
            if (!(await confirmDialog(t('plugins.remove_confirm', { name: pluginName(p.id, p.name) }), t('plugins.remove'), true))) return;
            try {
              const res = await api.del<{ building?: boolean }>(`admin/plugins/${encodeURIComponent(p.id)}`);
              if (res?.building) { toast(t('plugins.removed_building')); followBuild(reload); } else toast(t('plugins.removed'));
              reload();
            } catch (e) { toast(errorText(e), 'error'); }
          }, { variant: 'link', ariaLabel: t('plugins.remove_named', { name: pluginName(p.id, p.name) }) })))), '–'))),
    sdk,
    pkgInspect,
    pkgHandedIn,
    pkgLeftovers,
    pkgKeys,
    pkgRevocations,
    buildBox,
    sources,
    credentials,
    data.catalog.length ? h('section', { class: 'ew-section', 'aria-labelledby': 'ew-cat-h' }, h('h2', { id: 'ew-cat-h' }, t('plugins.catalog')),
      table(t('plugins.catalog'), [t('common.name'), t('common.description'), t('plugins.source'), t('common.actions')],
        data.catalog.map((c) => h('tr', null, h('th', { scope: 'row' }, c.name, h('br'), h('code', null, c.id)), h('td', null, c.description ?? ''), h('td', null, c.repo),
          h('td', null, button(installedIds.has(c.id) ? t('plugins.upgrade') : t('plugins.install'), () => void install(c.id), { variant: 'link', ariaLabel: `${t('plugins.install')} ${c.name}`, disabled: lite })))), '–')) : null,
    inf);
}

// ---------------------------------------------------------------- updates

interface UpdateInfo { id: string; name: string; repo: string; current: string; latest?: string; tag?: string; url?: string; notes?: string; available: boolean; error?: string }

async function updates(panel: HTMLElement, force: boolean): Promise<void> {
  const rep = await api.get<{ checked_at: string | null; items: UpdateInfo[] }>(`admin/updates${force ? '?force=1' : ''}`);
  const check = button(t('updates.check'), async () => {
    check.disabled = true;
    try { await updates(panel, true); announceDone(); } catch (e) { toast(errorText(e), 'error'); check.disabled = false; }
  }, { variant: 'primary' });
  const announceDone = () => toast(t('updates.checked'));
  const update = async (it: UpdateInfo) => {
    if (!(await confirmDialog(t('updates.confirm', { name: it.name, version: it.latest ?? '' }), t('updates.update')))) return;
    try {
      try {
        await api.post(`admin/updates/${encodeURIComponent(it.id)}`);
      } catch (e) {
        // an external source: the warning is confirmed again for every update
        if (!isExternalRefusal(e)) throw e;
        if (!(await askExternal(it.repo))) return;
        await api.post(`admin/updates/${encodeURIComponent(it.id)}`, { accept_external: true });
      }
      toast(t('updates.installing', { name: it.name }));
      navigate('/app/admin/plugins');
    } catch (e) { toast(errorText(e), 'error'); }
  };
  const avail = rep.items.filter((i) => i.available).length;
  mount(panel, pageHeader(t('admin.updates'), check), h('p', null, t('updates.help')),
    h('p', { role: 'status' }, rep.checked_at ? t('updates.checked_at', { date: fmtDate(rep.checked_at, state.lang), count: avail }) : t('updates.never')),
    table(t('admin.updates'), [t('common.name'), t('updates.installed'), t('updates.latest'), t('common.status'), t('common.actions')],
      rep.items.map((it) => h('tr', null,
        h('th', { scope: 'row' }, it.name, h('br'), h('code', null, it.id === 'core' ? it.repo : it.id)),
        h('td', null, it.current), h('td', null, it.url ? h('a', { href: it.url, rel: 'external noopener', target: '_blank' }, it.latest ?? it.tag ?? '') : (it.latest ?? '–')),
        h('td', null, it.error ? h('span', { class: 'ew-badge ew-badge--warn' }, it.error)
          : it.available ? h('span', { class: 'ew-badge ew-badge--info' }, t('updates.available')) : h('span', { class: 'ew-badge ew-badge--ok' }, t('updates.current')),
          it.notes && it.available ? h('details', null, h('summary', null, t('updates.notes')), h('pre', { class: 'ew-code', tabindex: '0' }, it.notes)) : null),
        h('td', { class: 'ew-actions' }, it.available && it.id !== 'core' ? button(t('updates.update'), () => void update(it), { variant: 'primary', ariaLabel: t('updates.update_named', { name: it.name }) })
          : it.available ? h('a', { href: '/app/admin/overview' }, t('updates.core_hint')) : null))), t('updates.none')));
}

// ---------------------------------------------------------------- settings

interface Settings {
  config: {
    ui: { site_name: string; template: string; prerender: boolean; crawler_api_closed?: boolean; plain_emails?: boolean; preview_image: string; readable_urls: boolean; editor?: string; collaboration?: boolean; personal_placement?: boolean; custom_css?: boolean; editor_tools?: string[]; dashboard_home?: boolean; choice_checkboxes?: number; not_found_element?: number; forbidden_element?: number; readability?: { mode?: string; sentence_words?: number; word_letters?: number } };
    i18n: { default_language: string; languages: string[] };
    auth: { order: string[]; session_ttl: string; session_idle?: string; photo_visibility?: string; photo_visibility_max?: string; photo_visibility_fixed?: boolean; api_key_max_ttl: string; ssh_token_ttl: string; max_login_failures: number; lockout_duration: string; min_password_length: number };
    retention: { revisions_keep_days: number; revisions_keep_min: number; revisions_all_days: number; revisions_daily_days: number; revisions_weekly_days: number; trash_days: number; audit_days: number };
    media?: { viewer?: string; open_external?: boolean; token_ttl?: string; embed_allow?: string[] | null; form_allow?: string[] | null; image_allow?: string[] | null; image_allow_all?: boolean; image_widths?: number[] | null };
    lists?: { max_items?: number };
    people?: { email_visibility?: string; email_hide_allowed?: boolean; mention_display?: string };
    mode: string;
    server: { listen: string; base_url: string };
  };
  path: string;
  locked?: string[];
  nodes?: { node: string; file_sum: string; seen_at: string }[];
  nodes_differ?: boolean;
}

/** A warning when the nodes of the wiki have different fixed values
 * (config.yaml): they would behave differently. */
function nodesWarning(s: Settings): HTMLElement | null {
  if (!s.nodes_differ || !s.nodes) return null;
  return h('div', { class: 'ew-notice ew-notice--warning', role: 'note' }, h('p', null, t('settings.nodes_differ')),
    h('ul', null, ...s.nodes.map((n) => h('li', null, `${n.node}: `, h('code', null, n.file_sum.slice(0, 12))))));
}

async function settings(panel: HTMLElement): Promise<void> {
  const s = await api.get<Settings>('admin/settings');
  const c = s.config;
  const num = (v: number) => textInput({ type: 'number', value: String(v) });
  const siteName = textInput({ value: c.ui.site_name, required: true });
  const tpls = listTemplates().filter((x) => x.layout || x.extends);
  const tpl = select(tpls.map((x) => ({ value: x.id, label: `${templateLabel(x.id)} (${x.id})` })), c.ui.template);
  const prerender = checkbox(t('settings.prerender'), c.ui.prerender, { help: t('settings.prerender_help') });
  const crawlerAPI = checkbox(t('settings.crawler_api_closed'), !!c.ui.crawler_api_closed, { help: t('settings.crawler_api_closed_help') });
  // e-mail addresses in content: hidden from robots unless switched off
  const hideMails = checkbox(t('settings.hide_emails'), !c.ui.plain_emails, { help: t('settings.hide_emails_help') });
  const readable = checkbox(t('settings.readable_urls'), c.ui.readable_urls, { help: t('settings.readable_urls_help') });
  const editorSel = select([{ value: 'visual', label: t('editor.kind.visual') }, { value: 'simple', label: t('editor.kind.simple') }], c.ui.editor || 'visual');
  const collabBox = checkbox(t('settings.collaboration'), c.ui.collaboration !== false, { help: t('settings.collaboration_help') });
  // own pages for "not found" and "no permission": a box to switch on and the page
  const errPage = async (kind: 'not_found' | 'forbidden', id: number) => {
    const on = checkbox(t(`settings.${kind}_own`), id > 0, { help: t('settings.error_page_help') });
    const pick = await elementSelect({ selected: id });
    const box = h('fieldset', { class: 'ew-subfield' }, h('legend', null, t(`settings.${kind}_page`)), pick.el);
    const sync = () => { box.hidden = !on.input.checked; };
    on.input.addEventListener('change', sync);
    sync();
    return { el: h('div', null, on.el, box), value: () => (on.input.checked ? pick.value() : 0) };
  };
  const nfPage = await errPage('not_found', c.ui.not_found_element ?? 0);
  const fbPage = await errPage('forbidden', c.ui.forbidden_element ?? 0);
  // the dashboard as the start page is set under Appearance → Dashboard (decision 17)
  const dashHome = h('p', { class: 'ew-help' }, t('settings.dashboard_home_moved'), ' ', h('a', { href: '/app/admin/dashboard' }, t('admin.dashboard')));
  const personalBox = checkbox(t('settings.personal_placement'), !!c.ui.personal_placement, { help: t('settings.personal_placement_help') });
  const cssBox = checkbox(t('settings.custom_css'), !!c.ui.custom_css, { help: t('settings.custom_css_help') });
  const toolsField = editorToolsField(c.ui.editor_tools, { inherit: false });
  const sitePreview = previewImageInput(c.ui.preview_image ?? '', { label: t('settings.preview_image'), help: t('settings.preview_image_help') });
  const guestPath = textInput({ value: '/' });
  const guestView = h('div', null, button(t('settings.guest_view'), async () => {
    try {
      const r = await api.get<{ available: boolean; page?: { title: string; description: string; canonical: string; lang: string; html: string } }>(`prerender?path=${encodeURIComponent(guestPath.value || '/')}`);
      const p = r.page;
      openDialog(t('settings.guest_view'), p
        ? h('div', null,
          h('dl', { class: 'ew-dl' }, h('dt', null, t('settings.guest_title')), h('dd', null, p.title || state.site.name), h('dt', null, t('settings.guest_description')), h('dd', null, p.description || '–'),
            h('dt', null, t('settings.guest_canonical')), h('dd', null, p.canonical), h('dt', null, t('lang.label')), h('dd', null, langName(p.lang))),
          h('pre', { class: 'ew-code', tabindex: '0' }, p.html))
        : h('p', null, t('settings.guest_unavailable')), [], { wide: true });
    } catch (e) { toast(errorText(e), 'error'); }
  }));
  const defLang = select(c.i18n.languages.map((l) => ({ value: l, label: langName(l) })), c.i18n.default_language);
  const order = textInput({ value: c.auth.order.join(', ') });
  const sessionTTL = textInput({ value: c.auth.session_ttl });
  const sessionIdle = textInput({ value: c.auth.session_idle ?? '', placeholder: '12h' });
  const levels = () => ['nobody', 'users', 'public'].map((v) => ({ value: v, label: t(`photo.vis.${v}`) }));
  const photoDef = select(levels(), c.auth.photo_visibility || 'users');
  const photoMax = select(levels(), c.auth.photo_visibility_max || 'public');
  const photoFixed = checkbox(t('settings.photo_fixed'), !!c.auth.photo_visibility_fixed, { help: t('settings.photo_fixed_help') });
  const keyTTL = textInput({ value: c.auth.api_key_max_ttl });
  const sshTTL = textInput({ value: c.auth.ssh_token_ttl });
  const fails = num(c.auth.max_login_failures);
  const lockout = textInput({ value: c.auth.lockout_duration });
  const minPw = num(c.auth.min_password_length);
  const keepDays = num(c.retention.revisions_keep_days);
  const keepMin = num(c.retention.revisions_keep_min);
  // thinning of old versions (all / one per day / one per week, then one per month)
  const allDays = num(c.retention.revisions_all_days);
  const dailyDays = num(c.retention.revisions_daily_days);
  const weeklyDays = num(c.retention.revisions_weekly_days);
  const trashDays = num(c.retention.trash_days);
  const auditDays = num(c.retention.audit_days);
  const viewers = await api.get<MediaViewers>('/api/v1/media/viewers').catch(() => null);
  const mediaCfg = c.media ?? {};
  const viewer = select((viewers?.viewers ?? [{ id: 'internal', label: 'Browser', restrict: false }]).map((v) => ({ value: v.id, label: v.id === 'internal' ? t('settings.viewer_internal') : v.label })),
    mediaCfg.viewer || 'internal');
  const openExternal = checkbox(t('settings.open_external'), !!mediaCfg.open_external, { help: t('settings.open_external_help') });
  const syncExternal = () => {
    openExternal.input.disabled = viewer.value === 'internal';
    if (openExternal.input.disabled) openExternal.input.checked = false;
  };
  viewer.addEventListener('change', syncExternal);
  syncExternal();
  const tokenTTL = textInput({ value: mediaCfg.token_ttl ?? '', placeholder: '10h' });
  const embedAllow = textArea({ value: (mediaCfg.embed_allow ?? []).join('\n'), rows: 3 });
  embedAllow.placeholder = 'https://www.youtube-nocookie.com';
  const formAllow = textArea({ value: (mediaCfg.form_allow ?? []).join('\n'), rows: 3 });
  formAllow.placeholder = 'https://news.example.com';
  const imageAllow = textArea({ value: (mediaCfg.image_allow ?? []).join('\n'), rows: 3 });
  imageAllow.placeholder = 'https://images.example.com';
  const imageAllowAll = checkbox(t('settings.image_allow_all'), !!mediaCfg.image_allow_all, { help: t('settings.image_allow_all_help') });
  // widths of images in pages (srcset): empty the defaults, 0 off
  const imageWidths = textInput({ value: (mediaCfg.image_widths ?? []).join(', '), placeholder: '480, 960, 1600' });
  // people: who sees e-mail addresses, and whether a person may hide their own
  const mailVis = select(['users', 'permission', 'nobody'].map((v) => ({ value: v, label: t(`settings.email_vis_${v}`) })), c.people?.email_visibility || 'users');
  const mailHide = checkbox(t('settings.email_hide_allowed'), c.people?.email_hide_allowed !== false, { help: t('settings.email_hide_allowed_help') });
  // what readers who may not find a mentioned person see of "@name"
  const mentionShow = select(['masked', 'name'].map((v) => ({ value: v, label: t(`settings.mention_${v}`) })), c.people?.mention_display || 'masked');
  // the hint on long sentences and words while writing (off, offered, on for everybody)
  const rh = c.ui.readability ?? {};
  const rhMode = select(['off', 'offered', 'on'].map((v) => ({ value: v, label: t(`settings.readability_mode_${v}`) })), rh.mode || 'off');
  const rhWords = textInput({ type: 'number', value: String(rh.sentence_words || 20) });
  rhWords.min = '5';
  rhWords.max = '100';
  const rhLetters = textInput({ type: 'number', value: String(rh.word_letters || 22) });
  rhLetters.min = '8';
  rhLetters.max = '60';
  const choiceBoxes = textInput({ type: 'number', value: String(c.ui.choice_checkboxes || 0) });
  choiceBoxes.min = '0';
  choiceBoxes.max = '50';
  const listsMax = textInput({ type: 'number', value: String(c.lists?.max_items ?? 0) });
  listsMax.min = '0';
  listsMax.max = '10000';
  const alert = h('div', { class: 'ew-form-alert', role: 'alert' });
  const fs = (legend: string, ...kids: HTMLElement[]) => h('fieldset', null, h('legend', null, legend), ...kids);
  const form = h('form', { class: 'ew-form', novalidate: true }, alert,
    fs(t('settings.site'), field(t('settings.site_name'), siteName, { required: true }), field(t('settings.template'), tpl, { help: t('settings.template_help') }), dashHome, nfPage.el, fbPage.el,
      field(t('settings.default_language'), defLang, { help: t('settings.languages_help') }), prerender.el, crawlerAPI.el, hideMails.el, readable.el, field(t('settings.editor'), editorSel, { help: t('settings.editor_help') }), collabBox.el, toolsField.el, personalBox.el, cssBox.el, sitePreview.el, field(t('settings.guest_view_path'), guestPath, { help: t('settings.guest_view_help') }), guestView),
    fs(t('settings.auth'), field(t('settings.auth_order'), order, { help: t('settings.auth_order_help') }), field(t('settings.session_ttl'), sessionTTL, { help: t('settings.duration_help') }),
      field(t('settings.session_idle'), sessionIdle, { help: t('settings.session_idle_help') }),
      field(t('settings.api_key_max_ttl'), keyTTL), field(t('settings.ssh_token_ttl'), sshTTL), field(t('settings.max_login_failures'), fails), field(t('settings.lockout_duration'), lockout), field(t('settings.min_password_length'), minPw),
      field(t('settings.photo_default'), photoDef, { help: t('settings.photo_default_help') }), field(t('settings.photo_max'), photoMax, { help: t('settings.photo_max_help') }), photoFixed.el),
    fs(t('settings.media'), field(t('settings.viewer'), viewer, { help: t('settings.viewer_help') }), openExternal.el,
      field(t('settings.office_token_ttl'), tokenTTL, { help: t('settings.office_token_ttl_help') }),
      field(t('settings.embed_allow'), embedAllow, { help: t('settings.embed_allow_help') }),
      field(t('settings.form_allow'), formAllow, { help: t('settings.form_allow_help') }),
      field(t('settings.image_allow'), imageAllow, { help: t('settings.image_allow_help') }), imageAllowAll.el,
      field(t('settings.image_widths'), imageWidths, { help: t('settings.image_widths_help') })),
    fs(t('settings.readability'), h('p', { class: 'ew-help' }, t('settings.readability_help')), field(t('settings.readability_mode'), rhMode),
      field(t('settings.readability_sentence_words'), rhWords, { help: t('settings.readability_sentence_words_help') }),
      field(t('settings.readability_word_letters'), rhLetters, { help: t('settings.readability_word_letters_help') })),
    fs(t('settings.people'), field(t('settings.email_visibility'), mailVis, { help: t('settings.email_visibility_help') }), mailHide.el,
      field(t('settings.mention_display'), mentionShow, { help: t('settings.mention_display_help') }),
      field(t('settings.choice_checkboxes'), choiceBoxes, { help: t('settings.choice_checkboxes_help') })),
    fs(t('settings.lists'), field(t('settings.lists_max'), listsMax, { help: t('settings.lists_max_help') })),
    fs(t('settings.retention'), h('p', { class: 'ew-help' }, t('settings.retention_help')), field(t('settings.revisions_keep_days'), keepDays, { help: t('settings.zero_forever') }), field(t('settings.revisions_keep_min'), keepMin),
      h('p', { class: 'ew-help' }, t('settings.revisions_thin_help')), field(t('settings.revisions_all_days'), allDays), field(t('settings.revisions_daily_days'), dailyDays), field(t('settings.revisions_weekly_days'), weeklyDays),
      field(t('settings.trash_days'), trashDays, { help: t('settings.zero_never') }), field(t('settings.audit_days'), auditDays, { help: t('settings.zero_forever') }),
      retentionPreview()),
    h('div', { class: 'ew-form-actions' }, button(t('common.save'), () => undefined, { type: 'submit', variant: 'primary' }),
      button(t('settings.run_retention'), async () => {
        try { const r = await api.post<{ revisions: number; media_versions: number; trash: number; audit: number }>('admin/retention/run'); toast(t('settings.retention_done', r)); } catch (e) { toast(errorText(e), 'error'); }
      })));
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    alert.textContent = '';
    const thin = [allDays, dailyDays, weeklyDays].map((x) => Number(x.value));
    if (thin.some((x) => x !== 0) && !(thin[0] >= 1 && thin[0] <= thin[1] && thin[1] <= thin[2])) {
      alert.textContent = t('settings.revisions_thin_order');
      allDays.focus();
      return;
    }
    try {
      await api.put('admin/settings', {
        // each section complete: fields this form does not show are kept
        ui: { ...c.ui, choice_checkboxes: Math.max(0, Math.min(50, Math.trunc(Number(choiceBoxes.value) || 0))), not_found_element: nfPage.value(), forbidden_element: fbPage.value(), personal_placement: personalBox.input.checked, custom_css: cssBox.input.checked, editor_tools: toolsField.get(), site_name: siteName.value, template: tpl.value, prerender: prerender.input.checked, crawler_api_closed: crawlerAPI.input.checked, plain_emails: !hideMails.input.checked, readable_urls: readable.input.checked, preview_image: sitePreview.value(), editor: editorSel.value, collaboration: collabBox.input.checked,
          readability: { mode: rhMode.value, sentence_words: Number(rhWords.value) || 0, word_letters: Number(rhLetters.value) || 0 } },
        i18n: { default_language: defLang.value, languages: c.i18n.languages },
        auth: { ...c.auth, order: order.value.split(',').map((x) => x.trim()).filter(Boolean), session_ttl: sessionTTL.value, session_idle: sessionIdle.value.trim(),
          photo_visibility: photoDef.value, photo_visibility_max: photoMax.value, photo_visibility_fixed: photoFixed.input.checked, api_key_max_ttl: keyTTL.value, ssh_token_ttl: sshTTL.value, max_login_failures: Number(fails.value), lockout_duration: lockout.value, min_password_length: Number(minPw.value) },
        retention: { ...c.retention, revisions_keep_days: Number(keepDays.value), revisions_keep_min: Number(keepMin.value), revisions_all_days: thin[0], revisions_daily_days: thin[1], revisions_weekly_days: thin[2], trash_days: Number(trashDays.value), audit_days: Number(auditDays.value) },
        media: { ...c.media, viewer: viewer.value === 'internal' ? '' : viewer.value, open_external: openExternal.input.checked, token_ttl: tokenTTL.value.trim(), embed_allow: embedAllow.value.split(/\s+/).map((x) => x.trim()).filter(Boolean), form_allow: formAllow.value.split(/\s+/).map((x) => x.trim()).filter(Boolean),
          image_allow: imageAllow.value.split(/\s+/).map((x) => x.trim()).filter(Boolean), image_allow_all: imageAllowAll.input.checked,
          image_widths: imageWidths.value.split(/[\s,;]+/).filter(Boolean).map(Number) },
        lists: { ...c.lists, max_items: Number(listsMax.value) || 0 },
        people: { ...c.people, email_visibility: mailVis.value, email_hide_allowed: mailHide.input.checked, mention_display: mentionShow.value },
      });
      toast(t('settings.saved'));
      setTimeout(() => location.reload(), 800);
    } catch (e) { alert.textContent = errorText(e); }
  });
  const db = await api.get<DatabaseStatus>('admin/database').catch(() => null);
  mount(panel, pageHeader(t('admin.settings')), h('p', null, t('settings.file_note', { path: s.path })),
    nodesWarning(s), lockedNote(s.locked, s.path, 'ui', 'i18n', 'auth', 'retention', 'media', 'lists', 'people'),
    db ? databaseFacts(db) : null,
    h('dl', { class: 'ew-dl' }, h('dt', null, t('settings.mode')), h('dd', null, c.mode), h('dt', null, t('settings.listen')), h('dd', null, c.server.listen), h('dt', null, t('settings.base_url')), h('dd', null, c.server.base_url)),
    form, settingsTransfer(), h('div', { class: 'ew-panel' }, await loginPageAdmin()));
}

// ---------------------------------------------------------------- e-mail

interface MailConfig {
  enabled: boolean | null; transport: string; from: string; from_name: string; reply_to: string; allowed_from: string[] | null; subject_prefix: string; sendmail: string;
  concurrency: number; rate_per_minute: number; digest_hour: number; digest_weekday: number; digest_timezone: string;
  smtp: { host: string; port: number; security: string; username: string; password: string; skip_verify: boolean; helo_name: string; ca_cert?: string };
  bounce: { address: string; verp: boolean; imap_host: string; imap_port: number; imap_security: string; imap_username: string; imap_password: string; imap_folder: string; delete_processed: boolean; skip_verify: boolean; ca_cert?: string };
  inbound?: { address: string; authserv_id: string; imap_host: string; imap_port: number; imap_security: string; imap_username: string; imap_password: string; imap_folder: string; delete_processed: boolean; skip_verify: boolean; ca_cert?: string };
}
interface MailStatus { enabled: boolean; transport: string; from: string; counts: Record<string, number>; recipients: Record<string, number>; oldest_pending: string | null; bounces: boolean; problem?: string }
interface MailRecipient { id: number; addr: string; kind: string; status: string; attempts: number; last_code: number; last_error: string; next_attempt_at: string; sent_at: string | null; failed_at: string | null; bounced: boolean }
interface OutboxEntry {
  id: number; status: string; from: string; to: string[]; cc: string[]; subject: string; body: string; source: string; ref: string; attempts: number; last_error: string;
  created_at: string; sent_at: string | null; next_attempt_at: string; owner: string | null; pending: number; delivered: number; failed: number; recipients?: MailRecipient[];
}

const mailBadge = (x: string) => h('span', { class: ['ew-badge', x === 'sent' ? 'ew-badge--ok' : x === 'failed' || x === 'held' || x === 'partial' ? 'ew-badge--warn' : 'ew-badge--info'] }, t(`mail.status.${x}`));

async function mailMessageDialog(id: number, reload: () => void): Promise<void> {
  const o = await api.get<OutboxEntry>(`admin/mail/outbox/${id}`);
  const d = openDialog(o.subject, h('div', null,
    h('dl', { class: 'ew-dl' }, h('dt', null, t('mail.from')), h('dd', null, o.from), h('dt', null, t('common.status')), h('dd', null, mailBadge(o.status)),
      h('dt', null, t('mail.source')), h('dd', null, `${o.source} ${o.ref}`), h('dt', null, t('mail.owner')), h('dd', null, o.owner ?? '–'),
      h('dt', null, t('mail.created')), h('dd', null, fmtDate(o.created_at, state.lang))),
    table(t('mail.recipients'), [t('mail.to'), t('common.status'), t('mail.attempts_col'), t('mail.last_answer')],
      (o.recipients ?? []).map((r) => h('tr', null, h('th', { scope: 'row' }, r.addr, r.kind === 'cc' ? ' (Cc)' : ''),
        h('td', null, h('span', { class: ['ew-badge', r.status === 'sent' ? 'ew-badge--ok' : r.status === 'failed' ? 'ew-badge--warn' : 'ew-badge--info'] }, t(`mail.rstatus.${r.status}`)),
          r.bounced ? ` (${t('mail.bounced')})` : ''),
        h('td', null, String(r.attempts), r.status === 'pending' ? h('div', { class: 'ew-help' }, t('mail.next_try', { date: fmtDate(r.next_attempt_at, state.lang) })) : null),
        h('td', null, r.last_code ? `${r.last_code} ` : '', r.last_error || (r.sent_at ? fmtDate(r.sent_at, state.lang) : '–')))), '–'),
    h('h3', null, t('mail.body')), h('pre', { class: 'ew-code ew-mail-body', tabindex: '0' }, o.body)), [
    o.failed > 0 || o.status === 'held' || o.pending > 0 ? button(t('mail.retry'), async () => {
      try { await api.post(`admin/mail/outbox/${o.id}/retry`); toast(t('mail.requeued')); d.close(); reload(); } catch (e) { toast(errorText(e), 'error'); }
    }, { variant: 'primary' }) : null,
  ], { wide: true });
}

/** The signer of outgoing e-mail: the S/MIME plugin of the wiki or an SDK plugin (manifest mail_signer). */
interface MailSignerView { plugin: string; send_unsigned: boolean; plugins: string[]; available: boolean }

/** signerForm chooses the signer of outgoing e-mail; saving needs a fresh sign-in. */
function signerForm(v: MailSignerView, reload: () => void): HTMLElement {
  const choice = select([{ value: '', label: t('mail.signer_smime') }, ...v.plugins.map((p) => ({ value: p, label: p })),
    ...(v.plugin && !v.plugins.includes(v.plugin) ? [{ value: v.plugin, label: t('mail.signer_missing', { plugin: v.plugin }) }] : [])], v.plugin);
  const unsigned = checkbox(t('mail.signer_unsigned'), v.send_unsigned, { help: t('mail.signer_unsigned_help') });
  const alert = h('div', { class: 'ew-form-alert', role: 'alert' });
  const form = h('form', { class: 'ew-form', novalidate: true, 'aria-labelledby': 'ew-signer-h' },
    h('h2', { id: 'ew-signer-h' }, t('mail.signer')), h('p', { class: 'ew-help' }, t('mail.signer_help')),
    v.available ? null : h('p', { class: 'ew-notice ew-notice--warning' }, t('mail.signer_unavailable', { plugin: v.plugin })), alert,
    field(t('mail.signer_choice'), choice), unsigned.el,
    h('div', { class: 'ew-form-actions' }, button(t('mail.signer_save'), () => undefined, { type: 'submit' })));
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    alert.textContent = '';
    try {
      await api.put('admin/mail/signer', { plugin: choice.value, send_unsigned: unsigned.input.checked });
      toast(t('settings.saved'));
      reload();
    } catch (e) { alert.textContent = errorText(e); }
  });
  return form;
}

async function mailAdmin(panel: HTMLElement, query: URLSearchParams): Promise<void> {
  const filter = query.get('status') ?? '';
  const q = query.get('q') ?? '';
  const [cfg, st, outbox, jobs] = await Promise.all([
    api.get<{ config: { mail: MailConfig }; path: string; locked?: string[] }>('admin/settings'), api.get<MailStatus>('admin/mail'),
    api.get<OutboxEntry[]>(`admin/mail/outbox${qs({ status: filter, q, limit: 100 })}`), api.get<string[]>('admin/jobs')]);
  const signer = await api.get<MailSignerView>('admin/mail/signer');
  // the limits of sending belong to the instance: shown on the main site only
  const limits = state.site.site === 'main' || isInstanceAdmin() ? await api.get<MailLimit[]>('admin/mail/limits').catch(() => null) : null;
  const m = cfg.config.mail;
  const enabled = checkbox(t('mail.enabled'), m.enabled !== false, { help: t('mail.enabled_help') });
  const transport = select(['auto', 'smtp', 'sendmail', 'log', 'none'].map((x) => ({ value: x, label: t(`mail.transport.${x}`) })), m.transport || 'auto');
  const from = textInput({ value: m.from, type: 'email', placeholder: 'wiki@example.com' });
  const fromName = textInput({ value: m.from_name });
  const replyTo = textInput({ value: m.reply_to, type: 'email' });
  const prefix = textInput({ value: m.subject_prefix, placeholder: '[Wiki]' });
  const allowed = textArea({ value: (m.allowed_from ?? []).join('\n'), rows: 3 });
  const conc = textInput({ value: m.concurrency ? String(m.concurrency) : '', type: 'number', placeholder: '4' });
  const rate = textInput({ value: m.rate_per_minute ? String(m.rate_per_minute) : '', type: 'number', placeholder: '0' });
  const host = textInput({ value: m.smtp.host, placeholder: 'smtp.example.com' });
  const port = textInput({ value: m.smtp.port ? String(m.smtp.port) : '', type: 'number', placeholder: '587' });
  const security = select(['starttls', 'tls', 'none'].map((x) => ({ value: x, label: t(`mail.security.${x}`) })), m.smtp.security || 'starttls');
  const user = textInput({ value: m.smtp.username, autocomplete: 'off' });
  const pw = textInput({ value: m.smtp.password, type: 'password', autocomplete: 'new-password' });
  const skip = checkbox(t('mail.skip_verify'), m.smtp.skip_verify, { help: t('mail.skip_verify_help') });
  const ca = textArea({ value: m.smtp.ca_cert ?? '', rows: 3 });
  const helo = textInput({ value: m.smtp.helo_name });
  const sendmail = textInput({ value: m.sendmail, placeholder: '/usr/sbin/sendmail' });
  const b = m.bounce ?? { address: '', verp: false, imap_host: '', imap_port: 0, imap_security: 'tls', imap_username: '', imap_password: '', imap_folder: '', delete_processed: false, skip_verify: false };
  const bAddr = textInput({ value: b.address, type: 'email', placeholder: 'bounces@example.com' });
  const bVerp = checkbox(t('mail.bounce_verp'), b.verp, { help: t('mail.bounce_verp_help') });
  const bHost = textInput({ value: b.imap_host, placeholder: 'imap.example.com' });
  const bPort = textInput({ value: b.imap_port ? String(b.imap_port) : '', type: 'number', placeholder: '993' });
  const bSec = select(['tls', 'starttls', 'none'].map((x) => ({ value: x, label: t(`mail.security.${x}`) })), b.imap_security || 'tls');
  const bUser = textInput({ value: b.imap_username, autocomplete: 'off' });
  const bPw = textInput({ value: b.imap_password, type: 'password', autocomplete: 'new-password' });
  const bFolder = textInput({ value: b.imap_folder, placeholder: 'INBOX' });
  const bDel = checkbox(t('mail.bounce_delete'), b.delete_processed);
  // the mailbox of e-mail to extensions (inbound_mail of SDK plugins)
  const i = m.inbound ?? { address: '', authserv_id: '', imap_host: '', imap_port: 0, imap_security: 'tls', imap_username: '', imap_password: '', imap_folder: '', delete_processed: false, skip_verify: false };
  const iAddr = textInput({ value: i.address, type: 'email', placeholder: 'wiki@example.com' });
  const iAuth = textInput({ value: i.authserv_id, placeholder: 'mx.example.com' });
  const iHost = textInput({ value: i.imap_host, placeholder: 'imap.example.com' });
  const iPort = textInput({ value: i.imap_port ? String(i.imap_port) : '', type: 'number', placeholder: '993' });
  const iSec = select(['tls', 'starttls', 'none'].map((x) => ({ value: x, label: t(`mail.security.${x}`) })), i.imap_security || 'tls');
  const iUser = textInput({ value: i.imap_username, autocomplete: 'off' });
  const iPw = textInput({ value: i.imap_password, type: 'password', autocomplete: 'new-password' });
  const iFolder = textInput({ value: i.imap_folder, placeholder: 'INBOX' });
  const iDel = checkbox(t('mail.bounce_delete'), i.delete_processed);
  const dHour = select(Array.from({ length: 24 }, (_, i) => ({ value: String(i), label: `${String(i).padStart(2, '0')}:00` })), String(m.digest_hour ?? 7));
  const dDay = select([1, 2, 3, 4, 5, 6, 0].map((d) => ({ value: String(d), label: new Date(2024, 0, 7 + d).toLocaleDateString(state.lang, { weekday: 'long' }) })), String(m.digest_weekday ?? 1));
  const dTZ = textInput({ value: m.digest_timezone ?? '', placeholder: Intl.DateTimeFormat().resolvedOptions().timeZone });
  const alert = h('div', { class: 'ew-form-alert', role: 'alert' });
  const fs = (legend: string, ...kids: (HTMLElement | null)[]) => h('fieldset', null, h('legend', null, legend), ...kids);
  const form = h('form', { class: 'ew-form', novalidate: true }, alert,
    fs(t('mail.sender'), enabled.el, field(t('mail.transport'), transport, { help: t('mail.transport_help') }), field(t('mail.from'), from, { help: t('mail.from_help') }),
      field(t('mail.from_name'), fromName), field(t('mail.reply_to'), replyTo), field(t('mail.subject_prefix'), prefix),
      field(t('mail.allowed_from'), allowed, { help: t('mail.allowed_from_help') })),
    fs(t('mail.smtp'), field(t('mail.host'), host), field(t('mail.port'), port, { help: t('mail.port_help') }), field(t('mail.security'), security),
      field(t('mail.username'), user), field(t('mail.password'), pw, { help: t('mail.password_help') }), field(t('mail.helo'), helo), field(t('mail.ca_cert'), ca, { help: t('mail.ca_cert_help') }), skip.el,
      field(t('mail.concurrency'), conc, { help: t('mail.concurrency_help') }), field(t('mail.rate'), rate, { help: t('mail.rate_help') })),
    fs(t('mail.sendmail'), field(t('mail.sendmail_path'), sendmail, { help: t('mail.sendmail_help') })),
    fs(t('mail.bounce'), h('p', { class: 'ew-help' }, t('mail.bounce_help')), field(t('mail.bounce_address'), bAddr), bVerp.el,
      field(t('mail.imap_host'), bHost), field(t('mail.port'), bPort), field(t('mail.security'), bSec), field(t('mail.username'), bUser),
      field(t('mail.password'), bPw), field(t('mail.imap_folder'), bFolder), bDel.el),
    fs(t('mail.inbound'), h('p', { class: 'ew-help' }, t('mail.inbound_help')), field(t('mail.inbound_address'), iAddr, { help: t('mail.inbound_address_help') }),
      field(t('mail.inbound_authserv'), iAuth, { help: t('mail.inbound_authserv_help') }),
      field(t('mail.imap_host'), iHost), field(t('mail.port'), iPort), field(t('mail.security'), iSec), field(t('mail.username'), iUser),
      field(t('mail.password'), iPw), field(t('mail.imap_folder'), iFolder), iDel.el),
    fs(t('mail.digest'), h('p', { class: 'ew-help' }, t('mail.digest_help')), field(t('mail.digest_hour'), dHour), field(t('mail.digest_weekday'), dDay),
      field(t('mail.digest_timezone'), dTZ, { help: t('mail.digest_timezone_help') })),
    h('div', { class: 'ew-form-actions' }, button(t('common.save'), () => undefined, { type: 'submit', variant: 'primary' })));
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    alert.textContent = '';
    try {
      await api.put('admin/settings', { mail: {
        enabled: enabled.input.checked ? null : false,
        transport: transport.value, from: from.value.trim(), from_name: fromName.value.trim(), reply_to: replyTo.value.trim(), subject_prefix: prefix.value.trim(),
        allowed_from: allowed.value.split(/[\n,;]/).map((x) => x.trim()).filter(Boolean), sendmail: sendmail.value.trim(),
        concurrency: Number(conc.value) || 0, rate_per_minute: Number(rate.value) || 0,
        digest_hour: Number(dHour.value), digest_weekday: Number(dDay.value), digest_timezone: dTZ.value.trim(),
        smtp: { host: host.value.trim(), port: Number(port.value) || 0, security: security.value, username: user.value.trim(), password: pw.value, skip_verify: skip.input.checked, helo_name: helo.value.trim(), ca_cert: ca.value.trim() },
        bounce: { address: bAddr.value.trim(), verp: bVerp.input.checked, imap_host: bHost.value.trim(), imap_port: Number(bPort.value) || 0, imap_security: bSec.value,
          imap_username: bUser.value.trim(), imap_password: bPw.value, imap_folder: bFolder.value.trim(), delete_processed: bDel.input.checked, skip_verify: b.skip_verify, ca_cert: b.ca_cert },
        inbound: { address: iAddr.value.trim(), authserv_id: iAuth.value.trim(), imap_host: iHost.value.trim(), imap_port: Number(iPort.value) || 0, imap_security: iSec.value,
          imap_username: iUser.value.trim(), imap_password: iPw.value, imap_folder: iFolder.value.trim(), delete_processed: iDel.input.checked, skip_verify: i.skip_verify, ca_cert: i.ca_cert },
      } });
      toast(t('settings.saved'));
      reload();
    } catch (e) { alert.textContent = errorText(e); }
  });
  const testTo = textInput({ type: 'email', value: state.user?.email ?? '', autocomplete: 'email' });
  const testForm = h('form', { class: 'ew-inline-form', novalidate: true, 'aria-label': t('mail.test') }, field(t('mail.test_to'), testTo, { inline: true }),
    button(t('mail.test_send'), () => undefined, { type: 'submit' }));
  testForm.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try { await api.post('admin/mail/test', { to: testTo.value.trim() }); toast(t('mail.test_sent', { to: testTo.value })); } catch (e) { toast(errorText(e), 'error'); }
  });
  const statusSel = select(['', 'queued', 'held', 'partial', 'failed', 'sent'].map((x) => ({ value: x, label: x ? t(`mail.status.${x}`) : t('mail.status.all') })), filter);
  const search = textInput({ value: q, type: 'search' });
  const filterForm = h('form', { class: 'ew-inline-form', role: 'search', 'aria-label': t('mail.filter') }, field(t('mail.filter'), statusSel, { inline: true }),
    field(t('mail.search'), search, { inline: true }), button(t('search.submit'), () => undefined, { type: 'submit' }));
  filterForm.addEventListener('submit', (ev) => { ev.preventDefault(); navigate(`/app/admin/mail${qs({ status: statusSel.value, q: search.value })}`); });
  statusSel.addEventListener('change', () => navigate(`/app/admin/mail${qs({ status: statusSel.value, q: search.value })}`));
  const runJob = async (name: string) => {
    try { await api.post(`admin/jobs/${encodeURIComponent(name)}/run`); toast(t('mail.job_done', { name })); reload(); } catch (e) { toast(errorText(e), 'error'); }
  };
  const old = st.oldest_pending ? (Date.now() - new Date(st.oldest_pending).getTime()) / 3600000 : 0;
  mount(panel, pageHeader(t('admin.mail')), h('p', null, t('mail.help')), lockedNote(cfg.locked, cfg.path, 'mail'),
    h('div', { class: ['ew-notice', st.problem ? 'ew-notice--warning' : 'ew-notice--success'], role: 'status' },
      !st.enabled ? t('mail.disabled') : st.transport ? t('mail.active', { transport: t(`mail.transport.${st.transport}`) }) : t('mail.inactive'),
      st.problem ? h('p', null, st.problem) : null,
      old > 24 ? h('p', null, t('mail.old_pending', { hours: Math.round(old) })) : null),
    h('dl', { class: 'ew-dl' },
      ...['pending', 'sent', 'failed'].flatMap((k) => [h('dt', null, t(`mail.rcount.${k}`)), h('dd', null, String(st.recipients[k] ?? 0))]),
      h('dt', null, t('mail.held_messages')), h('dd', null, String(st.counts.held ?? 0)),
      h('dt', null, t('mail.bounce')), h('dd', null, st.bounces ? t('mail.bounce_on') : t('mail.bounce_off'))),
    testForm, signerForm(signer, reload), limits ? mailLimitsSection(limits, reload) : null, form,
    h('section', { class: 'ew-section', 'aria-labelledby': 'ew-ob-h' }, h('h2', { id: 'ew-ob-h' }, t('mail.outbox')),
      filterForm, h('div', { class: 'ew-actions' }, button(t('mail.send_now'), () => void runJob('mail')), st.bounces ? button(t('mail.bounces_now'), () => void runJob('mail.bounces')) : null,
        m.inbound?.imap_host ? button(t('mail.inbound_now'), () => void runJob('plugin.mail.fetch')) : null),
      table(t('mail.outbox'), [t('mail.subject'), t('mail.to'), t('common.status'), t('mail.created'), t('common.actions')],
        outbox.map((o) => h('tr', null,
          h('th', { scope: 'row' }, button(o.subject, () => void mailMessageDialog(o.id, reload).catch((e) => toast(errorText(e), 'error')), { variant: 'link' })),
          h('td', null, [...o.to, ...o.cc].slice(0, 3).join(', '), o.to.length + o.cc.length > 3 ? ` +${o.to.length + o.cc.length - 3}` : ''),
          h('td', null, mailBadge(o.status), h('div', { class: 'ew-help' }, t('mail.counts', { sent: o.delivered, pending: o.pending, failed: o.failed })),
            o.last_error && o.status !== 'sent' ? h('p', { class: 'ew-help' }, o.last_error) : null),
          h('td', null, fmtDate(o.sent_at ?? o.created_at, state.lang)),
          h('td', { class: 'ew-actions' },
            o.failed > 0 || o.status === 'held' || o.pending > 0 ? button(t('mail.retry'), async () => {
              try { await api.post(`admin/mail/outbox/${o.id}/retry`); toast(t('mail.requeued')); reload(); } catch (e) { toast(errorText(e), 'error'); }
            }, { variant: 'link', ariaLabel: `${t('mail.retry')}: ${o.subject}` }) : null,
            button(t('common.delete'), async () => {
              if (!(await confirmDialog(t('mail.delete_confirm'), t('common.delete'), true))) return;
              try { await api.del(`admin/mail/outbox/${o.id}`); reload(); } catch (e) { toast(errorText(e), 'error'); }
            }, { variant: 'link', ariaLabel: `${t('common.delete')}: ${o.subject}` })))), t('mail.empty'))),
    h('section', { class: 'ew-section', 'aria-labelledby': 'ew-jobs-h' }, h('h2', { id: 'ew-jobs-h' }, t('jobs.title')), h('p', { class: 'ew-help' }, t('jobs.help')),
      h('ul', { class: 'ew-list' }, ...jobs.map((j) => h('li', null, h('code', null, j), ' ',
        button(t('jobs.run'), () => void runJob(j), { variant: 'link', ariaLabel: `${t('jobs.run')}: ${j}` }))))));
}

// ---------------------------------------------------------------- languages

// ---------------------------------------------------------------- audit

// ---------------------------------------------------------------- guest cache

interface CacheStatus { enabled: boolean; ttl_seconds: number; entries: number; pages: number; bytes: number; max_entries: number; max_bytes: number; hits: number; misses: number; hit_rate: number; stores: number; clears: number; generation: number }

async function cacheAdmin(panel: HTMLElement): Promise<void> {
  const [st, s] = await Promise.all([api.get<CacheStatus>('admin/cache'), api.get<Settings>('admin/settings')]);
  const c = (s.config as unknown as { cache: { enabled: boolean; ttl_seconds: number; max_entries: number; max_mb: number } }).cache;
  const enabled = checkbox(t('cache.enabled'), c.enabled, { help: t('cache.enabled_help') });
  const ttl = textInput({ type: 'number', value: String(c.ttl_seconds) });
  const maxE = textInput({ type: 'number', value: String(c.max_entries) });
  const maxMB = textInput({ type: 'number', value: String(c.max_mb) });
  const alert = h('div', { class: 'ew-form-alert', role: 'alert' });
  const form = h('form', { class: 'ew-form', novalidate: true }, alert, enabled.el,
    field(t('cache.ttl'), ttl, { help: t('cache.ttl_help') }), field(t('cache.max_entries'), maxE), field(t('cache.max_mb'), maxMB),
    h('div', { class: 'ew-form-actions' }, button(t('common.save'), () => undefined, { type: 'submit', variant: 'primary' })));
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    alert.textContent = '';
    try {
      await api.put('admin/settings', { cache: { enabled: enabled.input.checked, ttl_seconds: Number(ttl.value) || 0, max_entries: Number(maxE.value) || 0, max_mb: Number(maxMB.value) || 0 } });
      toast(t('common.saved'));
      reload();
    } catch (e) { alert.textContent = errorText(e); }
  });
  const mb = (n: number) => `${(n / 1048576).toFixed(1)} MB`;
  const rows: [string, string][] = [
    [t('cache.state'), st.enabled ? t('cache.on') : t('cache.off')], [t('cache.entries'), `${st.entries} / ${st.max_entries || '∞'}`],
    [t('cache.pages'), String(st.pages)], [t('cache.size'), `${mb(st.bytes)} / ${st.max_bytes ? mb(st.max_bytes) : '∞'}`],
    [t('cache.hit_rate'), `${Math.round(st.hit_rate * 100)} % (${st.hits} / ${st.hits + st.misses})`], [t('cache.clears'), String(st.clears)],
  ];
  mount(panel, pageHeader(t('admin.cache')),
    h('p', null, t('cache.help')),
    h('section', { class: 'ew-section', 'aria-labelledby': 'ew-cs-h' }, h('h2', { id: 'ew-cs-h' }, t('cache.status')),
      h('dl', { class: 'ew-facts' }, ...rows.flatMap(([k, v]) => [h('dt', null, k), h('dd', null, v)])),
      h('p', { class: 'ew-help' }, t('cache.per_process')),
      h('div', { class: 'ew-actions' }, button(t('cache.clear'), async () => {
        try { await api.del('admin/cache'); toast(t('cache.cleared')); reload(); } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'secondary' }), button(t('cache.refresh'), () => reload(), { variant: 'subtle' }))),
    h('section', { class: 'ew-section', 'aria-labelledby': 'ew-cc-h' }, h('h2', { id: 'ew-cc-h' }, t('cache.settings')), form));
}

interface RetentionPreviewCategory { id: number; titles: Record<string, string>; revisions: number; media_versions: number; trash: number }
interface RetentionPreview { revisions: number; media_versions: number; trash: number; audit: number; categories: RetentionPreviewCategory[]; others: boolean; held: RetentionPreviewCategory[] }

/** What the next retention run would remove, per category, with the saved
 * settings (nothing is changed); categories with a legal hold are named. */
function retentionPreview(): HTMLElement {
  const out = h('div', { class: 'ew-retention-preview', 'aria-live': 'polite' });
  const show = button(t('retention.preview'), async () => {
    show.disabled = true;
    try {
      const p = await api.get<RetentionPreview>('admin/retention/preview');
      const name = (c: RetentionPreviewCategory) => h('a', { href: `/c/${c.id}/settings?tab=retention` }, pick(c.titles, state.lang, state.site.default_language) || `#${c.id}`);
      out.replaceChildren(h('h3', null, t('retention.preview_title')),
        h('p', null, t('retention.preview_total', { revisions: p.revisions, media: p.media_versions, trash: p.trash, audit: p.audit })),
        p.categories.length ? table(t('retention.preview_title'), [t('retention.preview_category'), t('retention.preview_revisions'), t('retention.preview_media'), t('retention.preview_trash')],
          p.categories.map((c) => h('tr', null, h('th', { scope: 'row' }, name(c)), h('td', null, String(c.revisions)), h('td', null, String(c.media_versions)), h('td', null, String(c.trash)))), t('retention.preview_none'))
          : h('p', null, t('retention.preview_none')),
        p.others ? h('p', { class: 'ew-help' }, t('retention.preview_others')) : '',
        p.held.length ? h('p', { class: 'ew-notice ew-notice--info', role: 'note' }, t('retention.preview_held'), ' ', ...p.held.flatMap((c, i) => [i ? ', ' : '', name(c)])) : '');
    } catch (e) {
      out.replaceChildren(h('p', { role: 'alert' }, errorText(e)));
    } finally {
      show.disabled = false;
    }
  }, { variant: 'secondary' });
  return h('div', null, h('p', { class: 'ew-help' }, t('retention.preview_help')), show, out);
}

interface DemoStatus { installed: boolean; created_at?: string; objects: Record<string, number>; site_name: string; skipped?: string[]; visitor: boolean; busy: boolean; rebuild_at: string; last_rebuild?: string }

/** Demo content of all features, and the reset of the site to its first start. */
async function demoAdmin(panel: HTMLElement): Promise<void> {
  const st = await api.get<DemoStatus>('admin/demo');
  const status = h('p', { role: 'status' }, st.installed
    ? t('demo.installed', { date: fmtDate(st.created_at ?? '', state.lang), count: String(Object.values(st.objects).reduce((a, b) => a + b, 0)) })
    : t('demo.not_installed'));
  // the visitor account "demo" (password "demo"): for a public demo
  const visitor = checkbox(t('demo.visitor'), false, { help: t('demo.visitor_help') });
  // while the demo is created, built anew or removed: the status says so
  // (announced), the buttons wait; the server finishes the work anyway
  const statusText = status.textContent ?? '';
  const busy = (on: boolean, text = statusText) => {
    status.textContent = text;
    for (const b of [create, remove, rebuildNow]) { b.disabled = on; b.toggleAttribute('aria-busy', on); }
  };
  const create = button(t('demo.create'), async () => {
    busy(true, t('demo.creating'));
    try {
      const res = await api.long<DemoStatus>('POST', 'admin/demo', t('demo.creating_note'), { visitor: visitor.input.checked });
      // parts that were not possible (a plugin switched off, no permission) are named
      if (res?.skipped?.length) toast(t('demo.created_without', { parts: res.skipped.join(', ') }));
      else toast(t('demo.created'));
      navigate(state.site.site === 'main' ? '/demo' : `/demo-${state.site.site}`);
    } catch (e) {
      toast(errorText(e), 'error');
      busy(false);
    }
  }, { variant: 'primary' });
  const remove = button(t('demo.remove'), async () => {
    if (!(await confirmDialog(t('demo.remove_confirm'), t('demo.remove'), true))) return;
    busy(true, t('demo.removing'));
    try {
      await api.long('DELETE', 'admin/demo', t('demo.removing_note'));
      toast(t('demo.removed'));
      reload();
    } catch (e) {
      toast(errorText(e), 'error');
      busy(false);
    }
  }, { variant: 'danger' });
  const rebuildNow = button(t('demo.rebuild'), async () => {
    if (!(await confirmDialog(t('demo.rebuild_confirm'), t('demo.rebuild'), true))) return;
    busy(true, t('demo.rebuilding'));
    try {
      await api.long('POST', 'admin/demo/rebuild', t('demo.rebuilding_note'));
      toast(t('demo.rebuilt'));
      reload();
    } catch (e) {
      toast(errorText(e), 'error');
      busy(false);
    }
  }, { variant: 'secondary' });
  // every day at a time of the server ('' = never)
  const daily = checkbox(t('demo.daily'), !!st.rebuild_at, { help: t('demo.daily_help') });
  const at = textInput({ type: 'time', value: st.rebuild_at || '03:00' });
  const atField = field(t('demo.daily_at'), at);
  const syncAt = () => { at.disabled = !daily.input.checked; };
  daily.input.addEventListener('change', syncAt);
  syncAt();
  const dailyAlert = h('div', { class: 'ew-form-alert', role: 'alert', tabindex: '-1' });
  const dailyForm = h('form', { class: 'ew-form', novalidate: true }, dailyAlert, daily.el, atField,
    st.last_rebuild ? h('p', { class: 'ew-help' }, t('demo.last_rebuild', { date: fmtDate(st.last_rebuild, state.lang) })) : null,
    h('div', { class: 'ew-form-actions' }, button(t('common.save'), () => undefined, { type: 'submit', variant: 'primary' })));
  dailyForm.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    dailyAlert.textContent = '';
    try {
      await api.put('admin/demo/settings', { rebuild_at: daily.input.checked ? at.value : '' });
      toast(t('common.saved'));
    } catch (e) {
      dailyAlert.textContent = errorText(e);
      dailyAlert.focus();
    }
  });
  const confirmName = textInput({ autocomplete: 'off' });
  const password = textInput({ type: 'password', autocomplete: 'current-password' });
  const alert = h('div', { class: 'ew-form-alert', role: 'alert' });
  const resetForm = h('form', { class: 'ew-form', novalidate: true }, alert,
    h('p', { class: 'ew-notice ew-notice--warning' }, t('demo.reset_warning')),
    field(t('demo.reset_confirm', { name: st.site_name }), confirmName),
    state.user?.provider === 'local' ? field(t('demo.reset_password'), password) : h('span'),
    h('div', { class: 'ew-form-actions' }, button(t('demo.reset'), () => undefined, { type: 'submit', variant: 'danger' })));
  resetForm.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    alert.textContent = '';
    if (confirmName.value.trim() !== st.site_name) {
      alert.textContent = t('demo.reset_mismatch');
      confirmName.focus();
      return;
    }
    if (!(await confirmDialog(t('demo.reset_last'), t('demo.reset'), true))) return;
    try {
      await api.post('admin/reset', { confirm: confirmName.value.trim(), password: password.value });
      location.assign('/app/login');
    } catch (e) {
      alert.textContent = errorText(e);
    }
  });
  mount(panel, pageHeader(t('admin.demo')),
    h('section', { class: 'ew-section', 'aria-labelledby': 'ew-demo-h' }, h('h2', { id: 'ew-demo-h' }, t('demo.title')),
      h('p', null, t('demo.help')), status,
      st.installed ? (st.visitor ? h('p', { class: 'ew-notice ew-notice--info', role: 'note' }, t('demo.visitor_on')) : null) : visitor.el,
      h('div', { class: 'ew-actions' }, ...(st.installed ? [rebuildNow, remove] : [create]))),
    st.installed ? h('section', { class: 'ew-section', 'aria-labelledby': 'ew-demo-daily-h' }, h('h2', { id: 'ew-demo-daily-h' }, t('demo.daily_title')), dailyForm) : null,
    h('section', { class: 'ew-section', 'aria-labelledby': 'ew-reset-h' }, h('h2', { id: 'ew-reset-h' }, t('demo.reset_title')),
      h('p', null, t('demo.reset_help')), resetForm));
  // the demo is being built right now (the daily rebuild, another
  // administrator): the page says so, waits and shows the result
  if (st.busy) {
    busy(true, t('demo.busy'));
    const wait = async () => {
      if (!panel.isConnected) return;
      const now = await api.poll<DemoStatus>('admin/demo').catch(() => null);
      if (now && !now.busy) reload();
      else window.setTimeout(() => void wait(), 3000);
    };
    window.setTimeout(() => void wait(), 3000);
  }
}

/** quotaInput edits an upload quota in MB (empty: none of its own; 0: no limit); only administrators may change it. */
function quotaInput(mb: number | null | undefined): HTMLInputElement {
  const input = textInput({ value: mb == null ? '' : String(mb), type: 'number' });
  input.min = '0';
  input.step = '1';
  input.inputMode = 'numeric';
  if (!isAdmin()) input.disabled = true;
  return input;
}

/** quotaValue reads a quotaInput: null when empty. */
function quotaValue(input: HTMLInputElement): number | null {
  const v = input.value.trim();
  return v === '' ? null : Math.max(0, Math.floor(Number(v)));
}

/**
 * The connections of the wiki (connections of the instance of SDK
 * plugins): every reader of a page with a block that uses one sees what it
 * shows, guests too. For administrators and for who has
 * core.plugins.connections.shared.manage.
 */
async function wikiConnectionsAdmin(panel: HTMLElement): Promise<void> {
  const data = await api.get<{ plugins: string[] }>('admin/connections');
  const sections = (await Promise.all(data.plugins.map((id) => adminConnectionsSection(id, true)))).filter((x): x is HTMLElement => x !== null);
  mount(panel, h('h1', null, t('admin.connections')),
    h('p', { class: 'ew-notice ew-notice--warning', role: 'note' }, t('connections.wiki_warning')),
    ...(sections.length ? sections : [h('p', { class: 'ew-muted' }, t('connections.wiki_none'))]));
}
