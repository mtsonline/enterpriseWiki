// Media library: upload with rights and watermark, details with versions
// and usage, image editor, view-only viewer and a picker for editors.
// Server: /api/v1/media (docs/en/developer/media.md).
import { inLang, showFileView, type FileViewInfo } from '../core/pluginviews';
import { api, ApiError, humanSize, qs } from '../core/api';
import { newest } from '../core/newest';
import { append, fmtDate, h, type Child } from '../core/dom';
import { t } from '../core/i18n';
import { navigate } from '../core/router';
import { state } from '../core/state';
import { toast } from '../core/announce';
import type { Group, MediaRule, MediaVersion, Medium, Role, Watermark, WatermarkMode } from '../core/types';
import { categorySelect } from './pickers';
import { userPicker } from './subjects';
import { externalDefault, officeButtons, officeURL } from './office';
import { ctx } from './widgets';
import { button, checkbox, confirmDialog, errorText, field, formDialog, openDialog, select, textArea, textInput } from './ui';

export const MEDIA_RIGHTS = ['view', 'download', 'edit', 'delete', 'manage'] as const;

/** URL of the shown file (w: width for thumbnails). */
export function mediaURL(m: Pick<Medium, 'id'>, opts: { w?: number; v?: number; download?: boolean } = {}): string {
  const base = opts.download ? `/api/v1/media/${m.id}/download` : `/api/v1/media/${m.id}/view`;
  return `${base}${qs({ w: opts.w, v: opts.v })}`;
}

export const isImage = (m: Pick<Medium, 'mime'>): boolean => /^image\/(png|jpeg|gif|webp)$/.test(m.mime);
const isPDF = (m: Pick<Medium, 'mime'>): boolean => m.mime === 'application/pdf';
const has = (m: Medium, p: string): boolean => m.permissions.includes(p);

/** Uploads a file into the media library (multipart: meta, then file). */
export async function uploadMedium(file: File, meta: Record<string, unknown>, path = '/api/v1/media'): Promise<Medium> {
  const fd = new FormData();
  fd.append('meta', JSON.stringify(meta));
  fd.append('file', file, file.name);
  let res: Response;
  try {
    res = await fetch(path, { method: 'POST', body: fd, credentials: 'same-origin', headers: { 'X-Requested-With': 'ewiki' } });
  } catch {
    throw new ApiError(0, 'network', 'network error');
  }
  const data = await res.json().catch(() => null);
  if (!res.ok) throw new ApiError(res.status, data?.error?.code ?? 'error', data?.error?.message ?? res.statusText);
  return data as Medium;
}

/** Blocks the browser's save options on view-only content (best effort: screenshots stay possible). */
function protect(el: HTMLElement): HTMLElement {
  el.addEventListener('contextmenu', (ev) => ev.preventDefault());
  el.addEventListener('dragstart', (ev) => ev.preventDefault());
  el.classList.add('ew-protected');
  return el;
}

/** Thumbnail or type icon of a medium. */
export function mediaThumb(m: Medium, size = 200): HTMLElement {
  if (isImage(m)) {
    const img = h('img', { src: mediaURL(m, { w: size }), alt: m.alt || '', loading: 'lazy', width: m.width || undefined, height: m.height || undefined, draggable: m.view_only ? 'false' : 'true' });
    return m.view_only ? protect(img) : img;
  }
  const ext = (m.name.split('.').pop() ?? '').slice(0, 5).toUpperCase();
  return h('span', { class: 'ew-media-icon', 'aria-hidden': 'true' }, isPDF(m) ? 'PDF' : ext || '?');
}

// ---------------------------------------------------------------- watermark and rights fields

function watermarkFields(w: Watermark, creating: boolean): { el: HTMLElement; value: () => Watermark } {
  const modes: WatermarkMode[] = creating ? ['none', 'uploader_only', 'uploader_view', 'viewer_view', 'viewer_all']
    : w.mode === 'uploader_only' ? ['uploader_only'] : ['none', 'uploader_view', 'viewer_view', 'viewer_all'];
  const mode = select(modes.map((m) => ({ value: m, label: t(`media.wm.${m}`) })), w.mode);
  const user = checkbox(t('media.wm.user'), w.mode === 'none' ? true : w.user);
  const date = checkbox(t('media.wm.date'), w.mode === 'none' ? true : w.date);
  const comment = textInput({ value: w.comment, maxlength: 120 });
  const opts = h('div', { class: 'ew-media-wm-opts' }, user.el, date.el, field(t('media.wm.comment'), comment));
  const warn = h('p', { class: 'ew-help ew-warn', role: 'note' }, t('media.wm.uploader_only_warn'));
  const sync = () => {
    opts.hidden = mode.value === 'none';
    warn.hidden = mode.value !== 'uploader_only' || !creating;
  };
  mode.addEventListener('change', sync);
  sync();
  return {
    el: h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('media.wm.title')), field(t('media.wm.mode'), mode, { help: t('media.wm.help') }), warn, opts),
    value: () => ({ mode: mode.value as WatermarkMode, user: user.input.checked, date: date.input.checked, comment: comment.value.trim() }),
  };
}

let subjects: Promise<{ groups: Group[]; roles: Role[] }> | null = null;
function loadSubjects() {
  subjects ??= Promise.all([api.get<Group[]>('groups').catch(() => []), api.get<Role[]>('roles').catch(() => [])]).then(([groups, roles]) => ({ groups, roles }));
  return subjects;
}

