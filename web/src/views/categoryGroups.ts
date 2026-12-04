// The tab "Groups" of the category settings: the groups of a category
// (decision of the project owner, 04.12.2026). Whoever has the part
// "members" creates them, fills them and says where they apply: only here,
// also below, or – with core.groups.publish – on the whole site. Every
// change is saved at once (like answering access requests); the server
// checks each one.
import { api } from '../core/api';
import { toast } from '../core/announce';
import { h, uid } from '../core/dom';
import { t } from '../core/i18n';
import { rerender } from '../core/router';
import { hasPerm } from '../core/state';
import type { Category } from '../core/types';
import { personName } from '../components/person';
import { userPicker } from '../components/subjects';
import { button, confirmDialog, errorText, field, formDialog, select, textInput } from '../components/ui';

interface CategoryGroup {
  id: number;
  name: string;
  description: string;
  scope: 'category' | 'subtree' | 'global';
  members: { id: number; display_name: string }[];
}

const SCOPES = ['category', 'subtree', 'global'] as const;

/** scopeField chooses where a group applies; global only with the permission
 * to publish groups (or when it is global already, to keep it). */
function scopeField(current: string): { el: HTMLElement; value: () => string } {
  const publish = hasPerm('core.groups.publish');
  const s = select(SCOPES.filter((x) => x !== 'global' || publish || current === 'global').map((x) => ({ value: x, label: t(`group.scope.${x}`) })), current);
  // taking a published group back needs the permission as well
  if (current === 'global' && !publish) s.disabled = true;
  return { el: field(t('group.scope'), s, { help: publish ? t('group.scope_help') : t('group.scope_help_no_publish') }), value: () => s.value };
}

/** groupDialog creates a group (g null) or changes name, description and scope. */
function groupDialog(c: Category, g: CategoryGroup | null): void {
  const name = textInput({ value: g?.name ?? '', required: true, maxlength: 100 });
  const desc = textInput({ value: g?.description ?? '', maxlength: 500 });
  const scope = scopeField(g?.scope ?? 'category');
  formDialog(g ? t('group.edit', { name: g.name }) : t('group.create'), [
    field(t('common.name'), name, { required: true, help: t('group.name_help') }), field(t('common.description'), desc), scope.el,
  ], t('common.save'), async () => {
    const body = { name: name.value, description: desc.value, scope: scope.value() };
    if (g) await api.put(`category-groups/${g.id}`, body);
    else await api.post(`categories/${c.id}/groups`, body);
    toast(t('common.saved'));
    void rerender();
  });
}

/** groupsPanel fills the tab. */
export async function groupsPanel(panel: HTMLElement, c: Category): Promise<void> {
  let list: CategoryGroup[];
  try {
    list = await api.get<CategoryGroup[]>(`categories/${c.id}/groups`);
  } catch (e) {
    panel.append(h('p', { role: 'alert' }, errorText(e)));
    return;
  }
  const status = h('p', { role: 'status', class: 'sr-only' });
  panel.append(h('p', null, t('group.help')),
    h('div', { class: 'ew-actions' }, button(t('group.create'), () => groupDialog(c, null), { variant: 'primary' })), status);
  if (!list.length) {
    panel.append(h('p', null, t('group.none')));
    return;
  }
  for (const g of list) {
    const headId = uid('group');
    const members = h('ul', { class: 'ew-member-list' }, ...g.members.map((m) => h('li', null, personName(m.display_name, m.id), ' ',
      button(t('admin.member_remove'), async () => {
        try {
          await api.del(`category-groups/${g.id}/members/${m.id}`);
          toast(t('admin.member_removed', { name: m.display_name }));
          void rerender();
        } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'link', ariaLabel: t('group.member_remove_named', { name: m.display_name, group: g.name }) }))));
    const picker = userPicker({ label: t('group.member_add_to', { group: g.name }), multiple: true });
    const add = h('form', {
      class: 'ew-form ew-inline-form',
      onsubmit: async (ev: Event) => {
        ev.preventDefault();
        const ids = picker.value().filter((id) => !g.members.some((m) => m.id === id));
        if (!ids.length) return;
        try {
          for (const id of ids) await api.put(`category-groups/${g.id}/members/${id}`, {});
          toast(t('group.members_added', { n: ids.length }));
          void rerender();
        } catch (e) { toast(errorText(e), 'error'); }
      },
    }, picker.el, button(t('group.member_add_to', { group: g.name }), () => undefined, { type: 'submit', variant: 'secondary' }));
    panel.append(h('section', { class: 'ew-section ew-category-group', 'aria-labelledby': headId },
      h('h2', { id: headId }, g.name),
      g.description ? h('p', null, g.description) : null,
      h('p', { class: 'ew-help' }, t(`group.scope_note.${g.scope}`)),
      h('div', { class: 'ew-actions' },
        button(t('common.edit'), () => groupDialog(c, g), { variant: 'link', ariaLabel: t('admin.edit_named', { name: g.name }) }),
        button(t('common.delete'), async () => {
          if (!(await confirmDialog(t('group.delete_confirm', { name: g.name }), t('common.delete'), true))) return;
          try {
            await api.del(`category-groups/${g.id}`);
            status.textContent = t('group.deleted', { name: g.name });
            void rerender();
          } catch (e) { toast(errorText(e), 'error'); }
        }, { variant: 'link', ariaLabel: t('admin.delete_named', { name: g.name }) })),
      h('h3', null, t('admin.members')),
      g.members.length ? members : h('p', null, t('admin.no_members')),
      add));
  }
}
