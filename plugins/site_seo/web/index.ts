// Visibility for search engines: the admin page (what search engines get
// now: robots.txt, the number of addresses in the sitemap; the settings),
// the part "Search engines" in the editor of every page and the tab of
// the category settings (no indexing, own title and description).
import './style.css';
import {
  api, button, checkbox, confirmDialog, errorText, field, fmtDate, h, hasPerm, langFields, mount, pageHeader, pluginSettingsForm,
  registerAdminPage, registerCategorySettingsTab, registerEditField, select, state, t, textArea, textInput, toast, type CategorySettingsPart,
} from '@ewiki/coreplugin';

const ID = 'site.seo';

interface Status { guests: boolean; base_url: string; robots: string; sitemap: boolean; sitemap_entries: number; ignored: string[]; api_closed: boolean; api_closed_core: boolean }

async function render(el: HTMLElement): Promise<void> {
  const st = await api.get<Status>(`x/${ID}/status`);
  const form = await pluginSettingsForm(ID, [
    { key: 'robots_disallow', label: t('site.seo.disallow'), type: 'textarea', placeholder: '/internal/\n/*?print=1', help: t('site.seo.disallow_help') },
    { key: 'sitemap_off', label: t('site.seo.sitemap_off'), type: 'bool' },
    // closed by the general settings: no choice here (the notice says so)
    ...(st.api_closed_core ? [] : [{ key: 'api_closed', label: t('site.seo.api_closed'), type: 'bool' as const, help: t('site.seo.api_closed_help') }]),
    { key: 'redirect_hosts', label: t('site.seo.redirect_hosts'), type: 'textarea', placeholder: 'www.example.com', help: t('site.seo.redirect_hosts_help') },
  ]);
  const refresh = () => void render(el).catch((e) => toast(errorText(e), 'error'));
  const notices: (HTMLElement | null)[] = [
    !st.guests ? h('p', { class: ['ew-notice', 'ew-notice--info'], role: 'status' }, t('site.seo.no_guests')) : null,
    st.guests && !st.base_url ? h('p', { class: ['ew-notice', 'ew-notice--warning'], role: 'status' }, t('site.seo.no_base_url')) : null,
    st.api_closed_core ? h('p', { class: ['ew-notice', 'ew-notice--info'], role: 'status' }, t('site.seo.api_closed_core')) : null,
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
    await redirectsSection(),
    form.el);
}

interface Redirect { id: number; from: string; to: string; target_type: string; status: number; hits: number; last_hit_at: string | null }

/** The own redirects: a table to search, a form to add one, an import of
 * CSV (from,to[,status] per line). */
async function redirectsSection(): Promise<HTMLElement> {
  const box = h('section', { 'aria-labelledby': 'ew-seo-redirects-h' });
  const list = h('div', { 'aria-live': 'polite' });
  const search = textInput({ placeholder: '/old', maxlength: 200 });
  let page = 1;
  const load = async () => {
    const res = await api.get<{ items: Redirect[]; total: number }>(`x/${ID}/redirects?q=${encodeURIComponent(search.value.trim())}&page=${page}`);
    const rows = res.items.map((r) => h('tr', null,
      h('th', { scope: 'row' }, h('code', null, r.from)),
      h('td', null, r.target_type === 'url' ? h('a', { href: r.to, rel: 'noopener noreferrer' }, r.to) : h('a', { href: r.to }, r.to)),
      h('td', null, String(r.status)),
      h('td', null, String(r.hits), r.last_hit_at ? h('span', { class: 'ew-help' }, ' ', t('site.seo.last_hit', { date: fmtDate(r.last_hit_at, state.lang) })) : null),
      h('td', null, button(t('site.seo.remove_redirect', { from: r.from }), async () => {
        if (!(await confirmDialog(t('site.seo.remove_redirect_confirm', { from: r.from }), t('common.delete'), true))) return;
        try { await api.del(`x/${ID}/redirects/${r.id}`); await load(); } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'link' }))));
    mount(list, res.items.length
      ? h('table', { class: 'ew-table', 'data-testid': 'seo-redirects' },
        h('caption', { class: 'sr-only' }, t('site.seo.redirects')),
        h('thead', null, h('tr', null, ...['from', 'to', 'status', 'hits', 'actions'].map((k) => h('th', { scope: 'col' }, t(`site.seo.col_${k}`))))),
        h('tbody', null, ...rows))
      : h('p', null, t('site.seo.no_redirects')),
      res.total > 100 ? h('p', null, t('site.seo.redirects_count', { count: String(res.total) }),
        page > 1 ? button(t('common.previous'), () => { page--; void load(); }, { variant: 'link' }) : null,
        page * 100 < res.total ? button(t('common.next'), () => { page++; void load(); }, { variant: 'link' }) : null) : null);
  };
  search.addEventListener('input', () => { page = 1; void load().catch((e) => toast(errorText(e), 'error')); });
  const from = textInput({ placeholder: '/about-us.html', maxlength: 2000, required: true });
  const to = textInput({ placeholder: '/e/12', maxlength: 2000, required: true });
  const status = select([{ value: '301', label: t('site.seo.status_301') }, { value: '302', label: t('site.seo.status_302') }], '301');
  const add = h('form', { class: 'ew-form', 'aria-label': t('site.seo.add_redirect') },
    field(t('site.seo.col_from'), from, { help: t('site.seo.from_help'), required: true }),
    field(t('site.seo.col_to'), to, { help: t('site.seo.to_help'), required: true }),
    field(t('site.seo.col_status'), status),
    h('div', { class: 'ew-form-actions' }, button(t('site.seo.add_redirect'), () => undefined, { type: 'submit', variant: 'primary' })));
  add.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      await api.post(`x/${ID}/redirects`, { from: from.value.trim(), to: to.value.trim(), status: Number(status.value) });
      from.value = ''; to.value = '';
      toast(t('site.seo.redirect_added'));
      await load();
    } catch (e) { toast(errorText(e), 'error'); }
  });
  const csv = textArea({ rows: 4 });
  const errors = h('div', { role: 'status' });
  const imp = h('form', { class: 'ew-form', 'aria-label': t('site.seo.import') },
    field(t('site.seo.import_csv'), csv, { help: t('site.seo.import_help') }),
    errors,
    h('div', { class: 'ew-form-actions' }, button(t('site.seo.import'), () => undefined, { type: 'submit' })));
  imp.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      const res = await api.post<{ added: number; errors: { line: number; error: string }[] }>(`x/${ID}/redirects/import`, { csv: csv.value });
      if (res.errors.length) {
        mount(errors, h('div', { class: ['ew-notice', 'ew-notice--warning'] }, h('p', null, t('site.seo.import_errors')),
          h('ul', null, ...res.errors.map((x) => h('li', null, t('site.seo.import_line', { line: String(x.line), error: x.error }))))));
        return;
      }
      mount(errors);
      csv.value = '';
      toast(t('site.seo.imported', { count: String(res.added) }));
      await load();
    } catch (e) { toast(errorText(e), 'error'); }
  });
  await load();
  mount(box, h('h2', { id: 'ew-seo-redirects-h' }, t('site.seo.redirects')), h('p', null, t('site.seo.redirects_help')),
    field(t('site.seo.search_redirects'), search), list,
    h('h3', null, t('site.seo.add_redirect')), add,
    h('h3', null, t('site.seo.import')), imp);
  return box;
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
