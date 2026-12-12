// Admin page of the search engine files: what search engines get now
// (robots.txt, the number of addresses in the sitemap) and the settings.
import './style.css';
import { api, button, errorText, h, mount, pageHeader, pluginSettingsForm, registerAdminPage, t, toast } from '@ewiki/coreplugin';

const ID = 'site.seo';

interface Status { guests: boolean; base_url: string; robots: string; sitemap: boolean; sitemap_entries: number; ignored: string[] }

async function render(el: HTMLElement): Promise<void> {
  const [st, form] = await Promise.all([api.get<Status>(`x/${ID}/status`), pluginSettingsForm(ID, [
    { key: 'robots_disallow', label: t('site.seo.disallow'), type: 'textarea', placeholder: '/internal/\n/*?print=1', help: t('site.seo.disallow_help') },
    { key: 'sitemap_off', label: t('site.seo.sitemap_off'), type: 'bool' },
  ])]);
  const refresh = () => void render(el).catch((e) => toast(errorText(e), 'error'));
  const notices: (HTMLElement | null)[] = [
    !st.guests ? h('p', { class: ['ew-notice', 'ew-notice--info'], role: 'status' }, t('site.seo.no_guests')) : null,
    st.guests && !st.base_url ? h('p', { class: ['ew-notice', 'ew-notice--warning'], role: 'status' }, t('site.seo.no_base_url')) : null,
    st.ignored.length ? h('div', { class: ['ew-notice', 'ew-notice--warning'], role: 'status', 'data-testid': 'seo-ignored' },
      h('p', null, t('site.seo.ignored')), h('ul', null, ...st.ignored.map((l) => h('li', null, h('code', null, l))))) : null,
  ];
  mount(el, pageHeader(t('site.seo.title')), h('p', null, t('site.seo.help')), ...notices,
    st.guests && st.base_url ? h('p', { 'data-testid': 'seo-sitemap' },
      st.sitemap ? t('site.seo.sitemap_entries', { count: String(st.sitemap_entries) }) : t('site.seo.sitemap_off_state')) : null,
    h('h2', null, t('site.seo.robots_now')),
    h('pre', { class: 'ew-seo-robots', 'data-testid': 'seo-robots', tabindex: '0' }, st.robots),
    h('div', { class: 'ew-actions' },
      h('a', { href: '/robots.txt', target: '_blank', rel: 'noopener' }, t('site.seo.open_robots')),
      st.sitemap && st.guests ? h('a', { href: '/sitemap.xml', target: '_blank', rel: 'noopener' }, t('site.seo.open_sitemap')) : null,
      button(t('site.seo.refresh'), refresh, { variant: 'link' })),
    form.el);
}

export function register(): void {
  registerAdminPage({ id: 'seo', area: 'content', permission: 'site.seo.manage', label: () => t('site.seo.title'), order: 70, render: (el) => render(el).catch((e) => toast(errorText(e), 'error')) });
}
