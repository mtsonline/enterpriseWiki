// SDK plugins of the development mode (plugins.sdk_dev in config.yaml): a
// panel of the plugin administration for instance administrators. They run
// as their own process, confined, without a signature check; the panel says
// so plainly and shows why a plugin does not run.
import { pluginPagesList } from './pluginPages';
import { api, ApiError, humanSize } from '../core/api';
import { fmtDate, h } from '../core/dom';
import { t } from '../core/i18n';
import { toast } from '../core/announce';
import { state } from '../core/state';
import { button, checkbox, confirmDialog, errorText, field, select, textArea, textInput } from '../components/ui';
import { verifyControl, type VerifyResult } from '../components/sdkverify';
import { pluginSettingsForm, type SettingField } from '../components/settings';
import { KIND_ORDER } from './pluginKinds';
import { adminConnectionsSection } from './connections';
import { mandatesBlock } from '../components/mandates';

interface SdkStatus { state: string; reason?: string; message?: string; crashes: number; sandbox: string; sdk?: string; uid?: number; own_user?: boolean }
interface SdkAction { id: string; method: string; path: string; summary?: Record<string, string>; permission?: string; has_body: boolean; inbound?: string }
interface SdkPlugin {
  id: string;
  version: string;
  name?: Record<string, string>;
  dev: boolean;
  program: string;
  net: string[] | null;
  allow_internal: boolean;
  /** content it keeps itself and has the content policies check */
  content_kinds?: string[];
  /** blocks of its source kinds (lists read for each reader) */
  source_kinds?: string[];
  /** checks every file before it is stored (grant files.inspect confirmed) */
  upload_scanner?: boolean;
  thumbnails?: string[];
  /** its addresses for e-mail (grant mail.inbound confirmed) */
  mail_addresses?: { address: string; labels: Record<string, string>; max_kb: number }[];
  /** names of its calendars (calendar_providers) */
  calendar_providers?: string[];
  /** names of its chat services (chat_integrations) */
  chat_integrations?: string[];
  error?: string;
  status?: SdkStatus;
  actions: SdkAction[];
  settings_schema?: string;
  /** each site has settings of its own; otherwise the main site's apply to all sites */
  settings_per_site?: boolean;
  runner: boolean;
  database: boolean;
  /** installed from a package (its level); empty in the development mode */
  level?: string;
  events: string[] | null;
  jobs: string[] | null;
  kinds: string[] | null;
  grants: string[] | null;
}

interface SdkJobRun { id: number; site: string; started_at: string; finished_at?: string; manual: boolean; dry_run: boolean; ok?: boolean; summary: string; error: string }
interface SdkJob { name: string; interval_seconds: number; timeout_seconds: number; manual: boolean; per_site: boolean; runs: SdkJobRun[] }

interface SchemaProp { type?: string; title?: string; description?: string; enum?: string[]; 'x-ewiki-i18n'?: Record<string, { title?: string; description?: string }> }

/** A setting is secret by its name, as everywhere in the wiki. */
const secretName = (k: string) => /password|secret/i.test(k) || /(_key|_token)$/i.test(k) || k.toLowerCase() === 'token';

/** settingsFields builds the form fields from the plugin's JSON schema. */
function settingsFields(schema: string, lang: string): SettingField[] {
  let props: Record<string, SchemaProp> = {};
  try { props = (JSON.parse(schema) as { properties?: Record<string, SchemaProp> }).properties ?? {}; } catch { return []; }
  return Object.entries(props).map(([key, p]) => {
    const tr = p['x-ewiki-i18n']?.[lang];
    const f: SettingField = { key, label: tr?.title ?? p.title ?? key, help: tr?.description ?? p.description };
    if (p.enum) { f.type = 'select'; f.options = p.enum.map((v) => ({ value: v, label: v })); }
    else if (p.type === 'boolean') f.type = 'bool';
    else if (p.type === 'integer' || p.type === 'number') f.type = 'number';
    else if (secretName(key)) f.type = 'secret';
    return f;
  });
}

const STATE_BADGE: Record<string, string> = { running: 'ok', starting: 'info', restarting: 'warn', degraded: 'warn', disabled: 'danger', stopped: 'warn' };

function stateCell(p: SdkPlugin): HTMLElement {
  if (p.error) return h('td', null, h('span', { class: 'ew-badge ew-badge--danger' }, t('plugins.sdk.not_running')), ' ', p.error);
  const s = p.status;
  if (!s) return h('td', null, t('plugins.sdk.not_here'));
  const known = s.state in STATE_BADGE;
  return h('td', null, h('span', { class: `ew-badge ew-badge--${STATE_BADGE[s.state] ?? 'info'}` }, known ? t(`plugins.sdk.state.${s.state}`) : s.state),
    s.reason ? ` ${s.reason}` : '', s.message ? ` ${s.message}` : '');
}

function sandboxCell(p: SdkPlugin): HTMLElement {
  const s = p.status?.sandbox;
  // where it runs: in the runner (another Linux user, no network) or in the wiki's process
  // with --uid-range of the runner: a Linux user of this plugin alone
  const runs = p.status?.own_user && p.status.uid ? t('plugins.sdk.in_runner_own', { uid: String(p.status.uid) })
    : t(p.runner ? 'plugins.sdk.in_runner' : 'plugins.sdk.in_wiki');
  const where = h('div', { class: 'ew-muted' }, runs,
    // its own database schema, reached only through the wiki
    p.database ? h('div', null, t('plugins.sdk.database')) : null);
  if (!s) return h('td', null, '–', where);
  if (s === 'off') return h('td', null, h('span', { class: 'ew-badge ew-badge--warn' }, t('plugins.sdk.sandbox_off')), where);
  return h('td', null, t('plugins.sdk.sandbox_landlock', { abi: s.replace('landlock-', '') }), where);
}

/**
 * console calls the actions of a running plugin, as a developer tries them
 * out: the host checks the call like any other (permission, schemas).
 */
