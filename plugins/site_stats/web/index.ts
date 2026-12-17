// Statistics: every page and category shown is reported to the server,
// which counts it as the instance of its area says (an element of the type
// site.stats in the category or above it; anonymous sums by default, with
// consent where asked for). The page under Administration → Content holds
// the instances, the databases of countries and networks and the counts; a
// page of the list opens its reads per day and, with the permission, who
// read it (only people who agreed).
import {
  api, button, checkbox, errorText, field, fmtDate, groupPicker, h, hasPerm, mount, onPageShown, onSearched, openDialog, pageHeader, pluginSettingsForm, purposeGranted, registerAdminPage,
  registerEditor, registerWidget, select, state, t, toast, type EditorInstance,
} from '@ewiki/coreplugin';

const ID = 'site.stats';

interface Day { day: string; guests: number; users: number }
interface Top { id: number; titles: Record<string, string>; count: number }
interface DimCount { value: string; count: number }
interface Summary { days: number; per_day: Day[]; top: Top[]; downloads: Top[]; media_downloads?: Top[]; dims: Record<string, DimCount[]>; geo?: Record<string, GeoInfo> }
interface GeoInfo { source: 'uploaded' | 'updated' | 'shipped' | 'none'; month?: string; loaded: boolean }

/** the kinds of counts besides the pages, in the order shown */
const DIMS = ['referrer', 'device', 'lang', 'country', 'asn', 'search', 'search_none'] as const;
interface Reader { user_id: number; name: string; days: string[] }
interface PluginReport { plugin: string; report: string; label: Record<string, string>; description?: Record<string, string> }
interface ReportTable { columns: string[]; rows: Record<string, string | number>[] }

const titleOf = (titles: Record<string, string>, id: number) => titles[state.lang] ?? titles.en ?? Object.values(titles)[0] ?? `#${id}`;

/** A table of reads per day (the accessible form of the numbers). */
function dayTable(caption: string, days: Day[]): HTMLElement {
  const rows = days.filter((d) => d.guests + d.users > 0).reverse();
  if (!rows.length) return h('p', null, t('site.stats.none'));
  return h('div', { class: 'ew-table-wrap' }, h('table', { class: 'ew-table' }, h('caption', null, caption),
    h('thead', null, h('tr', null, ...[t('site.stats.day'), t('site.stats.guests'), t('site.stats.users')].map((x) => h('th', { scope: 'col' }, x)))),
    h('tbody', null, ...rows.map((d) => h('tr', null, h('th', { scope: 'row' }, fmtDate(d.day, state.lang)), h('td', null, String(d.guests)), h('td', null, String(d.users)))))));
}

/** A table of the values counted most of one kind (device, language …). */
/** the notice of a database of IP ranges (CC BY 4.0: DB-IP asks for a link on the pages that show its data) */
function geoNotice(g: GeoInfo): HTMLElement {
  const link = h('a', { href: 'https://db-ip.com' }, 'IP Geolocation by DB-IP');
  return g.source === 'uploaded'
    ? h('p', { class: 'ew-help' }, t('site.stats.geo_notice'), ' ', link)
    : h('p', { class: 'ew-help' }, link, ` (CC BY 4.0${g.month ? `, ${g.month}` : ''})`);
}

const GEO_DIMS = ['country', 'asn', 'city'];

function dimTable(dim: string, rows: DimCount[], geo?: Record<string, GeoInfo>): HTMLElement {
  const name = t(`site.stats.dim.${dim}`);
  // countries, networks and cities: only with a database of IP ranges, whose notice is shown
  const g = GEO_DIMS.includes(dim) ? geo?.[dim] : undefined;
  if (GEO_DIMS.includes(dim) && !g?.loaded) {
    return h('section', { class: 'ew-section' }, h('h3', null, name), h('p', null, t('site.stats.geo_none')));
  }
  const label = (v: string) => (dim === 'device' ? t(`site.stats.device.${v}`) : v);
  return h('section', { class: 'ew-section' }, h('h3', null, name),
    rows.length ? h('div', { class: 'ew-table-wrap' }, h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, name),
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, name), h('th', { scope: 'col' }, t('site.stats.count')))),
      h('tbody', null, ...rows.map((r) => h('tr', null, h('th', { scope: 'row' }, label(r.value)), h('td', null, String(r.count)))))))
      : h('p', null, t('site.stats.none')),
    g ? geoNotice(g) : null);
}

