// Newsletter: the page in the administration (newsletters, audience,
// contacts, issues with test and send), the pages to confirm a sign-up and
// to unsubscribe (also for people without an account) and the widget of
// the block "Sign up for the newsletter".
import {
  api, button, checkbox, confirmDialog, errorText, field, fmtDate, formDialog, groupPicker, h, mount, pageHeader, registerAdminPage, registerWidget, rolePicker, route,
  state, t, textArea, textInput, toast, userPicker,
} from '@ewiki/coreplugin';
import './style.css';

const BASE = '/api/v1/x/content.newsletter';

interface Subject { type: 'user' | 'group' | 'role'; id: number }
interface List {
  id: number; name: string; description: string; from_name: string; reply_to: string; public_signup: boolean; consent: Record<string, string>;
  consent_version: number; audience: Subject[]; contacts: number; pending: number;
}
interface Lists { lists: List[]; can_manage: boolean; can_write: boolean; can_send: boolean }
interface Issue { id: number; list_id: number; subject: string; body: { format: string; source: string }; status: 'draft' | 'sending' | 'sent'; recipients: number; created_at: string; sent_at?: string }
interface Issues { list: List; issues: Issue[]; recipients: number }
interface Contact { id: number; email: string; name: string; status: string; consent_version: number; created_at: string }

// ---------------------------------------------------------------- administration

async function adminPage(el: HTMLElement): Promise<void> {
  let data: Lists;
  try { data = await api.get<Lists>(`${BASE}/lists`); } catch (e) { mount(el, h('p', { role: 'alert' }, errorText(e))); return; }
  const detail = h('div', { class: 'ewnl-detail' });
  const reload = async (open?: number) => {
    data = await api.get<Lists>(`${BASE}/lists`);
    draw();
    const l = data.lists.find((x) => x.id === open);
    if (l) await showList(detail, l, data, () => void reload(l.id), () => void reload());
    else detail.replaceChildren();
  };
  const draw = () => mount(el, pageHeader(t('content.newsletter.title')), h('p', null, t('content.newsletter.admin_help')),
    data.can_manage ? h('div', { class: 'ew-actions' }, button(t('content.newsletter.new'), () => editList(null, (id) => void reload(id)), { variant: 'primary' })) : null,
    data.lists.length
      ? h('ul', { class: 'ewnl-lists', 'aria-label': t('content.newsletter.lists') }, ...data.lists.map((l) => h('li', null,
        button(l.name, () => void showList(detail, l, data, () => void reload(l.id), () => void reload()), { variant: 'link' }),
        h('span', { class: 'ewnl-meta' }, ` · #${l.id}`, l.public_signup ? ` · ${t('content.newsletter.public')}` : ''))))
      : h('p', null, t('content.newsletter.none')),
    detail);
  draw();
}

/** The dialog to create or change a newsletter. */
function editList(l: List | null, done: (id: number) => void): void {
  const name = textInput({ value: l?.name ?? '', required: true, maxlength: 200 });
  const desc = textArea({ value: l?.description ?? '', rows: 2 });
  const fromName = textInput({ value: l?.from_name ?? '', maxlength: 200 });
  const reply = textInput({ type: 'email', value: l?.reply_to ?? '' });
  const pub = checkbox(t('content.newsletter.public_signup'), l?.public_signup ?? false, { help: t('content.newsletter.public_signup_help') });
  const consentDE = textArea({ value: l?.consent?.de ?? '', rows: 2 });
  const consentEN = textArea({ value: l?.consent?.en ?? '', rows: 2 });
  const users = userPicker({ label: t('content.newsletter.audience_people'), multiple: true,
    initial: (l?.audience ?? []).filter((x) => x.type === 'user').map((x) => ({ id: x.id, name: `#${x.id}` })) });
  const parts: HTMLElement[] = [field(t('content.newsletter.name'), name), field(t('content.newsletter.description'), desc),
    field(t('content.newsletter.from_name'), fromName), field(t('content.newsletter.reply_to'), reply), users.el];
  void Promise.all([
    groupPicker({ label: t('content.newsletter.audience_groups'), multiple: true, initial: (l?.audience ?? []).filter((x) => x.type === 'group').map((x) => x.id) }),
    rolePicker({ label: t('content.newsletter.audience_roles'), multiple: true, initial: (l?.audience ?? []).filter((x) => x.type === 'role').map((x) => x.id) }),
  ]).then(([groups, roles]) => {
    users.el.after(groups.el, roles.el);
    formDialog(l ? t('content.newsletter.edit') : t('content.newsletter.new'), [...parts, groups.el, roles.el, pub.el,
      field(t('content.newsletter.consent_de'), consentDE), field(t('content.newsletter.consent_en'), consentEN, { help: t('content.newsletter.consent_help') })],
    t('common.save'), async () => {
      const audience: Subject[] = [...users.value().map((id) => ({ type: 'user' as const, id })), ...groups.value().map((id) => ({ type: 'group' as const, id })),
        ...roles.value().map((id) => ({ type: 'role' as const, id }))];
      const body = { name: name.value, description: desc.value, from_name: fromName.value, reply_to: reply.value, public_signup: pub.input.checked,
        consent: { de: consentDE.value, en: consentEN.value }, audience };
      const saved = l ? await api.put<List>(`${BASE}/lists/${l.id}`, body) : await api.post<List>(`${BASE}/lists`, body);
      toast(t('content.newsletter.saved'));
      done(saved.id);
    }, { wide: true });
  });
}

