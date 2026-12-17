// Administration → Security → Keys and certificates, part "Approvals"
// (K3b): the policies of the critical key actions and the requests with
// their signed votes. A critical action – renewing a key, weakening a
// policy – becomes a request; the person who asks confirms it with a
// signature, others approve or veto it with theirs. The server checks every
// permission and every signature; this view only offers what fits.
import { api } from '../core/api';
import { fmtDate, h } from '../core/dom';
import { t } from '../core/i18n';
import { hasPerm, state } from '../core/state';
import { toast } from '../core/announce';
import { signatureMethods, signChallenge, openSignature } from '../components/signature';
import { button, confirmDialog, errorText, field, formDialog, select, textInput } from '../components/ui';
import { groupPicker, knownGroupsAndRoles, rolePicker, userPicker } from '../components/subjects';

export interface Approvers { users?: number[]; groups?: { id: number; min: number }[]; roles?: number[] }
export interface KeyPolicy { action: string; approvals: number; wait_hours: number; valid_hours: number; require: string; approvers: Approvers; mode?: 'k_of_n' | 'chain'; chain?: Approvers[]; changed_at?: string }
/** Names of the people, groups and roles the policies list, by id. */
type ApproverNames = Record<'users' | 'groups' | 'roles', Record<string, string>>;
interface KeyVote { user_id: number; name: string; vote: 'confirm' | 'approve' | 'veto'; signature_id: number; at: string }
export interface KeyRequest {
  id: number; action: string; params: Record<string, unknown>; policy: KeyPolicy; requested_by: number; requested_by_name: string;
  created_at: string; expires_at: string; state: string; ready_at?: string; finished_at?: string; error?: string; votes: KeyVote[];
}

/** What the request asks for, in words. */
function what(r: KeyRequest): string {
  if (r.action === 'core.keys.policy') {
    const p = r.params as { action: string; policy: KeyPolicy };
    return t('keys.request.what_policy', { action: t(`keys.action.${p.action}`), approvals: p.policy.approvals, wait: p.policy.wait_hours });
  }
  const name = typeof r.params.name === 'string' ? r.params.name : '';
  return name ? `${t(`keys.action.${r.action}`)}: ${name}` : t(`keys.action.${r.action}`);
}

/**
 * Signs a vote on a request with the first method of the caller that meets
 * its policy, then sends it. Returns the request afterwards, or null when
 * nothing was sent.
 */
export async function castVote(r: KeyRequest, vote: KeyVote['vote']): Promise<KeyRequest | null> {
  const methods = (await signatureMethods(r.policy.require)).filter((m) => m.available);
  if (!methods.length) {
    toast(t('keys.request.no_method'), 'error');
    return null;
  }
  const started = await api.post<{ token: string; challenge: Parameters<typeof signChallenge>[0] }>(`admin/keys/requests/${r.id}/sign`, { vote, method: methods[0].id, lang: state.lang });
  const answer = await signChallenge(started.challenge);
  return api.post<KeyRequest>(`admin/keys/requests/${r.id}/votes`, { vote, lang: state.lang, signature: { token: started.token, answer } });
}

/** A toast that says where a request stands after a vote. */
export function announceRequest(r: KeyRequest): void {
  toast(t(`keys.request.after.${r.state}`, { approvals: r.votes.filter((v) => v.vote === 'approve').length, needed: r.policy.approvals }));
}

/** Asks for a critical action and confirms it at once with a signature. */
export async function requestAction(action: string, params: Record<string, unknown>): Promise<KeyRequest | null> {
  const r = await api.post<KeyRequest>('admin/keys/requests', { action, params });
  const after = await castVote(r, 'confirm');
  if (after) announceRequest(after);
  return after;
}

/** The signature a policy asks for, in words (a method without a text: its id). */
function requireLabel(req: string): string {
  const known: Record<string, string> = { advanced: 'advanced', qualified: 'qualified', 'signature.passkey': 'passkey' };
  return known[req] ? t(`keys.policy.require.${known[req]}`) : req;
}

