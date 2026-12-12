// Visibility for search engines: the admin page (what search engines get
// now: robots.txt, the number of addresses in the sitemap; the settings),
// the part "Search engines" in the editor of every page and the tab of
// the category settings (no indexing, own title and description).
import './style.css';
import {
  api, button, checkbox, errorText, field, h, hasPerm, langFields, mount, pageHeader, pluginSettingsForm, registerAdminPage,
  registerCategorySettingsTab, registerEditField, state, t, textArea, textInput, toast, type CategorySettingsPart,
} from '@ewiki/coreplugin';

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

interface Meta { noindex: boolean; titles: Record<string, string>; descriptions: Record<string, string> }

const MAX_TITLE = 120;
const MAX_DESCRIPTION = 320;

/** The part "Search engines" of the editor of a page, for the language
 * being edited; the texts of the other languages are kept. */
async function pageField(elementId: number | null, lang: string, initial: unknown): Promise<{ el: HTMLElement; value: () => Meta }> {
  let meta: Meta = { noindex: false, titles: {}, descriptions: {} };
  if (initial && typeof initial === 'object') meta = { ...meta, ...(initial as Meta) };
  else if (elementId) meta = await api.get<Meta>(`x/${ID}/elements/${elementId}/meta`);
  const noindex = checkbox(t('site.seo.noindex'), meta.noindex, { help: t('site.seo.noindex_help') });
  const title = textInput({ value: meta.titles?.[lang] ?? '', lang, maxlength: MAX_TITLE });
  const desc = textArea({ value: meta.descriptions?.[lang] ?? '', lang, rows: 2 });
  desc.maxLength = MAX_DESCRIPTION;
  const el = h('details', { class: 'ew-seo-page', open: meta.noindex || !!meta.titles?.[lang] || !!meta.descriptions?.[lang] },
    h('summary', null, t('site.seo.page')),
    noindex.el,
    field(t('site.seo.page_title'), title, { help: t('site.seo.page_title_help') }),
    field(t('site.seo.page_description'), desc, { help: t('site.seo.page_description_help') }));
  const set = (m: Record<string, string>, v: string) => {
    const out = { ...(m ?? {}) };
    const x = v.replace(/\s+/g, ' ').trim();
    if (x) out[lang] = x; else delete out[lang];
    return out;
  };
  return { el, value: () => ({ noindex: noindex.input.checked, titles: set(meta.titles, title.value), descriptions: set(meta.descriptions, desc.value) }) };
}

/** The tab "Search engines" of the category settings, every language;
 * saved with the other settings of the category. */
async function categoryTab(panel: HTMLElement, categoryId: number): Promise<CategorySettingsPart> {
  let meta = await api.get<Meta>(`x/${ID}/categories/${categoryId}/meta`);
  const noindex = checkbox(t('site.seo.noindex_category'), meta.noindex, { help: t('site.seo.noindex_help') });
  const titles = langFields(t('site.seo.page_title'), meta.titles);
  const descs = langFields(t('site.seo.page_description'), meta.descriptions, { multiline: true });
  titles.el.querySelectorAll('input').forEach((i) => { i.maxLength = MAX_TITLE; });
  descs.el.querySelectorAll('textarea').forEach((i) => { i.maxLength = MAX_DESCRIPTION; });
  mount(panel, h('p', null, t('site.seo.category_help')), noindex.el, titles.el, descs.el);
  const value = (): Meta => ({ noindex: noindex.input.checked, titles: titles.get(), descriptions: descs.get() });
  const same = (a: Record<string, string>, b: Record<string, string>) =>
    Object.keys(a).length === Object.keys(b).length && Object.entries(a).every(([k, v]) => b[k] === v);
  return {
    dirty: () => {
      const v = value();
      return v.noindex !== meta.noindex || !same(v.titles, meta.titles ?? {}) || !same(v.descriptions, meta.descriptions ?? {});
    },
    save: async () => { meta = await api.put<Meta>(`x/${ID}/categories/${categoryId}/meta`, value()); },
  };
}

export function register(): void {
  registerEditField({
    id: ID,
    order: 80,
    render: async (ctx) => {
      try { return await pageField(ctx.elementId, ctx.lang, ctx.initial); } catch { return null; }
    },
  });
  registerCategorySettingsTab({
    id: 'seo', order: 60, label: () => t('site.seo.page'),
    visible: (c) => !!state.user && ((c.permissions ?? []).includes('manage') || hasPerm('core.categories.admin')),
    render: (panel, c) => categoryTab(panel, c.id),
  });
  registerAdminPage({ id: 'seo', area: 'content', permission: 'site.seo.manage', label: () => t('site.seo.title'), order: 70, render: (el) => render(el).catch((e) => toast(errorText(e), 'error')) });
}