async function showList(box: HTMLElement, l: List, perms: Lists, reload: () => void, deleted: () => void): Promise<void> {
  let d: Issues;
  try { d = await api.get<Issues>(`${BASE}/lists/${l.id}/issues`); } catch (e) { toast(errorText(e), 'error'); return; }
  const headId = `ewnl-list-${l.id}`;
  const issues = h('section', { 'aria-labelledby': `${headId}-issues` }, h('h3', { id: `${headId}-issues` }, t('content.newsletter.issues')),
    perms.can_write ? h('div', { class: 'ew-actions' }, button(t('content.newsletter.new_issue'), () => editIssue(l.id, null, reload), { variant: 'primary' })) : null,
    d.issues.length ? h('table', { class: 'ew-table ewnl-issues' },
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, t('content.newsletter.subject')), h('th', { scope: 'col' }, t('content.newsletter.state')),
        h('th', { scope: 'col' }, t('content.newsletter.actions')))),
      h('tbody', null, ...d.issues.map((x) => h('tr', null,
        h('th', { scope: 'row' }, x.subject),
        h('td', null, x.status === 'sent' ? t('content.newsletter.state_sent', { n: x.recipients, date: fmtDate(x.sent_at ?? x.created_at, state.lang) })
          : t(`content.newsletter.state_${x.status}`)),
        h('td', null, x.status === 'draft' ? h('div', { class: 'ew-actions' },
          perms.can_write ? button(t('common.edit'), () => editIssue(l.id, x, reload), { variant: 'secondary', ariaLabel: `${t('common.edit')}: ${x.subject}` }) : null,
          perms.can_write ? button(t('content.newsletter.test'), async () => {
            try { const r = await api.post<{ to: string }>(`${BASE}/issues/${x.id}/test`); toast(t('content.newsletter.test_sent', { to: r.to })); } catch (e) { toast(errorText(e), 'error'); }
          }, { variant: 'secondary', ariaLabel: `${t('content.newsletter.test')}: ${x.subject}` }) : null,
          perms.can_send ? button(t('content.newsletter.send'), async () => {
            if (!await confirmDialog(t('content.newsletter.send_confirm', { subject: x.subject, n: d.recipients }), t('content.newsletter.send'))) return;
            try { await api.post(`${BASE}/issues/${x.id}/send`); toast(t('content.newsletter.sending')); reload(); } catch (e) { toast(errorText(e), 'error'); }
          }, { variant: 'primary', ariaLabel: `${t('content.newsletter.send')}: ${x.subject}` }) : null,
          perms.can_write ? button(t('common.delete'), async () => {
            if (!await confirmDialog(t('content.newsletter.delete_issue_confirm', { subject: x.subject }), t('common.delete'), true)) return;
            try { await api.del(`${BASE}/issues/${x.id}`); reload(); } catch (e) { toast(errorText(e), 'error'); }
          }, { variant: 'secondary', ariaLabel: `${t('common.delete')}: ${x.subject}` }) : null) : null))))) : h('p', null, t('content.newsletter.no_issues')));
  const parts: Node[] = [h('h2', { id: headId }, l.name),
    h('p', { class: 'ewnl-meta' }, t('content.newsletter.summary', { n: d.recipients, contacts: l.contacts, pending: l.pending, id: l.id }))];
  if (perms.can_manage) {
    parts.push(h('div', { class: 'ew-actions' },
      button(t('content.newsletter.edit'), () => editList(l, () => reload()), { variant: 'secondary' }),
      l.public_signup || l.contacts || l.pending ? button(t('content.newsletter.contacts'), () => void showContacts(l), { variant: 'secondary' }) : null,
      button(t('content.newsletter.delete'), async () => {
        if (!await confirmDialog(t('content.newsletter.delete_confirm', { name: l.name }), t('common.delete'), true)) return;
        try { await api.del(`${BASE}/lists/${l.id}`); toast(t('content.newsletter.deleted')); deleted(); } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'secondary' })));
  }
  parts.push(issues);
  mount(box, h('section', { class: 'ewnl-list', 'aria-labelledby': headId }, ...parts));
}