async function policyDialog(p: KeyPolicy, approvers: number, names: ApproverNames, reload: () => Promise<void>): Promise<void> {
  const approvals = textInput({ type: 'number', value: String(p.approvals), name: 'approvals' });
  approvals.min = '0';
  approvals.max = String(Math.max(0, approvers - 1));
  const wait = textInput({ type: 'number', value: String(p.wait_hours), name: 'wait_hours' });
  wait.min = '0';
  const valid = textInput({ type: 'number', value: String(p.valid_hours), name: 'valid_hours' });
  valid.min = '1';
  const require = select([
    { value: 'advanced', label: t('keys.policy.require.advanced') },
    { value: 'signature.passkey', label: t('keys.policy.require.passkey') },
    { value: 'qualified', label: t('keys.policy.require.qualified') },
  ], p.require, 'require');
  if (![...require.options].some((o) => o.value === p.require)) require.append(h('option', { value: p.require }, p.require));
  // who approves: people, groups (each with a minimum) and roles; nothing
  // chosen means everybody with the permission to approve
  const ap = p.approvers ?? {};
  const mins = new Map<number, number>((ap.groups ?? []).map((g) => [g.id, g.min]));
  const { groups: allGroups } = await knownGroupsAndRoles();
  const minBox = h('div', { class: 'ew-keys-mins' });
  const users = userPicker({ label: t('keys.policy.users'), multiple: true, initial: (ap.users ?? []).map((id) => ({ id, name: names.users[String(id)] ?? `#${id}` })) });
  let groups: { el: HTMLElement; value: () => number[] } | null = null;
  const drawMins = () => {
    const chosen = groups?.value() ?? [];
    minBox.replaceChildren(...chosen.map((id) => {
      const name = allGroups.find((g) => g.id === id)?.name ?? names.groups[String(id)] ?? `#${id}`;
      const input = textInput({ type: 'number', value: String(mins.get(id) ?? 0), name: `min-${id}` });
      input.min = '0';
      input.max = '20';
      input.dataset.group = String(id);
      input.addEventListener('input', () => mins.set(id, Number(input.value)));
      return field(t('keys.policy.group_min', { group: name }), input);
    }));
  };
  groups = await groupPicker({ label: t('keys.policy.groups'), multiple: true, initial: (ap.groups ?? []).map((g) => g.id), onChange: drawMins });
  drawMins();
  const roles = await rolePicker({ label: t('keys.policy.roles'), multiple: true, initial: ap.roles ?? [] });
  // templates fill the fields; everything stays changeable afterwards
  const template = select([
    { value: '', label: t('keys.policy.template.choose') },
    { value: 'single', label: t('keys.policy.template.single') },
    { value: 'four_eyes', label: t('keys.policy.template.four_eyes') },
    { value: 'departments', label: t('keys.policy.template.departments') },
    { value: 'wait_veto', label: t('keys.policy.template.wait_veto') },
  ], '', 'template');
  template.addEventListener('change', () => {
    const chosen = groups?.value() ?? [];
    switch (template.value) {
      case 'single': approvals.value = '0'; wait.value = '0'; break;
      case 'four_eyes': approvals.value = '1'; wait.value = '0'; break;
      case 'departments':
        // one approval from every chosen group
        for (const id of chosen) mins.set(id, 1);
        approvals.value = String(Math.max(chosen.length, 1));
        wait.value = '0';
        drawMins();
        break;
      case 'wait_veto': approvals.value = '0'; wait.value = '24'; break;
    }
  });
  // the mode: any of the approvers (k of n) or a fixed order of steps
  const mode = select([
    { value: 'k_of_n', label: t('keys.policy.mode.k_of_n') },
    { value: 'chain', label: t('keys.policy.mode.chain') },
  ], p.mode ?? 'k_of_n', 'mode');
  const steps = await chainEditor(p.chain ?? [], names);
  const anyPart = h('div', null,
    field(t('keys.policy.template'), template, { help: t('keys.policy.template_help') }),
    field(t('keys.policy.approvals'), approvals, { help: t('keys.policy.approvals_help', { n: approvers }) }));
  const anyApprovers = h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('keys.policy.approvers')),
    h('p', { class: 'ew-help' }, t('keys.policy.approvers_help')), users.el, groups.el, minBox, roles.el);
  const showMode = () => {
    const chain = mode.value === 'chain';
    anyPart.hidden = chain;
    anyApprovers.hidden = chain;
    steps.el.hidden = !chain;
  };
  mode.addEventListener('change', showMode);
  showMode();
  formDialog(t('keys.policy.edit', { action: t(`keys.action.${p.action}`) }), h('div', null,
    h('p', { class: 'ew-help' }, t('keys.policy.edit_help')),
    field(t('keys.policy.mode'), mode, { help: t('keys.policy.mode_help') }),
    anyPart,
    field(t('keys.policy.wait'), wait, { help: t('keys.policy.wait_help') }),
    field(t('keys.policy.valid'), valid, { help: t('keys.policy.valid_help') }),
    field(t('keys.policy.require'), require, { help: t('keys.policy.require_help') }),
    anyApprovers, steps.el), t('common.save'), async () => {
    const chain = mode.value === 'chain';
    const out = await api.put<KeyPolicy | KeyRequest>('admin/keys/policies', {
      action: p.action, approvals: chain ? 0 : Number(approvals.value), wait_hours: Number(wait.value), valid_hours: Number(valid.value), require: require.value,
      mode: mode.value,
      approvers: chain ? {} : { users: users.value(), groups: (groups?.value() ?? []).map((id) => ({ id, min: mins.get(id) ?? 0 })), roles: roles.value() },
      chain: chain ? steps.value() : [],
    });
    if ('state' in out) {
      // weaker: a request under the current policy, confirmed right away
      const after = await castVote(out, 'confirm');
      if (after) announceRequest(after);
    } else {
      toast(t('keys.policy.saved'));
    }
    await reload();
  }, { wide: true });
}