/**
 * The reports of SDK plugins made from the hits of the statistics (only
 * what the statistics may count): one chooses a report, the server asks
 * the plugin and checks its rows; shown as a table with a caption.
 */
async function reportsPanel(days: () => number): Promise<HTMLElement | null> {
  const list = (await api.get<{ reports: PluginReport[] }>(`x/${ID}/reports`)).reports;
  if (!list.length) return null;
  const label = (r: PluginReport) => titleOf(r.label, 0);
  const choose = select(list.map((r, i) => ({ value: String(i), label: label(r) })), '0', 'stats-report');
  const out = h('div', { 'aria-live': 'polite' });
  const show = async () => {
    const r = list[Number(choose.value)];
    if (!r) return;
    mount(out, h('p', { class: 'ew-muted' }, t('site.stats.report_loading')));
    try {
      const tb = await api.get<ReportTable>(`x/${ID}/reports/${encodeURIComponent(r.plugin)}/${encodeURIComponent(r.report)}?days=${days()}`);
      const desc = r.description ? titleOf(r.description, 0) : '';
      mount(out, desc ? h('p', { class: 'ew-help' }, desc) : null,
        tb.rows.length ? h('div', { class: 'ew-table-wrap' }, h('table', { class: 'ew-table' }, h('caption', null, label(r)),
          h('thead', null, h('tr', null, ...tb.columns.map((c) => h('th', { scope: 'col' }, c)))),
          h('tbody', null, ...tb.rows.map((row) => h('tr', null, ...tb.columns.map((c) => h('td', null, String(row[c] ?? ''))))))))
          : h('p', null, t('site.stats.none')));
    } catch (e) {
      mount(out, h('p', { class: 'ew-notice ew-notice--error', role: 'alert' }, errorText(e)));
    }
  };
  choose.addEventListener('change', () => { void show(); });
  void show();
  return h('section', { class: 'ew-section', 'aria-labelledby': 'ew-stats-reports' }, h('h2', { id: 'ew-stats-reports' }, t('site.stats.reports')),
    h('p', { class: 'ew-help' }, t('site.stats.reports_help')), field(t('site.stats.report'), choose), out);
}

/** The reads of one page per day and, with the permission, who read it. */
async function pageDialog(p: Top, days: number): Promise<void> {
  const name = titleOf(p.titles, p.id);
  const parts: HTMLElement[] = [];
  try {
    const v = await api.get<{ per_day: Day[] }>(`x/${ID}/elements/${p.id}?days=${days}`);
    parts.push(dayTable(t('site.stats.per_day'), v.per_day));
    if (hasPerm(`${ID}.readers`)) {
      const r = await api.get<{ readers: Reader[] }>(`x/${ID}/elements/${p.id}/readers?days=${days}`);
      parts.push(h('h3', null, t('perm.site.stats.readers')),
        r.readers.length ? h('ul', null, ...r.readers.map((x) => h('li', null, `${x.name}: ${x.days.map((d) => fmtDate(d, state.lang)).join(', ')}`))) : h('p', null, t('site.stats.none')));
    }
  } catch (e) {
    toast(errorText(e), 'error');
    return;
  }
  openDialog(name, h('div', null, ...parts));
}

interface Instance { id: number; title: string; category_id: number; category: string }

