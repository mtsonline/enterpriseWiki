// Task list element: editor (category, view) and the "core.tasks" widget:
// a list by due date or a board by status, filters (status, only mine),
// quick entry, done with one click and moving between statuses with a
// menu (no dragging, WCAG 2.5.7). Changes of status go through the
// properties API, so all its checks and the history apply.
import {
  announce, api, button, categorySelect, checkbox, errorText, field, h, mount, pick, registerEditor, registerWidget, select, state, t, textArea, textInput, toast, userPicker,
  type EditorInstance,
} from '@ewiki/coreplugin';
import './style.css';

const BASE = '/api/v1/x/core.tasks';
const PROPS = '/api/v1/x/core.properties';
const STATUS = 'task_status';
const DONE = 'done';

interface Body { category_id: number; recursive: boolean; more_sources?: string; intro: { format: string; source: string }; view: string; show_done: boolean }
interface Choice { value: string; labels?: Record<string, string>; color?: string }
interface Column { key: string; label: string; type: string; options?: { choices?: Choice[] } }
interface Row { id: number; title: string; link: string; values: Record<string, unknown>; can_edit: boolean }
interface Info { can_create: boolean; can_manage: boolean; missing: boolean }
interface Tasks {
  config: Body; info: Info; rows: Row[]; columns: Column[]; refs: Record<string, { name: string }>; total: number; can_assign: boolean; can_complete_assigned: boolean; max: number;
}

const L = () => state.lang;

// ---------------------------------------------------------------- editor

function createEditor(container: HTMLElement, raw: unknown): EditorInstance {
  const b = { ...(raw as Body) };
  b.intro = b.intro ?? { format: 'markdown', source: '' };
  const catBox = h('div');
  let cats: Awaited<ReturnType<typeof categorySelect>> | null = null;
  void categorySelect({ selected: b.category_id, perm: 'view', noneLabel: t('core.tasks.new_source'), allowCreate: true })
    .then((cs) => { cats = cs; catBox.append(cs.field(t('core.tasks.category'), { help: t('core.tasks.category_help') })); });
  const rec = checkbox(t('core.tasks.recursive'), b.recursive);
  const fmt = select([{ value: 'markdown', label: 'Markdown' }, { value: 'html', label: 'HTML' }], b.intro.format);
  const intro = textArea({ value: b.intro.source, rows: 3 });
  const view = select(['list', 'board'].map((v) => ({ value: v, label: t(`core.tasks.view_${v}`) })), b.view || 'list');
  const done = checkbox(t('core.tasks.show_done'), b.show_done);
  mount(container, h('div', { class: 'ewt-editor' },
    h('fieldset', null, h('legend', null, t('core.tasks.source')), catBox, rec.el),
    h('fieldset', null, h('legend', null, t('core.tasks.intro')), field(t('core.tasks.intro_format'), fmt), field(t('core.tasks.intro_text'), intro, { help: t('core.tasks.intro_help') })),
    h('fieldset', null, h('legend', null, t('core.tasks.display')), field(t('core.tasks.view'), view), done.el)));
  return {
    getBody: () => ({
      category_id: cats?.value() ?? b.category_id, recursive: rec.input.checked, more_sources: b.more_sources ?? '',
      intro: { format: fmt.value, source: intro.value }, view: view.value, show_done: done.input.checked,
    }),
  };
}

// ---------------------------------------------------------------- widget

const label = (c: Choice): string => (c.labels ? pick(c.labels, L(), 'en') : '') || c.value;
const str = (v: unknown): string => (typeof v === 'string' ? v : '');
const ids = (v: unknown): number[] => (Array.isArray(v) ? v.filter((x): x is number => typeof x === 'number') : typeof v === 'number' ? [v] : []);

function today(): string {
  const d = new Date();
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
}

function fmtDay(iso: string): string {
  const d = new Date(`${iso}T00:00:00`);
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleDateString(L(), { dateStyle: 'medium' });
}