/** Editor for the own rights of a medium (replace category and embedding rights). */
async function rightsFields(own: boolean, rules: MediaRule[]): Promise<{ el: HTMLElement; value: () => MediaRule[] | null }> {
  const { groups, roles } = await loadSubjects();
  const enable = checkbox(t('media.own_rights'), own, { help: t('media.own_rights_help') });
  const list = h('ul', { class: 'ew-media-rules' });
  const rows: { el: HTMLElement; value: () => MediaRule | null }[] = [];
  const addRow = (r: MediaRule) => {
    const type = select(['user', 'group', 'role', 'authenticated', 'guest'].map((x) => ({ value: x, label: t(`acl.${x}`) })), r.subject_type);
    const groupSel = select(groups.map((g) => ({ value: String(g.id), label: g.name })), r.subject_type === 'group' ? String(r.subject_id) : undefined);
    const roleSel = select(roles.map((x) => ({ value: String(x.id), label: x.name })), r.subject_type === 'role' ? String(r.subject_id) : undefined);
    const user = userPicker({ label: t('acl.user'), initial: r.subject_type === 'user' && r.subject_id ? [{ id: r.subject_id, name: `#${r.subject_id}` }] : [] });
    const who = h('span', { class: 'ew-media-rule-who' });
    const showWho = () => who.replaceChildren(type.value === 'group' ? groupSel : type.value === 'role' ? roleSel : type.value === 'user' ? user.el : '');
    type.addEventListener('change', showWho);
    showWho();
    const boxes = MEDIA_RIGHTS.map((p) => checkbox(t(`media.right.${p}`), r.perms.includes(p)));
    const row: HTMLElement = h('li', { class: 'ew-media-rule' },
      h('label', { class: 'sr-only' }, t('acl.subject_type')), type, who, ...boxes.map((b) => b.el),
      button(t('common.remove'), () => { row.remove(); rows.splice(rows.indexOf(entry), 1); }, { variant: 'subtle', ariaLabel: t('common.remove') }));
    const entry = {
      el: row,
      value: (): MediaRule | null => {
        const perms = MEDIA_RIGHTS.filter((_, i) => boxes[i].input.checked);
        if (!perms.length) return null;
        let id: number | null = null;
        if (type.value === 'group') id = Number(groupSel.value);
        if (type.value === 'role') id = Number(roleSel.value);
        if (type.value === 'user') {
          id = user.value()[0] ?? null;
          if (!id) throw new Error(t('acl.user_not_found'));
        }
        return { subject_type: type.value, subject_id: id, perms: [...perms] };
      },
    };
    rows.push(entry);
    list.append(row);
  };
  rules.forEach(addRow);
  const add = button(t('media.add_right'), () => addRow({ subject_type: 'group', perms: ['view', 'download'] }), { variant: 'subtle' });
  const box = h('div', { class: 'ew-media-rights' }, list, add);
  const sync = () => { box.hidden = !enable.input.checked; };
  enable.input.addEventListener('change', sync);
  sync();
  return {
    el: h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('media.rights')), enable.el, box),
    value: () => (enable.input.checked ? rows.map((r) => r.value()).filter((x): x is MediaRule => x !== null) : null),
  };
}

// ---------------------------------------------------------------- upload

/** Upload dialog; resolves with the new medium (null when cancelled). */
// ---------------------------------------------------------------- file sources and medium actions of plugins

/** What the upload dialog sends with a file (the fields of the medium). */
export interface UploadMeta { category_id: number; title: string; alt: string; description: string; download: boolean; watermark: unknown; acl: unknown; element_id?: number }

/** A place files come from besides this computer (a plugin, e.g. a cloud
 * drive of the person): the upload dialog offers it as a choice. */
export interface FileSource {
  /** "<plugin id>.<name>" */
  id: string;
  label: () => string;
  /** Offered only when true (e.g. the person connected the drive). */
  available: () => boolean | Promise<boolean>;
  /** Lets the person choose a file; null when cancelled. */
  choose: () => Promise<{ name: string; ref: string } | null>;
  /** Copies the chosen file into the media library (the server checks
   * rights, size, quota and filters as for an upload). */
  importTo: (ref: string, meta: UploadMeta) => Promise<Medium>;
}

/** An action of a plugin on a medium (e.g. save it to a cloud drive). */
export interface MediumAction {
  id: string;
  label: () => string;
  visible: (m: Medium) => boolean | Promise<boolean>;
  run: (m: Medium) => void | Promise<void>;
}

const fileSources: FileSource[] = [];
const mediumActions: MediumAction[] = [];

/** Adds a file source to the upload dialog. */
export function registerFileSource(src: FileSource): void {
  const i = fileSources.findIndex((x) => x.id === src.id);
  if (i >= 0) fileSources[i] = src; else fileSources.push(src);
}

/** Adds an action to the details of a medium. */
export function registerMediumAction(a: MediumAction): void {
  const i = mediumActions.findIndex((x) => x.id === a.id);
  if (i >= 0) mediumActions[i] = a; else mediumActions.push(a);
}

/** The items whose check says yes; a check that fails counts as no (a
 * plugin never breaks the dialog). */
async function allowed<T>(items: T[], check: (x: T) => boolean | Promise<boolean>): Promise<T[]> {
  const ok = await Promise.all(items.map(async (x) => { try { return await check(x); } catch { return false; } }));
  return items.filter((_, i) => ok[i]);
}

