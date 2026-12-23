// Switches of features such as comments and reactions on a page or a
// category (content.Switches on the server; decision of 22.12.2026): as
// above, on or off. Off for the whole site cannot be overruled here.
import { api } from '../core/api';
import { h } from '../core/dom';
import { pick, t } from '../core/i18n';
import { state } from '../core/state';
import { field, select } from './ui';

/** A feature on one page or category, as the server describes it. */
export interface SwitchState { id: string; labels: Record<string, string>; own: boolean | null; on: boolean; from: 'element' | 'category' | 'site' | 'default' }

export interface SwitchesEditor {
  el: HTMLElement;
  dirty: () => boolean;
  /** Stores the changes on the element or category id (after it was created, for a new page). */
  saveTo: (id: number) => Promise<void>;
}

/**
 * switchesEditor offers one choice per feature. For a page: element (null
 * for a new page, then the switches of its category are shown and stored
 * once the page exists); for a category: category.
 */
export async function switchesEditor(target: { element: number | null; category: number } | { category: number; kind: 'category' }): Promise<SwitchesEditor | null> {
  const isCategory = 'kind' in target;
  const elementId = isCategory ? null : target.element;
  let list: SwitchState[];
  try {
    list = await api.get<SwitchState[]>(elementId ? `elements/${elementId}/switches` : `categories/${target.category}/switches`);
  } catch { return null; }
  if (!list.length) return null;
  // a new page has no own switches yet: what counts comes from its category
  if (!isCategory && !elementId) list = list.map((s) => ({ ...s, own: null }));
  const lang = state.lang;
  const value = (own: boolean | null) => (own === null ? '' : own ? 'on' : 'off');
  const controls = list.map((s) => {
    const name = pick(s.labels, lang, 'en');
    const above = t(isCategory ? 'switch.inherit_category' : 'switch.inherit_page', { value: t(s.on && s.from !== 'site' ? 'switch.state_on' : 'switch.state_off') });
    const sel = select([
      { value: '', label: s.own === null ? above : t(isCategory ? 'switch.as_above' : 'switch.as_category') },
      { value: 'on', label: t('switch.on') },
      { value: 'off', label: t('switch.off') },
    ], value(s.own));
    const site = s.from === 'site';
    sel.disabled = site;
    return { s, sel, el: field(name, sel, { help: site ? t('switch.site_off') : t('switch.help') }) };
  });
  const changed = () => controls.filter((c) => c.sel.value !== value(c.s.own));
  return {
    el: h('div', { class: 'ew-switches' }, ...controls.map((c) => c.el)),
    dirty: () => changed().length > 0,
    saveTo: async (id: number) => {
      const diff = changed();
      if (!diff.length) return;
      const body = Object.fromEntries(diff.map((c) => [c.s.id, c.sel.value === '' ? null : c.sel.value === 'on']));
      const next = await api.put<SwitchState[]>(isCategory ? `categories/${id}/switches` : `elements/${id}/switches`, body);
      for (const c of controls) c.s = next.find((x) => x.id === c.s.id) ?? c.s;
    },
  };
}