/**
 * chainEditor edits the steps of a fixed order: each step is a person, a
 * group or a role (one of them approves the step); steps can be added,
 * moved and removed.
 */
async function chainEditor(initial: Approvers[], names: ApproverNames): Promise<{ el: HTMLElement; value: () => Approvers[] }> {
  type Kind = 'users' | 'groups' | 'roles';
  interface Step { kind: Kind; id: number }
  const steps: Step[] = initial.map((a) => {
    if (a.users?.length) return { kind: 'users' as Kind, id: a.users[0] };
    if (a.groups?.length) return { kind: 'groups' as Kind, id: a.groups[0].id };
    return { kind: 'roles' as Kind, id: a.roles?.[0] ?? 0 };
  });
  const list = h('ol', { class: 'ew-chain-steps' });
  const values: (() => number)[] = [];
  const draw = async () => {
    values.length = 0;
    const items = await Promise.all(steps.map(async (st, i) => {
      const kind = select([
        { value: 'users', label: t('keys.policy.step.person') },
        { value: 'groups', label: t('keys.policy.step.group') },
        { value: 'roles', label: t('keys.policy.step.role') },
      ], st.kind, `step-kind-${i}`);
      const label = t('keys.policy.step.who', { n: i + 1 });
      const picker = st.kind === 'users'
        ? userPicker({ label, initial: st.id ? [{ id: st.id, name: names.users[String(st.id)] ?? `#${st.id}` }] : [], onChange: () => { st.id = picker.value()[0] ?? 0; } })
        : await (st.kind === 'groups' ? groupPicker : rolePicker)({ label, initial: st.id ? [st.id] : [], onChange: () => { st.id = picker.value()[0] ?? 0; } });
      values.push(() => picker.value()[0] ?? 0);
      kind.addEventListener('change', () => { st.kind = kind.value as Kind; st.id = 0; void draw(); });
      const move = (to: number) => { steps.splice(to, 0, ...steps.splice(i, 1)); void draw(); };
      return h('li', { class: 'ew-chain-step' },
        field(t('keys.policy.step.kind', { n: i + 1 }), kind), picker.el,
        h('div', { class: 'ew-actions' },
          i > 0 ? button(t('keys.policy.step.up'), () => move(i - 1), { variant: 'subtle', ariaLabel: t('keys.policy.step.up_label', { n: i + 1 }) }) : null,
          i < steps.length - 1 ? button(t('keys.policy.step.down'), () => move(i + 1), { variant: 'subtle', ariaLabel: t('keys.policy.step.down_label', { n: i + 1 }) }) : null,
          button(t('keys.policy.step.remove'), () => { steps.splice(i, 1); void draw(); }, { variant: 'subtle', ariaLabel: t('keys.policy.step.remove_label', { n: i + 1 }) })));
    }));
    list.replaceChildren(...items);
  };
  await draw();
  const el = h('fieldset', { class: 'ew-fieldset' }, h('legend', null, t('keys.policy.steps')),
    h('p', { class: 'ew-help' }, t('keys.policy.steps_help')), list,
    button(t('keys.policy.step.add'), () => { steps.push({ kind: 'users', id: 0 }); void draw(); }, { variant: 'secondary' }));
  return {
    el,
    value: () => steps.map((st, i) => {
      const id = values[i]?.() || st.id;
      return st.kind === 'groups' ? { groups: [{ id, min: 0 }] } : { [st.kind]: [id] };
    }),
  };
}