function actionConsole(p: SdkPlugin, lang: string): HTMLElement | null {
  // inbound endpoints are for other systems: only their signature counts
  const actions = p.actions.filter((a) => !a.inbound);
  if (p.status?.state !== 'running' || !actions.length) return null;
  const label = (a: SdkAction) => `${a.method} ${a.path} – ${a.summary?.[lang] ?? a.summary?.en ?? a.id}`;
  const which = select(actions.map((a) => ({ value: a.id, label: label(a) })));
  const params = h('div');
  const body = textArea({ rows: 4, value: '{}' });
  const bodyField = field(t('plugins.sdk.body'), body, { help: t('plugins.sdk.body_help') });
  const out = h('pre', { class: 'ew-code', tabindex: '0' });
  const result = h('div', { role: 'status', 'aria-live': 'polite' });
  const inputs = new Map<string, HTMLInputElement>();
  const show = () => {
    const a = actions.find((x) => x.id === which.value)!;
    inputs.clear();
    params.replaceChildren(...(a.path.match(/\{[a-z][a-z0-9_]*\}/g) ?? []).map((m) => {
      const name = m.slice(1, -1);
      const input = textInput({ required: true });
      inputs.set(name, input);
      return field(name, input, { required: true });
    }));
    bodyField.hidden = !a.has_body;
  };
  which.addEventListener('change', show);
  show();
  const form = h('form', { class: 'ew-form', novalidate: true },
    h('h3', null, t('plugins.sdk.try_title', { name: p.id })),
    field(t('plugins.sdk.action'), which), params, bodyField,
    h('div', { class: 'ew-form-actions' }, button(t('plugins.sdk.call'), () => undefined, { type: 'submit', variant: 'primary' })),
    result);
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const a = actions.find((x) => x.id === which.value)!;
    let path = a.path;
    for (const [name, input] of inputs) {
      if (!input.value.trim()) { input.focus(); return; }
      path = path.replace(`{${name}}`, encodeURIComponent(input.value.trim()));
    }
    let payload: unknown = {};
    if (a.has_body) {
      try { payload = JSON.parse(body.value || '{}'); } catch { result.replaceChildren(h('p', { class: 'ew-form-alert' }, t('plugins.sdk.body_invalid'))); body.focus(); return; }
    }
    const url = `x/${encodeURIComponent(p.id)}/${path}`;
    try {
      const res = a.method === 'GET' ? await api.get(url) : a.method === 'POST' ? await api.post(url, payload)
        : a.method === 'PUT' ? await api.put(url, payload) : a.method === 'PATCH' ? await api.patch(url, payload) : await api.del(url);
      out.textContent = JSON.stringify(res ?? null, null, 2);
      result.replaceChildren(h('p', null, t('plugins.sdk.answer_ok')), out);
    } catch (e) {
      const status = e instanceof ApiError ? e.status : 0;
      out.textContent = e instanceof Error ? e.message : String(e);
      result.replaceChildren(h('p', { class: 'ew-form-alert' }, t('plugins.sdk.answer_error', { status: String(status) })), out);
    }
  });
  return form;
}

interface OutboxEntry { uid: string; kind: string; body: unknown; attempts: number; created_at: string; state: string; error?: string }
interface OutboxView { open: number; failed: number; done: number; entries: OutboxEntry[] }

/**
 * outboxSection shows the outbox of a plugin with a database: how many
 * entries wait, and the failed ones, each to try again or to discard
 * (both in the audit log; discarding keeps the entry's content there).
 */
async function outboxSection(p: SdkPlugin): Promise<HTMLElement | null> {
  if (!p.database || p.error) return null;
  const base = `admin/plugins/sdk/${encodeURIComponent(p.id)}/outbox`;
  const section = h('section', { 'aria-labelledby': `ew-outbox-${p.id}` });
  const render = async (): Promise<void> => {
    let v: OutboxView;
    try { v = await api.get<OutboxView>(`${base}?state=failed`); } catch (e) {
      // no database yet (the plugin never started): nothing to show
      if (e instanceof ApiError && e.status === 404) { section.replaceChildren(); return; }
      section.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
      return;
    }
    const act = async (e: OutboxEntry, discard: boolean): Promise<void> => {
      if (discard && !(await confirmDialog(t('plugins.sdk.outbox.discard_confirm'), t('plugins.sdk.outbox.discard'), true))) return;
      try {
        const id = encodeURIComponent(p.id), uid = encodeURIComponent(e.uid);
        if (discard) await api.del(`admin/plugins/sdk/${id}/outbox/${uid}`);
        else await api.post(`admin/plugins/sdk/${id}/outbox/${uid}/retry`, {});
        toast(t(discard ? 'plugins.sdk.outbox.discarded' : 'plugins.sdk.outbox.retried'));
        await render();
      } catch (err) { toast(errorText(err), 'error'); }
    };
    const heading = h('h3', { id: `ew-outbox-${p.id}` }, t('plugins.sdk.outbox.title', { name: p.id }));
    const counts = h('p', null, t('plugins.sdk.outbox.counts', { open: String(v.open), failed: String(v.failed), done: String(v.done) }));
    if (!v.entries.length) {
      section.replaceChildren(heading, counts);
      return;
    }
    const headers = [t('plugins.sdk.outbox.created'), t('plugins.sdk.outbox.kind'), t('plugins.sdk.outbox.content'), t('plugins.sdk.outbox.error'), t('common.actions')];
    section.replaceChildren(heading, counts,
      h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('plugins.sdk.outbox.failed_caption', { name: p.id })),
        h('thead', null, h('tr', null, ...headers.map((x) => h('th', { scope: 'col' }, x)))),
        h('tbody', null, ...v.entries.map((e) => h('tr', null,
          h('td', null, new Date(e.created_at).toLocaleString(document.documentElement.lang || undefined)),
          h('td', null, h('code', null, e.kind)),
          h('td', null, h('pre', { class: 'ew-code', tabindex: '0' }, JSON.stringify(e.body, null, 2))),
          h('td', null, e.error ?? '', h('div', { class: 'ew-muted' }, t('plugins.sdk.outbox.attempts', { n: String(e.attempts) }))),
          h('td', null,
            button(t('plugins.sdk.outbox.retry'), () => act(e, false), { ariaLabel: t('plugins.sdk.outbox.retry_label', { uid: e.uid }) }), ' ',
            button(t('plugins.sdk.outbox.discard'), () => act(e, true), { variant: 'danger', ariaLabel: t('plugins.sdk.outbox.discard_label', { uid: e.uid }) })))))),
      h('p', { class: 'ew-help', hidden: v.failed <= v.entries.length }, t('plugins.sdk.outbox.more', { n: String(v.entries.length) })));
  };
  await render();
  return section;
}

interface EventEntry { id: number; type: string; site: string; object_kind: string; object_id: number; occurred_at: string; attempts: number; error?: string }
interface EventsView { open: number; failed: number; oldest?: string; resync: string[]; entries: EventEntry[] }

