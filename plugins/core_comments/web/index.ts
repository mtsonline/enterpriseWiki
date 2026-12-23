// Comments below element pages.
import { api, ApiError, withPolicies, button, personName, prefetchReactions, reactionBar, confirmDialog, errorText, field, fmtDate, h, loadMarkdownEditor, registerAdminPage, registerCategorySettingsTab, registerElementExtension, state, t, textArea, textInput, toast, trustedHTML, uid, type ElementView, type MarkdownEditor } from '@ewiki/coreplugin';
import { moderationChoice, sitePage } from './moderation';
import './style.css';

const BASE = 'x/core.comments';

interface Comment {
  id: number; element_id: number; parent_id: number | null; author: string; author_id?: number; body: string; html: string;
  created_at: string; updated_at: string; edited: boolean; deleted_at: string | null; can_edit: boolean; can_delete: boolean;
  pending?: boolean; guest?: boolean;
}
interface ListResponse { comments: Comment[]; can_read: boolean; can_comment: boolean; can_moderate?: boolean; moderated?: boolean; off?: boolean }

/** A form for a comment, with the editor of pages (comments are small pages). */
type CommentForm = HTMLFormElement & { focusEditor: () => void };

const MAX_LEN = 10000;

function editor(elementId: number, label: string, value: string, submitLabel: string, onSubmit: (body: string, name: string) => Promise<void>, onCancel?: () => void): CommentForm {
  // guests give their name (their comments wait for approval)
  const name = state.user ? null : textInput({ maxlength: 80, autocomplete: 'name' });
  const labelId = uid('ewcm-label');
  const helpId = uid('ewcm-help');
  const err = h('p', { class: 'ew-field-error', role: 'alert' });
  const box = h('div', { class: 'ewcm-editor', 'aria-describedby': helpId });
  // a plain field first: the editor of pages loads when the person goes
  // into it (pages without a comment being written stay light). The plain
  // field keeps the text afterwards too (hidden), so a page drawn anew
  // carries it over (core/carryover.ts) and nothing typed is lost.
  const plain = textArea({ value, rows: 4 });
  plain.classList.add('ewcm-plain');
  plain.maxLength = MAX_LEN;
  plain.setAttribute('aria-labelledby', labelId);
  plain.setAttribute('aria-describedby', helpId);
  box.append(plain);
  let ed: MarkdownEditor | null = null;
  let loading = false;
  let syncing = false;
  const current = (): string => (ed ? ed.getMarkdown() : plain.value);
  const load = (): void => {
    if (ed || loading) return;
    loading = true;
    void loadMarkdownEditor().then((mod) => {
      if (!form.isConnected) return;
      const host = h('div', { class: 'ewcm-surface' });
      box.append(host);
      ed = mod.createMarkdownEditor(host, {
        markdown: plain.value, lang: state.lang, labelId, elementId,
        onChange: () => { syncing = true; plain.value = ed?.getMarkdown() ?? plain.value; syncing = false; },
      });
      const focused = document.activeElement === plain;
      plain.hidden = true;
      if (focused) ed.focus();
    }).catch(() => { loading = false; /* the plain field stays */ });
  };
  // text set into the plain field from outside (carried over, or typed
  // while the editor was loading) goes into the editor
  plain.addEventListener('input', () => { if (ed && !syncing) ed.setMarkdown(plain.value); });
  plain.addEventListener('focus', load);
  const submit = button(submitLabel, () => undefined, { type: 'submit', variant: 'primary' });
  const form = h('form', { class: 'ewcm-form', novalidate: true }, name ? field(t('core.comments.guest_name'), name, { required: true }) : null,
    h('div', { class: 'ew-field' },
      h('p', { class: 'ewcm-label', id: labelId }, label, h('span', { class: 'ew-req', 'aria-hidden': 'true' }, ' *')),
      box,
      h('p', { class: 'ew-help', id: helpId }, t('core.comments.format_help'))),
    err,
    h('div', { class: 'ew-actions' }, submit, onCancel ? button(t('common.cancel'), () => { ed?.destroy(); onCancel(); }) : null)) as CommentForm;
  form.focusEditor = () => { if (ed) ed.focus(); else plain.focus(); };
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    err.textContent = '';
    const body = current();
    if (name && name.value.trim().length < 2) { err.textContent = t('core.comments.name_error'); name.focus(); return; }
    if (!body.trim()) { err.textContent = t('core.comments.empty_error'); form.focusEditor(); return; }
    if ([...body].length > MAX_LEN) { err.textContent = t('core.comments.too_long', { max: String(MAX_LEN) }); form.focusEditor(); return; }
    submit.disabled = true;
    try { await onSubmit(body, name?.value ?? ''); ed?.destroy(); } catch (e) { err.textContent = errorText(e); submit.disabled = false; }
  });
  return form;
}

