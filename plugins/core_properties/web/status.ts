// The macro "status" with a property (plan "Umschaltbarer Status", part 4):
// the server renders the current value; here a free colour is applied and,
// for whoever may switch it, the value becomes a button with a menu of the
// choices. Switching stores the value of the page or of its block without
// a new version of the page; the server checks the rights again and tells
// the watchers of the page.
import { api, checkbox, errorText, field, h, registerMacroParamControl, select, showPropertyChanges, state, t, textOn, toast } from '@ewiki/coreplugin';
import { BASE, choiceLabel, type Choice, type Def } from './model';

interface BlocksResponse { values: Record<string, Record<string, unknown>>; defs: Record<string, { label: string; type: string; options: { choices?: Choice[] }; can_edit: boolean }> }

/** applies a free colour (#rrggbb) with black or white text */
function paint(el: HTMLElement, color: string | undefined): void {
  const free = /^#[0-9a-f]{6}$/i.test(color ?? '');
  el.className = el.className.replace(/\bew-status--[a-z]+\b/g, '').trim() + ` ew-status--${free ? 'free' : color || 'grey'}`;
  el.style.backgroundColor = free ? (color as string) : '';
  el.style.color = free ? textOn(color as string) : '';
}

/** the visible value with the name of the property for screen readers */
function fill(el: HTMLElement, name: string, label: string): void {
  el.replaceChildren(h('span', { class: 'sr-only' }, `${name}: `), label || '—');
}

/** Turns a server-rendered status into its interactive form. */
export function statusWidget(el: HTMLElement): void {
  paint(el, el.dataset.color);
  if (el.dataset.ewpropEdit !== '1') return;
  const element = Number(el.dataset.ewpropElement);
  const key = el.dataset.ewpropStatus ?? '';
  const block = el.dataset.ewpropBlock ?? '';
  const name = el.querySelector('.sr-only')?.textContent?.replace(/:\s*$/, '') ?? key;
  let value = el.dataset.ewpropValue ?? '';
  let current = (el.textContent ?? '').replace(`${name}: `, '');
  const btn = h('button', { type: 'button', class: `${el.className} ewprop-status-button`, 'aria-haspopup': 'true', 'aria-expanded': 'false' }) as HTMLButtonElement;
  const named = () => btn.setAttribute('aria-label', t('props.status_change', { name, value: current || '—' }));
  fill(btn, name, current);
  named();
  paint(btn, el.dataset.color);
  const wrap = h('span', { class: 'ewprop-status-wrap' }, btn);
  el.replaceWith(wrap);
  let menu: HTMLElement | null = null;
  const close = (focus: boolean) => {
    menu?.remove();
    menu = null;
    btn.setAttribute('aria-expanded', 'false');
    if (focus) btn.focus();
  };
  const choose = async (c: Choice) => {
    close(true);
    if (c.value === value) return;
    const values = { [key]: c.value };
    try {
      if (block) await api.put(`${BASE}/elements/${element}/blocks/${encodeURIComponent(block)}`, { values });
      else showPropertyChanges(await api.put(`${BASE}/elements/${element}`, { values }));
      value = c.value;
      current = choiceLabel(c, c.value);
      fill(btn, name, current);
      paint(btn, c.color);
      named();
      toast(t('props.status_switched', { name, value: current }));
    } catch (e) {
      toast(errorText(e), 'error');
    }
  };
  btn.addEventListener('click', async () => {
    if (menu) { close(true); return; }
    let r: BlocksResponse;
    try {
      r = await api.get<BlocksResponse>(`${BASE}/elements/${element}/blocks?keys=${encodeURIComponent(key)}&lang=${encodeURIComponent(state.lang)}`);
    } catch (e) {
      toast(errorText(e), 'error');
      return;
    }
    const choices = r.defs[key]?.options.choices ?? [];
    const items = choices.map((c) => {
      const b = h('button', { type: 'button', role: 'menuitemradio', 'aria-checked': String(c.value === value), tabindex: '-1', class: 'ewprop-status-item' }, choiceLabel(c, c.value)) as HTMLButtonElement;
      b.addEventListener('click', () => void choose(c));
      return b;
    });
    menu = h('div', { role: 'menu', class: 'ewprop-status-menu', 'aria-label': name }, ...items);
    wrap.append(menu);
    btn.setAttribute('aria-expanded', 'true');
    (items.find((b) => b.getAttribute('aria-checked') === 'true') ?? items[0])?.focus();
    // keyboard: arrows move, Home/End jump, Escape and Tab close
    menu.addEventListener('keydown', (ev) => {
      const i = items.indexOf(document.activeElement as HTMLButtonElement);
      if (ev.key === 'ArrowDown' || ev.key === 'ArrowUp') {
        ev.preventDefault();
        items[(i + (ev.key === 'ArrowDown' ? 1 : items.length - 1)) % items.length]?.focus();
      } else if (ev.key === 'Home' || ev.key === 'End') {
        ev.preventDefault();
        items[ev.key === 'Home' ? 0 : items.length - 1]?.focus();
      } else if (ev.key === 'Escape') {
        ev.preventDefault();
        close(true);
      } else if (ev.key === 'Tab') {
        close(false);
      }
    });
  });
  // a click elsewhere closes the menu
  document.addEventListener('click', (ev) => { if (menu && !wrap.contains(ev.target as Node)) close(false); });
}

/** a new id of a block: lower-case letters and digits, as the server allows */
function newBlockId(): string {
  const a = new Uint8Array(6);
  crypto.getRandomValues(a);
  return 's' + Array.from(a, (b) => b.toString(36).padStart(2, '0')).join('').slice(0, 10);
}

/**
 * The controls of the macro dialog of "status": the status property (the
 * status definitions that apply in the category of the page, and one's own
 * personal ones; empty keeps the fixed text) and whether this place has a
 * value of its own (a table row, for example: then it gets an id).
 */
export function registerStatusControls(): void {
  registerMacroParamControl('properties.status-property', (value, ctx) => {
    const sel = select([{ value: '', label: t('props.status_fixed') }], value) as HTMLSelectElement;
    void (async () => {
      try {
        const [shared, own] = await Promise.all([
          api.get<{ defs: Def[] }>(`${BASE}/defs${ctx.categoryId ? `?category=${ctx.categoryId}` : ''}`),
          api.get<{ defs: Def[] }>(`${BASE}/me/defs`),
        ]);
        const name = (d: Def) => d.labels[state.lang] || d.labels.en || Object.values(d.labels)[0] || d.key;
        for (const d of [...shared.defs, ...own.defs].filter((x) => x.type === 'status')) {
          sel.append(h('option', { value: d.key }, d.owner_id ? t('props.status_mine', { name: name(d) }) : name(d)));
        }
        sel.value = value;
        // a key the list does not offer (a personal status of someone else) stays as it is
        if (value && sel.value !== value) sel.append(h('option', { value, selected: '' }, value));
      } catch (e) {
        toast(errorText(e), 'error');
      }
    })();
    return { el: field(ctx.label, sel, { help: t('props.status_property_help') }), get: () => sel.value };
  });
  registerMacroParamControl('properties.status-block', (value, ctx) => {
    const box = checkbox(t('props.status_own_value'), !!value);
    let id = value;
    return {
      el: h('div', null, box.el, h('p', { class: 'ew-help' }, t('props.status_own_value_help'))),
      get: () => {
        if (!box.input.checked || !ctx.params().property) return '';
        id ||= newBlockId();
        return id;
      },
    };
  });
}