async function tasksWidget(root: HTMLElement): Promise<void> {
  const id = Number(root.dataset.element);
  let data: Tasks;
  try { data = await api.get<Tasks>(`${BASE}/elements/${id}/tasks?lang=${L()}`); } catch { return; }
  if (data.info.missing) return;
  const c = data.config;
  let view = c.view === 'board' ? 'board' : 'list';
  let filter = ''; // '' (not done, or as configured) | 'all' | a status
  let mine = false;

  const status = h('p', { class: 'ewt-count', role: 'status' });
  const body = h('div', { class: 'ewt-body' });
  root.querySelector('.ewt-fallback')?.remove();

  const choices = (): Choice[] => data.columns.find((x) => x.key === STATUS)?.options?.choices ?? [];
  const colLabel = (key: string, fallback: string): string => data.columns.find((x) => x.key === key)?.label || t(fallback);
  const choiceOf = (v: string): Choice | undefined => choices().find((x) => x.value === v);
  const people = (r: Row): string => ids(r.values.task_assignees).map((u) => data.refs[`user:${u}`]?.name ?? `#${u}`).join(', ');

  const query = (): string => {
    const q = new URLSearchParams({ lang: L() });
    // the board shows every status as a column
    if (view === 'board' || filter === 'all' || (filter === '' && c.show_done)) q.set('done', '1');
    else if (filter) q.set('status', filter);
    if (mine) q.set('mine', '1');
    return q.toString();
  };
  const reload = async (say?: string) => {
    try {
      data = await api.get<Tasks>(`${BASE}/elements/${id}/tasks?${query()}`);
      show();
      if (say) announce(say);
    } catch (e) { toast(errorText(e), 'error'); }
  };

  /** Sets the status of a task (through the properties API: its checks apply). */
  // the status may change who may change the task, or the people it is
  // assigned to with the permission "complete tasks assigned to oneself"
  const mayComplete = (r: Row) => !r.can_edit && data.can_complete_assigned && !!state.user && ids(r.values.task_assignees).includes(state.user.id);
  const setStatus = async (r: Row, value: string) => {
    try {
      if (r.can_edit) await api.put(`${PROPS}/elements/${r.id}`, { values: { [STATUS]: value } });
      else await api.put(`x/core.tasks/tasks/${r.id}/status`, { status: value });
      const ch = choiceOf(value);
      await reload(t('core.tasks.moved', { title: r.title, status: ch ? label(ch) : value }));
    } catch (e) { toast(errorText(e), 'error'); }
  };

  const badge = (v: string) => {
    const ch = choiceOf(v);
    return v ? h('span', { class: `ew-status ew-status--${ch?.color || 'grey'}` }, ch ? label(ch) : v) : null;
  };
  const due = (r: Row) => {
    const d = str(r.values.task_due);
    if (!d) return null;
    const late = d < today() && str(r.values[STATUS]) !== DONE;
    return h('span', { class: late ? 'ewt-due is-overdue' : 'ewt-due' }, h('time', { datetime: d }, fmtDay(d)),
      late ? h('span', { class: 'ewt-overdue' }, ` (${t('core.tasks.overdue')})`) : null);
  };
  const doneBox = (r: Row) => {
    const isDone = str(r.values[STATUS]) === DONE;
    const box = h('input', { type: 'checkbox', class: 'ewt-done', 'aria-label': t(isDone ? 'core.tasks.mark_open' : 'core.tasks.mark_done', { title: r.title }) }) as HTMLInputElement;
    box.checked = isDone;
    box.disabled = !r.can_edit && !mayComplete(r);
    box.addEventListener('change', () => void setStatus(r, box.checked ? DONE : (choices().find((x) => x.value !== DONE)?.value ?? 'open')));
    return box;
  };
  const mover = (r: Row) => {
    if (!r.can_edit && !mayComplete(r)) return null;
    const sel = select(choices().map((x) => ({ value: x.value, label: label(x) })), str(r.values[STATUS]));
    sel.classList.add('ewt-move');
    sel.setAttribute('aria-label', t('core.tasks.move_label', { title: r.title }));
    sel.addEventListener('change', () => void setStatus(r, sel.value));
    return sel;
  };

  const listView = () => {
    if (!data.rows.length) return h('p', { class: 'ewt-empty' }, t('core.tasks.empty'));
    return h('table', { class: 'ew-table ewt-table' },
      h('thead', null, h('tr', null,
        h('th', { scope: 'col' }, t('core.tasks.done')),
        h('th', { scope: 'col' }, t('core.tasks.title')),
        h('th', { scope: 'col' }, colLabel(STATUS, 'core.tasks.status')),
        h('th', { scope: 'col' }, colLabel('task_priority', 'core.tasks.priority')),
        h('th', { scope: 'col' }, colLabel('task_due', 'core.tasks.due')),
        h('th', { scope: 'col' }, colLabel('task_assignees', 'core.tasks.assignees')))),
      h('tbody', null, ...data.rows.map((r) => {
        const pr = data.columns.find((x) => x.key === 'task_priority')?.options?.choices?.find((x) => x.value === str(r.values.task_priority));
        return h('tr', { 'data-task': String(r.id) },
          h('td', null, doneBox(r)),
          h('th', { scope: 'row' }, h('a', { href: `/e/${r.id}` }, r.title)),
          h('td', null, badge(str(r.values[STATUS]))),
          h('td', null, pr ? label(pr) : str(r.values.task_priority)),
          h('td', null, due(r)),
          h('td', null, people(r)));
      })));
  };

  const boardView = () => h('div', { class: 'ewt-board' }, ...choices().map((ch) => {
    const rows = data.rows.filter((r) => str(r.values[STATUS]) === ch.value);
    const head = `ewt-col-${id}-${ch.value}`;
    return h('section', { class: 'ewt-column', 'aria-labelledby': head, 'data-status': ch.value },
      h('h3', { id: head, class: 'ewt-column-title' }, label(ch), ' ', h('span', { class: 'ewt-column-count' }, `(${rows.length})`)),
      rows.length ? h('ul', { class: 'ewt-cards' }, ...rows.map((r) => h('li', { class: 'ewt-card', 'data-task': String(r.id) },
        h('a', { class: 'ewt-card-title', href: `/e/${r.id}` }, r.title),
        h('p', { class: 'ewt-card-meta' }, due(r), people(r) ? h('span', { class: 'ewt-people' }, people(r)) : null),
        mover(r))))
        : h('p', { class: 'ewt-empty' }, t('core.tasks.empty')));
  }));

  const show = () => {
    mount(body, view === 'board' ? boardView() : listView());
    status.textContent = t('core.tasks.count', { n: data.total }) + (data.total > data.rows.length ? ` ${t('core.tasks.more', { n: data.rows.length })}` : '');
    viewButtons.forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.view === view)));
    filterBox.hidden = view === 'board';
  };

  // view, filters
  const viewButtons = ['list', 'board'].map((v) => {
    const b = button(t(`core.tasks.view_${v}`), () => { view = v; void reload(); }, { variant: 'secondary' });
    b.dataset.view = v;
    return b;
  });
  const fsel = select([{ value: '', label: t('core.tasks.filter_all') }, { value: 'all', label: t('core.tasks.filter_everything') },
    ...choices().map((x) => ({ value: x.value, label: label(x) }))], '');
  fsel.addEventListener('change', () => { filter = fsel.value; void reload(); });
  const filterBox = h('div', { class: 'ewt-filter' }, field(t('core.tasks.filter_status'), fsel));
  const mineBox = checkbox(t('core.tasks.mine'), false);
  mineBox.input.addEventListener('change', () => { mine = mineBox.input.checked; void reload(); });
  const toolbar = h('div', { class: 'ewt-toolbar' },
    h('div', { class: 'ew-actions', role: 'group', 'aria-label': t('core.tasks.views') }, ...viewButtons), filterBox, mineBox.el);

  root.append(toolbar, data.info.can_create ? quickEntry() : '', status, body);
  show();

  // quick entry: title, due date, assigned to (others only with "assign")
  function quickEntry(): HTMLElement {
    const title = textInput({ required: true, maxlength: 250 });
    const dueIn = textInput({ type: 'date' });
    const who = data.can_assign ? userPicker({ label: t('core.tasks.quick_assignees'), multiple: true }) : null;
    const me = data.can_assign ? null : checkbox(t('core.tasks.quick_assignees'), false, { help: t('core.tasks.quick_assign_help') });
    const form = h('form', { class: 'ewt-quick', 'aria-label': t('core.tasks.quick') },
      h('h3', { class: 'ewt-quick-title' }, t('core.tasks.quick')),
      h('div', { class: 'ewt-quick-fields' }, field(t('core.tasks.quick_title'), title), field(t('core.tasks.quick_due'), dueIn), who ? who.el : me?.el ?? ''),
      button(t('core.tasks.add'), () => undefined, { type: 'submit', variant: 'primary' }));
    form.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const name = title.value.trim();
      if (!name) { title.focus(); return; }
      const assignees = who ? who.value() : me?.input.checked && state.user ? [state.user.id] : [];
      try {
        await api.post(`${BASE}/elements/${id}/tasks`, { title: name, lang: L(), due: dueIn.value || '', assignees });
        title.value = '';
        dueIn.value = '';
        await reload(t('core.tasks.added', { title: name }));
        title.focus();
      } catch (e) { toast(errorText(e), 'error'); }
    });
    return form;
  }
}

export function register(): void {
  registerEditor('core.tasks', createEditor);
  registerWidget('core.tasks', tasksWidget);
}
