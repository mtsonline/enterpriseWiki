// Commands of SDK plugins in the "/" menu of the editor (plan
// plan-sdk-editorbefehle-eigenschaftstypen.md, part 2). The editor lists
// them with the blocks; choosing one opens its form (built from its
// parameters, like the dialog of a block), the wiki asks the plugin with
// the rights of the person, and the answer (Markdown, already checked by
// the wiki) is inserted like typed text. Nothing is saved until the person
// saves the page.
import { api } from '../core/api';
import { t } from '../core/i18n';
import type { MacroParam } from '../core/types';
import { formDialog } from '../components/ui';
import { currentCategory } from '../components/widgets';
import { label, paramControl } from './macros';

export interface EditorCommand {
  plugin: string;
  name: string;
  labels: Record<string, string>;
  params: MacroParam[];
}

let cache: Promise<EditorCommand[]> | null = null;

/** Lists the commands of the usable plugins (cached per page load; none
 * when they cannot be loaded, so the menu of blocks still works). */
export function loadCommands(): Promise<EditorCommand[]> {
  cache ??= api.get<{ commands: EditorCommand[] }>('editor/commands').then((r) => r.commands ?? []).catch(() => { cache = null; return []; });
  return cache;
}

/** The key of a command in the menu. */
export const commandKey = (c: { plugin: string; name: string }): string => `${c.plugin}/${c.name}`;

/** The name of a command in the language of the interface. */
export const commandLabel = (c: EditorCommand): string => label(c.labels) || c.name;

/** Asks for the answers of the command's form (none: no dialog); null if
 * the dialog was cancelled. */
export function commandForm(c: EditorCommand, preset: Record<string, string> = {}): Promise<Record<string, string> | null> {
  if (!c.params?.length) return Promise.resolve({});
  const getters: { name: string; get: () => string; required?: boolean; label: string }[] = [];
  const all = () => Object.fromEntries(getters.map((g) => [g.name, g.get()]));
  const fields = c.params.map((p) => {
    const ctl = paramControl(p, preset[p.name] ?? p.default ?? '', { params: all, categoryId: currentCategory() });
    getters.push({ name: p.name, get: ctl.get, required: p.required, label: label(p.labels) || p.name });
    return ctl.el;
  });
  return new Promise((resolve) => {
    let result: Record<string, string> | null = null;
    formDialog(commandLabel(c), fields, t('editor.command_run'), async () => {
      const params: Record<string, string> = {};
      for (const g of getters) {
        const v = g.get().trim();
        if (g.required && !v) throw new Error(t('editor.macro_required', { field: g.label }));
        if (v) params[g.name] = v;
      }
      result = params;
    }, { onClose: () => resolve(result) });
  });
}

/** Runs the command on element (0: a page not saved yet) and returns the
 * Markdown to insert. */
export async function runCommand(c: EditorCommand, element: number, selection: string, params: Record<string, string>): Promise<string> {
  const r = await api.post<{ markdown: string }>(`editor/commands/${encodeURIComponent(c.plugin)}/${encodeURIComponent(c.name)}`, { element, selection, params });
  return r.markdown ?? '';
}