/**
 * eventsSection shows the events a plugin subscribed to: how many wait and
 * since when, a full sync it was asked for, and the failed ones, each to
 * deliver again or to discard (both in the audit log).
 */
async function eventsSection(p: SdkPlugin): Promise<HTMLElement | null> {
  if (!p.events?.length || p.error) return null;
  const id = encodeURIComponent(p.id);
  const section = h('section', { 'aria-labelledby': `ew-events-${p.id}` });
  const lang = document.documentElement.lang || undefined;
  const render = async (): Promise<void> => {
    let v: EventsView;
    try { v = await api.get<EventsView>(`admin/plugins/sdk/${id}/events?state=failed`); } catch (e) {
      section.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
      return;
    }
    const act = async (e: EventEntry, discard: boolean): Promise<void> => {
      if (discard && !(await confirmDialog(t('plugins.sdk.events.discard_confirm'), t('plugins.sdk.outbox.discard'), true))) return;
      try {
        if (discard) await api.del(`admin/plugins/sdk/${id}/events/${e.id}`);
        else await api.post(`admin/plugins/sdk/${id}/events/${e.id}/retry`, {});
        toast(t(discard ? 'plugins.sdk.events.discarded' : 'plugins.sdk.events.retried'));
        await render();
      } catch (err) { toast(errorText(err), 'error'); }
    };
    const heading = h('h3', { id: `ew-events-${p.id}` }, t('plugins.sdk.events.title', { name: p.id }));
    const counts = h('p', null, t('plugins.sdk.events.counts', { open: String(v.open), failed: String(v.failed) }),
      v.oldest ? ` ${t('plugins.sdk.events.oldest', { time: new Date(v.oldest).toLocaleString(lang) })}` : '');
    const resync = v.resync.length ? h('p', { class: 'ew-notice ew-notice--warning' }, t('plugins.sdk.events.resync', { types: v.resync.join(', ') })) : null;
    const top: (Node | null)[] = [heading, counts, resync];
    if (!v.entries.length) {
      section.replaceChildren(...top.filter((x): x is Node => x !== null));
      return;
    }
    const headers = [t('plugins.sdk.events.occurred'), t('plugins.sdk.events.type'), t('plugins.sdk.events.object'), t('plugins.sdk.outbox.error'), t('common.actions')];
    section.replaceChildren(...top.filter((x): x is Node => x !== null),
      h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('plugins.sdk.events.failed_caption', { name: p.id })),
        h('thead', null, h('tr', null, ...headers.map((x) => h('th', { scope: 'col' }, x)))),
        h('tbody', null, ...v.entries.map((e) => h('tr', null,
          h('td', null, new Date(e.occurred_at).toLocaleString(lang)),
          h('td', null, h('code', null, e.type)),
          h('td', null, `${e.object_kind} ${e.object_id}`, h('div', { class: 'ew-muted' }, e.site)),
          h('td', null, e.error ?? '', h('div', { class: 'ew-muted' }, t('plugins.sdk.outbox.attempts', { n: String(e.attempts) }))),
          h('td', null,
            button(t('plugins.sdk.outbox.retry'), () => act(e, false), { ariaLabel: t('plugins.sdk.events.retry_label', { id: String(e.id) }) }), ' ',
            button(t('plugins.sdk.outbox.discard'), () => act(e, true), { variant: 'danger', ariaLabel: t('plugins.sdk.events.discard_label', { id: String(e.id) }) })))))),
      h('p', { class: 'ew-help', hidden: v.failed <= v.entries.length }, t('plugins.sdk.outbox.more', { n: String(v.entries.length) })));
  };
  await render();
  return section;
}

/** the state of a run in words: running, done, failed, trial run */
function runState(r: SdkJobRun): string {
  const state = r.ok === undefined || r.ok === null ? t('plugins.sdk.jobs.running') : r.ok ? t('plugins.sdk.jobs.ok') : t('plugins.sdk.jobs.failed');
  const how = [r.manual ? t('plugins.sdk.jobs.by_hand') : t('plugins.sdk.jobs.by_schedule'), r.dry_run ? t('plugins.sdk.jobs.dry_run') : ''].filter(Boolean).join(', ');
  return `${state} (${how})`;
}

/**
 * jobsSection shows the jobs of a plugin (manifest: jobs): how often each
 * runs, its latest runs with their summary, and starting one by hand where
 * its manifest allows it, also as a trial run.
 */
async function jobsSection(p: SdkPlugin, lang: string): Promise<HTMLElement | null> {
  if (!p.jobs?.length || p.error) return null;
  const id = encodeURIComponent(p.id);
  const section = h('section', { 'aria-labelledby': `ew-jobs-${p.id}` });
  const render = async () => {
    let jobs: SdkJob[];
    try { jobs = await api.get<SdkJob[]>(`admin/plugins/sdk/${id}/jobs`); } catch (e) {
      section.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
      return;
    }
    const start = async (j: SdkJob, dryRun: boolean) => {
      try {
        await api.post(`admin/plugins/sdk/${id}/jobs/${encodeURIComponent(j.name)}/run`, { dry_run: dryRun });
        toast(t('plugins.sdk.jobs.started', { name: j.name }));
        await render();
      } catch (e) { toast(errorText(e), 'error'); }
    };
    section.replaceChildren(
      h('h3', { id: `ew-jobs-${p.id}` }, t('plugins.sdk.jobs.title', { name: p.id })),
      ...jobs.map((j) => h('div', { class: 'ew-sdk-job' },
        h('h4', null, j.name),
        h('p', null, t('plugins.sdk.jobs.schedule', { interval: String(j.interval_seconds), timeout: String(j.timeout_seconds) }),
          j.per_site ? ` ${t('plugins.sdk.jobs.per_site')}` : ''),
        j.manual ? h('p', null,
          button(t('plugins.sdk.jobs.run'), () => void start(j, false), { ariaLabel: t('plugins.sdk.jobs.run_label', { name: j.name }) }), ' ',
          button(t('plugins.sdk.jobs.trial'), () => void start(j, true), { variant: 'secondary', ariaLabel: t('plugins.sdk.jobs.trial_label', { name: j.name }) }))
          : h('p', { class: 'ew-help' }, t('plugins.sdk.jobs.schedule_only')),
        j.runs.length ? h('table', { class: 'ew-table' }, h('caption', null, t('plugins.sdk.jobs.runs_caption', { name: j.name })),
          h('thead', null, h('tr', null, ...[t('plugins.sdk.jobs.started_at'), t('plugins.sdk.jobs.state'), t('plugins.sdk.jobs.summary')].map((x) => h('th', { scope: 'col' }, x)))),
          h('tbody', null, ...j.runs.map((r) => h('tr', null,
            h('td', null, new Date(r.started_at).toLocaleString(lang)),
            h('td', null, runState(r)),
            h('td', null, r.error || r.summary)))))
          : h('p', null, t('plugins.sdk.jobs.no_runs')))));
  };
  await render();
  return section;
}