export function uploadDialog(opts: { categoryId?: number; accept?: string; elementId?: number } = {}): Promise<Medium | null> {
  return new Promise((resolve) => {
    void (async () => {
      let done = false;
      const file = h('input', { type: 'file', class: 'ew-input', accept: opts.accept ?? '' }) as HTMLInputElement;
      const cat = await categorySelect({ selected: opts.categoryId, perm: 'create' });
      const title = textInput();
      const alt = textInput();
      const desc = textArea({ rows: 2 });
      const download = checkbox(t('media.download_allowed'), true, { help: t('media.download_help') });
      const wm = watermarkFields({ mode: 'none', user: true, date: true, comment: '' }, true);
      const rights = await rightsFields(false, []);
      const altField = field(t('media.alt'), alt, { help: t('media.alt_help') });
      // uploaded from a page: attached to it, while the category stays that of the page
      const attach = opts.elementId ? checkbox(t('media.attach'), true, { help: t('media.attach_help') }) : null;
      file.addEventListener('change', () => {
        const f = file.files?.[0];
        if (f && !title.value) title.value = f.name.replace(/\.[^.]+$/, '');
        altField.hidden = !!f && !f.type.startsWith('image/');
      });
      // other places the file may come from (plugins, e.g. a cloud drive)
      const sources = await allowed(fileSources, (x) => x.available());
      let picked: { src: FileSource; ref: string } | null = null;
      const fileField = field(t('media.file'), file, { required: !sources.length });
      const pickedName = h('p', { class: 'ew-help', 'aria-live': 'polite' });
      const from = sources.length ? h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('media.from')),
        h('div', { class: 'ew-actions' }, ...sources.map((src) => button(src.label(), async () => {
          const c = await src.choose();
          if (!c) return;
          picked = { src, ref: c.ref };
          file.value = '';
          pickedName.textContent = t('media.picked', { name: c.name, source: src.label() });
          if (!title.value) title.value = c.name.replace(/\.[^.]+$/, '');
        }, { variant: 'secondary' }))), pickedName) : null;
      file.addEventListener('change', () => { picked = null; pickedName.textContent = ''; });
      formDialog(t('media.upload'), [fileField, from, cat.field(t('media.category'), { required: true, help: t('media.category_help') }), attach?.el ?? null,
        field(t('common.title'), title), altField, field(t('common.description'), desc), download.el, wm.el, rights.el], t('media.upload'), async () => {
        const f = file.files?.[0];
        if (!f && !picked) throw new Error(t('media.file'));
        const catId = cat.value();
        if (!catId) throw new Error(t('media.category'));
        const meta: UploadMeta = { category_id: catId, title: title.value.trim(), alt: alt.value.trim(), description: desc.value.trim(),
          download: download.input.checked, watermark: wm.value(), acl: rights.value() };
        if (attach?.input.checked) {
          if (catId !== opts.categoryId) throw new Error(t('media.attach_category'));
          meta.element_id = opts.elementId;
        }
        const m = f ? await uploadMedium(f, meta as unknown as Record<string, unknown>) : await picked!.src.importTo(picked!.ref, meta);
        done = true;
        toast(t('media.uploaded'));
        resolve(m);
      }, { wide: true, onClose: () => { if (!done) resolve(null); } });
    })();
  });
}

// ---------------------------------------------------------------- viewer

/** Shows a medium; view-only content is protected and PDFs are shown page by page as images. */
export async function mediaViewer(m: Medium): Promise<HTMLElement> {
  const wrap = h('div', { class: 'ew-media-view' });
  if (isImage(m)) {
    // the stored size reserves the room before the image loads (nothing below moves)
    wrap.append(h('img', { src: mediaURL(m), alt: m.alt || m.title || '', width: m.width || undefined, height: m.height || undefined, draggable: m.view_only ? 'false' : 'true' }));
  } else if (isPDF(m)) {
    const info = await api.get<{ pages?: number }>(`/api/v1/media/${m.id}/view`).catch(() => null);
    if (info && info.pages) {
      // shown as images: protected or with a watermark
      let page = 1;
      const img = h('img', { class: 'ew-media-page', alt: t('media.page_of', { page: '1', pages: String(info.pages) }) }) as HTMLImageElement;
      const label = h('span', { 'aria-live': 'polite' });
      const show = () => {
        img.src = `/api/v1/media/${m.id}/view${qs({ page })}`;
        img.alt = t('media.page_of', { page: String(page), pages: String(info.pages) });
        label.textContent = img.alt;
      };
      const prev = button(t('media.prev_page'), () => { if (page > 1) { page--; show(); } }, { variant: 'subtle' });
      const next = button(t('media.next_page'), () => { if (page < (info.pages ?? 1)) { page++; show(); } }, { variant: 'subtle' });
      show();
      wrap.append(h('div', { class: 'ew-media-pager' }, prev, label, next), img);
    } else {
      wrap.append(h('iframe', { src: mediaURL(m), title: m.title || m.name, class: 'ew-media-pdf' }));
    }
  } else if (m.mime.startsWith('video/')) {
    wrap.append(h('video', { src: mediaURL(m), controls: true, controlslist: m.view_only ? 'nodownload' : '' }));
  } else if (m.mime.startsWith('audio/')) {
    wrap.append(h('audio', { src: mediaURL(m), controls: true, controlslist: m.view_only ? 'nodownload' : '' }));
  } else {
    wrap.append(h('p', null, m.view_only ? t('media.not_viewable') : t('media.download_to_open')));
  }
  return m.view_only ? protect(wrap) : wrap;
}

// ---------------------------------------------------------------- image editor

interface EdOp { type: string; [k: string]: unknown }