/** The settings of one instance (the editor of an element site.stats). */
function createInstanceEditor(container: HTMLElement, raw: unknown): EditorInstance {
  const b = (raw ?? {}) as Record<string, unknown>;
  const modes = [
    { value: 'count', label: t('site.stats.mode_count') }, { value: 'consent', label: t('site.stats.mode_consent') }, { value: 'off', label: t('site.stats.mode_off') },
  ];
  const guests = select(modes, String(b.guests ?? 'count'));
  const users = select(modes, String(b.users ?? 'count'));
  const flag = (key: string, label: string, def: boolean, help?: string) => {
    const cb = checkbox(label, b[key] === undefined ? def : b[key] === true, help ? { help } : undefined);
    return { key, cb };
  };
  const flags = [
    flag('readers', t('site.stats.readers'), false, t('site.stats.readers_help')),
    flag('respect_gpc', t('site.stats.respect_gpc'), true, t('site.stats.respect_gpc_help')),
    flag('count_bots', t('site.stats.count_bots'), false, t('site.stats.count_bots_help')),
    flag('count_downloads', t('site.stats.count_downloads'), true, t('site.stats.count_downloads_help')),
    flag('count_referrer', t('site.stats.count_referrer'), true, t('site.stats.count_referrer_help')),
    flag('count_device', t('site.stats.count_device'), true),
    flag('count_lang', t('site.stats.count_lang'), true),
    flag('count_country', t('site.stats.count_country'), true),
    flag('count_asn', t('site.stats.count_asn'), true),
    flag('count_search', t('site.stats.count_search'), true, t('site.stats.count_search_help')),
    flag('count_city', t('site.stats.count_city'), true),
    flag('count_browser', t('site.stats.count_browser'), true),
    flag('count_os', t('site.stats.count_os'), true),
    flag('visits', t('site.stats.visits'), true, t('site.stats.visits_help')),
  ];
  const deviceProps = select([
    { value: 'consent', label: t('site.stats.device_consent') }, { value: 'always', label: t('site.stats.device_always') }, { value: 'off', label: t('site.stats.device_off') },
  ], String(b.device_props ?? 'consent'));
  const hours = select([1, 6, 24].map((n) => ({ value: String(n), label: t('site.stats.hours', { n: String(n) }) })), String(b.visit_hours ?? 1));
  const num = (v: unknown, def: number) => h('input', { type: 'number', class: 'ew-input', min: '0', value: String(typeof v === 'number' ? v : def) }) as HTMLInputElement;
  const visitDays = num(b.visit_days, 90);
  visitDays.min = '1';
  const minCount = num(b.min_count, 3);
  let groups: number[] = Array.isArray(b.exclude_groups) ? b.exclude_groups.map(Number).filter((n) => Number.isInteger(n) && n > 0) : [];
  let picker: { value: () => number[] } | null = null;
  const groupBox = h('div');
  void groupPicker({ label: t('site.stats.exclude_groups'), multiple: true, initial: groups }).then((p) => { picker = p; mount(groupBox, p.el); })
    .catch((e) => toast(errorText(e), 'error'));
  mount(container, h('div', { class: 'ew-form' },
    h('p', { class: 'ew-help' }, t('site.stats.instance_help')),
    field(t('site.stats.guests'), guests, { help: t('site.stats.consent_hint') }), field(t('site.stats.users'), users),
    ...flags.map((f) => f.cb.el),
    field(t('site.stats.device_props'), deviceProps, { help: t('site.stats.device_props_help') }),
    field(t('site.stats.visit_hours'), hours), field(t('site.stats.visit_days'), visitDays, { help: t('site.stats.visit_days_help') }),
    field(t('site.stats.min_count'), minCount, { help: t('site.stats.min_count_help') }),
    h('p', { class: 'ew-notice ew-notice--warning', role: 'note' }, t('site.stats.law_note')),
    groupBox));
  return {
    getBody: () => {
      if (picker) groups = picker.value();
      const out: Record<string, unknown> = { guests: guests.value, users: users.value, exclude_groups: groups, device_props: deviceProps.value,
        visit_hours: Number(hours.value), visit_days: Number(visitDays.value), min_count: Number(minCount.value) };
      for (const f of flags) out[f.key] = f.cb.input.checked;
      return out;
    },
  };
}