/**
 * mandatesSection lists the open mandates of a plugin (grant mandates.use):
 * who allowed what, until when and how often. An administrator can revoke
 * one; the person keeps seeing their own in the profile.
 */
async function mandatesSection(p: SdkPlugin): Promise<HTMLElement | null> {
  if (!p.grants?.includes('mandates.use') || p.error) return null;
  const title = t('plugins.sdk.mandates.title', { name: p.id });
  return h('section', { 'aria-labelledby': `ew-mandates-${p.id}` },
    h('h3', { id: `ew-mandates-${p.id}` }, title),
    h('p', { class: 'ew-help' }, t('plugins.sdk.mandates.help')),
    await mandatesBlock(`admin/plugins/sdk/${encodeURIComponent(p.id)}/mandates`, (id) => `admin/mandates/${encodeURIComponent(id)}`, true, title));
}

interface SdkFileArea {
  files: number; bytes: number; limit_bytes: number; limit_files: number;
  list: { path: string; size: number; content_type: string; modified_at: string }[];
}

/**
 * filesSection shows the own file area of a plugin (grant files.read or
 * files.write): how much it uses of its limits and its first files by
 * path. Only the plugin changes its files; deleting the plugin's data
 * removes them after a backup.
 */
async function filesSection(p: SdkPlugin, lang: string): Promise<HTMLElement | null> {
  if (p.error || !(p.grants?.includes('files.read') || p.grants?.includes('files.write'))) return null;
  const section = h('section', { 'aria-labelledby': `ew-files-${p.id}` });
  let area: SdkFileArea;
  try { area = await api.get<SdkFileArea>(`admin/plugins/sdk/${encodeURIComponent(p.id)}/files`); } catch (e) {
    section.replaceChildren(h('h3', { id: `ew-files-${p.id}` }, t('plugins.sdk.files.title', { name: p.id })), h('p', { class: 'ew-form-alert' }, errorText(e)));
    return section;
  }
  section.replaceChildren(
    h('h3', { id: `ew-files-${p.id}` }, t('plugins.sdk.files.title', { name: p.id })),
    h('p', null, t('plugins.sdk.files.use', { files: String(area.files), limit_files: String(area.limit_files), bytes: humanSize(area.bytes), limit_bytes: humanSize(area.limit_bytes) })),
    area.list.length ? h('table', { class: 'ew-table' }, h('caption', null, area.files > area.list.length ? t('plugins.sdk.files.caption_first', { n: String(area.list.length) }) : t('plugins.sdk.files.caption')),
      h('thead', null, h('tr', null, ...[t('plugins.sdk.files.path'), t('plugins.sdk.files.size'), t('plugins.sdk.files.type'), t('plugins.sdk.files.modified')].map((x) => h('th', { scope: 'col' }, x)))),
      h('tbody', null, ...area.list.map((f) => h('tr', null,
        h('td', null, h('code', null, f.path)),
        h('td', null, humanSize(f.size)),
        h('td', null, f.content_type),
        h('td', null, new Date(f.modified_at).toLocaleString(lang))))))
      : h('p', null, t('plugins.sdk.files.none')));
  return section;
}

interface SdkOptions { mail_external: boolean; mail_html: boolean; mail_attachments: boolean; mail_bulk: boolean; media_protected: boolean; mail_addresses?: string[] | null; mail_trust?: boolean; chat_trust?: boolean }

/**
 * optionsSection holds what an administrator allows a plugin beyond its
 * grants: for its e-mails (only a plugin with mail.send confirmed) other
 * addresses, HTML, attachments, list mail to subscribers; for reading the
 * media library (media.read) also protected files; for e-mail to the
 * plugin (mail.inbound) each of its addresses. All off by default; saving
 * needs a recent sign-in and goes into the audit log.
 */
async function optionsSection(p: SdkPlugin): Promise<HTMLElement | null> {
  const mail = !!p.grants?.includes('mail.send');
  const media = !!p.grants?.includes('media.read');
  const inbound = p.mail_addresses ?? [];
  const chat = !!p.chat_integrations?.length;
  if (p.error || (!mail && !media && !inbound.length && !chat)) return null;
  const path = `admin/plugins/sdk/${encodeURIComponent(p.id)}/options`;
  const cur = await api.get<SdkOptions | null>(path) ?? { mail_external: false, mail_html: false, mail_attachments: false, mail_bulk: false, media_protected: false };
  const external = checkbox(t('plugins.sdk.options.mail_external'), cur.mail_external, { help: t('plugins.sdk.options.mail_external_help') });
  const html = checkbox(t('plugins.sdk.options.mail_html'), cur.mail_html, { help: t('plugins.sdk.options.mail_html_help') });
  const attachments = checkbox(t('plugins.sdk.options.mail_attachments'), cur.mail_attachments, { help: t('plugins.sdk.options.mail_attachments_help') });
  const bulk = checkbox(t('plugins.sdk.options.mail_bulk'), cur.mail_bulk, { help: t('plugins.sdk.options.mail_bulk_help') });
  const prot = checkbox(t('plugins.sdk.options.media_protected'), cur.media_protected, { help: t('plugins.sdk.options.media_protected_help') });
  const lang = document.documentElement.lang || 'en';
  const addresses = inbound.map((a) => ({ address: a.address, box: checkbox(t('plugins.sdk.options.mail_address', { label: a.labels[lang] || a.labels.en || a.address }),
    !!cur.mail_addresses?.includes(a.address), { help: t('plugins.sdk.options.mail_address_help', { address: a.address }) }) }));
  const trust = checkbox(t('plugins.sdk.options.mail_trust'), !!cur.mail_trust, { help: t('plugins.sdk.options.mail_trust_help') });
  const chatTrust = checkbox(t('plugins.sdk.options.chat_trust'), !!cur.chat_trust, { help: t('plugins.sdk.options.chat_trust_help') });
  const form = h('form', { class: 'ew-form', novalidate: true },
    h('fieldset', null, h('legend', null, t('plugins.sdk.options.title', { name: p.id })),
      ...(mail ? [external.el, html.el, attachments.el, bulk.el] : []), media ? prot.el : null, ...addresses.map((a) => a.box.el), addresses.length ? trust.el : null, chat ? chatTrust.el : null),
    h('div', { class: 'ew-form-actions' }, button(t('common.save'), () => undefined, { type: 'submit', variant: 'primary' })));
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      // what is not shown keeps its value
      await api.put(path, { mail_external: external.input.checked, mail_html: html.input.checked, mail_attachments: attachments.input.checked, mail_bulk: bulk.input.checked,
        media_protected: prot.input.checked,
        // approved addresses the plugin no longer declares are dropped (the server refuses them)
        mail_addresses: addresses.filter((a) => a.box.input.checked).map((a) => a.address), mail_trust: addresses.length ? trust.input.checked : false,
        chat_trust: chat ? chatTrust.input.checked : false });
      toast(t('common.saved'));
    } catch (e) { toast(errorText(e), 'error'); }
  });
  return form;
}