/** Image editor: steps are previewed on a canvas and applied on the server as a new version. */
export function imageEditor(m: Medium, done: (m: Medium) => void): void {
  const ops: EdOp[] = [];
  const canvas = h('canvas', { class: 'ew-imged-canvas', role: 'img', 'aria-label': t('media.editor_preview') }) as HTMLCanvasElement;
  const ctx = canvas.getContext('2d');
  const src = new Image();
  src.src = mediaURL(m, { w: 1200 });
  const scale = () => (m.width > 1200 ? 1200 / m.width : 1);
  const steps = h('ol', { class: 'ew-imged-steps', 'aria-label': t('media.editor_steps') });
  let crop: { x: number; y: number; w: number; h: number } | null = null;

  // preview: apply the steps with canvas operations (the server does the real work)
  const render = () => {
    if (!ctx || !src.complete) return;
    let cur: HTMLCanvasElement = document.createElement('canvas');
    cur.width = src.naturalWidth;
    cur.height = src.naturalHeight;
    cur.getContext('2d')?.drawImage(src, 0, 0);
    const s = scale();
    for (const o of ops) {
      const n = document.createElement('canvas');
      const c = n.getContext('2d');
      if (!c) continue;
      if (o.type === 'crop') {
        const [x, y, w, hh] = [Number(o.x) * s, Number(o.y) * s, Number(o.w) * s, Number(o.h) * s];
        n.width = Math.max(1, Math.round(w));
        n.height = Math.max(1, Math.round(hh));
        c.drawImage(cur, x, y, w, hh, 0, 0, n.width, n.height);
      } else if (o.type === 'rotate') {
        // any angle: the canvas holds the whole turned image (as on the server)
        const rad = (Number(o.deg) * Math.PI) / 180;
        const [sin, cos] = [Math.abs(Math.sin(rad)), Math.abs(Math.cos(rad))];
        n.width = Math.max(1, Math.ceil(cur.width * cos + cur.height * sin - 1e-9));
        n.height = Math.max(1, Math.ceil(cur.width * sin + cur.height * cos - 1e-9));
        c.translate(n.width / 2, n.height / 2);
        c.rotate(rad);
        c.drawImage(cur, -cur.width / 2, -cur.height / 2);
      } else if (o.type === 'flip') {
        n.width = cur.width;
        n.height = cur.height;
        if (o.vertical) { c.translate(0, n.height); c.scale(1, -1); } else { c.translate(n.width, 0); c.scale(-1, 1); }
        c.drawImage(cur, 0, 0);
      } else if (o.type === 'redact') {
        n.width = cur.width;
        n.height = cur.height;
        c.drawImage(cur, 0, 0);
        const [x, y, w, hh] = [Number(o.x) * s, Number(o.y) * s, Number(o.w) * s, Number(o.h) * s];
        if (o.mode === 'fill') {
          c.fillStyle = '#000';
          c.fillRect(x, y, w, hh);
        } else {
          // blocks as on the server: scaled down and up again without smoothing
          const b = Math.max(12, Number(o.size) || 16) * s;
          const t2 = document.createElement('canvas');
          t2.width = Math.max(1, Math.ceil(w / b));
          t2.height = Math.max(1, Math.ceil(hh / b));
          t2.getContext('2d')?.drawImage(cur, x, y, w, hh, 0, 0, t2.width, t2.height);
          c.imageSmoothingEnabled = false;
          c.drawImage(t2, 0, 0, t2.width, t2.height, x, y, w, hh);
        }
      } else if (o.type === 'resize') {
        const w = Number(o.w) * s || (cur.width * (Number(o.h) * s)) / cur.height;
        const hh = Number(o.h) * s || (cur.height * w) / cur.width;
        n.width = Math.max(1, Math.round(w));
        n.height = Math.max(1, Math.round(hh));
        c.drawImage(cur, 0, 0, n.width, n.height);
      } else {
        n.width = cur.width;
        n.height = cur.height;
        const f: string[] = [];
        if (o.type === 'adjust') f.push(`brightness(${100 + Number(o.brightness ?? 0)}%)`, `contrast(${100 + Number(o.contrast ?? 0)}%)`, `saturate(${100 + Number(o.saturation ?? 0)}%)`);
        if (o.type === 'grayscale') f.push('grayscale(1)');
        if (o.type === 'blur') f.push(`blur(${Number(o.radius) * s}px)`);
        c.filter = f.join(' ') || 'none';
        c.drawImage(cur, 0, 0);
      }
      cur = n;
    }
    canvas.width = cur.width;
    canvas.height = cur.height;
    ctx.drawImage(cur, 0, 0);
    if (crop) {
      ctx.strokeStyle = '#fff';
      ctx.setLineDash([6, 4]);
      ctx.lineWidth = 2;
      ctx.strokeRect(crop.x, crop.y, crop.w, crop.h);
    }
    steps.replaceChildren(...ops.map((o) => h('li', null, t(`media.op.${o.type}`))));
  };
  src.addEventListener('load', render);

  // crop with the mouse (or the numeric fields)
  const cx = textInput({ type: 'number', value: '0' });
  const cy = textInput({ type: 'number', value: '0' });
  const cw = textInput({ type: 'number', value: String(m.width) });
  const ch = textInput({ type: 'number', value: String(m.height) });
  // a fixed aspect ratio for the crop (free by default): the mouse keeps
  // it, and the height follows the width in the fields
  // "original": the ratio of the image as it is now (after the steps so far)
  const ratio = select([{ value: '', label: t('media.ratio_free') }, { value: 'original', label: t('media.ratio_original') },
    ...['1:1', '4:3', '3:2', '16:9', '3:4', '2:3', '9:16'].map((r) => ({ value: r, label: r }))], '');
  const ratioOf = (): number | null => {
    if (ratio.value === 'original') return canvas.width && canvas.height ? canvas.width / canvas.height : null;
    const [a, b] = ratio.value.split(':').map(Number);
    return a && b ? a / b : null;
  };
  const keepRatio = () => {
    const r = ratioOf();
    if (r) ch.value = String(Math.max(1, Math.round(Number(cw.value) / r)));
  };
  cw.addEventListener('input', keepRatio);
  ratio.addEventListener('change', keepRatio);
  let start: { x: number; y: number } | null = null;
  const pos = (ev: PointerEvent) => {
    const r = canvas.getBoundingClientRect();
    return { x: ((ev.clientX - r.left) * canvas.width) / r.width, y: ((ev.clientY - r.top) * canvas.height) / r.height };
  };
  canvas.addEventListener('pointerdown', (ev) => { start = pos(ev); canvas.setPointerCapture(ev.pointerId); });
  canvas.addEventListener('pointermove', (ev) => {
    if (!start) return;
    const p = pos(ev);
    const r = ratioOf();
    if (r) {
      // the height follows the width, in the direction of the mouse
      const w = Math.abs(p.x - start.x);
      p.y = start.y + Math.sign(p.y - start.y || 1) * (w / r);
    }
    crop = { x: Math.min(start.x, p.x), y: Math.min(start.y, p.y), w: Math.abs(p.x - start.x), h: Math.abs(p.y - start.y) };
    const s = scale();
    [cx.value, cy.value, cw.value, ch.value] = [crop.x, crop.y, crop.w, crop.h].map((v) => String(Math.round(v / s)));
    render();
  });
  canvas.addEventListener('pointerup', () => { start = null; });

  const add = (o: EdOp) => { ops.push(o); crop = null; render(); };
  const bright = textInput({ type: 'range', value: '0' });
  const contrast = textInput({ type: 'range', value: '0' });
  const sat = textInput({ type: 'range', value: '0' });
  for (const r of [bright, contrast, sat]) { r.min = '-100'; r.max = '100'; }
  const blur = textInput({ type: 'number', value: '2' });
  // a free angle (e.g. to straighten a photo), in steps of a tenth of a degree
  const angle = textInput({ type: 'number', value: '0' });
  Object.assign(angle, { min: '-180', max: '180', step: '0.1' });
  const rw = textInput({ type: 'number', value: String(m.width) });
  const redactMode = select([{ value: 'fill', label: t('media.redact_fill') }, { value: 'pixelate', label: t('media.redact_pixelate') }], 'fill');
  const note = textInput({ placeholder: t('media.version_note') });

  const tools = h('div', { class: 'ew-imged-tools' },
    h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('media.op.crop')), h('p', { class: 'ew-help' }, t('media.crop_help')),
      field(t('media.ratio'), ratio),
      h('div', { class: 'ew-imged-row' }, field('X', cx), field('Y', cy), field(t('media.width'), cw), field(t('media.height'), ch)),
      button(t('media.op.crop'), () => add({ type: 'crop', x: +cx.value, y: +cy.value, w: +cw.value, h: +ch.value }))),
    h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('media.op.redact')), h('p', { class: 'ew-help' }, t('media.redact_help')),
      field(t('media.redact_mode'), redactMode),
      button(t('media.redact_area'), () => add({ type: 'redact', x: +cx.value, y: +cy.value, w: +cw.value, h: +ch.value, mode: redactMode.value, size: 16 }))),
    h('div', { class: 'ew-imged-row' },
      button(t('media.rotate_left'), () => add({ type: 'rotate', deg: 270 })), button(t('media.rotate_right'), () => add({ type: 'rotate', deg: 90 })),
      button(t('media.flip_h'), () => add({ type: 'flip' })), button(t('media.flip_v'), () => add({ type: 'flip', vertical: true })),
      button(t('media.op.grayscale'), () => add({ type: 'grayscale' }))),
    h('div', { class: 'ew-imged-row' }, field(t('media.angle'), angle, { help: t('media.angle_help') }),
      button(t('media.rotate_by'), () => {
        const deg = Number(angle.value);
        if (!Number.isFinite(deg) || deg < -180 || deg > 180) { toast(t('media.angle_range'), 'error'); return; }
        if (deg) add({ type: 'rotate', deg });
      })),
    h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('media.op.adjust')),
      field(t('media.brightness'), bright), field(t('media.contrast'), contrast), field(t('media.saturation'), sat),
      button(t('common.apply'), () => add({ type: 'adjust', brightness: +bright.value, contrast: +contrast.value, saturation: +sat.value }))),
    h('div', { class: 'ew-imged-row' }, field(t('media.blur_radius'), blur), button(t('media.op.blur'), () => add({ type: 'blur', radius: +blur.value })),
      field(t('media.new_width'), rw), button(t('media.op.resize'), () => add({ type: 'resize', w: +rw.value }))),
    button(t('media.undo'), () => { ops.pop(); render(); }, { variant: 'subtle' }), field(t('media.version_note'), note));

  const dlg = openDialog(t('media.editor_title', { name: m.title || m.name }), h('div', { class: 'ew-imged' }, h('div', { class: 'ew-imged-stage' }, canvas, steps), tools), [
    button(t('common.cancel'), () => dlg.close(), { variant: 'subtle' }),
    button(t('media.save_version'), async () => {
      if (!ops.length) { toast(t('media.no_steps'), 'error'); return; }
      try {
        const res = await api.post<Medium>(`media/${m.id}/edit`, { ops, note: note.value.trim() });
        toast(t('media.version_saved', { v: String(res.version) }));
        dlg.close();
        // the older versions still show what was made unreadable
        if (ops.some((o) => o.type === 'redact') && has(m, 'manage') && await confirmDialog(t('media.purge_after_redact'), t('media.purge_versions'), true)) {
          await purgeVersions(m);
        }
        done(res);
      } catch (e) {
        toast(errorText(e), 'error');
      }
    }, { variant: 'primary' }),
  ], { wide: true });
}

