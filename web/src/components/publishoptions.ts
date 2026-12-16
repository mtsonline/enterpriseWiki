// Publish options of SDK plugins (plan-sdk-veroeffentlichungsoptionen.md):
// each is a checkbox in the publish dialog; when it is ticked, the fields
// of its form appear (built from its parameters like the dialog of a
// block). The value goes to the server as options["<plugin>.<name>"],
// which checks it and gives it to the plugin with the event
// core.element.published.
import { api } from '../core/api';
import { h, uid } from '../core/dom';
import { uiLang } from '../core/i18n';
import type { MacroParam } from '../core/types';
import type { PublishOption } from '../coreplugin';
import { paramControl } from '../editor/macros';
import { checkbox } from './ui';
import { currentCategory } from './widgets';

interface SdkPublishOption { key: string; plugin: string; labels: Record<string, string>; description: Record<string, string>; params: MacroParam[] }

let cache: Promise<SdkPublishOption[]> | null = null;

const text = (m: Record<string, string> | undefined): string => (m ? m[uiLang()] || m.en || '' : '');

/** The publish options of the usable SDK plugins, as options of the
 * publish dialog (none when they cannot be loaded). */
export async function sdkPublishOptions(): Promise<PublishOption[]> {
  cache ??= api.get<{ options: SdkPublishOption[] }>('publish-options').then((r) => r.options ?? []).catch(() => { cache = null; return []; });
  return (await cache).map((o) => ({
    id: o.key,
    render: async () => {
      const box = checkbox(text(o.labels) || o.key, false, { help: text(o.description) || undefined });
      const getters: { name: string; get: () => string }[] = [];
      const all = () => Object.fromEntries(getters.map((g) => [g.name, g.get()]));
      const fields = h('div', { class: 'ew-publish-option-fields', id: uid('ew-pubopt'), hidden: true }, ...o.params.map((p) => {
        const c = paramControl(p, p.default ?? '', { params: all, categoryId: currentCategory() });
        getters.push({ name: p.name, get: c.get });
        return c.el;
      }));
      box.input.setAttribute('aria-controls', fields.id);
      box.input.addEventListener('change', () => { fields.hidden = !box.input.checked; });
      return {
        el: h('div', { class: 'ew-publish-option' }, box.el, fields),
        // not ticked: not chosen; the server checks the fields
        value: () => (box.input.checked ? Object.fromEntries(getters.map((g) => [g.name, g.get().trim()]).filter(([, v]) => v !== '')) : null),
      };
    },
  }));
}
