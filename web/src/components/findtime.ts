// "Find a time" (decision of the project owner, 21.12.2026): when chosen
// people are busy, from the calendars they connected and agreed to share
// (POST /api/v1/calendar/busy checks consent and who may be seen), and
// times in which all who told are free. Used by the form of an event
// (content.events) and by the deadlines of workflow cases (workflow.process).
import { api } from '../core/api';
import { h, mount } from '../core/dom';
import { state } from '../core/state';
import { t } from '../core/i18n';
import { button, errorText, field, select } from './ui';
import { userPicker } from './subjects';

const L = () => state.lang;
const addDays = (d: Date, n: number) => new Date(d.getFullYear(), d.getMonth(), d.getDate() + n);

interface BusySpan { start: string; end: string; tentative?: boolean }
interface BusyPerson { person: number; known: boolean; busy: BusySpan[] }

// Working hours in which common free times are proposed (local time).
const FIND_FROM = 8;
const FIND_TO = 18;
const FIND_MAX = 10;

/** "Find a time": shows when the chosen people are busy (only busy or free,
 * never what; only people who agreed, the server checks that and who may be
 * seen) on the day or week of the start, and proposes times in which all
 * who told are free. A proposal sets start and end of the form. */
export function findTime(o: { span: () => { day: Date; minutes: number }; take: (from: Date, to: Date) => void; people?: { id: number; name: string }[]; label?: string }): HTMLElement {
  const people = userPicker({ label: t('findtime.people'), multiple: true, help: t('findtime.people_help'), initial: o.people });
  const range = select([{ value: 'day', label: t('findtime.day') }, { value: 'week', label: t('findtime.week') }], 'day');
  const out = h('div', { class: 'ew-find-out', 'aria-live': 'polite' });
  const timeText = (d: Date) => d.toLocaleTimeString(L(), { hour: '2-digit', minute: '2-digit' });
  const spanText = (a: Date, b: Date, withDay: boolean) => withDay
    ? `${a.toLocaleDateString(L(), { weekday: 'short', day: 'numeric', month: 'short' })} ${timeText(a)}–${timeText(b)}`
    : `${timeText(a)}–${timeText(b)}`;
  const show = async () => {
    const ids = people.value();
    if (!ids.length) { mount(out, h('p', { class: 'ew-help' }, t('findtime.none'))); return; }
    const names = new Map(ids.map((id, i) => [id, people.names()[i] ?? String(id)]));
    const { day, minutes } = o.span();
    if (isNaN(day.getTime())) { mount(out, h('p', { class: 'ew-form-alert' }, t('findtime.err_start'))); return; }
    const week = range.value === 'week';
    const from = week ? addDays(day, -((day.getDay() + 6) % 7)) : day;
    const to = addDays(from, week ? 7 : 1);
    let res: BusyPerson[];
    try {
      res = (await api.post<{ people: BusyPerson[] }>('calendar/busy', { people: ids, from: from.toISOString(), to: to.toISOString() })).people;
    } catch (e) { mount(out, h('p', { class: 'ew-form-alert' }, errorText(e))); return; }
    const known = res.filter((p) => p.known);
    // common free times of the length of the event, in working hours
    const busy = known.flatMap((p) => p.busy.map((b) => [new Date(b.start).getTime(), new Date(b.end).getTime()] as const)).sort((a, b) => a[0] - b[0]);
    const free: Array<[Date, Date]> = [];
    for (let d = from; d < to && free.length < FIND_MAX; d = addDays(d, 1)) {
      if (week && (d.getDay() === 0 || d.getDay() === 6)) continue;
      let at = Math.max(new Date(d.getFullYear(), d.getMonth(), d.getDate(), FIND_FROM).getTime(), Date.now());
      const end = new Date(d.getFullYear(), d.getMonth(), d.getDate(), FIND_TO).getTime();
      for (const [bs, be] of busy) {
        if (be <= at || bs >= end) continue;
        if (bs - at >= minutes * 60000) free.push([new Date(at), new Date(bs)]);
        at = Math.max(at, be);
      }
      if (end - at >= minutes * 60000) free.push([new Date(at), new Date(end)]);
    }
    mount(out,
      h('h4', null, t('findtime.busy')),
      h('ul', { class: 'ew-find-people' }, ...res.map((p) => h('li', null, h('strong', null, `${names.get(p.person) ?? p.person}: `),
        !p.known ? t('findtime.unknown')
          : p.busy.length ? p.busy.map((b) => spanText(new Date(b.start), new Date(b.end), week) + (b.tentative ? ` (${t('findtime.tentative')})` : '')).join(', ')
            : t('findtime.free_all')))),
      h('h4', null, t('findtime.free', { minutes, from: FIND_FROM, to: FIND_TO })),
      known.length < res.length ? h('p', { class: 'ew-help' }, t('findtime.partial')) : null,
      free.length
        ? h('ul', { class: 'ew-find-free' }, ...free.slice(0, FIND_MAX).map(([a, b]) => h('li', null,
          button(t('findtime.take', { time: spanText(a, new Date(a.getTime() + minutes * 60000), true) }), () => o.take(a, new Date(a.getTime() + minutes * 60000))),
          ' ', h('span', { class: 'ew-help' }, t('findtime.until', { time: timeText(b) })))))
        : h('p', null, t('findtime.no_free')));
  };
  return h('details', { class: 'ew-find' }, h('summary', null, o.label ?? t('findtime.time')),
    h('p', { class: 'ew-help' }, t('findtime.help')),
    people.el, field(t('findtime.range'), range), button(t('findtime.show'), () => { void show(); }), out);
}