interface ScanChoices { allow_on_failure: boolean; allow_unknown: boolean }

/**
 * scannerSection holds what happens with a file when the plugin's upload
 * scanner does not answer, fails or cannot tell: refused (the default) or
 * stored unchecked. Saving needs a recent sign-in and goes into the audit
 * log.
 */
async function scannerSection(p: SdkPlugin): Promise<HTMLElement | null> {
  if (p.error || !p.upload_scanner) return null;
  const path = `admin/plugins/sdk/${encodeURIComponent(p.id)}/scanner`;
  const cur = await api.get<ScanChoices>(path);
  const failure = checkbox(t('plugins.sdk.scanner.allow_on_failure'), cur.allow_on_failure, { help: t('plugins.sdk.scanner.allow_on_failure_help') });
  const unknown = checkbox(t('plugins.sdk.scanner.allow_unknown'), cur.allow_unknown, { help: t('plugins.sdk.scanner.allow_unknown_help') });
  const form = h('form', { class: 'ew-form', novalidate: true },
    h('fieldset', null, h('legend', null, t('plugins.sdk.scanner.title', { name: p.id })), h('p', { class: 'ew-help' }, t('plugins.sdk.scanner.help')), failure.el, unknown.el),
    h('div', { class: 'ew-form-actions' }, button(t('common.save'), () => undefined, { type: 'submit', variant: 'primary' })));
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      await api.put(path, { allow_on_failure: failure.input.checked, allow_unknown: unknown.input.checked });
      toast(t('common.saved'));
    } catch (e) { toast(errorText(e), 'error'); }
  });
  return form;
}

interface PreviewCounts { types: string[]; pending: number; done: number; failed: number; skipped: number; last_error: string }

/**
 * previewsSection shows how many preview pictures and search texts the
 * plugin made of files on this site (job files.previews), and the last
 * reason one failed.
 */
async function previewsSection(p: SdkPlugin): Promise<HTMLElement | null> {
  if (p.error || !p.thumbnails?.length) return null;
  const c = await api.get<PreviewCounts>(`admin/plugins/sdk/${encodeURIComponent(p.id)}/previews`);
  return h('section', { class: 'ew-section', 'aria-labelledby': `ew-previews-${p.id}` },
    h('h2', { id: `ew-previews-${p.id}` }, t('plugins.sdk.previews.title', { name: p.id })),
    h('p', { class: 'ew-help' }, t('plugins.sdk.previews.help')),
    h('p', null, t('plugins.sdk.previews.types'), ' ', ...c.types.map((ty, i) => [i ? ', ' : '', h('code', null, ty)]).flat()),
    h('dl', { class: 'ew-facts' },
      h('dt', null, t('plugins.sdk.previews.done')), h('dd', null, String(c.done)),
      h('dt', null, t('plugins.sdk.previews.pending')), h('dd', null, String(c.pending)),
      h('dt', null, t('plugins.sdk.previews.failed')), h('dd', null, String(c.failed)),
      h('dt', null, t('plugins.sdk.previews.skipped')), h('dd', null, String(c.skipped))),
    c.last_error ? h('p', { class: 'ew-help' }, t('plugins.sdk.previews.last_error', { reason: c.last_error })) : null);
}

interface InboundEndpoint { action: string; url: string; verification: string; ok_at?: string; refused_at?: string; refused: number; reason: string }

/**
 * inboundSection lists the inbound endpoints of a plugin: the address to
 * enter at the other system, how the wiki checks each request, the last
 * request it took and the refused ones with the last reason.
 */
async function inboundSection(p: SdkPlugin): Promise<HTMLElement | null> {
  if (p.error || !p.actions.some((a) => a.inbound)) return null;
  const { endpoints } = await api.get<{ endpoints: InboundEndpoint[] }>(`admin/plugins/sdk/${encodeURIComponent(p.id)}/inbound`);
  const lang = document.documentElement.lang || 'en';
  const when = (at?: string) => (at ? fmtDate(at, lang) : t('plugins.sdk.inbound.never'));
  return h('section', { class: 'ew-section', 'aria-labelledby': `ew-inbound-${p.id}` },
    h('h2', { id: `ew-inbound-${p.id}` }, t('plugins.sdk.inbound.title', { name: p.id })),
    h('p', { class: 'ew-help' }, t('plugins.sdk.inbound.help')),
    h('div', { class: 'ew-table-wrap' }, h('table', { class: 'ew-table' },
      h('thead', null, h('tr', null, ...[t('plugins.sdk.inbound.address'), t('plugins.sdk.inbound.check'), t('plugins.sdk.inbound.last_ok'), t('plugins.sdk.inbound.refused')]
        .map((x) => h('th', { scope: 'col' }, x)))),
      h('tbody', null, ...endpoints.map((e) => h('tr', null,
        h('td', null, h('code', null, e.url), h('br'), h('span', { class: 'ew-muted' }, e.action)),
        h('td', null, t(`plugins.sdk.inbound.check_${e.verification}`)),
        h('td', null, when(e.ok_at)),
        h('td', null, e.refused ? t('plugins.sdk.inbound.refused_count', { count: String(e.refused), date: when(e.refused_at), reason: t(`plugins.sdk.inbound.reason_${e.reason}`) }) : '0')))))));
}

interface InboundMailEntry {
  id: number; address: string; recipient: string; from_address: string; checked: boolean; person: boolean; auto: boolean;
  status: 'queued' | 'delivered' | 'refused' | 'failed'; reason: string; attempts: number; created_at: string; done_at: string | null; replied: boolean;
}

