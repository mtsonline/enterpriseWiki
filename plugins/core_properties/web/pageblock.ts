// The block "Page properties" (macro pageproperties): the server writes the
// values as text (also without script); this widget shows them formatted
// like the properties above the content (links, status labels, dates), with
// the same choice: the properties the reader may see, all or the chosen
// ones in their order.
import { api, h, qs, state } from '@ewiki/coreplugin';
import { BASE, formatValue, type Props, type Shown } from './model';

interface BlockConfig { show?: string; keys?: string; layout?: string; labels?: string; empty?: string; page?: string }

const has = (x: Shown) => !(x.value === null || x.value === undefined || x.value === '' || (Array.isArray(x.value) && !x.value.length));

export async function pageBlockWidget(root: HTMLElement): Promise<void> {
  const id = Number(root.dataset.element);
  if (!id) return;
  let cfg: BlockConfig;
  try { cfg = JSON.parse(root.dataset.config || '{}') as BlockConfig; } catch { return; }
  let data: Props;
  try { data = await api.get<Props>(`${BASE}/elements/${id}${qs({ lang: state.lang })}`); } catch { return; }
  const withEmpty = cfg.empty === 'true';
  let items: Shown[];
  if (cfg.show === 'selected') {
    const by = new Map(data.items.map((x) => [x.key, x]));
    items = (cfg.keys ?? '').split(',').map((k) => by.get(k.trim().toLowerCase())).filter((x): x is Shown => !!x && (withEmpty || has(x)));
  } else {
    items = data.items.filter((x) => withEmpty || has(x));
  }
  const old = root.querySelector('.ewprop-block-body');
  if (!old || !items.length) return; // the text of the server stays
  const labels = cfg.labels !== 'false';
  const val = (x: Shown) => formatValue(x.type, x.value, x.options, data.refs, x.html);
  const layout = cfg.layout === 'inline' || cfg.layout === 'list' ? cfg.layout : 'table';
  let body: Node;
  if (layout === 'inline') {
    body = h('p', { class: 'ewprop-inline' }, ...items.flatMap((x, i) => [i ? ' · ' : '', labels ? h('span', { class: 'ewprop-inline-label' }, `${x.label}: `) : '', val(x)]));
  } else if (!labels) { // without names: a list of the values
    body = h('ul', { class: 'ewprop-values' }, ...items.map((x) => h('li', null, val(x))));
  } else if (layout === 'table') {
    body = h('table', { class: 'ew-table' }, h('tbody', null, ...items.map((x) => h('tr', null, h('th', { scope: 'row' }, x.label), h('td', null, val(x))))));
  } else {
    body = h('dl', { class: 'ewprop-list' }, ...items.flatMap((x) => [h('dt', null, x.label), h('dd', null, val(x))]));
  }
  old.replaceChildren(body);
}
