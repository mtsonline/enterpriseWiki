// Generic settings form for plugins: values live under
// plugin_settings.<plugin-id> (stored in the database; config.yaml can fix
// single values) and are saved through PUT /api/v1/admin/settings.
import { api, uploadFile } from '../core/api';
import { h } from '../core/dom';
import { t } from '../core/i18n';
import { toast } from '../core/announce';
import { groupPicker } from './subjects';
import { button, checkbox, errorText, field, select, textArea, textInput } from './ui';

export interface SettingField {
  key: string;
  label: string;
  /** notice: no value, a warning (label) shown while `when` holds;
   * groups: ids of groups, chosen with the group picker; file: an
   * uploaded file of any kind, stored as its SHA-256 (accept narrows the
   * choice in the browser). */
  type?: 'text' | 'secret' | 'bool' | 'list' | 'map' | 'select' | 'textarea' | 'number' | 'image' | 'color' | 'notice' | 'groups' | 'file';
  /** file: the kinds of file offered in the browser (e.g. ".mmdb"). */
  accept?: string;
  /** Default for color fields (string) and bool fields (boolean). */
  default?: string | boolean;
  help?: string;
  /** Security warning shown with the field at all times (e.g. a setting that weakens TLS). */
  warning?: string;
  placeholder?: string;
  options?: { value: string; label: string }[];
  /** Bool fields: the switch cannot be switched on right now (greyed out;
   * the server refuses it too). A switch that is on stays usable, so that it
   * can always be switched off. */
  disabled?: boolean;
  /** Field is only shown when this predicate (on current values) is true. */
  when?: (values: Record<string, unknown>) => boolean;
}

export const MAPPING_FIELDS = (): SettingField[] => [
  { key: 'group_mapping', label: t('mapping.group_mapping'), type: 'map', help: t('mapping.group_mapping_help') },
  { key: 'role_mapping', label: t('mapping.role_mapping'), type: 'map', help: t('mapping.role_mapping_help') },
  { key: 'default_groups', label: t('mapping.default_groups'), type: 'list', help: t('mapping.list_help') },
  { key: 'default_roles', label: t('mapping.default_roles'), type: 'list', help: t('mapping.list_help') },
  { key: 'keep_unmapped_groups', label: t('mapping.keep_unmapped'), type: 'bool', help: t('mapping.keep_unmapped_help') },
  { key: 'username_from', label: t('mapping.username_from'), help: t('mapping.username_from_help'), placeholder: 'uid' },
  { key: 'field_mapping', label: t('mapping.field_mapping'), type: 'map', help: t('mapping.field_mapping_help') },
  { key: 'jit', label: t('mapping.jit'), type: 'bool', default: true, help: t('mapping.jit_help') },
  { key: 'trust_email', label: t('mapping.trust_email'), type: 'bool', help: t('mapping.trust_email_help') },
  { key: 'email_verified', label: t('mapping.email_verified'), type: 'bool', help: t('mapping.email_verified_help') },
];

type Getter = () => unknown;

function mapToText(v: unknown): string {
  if (!v || typeof v !== 'object') return '';
  return Object.entries(v as Record<string, unknown>).map(([k, x]) => `${k} = ${x}`).join('\n');
}

function textToMap(s: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of s.split('\n')) {
    const i = line.lastIndexOf('=');
    if (i <= 0) continue;
    const k = line.slice(0, i).trim();
    if (k) out[k] = line.slice(i + 1).trim();
  }
  return out;
}

type Settings = Record<string, unknown>;
const instancesOf = (s: Settings): Settings[] => (Array.isArray(s.instances) ? s.instances.filter((x): x is Settings => !!x && typeof x === 'object') : []);

/** Whether the setting path is fixed by the file: it is a locked path or
 * lies inside one (a locked section or list). */
export function isLocked(locked: readonly string[] | undefined, path: string): boolean {
  return (locked ?? []).some((p) => p === path || path.startsWith(`${p}.`));
}

/** A note listing the settings under the prefixes that config.yaml fixes
 * (nothing when there are none): the server refuses changes to them. */
export function lockedNote(locked: readonly string[] | undefined, path: string, ...prefixes: string[]): HTMLElement | null {
  const keys = (locked ?? []).filter((k) => prefixes.length === 0 || prefixes.some((p) => k === p || k.startsWith(`${p}.`)));
  if (keys.length === 0) return null;
  return h('div', { class: 'ew-notice', role: 'note' }, h('p', null, t('settings.locked_note', { path })),
    h('ul', null, ...keys.map((k) => h('li', null, h('code', null, k)))));
}

/** The stored settings of a plugin (secrets masked) and the settings that
 * config.yaml fixes. */