async function render(el: HTMLElement): Promise<void> {
  // the databases of countries and networks are the only settings of the
  // plugin itself; what is counted is set in each instance
  const form = await pluginSettingsForm(ID, [
    { key: 'geo_country', label: t('site.stats.geo_country'), type: 'file', accept: '.mmdb', help: t('site.stats.geo_help') },
    { key: 'geo_asn', label: t('site.stats.geo_asn'), type: 'file', accept: '.mmdb', help: t('site.stats.geo_help') },
    { key: 'geo_city', label: t('site.stats.geo_city'), type: 'file', accept: '.mmdb', help: t('site.stats.geo_help') },
    { key: 'geo_update', label: t('site.stats.geo_update'), type: 'bool', help: t('site.stats.geo_update_help') },
  ], t('site.stats.settings'));
  // where each database of IP ranges comes from, and of which month
  const geoBox = h('div', { 'aria-live': 'polite' });
  const list = h('div', { 'aria-live': 'polite' });
  const loadInstances = async () => {
    const r = await api.get<{ instances: Instance[] }>(`x/${ID}/instances?lang=${encodeURIComponent(state.lang)}`);
    const site = r.instances.some((x) => x.category_id === 0);
    mount(list,
      r.instances.length ? h('ul', null, ...r.instances.map((x) => h('li', null, h('a', { href: `/e/${x.id}` }, x.title), ` (${x.category})`)))
        : h('p', null, t('site.stats.no_instances')),
      !site && hasPerm(`${ID}.manage`) ? button(t('site.stats.create_site'), async () => {
        try {
          const e = await api.post<{ id: number }>('elements', { category_id: 0, type: ID, title: t('site.stats.title') });
          toast(t('site.stats.created'));
          location.assign(`/e/${e.id}`);
        } catch (err) { toast(errorText(err), 'error'); }
      }, { variant: 'primary' }) : '');
  };
  const days = select([7, 30, 90, 365].map((n) => ({ value: String(n), label: String(n) })), '30', 'stats-days');
  const out = h('div', { 'aria-live': 'polite' });
  // the CSV of the span chosen, titles in the language of the interface
  const csv = h('a', { download: 'statistics.csv' }, t('site.stats.export')) as HTMLAnchorElement;
  const csvLink = () => { csv.href = `/api/v1/x/${ID}/export?days=${days.value}&lang=${encodeURIComponent(state.lang)}`; };
  csvLink();
  const load = async () => {
    const n = Number(days.value);
    const s = await api.get<Summary>(`x/${ID}/summary?days=${n}`);
    const total = s.per_day.reduce((a, d) => a + d.guests + d.users, 0);
    if (s.geo) {
      mount(geoBox, h('h3', null, t('site.stats.geo_state')), h('ul', null, ...GEO_DIMS.map((d) => {
        const g = s.geo?.[d];
        const where = t(`site.stats.geo_source.${g?.source ?? 'none'}`);
        return h('li', null, `${t(`site.stats.dim.${d}`)}: ${where}${g?.month ? ` (${g.month})` : ''}${g && g.source !== 'none' && !g.loaded ? ` – ${t('site.stats.geo_unreadable')}` : ''}`);
      })));
    }
    mount(out, h('p', null, t('site.stats.total', { n: String(total), days: String(s.days) })),
      dayTable(t('site.stats.per_day'), s.per_day),
      h('h2', null, t('site.stats.top')),
      s.top.length ? h('ol', null, ...s.top.map((p) => h('li', null,
        button(`${titleOf(p.titles, p.id)} (${p.count})`, () => { void pageDialog(p, n); }, { variant: 'subtle' })))) : h('p', null, t('site.stats.none')),
      h('h2', null, t('site.stats.downloads')),
      s.downloads?.length || s.media_downloads?.length ? h('ol', null,
        ...(s.downloads ?? []).map((d) => h('li', null, h('a', { href: `/e/${d.id}` }, titleOf(d.titles, d.id)), ` (${d.count})`)),
        ...(s.media_downloads ?? []).map((d) => h('li', null, h('a', { href: `/app/media?open=${d.id}` }, titleOf(d.titles, d.id)), ` (${d.count}, ${t('site.stats.media_library')})`)))
        : h('p', null, t('site.stats.none')),
      h('h2', null, t('site.stats.more')), h('p', { class: 'ew-help' }, t('site.stats.more_help')),
      ...DIMS.map((d) => dimTable(d, s.dims?.[d] ?? [], s.geo)));
  };
  days.addEventListener('change', () => { csvLink(); load().catch((e) => toast(errorText(e), 'error')); });
  mount(el, pageHeader(t('site.stats.title')), h('p', null, t('site.stats.help')),
    h('h2', null, t('site.stats.instances')), h('p', { class: 'ew-help' }, t('site.stats.instances_help')), list, form.el, geoBox,
    h('h2', null, t('site.stats.per_day')), h('label', null, `${t('site.stats.days')} `, days), h('p', null, csv), out, propsPanel('site'));
  await Promise.all([loadInstances(), load()]);
  // the reports of extensions, if any receive the hits
  const reports = await reportsPanel(() => Number(days.value)).catch(() => null);
  if (reports) el.append(reports);
}