async function section(el: ElementView): Promise<Node | null> {
  let data: ListResponse;
  try {
    data = await api.get<ListResponse>(`${BASE}/elements/${el.id}/comments`);
  } catch (e) {
    if (e instanceof ApiError && (e.status === 404 || e.status === 401)) return null;
    throw e;
  }
  // switched off here: nothing at all (decision of 22.12.2026); signed in
  // without reading or writing comments: no section either
  if (data.off) return null;
  if (!data.can_read && !data.can_comment && state.user) return null;
  const root = h('section', { class: 'ewcm', 'aria-labelledby': 'ewcm-title' });
  const reload = async (focusId?: number) => {
    data = await api.get<ListResponse>(`${BASE}/elements/${el.id}/comments`);
    await prefetchReactions('comment', data.comments.filter((c) => !c.deleted_at).map((c) => c.id));
    draw();
    if (focusId) root.querySelector<HTMLElement>(`#ew-comment-${focusId}`)?.focus();
  };
  const item = (c: Comment): HTMLElement => {
    const body = h('div', { class: 'ewcm-body' });
    const showBody = () => body.replaceChildren(c.deleted_at ? h('p', { class: 'ew-muted' }, t('core.comments.deleted')) : trustedHTML(c.html, 'ewcm-text ew-content'));
    showBody();
    const actions = h('div', { class: 'ewcm-actions' });
    if (!c.deleted_at) {
      if (data.can_comment) actions.append(button(t('core.comments.reply'), () => {
        const f = editor(el.id, t('core.comments.reply_label', { author: c.author }), '', t('core.comments.reply'), async (b) => {
          const n = await withPolicies((d) => api.post<Comment>(`${BASE}/elements/${el.id}/comments`, { body: b, parent_id: c.id, ...d }));
          if (!n) throw new Error(t('policy.not_saved'));
          toast(t(n.pending ? 'core.comments.pending_note' : 'core.comments.added'));
          await reload(n.id);
        }, () => { f.remove(); }); 
        art.append(f);
        f.focusEditor();
      }, { variant: 'link' }));
      if (c.can_edit) actions.append(button(t('common.edit'), () => {
        const f = editor(el.id, t('core.comments.edit_label'), c.body, t('common.save'), async (b) => {
          if (!(await withPolicies((d) => api.put(`${BASE}/comments/${c.id}`, { body: b, ...d })))) throw new Error(t('policy.not_saved'));
          toast(t('core.comments.saved'));
          await reload(c.id);
        }, () => { showBody(); });
        body.replaceChildren(f);
        f.focusEditor();
      }, { variant: 'link' }));
      if (c.pending && data.can_moderate) actions.append(button(t('core.comments.approve'), async () => {
        try { await api.post(`${BASE}/comments/${c.id}/approve`, {}); toast(t('core.comments.approved')); await reload(c.id); } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'link', ariaLabel: t('core.comments.approve_label', { author: c.author }) }));
      if (c.can_delete) actions.append(button(t('common.delete'), async () => {
        if (!(await confirmDialog(t('core.comments.delete_confirm'), t('common.delete'), true))) return;
        try { await api.del(`${BASE}/comments/${c.id}`); toast(t('core.comments.removed')); await reload(); } catch (e) { toast(errorText(e), 'error'); }
      }, { variant: 'link' }));
    }
    const art = h('article', { class: 'ewcm-item', id: `ew-comment-${c.id}`, tabindex: '-1', 'aria-labelledby': `ew-comment-${c.id}-h` },
      h('header', { class: 'ewcm-head', id: `ew-comment-${c.id}-h` }, h('strong', null, personName(c.author, c.author_id)), ' ',
        h('time', { datetime: c.created_at, class: 'ew-muted' }, fmtDate(c.created_at, state.lang)),
        c.guest ? h('span', { class: 'ew-muted' }, ` · ${t('core.comments.guest')}`) : null,
        c.edited && !c.deleted_at ? h('span', { class: 'ew-muted' }, ` · ${t('core.comments.edited')}`) : null,
        c.pending && !c.deleted_at ? h('span', { class: 'ew-badge ewcm-pending' }, t('core.comments.pending')) : null),
      body, actions, c.deleted_at || c.pending ? null : reactionBar('comment', c.id, t('core.comments.reaction_target', { author: c.author })));
    return art;
  };
  const draw = () => {
    const top = data.comments.filter((c) => !c.parent_id);
    const count = data.comments.filter((c) => !c.deleted_at && !c.pending).length;
    root.replaceChildren(
      h('h2', { id: 'ewcm-title' }, t('core.comments.title'), ...(data.can_read ? [' ', h('span', { class: 'ew-badge' }, String(count))] : [])),
      !data.can_read ? h('p', { class: 'ew-muted' }, t('core.comments.write_only')) : top.length ? h('ol', { class: 'ewcm-list' }, ...top.map((c) => {
        const replies = data.comments.filter((r) => r.parent_id === c.id);
        return h('li', null, item(c), replies.length ? h('ol', { class: 'ewcm-replies', 'aria-label': t('core.comments.replies') }, ...replies.map((r) => h('li', null, item(r)))) : null);
      })) : h('p', { class: 'ew-muted' }, t('core.comments.none')),
      ...(data.can_comment && data.moderated ? [h('p', { class: 'ew-help' }, t('core.comments.moderated_note'))] : []),
      data.can_comment
        ? editor(el.id, t('core.comments.new'), '', t('core.comments.add'), async (b, name) => {
          const n = await withPolicies((d) => api.post<Comment>(`${BASE}/elements/${el.id}/comments`, state.user ? { body: b, ...d } : { body: b, name, ...d }));
          if (!n) throw new Error(t('policy.not_saved'));
          toast(t(n.pending ? 'core.comments.pending_note' : 'core.comments.added'));
          // a guest cannot see their waiting comment: nothing to focus
          await reload(data.can_read && state.user ? n.id : undefined);
        })
        : h('p', { class: 'ew-muted' }, state.user ? t('core.comments.no_permission') : h('a', { href: `/app/login?next=${encodeURIComponent(location.pathname)}` }, t('core.comments.login'))),
      // moderators decide here whether comments on this page wait for approval
      ...(data.can_moderate ? [moderationBox] : []));
  };
  const moderationBox = h('details', { class: 'ewcm-moderation-box' }, h('summary', null, t('core.comments.page_moderation')));
  if (data.can_moderate) moderationBox.append(await moderationChoice({ element_id: el.id }));
  await prefetchReactions('comment', data.comments.filter((c) => !c.deleted_at).map((c) => c.id));
  draw();
  return root;
}

export function register(): void {
  registerElementExtension({ id: 'core.comments', order: 50, label: () => t('core.comments.title'), render: section });
  // approval of comments: category settings (the server decides who may change it) and administration
  registerCategorySettingsTab({
    id: 'comments', order: 60, label: () => t('core.comments.moderation'),
    visible: () => !!state.user,
    render: async (panel, c) => { panel.replaceChildren(await moderationChoice({ category_id: c.id })); },
  });
  registerAdminPage({ id: 'comments', area: 'content', label: () => t('core.comments.admin'), permission: 'core.comments.settings', render: sitePage });
}