/**
 * mailSection lists the latest e-mails to a plugin: when, to which of its
 * addresses, from whom (checked sender or not), the state and why. Failed
 * ones can be handed over again or discarded (both in the audit log). The
 * content is never shown.
 */
async function mailSection(p: SdkPlugin): Promise<HTMLElement | null> {
  if (p.error || !p.mail_addresses?.length) return null;
  const id = encodeURIComponent(p.id);
  const section = h('section', { class: 'ew-section', 'aria-labelledby': `ew-mail-${p.id}` });
  const lang = document.documentElement.lang || 'en';
  const render = async (): Promise<void> => {
    let mails: InboundMailEntry[];
    try { ({ mails } = await api.get<{ mails: InboundMailEntry[] }>(`admin/plugins/sdk/${id}/mail`)); } catch (e) {
      section.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
      return;
    }
    const act = async (m: InboundMailEntry, discard: boolean): Promise<void> => {
      if (discard && !(await confirmDialog(t('plugins.sdk.mail.discard_confirm'), t('plugins.sdk.outbox.discard'), true))) return;
      try {
        if (discard) await api.del(`admin/plugins/sdk/${id}/mail/${m.id}`);
        else await api.post(`admin/plugins/sdk/${id}/mail/${m.id}/retry`, {});
        toast(t(discard ? 'plugins.sdk.mail.discarded' : 'plugins.sdk.mail.retried'));
        await render();
      } catch (err) { toast(errorText(err), 'error'); }
    };
    const sender = (m: InboundMailEntry) => [m.from_address || '–', h('div', { class: 'ew-muted' },
      t(m.person ? 'plugins.sdk.mail.person' : m.checked ? 'plugins.sdk.mail.checked' : 'plugins.sdk.mail.unchecked'), m.auto ? ` ${t('plugins.sdk.mail.auto')}` : '')];
    const headers = [t('plugins.sdk.mail.received'), t('plugins.sdk.mail.address'), t('plugins.sdk.mail.sender'), t('common.status'), t('common.actions')];
    section.replaceChildren(h('h2', { id: `ew-mail-${p.id}` }, t('plugins.sdk.mail.title', { name: p.id })),
      h('p', { class: 'ew-help' }, t('plugins.sdk.mail.help')),
      mails.length ? h('div', { class: 'ew-table-wrap' }, h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('plugins.sdk.mail.title', { name: p.id })),
        h('thead', null, h('tr', null, ...headers.map((x) => h('th', { scope: 'col' }, x)))),
        h('tbody', null, ...mails.map((m) => h('tr', null,
          h('td', null, fmtDate(m.created_at, lang)),
          h('td', null, h('code', null, m.recipient)),
          h('td', null, ...sender(m)),
          h('td', null, h('span', null, t(`plugins.sdk.mail.status_${m.status}`)), m.replied ? h('div', { class: 'ew-muted' }, t('plugins.sdk.mail.replied')) : null,
            m.reason ? h('div', { class: 'ew-muted' }, m.reason) : null,
            m.status === 'failed' ? h('div', { class: 'ew-muted' }, t('plugins.sdk.outbox.attempts', { n: String(m.attempts) })) : null),
          h('td', null, m.status === 'failed' ? [
            button(t('plugins.sdk.outbox.retry'), () => act(m, false), { ariaLabel: t('plugins.sdk.mail.retry_label', { id: String(m.id) }) }), ' ',
            button(t('plugins.sdk.outbox.discard'), () => act(m, true), { variant: 'danger', ariaLabel: t('plugins.sdk.mail.discard_label', { id: String(m.id) }) })] : '–'))))))
        : h('p', null, t('plugins.sdk.mail.none')));
  };
  await render();
  return section;
}

interface CalendarEntry { id: number; user_id: number; provider: string; op: 'put' | 'delete'; status: 'queued' | 'failed'; attempts: number; reason: string; created_at: string }

/**
 * calendarSection lists the events waiting for the calendars of a plugin
 * or failed there (who, which calendar, why; never the content). Failed
 * ones can be written again or discarded (both in the audit log).
 */
async function calendarSection(p: SdkPlugin): Promise<HTMLElement | null> {
  if (p.error || !p.calendar_providers?.length) return null;
  const id = encodeURIComponent(p.id);
  const section = h('section', { class: 'ew-section', 'aria-labelledby': `ew-cal-${p.id}` });
  const lang = document.documentElement.lang || 'en';
  const render = async (): Promise<void> => {
    let entries: CalendarEntry[];
    try { ({ entries } = await api.get<{ entries: CalendarEntry[] }>(`admin/plugins/sdk/${id}/calendar`)); } catch (e) {
      section.replaceChildren(h('p', { class: 'ew-form-alert' }, errorText(e)));
      return;
    }
    const act = async (x: CalendarEntry, discard: boolean): Promise<void> => {
      if (discard && !(await confirmDialog(t('plugins.sdk.calendar.discard_confirm'), t('plugins.sdk.outbox.discard'), true))) return;
      try {
        if (discard) await api.del(`admin/plugins/sdk/${id}/calendar/${x.id}`);
        else await api.post(`admin/plugins/sdk/${id}/calendar/${x.id}/retry`, {});
        toast(t(discard ? 'plugins.sdk.calendar.discarded' : 'plugins.sdk.calendar.retried'));
        await render();
      } catch (err) { toast(errorText(err), 'error'); }
    };
    const headers = [t('plugins.sdk.calendar.created'), t('plugins.sdk.calendar.person'), t('plugins.sdk.calendar.kind'), t('common.status'), t('common.actions')];
    section.replaceChildren(h('h2', { id: `ew-cal-${p.id}` }, t('plugins.sdk.calendar.title', { name: p.id })),
      h('p', { class: 'ew-help' }, t('plugins.sdk.calendar.help')),
      entries.length ? h('div', { class: 'ew-table-wrap' }, h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('plugins.sdk.calendar.title', { name: p.id })),
        h('thead', null, h('tr', null, ...headers.map((x) => h('th', { scope: 'col' }, x)))),
        h('tbody', null, ...entries.map((x) => h('tr', null,
          h('td', null, fmtDate(x.created_at, lang)),
          h('td', null, String(x.user_id), h('div', { class: 'ew-muted' }, x.provider)),
          h('td', null, t(`plugins.sdk.calendar.op_${x.op}`)),
          h('td', null, h('span', null, t(`plugins.sdk.calendar.status_${x.status}`)), x.reason ? h('div', { class: 'ew-muted' }, x.reason) : null,
            h('div', { class: 'ew-muted' }, t('plugins.sdk.outbox.attempts', { n: String(x.attempts) }))),
          h('td', null, x.status === 'failed' ? [
            button(t('plugins.sdk.outbox.retry'), () => act(x, false), { ariaLabel: t('plugins.sdk.calendar.retry_label', { id: String(x.id) }) }), ' ',
            button(t('plugins.sdk.outbox.discard'), () => act(x, true), { variant: 'danger', ariaLabel: t('plugins.sdk.calendar.discard_label', { id: String(x.id) }) })] : '–'))))))
        : h('p', null, t('plugins.sdk.calendar.none')));
  };
  await render();
  return section;
}

