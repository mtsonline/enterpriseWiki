// E-mail addresses in content come encoded from the server (hidden from
// robots that collect them, internal/content/mailhide.go): here they are put
// together again before the page is shown, so readers and screen readers
// get them as written. Only mailto links and addresses are restored;
// anything else in the attribute is ignored.
const mailRe = /^[A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9-]{1,63}(\.[A-Za-z0-9-]{1,63})+$/;

function decode(enc: string): string | null {
  try {
    const bytes = Uint8Array.from(atob(enc), (c) => c.charCodeAt(0));
    return [...new TextDecoder().decode(bytes)].reverse().join('');
  } catch {
    return null;
  }
}

/** Restores the hidden e-mail addresses below root. */
export function hydrateMails(root: ParentNode): void {
  root.querySelectorAll<HTMLElement>('[data-ew-mail]').forEach((el) => {
    const v = decode(el.dataset.ewMail ?? '');
    el.removeAttribute('data-ew-mail');
    if (v === null) return;
    if (el instanceof HTMLAnchorElement) {
      const addr = v.slice(7).split('?')[0];
      if (v.toLowerCase().startsWith('mailto:') && addr.split(',').every((a) => mailRe.test(decodeURIComponent(a)))) el.href = v;
      return;
    }
    if (mailRe.test(v)) {
      el.textContent = v;
      el.classList.remove('ew-mail');
    }
  });
}
