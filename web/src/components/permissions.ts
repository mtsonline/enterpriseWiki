// Permission editors: category permissions (core bits, presets and named
// actions of plugins) and global permissions of roles. The permissions are
// declared by the core and the plugins (GET /api/v1/permissions).
import { api } from '../core/api';
import { h, uid } from '../core/dom';
import { t } from '../core/i18n';
import { ELEMENT_PERMS, PERMS } from '../core/types';
import { state, translatePerm } from '../core/state';
import { langName } from './widgets';
import { checkbox, field, select } from './ui';

export interface PermDef { key: string; scope: 'global' | 'category'; label: string; description?: string; presets?: string[]; group: string; implies?: string[]; instance?: string; manage_part?: boolean; category_only?: boolean; guests?: boolean }
interface Catalog { permissions: PermDef[]; presets: Record<string, { permissions: number; actions: string[] | null }>; groups: Record<string, string> }

let groupNames: Record<string, string> = {};

let catalog: Promise<Catalog> | null = null;

/** loadCatalog returns the declared permissions (cached). */
export function loadCatalog(): Promise<Catalog> {
  catalog ??= api.get<Catalog>('permissions').then((c) => { groupNames = c.groups ?? {}; return c; }).catch((e) => { catalog = null; throw e; });
  return catalog;
}

/** permLabel is the translated label of a declared permission (English label as fallback). */
export function permLabel(d: PermDef): string {
  // one permission per configured language (core.i18n.translate.<lang>)
  const lang = state.site.languages.find((l) => translatePerm(l) === d.key);
  if (lang) return t('perm.core.i18n.translate', { lang: langName(lang) });
  const k = `perm.${d.key}`;
  const v = t(k);
  return v === k ? d.label : v;
}

function permHelp(d: PermDef): string | undefined {
  const lang = state.site.languages.find((l) => translatePerm(l) === d.key);
  if (lang) return t('perm.core.i18n.translate_help', { lang: langName(lang) });
  const k = `perm.${d.key}_help`;
  const v = t(k);
  return v === k ? d.description : v;
}

/** groupLabel names the plugin (or the core) a permission belongs to. */
export function groupLabel(group: string): string {
  const k = `perm.group.${group}`;
  const v = t(k);
  return v === k ? (groupNames[group] ?? group) : v;
}

/** summary describes core bits and actions in words. */
export function summary(bits: number, actions: string[], defs: PermDef[]): string {
  const parts = [...PERMS, ELEMENT_PERMS[3]].filter((p) => bits & p.bit).map((p) => t(`perm.${p.key}`));
  for (const a of actions) {
    const d = defs.find((x) => x.key === a);
    parts.push(d ? permLabel(d) : a);
  }
  return parts.join(', ') || '–';
}

function byGroup(defs: PermDef[]): Map<string, PermDef[]> {
  const m = new Map<string, PermDef[]>();
  for (const d of defs) m.set(d.group, [...(m.get(d.group) ?? []), d]);
  return m;
}

export interface RuleEditor {
  el: HTMLElement;
  value: () => { permissions: number; actions: string[] };
  /** setGuest switches to a rule for guests: they may only view (the server
   * refuses anything else), so only that box stays, checked. */
  setGuest: (guest: boolean) => void;
}

