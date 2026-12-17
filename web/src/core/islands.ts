// Live blocks of SDK plugins in pages (plan-sdk-oberflaeche-inseln-technik.md;
// the wrapper in internal/app/sdkmacros.go): the page holds the block's HTML
// for everyone (print, search, without JavaScript) inside
// <div class="ew-island" data-island="<plugin>/<view>" data-element="<id>">.
// For a signed-in reader the browser draws the block's view there when it
// comes into view, naming only the page and the number of the block in it;
// the wiki reads the block's settings from the page as the reader may see
// it (internal/app/sdkviews.go islandParams). If the view cannot be shown,
// the HTML stays.
import { state } from './state';


/** Draws the views of the live blocks below root (each only once). */
export function hydrateIslands(root: ParentNode): void {
  if (!state.user) return; // views of plugins are for signed-in readers
  // at most this many a page (core.plugins.sdk_islands_per_page); the rest keep their HTML
  const maxIslands = state.site?.islands_per_page ?? 20;
  let drawn = 0;
  root.querySelectorAll<HTMLElement>('.ew-island[data-island]').forEach((el) => {
    const [plugin, view] = (el.dataset.island ?? '').split('/');
    el.removeAttribute('data-island');
    const element = Number(el.dataset.element) || 0;
    const index = Number(el.closest<HTMLElement>('.ew-macro[data-macro-index]')?.dataset.macroIndex) || 0;
    if (!plugin || !view || element < 1 || index < 1 || ++drawn > maxIslands) return;
    const seen = new IntersectionObserver((entries) => {
      if (!entries.some((en) => en.isIntersecting)) return;
      seen.disconnect();
      void draw(el, plugin, view, element, index);
    });
    seen.observe(el);
  });
}

async function draw(el: HTMLElement, plugin: string, view: string, element: number, index: number): Promise<void> {
  const { showPluginView } = await import('./pluginviews');
  const box = document.createElement('div');
  box.className = 'ew-plugin-view';
  box.hidden = true;
  el.append(box);
  await showPluginView(box, plugin, view, JSON.stringify({ element, index }));
  if (!el.isConnected) return;
  if (box.querySelector('.ew-notice--error')) {
    box.remove(); // not available: the block's HTML stays
    return;
  }
  for (const c of Array.from(el.children)) if (c !== box) (c as HTMLElement).hidden = true;
  box.hidden = false;
}
