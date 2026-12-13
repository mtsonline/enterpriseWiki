// CAMPUSonline: the admin page (connection, test), the editor of the
// element "Courses" and its widget: a table of the courses; "Details"
// opens the description and the lecturers in a dialog.
import {
  api, button, errorText, field, h, mount, openDialog, pageHeader, pluginSettingsForm, registerAdminPage, registerEditor, registerWidget, state, t, textArea, textInput, toast, trustedHTML,
  type EditorInstance,
} from '@ewiki/coreplugin';
import './style.css';

const ID = 'uni.campusonline';
const BASE = `/api/v1/x/${ID}`;

interface Body { organisation_uids: string[]; semester_key: string; title: string; type_keys: string[] }
interface Course { uid: string; code: string; title: string; type: string; semester_hours: number; credits?: string; language?: string }
interface List { courses: Course[]; truncated: boolean; semester: string }
interface Details { course: Course; sections: { key: string; html: string }[]; lecturers: string[] }

const L = () => state.lang;
const lines = (s: string): string[] => s.split('\n').map((x) => x.trim()).filter(Boolean);

// ---------------------------------------------------------------- administration

async function adminPage(el: HTMLElement): Promise<void> {
  const [st, form] = await Promise.all([api.get<{ configured: boolean; error?: string }>(`${BASE}/status`), pluginSettingsForm(ID, [
    { key: 'course_api', label: t('uni.campusonline.course_api'), help: t('uni.campusonline.course_api_help') },
    { key: 'token_url', label: t('uni.campusonline.token_url') },
    { key: 'client_id', label: t('uni.campusonline.client_id') },
    { key: 'client_secret', label: t('uni.campusonline.client_secret'), type: 'secret' },
    { key: 'insecure_http', label: t('uni.campusonline.insecure_http'), type: 'bool', warning: t('uni.campusonline.insecure_http_warning') },
  ])]);
  mount(el, pageHeader(t('uni.campusonline.title')), h('p', null, t('uni.campusonline.admin_help')),
    h('div', { class: ['ew-notice', st.configured ? 'ew-notice--success' : 'ew-notice--info'], role: 'status' },
      h('p', null, st.configured ? t('uni.campusonline.configured') : t('uni.campusonline.not_configured')), st.error ? h('p', null, st.error) : null),
    st.configured ? h('div', { class: 'ew-actions' }, button(t('uni.campusonline.test'), async () => {
      try {
        const r = await api.post<{ course_types: number }>(`${BASE}/test`);
        toast(t('uni.campusonline.test_ok', { n: r.course_types }));
      } catch (e) { toast(errorText(e), 'error'); }
    })) : null,
    form.el);
}

// ---------------------------------------------------------------- editor

function createEditor(container: HTMLElement, raw: unknown): EditorInstance {
  const b = raw as Body;
  const orgs = textArea({ value: (b.organisation_uids ?? []).join('\n'), rows: 3 });
  const sem = textInput({ value: b.semester_key ?? '', maxlength: 16 });
  const title = textInput({ value: b.title ?? '', maxlength: 100 });
  const types = textArea({ value: (b.type_keys ?? []).join('\n'), rows: 2 });
  mount(container, h('div', { class: 'ewco-editor' },
    field(t('uni.campusonline.organisations'), orgs, { help: t('uni.campusonline.organisations_help') }),
    field(t('uni.campusonline.semester'), sem, { help: t('uni.campusonline.semester_help') }),
    field(t('uni.campusonline.title_filter'), title),
    field(t('uni.campusonline.types'), types, { help: t('uni.campusonline.types_help') })));
  return {
    getBody: () => ({ organisation_uids: lines(orgs.value), semester_key: sem.value.trim(), title: title.value.trim(), type_keys: lines(types.value) }),
  };
}

// ---------------------------------------------------------------- widget

async function showDetails(id: number, c: Course): Promise<void> {
  let d: Details;
  try { d = await api.get<Details>(`${BASE}/elements/${id}/courses/${encodeURIComponent(c.uid)}?lang=${L()}`); } catch (e) { toast(errorText(e), 'error'); return; }
  const body = h('div', { class: 'ewco-details' },
    h('p', { class: 'ewco-meta' }, [c.code, c.type, c.credits ? `${c.credits} ${t('uni.campusonline.credits')}` : ''].filter(Boolean).join(' · ')),
    ...(d.sections.length ? d.sections.map((s) => h('section', null, h('h3', null, t(`uni.campusonline.section_${s.key}`)), h('div', { class: 'ewco-text' }, trustedHTML(s.html))))
      : [h('p', null, t('uni.campusonline.no_description'))]),
    h('h3', null, t('uni.campusonline.lecturers')),
    d.lecturers.length ? h('ul', { class: 'ewco-lecturers' }, ...d.lecturers.map((n) => h('li', null, n))) : h('p', null, t('uni.campusonline.no_lecturers')));
  openDialog(d.course.title, body, [], { wide: true });
}

async function coursesWidget(root: HTMLElement): Promise<void> {
  const id = Number(root.dataset.element);
  let list: List;
  try {
    list = await api.get<List>(`${BASE}/elements/${id}/courses?lang=${L()}`);
  } catch (e) {
    mount(root, h('p', { class: 'ew-notice ew-notice--warning', role: 'status' }, t('uni.campusonline.unavailable', { error: errorText(e) })));
    return;
  }
  const status = h('p', { class: 'ewco-count', role: 'status' }, t('uni.campusonline.count', { n: list.courses.length, semester: list.semester }),
    list.truncated ? ` ${t('uni.campusonline.truncated', { n: list.courses.length })}` : '');
  if (!list.courses.length) {
    mount(root, h('p', { class: 'ewco-empty' }, t('uni.campusonline.empty')));
    return;
  }
  mount(root, status, h('table', { class: 'ew-table ewco-table' },
    h('thead', null, h('tr', null, ...['code', 'course', 'type', 'hours', 'credits', 'language'].map((k) => h('th', { scope: 'col' }, t(`uni.campusonline.${k}`))))),
    h('tbody', null, ...list.courses.map((c) => h('tr', null,
      h('td', null, c.code),
      h('th', { scope: 'row' }, button(c.title, () => void showDetails(id, c), { variant: 'link', ariaLabel: t('uni.campusonline.details', { title: c.title }) })),
      h('td', null, c.type),
      h('td', null, String(c.semester_hours)),
      h('td', null, c.credits ?? ''),
      h('td', null, c.language ?? ''))))));
}

export function register(): void {
  registerAdminPage({ id: 'campusonline', area: 'integrations', permission: `${ID}.manage`, label: () => t('uni.campusonline.title'), order: 80, render: adminPage });
  registerEditor('uni.campusonline.courses', createEditor);
  registerWidget('uni.campusonline.courses', coursesWidget);
}
