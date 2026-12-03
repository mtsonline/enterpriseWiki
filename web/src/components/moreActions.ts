// "More actions": a button that shows and hides a short list of actions
// below it (WAI-ARIA disclosure; no menu role, so screen readers announce
// plain buttons). Escape closes it and returns to the button; leaving it
// with the keyboard or choosing an action closes it too.
import { h, uid } from '../core/dom';

/** moreActions builds the button and its list; actions are buttons or
 * links (null entries are left out). */
export function moreActions(label: string, actions: (HTMLElement | null)[]): HTMLElement | null {
  const list = actions.filter((a): a is HTMLElement => !!a);
  if (!list.length) return null;
  const id = uid('more');
  const btn = h('button', { type: 'button', class: 'ew-btn ew-btn--secondary ew-more-button', 'aria-expanded': 'false', 'aria-controls': id },
    label, h('span', { class: 'ew-more-caret', 'aria-hidden': 'true' })) as HTMLButtonElement;
  const panel = h('ul', { id, class: 'ew-more-panel', hidden: true }, ...list.map((a) => h('li', null, a)));
  const box = h('div', { class: 'ew-more' }, btn, panel);
  const setOpen = (open: boolean) => {
    btn.setAttribute('aria-expanded', String(open));
    panel.hidden = !open;
  };
  btn.addEventListener('click', () => {
    const open = btn.getAttribute('aria-expanded') !== 'true';
    setOpen(open);
    if (open) panel.querySelector<HTMLElement>('button, a')?.focus();
  });
  // an action chosen: the list closes (the action may open a dialog)
  panel.addEventListener('click', (ev) => { if ((ev.target as HTMLElement).closest('button, a')) setOpen(false); });
  box.addEventListener('keydown', (ev) => {
    if (ev.key !== 'Escape' || panel.hidden) return;
    ev.preventDefault();
    ev.stopPropagation();
    setOpen(false);
    btn.focus();
  });
  box.addEventListener('focusout', (ev) => {
    if (!box.contains(ev.relatedTarget as Node | null)) setOpen(false);
  });
  return box;
}