/** The release of a statistics block: who may see statistics and change
 * the page shows the numbers of its blocks to all readers, or takes it back. */
function publicWidget(el: HTMLElement): void {
  const id = Number(el.dataset.element);
  let on = el.dataset.public === '1';
  const status = h('p', { class: 'ew-help', 'aria-live': 'polite' });
  const btn = button('', async () => {
    try {
      const r = await api.put<{ public: boolean }>(`x/${ID}/elements/${id}/public`, { public: !on });
      on = r.public;
      draw();
      toast(t('site.stats.release_saved'));
    } catch (e) { toast(errorText(e), 'error'); }
  }, { variant: 'subtle' });
  const draw = () => {
    status.textContent = on ? t('site.stats.released') : t('site.stats.not_released');
    btn.textContent = on ? t('site.stats.release_off') : t('site.stats.release_on');
  };
  draw();
  el.replaceChildren(status, btn);
}

/** deviceInfo reads the properties of the device, only with the voluntary
 * consent site.stats.device (the server checks it again). */
async function deviceInfo(): Promise<Record<string, unknown> | null> {
  if (!(await purposeGranted(`${ID}.device`))) return null;
  const mq = (q: string) => window.matchMedia(q).matches;
  return {
    screen: `${screen.width}x${screen.height}`,
    viewport: `${window.innerWidth}x${window.innerHeight}`,
    dpr: window.devicePixelRatio,
    scheme: mq('(prefers-color-scheme: dark)') ? 'dark' : 'light',
    touch: navigator.maxTouchPoints > 0,
    motion: mq('(prefers-reduced-motion: reduce)') ? 'reduce' : 'full',
    tz: Intl.DateTimeFormat().resolvedOptions().timeZone,
  };
}

interface PropAnswer { dim: string; source: 'visits' | 'sums'; from: string; min_count: number; rows: { value: string; count: number }[]; hidden: number }

/** the properties one can ask about, in the order of the server */
const PROPS = ['referrer', 'country', 'city', 'asn', 'device', 'browser', 'browser_version', 'os', 'lang', 'screen', 'viewport', 'dpr', 'scheme', 'touch', 'motion', 'tz'] as const;

/**
 * propsPanel asks how often each value of a property was seen on the pages
 * of the site, a category or a page, narrowed to up to three other
 * properties (then from the single visits), as a table and as CSV.
 */