/** Deletes all older versions of a medium with their content (right "manage"). */
async function purgeVersions(m: Medium): Promise<void> {
  try {
    const r = await api.del<{ versions: number; files: number; kept: number }>(`media/${m.id}/versions`);
    toast(r.kept ? t('media.purged_kept', { n: String(r.versions), kept: String(r.kept) }) : t('media.purged', { n: String(r.versions) }));
  } catch (e) {
    toast(errorText(e), 'error');
  }
}

// ---------------------------------------------------------------- details

/** Details dialog: preview, texts, versions, usage, rights, delete. */
/** Opens a medium: in the default office program when the settings say "always open there", else the details. */
export async function openMedium(m: Medium, changed: () => void = () => undefined, others: FilePlace[] = []): Promise<void> {
  const ext = await externalDefault(m);
  if (ext) {
    navigate(officeURL(m.id, ext.viewer));
    return;
  }
  await mediaDetails(m.id, changed, others);
}

/** Details of a medium; others are further places of the same file (the
 * list of all files of every source), shown with links. */
export async function mediaDetails(id: number, changed: () => void, others: FilePlace[] = []): Promise<void> {
  let m = await api.get<Medium>(`media/${id}`);
  const body = h('div', { class: 'ew-media-details' });
  const dlg = openDialog(m.title || m.name, body, [], { wide: true, onClose: changed });
  const draw = async () => {
    dlg.setTitle(m.title || m.name); // after renaming too
    const parts: Child[] = [await mediaViewer(m)];
    const meta = h('dl', { class: 'ew-media-meta' },
      h('dt', null, t('media.file')), h('dd', null, m.name),
      h('dt', null, t('media.size')), h('dd', null, `${humanSize(m.size)}${m.width ? ` · ${m.width}×${m.height}` : ''}`),
      h('dt', null, t('media.version')), h('dd', null, String(m.version)),
      h('dt', null, t('media.changed')), h('dd', null, fmtDate(m.updated_at, state.lang)),
      h('dt', null, t('media.wm.title')), h('dd', null, t(`media.wm.${m.watermark.mode}`)),
      h('dt', null, t('media.access')), h('dd', null, m.view_only ? t('media.view_only') : t('media.downloadable')),
      m.element_id ? [h('dt', null, t('media.attached_to')), h('dd', null, h('a', { href: `/e/${m.element_id}` }, `#${m.element_id}`), ' ',
        has(m, 'edit') ? button(t('media.detach'), async () => {
          // detaching needs the right to edit the page (checked by the server)
          try { m = await api.patch<Medium>(`media/${m.id}`, { element_id: 0 }); toast(t('media.detached')); await draw(); } catch (e) { toast(errorText(e), 'error'); }
        }, { variant: 'link' }) : null)] : null);
    parts.push(meta);
    const actions = h('div', { class: 'ew-form-actions' });
    actions.append(...await officeButtons(m));
    if (!m.view_only) actions.append(h('a', { href: mediaURL(m, { download: true }), class: 'ew-btn', download: '' }, t('media.download')));
    for (const a of await allowed(mediumActions, (x) => x.visible(m))) {
      actions.append(button(a.label(), async () => {
        try { await a.run(m); } catch (e) { toast(errorText(e), 'error'); }
      }));
    }
    if (has(m, 'edit')) {
      actions.append(button(t('media.edit_texts'), () => void editTexts()));
      if (isImage(m)) actions.append(button(t('media.edit_image'), () => imageEditor(m, (n) => { m = n; void draw(); })));
      actions.append(button(t('media.replace'), () => void replaceFile()));
    }
    if (has(m, 'manage')) actions.append(button(t('media.settings'), () => void editSettings()));
    if (has(m, 'delete')) {
      actions.append(button(t('common.delete'), async () => {
        if (!(await confirmDialog(t('media.delete_confirm', { name: m.title || m.name }), t('common.delete'), true))) return;
        await api.del(`media/${m.id}`);
        toast(t('media.deleted'));
        dlg.close();
      }, { variant: 'danger' }));
    }
    parts.push(actions);
    // views of extensions for this type of file (place file.view): each
    // opens below its button, read by the plugin with the person's rights
    const fileViews = await api.get<{ views: FileViewInfo[] }>(`/api/v1/media/${m.id}/views`).then((r) => r.views, () => []);
    if (fileViews.length) {
      const box = h('div', { class: 'ew-plugin-view', 'aria-live': 'polite' });
      parts.push(h('h3', null, t('media.plugin_views')), h('div', { class: 'ew-form-actions' },
        ...fileViews.map((fv) => button(inLang(fv.label), () => void showFileView(box, m.id, fv), { variant: 'secondary' }))), box);
    }
    const usage = await api.get<number[]>(`media/${m.id}/usage`).catch(() => []);
    parts.push(h('h3', null, t('media.usage')), usage.length ? h('ul', null, ...usage.map((e) => h('li', null, h('a', { href: `/e/${e}` }, `#${e}`)))) : h('p', null, t('media.unused')));
    if (others.length) parts.push(h('h3', null, t('media.places_more')), placeList(others, () => dlg.close()));
    if (has(m, 'edit')) {
      const versions = await api.get<MediaVersion[]>(`media/${m.id}/versions`).catch(() => []);
      parts.push(h('h3', null, t('media.versions')), h('table', { class: 'ew-table' },
        h('thead', null, h('tr', null, ...[t('media.version'), t('media.changed'), t('media.size'), t('media.version_note'), ''].map((x) => h('th', { scope: 'col' }, x)))),
        h('tbody', null, ...versions.map((v) => h('tr', null, h('td', null, String(v.version)), h('td', null, fmtDate(v.created_at, state.lang)),
          h('td', null, `${humanSize(v.size)}${v.width ? ` · ${v.width}×${v.height}` : ''}`), h('td', null, v.note || (v.ops.length ? t('media.edited') : '')),
          h('td', null, v.version === m.version ? t('media.current') : h('span', null,
            h('a', { href: mediaURL(m, { v: v.version }), target: '_blank', rel: 'noopener' }, t('media.show')), ' ',
            button(t('media.restore'), async () => { m = await api.post<Medium>(`media/${m.id}/versions/${v.version}/restore`); toast(t('media.restored')); void draw(); }, { variant: 'link' }))))))));
      if (has(m, 'manage') && versions.length > 1) {
        parts.push(h('p', { class: 'ew-help' }, t('media.purge_help')), button(t('media.purge_versions'), async () => {
          if (!(await confirmDialog(t('media.purge_confirm', { n: String(versions.length - 1) }), t('media.purge_versions'), true))) return;
          await purgeVersions(m);
          void draw();
        }, { variant: 'danger' }));
      }
    }
    body.replaceChildren();
    append(body, parts);
  };
  const editTexts = async () => {
    const title = textInput({ value: m.title });
    const alt = textInput({ value: m.alt });
    const desc = textArea({ value: m.description, rows: 3 });
    const name = textInput({ value: m.name });
    formDialog(t('media.edit_texts'), [field(t('media.file_name'), name), field(t('common.title'), title), field(t('media.alt'), alt, { help: t('media.alt_help') }), field(t('common.description'), desc)],
      t('common.save'), async () => {
        m = await api.patch<Medium>(`media/${m.id}`, { name: name.value, title: title.value, alt: alt.value, description: desc.value });
        toast(t('common.saved'));
        void draw();
      });
  };
  const replaceFile = async () => {
    const file = h('input', { type: 'file', class: 'ew-input' }) as HTMLInputElement;
    const note = textInput();
    formDialog(t('media.replace'), [field(t('media.file'), file, { required: true }), field(t('media.version_note'), note)], t('media.upload'), async () => {
      const f = file.files?.[0];
      if (!f) throw new Error(t('media.file'));
      m = await uploadMedium(f, { note: note.value.trim() }, `/api/v1/media/${m.id}/file`);
      toast(t('media.version_saved', { v: String(m.version) }));
      void draw();
    });
  };
  const editSettings = async () => {
    const cat = await categorySelect({ selected: m.category_id, perm: 'create' });
    const download = checkbox(t('media.download_allowed'), m.download, { help: t('media.download_help') });
    const wm = watermarkFields(m.watermark, false);
    const rules = m.own_acl ? await api.get<MediaRule[]>(`media/${m.id}/acl`) : [];
    const rights = await rightsFields(m.own_acl, rules);
    formDialog(t('media.settings'), [cat.field(t('media.category')), download.el, wm.el, rights.el], t('common.save'), async () => {
      const r = rights.value();
      m = await api.patch<Medium>(`media/${m.id}`, { category_id: cat.value(), download: download.input.checked, watermark: wm.value(), own_acl: r !== null, ...(r !== null ? { acl: r } : {}) });
      toast(t('common.saved'));
      void draw();
    }, { wide: true });
  };
  await draw();
}