export async function loadPluginSettings(pluginId: string): Promise<{ settings: Settings; path: string; locked: string[] }> {
  const res = await api.get<{ config: { plugin_settings?: Record<string, Settings> }; path: string; locked?: string[] }>('admin/settings');
  return { settings: res.config.plugin_settings?.[pluginId] ?? {}, path: res.path, locked: res.locked ?? [] };
}

/** Saves the complete settings of a plugin. */
export async function savePluginSettings(pluginId: string, settings: Settings): Promise<void> {
  await api.put('admin/settings', { plugin_settings: { [pluginId]: settings } });
}

/**
 * Renders a settings form for a plugin, or for one of its instances
 * (settings "instances", entry with this id). Unknown keys already present in
 * the configuration are preserved.
 */
export async function pluginSettingsForm(pluginId: string, fields: SettingField[], legend?: string, instance?: string): Promise<{ el: HTMLElement; values: () => Record<string, unknown> }> {
  const loaded = await loadPluginSettings(pluginId);
  const res = { path: loaded.path };
  const all = loaded.settings;
  const stored = instance ? instancesOf(all).find((x) => x.id === instance) ?? { id: instance } : all;
  const getters: Record<string, Getter> = {};
  const rows: { f: SettingField; el: HTMLElement }[] = [];
  for (const f of fields) {
    const v = stored[f.key];
    let el: HTMLElement;
    switch (f.type ?? 'text') {
      case 'notice': {
        // a warning about the values entered (e.g. passwords without TLS)
        el = h('p', { class: 'ew-notice ew-notice--warning', role: 'status' }, f.label);
        break;
      }
      case 'bool': {
        const cb = checkbox(f.label, v === undefined ? f.default === true || f.key === 'keep_unmapped_groups' : v === true, { help: f.help });
        if (f.disabled && !cb.input.checked) cb.input.disabled = true;
        getters[f.key] = () => cb.input.checked;
        el = cb.el;
        break;
      }
      case 'map': {
        const ta = textArea({ value: mapToText(v), rows: 4 });
        ta.placeholder = 'cn=hr,ou=groups,dc=example,dc=com = HR';
        getters[f.key] = () => textToMap(ta.value);
        el = field(f.label, ta, { help: f.help });
        break;
      }
      case 'list': {
        const inp = textInput({ value: Array.isArray(v) ? v.join(', ') : String(v ?? ''), placeholder: f.placeholder });
        getters[f.key] = () => inp.value.split(',').map((x) => x.trim()).filter(Boolean);
        el = field(f.label, inp, { help: f.help });
        break;
      }
      case 'file': {
        // an uploaded file, stored as its SHA-256 (the plugin reads it)
        let hash = typeof v === 'string' ? v : '';
        const state0 = h('p', { class: 'ew-help', 'aria-live': 'polite' });
        const draw = () => { state0.textContent = hash ? t('settings.file_set') : t('settings.no_file'); };
        draw();
        const file = h('input', { type: 'file', accept: f.accept ?? '', class: 'ew-input' }) as HTMLInputElement;
        file.addEventListener('change', async () => {
          const fl = file.files?.[0];
          if (!fl) return;
          try { hash = (await uploadFile(fl)).hash; draw(); toast(t('settings.file_uploaded')); } catch (e) { toast(errorText(e), 'error'); }
        });
        getters[f.key] = () => hash;
        el = h('div', null, field(f.label, file, { help: f.help }), state0,
          button(t('settings.remove_file'), () => { hash = ''; file.value = ''; draw(); }, { variant: 'link', ariaLabel: `${t('settings.remove_file')}: ${f.label}` }));
        break;
      }
      case 'groups': {
        const picker = await groupPicker({ label: f.label, multiple: true, help: f.help,
          initial: Array.isArray(v) ? v.map(Number).filter((n) => Number.isInteger(n) && n > 0) : [] });
        getters[f.key] = () => picker.value();
        el = picker.el;
        break;
      }
      case 'select': {
        const sel = select(f.options ?? [], String(v ?? f.options?.[0]?.value ?? ''));
        getters[f.key] = () => sel.value;
        el = field(f.label, sel, { help: f.help });
        break;
      }
      case 'textarea': {
        const ta = textArea({ value: String(v ?? ''), rows: 6 });
        getters[f.key] = () => ta.value.trim();
        el = field(f.label, ta, { help: f.help });
        break;
      }
      case 'color': {
        const inp = h('input', { type: 'color', class: 'ew-input ew-color-input', value: String(v ?? (typeof f.default === 'string' ? f.default : '#0a3760')) }) as HTMLInputElement;
        getters[f.key] = () => inp.value;
        el = field(f.label, inp, { help: f.help });
        break;
      }
      case 'image': {
        // an uploaded image, stored as its SHA-256 (served at /api/v1/files/{hash})
        let hash = typeof v === 'string' ? v : '';
        const preview = h('div', { class: 'ew-image-preview' });
        const draw = () => preview.replaceChildren(hash ? h('img', { src: `/api/v1/files/${hash}`, alt: '' }) : h('span', { class: 'ew-help' }, t('settings.no_image')));
        draw();
        const file = h('input', { type: 'file', accept: 'image/png,image/jpeg,image/gif,image/webp', class: 'ew-input' }) as HTMLInputElement;
        file.addEventListener('change', async () => {
          const fl = file.files?.[0];
          if (!fl) return;
          try { hash = (await uploadFile(fl)).hash; draw(); toast(t('settings.image_uploaded')); } catch (e) { toast(errorText(e), 'error'); }
        });
        getters[f.key] = () => hash;
        el = h('div', null, field(f.label, file, { help: f.help }), preview,
          button(t('settings.remove_image'), () => { hash = ''; file.value = ''; draw(); }, { variant: 'link', ariaLabel: `${t('settings.remove_image')}: ${f.label}` }));
        break;
      }
      case 'number': {
        const inp = textInput({ type: 'number', value: v === undefined ? '' : String(v) });
        getters[f.key] = () => (inp.value === '' ? undefined : Number(inp.value));
        el = field(f.label, inp, { help: f.help });
        break;
      }
      default: {
        const inp = textInput({ value: String(v ?? ''), placeholder: f.placeholder, type: f.type === 'secret' ? 'password' : 'text', autocomplete: 'off' });
        getters[f.key] = () => inp.value.trim();
        el = field(f.label, inp, { help: [f.help, f.type === 'secret' ? t('settings.secret_help') : ''].filter(Boolean).join(' ') });
      }
    }
    // a value config.yaml fixes is shown read-only (the server refuses changes)
    const fixed = isLocked(loaded.locked, `plugin_settings.${pluginId}.${f.key}`) || (!!instance && isLocked(loaded.locked, `plugin_settings.${pluginId}.instances`));
    if (fixed) {
      const lid = `ew-locked-${pluginId.replace(/[^a-z0-9]/gi, '-')}-${f.key}`;
      for (const ctl of el.querySelectorAll<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement | HTMLButtonElement>('input, textarea, select, button')) {
        ctl.disabled = true;
        ctl.setAttribute('aria-describedby', [ctl.getAttribute('aria-describedby'), lid].filter(Boolean).join(' '));
      }
      el = h('div', null, el, h('p', { class: 'ew-help', id: lid }, t('settings.locked_field', { path: res.path })));
    }
    if (f.warning) {
      // a permanent, clearly styled warning, announced with the control
      const wid = `ew-warn-${pluginId.replace(/[^a-z0-9]/gi, '-')}-${f.key}`;
      const ctl = el.querySelector('input, textarea, select');
      if (ctl) ctl.setAttribute('aria-describedby', [ctl.getAttribute('aria-describedby'), wid].filter(Boolean).join(' '));
      el = h('div', null, el, h('p', { class: 'ew-notice ew-notice--warning', id: wid }, f.warning));
    }
    rows.push({ f, el });
  }
  const values = (): Record<string, unknown> => {
    const out: Record<string, unknown> = { ...stored };
    for (const [k, g] of Object.entries(getters)) {
      const x = g();
      if (x === undefined || x === '') delete out[k];
      else out[k] = x;
    }
    return out;
  };
  const refresh = () => {
    const cur = values();
    for (const r of rows) r.el.hidden = r.f.when ? !r.f.when(cur) : false;
  };
  const alert = h('div', { class: 'ew-form-alert', role: 'alert' });
  const form = h('form', { class: 'ew-form', novalidate: true }, alert,
    h('fieldset', null, h('legend', null, legend ?? t('settings.plugin_settings')), ...rows.map((r) => r.el)),
    h('p', { class: 'ew-help' }, t('settings.file_note', { path: res.path })),
    h('div', { class: 'ew-form-actions' }, button(t('common.save'), () => undefined, { type: 'submit', variant: 'primary' })));
  form.addEventListener('change', refresh);
  refresh();
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    alert.textContent = '';
    try {
      const v = values();
      await savePluginSettings(pluginId, instance
        ? { ...all, instances: instancesOf(all).map((x) => (x.id === instance ? { ...v, id: instance } : x)) }
        : v);
      toast(t('settings.saved'));
    } catch (e) {
      alert.textContent = errorText(e);
    }
  });
  return { el: form, values };
}