function propsPanel(scope: 'site' | 'category' | 'element', id = 0): HTMLElement {
  const opts = PROPS.map((d) => ({ value: d, label: t(`site.stats.prop_${d}`) }));
  const dim = select(opts, 'country');
  const days = select([7, 30, 90, 365].map((n) => ({ value: String(n), label: t('site.stats.last_days', { n: String(n) }) })), '30');
  const filters = [0, 1, 2].map(() => ({ dim: select([{ value: '', label: t('site.stats.no_filter') }, ...opts], ''), value: h('input', { type: 'text', class: 'ew-input', maxlength: '253' }) as HTMLInputElement }));
  const out = h('div', { 'aria-live': 'polite' });
  const csv = h('a', { download: '' }, t('site.stats.props_export')) as HTMLAnchorElement;
  const query = () => {
    const q = new URLSearchParams({ dim: dim.value, days: days.value, scope });
    if (id) q.set('id', String(id));
    for (const f of filters) if (f.dim.value && f.value.value.trim()) q.append('filter', `${f.dim.value}:${f.value.value.trim()}`);
    return q;
  };
  const run = async () => {
    const q = query();
    csv.href = `/api/v1/x/${ID}/props?${q.toString()}&format=csv`;
    try {
      const a = await api.get<PropAnswer>(`x/${ID}/props?${q.toString()}`);
      const label = opts.find((o) => o.value === a.dim)?.label ?? a.dim;
      mount(out,
        h('p', { class: 'ew-help' }, a.source === 'visits' ? t('site.stats.from_visits') : t('site.stats.from_sums')),
        a.rows.length ? h('div', { class: 'ew-table-wrap' }, h('table', { class: 'ew-table' }, h('caption', null, label),
          h('thead', null, h('tr', null, h('th', { scope: 'col' }, label), h('th', { scope: 'col' }, t('site.stats.count')))),
          h('tbody', null, ...a.rows.map((r) => h('tr', null, h('th', { scope: 'row' }, r.value), h('td', null, String(r.count)))))))
          : h('p', null, t('site.stats.none')),
        a.hidden ? h('p', { class: 'ew-help' }, t('site.stats.hidden_values', { n: String(a.hidden), min: String(a.min_count) })) : '',
        // values from a database of IP ranges, or filtered by one: its notice (CC BY 4.0)
        [a.dim, ...filters.map((f) => f.dim.value)].some((d) => GEO_DIMS.includes(d)) ? h('p', { class: 'ew-help' }, h('a', { href: 'https://db-ip.com' }, 'IP Geolocation by DB-IP'), ' (CC BY 4.0)') : '');
    } catch (e) { mount(out, h('p', { role: 'alert' }, errorText(e))); }
  };
  const form = h('form', { class: 'ew-form' },
    field(t('site.stats.prop'), dim), field(t('site.stats.days'), days),
    h('fieldset', null, h('legend', null, t('site.stats.narrow')),
      ...filters.map((f, i) => h('div', { class: 'ew-form-row' },
        field(t('site.stats.filter_prop', { n: String(i + 1) }), f.dim), field(t('site.stats.filter_value', { n: String(i + 1) }), f.value)))),
    h('div', { class: 'ew-form-actions' }, button(t('site.stats.show'), () => undefined, { type: 'submit', variant: 'primary' })));
  form.addEventListener('submit', (ev) => { ev.preventDefault(); void run(); });
  void run();
  return h('section', { class: 'ews-props' }, h('h2', null, t('site.stats.props')), h('p', { class: 'ew-help' }, t('site.stats.props_help')), form, h('p', null, csv), out);
}

/** The numbers of the area of statistics, on their own page (with the permission to see statistics). */
function areaWidget(el: HTMLElement): void {
  if (!hasPerm(`${ID}.view`)) return;
  const category = Number(el.dataset.category);
  el.replaceChildren(propsPanel(category ? 'category' : 'site', category || 0));
}

export function register(): void {
  registerEditor(ID, createInstanceEditor);
  registerWidget('site.stats.area', areaWidget);
  registerWidget('site.stats.public', publicWidget);
  // every page shown is reported; the server decides what is counted
  // the site a reader came from: only on the first page of a visit (the
  // browser keeps the first referrer for all pages the application shows),
  // only the domain, only of another site
  let first = true;
  onPageShown((p) => {
    let ref = '';
    if (first) {
      try { const u = new URL(document.referrer); if (u.host !== location.host) ref = u.hostname; } catch { /* none */ }
      first = false;
    }
    // what the device tells, only read after the consent to it
    void deviceInfo().then((device) => api.beacon(`x/${ID}/hit`, { ...p, lang: state.lang, ...(ref ? { ref } : {}), ...(device ? { device } : {}) })).catch(() => undefined);
  });
  onSearched((x) => { void api.beacon(`x/${ID}/searched`, x).catch(() => undefined); });
  registerAdminPage({ id: 'stats', area: 'content', permission: `${ID}.view`, label: () => t('site.stats.title'), order: 75, render: (el) => render(el).catch((e) => toast(errorText(e), 'error')) });
}
