// Administration → Content → Website: the category Website (category 0,
// decisions of the project owner, 01.12.2026). It holds what belongs to the
// whole website, beside the tree. Its rules apply to every category without
// rules on its path; by default it has none, so only the administration
// sees it. This page explains that and leads to its content, its rules and
// its placement (the placement of the whole website).
import { h } from '../core/dom';
import { t } from '../core/i18n';

export function websiteAdmin(panel: HTMLElement): void {
  panel.replaceChildren(
    h('h1', null, t('admin.website')),
    h('p', null, t('site.help')),
    h('p', { class: 'ew-notice ew-notice--info', role: 'note' }, t('site.rules_note')),
    h('ul', { class: 'ew-plain-list' },
      h('li', null, h('a', { href: '/c/0' }, t('site.content'))),
      h('li', null, h('a', { href: '/c/0/settings?tab=permissions' }, t('site.rules'))),
      h('li', null, h('a', { href: '/c/0/settings?tab=placement' }, t('site.placement')))));
}
