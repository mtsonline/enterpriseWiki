// Tabs inside a dialog or section (WAI-ARIA tabs pattern): a tablist with
// arrow keys, Home and End, each tab controlling its panel; only the chosen
// panel is shown.
import { h, uid } from '../core/dom';

export interface TabItem { label: string; panel: HTMLElement }

export interface Tabs {
  /** the tablist followed by the panels */
  nodes: HTMLElement[];
  /** shows tab i (focus: move the focus to its tab) */
  choose(i: number, focus?: boolean): void;
  /** the index of the tab shown */
  current(): number;
  /** changes the visible name of tab i (e.g. to say it has changes) */
  setLabel(i: number, label: string): void;
}

/** tabs builds tabs from items; label names the tablist, initial is shown
 * first; onChoose runs after a tab is shown (e.g. to fill its panel). */
export function tabs(label: string, items: TabItem[], initial = 0, onChoose?: (i: number) => void): Tabs {
  const buttons: HTMLButtonElement[] = [];
  let shown = initial;
  const choose = (i: number, focus = false) => {
    shown = i;
    items.forEach((x, k) => {
      buttons[k].setAttribute('aria-selected', String(k === i));
      buttons[k].tabIndex = k === i ? 0 : -1;
      x.panel.hidden = k !== i;
      if (focus && k === i) buttons[k].focus();
    });
    onChoose?.(i);
  };
  for (const [i, x] of items.entries()) {
    const tid = uid('tab');
    const pid = uid('tabpanel');
    const b = h('button', { type: 'button', role: 'tab', id: tid, 'aria-controls': pid, class: 'ew-tab' }, x.label) as HTMLButtonElement;
    b.addEventListener('click', () => choose(i));
    b.addEventListener('keydown', (ev) => {
      const n = items.length;
      const next = ev.key === 'ArrowRight' ? (i + 1) % n : ev.key === 'ArrowLeft' ? (i - 1 + n) % n : ev.key === 'Home' ? 0 : ev.key === 'End' ? n - 1 : -1;
      if (next < 0) return;
      ev.preventDefault();
      choose(next, true);
    });
    x.panel.setAttribute('role', 'tabpanel');
    x.panel.id = pid;
    x.panel.setAttribute('aria-labelledby', tid);
    x.panel.tabIndex = 0;
    buttons.push(b);
  }
  choose(initial);
  return {
    nodes: [h('div', { role: 'tablist', 'aria-label': label, class: 'ew-tablist' }, ...buttons), ...items.map((x) => x.panel)],
    choose,
    current: () => shown,
    setLabel: (i, text) => { if (buttons[i].textContent !== text) buttons[i].textContent = text; },
  };
}