/** ruleEditor edits the permissions of a category rule: a preset or single permissions. */
export async function ruleEditor(bits: number, actions: string[], opts: { guest?: boolean; element?: boolean; mine?: number; mineActions?: string[] } = {}): Promise<RuleEditor> {
  const cat = await loadCatalog();
  // the parts of managing a category are given on categories only
  const defs = cat.permissions.filter((d) => d.scope === 'category' && !(opts.element && (d.manage_part || d.category_only)));
  // a rule of one page (element): view, edit, delete, give rights; presets
  // reader and editor (manager is a permission of categories)
  const list: readonly { bit: number; key: string }[] = opts.element ? ELEMENT_PERMS : PERMS;
  const elementBits = ELEMENT_PERMS.reduce((a, p) => a | p.bit, 0);
  const allPresets: Catalog['presets'] = opts.element
    ? Object.fromEntries(['reader', 'editor', 'guest'].filter((n) => cat.presets[n]).map((n) => [n, { permissions: cat.presets[n].permissions & elementBits, actions: cat.presets[n].actions }]))
    : cat.presets;
  // guests: only the template guest; the others: every template but guest
  let presets: Catalog['presets'] = {};
  const core = list.map((p) => ({ p, cb: checkbox(t(`perm.${p.key}`), (bits & p.bit) !== 0, { help: t(`perm.${p.key}_help`) }) }));
  const acts = defs.map((d) => ({ d, cb: checkbox(permLabel(d), actions.includes(d.key), { help: permHelp(d) }) }));
  // nobody gives what they do not have themselves
  if (opts.mine !== undefined) for (const c of core) c.cb.input.disabled = (opts.mine & c.p.bit) === 0 && (bits & c.p.bit) === 0;
  if (opts.mineActions) for (const a of acts) a.cb.input.disabled = !opts.mineActions.includes(a.d.key) && !actions.includes(a.d.key);
  const presetOf = (): string => {
    const curBits = core.filter((c) => c.cb.input.checked).reduce((a, c) => a | c.p.bit, 0);
    const manageOn = core.some((c) => c.p.key === 'manage' && c.cb.input.checked);
    const curActs = acts.filter((a) => a.cb.input.checked && !(a.d.manage_part && manageOn)).map((a) => a.d.key).sort().join(',');
    for (const [name, p] of Object.entries(presets)) {
      if (p.permissions === curBits && [...(p.actions ?? [])].sort().join(',') === curActs) return name;
    }
    return 'custom';
  };
  const preset = select([], 'custom');
  const fillPresets = (guestMode: boolean) => {
    presets = Object.fromEntries(Object.entries(allPresets).filter(([n]) => (n === 'guest') === guestMode));
    preset.replaceChildren(...[...Object.keys(presets), 'custom'].map((x) => h('option', { value: x }, t(`acl.preset.${x}`))));
    preset.value = presetOf();
  };
  preset.addEventListener('change', () => {
    const p = presets[preset.value];
    if (!p) return;
    for (const c of core) if (!c.cb.input.disabled) c.cb.input.checked = (p.permissions & c.p.bit) !== 0;
    for (const a of acts) if (!a.cb.input.disabled) a.cb.input.checked = (p.actions ?? []).includes(a.d.key);
    syncParts();
  });
  // manage includes every part of it: checked and locked while manage is
  // chosen (and not stored with the rule, see value)
  const manageBox = core.find((c) => c.p.key === 'manage')?.cb.input;
  const partActs = acts.filter((a) => a.d.manage_part);
  // the choice of single parts comes back when manage is taken away again
  const partWas = new Map(partActs.map((a) => [a, a.cb.input.checked]));
  let manageWas = false;
  const syncParts = () => {
    const on = !!manageBox?.checked;
    for (const a of partActs) {
      if (on && !manageWas) partWas.set(a, a.cb.input.checked);
      if (on) a.cb.input.checked = true;
      else if (manageWas) a.cb.input.checked = partWas.get(a) ?? false;
      a.cb.input.disabled = on || (opts.mineActions !== undefined && !opts.mineActions.includes(a.d.key) && !actions.includes(a.d.key));
    }
    manageWas = on;
  };
  manageBox?.addEventListener('change', syncParts);
  syncParts();
  for (const x of [...core.map((c) => c.cb.input), ...acts.map((a) => a.cb.input)]) x.addEventListener('change', () => { preset.value = presetOf(); });
  const groups = [...byGroup(defs.filter((d) => !d.manage_part)).entries()];
  const presetField = field(t('acl.preset'), preset, { help: t('acl.preset_help') });
  const guestNote = h('p', { class: 'ew-help' }, t('acl.guest_view_only_help'));
  const actionSets = groups.map(([g, list]) => h('fieldset', null, h('legend', null, groupLabel(g)),
    ...acts.filter((a) => list.includes(a.d)).map((a) => a.cb.el)));
  const partSet = partActs.length ? h('fieldset', null, h('legend', null, t('acl.manage_parts')), h('p', { class: 'ew-help' }, t('acl.manage_parts_help')),
    ...partActs.map((a) => a.cb.el)) : null;
  if (partSet) actionSets.unshift(partSet);
  const el = h('div', { class: 'ew-perm-editor' }, guestNote, presetField,
    h('fieldset', null, h('legend', null, t('acl.core_permissions')), ...core.map((c) => c.cb.el)), ...actionSets);
  let guest = false;
  // guests: view and the permissions marked for guests (the server checks
  // the same); everything else is hidden and never sent
  const setGuest = (on: boolean, apply = true) => {
    const was = guest;
    guest = on;
    guestNote.hidden = !on;
    for (const c of core) {
      c.cb.el.hidden = on && c.p.key !== 'view';
      if (on) c.cb.input.checked = c.p.key === 'view';
    }
    for (const a of acts) {
      a.cb.el.hidden = on && !a.d.guests;
      if (on && !a.d.guests) a.cb.input.checked = false;
    }
    for (const f of actionSets) f.hidden = on && !f.querySelector('.ew-check:not([hidden])');
    fillPresets(on);
    // a rule newly switched to guests starts with the template guest
    if (apply && on && !was && presets.guest) {
      preset.value = 'guest';
      preset.dispatchEvent(new Event('change'));
    }
  };
  setGuest(!!opts.guest, false);
  return {
    el,
    // for guests only what is shown counts (view), never a hidden box
    value: () => ({
      permissions: core.filter((c) => c.cb.input.checked && !(guest && c.p.key !== 'view')).reduce((a, c) => a | c.p.bit, 0),
      actions: acts.filter((a) => a.cb.input.checked && !(guest && !a.d.guests) && !(a.d.manage_part && manageBox?.checked)).map((a) => a.d.key),
    }),
    setGuest,
  };
}

export interface GlobalEditor { el: HTMLElement; value: () => string[] }

/** globalEditor selects global permissions, grouped by plugin. Permissions the
 * caller does not have are shown but cannot be changed (mine = null: all). */
export async function globalEditor(selected: string[], mine: string[] | null): Promise<GlobalEditor> {
  const cat = await loadCatalog();
  const defs = cat.permissions.filter((d) => d.scope === 'global');
  const boxes = defs.map((d) => {
    const cb = checkbox(permLabel(d), selected.includes(d.key), { help: permHelp(d) });
    if (mine && !mine.includes(d.key)) cb.input.disabled = true;
    return { d, cb };
  });
  const id = uid('gperm');
  const el = h('div', { class: 'ew-perm-editor', id },
    ...[...byGroup(defs).entries()].map(([g, list]) => h('fieldset', null, h('legend', null, groupLabel(g)),
      ...boxes.filter((b) => list.includes(b.d)).map((b) => b.cb.el))));
  return { el, value: () => boxes.filter((b) => b.cb.input.checked).map((b) => b.d.key) };
}