/** Who approves, in words: everybody with the permission, or the list. */
/** The steps of a fixed order, in words: "1. Anna → 2. IT". */
function chainText(chain: Approvers[], names: ApproverNames): string {
  return chain.map((st, i) => `${i + 1}. ${approversText(st, names)}`).join(' → ');
}

function approversText(a: Approvers | undefined, names: ApproverNames): string {
  const parts = [
    ...(a?.users ?? []).map((id) => names.users[String(id)] ?? `#${id}`),
    ...(a?.groups ?? []).map((g) => {
      const n = names.groups[String(g.id)] ?? `#${g.id}`;
      return g.min ? t('keys.policy.group_with_min', { group: n, min: g.min }) : n;
    }),
    ...(a?.roles ?? []).map((id) => t('keys.policy.role_named', { role: names.roles[String(id)] ?? `#${id}` })),
  ];
  return parts.length ? parts.join(', ') : t('keys.policy.everybody');
}

function voteLine(v: KeyVote): HTMLElement {
  return h('li', null, t(`keys.request.vote.${v.vote}`, { name: v.name }), ' · ', fmtDate(v.at, state.lang), ' · ',
    button(t('keys.request.show_signature'), () => void openSignature(v.signature_id), { variant: 'link' }));
}

/** What a request offers beyond votes (the emergency code, K3c). */
export interface RequestExtras { emergency?: (r: KeyRequest) => void }

function requestItem(r: KeyRequest, canApprove: boolean, reload: () => Promise<void>, extras: RequestExtras): HTMLElement {
  const me = state.user?.id;
  const mine = r.requested_by === me;
  const voted = r.votes.some((v) => v.user_id === me);
  const open = r.state === 'open' || r.state === 'waiting';
  const act = (label: string, vote: KeyVote['vote'], variant: 'primary' | 'secondary' | 'danger') => button(label, async () => {
    if (vote === 'veto' && !(await confirmDialog(t('keys.request.veto_confirm'), label))) return;
    try {
      const after = await castVote(r, vote);
      if (after) announceRequest(after);
      await reload();
    } catch (e) { toast(errorText(e), 'error'); }
  }, { variant, ariaLabel: `${label}: ${what(r)}` });
  const actions: HTMLElement[] = [];
  if (open && mine && !voted) actions.push(act(t('keys.request.confirm'), 'confirm', 'primary'));
  if (open && !mine && !voted && canApprove) {
    if (r.state === 'open') actions.push(act(t('keys.request.approve'), 'approve', 'primary'));
    actions.push(act(t('keys.request.veto'), 'veto', 'danger'));
  }
  // a confirmed request may go ahead with the emergency code (when there is one)
  if (open && extras.emergency && hasPerm('core.keys.manage') && r.votes.some((v) => v.vote === 'confirm')) {
    const use = extras.emergency;
    actions.push(button(t('keys.emergency.use'), () => use(r), { variant: 'secondary', ariaLabel: `${t('keys.emergency.use')}: ${what(r)}` }));
  }
  if (open && (mine || hasPerm('core.keys.manage'))) {
    actions.push(button(t('keys.request.cancel'), async () => {
      if (!(await confirmDialog(t('keys.request.cancel_confirm'), t('keys.request.cancel')))) return;
      try {
        await api.post(`admin/keys/requests/${r.id}/cancel`, {});
        toast(t('keys.request.cancelled'));
        await reload();
      } catch (e) { toast(errorText(e), 'error'); }
    }, { variant: 'secondary', ariaLabel: `${t('keys.request.cancel')}: ${what(r)}` }));
  }
  const approvals = r.votes.filter((v) => v.vote === 'approve').length;
  return h('li', { class: 'ew-card ew-keyrequest', 'data-request': String(r.id), 'data-state': r.state },
    h('h3', null, what(r)),
    h('p', null, h('strong', null, t(`keys.request.state.${r.state}`)),
      r.state === 'waiting' && r.ready_at ? ` · ${t('keys.request.ready_at', { date: fmtDate(r.ready_at, state.lang) })}` : '',
      r.state === 'open' ? ` · ${t('keys.request.expires', { date: fmtDate(r.expires_at, state.lang) })}` : '',
      r.error ? ` · ${r.error}` : ''),
    h('p', { class: 'ew-help' }, t('keys.request.by', { name: r.requested_by_name, date: fmtDate(r.created_at, state.lang) }), ' · ',
      r.policy.mode === 'chain' ? t('keys.request.progress_chain', { step: Math.min(approvals + 1, r.policy.approvals), steps: r.policy.approvals, wait: r.policy.wait_hours })
        : t('keys.request.progress', { approvals, needed: r.policy.approvals, wait: r.policy.wait_hours })),
    r.votes.length ? h('ul', { class: 'ew-plain-list' }, ...r.votes.map(voteLine)) : null,
    actions.length ? h('div', { class: 'ew-actions' }, ...actions) : null);
}

