// Lists from sources of SDK plugins (plan-sdk-quellenarten-technik.md;
// the block in internal/app/sdksources.go): the page holds a placeholder
// with data-source-list. Here the browser of a signed-in reader asks the
// wiki for that block alone; the wiki asks the plugin with the reader's
// call token and answers the checked list (server-rendered and escaped,
// like the page). A status line for screen readers says once that the
// list is loading, then that it is there, empty or not reachable. A list
// kept for the reader (data-source-state "kept") is shown at once with its
// date; with data-source-refresh the browser asks once more for the list
// read anew (fresh=1) and says when it is updated.
import { api, qs } from './api';
import { state } from './state';
import { t } from './i18n';

/** Fills the lists from sources below root (each only once). */
export function hydrateSourceLists(root: ParentNode): void {
  root.querySelectorAll<HTMLElement>('[data-source-list]').forEach((el) => {
    el.removeAttribute('data-source-list');
    const id = Number(el.dataset.element) || 0;
    const box = el.closest<HTMLElement>('.ew-macro[data-macro-index]');
    const index = Number(box?.dataset.macroIndex) || 0;
    if (id < 1 || index < 1) return;
    const status = document.createElement('p');
    status.className = 'sr-only';
    status.setAttribute('role', 'status');
    const visible = document.createElement('p');
    visible.className = 'ew-muted';
    visible.textContent = t('sourcelist.loading');
    el.replaceChildren(visible);
    el.after(status);
    el.setAttribute('aria-busy', 'true');
    status.textContent = t('sourcelist.loading');
    void load(el, status, id, index, false);
  });
}

async function load(el: HTMLElement, status: HTMLElement, id: number, index: number, fresh: boolean): Promise<void> {
  let next: HTMLElement | null = null;
  let problem = '';
  try {
    const r = await api.poll<{ html: string }>(`elements/${id}/macro/${index}${qs({ lang: state.lang, fresh: fresh ? 1 : undefined })}`);
    const tpl = document.createElement('template');
    tpl.innerHTML = r.html; // server-rendered and escaped like the element itself
    next = tpl.content.querySelector<HTMLElement>('.ew-source-list');
    // a note of the wiki instead of the list (e.g. too many lists a minute)
    problem = tpl.content.querySelector('.ew-macro-error')?.textContent?.trim() ?? '';
  } catch {
    next = null; // shown as not reachable below
  }
  if (!el.isConnected) return;
  el.removeAttribute('aria-busy');
  const how = next?.dataset.sourceState ?? '';
  if (fresh && !(next && how)) {
    // reading anew failed: the kept list stays, said once
    status.textContent = problem || t('sourcelist.stale');
    return;
  }
  if (next && how) {
    el.replaceChildren(...Array.from(next.childNodes));
    el.dataset.sourceState = how;
    if (next.dataset.sourceCount) el.dataset.sourceCount = next.dataset.sourceCount;
  } else {
    const note = document.createElement('p');
    note.className = 'ew-muted';
    note.setAttribute('role', 'note');
    note.textContent = problem || t('sourcelist.unreachable');
    el.replaceChildren(note);
    el.dataset.sourceState = 'unreachable';
  }
  const count = Number(el.dataset.sourceCount) || 0;
  switch (el.dataset.sourceState) {
    case 'loaded':
      status.textContent = t(fresh ? 'sourcelist.updated' : 'sourcelist.loaded', { count });
      break;
    case 'kept':
      status.textContent = t('sourcelist.kept', { count }) + (next?.dataset.sourceRefresh === '1' ? ` ${t('sourcelist.rereading')}` : '');
      break;
    case 'empty':
      status.textContent = t('sourcelist.empty');
      break;
    case 'stale':
      status.textContent = t('sourcelist.stale');
      break;
    default:
      status.textContent = t('sourcelist.unreachable');
  }
  // a kept list: read anew once, while it is shown
  if (!fresh && next?.dataset.sourceRefresh === '1') {
    el.setAttribute('aria-busy', 'true');
    void load(el, status, id, index, true);
  }
}