interface SourceKeep {
  on: boolean;
  seconds: number;
  kinds: { name: string; labels: Record<string, string>; suggest_seconds: number }[];
}

/**
 * sourceKeepSection holds whether the lists from the plugin's sources are
 * kept for their readers (each list only for the person who read it), and
 * how long: for a time without asking the plugin again, or until new data
 * is there (shown at once with its date, then read again). With the
 * plugin's suggestions. Saving needs a recent sign-in and goes into the
 * audit log; switched off, the kept lists go.
 */
async function sourceKeepSection(p: SdkPlugin): Promise<HTMLElement | null> {
  if (p.error || !p.source_kinds?.length) return null;
  const path = `admin/plugins/sdk/${encodeURIComponent(p.id)}/source-keep`;
  const cur = await api.get<SourceKeep>(path);
  const on = checkbox(t('plugins.sdk.source_keep.on'), cur.on, { help: t('plugins.sdk.source_keep.on_help') });
  const minutes = textInput({ type: 'number', value: String(Math.round(cur.seconds / 60)) });
  minutes.min = '0';
  minutes.max = '43200';
  minutes.step = '1';
  const suggestions = cur.kinds.filter((k) => k.suggest_seconds > 0);
  const form = h('form', { class: 'ew-form', novalidate: true },
    h('fieldset', null, h('legend', null, t('plugins.sdk.source_keep.title', { name: p.id })),
      on.el,
      field(t('plugins.sdk.source_keep.minutes'), minutes, { help: t('plugins.sdk.source_keep.minutes_help') }),
      suggestions.length ? h('ul', { class: 'ew-help' }, ...suggestions.map((k) => h('li', null,
        t('plugins.sdk.source_keep.suggest', { kind: k.labels[state.lang] || k.labels.en || k.name, minutes: String(Math.round(k.suggest_seconds / 60)) })))) : ''),
    h('div', { class: 'ew-form-actions' }, button(t('common.save'), () => undefined, { type: 'submit', variant: 'primary' })));
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      await api.put(path, { on: on.input.checked, seconds: Math.max(0, Math.round(Number(minutes.value) || 0)) * 60 });
      toast(t('common.saved'));
    } catch (e) { toast(errorText(e), 'error'); }
  });
  return form;
}

interface SdkPolicy {
  name: string; labels: Record<string, string>; types: string[]; needs_person: boolean; suggest_refuse: boolean; sets_properties: string[];
  off: boolean; allow_on_failure: boolean; with_person: boolean; properties?: Record<string, string>;
  /** it did not answer: how often and since when (absent: it answers) */
  failing?: { failures: number; first_at: string; last_at: string; last_error: string };
}

/**
 * policiesSection holds the administration's choices for the content
 * policies of a plugin (checks before pages and comments are saved): on or
 * off, what happens when the plugin does not answer (refuse by default),
 * for a policy that asks for it, whether it sees who writes, and which of
 * the properties it declares it may set. Saving needs a recent sign-in and
 * goes into the audit log.
 */
async function policiesSection(p: SdkPlugin): Promise<HTMLElement | null> {
  if (p.error) return null;
  const path = `admin/plugins/sdk/${encodeURIComponent(p.id)}/policies`;
  const { policies } = await api.get<{ policies: SdkPolicy[] }>(path);
  if (!policies.length) return null;
  const lang = document.documentElement.lang || 'en';
  const rows = policies.map((x) => {
    const name = x.labels[lang] || x.labels.en || x.name;
    const on = checkbox(t('plugins.sdk.policies.on'), !x.off);
    const failure = select([
      { value: 'refuse', label: t('plugins.sdk.policies.failure_refuse') },
      { value: 'allow', label: t('plugins.sdk.policies.failure_allow') },
    ], x.allow_on_failure ? 'allow' : 'refuse');
    const person = x.needs_person ? checkbox(t('plugins.sdk.policies.with_person'), x.with_person, { help: t('plugins.sdk.policies.with_person_help') }) : null;
    // the properties it declares: not set (default), set where defined, or
    // also defined in the category of a page where missing
    const props = x.sets_properties.map((key) => ({ key, sel: select([
      { value: 'off', label: t('plugins.sdk.policies.prop_off') },
      { value: 'change', label: t('plugins.sdk.policies.prop_change') },
      { value: 'create', label: t('plugins.sdk.policies.prop_create') },
    ], x.properties?.[key] ?? 'off') }));
    const propBox = props.length ? h('fieldset', null, h('legend', null, t('plugins.sdk.policies.properties')),
      h('p', { class: 'ew-help' }, t('plugins.sdk.policies.properties_help')),
      ...props.map((p) => field(p.key, p.sel))) : null;
    // a policy that does not answer: plainly, with what happens meanwhile
    const f = x.failing;
    const failing = f ? h('div', { class: 'ew-notice ew-notice--warning', role: 'note' },
      h('p', null, h('strong', null, t('plugins.sdk.policies.failing', { count: String(f.failures), since: fmtDate(f.first_at, lang), last: fmtDate(f.last_at, lang) })), ' ',
        x.allow_on_failure ? t('plugins.sdk.policies.failing_allowed') : t('plugins.sdk.policies.failing_refused')),
      f.last_error ? h('p', null, t('plugins.sdk.policies.failing_error', { error: f.last_error })) : null) : null;
    const el = h('fieldset', null, h('legend', null, name), failing,
      h('p', { class: 'ew-help' }, x.types.length ? t('plugins.sdk.policies.types', { types: x.types.join(', ') }) : t('plugins.sdk.policies.all_types'),
        ' ', x.suggest_refuse ? t('plugins.sdk.policies.suggest_refuse') : t('plugins.sdk.policies.suggest_allow')),
      on.el, field(t('plugins.sdk.policies.failure'), failure), person?.el ?? null, propBox);
    return { x, el, value: () => ({ off: !on.input.checked, allow_on_failure: failure.value === 'allow', with_person: !!person?.input.checked,
      properties: Object.fromEntries(props.map((p) => [p.key, p.sel.value])) }) };
  });
  const form = h('form', { class: 'ew-form', novalidate: true, 'aria-labelledby': `ew-sdk-pol-${p.id}` },
    h('h3', { id: `ew-sdk-pol-${p.id}` }, t('plugins.sdk.policies.title', { name: p.id })),
    h('p', { class: 'ew-help' }, t('plugins.sdk.policies.help')),
    ...rows.map((r) => r.el),
    h('div', { class: 'ew-form-actions' }, button(t('common.save'), () => undefined, { type: 'submit', variant: 'primary' })));
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      await api.put(path, { policies: Object.fromEntries(rows.map((r) => [r.x.name, r.value()])) });
      toast(t('common.saved'));
    } catch (e) { toast(errorText(e), 'error'); }
  });
  return form;
}

