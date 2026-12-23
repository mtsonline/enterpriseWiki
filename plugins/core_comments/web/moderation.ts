// Approval of comments: the choice on a category (settings tab), on a page
// (in the comments, for moderators) and on the whole site (administration).
import { api, button, checkbox, errorText, field, h, select, t, toast } from '@ewiki/coreplugin';

const BASE = 'x/core.comments';

interface Moderation { moderated: boolean; own: boolean | null; from: string; can_change: boolean }

/** moderationChoice shows and changes the approval of comments of one place:
 * as above, wait for approval, or visible at once. */
export async function moderationChoice(target: { category_id: number } | { element_id: number }): Promise<HTMLElement> {
  const query = 'category_id' in target ? `category=${target.category_id}` : `element=${target.element_id}`;
  const box = h('div', { class: 'ewcm-moderation' });
  const draw = (m: Moderation) => {
    const inherit = t('core.comments.moderation.inherit', { value: t(m.moderated ? 'core.comments.moderation.yes' : 'core.comments.moderation.no') });
    const sel = select([
      { value: '', label: m.own === null ? inherit : t('core.comments.moderation.above') },
      { value: 'on', label: t('core.comments.moderation.on') },
      { value: 'off', label: t('core.comments.moderation.off') },
    ], m.own === null ? '' : m.own ? 'on' : 'off');
    sel.disabled = !m.can_change;
    const save = button(t('common.save'), async () => {
      try {
        const v = sel.value === '' ? null : sel.value === 'on';
        const next = await api.put<Moderation>(`${BASE}/moderation`, { ...target, moderated: v });
        toast(t('core.comments.moderation_saved'));
        draw(next);
      } catch (e) { toast(errorText(e), 'error'); }
    });
    save.disabled = !m.can_change;
    box.replaceChildren(field(t('core.comments.moderation'), sel, { help: t('core.comments.moderation_help') }), h('div', { class: 'ew-actions' }, save));
  };
  try { draw(await api.get<Moderation>(`${BASE}/moderation?${query}`)); } catch (e) { box.replaceChildren(h('p', { class: 'ew-field-error' }, errorText(e))); }
  return box;
}

/** sitePage is the page of the administration: the setting of the whole site. */
export async function sitePage(main: HTMLElement): Promise<void> {
  const s = await api.get<{ moderation: boolean; enabled: boolean }>(`${BASE}/settings`);
  // off for the whole site: no page or category can switch them on
  const enabled = checkbox(t('core.comments.site_enabled'), s.enabled, { help: t('core.comments.site_enabled_help') });
  const on = checkbox(t('core.comments.site_moderation'), s.moderation, { help: t('core.comments.site_moderation_help') });
  const f = h('form', { class: 'ew-form', novalidate: true }, enabled.el, on.el,
    h('div', { class: 'ew-form-actions' }, button(t('common.save'), () => undefined, { type: 'submit', variant: 'primary' })));
  f.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      await api.put(`${BASE}/settings`, { moderation: on.input.checked, enabled: enabled.input.checked });
      toast(t('core.comments.moderation_saved'));
    } catch (e) { toast(errorText(e), 'error'); }
  });
  main.replaceChildren(h('div', { class: 'ew-page-header' }, h('h1', null, t('core.comments.admin'))), f);
}