/** The part "Approvals": policies and requests. */
export async function approvalsSection(reload: () => Promise<void>, extras: RequestExtras = {}): Promise<HTMLElement> {
  const [pol, req] = await Promise.all([
    api.get<{ policies: KeyPolicy[]; approvers: number; names: ApproverNames }>('admin/keys/policies'),
    api.get<{ requests: KeyRequest[]; can_approve: boolean; can_request: boolean }>('admin/keys/requests'),
  ]);
  const manage = hasPerm('core.keys.manage');
  const policies = h('div', { class: 'ew-table-wrap', role: 'region', 'aria-label': t('keys.policies'), tabindex: '0' },
    h('table', { class: 'ew-table' }, h('caption', { class: 'sr-only' }, t('keys.policies')),
      h('thead', null, h('tr', null, ...['action', 'approvals', 'approvers', 'wait', 'valid', 'require', ''].map((c) => h('th', { scope: 'col' }, c ? t(`keys.policy.col.${c}`) : h('span', { class: 'sr-only' }, t('keys.policy.col.edit')))))),
      h('tbody', null, ...pol.policies.map((p) => h('tr', { 'data-policy': p.action },
        h('th', { scope: 'row' }, t(`keys.action.${p.action}`)),
        h('td', null, p.mode === 'chain' ? t('keys.policy.chain_steps', { n: p.approvals }) : p.approvals === 0 ? t('keys.policy.single') : String(p.approvals)),
        h('td', null, p.mode === 'chain' ? chainText(p.chain ?? [], pol.names) : approversText(p.approvers, pol.names)),
        h('td', null, t('keys.policy.hours', { n: p.wait_hours })),
        h('td', null, t('keys.policy.hours', { n: p.valid_hours })),
        h('td', null, requireLabel(p.require)),
        h('td', null, manage ? button(t('keys.policy.change'), () => void policyDialog(p, pol.approvers, pol.names, reload), { variant: 'secondary', ariaLabel: `${t('keys.policy.change')}: ${t(`keys.action.${p.action}`)}` }) : ''))))));
  // a suggestion, never a change: with two or more people who may approve,
  // four eyes protect better than a single person
  const single = pol.policies.filter((p) => p.approvals === 0 && p.wait_hours === 0);
  const suggestion = manage && pol.approvers >= 2 && single.length
    ? h('p', { class: 'ew-notice', role: 'note' }, t('keys.policy.suggest_four_eyes', { n: pol.approvers }))
    : null;
  return h('section', { id: 'ew-requests', 'aria-labelledby': 'ew-keys-approvals-h' },
    h('h2', { id: 'ew-keys-approvals-h' }, t('keys.approvals')),
    h('p', { class: 'ew-help' }, t('keys.approvals_help')),
    suggestion,
    policies,
    h('h3', null, t('keys.requests')),
    req.requests.length ? h('ul', { class: 'ew-plain-list ew-keyrequests' }, ...req.requests.map((r) => requestItem(r, req.can_approve, reload, extras)))
      : h('p', null, t('keys.requests_empty')));
}