// ---------------------------------------------------------------- library and picker

/** Grid of media with search and filters; onPick turns it into a picker. */
export async function mediaBrowser(opts: { categoryId?: number; type?: string; onPick?: (m: Medium) => void } = {}): Promise<HTMLElement> {
  const cat = await categorySelect({ selected: opts.categoryId, perm: 'view', noneLabel: t('media.all_categories'), onChange: () => void load() });
  const q = textInput({ type: 'search', placeholder: t('media.search') });
  const type = select(['', 'image', 'pdf', 'document', 'video', 'audio'].map((v) => ({ value: v, label: t(`media.type.${v || 'all'}`) })), opts.type ?? '');
  const grid = h('ul', { class: 'ew-media-grid', 'aria-live': 'polite' });
  const status = h('p', { class: 'ew-help', role: 'status' });
  let timer = 0;
  const fresh = newest();
  const load = async () => {
    const current = fresh();
    status.textContent = t('common.loading');
    try {
      const list = await api.get<Medium[]>(`media${qs({ category: cat.value() || undefined, recursive: cat.value() ? 1 : undefined, q: q.value.trim() || undefined, type: type.value || undefined, limit: 120 })}`);
      if (!current()) return;
      grid.replaceChildren(...list.map((m) => h('li', { class: 'ew-media-item' },
        // the name comes from the visible text (WCAG 2.5.3); type and view-only for screen readers
        h('button', { type: 'button', class: 'ew-media-tile' },
          h('span', { class: 'ew-media-thumb', 'aria-hidden': 'true' }, mediaThumb(m)), h('span', { class: 'ew-media-name', title: m.title || m.name }, m.title || m.name),
          m.name.includes('.') ? h('span', { class: 'sr-only' }, ` (${m.name.split('.').pop()!.toUpperCase()})`) : null,
          m.view_only ? h('span', { class: 'sr-only' }, ` (${t('media.view_only')})`) : null))));
      grid.querySelectorAll<HTMLButtonElement>('.ew-media-tile').forEach((b, i) => b.addEventListener('click', () => {
        const m = list[i];
        if (opts.onPick) opts.onPick(m); else void openMedium(m, () => void load());
      }));
      status.textContent = list.length ? t('media.count', { n: String(list.length) }) : t('media.none');
    } catch (e) {
      if (current()) status.textContent = errorText(e);
    }
  };
  q.addEventListener('input', () => { clearTimeout(timer); timer = window.setTimeout(() => void load(), 300); });
  type.addEventListener('change', () => void load());
  const up = button(t('media.upload'), async () => {
    const m = await uploadDialog({ categoryId: cat.value() || opts.categoryId });
    if (m) {
      if (opts.onPick) opts.onPick(m); else void load();
    }
  }, { variant: 'primary' });
  void load();
  return h('div', { class: 'ew-media-browser' },
    h('div', { class: 'ew-media-toolbar' }, cat.field(t('media.category')), field(t('media.search'), q), field(t('media.type.label'), type), up),
    status, grid);
}

