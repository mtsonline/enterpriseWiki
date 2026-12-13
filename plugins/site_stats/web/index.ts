// Statistics: every page and category shown is reported to the server,
// which counts it as the administration set (anonymous sums by default;
// with consent where asked for). The page under Administration → Content
// holds the settings and the counts; a page of the list opens its reads
// per day and, with the permission, who read it (only people who agreed).
import {
  api, button, errorText, fmtDate, h, hasPerm, mount, onPageShown, onSearched, openDialog, pageHeader, pluginSettingsForm, registerAdminPage, registerWidget, select, state, t, toast,
} from '@ewiki/coreplugin';

const ID = 'site.stats';

interface Day { day: string; guests: number; users: number }
interface Top { id: number; titles: Record<string, string>; count: number }
interface DimCount { value: string; count: number }
interface Summary { days: number; per_day: Day[]; top: Top[]; downloads: Top[]; media_downloads?: Top[]; dims: Record<string, DimCount[]>; geo?: Record<string, boolean> }

/** the kinds of counts besides the pages, in the order shown */
const DIMS = ['referrer', 'device', 'lang', 'country', 'asn', 'search', 'search_none'] as const;
interface Reader { user_id: number; name: string; days: string[] }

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
function dimTable(dim: string, rows: DimCount[], geo?: Record<string, boolean>): HTMLElement {
  const name = t(`site.stats.dim.${dim}`);
  // countries and networks: only with an uploaded database, whose notice is shown (CC-BY)
  if ((dim === 'country' || dim === 'asn') && !geo?.[dim]) {
    return h('section', { class: 'ew-section' }, h('h3', null, name), h('p', null, t('site.stats.geo_none')));
  }
  const label = (v: string) => (dim === 'device' ? t(`site.stats.device.${v}`) : v);
  return h('section', { class: 'ew-section' }, h('h3', null, name),
    rows.length ? h('div', { class: 'ew-table-wrap' }, h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, name),
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, name), h('th', { scope: 'col' }, t('site.stats.count')))),
      h('tbody', null, ...rows.map((r) => h('tr', null, h('th', { scope: 'row' }, label(r.value)), h('td', null, String(r.count)))))))
      : h('p', null, t('site.stats.none')),
    dim === 'country' || dim === 'asn' ? h('p', { class: 'ew-help' }, t('site.stats.geo_notice')) : null);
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

async function render(el: HTMLElement): Promise<void> {
  const modes = [
    { value: 'count', label: t('site.stats.mode_count') }, { value: 'consent', label: t('site.stats.mode_consent') }, { value: 'off', label: t('site.stats.mode_off') },
  ];
  const form = await pluginSettingsForm(ID, [
    { key: 'guests', label: t('site.stats.guests'), type: 'select', options: modes, help: t('site.stats.consent_hint') },
    { key: 'users', label: t('site.stats.users'), type: 'select', options: modes },
    { key: 'readers', label: t('site.stats.readers'), type: 'bool', help: t('site.stats.readers_help') },
    { key: 'respect_gpc', label: t('site.stats.respect_gpc'), type: 'bool', default: true, help: t('site.stats.respect_gpc_help') },
    { key: 'count_bots', label: t('site.stats.count_bots'), type: 'bool', help: t('site.stats.count_bots_help') },
    { key: 'count_downloads', label: t('site.stats.count_downloads'), type: 'bool', default: true, help: t('site.stats.count_downloads_help') },
    { key: 'count_referrer', label: t('site.stats.count_referrer'), type: 'bool', default: true, help: t('site.stats.count_referrer_help') },
    { key: 'count_device', label: t('site.stats.count_device'), type: 'bool', default: true },
    { key: 'count_lang', label: t('site.stats.count_lang'), type: 'bool', default: true },
    { key: 'count_country', label: t('site.stats.count_country'), type: 'bool', default: true },
    { key: 'count_asn', label: t('site.stats.count_asn'), type: 'bool', default: true },
    { key: 'geo_country', label: t('site.stats.geo_country'), type: 'file', accept: '.mmdb', help: t('site.stats.geo_help') },
    { key: 'geo_asn', label: t('site.stats.geo_asn'), type: 'file', accept: '.mmdb', help: t('site.stats.geo_help') },
    { key: 'count_search', label: t('site.stats.count_search'), type: 'bool', default: true, help: t('site.stats.count_search_help') },
    { key: 'exclude_groups', label: t('site.stats.exclude_groups'), type: 'groups' },
  ], t('site.stats.settings'));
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
  mount(el, pageHeader(t('site.stats.title')), h('p', null, t('site.stats.help')), form.el,
    h('h2', null, t('site.stats.per_day')), h('label', null, `${t('site.stats.days')} `, days), h('p', null, csv), out);
  await load();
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

export function register(): void {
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
    void api.beacon(`x/${ID}/hit`, { ...p, lang: state.lang, ...(ref ? { ref } : {}) }).catch(() => undefined);
  });
  onSearched((x) => { void api.beacon(`x/${ID}/searched`, x).catch(() => undefined); });
  registerAdminPage({ id: 'stats', area: 'content', permission: `${ID}.view`, label: () => t('site.stats.title'), order: 75, render: (el) => render(el).catch((e) => toast(errorText(e), 'error')) });
}
