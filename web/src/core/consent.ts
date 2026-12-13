// Consent to cookies and similar storage (Administration → Consent): the
// categories, the choice of this browser and the question "may I?" for the
// wiki and its plugins. The choice itself is necessary storage (kept in the
// browser, never sent anywhere).
import { api, setExtraHeaders } from './api';
import { pick, t } from './i18n';
import { state } from './state';

export interface ConsentCategory {
  /** id, e.g. "external_media"; plugins use their plugin id as prefix */
  id: string;
  label: () => string;
  description: () => string;
}

const categories: ConsentCategory[] = [
  { id: 'external_media', label: () => t('consent.cat_external_media'), description: () => t('consent.cat_external_media_help') },
];

/** registerConsentCategory adds a category to the cookie banner (plugins: id with the plugin id as prefix). */
export function registerConsentCategory(c: ConsentCategory): void {
  if (!/^[a-z][a-z0-9_.-]{1,80}$/.test(c.id) || categories.some((x) => x.id === c.id)) return;
  categories.push(c);
}

/** the purposes of plugins asked for now (voluntary, Administration → Consent) */
function purposes(): { id: string; version: number; title: Record<string, string>; text: Record<string, string> }[] {
  return state.site?.consent?.purposes ?? [];
}

export function consentCategories(): ConsentCategory[] {
  // purposes in the banner only for guests: a signed-in person's choice
  // is kept by the server (privacy dialog, profile)
  const own = state.user ? [] : purposes().map((p) => ({ id: p.id,
    label: () => pick(p.title, state.lang, state.site.default_language) || p.id, description: () => pick(p.text, state.lang, state.site.default_language) }));
  return [...categories, ...own];
}

const KEY = 'ewiki.consent.cookies';
const PRIVACY_KEY = 'ewiki.consent.privacy';

/** v: version of the banner; pv: version of each purpose agreed to */
interface Choice { v: number; cats: string[]; at: string; pv?: Record<string, number> }

function read<T>(key: string): T | null {
  try {
    return JSON.parse(localStorage.getItem(key) || 'null') as T | null;
  } catch {
    return null;
  }
}

function write(key: string, v: unknown): void {
  try {
    localStorage.setItem(key, JSON.stringify(v));
  } catch { /* no storage: asked again next time */ }
}

/** cookieChoice: the choice of this browser for the version in force (null: not yet made). */
export function cookieChoice(): string[] | null {
  const c = state.site.consent?.cookies;
  if (!c) return null;
  const v = read<Choice>(KEY);
  return v && v.v === c.version && Array.isArray(v.cats) ? v.cats.filter((x) => typeof x === 'string') : null;
}

const listeners: (() => void)[] = [];

/** onConsentChange runs fn after the choice changed. */
export function onConsentChange(fn: () => void): void {
  listeners.push(fn);
}

export function saveCookieChoice(cats: string[]): void {
  const c = state.site.consent?.cookies;
  if (!c) return;
  const known = new Set(consentCategories().map((x) => x.id));
  const pv: Record<string, number> = {};
  for (const p of purposes()) pv[p.id] = p.version;
  write(KEY, { v: c.version, cats: cats.filter((x) => known.has(x)), at: new Date().toISOString(), pv });
  for (const fn of listeners) fn();
}

/** consentGiven: may this category be used? Without the banner (switched
 * off) the wiki asks in other ways (e.g. two clicks for embeds): false. */
export function consentGiven(category: string): boolean {
  return cookieChoice()?.includes(category) ?? false;
}

/** grantedPurposes: the purposes this browser agreed to in their version in force (guests). */
export function grantedPurposes(): string[] {
  const c = state.site.consent?.cookies;
  const v = read<Choice>(KEY);
  if (!c || !v || v.v !== c.version || !Array.isArray(v.cats)) return [];
  return purposes().filter((p) => v.cats.includes(p.id) && v.pv?.[p.id] === p.version).map((p) => p.id);
}

// the purposes a signed-in person agreed to, read once (forgotten when
// they choose again)
let mine: Promise<string[]> | null = null;

/** forgetPurposes makes purposeGranted read the person's choices again. */
export function forgetPurposes(): void { mine = null; }

/**
 * purposeGranted reports whether the voluntary consent to a purpose is
 * given in its version in force: by this browser for guests, by the
 * person for those signed in. Plugins ask before they read anything that
 * needs it; the server checks again.
 */
export async function purposeGranted(id: string): Promise<boolean> {
  if (!state.user) return grantedPurposes().includes(id);
  mine ??= api.get<{ purposes?: { id: string; granted: boolean | null }[] }>('me/consent')
    .then((r) => (r.purposes ?? []).filter((p) => p.granted === true).map((p) => p.id))
    .catch(() => { mine = null; return []; });
  return (await mine).includes(id);
}

/** a purpose whose text changed (new version) asks again: the banner shows when one is undecided */
export function purposesUndecided(): boolean {
  if (state.user) return false;
  const v = read<Choice>(KEY);
  return purposes().some((p) => v?.pv?.[p.id] !== p.version);
}

// guests tell the server what they agreed to (no cookie, no id); signed-in
// people's choices are kept by the server. The first request (the site
// itself) comes before the site is known: nothing to tell then.
setExtraHeaders((): Record<string, string> => {
  const ids = state.user || !state.site ? [] : grantedPurposes();
  return ids.length ? { 'X-Ewiki-Consent': ids.join(',') } : {};
});

/** guestPrivacyAccepted: a guest accepted the version in force in this browser. */
export function guestPrivacyAccepted(): boolean {
  const p = state.site.consent?.privacy;
  return !!p && read<{ v: number }>(PRIVACY_KEY)?.v === p.version;
}

export function saveGuestPrivacy(): void {
  const p = state.site.consent?.privacy;
  if (p) write(PRIVACY_KEY, { v: p.version, at: new Date().toISOString() });
}
