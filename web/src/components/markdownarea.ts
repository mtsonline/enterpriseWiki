// A field for short Markdown (the description of a category …) written
// with the editor of the wiki: the visual editor or Markdown, with a small
// set of buttons. The field is a textarea that the editor replaces once it
// has loaded; the textarea keeps the Markdown, so a form reads it as from
// any other field, and without the editor (it did not load) the person
// writes Markdown in it.
import { h } from '../core/dom';

/** the buttons of a short text: formatting of text, links, lists, quotes */
export const SHORT_TEXT_TOOLS = ['strong', 'em', 'strike', 'code', 'link', 'bullet', 'ordered', 'quote', 'undo', 'redo'];

/** the buttons of a Markdown field of a plugin (SDK type markdown): also
 * headings, tables and pictures of the media library */
export const FIELD_TOOLS = ['block', ...SHORT_TEXT_TOOLS.slice(0, -2), 'table', 'image', 'undo', 'redo'];

/**
 * markdownArea returns the textarea of the field (give it to field() like
 * any control); the editor takes its place as soon as both are on the page.
 */
export function markdownArea(opts: { value?: string; lang?: string; rows?: number; tools?: string[] } = {}): HTMLTextAreaElement {
  // (the same as textArea of ui.ts, which uses this file)
  const ta = h('textarea', { class: 'ew-input ew-markdownarea-plain', rows: opts.rows ?? 4, lang: opts.lang });
  ta.value = opts.value ?? '';
  let tries = 0;
  const mount = (mod: typeof import('../editor/editor')) => {
    // the form is built first, then shown: wait until the field is there
    if (!ta.isConnected) {
      if (++tries < 60) requestAnimationFrame(() => mount(mod));
      return;
    }
    const label = document.querySelector<HTMLLabelElement>(`label[for="${CSS.escape(ta.id)}"]`);
    if (label && !label.id) label.id = `${ta.id}-label`;
    const host = h('div', { class: 'ew-markdownarea' });
    ta.after(host);
    const ed = mod.createMarkdownEditor(host, {
      markdown: ta.value, lang: opts.lang ?? document.documentElement.lang, labelId: label?.id ?? '',
      tools: opts.tools ?? SHORT_TEXT_TOOLS, preview: false,
      // the textarea keeps the Markdown for the form
      onChange: () => { ta.value = ed.getMarkdown(); },
    });
    ta.hidden = true;
    // the editor leaves with the form
    const gone = new MutationObserver(() => { if (!host.isConnected) { ed.destroy(); gone.disconnect(); } });
    gone.observe(document.body, { childList: true, subtree: true });
  };
  void import('../editor/editor').then(mount).catch(() => { /* the plain field stays: Markdown by hand */ });
  return ta;
}
