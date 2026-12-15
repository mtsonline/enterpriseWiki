// Link previews shown only to those allowed (block "link-preview", mode
// "viewer"; plan-sdk-linkvorschau-technik.md): the server renders the
// address as a link with data-link-preview; here the browser of a
// signed-in reader asks the wiki for the preview, which the wiki reads
// with the reader's own connection. Without one, or when the plugin does
// not answer, the block stays a link. Only text is shown (textContent).
import { api } from './api';

interface Preview {
  title: string;
  description: string;
  status: string;
}

/** Fills the link previews below root (each only once). */
export function hydrateLinkPreviews(root: ParentNode): void {
  root.querySelectorAll<HTMLElement>('[data-link-preview]').forEach((el) => {
    const url = el.dataset.linkPreview ?? '';
    const id = Number(el.dataset.element) || 0;
    el.removeAttribute('data-link-preview');
    if (!url || id < 1) return;
    void api
      .poll<{ preview: Preview | null }>(`/api/v1/link-previews?element=${id}&url=${encodeURIComponent(url)}`)
      .then((r) => {
        const p = r.preview;
        if (!p || !el.isConnected) return;
        const link = document.createElement('a');
        link.className = 'ew-link-preview-title';
        link.href = url;
        link.rel = 'noopener noreferrer';
        link.target = '_blank';
        link.textContent = p.title || url;
        const parts: Node[] = [link];
        if (p.status) {
          const badge = document.createElement('span');
          badge.className = 'ew-badge';
          badge.textContent = p.status;
          parts.push(document.createTextNode(' '), badge);
        }
        if (p.description) {
          const text = document.createElement('p');
          text.className = 'ew-link-preview-text';
          text.textContent = p.description;
          parts.push(text);
        }
        el.classList.add('ew-link-preview-card');
        el.replaceChildren(...parts);
      })
      .catch(() => {
        // the link stays: no preview is not an error of the page
      });
  });
}
