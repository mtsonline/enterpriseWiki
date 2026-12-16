// Preview pictures that SDK plugins made of files the wiki does not show
// itself (plan-sdk-vorschaubilder-technik.md; internal/app/sdkpreviews.go).
// A file on a page (core.attachment) of such a type holds a placeholder
// with data-file-preview. Here the browser asks whether there is a
// preview the reader may see; only then the picture appears, with its size
// reserved before it loads and a line naming the plugin that made it.
import { api } from './api';
import { state } from './state';
import { t } from './i18n';

interface PreviewInfo {
  plugin: string;
  plugin_name?: Record<string, string>;
  width: number;
  height: number;
  src: string;
}

/** Fills the file previews below root (each only once). */
export function hydrateFilePreviews(root: ParentNode): void {
  root.querySelectorAll<HTMLElement>('[data-file-preview]').forEach((el) => {
    const hash = el.dataset.filePreview ?? '';
    el.removeAttribute('data-file-preview');
    if (!/^[0-9a-f]{64}$/.test(hash)) return;
    void show(el, hash);
  });
}

async function show(el: HTMLElement, hash: string): Promise<void> {
  let info: PreviewInfo;
  try {
    info = await api.get<PreviewInfo>(`/api/v1/files/${hash}/preview-info`);
  } catch {
    return; // no preview (yet), or not for this reader: nothing to show
  }
  if (!(info.width > 0 && info.height > 0) || info.src !== `/api/v1/files/${hash}/preview`) return;
  const plugin = info.plugin_name?.[state.lang] || info.plugin_name?.en || info.plugin;
  const name = el.dataset.fileName ?? '';
  const img = document.createElement('img');
  img.className = 'ew-file-preview-img';
  img.width = info.width;
  img.height = info.height;
  img.loading = 'lazy';
  img.alt = t('filepreview.alt', { name });
  img.src = info.src;
  const by = document.createElement('p');
  by.className = 'ew-muted ew-file-preview-by';
  by.textContent = t('filepreview.by', { plugin });
  el.replaceChildren(img, by);
}