/** settingsSection is the settings form of a plugin (null: it has none). */
async function settingsSection(p: SdkPlugin, lang: string): Promise<HTMLElement | null> {
  if (!p.settings_schema || p.error) return null;
  const fields = settingsFields(p.settings_schema, lang);
  if (!fields.length) return null;
  const other = state.site.site !== 'main';
  if (other && !p.settings_per_site) {
    // the main site's settings apply here too: a form would save nothing that counts
    return h('section', { class: 'ew-section', 'aria-labelledby': `ew-sdk-set-${p.id}` },
      h('h3', { id: `ew-sdk-set-${p.id}` }, t('plugins.sdk.settings_title', { name: p.id })), h('p', { class: 'ew-help' }, t('plugins.sdk.settings_main_only')));
  }
  const form = await pluginSettingsForm(p.id, fields, t(other ? 'plugins.sdk.settings_site_title' : 'plugins.sdk.settings_title', { name: p.id, site: state.site.name }));
  return form.el;
}

/**
 * verifySection checks a plugin of the development mode with its examples
 * (not required there; packages are checked before they are installed).
 */
function verifySection(p: SdkPlugin): HTMLElement | null {
  if (p.level || p.error) return null;
  return h('section', { 'aria-labelledby': `ew-verify-${p.id}` },
    h('h3', { id: `ew-verify-${p.id}` }, t('sdkverify.title', { name: p.id })),
    h('p', { class: 'ew-help' }, t('sdkverify.help')),
    verifyControl(p.id, () => api.post<VerifyResult>(`admin/plugins/sdk/${encodeURIComponent(p.id)}/verify`, {})));
}

/** sdkPlugins is the panel; null when no SDK plugin is configured. */
export async function sdkPlugins(): Promise<HTMLElement | null> {
  const data = await api.get<{ plugins: SdkPlugin[] }>('admin/plugins/sdk');
  if (!data.plugins.length) return null;
  const lang = document.documentElement.lang || 'en';
  const headers = [t('common.name'), t('plugins.kinds'), t('plugins.sdk.program'), t('plugins.sdk.state_title'), t('plugins.sdk.sandbox'), t('plugins.sdk.net'), t('plugins.sdk.content_kinds')];
  // ordered like the core plugins: by the first kind, then by id
  const rank = (p: SdkPlugin) => KIND_ORDER.indexOf(p.kinds?.[0] ?? 'general');
  data.plugins.sort((a, b) => rank(a) - rank(b) || a.id.localeCompare(b.id));
  return h('section', { class: 'ew-panel', 'aria-labelledby': 'ew-sdk-h' },
    h('h2', { id: 'ew-sdk-h' }, t('plugins.sdk.title')),
    h('p', { class: 'ew-notice ew-notice--warning' }, t('plugins.sdk.dev_notice')),
    h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('plugins.sdk.title')),
      h('thead', null, h('tr', null, ...headers.map((x) => h('th', { scope: 'col' }, x)))),
      h('tbody', null, ...data.plugins.map((p) => h('tr', null,
        h('th', { scope: 'row' }, p.name?.[lang] ?? p.name?.en ?? p.id, p.id ? h('br') : null, p.id ? h('code', null, `${p.id} ${p.version}`) : null),
        h('td', null, (p.kinds?.length ? p.kinds : ['general']).map((k) => t(`plugins.kind.${k}`)).join(', ')),
        h('td', null, h('code', null, p.program)),
        stateCell(p),
        sandboxCell(p),
        h('td', null, p.net?.length ? h('ul', { class: 'ew-plain-list' }, ...p.net.map((n) => h('li', null, h('code', null, n)))) : t('plugins.sdk.no_net'),
          p.allow_internal ? h('p', { class: 'ew-help' }, t('plugins.sdk.internal_allowed')) : null),
        h('td', null, p.content_kinds?.length ? h('ul', { class: 'ew-plain-list' }, ...p.content_kinds.map((k) => h('li', null, h('code', null, k)))) : t('plugins.sdk.no_content_kinds')))))),
    await pluginPagesList('admin.page', t('pluginview.admin_pages')),
    ...(await Promise.all(data.plugins.map((p) => settingsSection(p, lang)))),
    ...(await Promise.all(data.plugins.map((p) => optionsSection(p)))),
    ...(await Promise.all(data.plugins.map((p) => policiesSection(p)))),
    ...(await Promise.all(data.plugins.map((p) => scannerSection(p)))),
    ...(await Promise.all(data.plugins.map((p) => previewsSection(p)))),
    ...(await Promise.all(data.plugins.map((p) => inboundSection(p)))),
    ...(await Promise.all(data.plugins.map((p) => mailSection(p)))),
    ...(await Promise.all(data.plugins.map((p) => calendarSection(p)))),
    ...(await Promise.all(data.plugins.map((p) => sourceKeepSection(p)))),
    ...(await Promise.all(data.plugins.map((p) => outboxSection(p)))),
    ...(await Promise.all(data.plugins.map((p) => eventsSection(p)))),
    ...(await Promise.all(data.plugins.map((p) => jobsSection(p, lang)))),
    ...(await Promise.all(data.plugins.map((p) => filesSection(p, lang)))),
    ...(await Promise.all(data.plugins.map((p) => mandatesSection(p)))),
    ...data.plugins.map((p) => verifySection(p)),
    ...(await Promise.all(data.plugins.filter((p) => !p.error).map((p) => adminConnectionsSection(p.id)))),
    ...data.plugins.map((p) => actionConsole(p, lang)));
}
