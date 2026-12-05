// Carry-over of typed input: when the frame of the page is built again
// while a person is already typing (the settings of the template of a
// category arrive a moment after the page; see 'ewiki:relayout' in
// main.ts), the page is drawn anew and its fields start empty. What the
// person changed is taken over into the same fields of the new page, so
// nothing typed is lost.

/** A field whose value a person can change. */
type Field = HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement;

/** Input that cannot or must not be set from code. */
const skipped = new Set(['file', 'hidden', 'submit', 'button', 'reset', 'image']);

function fields(root: ParentNode): Field[] {
  return Array.from(root.querySelectorAll<Field>('input, textarea, select'))
    .filter((f) => !(f instanceof HTMLInputElement && skipped.has(f.type)));
}

/**
 * keyOf names a field so that the same field of the new page is found: by
 * its kind, its name or label and its position among fields of the same
 * kind and name. Not by its id: the interface numbers ids anew with every
 * drawing (uid in core/dom.ts).
 */
function keyOf(f: Field, seen: Map<string, number>): string {
  const name = f.name || f.getAttribute('aria-label') || f.labels?.[0]?.textContent?.trim() || '';
  const base = `${f.tagName}:${f instanceof HTMLInputElement ? f.type : ''}:${name}`;
  const n = seen.get(base) ?? 0;
  seen.set(base, n + 1);
  return `${base}:${n}`;
}

/** changed reports whether the person changed f (it differs from how the page drew it). */
function changed(f: Field): boolean {
  if (f instanceof HTMLSelectElement) return Array.from(f.options).some((o) => o.selected !== o.defaultSelected);
  if (f instanceof HTMLInputElement && (f.type === 'checkbox' || f.type === 'radio')) return f.checked !== f.defaultChecked;
  return f.value !== f.defaultValue;
}

/** Saved input: per field its value (or checked state). */
export type Typed = Map<string, string | boolean>;

/** typedIn collects what the person changed in the fields of root. */
export function typedIn(root: ParentNode): Typed {
  const out: Typed = new Map();
  const seen = new Map<string, number>();
  for (const f of fields(root)) {
    const key = keyOf(f, seen);
    if (!changed(f)) continue;
    out.set(key, f instanceof HTMLInputElement && (f.type === 'checkbox' || f.type === 'radio') ? f.checked : f.value);
  }
  return out;
}

/**
 * putBack sets the saved input into the same fields of root, only where
 * the new page left a field as drawn (never over what it filled in since),
 * and tells the page with an input and a change event.
 */
export function putBack(root: ParentNode, typed: Typed): void {
  if (!typed.size) return;
  const seen = new Map<string, number>();
  for (const f of fields(root)) {
    const key = keyOf(f, seen);
    const v = typed.get(key);
    if (v === undefined || changed(f)) continue;
    if (typeof v === 'boolean') {
      if (f instanceof HTMLInputElement) f.checked = v;
    } else {
      f.value = v;
    }
    f.dispatchEvent(new Event('input', { bubbles: true }));
    f.dispatchEvent(new Event('change', { bubbles: true }));
  }
}

/**
 * keepTyped puts the saved input back into root now and again whenever a
 * part of the page is drawn anew a moment later (a part that loads its data
 * itself, such as the comments, may replace its fields after the page is
 * shown). It stops once the person types or clicks there, or after ms.
 */
export function keepTyped(root: HTMLElement, typed: Typed, ms = 5000): void {
  if (!typed.size) return;
  putBack(root, typed);
  const observer = new MutationObserver(() => putBack(root, typed));
  const stop = () => {
    observer.disconnect();
    clearTimeout(timer);
    root.removeEventListener('keydown', byPerson, true);
    root.removeEventListener('pointerdown', byPerson, true);
  };
  // from the first own action of the person on, what is on the page counts
  const byPerson = (ev: Event) => { if (ev.isTrusted) stop(); };
  const timer = setTimeout(stop, ms);
  root.addEventListener('keydown', byPerson, true);
  root.addEventListener('pointerdown', byPerson, true);
  observer.observe(root, { childList: true, subtree: true });
}