/** Lets the user choose (or upload) a medium; null when cancelled. */
export function pickMedium(opts: { categoryId?: number; type?: string } = {}): Promise<Medium | null> {
  opts = { categoryId: ctx.categoryId || undefined, ...opts };
  return new Promise((resolve) => {
    let picked = false;
    void (async () => {
      const dlg = openDialog(t('media.pick'), h('div'), [button(t('common.cancel'), () => dlg.close(), { variant: 'subtle' })],
        { wide: true, onClose: () => { if (!picked) resolve(null); } });
      const browser = await mediaBrowser({ ...opts, onPick: (m) => { picked = true; resolve(m); dlg.close(); } });
      dlg.dialog.querySelector('.ew-dialog-body')?.replaceChildren(browser);
    })();
  });
}

// ---------------------------------------------------------------- all files of every source

/** A place where a stored file is shown (GET /api/v1/media/files). */
export interface FilePlace { kind: string; id?: number; ref?: string; title: string; category_id?: number; type?: string; url: string; file?: string; view_only?: boolean; label?: string; label_names?: Record<string, string> }
/** A source of plugins in the list (GET /api/v1/media/sources). */
interface LibrarySource { id: string; label?: string; label_names?: Record<string, string> }
/** A stored file with the places the viewer may see. */
export interface LibraryFile { hash: string; name: string; mime: string; size: number; created_at: string; updated_at: string; places: FilePlace[] }

const CORE_SOURCES = ['media', 'attachment', 'page', 'draft', 'template'] as const;

/** Name a plugin brings along, in the language of the interface (else English). */
function ownName(names?: Record<string, string>): string {
  return names ? names[state.lang] || names.en || '' : '';
}

/** Name of the kind of a place (plugins: their translation or their own
 * name, else their id). */
function sourceLabel(p: FilePlace): string {
  return (CORE_SOURCES as readonly string[]).includes(p.kind) ? t(`media.source.${p.kind}`) : ownName(p.label_names) || (p.label ? t(p.label) : p.kind);
}

/** Address that delivers the file of a place: a file a plugin published to
 * the site (its place is sdk:ID, a name only the wiki gives) comes from
 * GET /api/v1/published-files/{id}, the file of any other place from the
 * address the server names. */
function placeFile(p: FilePlace): string | undefined {
  const published = /^sdk:([1-9]\d*)$/.exec(p.ref ?? '');
  return published && p.file ? `/api/v1/published-files/${published[1]}` : p.file;
}

/** Thumbnail of a file of any source: pictures where a place delivers them. */
function fileThumb(f: LibraryFile): HTMLElement {
  const medium = f.places.find((p) => p.kind === 'media' && p.id);
  // files of pages and drafts, and files plugins published
  const pic = isImage(f) ? (medium ? mediaURL({ id: medium.id! }, { w: 200 }) : f.places.map(placeFile).find((u) => u?.startsWith('/api/v1/files/') || u?.startsWith('/api/v1/published-files/'))) : undefined;
  if (pic) {
    const img = h('img', { src: pic, alt: '', loading: 'lazy', width: 200, height: 200, draggable: medium?.view_only ? 'false' : 'true' });
    return medium?.view_only ? protect(img) : img;
  }
  const ext = (f.name.split('.').pop() ?? '').slice(0, 5).toUpperCase();
  return h('span', { class: 'ew-media-icon', 'aria-hidden': 'true' }, isPDF(f) ? 'PDF' : ext || '?');
}