/** The dialog to write or change an issue (Markdown). */
function editIssue(listID: number, x: Issue | null, done: () => void): void {
  const subject = textInput({ value: x?.subject ?? '', required: true, maxlength: 200 });
  const body = textArea({ value: x?.body.source ?? '', rows: 14 });
  formDialog(x ? t('content.newsletter.edit_issue') : t('content.newsletter.new_issue'), [field(t('content.newsletter.subject'), subject),
    field(t('content.newsletter.text'), body, { help: t('content.newsletter.text_help') })], t('common.save'), async () => {
    const payload = { subject: subject.value, body: { format: 'markdown', source: body.value } };
    if (x) await api.put(`${BASE}/issues/${x.id}`, payload);
    else await api.post(`${BASE}/lists/${listID}/issues`, payload);
    toast(t('content.newsletter.saved'));
    done();
  }, { wide: true });
}

async function showContacts(l: List): Promise<void> {
  let d: { contacts: Contact[]; total: number };
  try { d = await api.get(`${BASE}/lists/${l.id}/contacts?limit=200`); } catch (e) { toast(errorText(e), 'error'); return; }
  const rows = d.contacts.map((c) => {
    const tr = h('tr', null, h('th', { scope: 'row' }, c.email), h('td', null, c.name), h('td', null, t(`content.newsletter.contact_${c.status}`)),
      h('td', null, fmtDate(c.created_at, state.lang)), h('td', null, button(t('common.remove'), async () => {
        try { await api.del(`${BASE}/lists/${l.id}/contacts/${c.id}`); tr.remove(); toast(t('content.newsletter.contact_removed')); } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'secondary', ariaLabel: `${t('common.remove')}: ${c.email}` })));
    return tr;
  });
  formDialog(t('content.newsletter.contacts_of', { name: l.name }), [h('p', null, t('content.newsletter.contacts_total', { n: d.total })),
    rows.length ? h('table', { class: 'ew-table' }, h('thead', null, h('tr', null, ...['email', 'name', 'status', 'since', 'actions'].map((k) =>
      h('th', { scope: 'col' }, t(`content.newsletter.col_${k}`))))), h('tbody', null, ...rows)) : h('p', null, t('content.newsletter.no_contacts'))],
  t('common.close'), async () => undefined, { wide: true });
}

// ---------------------------------------------------------------- confirm and unsubscribe

async function confirmView({ main, query }: { main: HTMLElement; query: URLSearchParams }): Promise<void> {
  const status = h('p', { role: 'status' });
  mount(main, pageHeader(t('content.newsletter.confirm_title')), h('p', null, t('content.newsletter.confirm_help')),
    button(t('content.newsletter.confirm'), async (ev) => {
      try {
        const r = await api.post<{ newsletter: string }>(`${BASE}/confirm`, { token: query.get('token') ?? '' });
        status.textContent = t('content.newsletter.confirmed', { newsletter: r.newsletter });
        (ev?.currentTarget as HTMLButtonElement | undefined)?.remove();
      } catch (e) { status.textContent = errorText(e); }
    }, { variant: 'primary' }), status);
}

async function unsubscribeView({ main, query }: { main: HTMLElement; query: URLSearchParams }): Promise<void> {
  const status = h('p', { role: 'status' });
  const q = new URLSearchParams({ l: query.get('l') ?? '', h: query.get('h') ?? '', t: query.get('t') ?? '' });
  mount(main, pageHeader(t('content.newsletter.unsubscribe_title')), h('p', null, t('content.newsletter.unsubscribe_help')),
    button(t('content.newsletter.unsubscribe'), async (ev) => {
      try {
        const r = await api.post<{ newsletter: string }>(`${BASE}/unsubscribe?${q}`);
        status.textContent = t('content.newsletter.unsubscribed', { newsletter: r.newsletter });
        (ev?.currentTarget as HTMLButtonElement | undefined)?.remove();
      } catch (e) { status.textContent = errorText(e); }
    }, { variant: 'primary' }), status);
}

// ---------------------------------------------------------------- the block "Sign up"

function signupWidget(form: HTMLElement): void {
  if (!(form instanceof HTMLFormElement)) return;
  const status = form.querySelector<HTMLElement>('.ewnl-signup-status');
  // the button is disabled in the HTML until the form is taken over here
  const submit = form.querySelector<HTMLButtonElement>('button[type="submit"]');
  if (submit) submit.disabled = false;
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const data = new FormData(form);
    try {
      await api.post(`${BASE}/lists/${form.dataset.list}/subscribe`, { email: String(data.get('email') ?? ''), name: String(data.get('name') ?? ''),
        consent: data.get('consent') === 'on', lang: state.lang });
      form.reset();
      if (status) status.textContent = t('content.newsletter.signup_done');
    } catch (e) { if (status) status.textContent = errorText(e); }
  });
}

export function register(): void {
  registerAdminPage({ id: 'newsletter', area: 'content', permission: 'content.newsletter.write', label: () => t('content.newsletter.title'), order: 40, render: adminPage });
  route('/app/newsletter/confirm', confirmView);
  route('/app/newsletter/unsubscribe', unsubscribeView);
  registerWidget('content.newsletter.signup', signupWidget);
}