/** Details of a file outside the media library: its places with links and
 * the address to open it where a place delivers it. */
function fileDetails(f: LibraryFile): void {
  const open = f.places.map(placeFile).find((u) => u);
  const list = placeList(f.places, () => dlg.close());
  const dlg = openDialog(f.name, h('div', null,
    h('p', null, `${f.mime} · ${humanSize(f.size)} · ${fmtDate(f.created_at, state.lang)}`),
    h('h3', null, t('media.places')), list,
    open ? h('p', null, h('a', { href: open, class: 'ew-btn ew-btn--secondary', target: '_blank', rel: 'noopener' }, t('media.file_open'))) : null),
  [button(t('common.close'), () => dlg.close(), { variant: 'subtle' })]);
}

/** The places of a file as a list of links, each with its source. */
function placeList(places: FilePlace[], leave: () => void): HTMLElement {
  const list = h('ul', { class: 'ew-media-places' }, ...places.map((p) => h('li', null,
    h('span', { class: 'ew-media-source' }, `${sourceLabel(p)}: `),
    p.url ? h('a', { href: p.url }, p.title || t('media.untitled')) : p.title || t('media.untitled'))));
  list.querySelectorAll('a').forEach((a) => a.addEventListener('click', leave));
  return list;
}

/** The media library: the files of every source (media library,
 * attachments, pages, drafts, plugins) with filters for source, category,
 * type and name; each file shows where it is used. */
export async function fileLibrary(opts: { categoryId?: number } = {}): Promise<HTMLElement> {
  const cat = await categorySelect({ selected: opts.categoryId, perm: 'view', noneLabel: t('media.all_categories'), onChange: () => void load() });
  const q = textInput({ type: 'search', placeholder: t('media.search') });
  const type = select(['', 'image', 'pdf', 'document', 'video', 'audio', 'other'].map((v) => ({ value: v, label: t(`media.type.${v || 'all'}`) })), '');
  // the sources of the core, then those of plugins (forms, published files)
  const extra = await api.get<{ sources: LibrarySource[] }>('media/sources').then((r) => r.sources).catch(() => [] as LibrarySource[]);
  const sources = [...CORE_SOURCES.map((k) => ({ kind: k as string, box: checkbox(t(`media.source.${k}`), true) })),
    ...extra.map((x) => ({ kind: x.id, box: checkbox(ownName(x.label_names) || (x.label ? t(x.label) : x.id), true) }))];
  const sourceSet = h('fieldset', { class: 'ew-fieldset ew-media-sources' }, h('legend', null, t('media.source.label')), ...sources.map((s) => s.box.el));
  const grid = h('ul', { class: 'ew-media-grid' });
  const status = h('p', { class: 'ew-help', role: 'status' });
  let shown: LibraryFile[] = [];
  let offset = 0;
  const more = button(t('media.more'), () => void load(true));
  more.hidden = true;
  let timer = 0;
  const fresh = newest();
  const tile = (f: LibraryFile): HTMLElement => {
    // a file of the media library is named by the title of its newest
    // medium and opens its details, which list the other places too
    const medium = f.places.find((p) => p.kind === 'media' && p.id);
    const name = medium?.title || f.name;
    const b = h('button', { type: 'button', class: 'ew-media-tile' },
      h('span', { class: 'ew-media-thumb', 'aria-hidden': 'true' }, fileThumb(f)),
      // the name comes from the visible text (WCAG 2.5.3); type and view-only for screen readers
      h('span', { class: 'ew-media-name', title: name }, name),
      f.name.includes('.') ? h('span', { class: 'sr-only' }, ` (${f.name.split('.').pop()!.toUpperCase()})`) : null,
      medium?.view_only ? h('span', { class: 'sr-only' }, ` (${t('media.view_only')})`) : null,
      // the source as text, not only as a symbol (WCAG 1.4.1)
      h('span', { class: 'ew-media-source' }, [...new Set(f.places.map(sourceLabel))].join(', ')));
    b.addEventListener('click', async () => {
      if (medium) {
        const m = await api.get<Medium>(`media/${medium.id}`).catch(() => null);
        if (m) void openMedium(m, () => void load(), f.places.filter((p) => p !== medium));
      } else fileDetails(f);
    });
    return h('li', { class: 'ew-media-item' }, b);
  };
  const load = async (next = false) => {
    const current = fresh();
    const chosen = sources.filter((s) => s.box.input.checked).map((s) => s.kind);
    if (!next) offset = 0;
    status.textContent = t('common.loading');
    try {
      // all sources checked: no filter, so places of every plugin are listed
      const params = new URLSearchParams(qs({ category: cat.value() || undefined, recursive: cat.value() ? 1 : undefined, q: q.value.trim() || undefined,
        type: type.value || undefined, limit: 120, offset: offset || undefined }).slice(1));
      if (chosen.length < sources.length) chosen.forEach((k) => params.append('source', k));
      const page = chosen.length === 0 ? { files: [], more: false } : await api.get<{ files: LibraryFile[]; more: boolean }>(`media/files?${params.toString()}`);
      if (!current()) return;
      shown = next ? [...shown, ...page.files] : page.files;
      offset += page.files.length;
      if (next) append(grid, page.files.map(tile)); else grid.replaceChildren(...page.files.map(tile));
      more.hidden = !page.more;
      status.textContent = shown.length ? t(page.more ? 'media.count_more' : 'media.count', { n: String(shown.length) }) : t('media.none');
    } catch (e) {
      if (current()) status.textContent = errorText(e);
    }
  };
  q.addEventListener('input', () => { clearTimeout(timer); timer = window.setTimeout(() => void load(), 300); });
  type.addEventListener('change', () => void load());
  sources.forEach((s) => s.box.input.addEventListener('change', () => void load()));
  const up = button(t('media.upload'), async () => {
    if (await uploadDialog({ categoryId: cat.value() || opts.categoryId })) void load();
  }, { variant: 'primary' });
  void load();
  return h('div', { class: 'ew-media-browser' },
    h('div', { class: 'ew-media-toolbar' }, cat.field(t('media.category')), field(t('media.search'), q), field(t('media.type.label'), type), up),
    sourceSet, status, grid, more);
}
