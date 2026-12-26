// Browser end-to-end tests: real user flows in Chromium plus automated WCAG
// 2.2 AA checks with axe-core.
//
//   EWIKI_E2E_URL=http://localhost:8080 EWIKI_E2E_USER=admin EWIKI_E2E_PASSWORD=... npm run test:e2e
//
// The server must have been set up with "ewiki setup" (welcome page).
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { chromium } from 'playwright';
import { createHash, createHmac, generateKeyPairSync, sign as cryptoSign } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, writeFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { gzipSync } from 'node:zlib';
import net from 'node:net';
import http from 'node:http';
import { axeSource, checkPage, checkSkipLink, variantFindings, layoutShift, CLS_LIMIT } from './a11y-lib.mjs';

const BASE = process.env.EWIKI_E2E_URL ?? 'http://localhost:8080';
const USER = process.env.EWIKI_E2E_USER ?? 'admin';
const PASSWORD = process.env.EWIKI_E2E_PASSWORD ?? 'Admin-Passw0rd!';
const REQUIRE_AXE = process.env.EWIKI_E2E_REQUIRE_AXE === '1';
const run = Date.now().toString(36);

if (!axeSource && REQUIRE_AXE) throw new Error('axe-core is required (npm install)');

let browser, page;
const errors = [];
// answers a step expects (a content policy refuses or warns, a form field
// is refused): the browser logs them as failed requests, they are no error
const expectedStatus = new Set();

// Interface coverage: every API request the pages send is recorded and
// mapped to the actions of the register (tools/uicoverage). Requests the test
// sends itself from a page go through __e2eFetch, which marks them, so they
// do not count as use of the interface.
const DIRECT = 'X-Ewiki-E2E';
const uiRequests = [];
const markDirect = () => {
  // same origin only: a custom header would turn a cross-origin call into a preflight
  window.__e2eFetch = (u, o = {}) => {
    const url = new URL(u instanceof Request ? u.url : String(u), location.href);
    if (url.origin !== location.origin) return fetch(u, o); // e2e: the marking wrapper
    const headers = new Headers(o.headers ?? {});
    headers.set('X-Ewiki-E2E', 'direct');
    return fetch(u, { ...o, headers }); // e2e: the marking wrapper
  };
};
function recordContext(ctx) {
  ctx.addInitScript(markDirect);
  ctx.on('response', (res) => {
    const req = res.request();
    const url = new URL(req.url());
    if (!url.pathname.startsWith('/api/') || req.headers()[DIRECT.toLowerCase()]) return;
    uiRequests.push({ method: req.method(), path: url.pathname, status: res.status() });
  });
  // a link that downloads (e.g. the export of the audit log) gives no
  // response event: a download that arrived counts as a successful GET
  ctx.on('page', (p) => p.on('download', async (d) => {
    const url = new URL(d.url());
    if (!url.pathname.startsWith('/api/')) return;
    if ((await d.failure()) === null) uiRequests.push({ method: 'GET', path: url.pathname, status: 200 });
  }));
}

before(async () => {
  browser = await chromium.launch();
  const newContext = browser.newContext.bind(browser);
  browser.newContext = async (opts) => { const ctx = await newContext(opts); await recordContext(ctx); return ctx; };
  // like Browser.newPage: a context of its own that closes with the page
  browser.newPage = async (opts) => { const ctx = await browser.newContext(opts); const p = await ctx.newPage(); p.on('close', () => { ctx.close().catch(() => {}); }); return p; };
  // bypassCSP: the strict CSP of the wiki (script-src 'self') would block injecting axe-core
  page = await browser.newPage({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  page.on('pageerror', (e) => errors.push(e.message));
  page.on('console', (m) => {
    if (m.type() !== 'error' || /status of 40[134]/.test(m.text())) return;
    if ([...expectedStatus].some((st) => m.text().includes(`status of ${st} `))) return;
    errors.push(m.text());
  });
});
after(async () => {
  await browser?.close();
  if (process.env.EWIKI_E2E_UI_REQUESTS) writeFileSync(process.env.EWIKI_E2E_UI_REQUESTS, JSON.stringify(uiRequests));
});

test('requests of the test itself are marked, so they do not count as interface coverage', () => {
  const src = readFileSync(new URL(import.meta.url), 'utf8');
  // a bare fetch in a page would be counted as use of the interface
  const bare = src.split('\n').filter((l) => /(?<![\w.$])fetch\(/.test(l) && !l.includes('// e2e: the marking wrapper')); // e2e: the marking wrapper
  assert.deepEqual(bare, []);
});

// chooses a person in a people search (components/choicelist.ts): type, wait for the hit, click it
async function pickPerson(scope, text) {
  await scope.getByPlaceholder(/at least 2 letters|mindestens 2 buchstaben/i).first().fill(text);
  await scope.getByRole('option', { name: new RegExp(text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')) }).first().click();
}

// chooses a category in the tree of a category picker: the button named
// label opens the tree, the search finds the title, the match is chosen
async function pickCategory(scope, label, title) {
  await scope.getByRole('button', { name: label }).click();
  const tree = page.locator('dialog[open].ew-cattree-dialog');
  await tree.getByRole('searchbox').fill(title);
  const item = tree.getByRole('treeitem', { name: new RegExp(`^${title.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`) }).first();
  await item.click();
  await tree.getByRole('button', { name: /^(choose|auswählen)$/i }).click();
  await tree.waitFor({ state: 'detached' });
}

// the first space of the wiki (a top-level category that is no personal
// space); a new wiki has none yet, so one is created
async function firstSpace() {
  const [space] = (await call('GET', '/api/v1/categories?parent=0')).filter((c) => !c.personal_root);
  return space ?? call('POST', '/api/v1/categories', { titles: { en: 'Handbook', de: 'Handbuch' } });
}

// waits until the element of loc has the focus
async function expectFocus(loc) {
  const el = await loc.elementHandle();
  await page.waitForFunction((x) => x === document.activeElement, el);
}

// chooses an entry of a choice of several: a checkbox (short lists) or the filter and the option of the list
async function chooseEntry(scope, label, name) {
  const box = scope.getByRole('checkbox', { name, exact: true });
  const filter = scope.getByRole('textbox', { name: label });
  await box.or(filter).first().waitFor(); // the dialog may still be building
  if (await box.count()) return box.check();
  await filter.fill(name);
  await scope.getByRole('listbox', { name: label }).getByRole('option', { name, exact: true }).click();
}

/**
 * Does what leads to a page (kind 'e') or a category ('c') and waits for its
 * address /e/ID or /c/ID; returns the ID. The wiki replaces that address with
 * the readable path (/category/…/page, on by default) as soon as the page has loaded,
 * so waiting for the short form afterwards can miss it: the wait starts
 * before the action.
 */
async function opens(kind, action, pg = page) {
  const re = new RegExp(`^/${kind}/(\\d+)$`);
  let id = 0; // taken when the address appears: the frame shows the readable path soon after
  const seen = pg.waitForEvent('framenavigated', { predicate: (f) => {
    const m = f === pg.mainFrame() && re.exec(new URL(f.url()).pathname);
    if (m) id = Number(m[1]);
    return !!m;
  } });
  await action();
  await seen;
  return id;
}

/**
 * Does what leads to an address and waits until the frame showed one that
 * matches (a URL); like opens, the wait starts before the action, because
 * the wiki may replace the address with the readable path at once.
 */
async function reaches(match, action, pg = page) {
  const seen = pg.waitForEvent('framenavigated', { predicate: (f) => f === pg.mainFrame() && match(new URL(f.url())) });
  await action();
  await seen;
}

// axe (WCAG 2.2 AA) and the overlap check (no control covered by another
// element), from the top of the page; see a11y-lib.mjs
async function a11y(name, pg = page) {
  if (!axeSource) return;
  await checkPage(name, pg);
}

// the same on a key page in the variants any font or setting may bring (text
// spacing of WCAG 1.4.12, text at 200 %, a wide and a narrow font) at 390, 800
// and 1280 px; only on a few pages, the quick run (npm run test:a11y) has more
async function a11yVariants(name, path, pg = page) {
  if (!axeSource) return;
  const found = await variantFindings(name, pg, path);
  assert.deepEqual(found, [], found.join('\n\n'));
}

/**
 * Chooses the option of a picker list whose text contains name. The list
 * can hold other matches first (more content, e.g. the demo), so picking
 * the first option would choose a different element.
 */
async function pickOption(list, name) {
  const idx = await list.evaluate((s, n) => [...s.options].findIndex((o) => o.textContent.includes(n)), name);
  assert.ok(idx >= 0, `no option with ${name}`);
  await list.selectOption({ index: idx });
}

async function idle() {
  await page.waitForLoadState('networkidle');
  await page.waitForFunction(() => !document.querySelector('main[aria-busy="true"]'));
}

test('guest at the start page: an accessible page that asks to sign in', async () => {
  await page.goto(BASE + '/');
  await idle();
  await page.waitForSelector('main h1');
  // the start page is the page of the category Website, the shell of the
  // site: a guest who may see nothing in it is asked to sign in
  await page.locator('main').getByRole('link', { name: /^(sign in|log in|anmelden)$/i }).waitFor();
  assert.ok(await page.locator('a.ew-skip').count(), 'skip link present');
  assert.equal(await page.locator('html').getAttribute('lang') !== null, true);
  await page.keyboard.press('Tab');
  assert.equal(await page.evaluate(() => document.activeElement?.className), 'ew-skip', 'skip link is the first focusable element');
  await a11y('guest start page');
  // the focused skip link must not cover the header (PR #225: it covered the link to the start page)
  await checkSkipLink('guest start page', page);
  await a11yVariants('guest start page', '/');
});

test('login', async () => {
  await page.goto(BASE + '/app/login');
  await idle();
  await page.getByLabel(/user ?name|benutzername/i).fill(USER);
  await page.getByLabel(/^(password|passwort)/i).fill('wrong-password');
  await page.locator('form.ew-login button[type=submit]').click();
  await page.waitForSelector('.ew-form-alert:not(:empty)');
  await a11y('login with error');
  await page.getByLabel(/^(password|passwort)/i).fill(PASSWORD);
  await page.locator('form.ew-login button[type=submit]').click();
  await page.waitForSelector('.ew-user-menu');
  await idle();
  await checkSkipLink('start page after login', page);
});

test('the category Website is the root: / shows its pages, its pages live at /name, one namespace with the top level', async () => {
  // (decision of the project owner, 02.12.2026)
  await page.goto(BASE + '/');
  await idle();
  // a new wiki: its welcome page is a page of the category Website, shown on /
  await page.locator('main h1').getByText(/welcome|willkommen/i).first().waitFor();
  assert.equal(new URL(page.url()).pathname, '/', 'the start page stays at /');
  await a11y('the page of the category Website as the start page');
  // a page of the category Website: its readable address is /name
  const el = await call('POST', '/api/v1/elements', { category_id: 0, type: 'core.html', title: `Imprint ${run}`, body: { format: 'html', source: '<p>Imprint text</p>' } });
  try {
    const view = await call('GET', `/api/v1/elements/${el.id}`);
    const addr = view.url;
    assert.match(addr ?? '', new RegExp(`^/imprint-${run}$`), `address of a page of the category Website: ${addr}`);
    await page.goto(BASE + addr);
    await idle();
    await page.locator('main h1').getByText(`Imprint ${run}`).waitFor();
    assert.equal(new URL(page.url()).pathname, addr, 'the address bar keeps /name');
    // one namespace: a top-level category with the same name gets a free variant
    const dup = await call('POST', '/api/v1/categories', { titles: { en: `Imprint ${run}` } });
    try {
      const cv = await call('GET', `/api/v1/categories/${dup.id}`);
      assert.equal(cv.category.url, `/imprint-${run}-2`, 'the top-level category gets a free address');
      // … and a short URL with that name is refused, with a free one suggested
      // (outside the page: the refusal is expected and no error of the page)
      const res = await page.request.patch(`${BASE}/api/v1/elements/${el.id}`, { headers: { 'X-Requested-With': 'ewiki' }, data: { short_url: `imprint-${run}-2` } });
      assert.equal(res.status(), 409, `a short URL with the name of a top-level category: ${await res.text()}`);
    } finally {
      await call('DELETE', `/api/v1/categories/${dup.id}`);
    }
  } finally {
    await call('DELETE', `/api/v1/elements/${el.id}`);
  }
});

test('the pages of the interface lie under /app: /admin and /logout lead there, /app/logout asks first', async () => {
  // (decision of the project owner, 02.12.2026)
  await page.goto(BASE + '/admin');
  await page.waitForURL((u) => u.pathname.startsWith('/app/admin'));
  await idle();
  await page.goto(BASE + '/logout');
  await page.waitForURL((u) => u.pathname === '/app/logout');
  await idle();
  await page.locator('main h1').getByText(/^(log out|abmelden)$/i).waitFor();
  // a link never signs out by itself: still signed in, the button asks
  await page.locator('main').getByRole('button', { name: /^(log out|abmelden)$/i }).waitFor();
  assert.ok(await page.locator('.ew-user-menu').count(), 'still signed in');
  await a11y('sign out page');
});

test('create a subcategory: the current category is preselected as parent', async () => {
  await page.goto(BASE + '/');
  await idle();
  // a new wiki has no category of its own (the welcome page lies in the
  // category Website, the category Personal comes last): the first
  // top-level category
  if (!(await call('GET', '/api/v1/categories?parent=0')).some((c) => !c.personal_root)) {
    await call('POST', '/api/v1/categories', { titles: { en: 'Handbook', de: 'Handbuch' } });
    await page.goto(BASE + '/');
    await idle();
  }
  // (the name of the category: the heading may be the title of its first default element)
  const first = page.locator('.ew-tree a').first();
  const currentTitle = (await first.innerText()).replace(/^[\d.]+\s*/, '').trim();
  await first.click();
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') await edit.click();
  await idle();
  await page.getByRole('button', { name: /new subcategory|neue unterkategorie/i }).click();
  const dialog = page.locator('dialog[open]');
  await dialog.waitFor();
  await dialog.locator('.ew-catpick-value').first().filter({ hasText: /\S/ }).waitFor();
  const selected = await dialog.locator('.ew-catpick-value').first().innerText();
  assert.match(selected, new RegExp(currentTitle.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));
  await a11y('new category dialog');
  await dialog.locator('input[lang="en"]').first().fill(`E2E ${run}`);
  await dialog.locator('button[type=submit]').click();
  await page.waitForFunction((t) => document.querySelector('main h1')?.textContent?.includes(t), `E2E ${run}`);
  await a11y('category in edit mode');
});

test('create, edit, translate and search a page', async () => {
  await page.getByRole('link', { name: /new page|neue seite/i }).click();
  await idle();
  await page.getByLabel(/^(title|titel)/i).fill(`Page ${run}`);
  const ed = page.locator('.ewe-prose');
  await ed.click();
  await page.keyboard.type(`Hello quokka${run} world`);
  await page.getByRole('button', { name: /^bold$|^fett$/i }).click();
  await page.keyboard.type(' bold');
  await a11y('page editor');
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  assert.match(await page.locator('.ew-content').innerText(), new RegExp(`quokka${run}`));
  assert.ok(await page.locator('.ew-content strong, .ew-content b').count() > 0, 'bold text saved');
  await a11y('page view with translation panel');
  await a11yVariants('page view', new URL(page.url()).pathname);
  // translate into German
  const translate = page.locator('.ew-panel table a').filter({ hasText: /translate|übersetzen/i }).first();
  await translate.click();
  await idle();
  await page.getByLabel(/^(title|titel)/i).fill(`Seite ${run}`);
  await page.locator('.ewe-prose').fill(`Hallo quokka${run} Welt`);
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  // search
  await page.goto(`${BASE}/app/search?q=quokka${run}`);
  await idle();
  await page.waitForSelector('.ew-result');
  assert.ok(await page.locator('.ew-result mark').count() > 0, 'search hit highlighted');
  await a11y('search results');
  // history
  await page.locator('.ew-result a').first().click();
  await idle();
  await page.getByRole('link', { name: /^(history|verlauf)$/i }).first().click();
  await idle();
  assert.ok(await page.locator('table tbody tr').count() >= 2, 'history lists the versions');
  await a11y('history');
});

test('administration pages are accessible', async () => {
  // every page the administration offers (from its navigation, so new pages are checked too)
  await page.goto(`${BASE}/app/admin`);
  await idle();
  const nav = page.locator('.ew-admin nav.ew-adminnav');
  const sections = await nav.locator('a').evaluateAll((as) => as.map((a) => a.getAttribute('href')));
  assert.ok(sections.length >= 20, `administration pages: ${sections}`);
  // the menu: the overview first, then a button per area with a panel of its pages
  assert.equal(await nav.locator('.ew-adminnav-bar > li:first-child > a').getAttribute('href'), '/app/admin/overview');
  const areas = await nav.locator('ul[aria-labelledby]').evaluateAll((uls) => uls.map((ul) => ({
    area: document.getElementById(ul.getAttribute('aria-labelledby') ?? '')?.firstChild?.textContent ?? '',
    pages: [...ul.querySelectorAll('a')].map((a) => a.getAttribute('href')),
  })));
  assert.ok(areas.every((a) => a.area && a.pages.length), JSON.stringify(areas));
  const areaOf = (href) => areas.find((a) => a.pages.includes(href))?.area ?? '';
  for (const [href, area] of [['/app/admin/oidc', /^(sign-in|anmeldung)$/i], ['/app/admin/users', /^(people and permissions|personen und rechte)$/i],
    ['/app/admin/templates', /^(appearance|darstellung)$/i], ['/app/admin/workflow', /^(content|inhalte)$/i], ['/app/admin/webhooks', /^(connections|anbindungen)$/i],
    ['/app/admin/audit', /^(security and privacy|sicherheit und datenschutz)$/i], ['/app/admin/settings', /^(operation|betrieb)$/i]]) {
    assert.match(areaOf(href), area, `${href} in ${areaOf(href) || 'no area'}`);
  }
  // all closed at first; the page shows only the overview
  assert.equal(await nav.locator('.ew-adminnav-panel:visible').count(), 0, 'no panel open at first');
  assert.match((await page.locator('.ew-admin-panel h1').textContent()) ?? '', /^(overview|übersicht)$/i);
  // an area opens its panel, another one closes it again; Escape closes and returns to the button
  const people = nav.getByRole('button', { name: /^(people and permissions|personen und rechte)/i });
  const ops = nav.getByRole('button', { name: /^(operation|betrieb)/i });
  await people.click();
  assert.equal(await people.getAttribute('aria-expanded'), 'true');
  await nav.getByRole('link', { name: /^(users|benutzer)$/i }).waitFor();
  await a11y('the administration menu with an area open');
  await ops.click();
  assert.equal(await people.getAttribute('aria-expanded'), 'false');
  assert.equal(await nav.locator('.ew-adminnav-panel:visible').count(), 1);
  await page.keyboard.press('Escape');
  assert.equal(await ops.getAttribute('aria-expanded'), 'false');
  assert.ok(await ops.evaluate((b) => b === document.activeElement), 'the focus is back on the button');
  // the arrow keys move along the bar; Enter opens, a link leads to its page
  await page.keyboard.press('ArrowLeft');
  assert.notEqual(await page.evaluate(() => document.activeElement?.textContent), await ops.textContent());
  await ops.focus();
  await page.keyboard.press('Enter');
  await nav.getByRole('link', { name: /^(expert settings|experteneinstellungen)$/i }).click();
  await page.waitForURL(`${BASE}/app/admin/limits`);
  await page.locator('.ew-admin-panel h1', { hasText: /^(expert settings|experteneinstellungen)$/i }).waitFor();
  assert.equal(await nav.locator('.ew-adminnav-panel:visible').count(), 0, 'closed on the new page');
  assert.match(await nav.locator('.ew-adminnav-top--current').textContent(), /^(operation|betrieb)/i, 'the area of the page is marked');
  // a click beside the open menu closes it
  await ops.click();
  const vp = page.viewportSize();
  await page.mouse.click(vp.width - 8, vp.height - 8);
  assert.equal(await ops.getAttribute('aria-expanded'), 'false');
  // on a phone the menu is one button that names the page; it opens the areas one below the other
  const size = page.viewportSize();
  try {
    await page.setViewportSize({ width: 390, height: 844 });
    const toggle = nav.getByRole('button', { name: /^(administration menu|menü der verwaltung)\W+(expert settings|experteneinstellungen)$/i });
    await toggle.waitFor();
    assert.ok(await people.isHidden(), 'the areas are closed at first');
    const before = await page.locator('.ew-admin-panel h1').boundingBox();
    assert.ok(before.y < 250, `the page starts near the top (${before.y})`);
    await toggle.click();
    await people.click();
    await nav.getByRole('link', { name: /^(users|benutzer)$/i }).waitFor();
    await a11y('the administration menu on a phone');
    await page.keyboard.press('Escape');
    await page.keyboard.press('Escape');
    assert.equal(await toggle.getAttribute('aria-expanded'), 'false');
    assert.ok(await people.isHidden());
  } finally {
    await page.setViewportSize(size);
  }
  for (const href of sections) {
    await page.goto(BASE + href);
    await idle();
    await page.waitForSelector('.ew-admin-panel h1');
    await a11y(href.slice(1));
  }
  // the insecure TLS setting of LDAP carries a permanent warning, announced with it
  await page.goto(`${BASE}/app/admin/ldap`);
  await idle();
  const insecure = page.getByRole('checkbox', { name: /do not verify the tls certificate|tls-zertifikat nicht prüfen/i });
  const described = await insecure.getAttribute('aria-describedby');
  assert.ok(described, 'warning not linked to the checkbox');
  const warning = page.locator(`[id="${described.split(' ').pop()}"]`);
  assert.match(await warning.innerText(), /read the passwords|passwörter aller personen mitlesen/i);
  assert.ok(await warning.evaluate((el) => el.classList.contains('ew-notice--warning')));
  // a server without TLS: a warning while the address is ldap:// without StartTLS (not saved)
  const ldapURL = page.getByRole('textbox', { name: /^(server url|server-url)$/i }).first();
  const plainNote = page.getByText(/passwords and directory data go over the network unencrypted|passwörter und verzeichnisdaten gehen unverschlüsselt/i).first();
  const urlBefore = await ldapURL.inputValue();
  await ldapURL.fill('ldap://ldap.example.com:389');
  await ldapURL.press('Tab');
  await plainNote.waitFor();
  await a11y('LDAP without TLS');
  await page.getByRole('checkbox', { name: /starttls/i }).first().check();
  await plainNote.waitFor({ state: 'hidden' });
  await ldapURL.fill(urlBefore);
  await a11yVariants('licence', '/app/admin/license');
  await page.goto(`${BASE}/app/profile`);
  await idle();
  await a11y('profile');
  await a11yVariants('profile', '/app/profile');
  await page.goto(`${BASE}/app/trash`);
  await idle();
  await a11y('trash');
});

test('nothing moves while a page loads: layout shift below the limit, as a guest and signed in', async () => {
  // the layout shift of the browser (web vitals) per page, with an empty
  // cache: the toolbar, footer and blocks of a page, the editor and the
  // fonts arrive with the page, not after it (a click would land elsewhere)
  await page.goto(BASE + '/');
  await idle();
  const cat = await page.locator('.ew-tree a').first().getAttribute('href');
  // a page: the welcome page of the start page (in the category Website)
  const el = `/e/${(await call('GET', '/api/v1/categories/0/start-page')).elements[0]}`;
  assert.ok(!el.endsWith('undefined'), 'a page on the start page');
  const found = [];
  for (const width of [390, 1280]) {
    for (const [who, paths] of [['guest', ['/', '/app/login']], ['signed in', ['/', el, `${el}/edit`, '/app/admin']]]) {
      const ctx = await browser.newContext({ viewport: { width, height: 900 }, ...(who === 'guest' ? {} : { storageState: await page.context().storageState() }) });
      try {
        for (const path of paths) {
          const r = await layoutShift(ctx, BASE + path);
          if (r.sum >= CLS_LIMIT) found.push(`${path} (${who}, ${width} px): layout shift ${r.sum.toFixed(3)} (limit ${CLS_LIMIT}): ${r.text}`);
        }
      } finally { await ctx.close(); }
    }
  }
  assert.deepEqual(found, [], found.join('\n'));
});

test('window title: every page and every tab names itself (WCAG 2.4.2)', async () => {
  const site = await page.evaluate(() => document.documentElement.dataset.site ?? '');
  const heading = async () => (await page.locator('main h1').first().textContent()).trim();
  // a page of the administration: its heading and the site
  await page.goto(`${BASE}/app/admin/templates`);
  await idle();
  assert.equal(await page.title(), `${await heading()} – ${site}`);
  // the editor of a template: the tab chosen comes first; the first tab is the page itself
  await page.goto(`${BASE}/app/admin/templates?edit=theme.wiki`);
  await idle();
  const edit = await heading();
  assert.equal(await page.title(), `${edit} – ${site}`);
  for (const name of [/^(placements|platzierungen)$/i, /^(positions|positionen)$/i]) {
    const tab = page.getByRole('tab', { name });
    await tab.click();
    await idle();
    assert.equal(await page.title(), `${(await tab.textContent()).trim()} – ${edit} – ${site}`);
  }
  // another page of the administration through its menu: the title follows
  await page.goto(`${BASE}/app/admin/elements`);
  await idle();
  const content = await heading();
  assert.equal(await page.title(), `${content} – ${site}`);
  const all = page.getByRole('tab', { name: /^(all elements|alle elemente)$/i });
  await all.click();
  await idle();
  assert.equal(await page.title(), `${(await all.textContent()).trim()} – ${content} – ${site}`);
  // the settings of a category: the tab is part of the title
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Titles ${run}` } });
  await page.goto(`${BASE}/c/${cat.id}/settings?tab=permissions`);
  await idle();
  assert.equal(await page.title(), `${(await page.locator('[role=tab][aria-selected=true]').textContent()).trim()} – ${await heading()} – ${site}`);
  await call('DELETE', `/api/v1/categories/${cat.id}`);
});

test('SDK plugins of the development mode: the example plugin runs confined and is marked as such', async () => {
  // the wiki of the browser tests runs the SDK's example plugin from
  // plugins.sdk_dev (tests/plugins/sdk-dev.sh)
  // it may still be starting: ask until it runs (at most 15 s)
  let hello;
  for (let i = 0; i < 75; i++) {
    const res = await call('GET', '/api/v1/admin/plugins/sdk');
    hello = res.plugins.find((p) => p.id === 'example.hello');
    assert.ok(hello && hello.dev && !hello.error, `example plugin configured: ${JSON.stringify(res)}`);
    if (hello.status?.state === 'running') break;
    await new Promise((r) => setTimeout(r, 200));
  }
  assert.equal(hello.status?.state, 'running', JSON.stringify(hello));
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  const panel = page.locator('section', { has: page.getByRole('heading', { name: /^(sdk plugins \(development mode\)|sdk-plugins \(entwicklungsmodus\))$/i }) });
  await panel.getByText(/without a signature check|ohne signaturprüfung/i).waitFor();
  const row = panel.locator('tr', { hasText: 'example.hello' });
  await row.locator('.ew-badge', { hasText: /^(running|läuft)$/i }).waitFor();
  await row.getByText(/landlock/i).waitFor();
  // every kind of plugin has its group, the signature plugins too (they were missing)
  await page.getByRole('heading', { level: 2, name: /^(signatures|signaturen)$/i }).waitFor();
  await page.getByRole('table', { name: /^(signatures|signaturen)$/i }).getByText('signature.smime').waitFor();
  await a11y('SDK plugins of the development mode');

  // settings from the schema of the manifest: checked by the host and by
  // the plugin, read by the plugin
  const settings = page.locator('form', { has: page.getByRole('group', { name: /^(settings of|einstellungen von) example\.hello$/i }) });
  const loggedSettings = errors.length;
  await settings.getByLabel(/^(greeting|gruß)/i).fill('<b>hi</b>');
  await settings.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await settings.locator('.ew-form-alert', { hasText: /plain text/ }).waitFor();
  // the refusal is expected (400): not counted as an error of the page
  errors.splice(loggedSettings, errors.length - loggedSettings, ...errors.slice(loggedSettings).filter((e) => !/status of 400/.test(e)));
  await settings.getByLabel(/^(greeting|gruß)/i).fill('Grüezi');
  await settings.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toasts', { hasText: /saved|gespeichert/i }).waitFor();
  await a11y('SDK plugin settings');

  // an inbound endpoint: the secret in the settings, then another system
  // posts a signed request (no session); the same request again is a
  // replay; the administration sees the address and both requests
  const hookSecret = `hook-${Date.now()}`;
  await settings.getByLabel(/^(secret of the inbound endpoint hook|geheimnis des eingehenden endpunkts hook)/i).fill(hookSecret);
  await settings.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toasts', { hasText: /saved|gespeichert/i }).last().waitFor();
  const hookBody = JSON.stringify({ text: 'from outside' });
  const hookTs = String(Math.floor(Date.now() / 1000));
  const hookSig = createHmac('sha256', hookSecret).update(`${hookTs}.${hookBody}`).digest('hex');
  // sent from the page: the session cookie goes along and must not count
  const hook = () => page.evaluate(async ([body, ts, sig]) => {
    const res = await __e2eFetch('/api/v1/x/example.hello/hook', { method: 'POST', body,
      headers: { 'Content-Type': 'application/json', 'X-Hello-Timestamp': ts, 'X-Hello-Signature': sig, 'X-Hello-Event': 'test' } });
    return { status: res.status, text: await res.text() };
  }, [hookBody, hookTs, hookSig]);
  const hookOk = await hook();
  assert.equal(hookOk.status, 200, 'a signed request reaches the plugin');
  assert.equal(JSON.parse(hookOk.text).caller, 'KIND_SYSTEM');
  expectedStatus.add(401);
  assert.equal((await hook()).status, 401, 'the same request again is refused');
  expectedStatus.clear();
  await page.reload();
  await idle();
  const inboundBox = page.locator('section', { has: page.getByRole('heading', { name: /^(inbound endpoints of|eingehende endpunkte von) example\.hello$/i }) });
  await inboundBox.getByText(/\/api\/v1\/x\/example\.hello\/hook$/).waitFor();
  await inboundBox.getByText(/the same request came before|dieselbe anfrage kam schon einmal/i).waitFor();
  await a11y('inbound endpoints of an SDK plugin');
  // reading the media library (media.read): protected files only when the
  // administration allows it here
  const allow = page.locator('form', { has: page.getByRole('group', { name: /^(allowances for|erlaubnisse für) example\.hello$/i }) });
  await allow.getByRole('checkbox', { name: /^(also protected files|auch geschützte dateien)$/i }).waitFor();
  assert.equal(await allow.getByRole('checkbox', { name: /^(html in e-mails|html in e-mails)$/i }).count(), 0, 'no choices for sending e-mail without mail.send');
  // e-mail to the plugin (mail.inbound): each address approved here
  const mailIn = allow.getByRole('checkbox', { name: /^(receive e-mail|e-mails empfangen): (mail to a page|e-mail an eine seite) \((example plugin|beispiel-plugin)\)$/i });
  assert.equal(await mailIn.isChecked(), false, 'an address is not approved by default');
  await a11y('allowances of an SDK plugin');
  await mailIn.check();
  await allow.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toasts', { hasText: /saved|gespeichert/i }).last().waitFor();
  assert.deepEqual((await call('GET', '/api/v1/admin/plugins/sdk/example.hello/options')).mail_addresses, ['example.hello+{page}']);
  await page.reload();
  await idle();
  const mailBox = page.locator('section', { has: page.getByRole('heading', { name: /^(e-mails to|e-mails an) example\.hello$/i }) });
  await mailBox.getByText(/^(no e-mails yet\.|noch keine e-mails\.)$/i).waitFor();
  await a11y('e-mails to an SDK plugin');
  // a real mail through IMAP: the example plugin fails on "[retry]", so
  // with one attempt the mail is failed and kept; tried again, discarded
  const mailbox = await imapFake([['From: Ada <ada@example.invalid>', 'To: wiki+example.hello+7@example.invalid', 'Subject: [retry] hello',
    `Message-ID: <e2e-${run}@example.invalid>`, '', 'Hello plugin'].join('\r\n')]);
  const prevMailbox = await call('GET', '/api/v1/admin/settings');
  await call('PUT', '/api/v1/admin/limits', { values: { 'core.plugins.sdk_mail_in_attempts': 1 } });
  await call('PUT', '/api/v1/admin/settings', { mail: { ...prevMailbox.config.mail,
    inbound: { address: 'wiki@example.invalid', authserv_id: '', imap_host: '127.0.0.1', imap_port: mailbox.port, imap_security: 'none',
      imap_username: 'wiki', imap_password: 'secret', imap_folder: '', delete_processed: false, skip_verify: false } } });
  try {
    for (const name of ['plugin.mail.fetch', 'plugin.mail.deliver']) await call('POST', `/api/v1/admin/jobs/${name}/run`, {});
    assert.equal(mailbox.unread(), 0, 'the mail is read once its decision is stored');
    await page.reload();
    await idle();
    await mailBox.getByText(/^(failed|fehlgeschlagen)$/i).waitFor();
    await a11y('a failed e-mail to an SDK plugin');
    await mailBox.getByRole('button', { name: /^(try again: e-mail \d+|erneut versuchen: e-mail \d+)$/i }).click();
    await page.locator('.ew-toasts', { hasText: /(handed over again|erneut übergeben)/i }).last().waitFor();
    await call('POST', '/api/v1/admin/jobs/plugin.mail.deliver/run', {});
    await page.reload();
    await idle();
    await mailBox.getByRole('button', { name: /^(discard e-mail \d+|e-mail \d+ verwerfen)$/i }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(discard|verwerfen)$/i }).click();
    await page.locator('.ew-toasts', { hasText: /(e-mail discarded|e-mail verworfen)/i }).last().waitFor();
    await mailBox.getByText(/^(no e-mails yet\.|noch keine e-mails\.)$/i).waitFor();
  } finally {
    await call('PUT', '/api/v1/admin/settings', { mail: prevMailbox.config.mail });
    await call('PUT', '/api/v1/admin/limits', { values: { 'core.plugins.sdk_mail_in_attempts': null } });
    mailbox.close();
  }
  // trusting the plugin is a choice of its own, off by default
  assert.equal(await allow.getByRole('checkbox', { name: /^(trust this plugin:|diesem plugin vertrauen:)/i }).isChecked(), false);
  assert.equal(await allow.getByRole('checkbox', { name: /^(trust this plugin in chat|diesem plugin im chat vertrauen)/i }).isChecked(), false);
  // with a mailbox, a person lets the plugin act for them in the profile
  const prevInbound = await call('GET', '/api/v1/admin/settings');
  await call('PUT', '/api/v1/admin/settings', { mail: { ...prevInbound.config.mail,
    inbound: { address: 'wiki@example.invalid', authserv_id: 'mx.example.invalid', imap_host: 'imap.example.invalid', imap_port: 0, imap_security: 'tls',
      imap_username: 'wiki', imap_password: '', imap_folder: '', delete_processed: false, skip_verify: false } } });
  try {
    await page.goto(`${BASE}/app/profile`);
    await idle();
    const actFor = page.getByRole('checkbox', { name: /(may act for me by e-mail|darf per e-mail für mich handeln)$/i });
    assert.equal(await actFor.isChecked(), false, 'off until the person switches it on');
    await page.getByText(/wiki\+example\.hello\+\{page\}@example\.invalid/).waitFor();
    await a11y('e-mail to extensions in the profile');
    // wait for the answer of the save itself: a toast of an earlier save may still show
    await Promise.all([page.waitForResponse((r) => new URL(r.url()).pathname.startsWith('/api/v1/me/acting/') && r.request().method() === 'PUT' && r.ok()), actFor.check()]);
    assert.equal((await call('GET', '/api/v1/me/acting')).plugins.find((x) => x.way === 'mail').act, true);
    await Promise.all([page.waitForResponse((r) => new URL(r.url()).pathname.startsWith('/api/v1/me/acting/') && r.request().method() === 'PUT' && r.ok()), actFor.uncheck()]);
    // the chat of the plugin: reading and searching for oneself, off until switched on
    const actInChat = page.getByRole('checkbox', { name: /(may act for me in a chat|darf im chat für mich handeln)/i });
    assert.equal(await actInChat.isChecked(), false);
    await Promise.all([page.waitForResponse((r) => new URL(r.url()).pathname.startsWith('/api/v1/me/acting/') && r.request().method() === 'PUT' && r.ok()), actInChat.check()]);
    assert.equal((await call('GET', '/api/v1/me/acting')).plugins.find((x) => x.way === 'chat').act, true);
    await Promise.all([page.waitForResponse((r) => new URL(r.url()).pathname.startsWith('/api/v1/me/acting/') && r.request().method() === 'PUT' && r.ok()), actInChat.uncheck()]);
  } finally {
    await call('PUT', '/api/v1/admin/settings', { mail: prevInbound.config.mail });
  }
  await page.goto(`${BASE}/app/admin/plugins`);
  await idle();

  // the jobs of the plugin: schedule, a run by hand and its summary in the history
  const jobsBox = page.locator('section', { has: page.getByRole('heading', { name: /^(jobs of|aufgaben von) example\.hello$/i }) });
  await jobsBox.getByText(/only by its schedule|nur nach ihrem zeitplan/i).waitFor();
  await jobsBox.getByRole('button', { name: /^(run now: the job greet|jetzt ausführen: die aufgabe greet)$/i }).click();
  await page.locator('.ew-toasts', { hasText: /greet/ }).waitFor();
  for (let i = 0; i < 50; i++) {
    const jobs = await call('GET', '/api/v1/admin/plugins/sdk/example.hello/jobs');
    if (jobs.find((j) => j.name === 'greet')?.runs.some((r) => r.manual && r.ok)) break;
    await page.waitForTimeout(200);
  }
  await page.reload();
  await idle();
  const greetRuns = page.getByRole('table', { name: /^(latest runs of|letzte läufe von) greet$/i });
  await greetRuns.getByRole('cell', { name: /^greeted, started by admin$/ }).waitFor();
  await a11y('jobs of an SDK plugin');

  // connections to other services: the administration sets up the client of
  // each OAuth 2.0 connection (the secret is never shown again) and the
  // wiki's own connections; a person connects in the profile. The example
  // plugin's service is not running here: the sign-in stops at its address.
  const conns = page.locator('section', { has: page.getByRole('heading', { name: /^(connections of|verbindungen von) example\.hello$/i }) });
  for (const [en, de] of [['Sign-in service (example)', 'Anmeldedienst (Beispiel)'], ['Sign-in service of the wiki (example)', 'Anmeldedienst des Wikis (Beispiel)']]) {
    await conns.getByRole('button', { name: new RegExp(`^(set up the client of ${en.replace(/[()]/g, '\\$&')}|client von ${de.replace(/[()]/g, '\\$&')} einrichten)$`, 'i') }).click();
    const dlg = page.getByRole('dialog');
    await dlg.getByLabel(/^(client id|client-id)$/i).fill('wiki');
    await dlg.getByLabel(/^(client secret|client-secret)$/i).fill(`secret-${run}`);
    if (en === 'Sign-in service (example)') await a11y('client of a connection', page);
    await dlg.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-toasts', { hasText: /(client of|client von)/i }).last().waitFor();
  }
  await conns.getByText(/^(client|client): wiki$/i).first().waitFor();
  assert.ok(!(await page.content()).includes(`secret-${run}`), 'the client secret is never shown');
  // the wiki's key: entered, connected, removed
  await conns.getByRole('button', { name: /^(enter the key for key of a service of the wiki \(example\)|schlüssel für schlüssel eines dienstes des wikis \(beispiel\) eingeben)$/i }).click();
  await page.getByRole('dialog').getByLabel(/^(key|schlüssel)$/i).fill(`wiki-key-${run}`);
  await page.getByRole('dialog').getByRole('button', { name: /^(save|speichern)$/i }).click();
  await conns.getByRole('button', { name: /^(disconnect key of a service of the wiki \(example\)|schlüssel eines dienstes des wikis \(beispiel\) trennen)$/i }).click();
  await page.getByRole('dialog').getByRole('button', { name: /^(disconnect|trennen)$/i }).click();
  await page.locator('.ew-toasts', { hasText: /(is disconnected|ist getrennt)/i }).last().waitFor();
  await a11y('connections of an SDK plugin', page);
  // the wiki's sign-in: the page to agree on (the service is not there; stop at its address)
  await page.route('http://localhost:8180/**', (r) => r.fulfill({ status: 200, contentType: 'text/plain', body: 'service' }));
  await conns.getByRole('button', { name: /^(connect|verbinden)? ?(sign-in service of the wiki|anmeldedienst des wikis) \((example|beispiel)\)( verbinden)?$/i }).click();
  await page.getByRole('heading', { level: 1, name: /^(connect a service|einen dienst verbinden)$/i }).waitFor();
  await page.getByText(/for the whole wiki|für das ganze wiki/i).waitFor();
  await a11y('agreeing to connect a service', page);
  const leaving = page.waitForURL((u) => u.host === 'localhost:8180');
  await page.getByRole('button', { name: /^((connect|verbinden)? ?(sign-in service of the wiki|anmeldedienst des wikis) \((example|beispiel)\)( verbinden)?)$/i }).click();
  await leaving;
  const sent = new URL(page.url());
  assert.equal(sent.searchParams.get('code_challenge_method'), 'S256');
  assert.equal(sent.searchParams.get('client_id'), 'wiki');
  // a person: a key in the profile, and the start of a sign-in
  await page.goto(BASE + '/app/profile');
  const mine = page.getByRole('region', { name: /^(connected services|verbundene dienste)$/i });
  await mine.getByRole('button', { name: /^(enter the key for key of a service \(example\)|schlüssel für schlüssel eines dienstes \(beispiel\) eingeben)$/i }).click();
  await page.getByRole('dialog').getByLabel(/^(key|schlüssel)$/i).fill(`my-key-${run}`);
  await page.getByRole('dialog').getByRole('button', { name: /^(save|speichern)$/i }).click();
  await mine.getByText(/^(connected since|verbunden seit)/i).first().waitFor();
  // the service of the key has a calendar: the events one is registered
  // for are written into it once chosen
  const calBox = mine.getByRole('checkbox', { name: /^(write my events into this calendar|meine termine in diesen kalender schreiben): (calendar of the example service|kalender des beispieldienstes)$/i });
  assert.equal(await calBox.isChecked(), false, 'no calendar until one is chosen');
  await calBox.check();
  await page.locator('.ew-toasts', { hasText: /saved|gespeichert/i }).last().waitFor();
  assert.equal((await call('GET', '/api/v1/me/calendar')).calendars.find((c) => c.provider === 'service-key').chosen, true);
  // unticked: no calendar any more; ticked again for what follows. The
  // state is read back until it is saved: a toast from before may still be
  // shown, so a toast proves nothing here
  const chosen = async () => (await call('GET', '/api/v1/me/calendar')).calendars.find((c) => c.provider === 'service-key').chosen;
  const savedAs = async (want) => {
    for (let i = 0; i < 50 && (await chosen()) !== want; i++) await page.waitForTimeout(100);
    return chosen();
  };
  await calBox.uncheck();
  assert.equal(await savedAs(false), false, 'unticked, no calendar is chosen');
  assert.equal((await call('GET', '/api/v1/me/calendar')).calendars.some((c) => c.chosen), false, 'unticked, no calendar is chosen');
  await calBox.check();
  assert.equal(await savedAs(true), true, 'ticked again, the calendar is chosen');
  // an event the example service refuses ("[fail]"): with one attempt it is
  // kept as failed for the administration, tried again, then discarded
  const evCal = await call('POST', '/api/v1/elements', { category_id: await m6Category(), type: 'content.events', title: `Calendar sync ${run}`, body: { view: 'list' } });
  const evStart = new Date(Date.now() + 3 * 86400000);
  evStart.setUTCHours(9, 0, 0, 0);
  const badEv = await call('POST', `/api/v1/x/content.events/calendars/${evCal.id}/events`, { title: `Run [fail] ${run}`, starts_at: evStart.toISOString(),
    ends_at: new Date(evStart.getTime() + 3600000).toISOString(), tz: 'UTC', registration: true });
  await call('PUT', '/api/v1/admin/limits', { values: { 'core.plugins.sdk_calendar_attempts': 1 } });
  try {
    await call('POST', `/api/v1/x/content.events/events/${badEv.id}/registrations`, { occurrence: evStart.toISOString().slice(0, 10) });
    await call('POST', '/api/v1/admin/jobs/plugin.calendar.deliver/run', {});
    await page.goto(`${BASE}/app/admin/plugins`);
    await idle();
    const calSection = page.locator('section', { has: page.getByRole('heading', { name: /^(events for the calendars of|termine für die kalender von) example\.hello$/i }) });
    await calSection.getByText(/^(failed|fehlgeschlagen)$/i).first().waitFor();
    await a11y('a failed calendar entry of an SDK plugin');
    await calSection.getByRole('button', { name: /^(try again: entry \d+|erneut versuchen: eintrag \d+)$/i }).first().click();
    await page.locator('.ew-toasts', { hasText: /(will be written again|wird erneut eingetragen)/i }).last().waitFor();
    await call('POST', '/api/v1/admin/jobs/plugin.calendar.deliver/run', {});
    await page.reload();
    await idle();
    await calSection.getByRole('button', { name: /^(discard entry \d+|eintrag \d+ verwerfen)$/i }).first().click();
    await page.getByRole('dialog').getByRole('button', { name: /^(discard|verwerfen)$/i }).click();
    await page.locator('.ew-toasts', { hasText: /(discarded|verworfen)/i }).last().waitFor();
  } finally {
    await call('PUT', '/api/v1/admin/limits', { values: { 'core.plugins.sdk_calendar_attempts': null } });
    await call('DELETE', `/api/v1/x/content.events/events/${badEv.id}/registrations?occurrence=${evStart.toISOString().slice(0, 10)}`);
  }
  await page.goto(BASE + '/app/profile');
  await idle();
  // busy times: only with the person's consent, off by default
  const shareBox = mine.getByRole('checkbox', { name: /^(others may see when i am busy|andere dürfen sehen, wann ich belegt bin)/i });
  assert.equal(await shareBox.isChecked(), false, 'busy times are not shared by default');
  await shareBox.check();
  await page.locator('.ew-toasts', { hasText: /saved|gespeichert/i }).last().waitFor();
  assert.equal((await call('GET', '/api/v1/me/calendar')).share_busy, true);
  await a11y('connected services in the profile', page);
  assert.ok(!(await page.content()).includes(`my-key-${run}`), 'the key is never shown');
  // "find a time" in the event form: the event one is registered for is busy
  // in the calendar of the example service; a proposal sets start and end
  const busyEv = await call('POST', `/api/v1/x/content.events/calendars/${evCal.id}/events`, { title: `Busy ${run}`, starts_at: evStart.toISOString(),
    ends_at: new Date(evStart.getTime() + 3600000).toISOString(), tz: 'UTC', registration: true });
  await call('POST', `/api/v1/x/content.events/events/${busyEv.id}/registrations`, { occurrence: evStart.toISOString().slice(0, 10) });
  await call('POST', '/api/v1/admin/jobs/plugin.calendar.deliver/run', {});
  const meNow = (await call('GET', '/api/v1/auth/me')).user;
  await page.goto(`${BASE}/e/${evCal.id}`);
  await idle();
  await page.getByRole('button', { name: /^(new event|neuer termin)$/i }).click();
  const evForm = page.locator('dialog[open]');
  const localDay = await page.evaluate((iso) => { const d = new Date(iso); return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`; }, evStart.toISOString());
  await evForm.getByLabel(/^(date|datum)/i).first().fill(localDay);
  await evForm.getByText(/^(find a time|zeit finden)$/i).click();
  await pickPerson(evForm, meNow.display_name || meNow.username);
  const busyAsked = page.waitForResponse((r) => r.url().endsWith('/api/v1/calendar/busy') && r.request().method() === 'POST');
  await evForm.getByRole('button', { name: /^(show busy times|belegte zeiten zeigen)$/i }).click();
  const busyAnswer = await (await busyAsked).json();
  assert.equal(busyAnswer.people.length, 1);
  assert.ok(busyAnswer.people[0].known && busyAnswer.people[0].busy.some((b) => new Date(b.start).getTime() === evStart.getTime()), JSON.stringify(busyAnswer));
  const take = evForm.getByRole('button', { name: /^(take |.* übernehmen$)/i }).first();
  await take.waitFor();
  await a11y('find a time in the event form');
  const before = await evForm.getByLabel(/^(start|beginn)$/i).first().inputValue();
  await take.click();
  assert.notEqual(await evForm.getByLabel(/^(start|beginn)$/i).first().inputValue(), '', `a proposal sets the start (was ${before})`);
  await evForm.getByRole('button', { name: /^(cancel|abbrechen)$/i }).last().click();
  await page.waitForFunction(() => !document.querySelector('dialog[open]'));
  await call('DELETE', `/api/v1/x/content.events/events/${busyEv.id}/registrations?occurrence=${evStart.toISOString().slice(0, 10)}`);
  await page.goto(BASE + '/app/profile');
  await idle();
  await mine.getByRole('button', { name: /^(disconnect key of a service \(example\)|schlüssel eines dienstes \(beispiel\) trennen)$/i }).click();
  await page.getByRole('dialog').getByRole('button', { name: /^(disconnect|trennen)$/i }).click();
  await page.locator('.ew-toasts', { hasText: /(is disconnected|ist getrennt)/i }).last().waitFor();
  assert.equal((await call('GET', '/api/v1/me/calendar')).calendars.some((c) => c.chosen), false, 'disconnecting ends the choice of the calendar');
  const leaving2 = page.waitForURL((u) => u.pathname.startsWith('/app/connect/'));
  await mine.getByRole('button', { name: /^((connect|verbinden)? ?(sign-in service|anmeldedienst) \((example|beispiel)\)( verbinden)?)$/i }).click();
  await leaving2;
  await page.getByText(/wants to work with .* for you|möchte für sie mit/i).waitFor();
  const leaving3 = page.waitForURL((u) => u.host === 'localhost:8180');
  await page.getByRole('button', { name: /^((connect|verbinden)? ?(sign-in service|anmeldedienst) \((example|beispiel)\)( verbinden)?)$/i }).click();
  await leaving3;
  await page.unroute('http://localhost:8180/**');
  // back in the wiki (the sign-in left it for the service)
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  // a link preview shown only to those allowed: the reader's browser asks
  // the wiki, which asks the plugin with the reader's own connection; the
  // administrator has none, so the block stays a link
  const lpCat = await call('POST', '/api/v1/categories', { titles: { en: `Previews ${run}` } });
  const lpURL = 'http://localhost:8180/realms/ewiki-conn/account/profile';
  const lpPage = await call('POST', '/api/v1/elements', { category_id: lpCat.id, type: 'core.html', title: `Preview ${run}`,
    body: { format: 'html', source: `<div data-macro="link-preview" data-params='{"href":"${lpURL}"}'></div>` } });
  const asked = page.waitForResponse((r) => r.url().includes('/api/v1/link-previews?') && r.status() === 200);
  await page.goto(`${BASE}/e/${lpPage.id}`);
  const lpAnswer = await (await asked).json();
  assert.equal(lpAnswer.preview, null, 'no preview without a connection');
  await page.getByRole('link', { name: lpURL }).waitFor();
  await a11y('a link preview without a connection', page);
  // a property type of the plugin (ISBN): offered with the own types,
  // checked by the plugin when saved, shown with the text it gave
  await call('POST', '/api/v1/x/core.properties/defs', { category_id: lpCat.id, key: 'isbn', type: 'example.hello.isbn', show_on_page: true, labels: { en: 'ISBN', de: 'ISBN' } });
  const book = await call('POST', '/api/v1/elements', { category_id: lpCat.id, type: 'core.html', title: `Book ${run}`,
    body: { format: 'markdown', source: '::pageproperties{show=selected keys="isbn"}\n' }, fields: { 'core.properties': { values: { isbn: '978-3-16-148410-0' } } } });
  await page.goto(`${BASE}/e/${book.id}`);
  await page.locator('.ew-content .ewprop-block').getByText('ISBN 9783161484100').waitFor();
  await a11y('a property of a type of an SDK plugin', page);
  // a command of the plugin in the "/" menu: its form, then the Markdown
  // the wiki checked, inserted in the editor; saved with the page
  await newPage('core.html', `Command ${run}`);
  const cmdEd = page.locator('.ewe-prose');
  await cmdEd.click();
  await page.keyboard.type('/gree');
  const cmdList = page.getByRole('listbox', { name: /^(blocks|bausteine)$/i });
  const cmdOption = cmdList.getByRole('option', { name: /^(greeting as text \(example plugin\)|gruß als text \(beispiel-plugin\))$/i });
  await cmdOption.waitFor();
  await a11y('a command of an extension in the suggestions', page);
  for (let i = 0; i < 10 && (await cmdOption.getAttribute('aria-selected')) !== 'true'; i++) await page.keyboard.press('ArrowDown');
  assert.equal(await cmdOption.getAttribute('aria-selected'), 'true', 'the command is chosen with the keyboard');
  await page.keyboard.press('Enter');
  const cmdDlg = page.locator('dialog[open]').last();
  await cmdDlg.getByLabel(/^(to whom|an wen)$/i).fill(`Ada ${run}`);
  await a11y('the form of a command', page);
  const ran = page.waitForResponse((r) => r.url().endsWith('/api/v1/editor/commands/example.hello/greeting') && r.status() === 200);
  await cmdDlg.getByRole('button', { name: /^(insert|einfügen)$/i }).click();
  await ran;
  await cmdEd.locator('strong', { hasText: `Hello, Ada ${run}!` }).waitFor();
  assert.equal(await cmdEd.getByText('/gree').count(), 0, 'the typed text is replaced');
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  await page.locator('.ew-content strong', { hasText: `Hello, Ada ${run}!` }).waitFor();
  // a content policy of the plugin: a warning is saved only when the
  // person confirms it, a refusal keeps the text in the editor and only an
  // administrator overrides it, with a reason
  await newPage('core.html', `Invoice ${run}`);
  await page.locator('.ewe-prose').click();
  await page.keyboard.type('Pay to DE89 3704 0044 0532 0130 00.');
  expectedStatus.add(409).add(422); // the answers of the policy
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  const warnDlg = page.getByRole('dialog', { name: /^(please check before saving|bitte vor dem speichern prüfen)$/i });
  await warnDlg.getByText(/bank account number \(IBAN\)/).waitFor();
  await a11y('a warning of a content policy', page);
  await opens('e', () => warnDlg.getByRole('button', { name: /^(save anyway|trotzdem speichern)$/i }).click(), page);
  await idle();
  await page.locator('.ew-content', { hasText: 'DE89 3704' }).waitFor();
  await newPage('core.html', `Plan ${run}`);
  await page.locator('.ewe-prose').click();
  await page.keyboard.type(`This plan is top secret ${run}.`);
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  const refDlg = page.getByRole('dialog', { name: /^(not saved|nicht gespeichert)$/i });
  await refDlg.getByText(/marked top secret/).waitFor();
  await a11y('a refusal of a content policy', page);
  await refDlg.getByRole('button', { name: /^(back to the text|zurück zum text)$/i }).click();
  await refDlg.waitFor({ state: 'detached' });
  await page.locator('.ewe-prose', { hasText: `This plan is top secret ${run}.` }).waitFor();
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  await refDlg.getByRole('button', { name: /^(override and save|überstimmen und speichern)$/i }).click();
  await refDlg.getByRole('alert').getByText(/(at least 10|mindestens 10)/i).waitFor();
  await refDlg.getByLabel(/^(reason for overriding|begründung für das überstimmen)/i).fill('Approved by the board for the e2e test.');
  await opens('e', () => refDlg.getByRole('button', { name: /^(override and save|überstimmen und speichern)$/i }).click(), page);
  await idle();
  await page.locator('.ew-content', { hasText: `top secret ${run}` }).waitFor();
  expectedStatus.clear();
  // a publish option of the plugin: ticked in the publish dialog, its
  // field filled in; the plugin gets the value with core.element.published
  await newPage('core.html', `Greeting ${run}`);
  await page.locator('.ewe-prose').click();
  await page.keyboard.type('A page with a greeting.');
  await page.getByRole('button', { name: /publish with options|veröffentlichen mit optionen/i }).click();
  const pubDlg = page.locator('dialog[open]');
  const greetBox = pubDlg.getByRole('checkbox', { name: /^(greet the readers \(example plugin\)|die lesenden grüßen \(beispiel-plugin\))/i });
  await greetBox.check();
  await pubDlg.getByLabel(/^(greeting|gruß)/i).fill(`Hello readers ${run}`);
  await a11y('a publish option of an extension', page);
  await opens('e', () => pubDlg.locator('button[type=submit]').click(), page);
  await idle();
  for (let i = 0; i < 100; i++) {
    const g = await call('GET', '/api/v1/x/example.hello/greeting');
    if (g.last_greeting === `Hello readers ${run}`) break;
    assert.ok(i < 99, 'the plugin got the greeting');
    await page.waitForTimeout(100);
  }
  // a notification channel of the plugin: switched on by the person in
  // the profile (off by default), then off again
  await page.goto(BASE + '/app/profile');
  await idle();
  const chans = page.getByRole('region', { name: /^(other channels|weitere kanäle)$/i });
  const logBox = chans.getByRole('checkbox', { name: /^(log of the example plugin|protokoll des beispiel-plugins)/i });
  assert.equal(await logBox.isChecked(), false, 'off by default');
  const switched = page.waitForResponse((r) => r.url().endsWith('/api/v1/me/notify-channels/example.hello/log') && r.status() === 204);
  await logBox.check();
  await switched;
  await a11y('channels of extensions for notifications', page);
  const off = page.waitForResponse((r) => r.url().endsWith('/api/v1/me/notify-channels/example.hello/log') && r.status() === 204);
  await logBox.uncheck();
  await off;
  // a form field of the plugin (ISBN): a line of text, checked by the
  // plugin when the form is sent; its reason is shown at the field
  const isbnForm = await call('POST', '/api/v1/elements', { category_id: lpCat.id, type: 'content.forms', title: `Book order ${run}`, body: {
    submit_label: 'Order', success_message: `Ordered ${run}!`,
    fields: [{ id: 'book', type: 'example.hello.isbn', label: 'ISBN of the book', required: true }], targets: { store: true } } });
  await page.goto(`${BASE}/e/${isbnForm.id}`);
  const isbnField = page.getByLabel(/^isbn of the book/i);
  await isbnField.waitFor();
  const shownAt = Date.now();
  await isbnField.fill('978-3-16-148410-1');
  expectedStatus.add(422); // the refused field
  await page.waitForTimeout(Math.max(0, 2500 - (Date.now() - shownAt))); // the form refuses what is sent faster than a person can
  await page.getByRole('button', { name: /^order$/i }).click();
  await page.getByText(/not a valid isbn|keine gültige isbn/i).first().waitFor();
  await a11y('a form field of an extension with its reason', page);
  await isbnField.fill('978-3-16-148410-0');
  await page.getByRole('button', { name: /^order$/i }).click();
  await page.getByRole('status').filter({ hasText: `Ordered ${run}!` }).waitFor();
  expectedStatus.clear();
  // a template of the plugin: its questions, then a project with its
  // minutes below the category, created at once
  await page.goto(`${BASE}/c/${lpCat.id}`);
  await idle();
  const tplEdit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await tplEdit.getAttribute('aria-pressed')) !== 'true') { await tplEdit.click(); await idle(); }
  await page.getByRole('button', { name: /^(from a template of an extension|aus einer vorlage einer erweiterung)$/i }).click();
  const tplDlg = page.getByRole('dialog', { name: /^(new from a template|neu aus einer vorlage)$/i });
  await tplDlg.getByLabel(/^(name of the project|name des projekts)/i).fill(`Apollo ${run}`);
  await tplDlg.getByLabel(/^(with a first minutes page|mit einer ersten protokollseite)/i).check();
  await a11y('the questions of a template of an extension', page);
  const tplMade = page.waitForResponse((r) => /\/extension-templates\/example\.hello\.project$/.test(r.url()) && r.request().method() === 'POST');
  await tplDlg.getByRole('button', { name: /^(create|anlegen)$/i }).click();
  assert.equal((await tplMade).status(), 201, 'the template made the project');
  await page.getByRole('heading', { level: 1, name: `Apollo ${run}` }).waitFor();
  await idle();
  // a step of the plugin in the workflow editor: chosen as a step of an
  // extension, its settings from its form
  await newPage('workflow.process', `Stamped ${run}`);
  await page.locator('.ewf-template:not(.ewf-add-step) select').selectOption('hr');
  await page.getByRole('button', { name: /use template|vorlage verwenden/i }).click();
  await page.waitForFunction(() => document.querySelectorAll('.ewf-step-row').length >= 4);
  await page.locator('.ewf-add-step select').selectOption('extension');
  await page.getByRole('button', { name: /^(add step|schritt hinzufügen)$/i }).click();
  const extRow = page.locator('.ewf-step-row--extension').last();
  await extRow.getByLabel(/^(step or condition|schritt oder bedingung)/i).selectOption('example.hello.stamp');
  await extRow.getByLabel(/^(stamp|stempel)$/i).fill(`Seen ${run}`);
  await a11y('a step of an extension in the workflow editor', page);
  await extRow.getByRole('button', { name: /^(delete|löschen)/i }).last().click();
  // a trigger of the plugin: chosen under Start, its settings from its
  // form; switched off here, so it starts no cases in later steps
  await page.locator('.ewf-add-trigger select').selectOption('extension');
  await page.getByRole('button', { name: /^(add trigger|auslöser hinzufügen)$/i }).click();
  const trigRow = page.locator('.ewf-trigger-row').last();
  await trigRow.getByRole('combobox', { name: /^(trigger|auslöser)(?!\s+(of|einer))/i }).selectOption('example.hello.greetings');
  await trigRow.getByLabel(/^(tag for the case data|kennzeichen für die vorgangsdaten)/i).fill(`run ${run}`);
  await trigRow.getByText(/(asks about every 1 min\.|fragt etwa alle 1 min\.)/i).waitFor();
  await a11y('a trigger of an extension in the workflow editor', page);
  await trigRow.getByLabel(/^(switched off|ausgeschaltet)$/i).check();
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  // the administration's choices for the policy
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  const polForm = page.locator('form', { has: page.getByRole('heading', { name: /^(content policies of|inhaltsrichtlinien von) example\.hello$/i }) });
  await polForm.getByRole('combobox', { name: /^(when the plugin does not answer|wenn das plugin nicht antwortet)/i }).waitFor();
  await a11y('the choices for content policies', page);
  // the policy may set the property classification where it is defined
  await polForm.getByRole('group', { name: /^(properties it may set|eigenschaften, die sie setzen darf)$/i })
    .getByRole('combobox', { name: /^classification/ }).selectOption('change');
  // saved: the policy stays on and refuses when the plugin is silent
  const polSaved = page.waitForResponse((r) => r.url().endsWith('/api/v1/admin/plugins/sdk/example.hello/policies') && r.request().method() === 'PUT');
  await polForm.getByRole('button', { name: /^(save|speichern)$/i }).click();
  assert.equal((await polSaved).status(), 200, 'the choices for the policy are saved');
  // a policy that does not answer: refused, and marked for the
  // administration until it answers again
  const silent = await page.request.post(`${BASE}/api/v1/elements`, { headers: { 'X-Requested-With': 'ewiki' },
    data: { category_id: lpCat.id, type: 'core.html', title: `Silent ${run}`, body: { format: 'markdown', source: 'example-policy-silent' } } });
  assert.equal(silent.status(), 422, 'refused while the policy does not answer');
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  await polForm.locator('.ew-notice', { hasText: /^(does not answer|antwortet nicht)/i }).waitFor();
  await a11y('a content policy that does not answer', page);
  await call('POST', '/api/v1/elements', { category_id: lpCat.id, type: 'core.html', title: `Answered ${run}`, body: { format: 'markdown', source: 'all fine' } });
  // the policy sets the property on a page with an IBAN; the person is told
  // (the property is defined for all pages only for this step)
  const clsDef = await call('POST', '/api/v1/x/core.properties/defs', { key: 'classification', type: 'text', labels: { en: 'Classification', de: 'Vertraulichkeit' } });
  await newPage('core.html', `Payslip ${run}`);
  await page.locator('.ewe-prose').click();
  await page.keyboard.type('Salary to DE89 3704 0044 0532 0130 00.');
  expectedStatus.add(409);
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  await opens('e', () => page.getByRole('dialog', { name: /^(please check before saving|bitte vor dem speichern prüfen)$/i })
    .getByRole('button', { name: /^(save anyway|trotzdem speichern)$/i }).click(), page);
  const propDlg = page.getByRole('dialog', { name: /^(properties set by a policy|eigenschaften von einer richtlinie gesetzt)$/i });
  await propDlg.getByText(/(classification|vertraulichkeit).*confidential.*(no secrets|keine geheimnisse)/i).waitFor();
  await a11y('properties set by a content policy', page);
  await propDlg.getByRole('button', { name: /^ok$/i }).click();
  expectedStatus.clear();
  await call('DELETE', `/api/v1/x/core.properties/defs/${clsDef.id}?values=delete`);
  // back to the plugins of the administration (the console below)
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  // the upload scanner of the plugin (grant files.inspect, confirmed in the
  // development mode): a file with its test marker is refused; the
  // administration's choices for when it cannot tell
  const scanForm = page.locator('form', { has: page.locator('legend', { hasText: /^(upload scanner of|upload-scanner von) example\.hello$/i }) });
  await scanForm.getByRole('checkbox', { name: /^(store files when the scanner does not answer|dateien speichern, wenn der scanner nicht antwortet)/i }).waitFor();
  await a11y('the choices for an upload scanner', page);
  const scanSaved = page.waitForResponse((r) => r.url().endsWith('/api/v1/admin/plugins/sdk/example.hello/scanner') && r.request().method() === 'PUT');
  await scanForm.getByRole('button', { name: /^(save|speichern)$/i }).click();
  assert.equal((await scanSaved).status(), 200, 'the choices for the scanner are saved');
  const refusedUpload = await page.request.post(`${BASE}/api/v1/files`, { headers: { 'X-Requested-With': 'ewiki' },
    multipart: { file: { name: `marked-${run}.txt`, mimeType: 'text/plain', buffer: Buffer.from('EXAMPLE-MALWARE-MARKER') } } });
  assert.equal(refusedUpload.status(), 422, 'the scanner refuses the marked file');
  // a preview of the plugin (thumbnails, grant files.inspect): a gzip file
  // on a page gets the picture the plugin made, after the job ran
  const gzUpload = await page.request.post(`${BASE}/api/v1/files`, { headers: { 'X-Requested-With': 'ewiki' },
    multipart: { file: { name: `archive-${run}.gz`, mimeType: 'application/gzip', buffer: gzipSync(Buffer.from(`numbat preview ${run}`)) } } });
  assert.equal(gzUpload.status(), 201, 'the gzip file is stored');
  const gzFile = await gzUpload.json();
  const gzCat = await call('POST', '/api/v1/categories', { titles: { en: `Archives ${run}` } });
  const gzPage = await call('POST', '/api/v1/elements', { category_id: gzCat.id, type: 'core.attachment', title: `Archive ${run}`,
    body: { file: { hash: gzFile.hash, name: gzFile.name } } });
  await call('POST', '/api/v1/admin/jobs/files.previews/run', {});
  await page.goto(`${BASE}/e/${gzPage.id}`);
  await page.locator('main img.ew-file-preview-img[width="256"][height="128"]').waitFor();
  await page.locator('main .ew-file-preview-by').getByText(/^(preview made by|vorschau erstellt von) /i).waitFor();
  await a11y('a preview picture of an SDK plugin', page);
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  await page.getByRole('heading', { name: /^(previews of|vorschauen von) example\.hello$/i }).waitFor();

  // the developer's console: the host checks each call like any other
  const form = page.locator('form', { has: page.getByRole('heading', { name: /example\.hello/ }) });
  const action = form.getByLabel(/^(action|aktion)$/i);
  const result = form.getByRole('status');
  await action.selectOption('example.hello.greeting');
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await result.getByText(/"hello": "admin"/).waitFor();
  await result.getByText(/"greeting": "Grüezi"/).waitFor();
  // a category permission of the plugin: checked by the host on the
  // category entered; the plugin asks the host about another permission
  const sumCat = await call('POST', '/api/v1/categories', { titles: { en: `SDK ${run}` } });
  await action.selectOption('example.hello.summary');
  await form.getByLabel(/^category/).fill(String(sumCat.id));
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await result.getByText(/"may_edit": true/).waitFor();
  await a11y('SDK plugin console with a path parameter');
  await action.selectOption('example.hello.echo');
  const body = form.getByLabel(/^(body \(json\)|inhalt \(json\))/i);
  await body.fill('{"text": "from the browser"}');
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await result.getByText(/"text": "from the browser"/).waitFor();
  // a body the schema refuses never reaches the plugin (the expected 400
  // is no error of the page)
  const logged = errors.length;
  await body.fill('{"text": ""}');
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await result.getByText(/status 400/i).waitFor();
  errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 400/.test(e)));
  // the other methods: set, add to and clear the note of the plugin
  await action.selectOption('example.hello.note.set');
  await body.fill('{"text": "a"}');
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await result.getByText(/"note": "a"/).waitFor();
  await action.selectOption('example.hello.note.append');
  await body.fill('{"text": "b"}');
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await result.getByText(/"note": "ab"/).waitFor();
  await action.selectOption('example.hello.note.clear');
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await result.getByText(/^(answer of the plugin|antwort des plugins)/i).waitFor();
  await result.getByText(/^null$/).waitFor();
  await a11y('SDK plugin console');

  // a block of the plugin in a page: offered in the editor, rendered by the
  // plugin (without a person), cleaned by the host
  const blocks = await call('GET', '/api/v1/macros');
  assert.ok(blocks.some((b) => b.name === 'example.hello.greeting' && b.plugin === 'example.hello'), 'the block of the plugin is offered');
  const greet = await call('POST', '/api/v1/elements', { category_id: sumCat.id, type: 'core.html', title: `Greeting ${run}`,
    body: { format: 'markdown', source: 'Before the block.\n\n::example.hello.greeting{to="Walrus <b>"}\n' } });
  await page.goto(`${BASE}/e/${greet.id}`);
  const shown = page.locator('main .example-hello');
  await shown.waitFor();
  assert.match(await shown.innerText(), /^(Hello|Hallo), Walrus <b>!$/);
  await a11y('a block of an SDK plugin');
  // its own dialog (place macro.editor): the plugin's form with the
  // settings of the block; the wiki checks the values and writes the block
  assert.ok(blocks.some((b) => b.name === 'example.hello.greeting' && b.editor === 'example.hello/greeting-editor'), 'the block has its own dialog');
  await page.goto(`${BASE}/e/${greet.id}/edit`);
  await idle();
  await page.locator('.ewe-macro[data-macro="example.hello.greeting"]').getByRole('button', { name: /^(edit block|baustein bearbeiten)/i }).click();
  const ownDialog = page.getByRole('dialog', { name: /^(greeting \(example plugin\)|gruß \(beispiel-plugin\))$/i });
  const toWhom = ownDialog.getByLabel(/^(to whom|an wen)/i);
  await toWhom.waitFor();
  assert.equal(await toWhom.inputValue(), 'Walrus <b>', 'the dialog gets the settings of the block');
  await a11y('the own dialog of a block of an SDK plugin');
  await toWhom.fill('the team');
  await ownDialog.getByRole('button', { name: /^(apply|übernehmen)$/i }).click();
  await ownDialog.waitFor({ state: 'detached' });
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  await page.waitForURL((u) => !u.pathname.endsWith('/edit'));
  await page.locator('main .example-hello', { hasText: /the team!$/ }).waitFor();

  // a list from a source of the plugin (the pages greeted when they were
  // published): the page keeps a placeholder; the browser asks for the
  // list, which the plugin answers with the reader's call token
  assert.ok(blocks.some((b) => b.name === 'example.hello.greetings' && b.group === 'lists'), 'the source kind of the plugin is a block');
  const listed = await call('POST', '/api/v1/elements', { category_id: sumCat.id, type: 'core.html', title: `Greeted ${run}`,
    body: { format: 'markdown', source: 'Greeted pages:\n\n::example.hello.greetings{texts=true}\n' } });
  await page.goto(`${BASE}/e/${listed.id}`);
  const fromSource = page.locator('main .ew-source-list[data-source-state="loaded"]');
  await fromSource.waitFor();
  await fromSource.getByText(`Hello readers ${run}`).first().waitFor();
  await fromSource.getByText(/^Asked for admin\.$/).first().waitFor();
  await page.locator('main [role="status"]', { hasText: /^(the list is there|die liste ist da)/i }).waitFor({ state: 'attached' });
  await a11y('a list from a source of an SDK plugin');
  // the same list through the connection of the wiki: set up on the page
  // of the connections of the wiki, then a guest sees it; the plugin
  // learns no reader
  await call('PUT', '/api/v1/admin/plugins/sdk/example.hello/connections/wiki-key/key', { key: `example-key-${run}` });
  await page.goto(`${BASE}/app/admin/connections`);
  await page.getByRole('heading', { name: /^(connections of the wiki|verbindungen für das wiki)$/i, level: 1 }).waitFor();
  await page.locator('main [role="note"]').getByText(/(guests too|auch für gäste)/i).waitFor();
  await a11y('the connections of the wiki');
  const guestCat = await call('POST', '/api/v1/categories', { titles: { en: `Public lists ${run}` } });
  await call('POST', `/api/v1/categories/${guestCat.id}/acl`, { subject_type: 'guest', permissions: 1 });
  const sharedList = await call('POST', '/api/v1/elements', { category_id: guestCat.id, type: 'core.html', title: `Greeted for all ${run}`,
    body: { format: 'markdown', source: 'Greeted pages:\n\n::example.hello.greetings{texts=true connection=wiki}\n' } });
  const guestCtx = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const guestPage = await guestCtx.newPage();
  guestPage.on('pageerror', (e) => errors.push(`guest list: ${e.message}`));
  await guestPage.goto(`${BASE}/e/${sharedList.id}`);
  const forGuest = guestPage.locator('main .ew-source-list[data-source-state="loaded"]');
  await forGuest.getByText(/^Asked for the wiki\.$/).first().waitFor();
  await a11y('a list through the connection of the wiki, as a guest', guestPage);
  assert.ok((await guestCtx.cookies()).some((c) => c.name === 'ewiki_guest' && c.httpOnly), 'the guest gets a session for the list');
  await guestCtx.close();
  await call('DELETE', '/api/v1/admin/plugins/sdk/example.hello/connections/wiki-key');
  // views of the plugin (way 1): described as building blocks, drawn by
  // the wiki; a page for everyone on the dashboard, a page for the
  // administration on the plugins page; a form calls the plugin's action
  await page.goto(`${BASE}/app/dashboard`);
  await page.getByRole('heading', { name: /^(pages of extensions|seiten von erweiterungen)$/i }).waitFor();
  await page.getByRole('link', { name: /^(greetings \(example plugin\)|grüße \(beispiel-plugin\))$/i }).click();
  await page.waitForURL(/\/app\/p\/example\.hello\/greetings$/);
  const pv = page.locator('main .ew-plugin-view');
  await pv.getByRole('table', { name: /^(greetings|grüße)$/i }).waitFor();
  await a11y('a page of an SDK plugin, drawn from building blocks', page);
  const pvForm = pv.getByRole('form', { name: /^(your name for greetings|ihr name für grüße)$/i });
  await pvForm.getByLabel(/^name/i).fill(`Admin ${run}`);
  const pvSaved = page.waitForResponse((r) => r.url().endsWith('/api/v1/x/example.hello/greeting/name') && r.request().method() === 'PUT');
  await pvForm.getByRole('button', { name: /^(save|speichern)$/i }).click();
  assert.equal((await pvSaved).status(), 200, 'the form of the view calls the action of the plugin');
  await page.locator('[role="status"], .ew-toast').getByText(/^(done|erledigt)\.$/i).first().waitFor();
  await page.goto(`${BASE}/app/admin/plugins`);
  await page.getByRole('heading', { name: /^(pages of extensions for the administration|seiten von erweiterungen für die verwaltung)$/i }).waitFor();
  await page.getByRole('link', { name: /^(example plugin|beispiel-plugin)$/i }).click();
  await page.locator('main .ew-plugin-view').getByText(/^(notifications delivered|zugestellte benachrichtigungen): \d+$/i).waitFor();
  await page.goto(`${BASE}/app/admin/plugins`);
  await idle();
  // a view that draws itself (way 2): the plugin's script runs in a worker
  // inside a hidden frame (sandboxed, no network); the wiki checks each
  // tree on the server and draws it with its own components
  await page.goto(`${BASE}/app/dashboard`);
  await page.getByRole('link', { name: /^(counter \(example plugin\)|zähler \(beispiel-plugin\))$/i }).click();
  await page.waitForURL(/\/app\/p\/example\.hello\/counter$/);
  const rv = page.locator('main .ew-plugin-view');
  await rv.getByText(/^(network: blocked|netzwerk: gesperrt)$/i).waitFor();
  const rframe = rv.locator('iframe');
  assert.equal(await rframe.getAttribute('sandbox'), 'allow-scripts', 'the frame of the script is sandboxed, only scripts');
  assert.ok(await rframe.isHidden(), 'the frame of the script is not shown');
  await a11y('a page of an SDK plugin that draws itself', page);
  await rv.getByRole('button', { name: /^(count up|hochzählen)$/i }).click();
  await rv.getByText(/^(count|stand): 1$/i).waitFor();
  // a message of the page itself is no message of the frame: never drawn
  await page.evaluate(() => window.postMessage({ ch: 'ewiki-ui', type: 'render', tree: { kind: 'text', text: 'Injected' } }, '*'));
  const greeted = page.waitForResponse((r) => r.url().endsWith('/api/v1/x/example.hello/greeting') && r.request().method() === 'GET');
  await rv.getByRole('button', { name: /^(ask for a greeting|um einen gruß bitten)$/i }).click();
  assert.equal((await greeted).status(), 200, 'the script calls the action of its plugin through the wiki');
  // the greeting of the plugin: the name set for greetings above
  await rv.getByRole('note').getByText(new RegExp(`^Admin ${run}$`)).waitFor();
  assert.equal(await rv.getByText('Injected').count(), 0, 'a tree from another window is not drawn');
  // a view with a canvas (way 3): the frame is shown and hidden from
  // assistive technology; the tree below it does the same as the canvas
  await page.goto(`${BASE}/app/dashboard`);
  await page.getByRole('link', { name: /^(drawing \(example plugin\)|zeichnung \(beispiel-plugin\))$/i }).click();
  await page.waitForURL(/\/app\/p\/example\.hello\/drawing$/);
  const cv = page.locator('main .ew-plugin-view');
  await cv.getByText(/^(bars|balken): 3$/i).waitFor();
  // a picture of the package, fetched by the wiki for the worker (it has
  // no network) and drawn on the canvas
  await cv.getByText(/^(picture|bild): 32 × 32$/i).waitFor();
  const cframe = cv.locator('iframe.ew-pv-canvas');
  assert.equal(await cframe.getAttribute('sandbox'), 'allow-scripts', 'the frame of the canvas is sandboxed, only scripts');
  assert.equal(await cframe.getAttribute('aria-hidden'), 'true', 'the canvas is not read out; its tree is');
  assert.ok(await cframe.isVisible(), 'the frame of the canvas is shown');
  await a11y('a page of an SDK plugin with a canvas', page);
  await cv.getByRole('button', { name: /^(add a bar|einen balken hinzufügen)$/i }).click();
  await cv.getByText(/^(bars|balken): 4$/i).waitFor();
  await cframe.click();
  await cv.getByText(/^(bars|balken): 5$/i).waitFor();
  // a picture of the media library (grant media.read), as the person may
  // download it, chosen by its number in the tree of the view
  const libCat = (await call('POST', '/api/v1/categories', { titles: { en: `Canvas pictures ${run}` } })).id;
  const libPic = await page.evaluate(async ([c, b64]) => {
    const fd = new FormData();
    fd.append('meta', JSON.stringify({ category_id: c, title: 'Dot' }));
    fd.append('file', new File([Uint8Array.from(atob(b64), (x) => x.charCodeAt(0))], 'dot.png', { type: 'image/png' }));
    const r = await __e2eFetch('/api/v1/media', { method: 'POST', body: fd, headers: { 'X-Requested-With': 'ewiki' } });
    return (await r.json()).id;
  }, [libCat, 'iVBORw0KGgoAAAANSUhEUgAAAAgAAAAGCAIAAABxZ0isAAAAXUlEQVR4nAXBMQEAMAgEsVfCjIiKYK6SV3IzIiqCGUVNJBHiiCssEE+skJJITnITJyQv2UQqojjFLVxQvGILyYQ55hobzDNrpCaa09zGDc1rtpGGGM5wBw8Mb9jhA/3OQpEMoO8GAAAAAElFTkSuQmCC']);
  await cv.getByLabel(/^(number of the file|nummer der datei)/i).fill(String(libPic));
  await cv.getByRole('button', { name: /^(draw|zeichnen)$/i }).click();
  await cv.getByText(/^(picture of the library|bild der bibliothek): 8 × 6$/i).waitFor();
  // tiles of the plugin (grants ui.slot:dashboard.tile and
  // ui.slot:admin.dashboard.tile confirmed): on the dashboard, placed like
  // every tile, and on the overview of the administration
  await page.goto(`${BASE}/app/dashboard`);
  const ptile = page.locator('.ew-dashboard .ew-tile', { has: page.getByRole('heading', { level: 2, name: /^(greetings \(example plugin\)|grüße \(beispiel-plugin\))$/i }) });
  await ptile.getByText(/^(greetings so far|grüße bisher): \d+$/i).waitFor();
  await a11y('a tile of an SDK plugin on the dashboard', page);
  await page.goto(`${BASE}/app/admin/overview`);
  await page.locator('.ew-overview').getByText(/^(notifications delivered|zugestellte benachrichtigungen): \d+$/i).waitFor();
  // beside content (grants ui.slot:element.panel, element.action and
  // space.sidebar): a panel of the page and of its space, and a menu entry
  // that opens the view in a dialog
  await page.goto(`${BASE}/e/${listed.id}`);
  const ppanel = page.locator('main .ew-plugin-panel', { has: page.getByRole('heading', { name: /^(greeting of the example plugin|gruß des beispiel-plugins)$/i }) });
  await ppanel.getByText(new RegExp(`^(hello, page|hallo, seite) ${listed.id}!$`, 'i')).waitFor();
  await page.locator('main .ew-plugin-panel').getByText(/^(hello, space|hallo, bereich) \d+!$/i).waitFor();
  await a11y('panels of an SDK plugin beside a page', page);
  await page.getByRole('button', { name: /^(greet this page|diese seite grüßen)$/i }).click();
  const pdlg = page.locator('dialog[open]');
  await pdlg.getByText(new RegExp(`^(hello, page|hallo, seite) ${listed.id}!$`, 'i')).waitFor();
  await a11y('a menu entry of an SDK plugin in a dialog', page);
  await page.keyboard.press('Escape');
  await pdlg.waitFor({ state: 'detached' });
  // a live block (grant ui.slot:macro.island): its HTML for everyone, then
  // its view, with the settings the wiki reads from the page
  const live = await call('POST', '/api/v1/elements', { category_id: sumCat.id, type: 'core.html', title: `Live ${run}`,
    body: { format: 'markdown', source: `Live:\n\n::example.hello.live-greeting{to="Team ${run}"}\n` } });
  await page.goto(`${BASE}/e/${live.id}`);
  const island = page.locator('main .ew-island');
  await island.getByText(`Hello, Team ${run}! (live)`).waitFor();
  assert.ok(await island.getByText(`Hello, Team ${run}!`, { exact: true }).isHidden(), 'the HTML of the block gives way to its view');
  await a11y('a live block of an SDK plugin', page);
  const greetedBack = page.waitForResponse((r) => r.url().endsWith('/api/v1/x/example.hello/greeting') && r.request().method() === 'GET');
  await island.getByRole('button', { name: /^(greet back|zurückgrüßen)$/i }).click();
  assert.equal((await greetedBack).status(), 200, 'the button of the live block calls the action of its plugin');
  // a public form of the plugin (public_forms): the wiki draws it and the
  // application sends it, guests too; then the confirmation page behind
  // the link of the wish, which changes something only with its button
  // below the category of the summary: a space more would push others out of
  // the list of spaces later in the run
  const wishCat = await call('POST', '/api/v1/categories', { titles: { en: `Wishes ${run}` }, parent_id: sumCat.id });
  await call('POST', `/api/v1/categories/${wishCat.id}/acl`, { subject_type: 'guest', permissions: 1 });
  const wishPage = await call('POST', '/api/v1/elements', { category_id: wishCat.id, type: 'core.html', title: `Wish box ${run}`,
    body: { format: 'markdown', source: 'Wishes:\n\n::example.hello.wish{box="e2e"}\n' } });
  const wishCtx = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true }); // axe is added as a script
  const wishGuest = await wishCtx.newPage();
  wishGuest.on('pageerror', (e) => errors.push(`public form: ${e.message}`));
  await wishGuest.goto(`${BASE}/e/${wishPage.id}`);
  const wishForm = wishGuest.locator('main form.ew-public-form-form');
  const wishSend = wishForm.getByRole('button', { name: /^(send wish|wunsch senden)$/i });
  // the button is enabled once the application has taken the form over
  await wishForm.locator('button[type="submit"]:not([disabled])').waitFor();
  await a11y('a public form of an SDK plugin, as a guest', wishGuest);
  // the browser checks the fields first and names what is missing
  await wishSend.click();
  await wishForm.locator('[role="status"]', { hasText: /^(please check the marked fields|bitte prüfen sie die markierten felder)/i }).waitFor();
  assert.equal(await wishForm.getByLabel(/^(your wish|ihr wunsch)/i).getAttribute('aria-invalid'), 'true', 'the empty field is marked');
  await wishForm.getByLabel(/^(your wish|ihr wunsch)/i).fill(`More light ${run}`);
  await wishForm.getByRole('checkbox', { name: /^(others may read it|andere dürfen ihn lesen)$/i }).check();
  const wishSent = wishGuest.waitForResponse((r) => r.url().endsWith('/api/v1/plugins/forms/example.hello/wish') && r.request().method() === 'POST');
  await wishSend.click();
  assert.equal((await wishSent).status(), 200, 'the public form is sent');
  await wishGuest.locator('main .ew-public-form').getByText(/^(thank you\. your wish has arrived\.|danke\. ihr wunsch ist angekommen\.)$/i).waitFor();
  await a11y('a public form of an SDK plugin after sending', wishGuest);
  const wishes = (await call('GET', '/api/v1/x/example.hello/wishes')).wishes;
  const myWish = wishes.find((w) => w.wish === `More light ${run}`);
  assert.ok(myWish && myWish.box === 'e2e' && myWish.public && !myWish.confirmed && myWish.link.includes('/app/confirm/example.hello/wish?token='), 'the wish arrived with its link');
  await wishGuest.goto(BASE + new URL(myWish.link).pathname + new URL(myWish.link).search);
  await wishGuest.getByRole('heading', { level: 1, name: /^(confirm a wish|einen wunsch bestätigen)$/i }).waitFor();
  assert.ok(!wishGuest.url().includes('token='), 'the token leaves the address bar');
  await a11y('a confirmation page of an SDK plugin', wishGuest);
  assert.ok(!(await call('GET', '/api/v1/x/example.hello/wishes')).wishes.find((w) => w.wish === `More light ${run}`).confirmed, 'opening the link changes nothing');
  const confirmed = wishGuest.waitForResponse((r) => r.url().endsWith('/api/v1/plugins/confirm/example.hello/wish') && r.request().method() === 'POST');
  await wishGuest.getByRole('button', { name: /^(confirm|bestätigen)$/i }).click();
  assert.equal((await confirmed).status(), 200, 'the confirmation is sent');
  await wishGuest.getByText(/^(the wish is confirmed\.|der wunsch ist bestätigt\.)$/i).waitFor();
  assert.ok((await call('GET', '/api/v1/x/example.hello/wishes')).wishes.find((w) => w.wish === `More light ${run}`).confirmed, 'the wish is confirmed');
  await wishCtx.close();
  // an export of the page in a format of the plugin (grant content.read):
  // asked for in the menu of the page, made in the background, then in
  // the profile for the person to download
  await page.goto(`${BASE}/e/${live.id}`);
  await page.getByRole('button', { name: /^(export|exportieren)$/i }).click();
  const exDlg = page.locator('dialog[open]');
  await exDlg.getByLabel(/^format/i).waitFor();
  await a11y('exporting a page in a format of an SDK plugin', page);
  const exAsked = page.waitForResponse((r) => r.url().endsWith('/api/v1/exports') && r.request().method() === 'POST');
  await exDlg.getByRole('button', { name: /^(export|exportieren)$/i }).click();
  assert.equal((await exAsked).status(), 202, 'the export is asked for');
  await exDlg.waitFor({ state: 'detached' });
  await call('POST', '/api/v1/admin/jobs/plugin.exports/run', {});
  await page.goto(`${BASE}/app/profile`);
  const exLink = page.locator('#ew-exports').getByRole('link', { name: /^(download|pages\.txt herunterladen)/i }).first();
  await exLink.waitFor();
  await a11y('exports in the profile', page);
  const exDl = page.waitForEvent('download');
  await exLink.click();
  const exText = readFileSync(await (await exDl).path(), 'utf8');
  assert.ok(exText.includes(`# Live ${run}`), 'the export holds the page');
  // kept for the reader (chosen by the administration per plugin): the
  // kept list is shown at once with its date, then read again
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  const keepForm = page.locator('form', { has: page.locator('legend', { hasText: /^(lists from the sources of|listen aus den quellen von) example\.hello$/i }) });
  await keepForm.getByRole('checkbox', { name: /^(keep the lists for their readers|listen für ihre lesenden aufbewahren)/i }).check();
  await keepForm.getByLabel(/^(keep for minutes|aufbewahren für minuten)/i).fill('0');
  await a11y('keeping lists from sources', page);
  const keepSaved = page.waitForResponse((r) => r.url().endsWith('/api/v1/admin/plugins/sdk/example.hello/source-keep') && r.request().method() === 'PUT');
  await keepForm.getByRole('button', { name: /^(save|speichern)$/i }).click();
  assert.equal((await keepSaved).status(), 200, 'keeping lists is saved');
  await page.goto(`${BASE}/e/${listed.id}`);
  await page.locator('main .ew-source-list[data-source-state="loaded"]').waitFor();
  const reread = page.waitForResponse((r) => r.url().includes(`/api/v1/elements/${listed.id}/macro/`) && r.url().includes('fresh=1'));
  await page.goto(`${BASE}/e/${listed.id}`);
  assert.equal((await reread).status(), 200, 'the kept list is read again');
  await page.locator('main [role="status"]', { hasText: /^(the list is updated|die liste ist aktualisiert)/i }).waitFor({ state: 'attached' });
  await page.locator('main .ew-source-list[data-source-state="loaded"]').getByText(`Hello readers ${run}`).first().waitFor();

  // an element type of the plugin: the editor of core.html with a form of
  // the fields from the schema below it; the plugin checks the card and
  // renders it when it is saved, the page shows what was stored
  const types = (await call('GET', '/api/v1/site')).element_types ?? [];
  assert.ok(types.some((x) => x.id === 'example.hello.card' && x.extends === 'core.html'), 'the element type of the plugin is offered');
  const card = await call('POST', '/api/v1/elements', { category_id: sumCat.id, type: 'example.hello.card', title: `Card ${run}`,
    body: { format: 'markdown', source: 'Dear friends,', fields: { to: 'Ann' } } });
  await page.goto(`${BASE}/e/${card.id}/edit`);
  await idle();
  const fields = page.getByRole('group', { name: /grußkarte|greeting card/i });
  await fields.waitFor();
  await a11y('the fields of an element type of an SDK plugin');
  // refused by the plugin's own rule (the 400 is expected here)
  const loggedCard = errors.length;
  await fields.getByLabel(/^(to whom|an wen)/i).fill('nobody');
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  await page.locator('.ew-form-alert', { hasText: /somebody to greet/ }).waitFor();
  errors.splice(loggedCard, errors.length - loggedCard, ...errors.slice(loggedCard).filter((e) => !/status of 400/.test(e)));
  await fields.getByLabel(/^(to whom|an wen)/i).fill('Quokka');
  await fields.getByLabel(/^(mood|stimmung)/i).selectOption('happy');
  await fields.getByLabel(/^(stars|sterne)/i).fill('4');
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  await page.waitForURL((u) => !u.pathname.endsWith('/edit'));
  const shownCard = page.locator('main .example-hello-card');
  await shownCard.waitFor();
  assert.match(await shownCard.innerText(), /Quokka/);
  assert.match(await shownCard.innerText(), /★★★★/);
  await a11y('an element of an SDK type');
  // the card is an instance: its permissions of the plugin are given on it
  // (the rights of a page are in the edit mode of its view)
  await page.goto(`${BASE}/e/${card.id}`);
  await idle();
  const cardEdit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  const wasEditing = (await cardEdit.getAttribute('aria-pressed')) === 'true';
  if (!wasEditing) { await cardEdit.click(); await idle(); }
  await page.getByRole('button', { name: /^(rights|rechte)$/i }).click();
  const cardRights = page.getByRole('dialog', { name: /^(rights of|rechte von)/i });
  await cardRights.getByRole('tab', { name: /^(additional permissions|zusätzliche rechte)$/i }).click();
  await cardRights.getByText(/^(sign a greeting card|eine grußkarte unterschreiben)$/i).first().waitFor();
  await a11y('the permissions of an instance of an SDK type');
  await page.keyboard.press('Escape');
  await cardRights.waitFor({ state: 'detached' });
  // leave the edit mode as it was for the next tests (it is kept per person)
  if (!wasEditing) { await cardEdit.click(); await idle(); }
});

test('package of an SDK plugin: the wiki reads it as when installing, without installing it', async () => {
  // tests/fixtures/example.inspect.ewp: made with "ewiki-plugin pack" from a
  // manifest of example.inspect (grant audit.write) and a program for linux-amd64
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  const panel = page.locator('section', { has: page.getByRole('heading', { name: /^(check the package of an sdk plugin|paket eines sdk-plugins prüfen)$/i }) });
  await panel.getByLabel(/^(package|paket) \(\.ewp\)/i).setInputFiles(new URL('./fixtures/example.inspect.ewp', import.meta.url).pathname);
  await panel.getByRole('button', { name: /^(check package|paket prüfen)$/i }).click();
  const result = panel.getByRole('status');
  await result.getByRole('heading', { name: /inspect example 1\.0\.0|prüfbeispiel 1\.0\.0/i }).waitFor();
  await result.getByText(/(not signed|nicht signiert)/i).waitFor();
  await result.getByText('audit.write').waitFor();
  await result.getByRole('cell', { name: 'bin/linux-amd64/example.inspect' }).waitFor();
  await a11y('SDK plugin package');
  // a package signed with a key this wiki does not trust (the fixture's key
  // was thrown away after signing): refused with the reason, never shown as fine
  const logged = errors.length;
  await panel.getByLabel(/^(package|paket) \(\.ewp\)/i).setInputFiles(new URL('./fixtures/example.inspect.signed.ewp', import.meta.url).pathname);
  await panel.getByRole('button', { name: /^(check package|paket prüfen)$/i }).click();
  await result.locator('.ew-form-alert', { hasText: /does not trust/ }).waitFor();
  // something that is no package: refused, nothing shown as a package
  await panel.getByLabel(/^(package|paket) \(\.ewp\)/i).setInputFiles({ name: 'notes.ewp', mimeType: 'application/octet-stream', buffer: Buffer.from('not a package') });
  await panel.getByRole('button', { name: /^(check package|paket prüfen)$/i }).click();
  // the refusal of this package, not the one of the signed package before
  await result.locator('.ew-form-alert', { hasNotText: /does not trust/ }).waitFor();
  errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 400/.test(e)));
});

test('keys for plugin packages: an instance administrator trusts a key through a request and removes it', async () => {
  // an instance administrator (administrator role of the main site) with a
  // passkey in a browser of their own: the request is confirmed with a signature
  const pw = 'Pkg-Keys-Passw0rd-1!x';
  const u = await call('POST', '/api/v1/admin/users', { username: `pkgkeys${run}`, password: pw, display_name: `Package keys ${run}` });
  const role = await call('POST', '/api/v1/admin/roles', { name: `Instance ${run}`, is_admin: true, permissions: [] });
  await call('PUT', `/api/v1/admin/users/${u.id}`, { roles: [role.id] });
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  try {
    const p = await ctx.newPage();
    p.on('pageerror', (e) => errors.push(`pkgkeys: ${e.message}`));
    const cdp = await ctx.newCDPSession(p);
    await cdp.send('WebAuthn.enable');
    await cdp.send('WebAuthn.addVirtualAuthenticator', { options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } });
    await p.goto(BASE + '/app/login');
    await p.getByLabel(/user ?name|benutzername/i).fill(`pkgkeys${run}`);
    await p.getByLabel(/^(password|passwort)/i).fill(pw);
    await p.keyboard.press('Enter');
    await p.waitForURL((url) => !url.pathname.startsWith('/app/login'));
    await p.goto(BASE + '/app/profile');
    await p.getByRole('button', { name: /^(add security key|sicherheitsschlüssel hinzufügen)$/i }).click();
    const kd = p.locator('dialog[open]');
    await kd.getByLabel(/^name/i).fill('Virtual');
    await kd.locator('button[type=submit]').click();
    await kd.waitFor({ state: 'detached' });
    // tests/fixtures/example.package-key.pub: made with "ewiki-plugin keygen",
    // the secret part thrown away
    const pub = readFileSync(new URL('./fixtures/example.package-key.pub', import.meta.url), 'utf8').trim();
    await p.goto(BASE + '/app/admin/plugins');
    await p.waitForLoadState('networkidle');
    const keys = p.locator('section', { has: p.getByRole('heading', { name: /^(keys for plugin packages|schlüssel für plugin-pakete)$/i }) });
    await keys.getByText(/^(no keys of the organization yet|noch keine schlüssel der organisation)/i).waitFor();
    await keys.getByRole('button', { name: /^(trust a key|schlüssel vertrauen)$/i }).click();
    const dlg = p.locator('dialog[open]');
    await dlg.getByLabel(/^name/i).fill(`Build team ${run}`);
    await dlg.getByLabel(/^(public key|öffentlicher schlüssel)/i).fill(pub);
    await a11y('trust a key for plugin packages', p);
    await dlg.locator('button[type=submit]').click();
    await p.locator('.ew-toast', { hasText: /^(done|erledigt)\.?$/i }).first().waitFor();
    await p.goto(BASE + '/app/admin/plugins');
    await p.waitForLoadState('networkidle');
    await keys.getByRole('row', { name: new RegExp(`Build team ${run}`) }).waitFor();
    await a11y('keys for plugin packages', p);
    const listed = await call('GET', '/api/v1/admin/plugins/sdk/keys');
    assert.equal(listed.keys.length, 1, JSON.stringify(listed));
    await keys.getByRole('button', { name: new RegExp(`^(remove the key|entfernen: schlüssel) Build team ${run}`, 'i') }).click();
    await p.locator('dialog[open]').getByRole('button', { name: /^(remove|entfernen)$/i }).click();
    await p.locator('.ew-toast', { hasText: /^(done|erledigt)\.?$/i }).first().waitFor();
    assert.equal((await call('GET', '/api/v1/admin/plugins/sdk/keys')).keys.length, 0);
    // removing the key reloads the panels: wait until they show it gone,
    // so the alert below is not drawn into a panel about to be replaced
    // (failed in CI)
    await keys.getByRole('row', { name: new RegExp(`Build team ${run}`) }).waitFor({ state: 'detached' });
    await p.waitForFunction(() => !document.querySelector('main[aria-busy="true"]'));

    // the revocation list of the project: none yet; a list not signed by
    // the project is refused with the reason
    const rev = p.locator('section', { has: p.getByRole('heading', { name: /^(revocation list of the project|sperrliste des projekts)$/i }) });
    await rev.getByText(/^(the wiki has no revocation list yet|das wiki hat noch keine sperrliste)/i).waitFor();
    await rev.getByLabel(/^(revocation list \(json file\)|sperrliste \(json-datei\))/i).setInputFiles({ name: 'revocations.json', mimeType: 'application/json',
      buffer: Buffer.from(JSON.stringify({ format: 'ewiki-plugin-revocations-v1', serial: 1, issued: '2026-12-09T00:00:00Z', by: '', entries: [] })) });
    await rev.getByRole('button', { name: /^(take the list|liste übernehmen)$/i }).click();
    await rev.locator('.ew-form-alert').getByText(/not signed with a key of the project|schlüssel des projekts/i).waitFor();
    await a11y('revocation list of the project', p);
    assert.equal((await call('GET', '/api/v1/admin/plugins/sdk/revocations')).serial, 0);
  } finally {
    await ctx.close();
  }
});

test('packages for installation: hand in a package, it waits, refuse it with a reason', async () => {
  // the wiki of the browser tests allows unsigned packages (tests/plugins/sdk-dev.sh)
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  const panel = page.locator('section', { has: page.getByRole('heading', { name: /^(packages for installation|pakete zur installation)$/i }) });
  await panel.getByLabel(/^(package to hand in|einzureichendes paket)/i).setInputFiles(new URL('./fixtures/example.inspect.ewp', import.meta.url).pathname);
  await panel.getByRole('button', { name: /^(hand in|einreichen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /example\.inspect 1\.0\.0/ }).first().waitFor();
  await idle();
  const row = panel.getByRole('row', { name: /example\.inspect 1\.0\.0/ });
  await row.getByText(/^(waiting for a decision|wartet auf entscheidung)$/i).waitFor();
  await row.getByText(/^(unsigned|unsigniert)$/i).waitFor();
  await a11y('packages for installation');
  const listed = await call('GET', '/api/v1/admin/plugins/sdk/packages');
  assert.equal(listed.packages[0].state, 'pending', JSON.stringify(listed));
  await row.getByRole('button', { name: /^(refuse|ablehnen)/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByLabel(/^(reason|grund)/i).fill(`Not needed ${run}`);
  await dlg.locator('button[type=submit]').click();
  await dlg.waitFor({ state: 'detached' });
  await idle();
  const refusedRow = panel.getByRole('row', { name: /example\.inspect 1\.0\.0/ });
  await refusedRow.getByText(/^(refused|abgelehnt)$/i).waitFor();
  await refusedRow.getByText(`Not needed ${run}`).waitFor();
});

test('checking an SDK plugin of the development mode with its examples', async () => {
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  const section = page.locator('section', { has: page.getByRole('heading', { name: /^(check example\.hello|example\.hello prüfen)$/i }) });
  await section.getByRole('button', { name: /^(check example\.hello with its examples|example\.hello mit seinen beispielen prüfen)$/i }).click();
  await section.getByText(/(example\.hello passed the check|example\.hello hat die prüfung bestanden)/i).waitFor({ timeout: 300_000 });
  // its inbound endpoint is called only by another system: not checked with examples
  await section.getByText(/(an inbound endpoint|ein eingehender endpunkt)/i).first().waitFor();
  await a11y('the check of a plugin of the development mode');
});

test('installing an SDK plugin from a package: consent, it runs, switched off and on', async () => {
  // packed by tests/plugins/sdk-dev.sh from sdk/examples/package
  const file = process.env.EWIKI_E2E_SDK_PACKAGE;
  assert.ok(file, 'EWIKI_E2E_SDK_PACKAGE names the package of sdk/examples/package (tests/plugins/sdk-dev.sh)');
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  const panel = page.locator('section', { has: page.getByRole('heading', { name: /^(packages for installation|pakete zur installation)$/i }) });
  await panel.getByLabel(/^(package to hand in|einzureichendes paket)/i).setInputFiles(file);
  await panel.getByRole('button', { name: /^(hand in|einreichen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /example\.package 1\.0\.0/ }).first().waitFor();
  await idle();
  await panel.getByRole('button', { name: /^(install|installieren:) example\.package 1\.0\.0$/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByText(/(not signed|nicht signiert)/i).waitFor();
  await dlg.getByText(/(no grants and no network targets|keine freigaben und keine netz-ziele)/i).waitFor();
  await a11y('consent to an installation');
  // the check (plan P5e): its examples on the API and the command line,
  // against a wiki of their own
  await dlg.getByRole('button', { name: /^(check example\.package with its examples|example\.package mit seinen beispielen prüfen)$/i }).click();
  await dlg.getByText(/(example\.package passed the check|example\.package hat die prüfung bestanden)/i).waitFor({ timeout: 300_000 });
  await dlg.getByRole('table', { name: /(results of the check of example\.package|ergebnisse der prüfung von example\.package)/i }).waitFor();
  await a11y('the check of a package');
  await dlg.locator('button[type=submit]').click();
  await page.locator('.ew-toast', { hasText: /example\.package (is installed and runs|ist installiert und läuft)/i }).first().waitFor();
  await idle();
  // the plugin answers through the host
  assert.deepEqual(await call('GET', '/api/v1/x/example.package/status'), { installed: true, version: '1.0.0' });
  const row = () => panel.getByRole('row', { name: /example\.package 1\.0\.0/ }).filter({ hasText: /(active|aktiv|switched off|ausgeschaltet)/i });
  await row().getByText(/^(active|aktiv)$/i).waitFor();
  await a11y('an installed SDK plugin');
  await row().getByRole('button', { name: /^(switch off|ausschalten)/i }).click();
  await page.locator('.ew-toast', { hasText: /example\.package (is switched off|ist ausgeschaltet)/i }).first().waitFor();
  await idle();
  const logged = errors.length;
  await assert.rejects(call('GET', '/api/v1/x/example.package/status'), /: 404 /, 'switched off: its actions are gone');
  errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 404/.test(e)));
  await row().getByRole('button', { name: /^(switch on|einschalten)/i }).click();
  await page.locator('.ew-toast', { hasText: /example\.package (runs again|läuft wieder)/i }).first().waitFor();
  assert.deepEqual(await call('GET', '/api/v1/x/example.package/status'), { installed: true, version: '1.0.0' });

  // the update to 1.1.0 (plan P5d): handed in like any package, marked as
  // an update; installing it replaces 1.0.0, which is kept as the previous
  // version
  await idle();
  await panel.getByLabel(/^(package to hand in|einzureichendes paket)/i).setInputFiles(file.replace(/\.ewp$/, '-1.1.0.ewp'));
  await panel.getByRole('button', { name: /^(hand in|einreichen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /example\.package 1\.1\.0/ }).first().waitFor();
  await idle();
  await panel.getByRole('row', { name: /example\.package 1\.1\.0/ }).getByText(/(update of the installed version 1\.0\.0|update der installierten version 1\.0\.0)/i).waitFor();
  await panel.getByRole('button', { name: /^(install|installieren:) example\.package 1\.1\.0$/i }).click();
  const upd = page.locator('dialog[open]');
  await upd.getByText(/(version 1\.0\.0 is installed|version 1\.0\.0 ist installiert)/i).waitFor();
  await a11y('consent to an update');
  await upd.locator('button[type=submit]').click();
  // installing runs the check with its examples first (plan P5e): it takes a while
  await page.locator('.ew-toast', { hasText: /example\.package (is installed and runs|ist installiert und läuft)/i }).first().waitFor({ timeout: 300_000 });
  await idle();
  assert.deepEqual(await call('GET', '/api/v1/x/example.package/status'), { installed: true, version: '1.1.0' });
  await panel.getByRole('row', { name: /example\.package 1\.0\.0/ }).filter({ hasText: /(previous version|vorige version)/i }).first().waitFor();

  // and back to 1.0.0: it runs again, 1.1.0 is replaced
  await panel.getByRole('button', { name: /^(go back from example\.package to version 1\.0\.0|example\.package auf version 1\.0\.0 zurücksetzen)$/i }).click();
  const back = page.locator('dialog[open]');
  await back.getByText(/(version 1\.0\.0 runs again|version 1\.0\.0 läuft wieder)/i).waitFor();
  await a11y('going back to the previous version');
  await back.locator('button[type=submit]').click();
  await page.locator('.ew-toast', { hasText: /example\.package (runs again in version 1\.0\.0|läuft wieder in version 1\.0\.0)/i }).first().waitFor();
  await idle();
  assert.deepEqual(await call('GET', '/api/v1/x/example.package/status'), { installed: true, version: '1.0.0' });
  await panel.getByRole('row', { name: /example\.package 1\.1\.0/ }).filter({ hasText: /(replaced|ersetzt)/i }).first().waitFor();

  // 1.2.0 brings a database of its own with a migration (plan P5e): its
  // check also runs 1.0.0 on the migrated data, so going back stays possible
  await panel.getByLabel(/^(package to hand in|einzureichendes paket)/i).setInputFiles(file.replace(/\.ewp$/, '-1.2.0.ewp'));
  await panel.getByRole('button', { name: /^(hand in|einreichen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /example\.package 1\.2\.0/ }).first().waitFor();
  await idle();
  await panel.getByRole('button', { name: /^(install|installieren:) example\.package 1\.2\.0$/i }).click();
  const mig = page.locator('dialog[open]');
  await mig.getByText(/(changes stored data|ändert gespeicherte daten)/i).first().waitFor();
  await mig.getByRole('checkbox', { name: /(i confirm: this version changes stored data|ich bestätige: diese version ändert gespeicherte daten)/i }).check();
  await a11y('consent to an update that changes stored data');
  await mig.locator('button[type=submit]').click();
  await page.locator('.ew-toast', { hasText: /example\.package (is installed and runs|ist installiert und läuft)/i }).first().waitFor({ timeout: 300_000 });
  await idle();
  assert.deepEqual(await call('GET', '/api/v1/x/example.package/status'), { installed: true, version: '1.2.0' });
  const v120 = panel.getByRole('row', { name: /example\.package 1\.2\.0/ }).filter({ hasText: /(active|aktiv)/i });
  await v120.getByText(/(the check showed that version 1\.0\.0 runs with it|die prüfung hat gezeigt, dass version 1\.0\.0 damit läuft)/i).waitFor();
  await a11y('going back after proven migrations');
  await v120.getByRole('button', { name: /^(go back from example\.package to version 1\.0\.0|example\.package auf version 1\.0\.0 zurücksetzen)$/i }).click();
  await page.locator('dialog[open]').locator('button[type=submit]').click();
  await page.locator('.ew-toast', { hasText: /example\.package (runs again in version 1\.0\.0|läuft wieder in version 1\.0\.0)/i }).first().waitFor();
  await idle();
  assert.deepEqual(await call('GET', '/api/v1/x/example.package/status'), { installed: true, version: '1.0.0' });

  // removed: it stops, its data stays
  await panel.getByRole('button', { name: /^(remove example\.package 1\.0\.0|example\.package 1\.0\.0 entfernen)$/i }).click();
  const rm = page.locator('dialog[open]');
  await rm.getByText(/(its data stays|seine daten bleiben)/i).waitFor();
  await a11y('removing an SDK plugin');
  await rm.locator('button[type=submit]').click();
  await page.locator('.ew-toast', { hasText: /example\.package (is removed|ist entfernt)/i }).first().waitFor();
  await idle();
  await panel.getByRole('row', { name: /example\.package 1\.0\.0/ }).filter({ hasText: /(removed \(data kept\)|entfernt \(daten bleiben\))/i }).first().waitFor();
  const gone = errors.length;
  await assert.rejects(call('GET', '/api/v1/x/example.package/status'), /: 404 /, 'removed: its actions are gone');
  errors.splice(gone, errors.length - gone, ...errors.slice(gone).filter((e) => !/status of 404/.test(e)));

  // what it left behind: backed up, then deleted (typing its id again)
  await page.reload();
  await idle();
  const left = page.locator('section', { has: page.getByRole('heading', { name: /^(data of removed sdk plugins|daten entfernter sdk-plugins)$/i }) });
  const leftRow = left.getByRole('row', { name: /example\.package/ });
  await leftRow.waitFor();
  await a11y('data of removed SDK plugins');
  await leftRow.getByRole('button', { name: /^(delete data|daten löschen): example\.package$/i }).click();
  const delDlg = page.locator('dialog[open]');
  await delDlg.getByLabel(/^(type example\.package to confirm|zur bestätigung example\.package eingeben)/i).fill('example.package');
  await a11y('deleting the data of a removed SDK plugin');
  await delDlg.locator('button[type=submit]').click();
  // without pg_dump on the server (or one older than the database), the
  // wiki asks for a backup of the administrator's own
  const deleted = page.locator('.ew-toast', { hasText: /(the data of example\.package is deleted|die daten von example\.package sind gelöscht)/i }).first();
  const ownBackup = delDlg.getByRole('checkbox', { name: /^(i backed up the plugin's database myself|ich habe die datenbank des plugins selbst gesichert)/i });
  const before = errors.length;
  await Promise.race([deleted.waitFor(), ownBackup.waitFor()]);
  if (await ownBackup.isVisible()) {
    await ownBackup.check();
    await delDlg.locator('button[type=submit]').click();
    // the refused first attempt is expected here
    errors.splice(before, errors.length - before, ...errors.slice(before).filter((e) => !/status of (409|412|500)/.test(e)));
  }
  await deleted.waitFor();
  assert.ok(!(await call('GET', '/api/v1/admin/plugins/sdk/leftovers')).some((x) => x.plugin_id === 'example.package'), 'nothing of example.package left');
});

test('SDK plugin with a database: a note and its audit entry in one transaction, through the outbox', async () => {
  let notes;
  for (let i = 0; i < 75; i++) {
    const res = await call('GET', '/api/v1/admin/plugins/sdk');
    notes = res.plugins.find((p) => p.id === 'example.notes');
    assert.ok(notes && notes.dev && notes.database && !notes.error, `notes plugin configured: ${JSON.stringify(res)}`);
    if (notes.status?.state === 'running') break;
    await new Promise((r) => setTimeout(r, 200));
  }
  assert.equal(notes.status?.state, 'running', JSON.stringify(notes));
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  const form = page.locator('form', { has: page.getByRole('heading', { name: /example\.notes/ }) });
  await form.getByLabel(/^(action|aktion)$/i).selectOption('example.notes.add');
  await form.getByLabel(/^(body \(json\)|inhalt \(json\))/i).fill(`{"text": "Note ${run}"}`);
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await form.getByRole('status').getByText(/"id": \d+/).waitFor();
  const id = Number((await form.getByRole('status').locator('pre').textContent()).match(/"id": (\d+)/)[1]);
  // people through the host (People service), as the administrator may
  // see them: the list (administrators need no search) and one card
  await form.getByLabel(/^(action|aktion)$/i).selectOption('example.notes.people');
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await form.getByRole('status').getByText(/"handle": "admin@local"/).waitFor();
  await form.getByLabel(/^(action|aktion)$/i).selectOption('example.notes.person');
  await form.getByLabel(/^who/).fill('admin@local');
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await form.getByRole('status').getByText(/"handle": "admin@local"/).waitFor();
  await a11y('SDK plugin console with people of the host');
  // pages through the host (Content service), as the administrator may
  // see them: the pages of a category and one page
  const noteCat = await call('POST', '/api/v1/categories', { titles: { en: `Noted ${run}` } });
  const notePage = await call('POST', '/api/v1/elements', { category_id: noteCat.id, type: 'core.html', title: `About ${run}`, body: { format: 'html', source: '<p>Worth a note</p>' } });
  await form.getByLabel(/^(action|aktion)$/i).selectOption('example.notes.pages');
  await form.getByLabel(/^category/).fill(String(noteCat.id));
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await form.getByRole('status').getByText(`"title": "About ${run}"`).waitFor();
  await form.getByLabel(/^(action|aktion)$/i).selectOption('example.notes.page');
  await form.getByLabel(/^page/).fill(String(notePage.id));
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await form.getByRole('status').getByText(/Worth a note/).waitFor();
  // a page from a note (Content service, content.write): created with
  // the administrator's rights, the audit entry names the plugin
  await form.getByLabel(/^(action|aktion)$/i).selectOption('example.notes.page.add');
  await form.getByLabel(/^(body \(json\)|inhalt \(json\))/i).fill(JSON.stringify({ category: noteCat.id, title: `Made by a note ${run}`, text: 'From the plugin', key: `e2e-${run}` }));
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await form.getByRole('status').getByText(/"revision": 1/).waitFor();
  const made = Number((await form.getByRole('status').locator('pre').textContent()).match(/"id": (\d+)/)[1]);
  const madeLog = await call('GET', `/api/v1/admin/audit/search?entity_type=element&entity_id=${made}&action=element.create`);
  assert.equal(madeLog.entries[0]?.via, 'plugin:example.notes', 'the audit entry names the plugin');
  await form.getByLabel(/^(action|aktion)$/i).selectOption('example.notes.page.trash');
  await form.getByLabel(/^page/).fill(String(made));
  await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
  await form.getByRole('status').getByText(/^null$/).waitFor();
  // the audit entry arrives through the outbox, under the plugin's account
  let entry;
  for (let i = 0; i < 75 && !entry; i++) {
    const log = await call('GET', `/api/v1/admin/audit/search?action=example.notes.note.add&entity_type=note&entity_id=${id}`);
    entry = log.entries.find((e) => e.entity_id === id);
    if (!entry) await new Promise((r) => setTimeout(r, 200));
  }
  assert.ok(entry, `audit entry of note ${id}`);
  assert.equal(entry.via, 'plugin');
  assert.equal(entry.actor, 'example.notes@plugin', 'the entry acts as the plugin\'s account, never as a person');
  assert.notEqual(entry.user_id, null, 'the plugin\'s account is named');
  // the outbox in the panel: nothing waits, nothing failed, one taken over
  await page.reload();
  await idle();
  const outbox = page.locator('section', { has: page.getByRole('heading', { name: /^(outbox of|ausgang von) example\.notes$/i }) });
  await outbox.getByText(/(waiting|wartend): 0 · (failed|fehlgeschlagen): 0 · .*: [1-9]/i).waitFor();
  await a11y('SDK plugin outbox');

  // a note for someone: a notification of the plugin's kind, through the
  // outbox, from the plugin (here for the signed-in administrator)
  const me = await call('GET', '/api/v1/auth/me');
  const forMe = await call('POST', '/api/v1/x/example.notes/notes', { text: `For me ${run}`, for: [me.user.id] });
  assert.ok(forMe.id);
  let got;
  for (let i = 0; i < 75 && !got; i++) {
    const inbox = await call('GET', '/api/v1/me/inbox');
    got = (inbox.items ?? inbox.notifications ?? []).find((n) => n.kind === 'example.notes.for_you' && (n.body ?? '').includes(`For me ${run}`));
    if (!got) await new Promise((r) => setTimeout(r, 200));
  }
  assert.ok(got, 'notification of the note');

  // a notification to more people than allowed fails at once and waits
  // for an administrator: try it again (it fails again), then discard it
  const other = await call('POST', '/api/v1/admin/users', { username: `nt2${run}`.toLowerCase().slice(0, 30), password: 'Passw0rd!Passw0rd', display_name: `Notes ${run}` });
  await call('PUT', '/api/v1/admin/limits', { values: { 'core.plugins.sdk_notify_recipients': 1 } });
  try {
    await call('POST', '/api/v1/x/example.notes/notes', { text: `Too many ${run}`, for: [me.user.id, other.id] });
    let failed;
    for (let i = 0; i < 75 && !failed; i++) {
      const v = await call('GET', '/api/v1/admin/plugins/sdk/example.notes/outbox?state=failed');
      failed = v.entries.find((x) => JSON.stringify(x.body).includes(`Too many ${run}`));
      if (!failed) await new Promise((r) => setTimeout(r, 200));
    }
    assert.ok(failed, 'the entry failed');
    await page.goto(BASE + '/app/admin/plugins');
    await idle();
    const box = page.locator('section', { has: page.getByRole('heading', { name: /^(outbox of|ausgang von) example\.notes$/i }) });
    const row = box.locator('tr', { hasText: `Too many ${run}` });
    await row.getByText(/core\.plugins\.sdk_notify_recipients/).waitFor();
    await a11y('SDK plugin outbox with a failed entry');
    await row.getByRole('button', { name: /^(try again: entry |erneut versuchen: eintrag )/i }).click();
    await page.locator('.ew-toasts', { hasText: /waits again|wartet wieder/i }).waitFor();
    // still too many: it fails again and comes back to the list
    let again;
    for (let i = 0; i < 75 && !again; i++) {
      const v = await call('GET', '/api/v1/admin/plugins/sdk/example.notes/outbox?state=failed');
      again = v.entries.find((x) => x.uid === failed.uid);
      if (!again) await new Promise((r) => setTimeout(r, 200));
    }
    assert.ok(again, 'failed again');
    await page.reload();
    await idle();
    await row.getByRole('button', { name: /^(discard: entry |verwerfen: eintrag )/i }).click();
    const dlg = page.getByRole('dialog');
    await dlg.getByRole('button', { name: /^(discard|verwerfen)$/i }).click();
    await page.locator('.ew-toasts', { hasText: /was discarded|wurde verworfen/i }).waitFor();
    const left = await call('GET', '/api/v1/admin/plugins/sdk/example.notes/outbox?state=failed');
    assert.ok(!left.entries.some((x) => x.uid === failed.uid), 'discarded');
    // its content stays in the audit log
    const log = await call('GET', '/api/v1/admin/audit/search?action=plugin.outbox.discard');
    assert.ok(log.entries.some((x) => JSON.stringify(x.after).includes(`Too many ${run}`)), 'discarded entry in the audit log');
  } finally {
    await call('PUT', '/api/v1/admin/limits', { values: { 'core.plugins.sdk_notify_recipients': null } });
  }

  // e-mails to other addresses only after the administrator allowed them
  // for the plugin; saving goes into the audit log
  await assert.rejects(call('POST', '/api/v1/x/example.notes/notes', { text: `Outside ${run}`, for: [me.user.id], mail: true, mail_to: ['guest@example.org'] }),
    /: 403 /, 'other addresses before they are allowed');
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  const mailForm = page.locator('form', { has: page.getByRole('group', { name: /^(allowances for|erlaubnisse für) example\.notes$/i }) });
  const external = mailForm.getByRole('checkbox', { name: /^(also to addresses of no person of the wiki|auch an adressen, die zu keiner person im wiki gehören)$/i });
  await external.check();
  await mailForm.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toasts', { hasText: /saved|gespeichert/i }).waitFor();
  assert.equal((await call('GET', '/api/v1/admin/plugins/sdk/example.notes/options')).mail_external, true);
  await a11y('SDK plugin e-mail options');
  await call('PUT', '/api/v1/admin/plugins/sdk/example.notes/options', {});

  // list mail (the circular of notes): refused until the administrator
  // allows it; then one message per subscriber, each with the wiki's page
  // to leave the list, which works without signing in
  const smtp = await smtpFake();
  const prevMail = await call('GET', '/api/v1/admin/settings');
  await call('PUT', '/api/v1/admin/settings', { mail: { ...prevMail.config.mail, enabled: true, transport: 'smtp', from: prevMail.config.mail.from || 'wiki@example.invalid',
    smtp: { ...prevMail.config.mail.smtp, host: '127.0.0.1', port: smtp.port, security: 'none', username: '', password: '' } } });
  try {
    const reader = `reader${run}@example.invalid`.toLowerCase();
    await page.goto(BASE + '/app/admin/plugins');
    await idle();
    await form.getByLabel(/^(action|aktion)$/i).selectOption('example.notes.subscribers.add');
    await form.getByLabel(/^(body \(json\)|inhalt \(json\))/i).fill(JSON.stringify({ address: reader }));
    await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
    await form.getByRole('status').getByText(/"id": \d+/).waitFor();
    await assert.rejects(call('POST', '/api/v1/x/example.notes/circular', { text: `Refused ${run}` }), /: 403 /, 'list mail before it is allowed');
    const bulk = mailForm.getByRole('checkbox', { name: /^(list mail to subscribers|rundschreiben an abonnenten)$/i });
    await bulk.check();
    await mailForm.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-toasts', { hasText: /saved|gespeichert/i }).last().waitFor();
    assert.equal((await call('GET', '/api/v1/admin/plugins/sdk/example.notes/options')).mail_bulk, true);
    await form.getByLabel(/^(action|aktion)$/i).selectOption('example.notes.circular');
    await form.getByLabel(/^(body \(json\)|inhalt \(json\))/i).fill(JSON.stringify({ text: `Circular ${run}` }));
    await form.getByRole('button', { name: /^(call|aufrufen)$/i }).click();
    await form.getByRole('status').getByText(/"sent": [1-9]/).waitFor();
    let leave;
    for (let i = 0; i < 75 && !leave; i++) {
      await call('POST', '/api/v1/admin/jobs/mail/run', {});
      const got = smtp.mails.find((m) => m.to.includes(reader) && m.text.includes(`Circular ${run}`));
      leave = got?.text.match(/\/api\/v1\/mail\/unsubscribe\/example\.notes\/\d+\/[0-9a-f]{32}/)?.[0];
      if (!leave) await new Promise((r) => setTimeout(r, 200));
    }
    assert.ok(leave, 'the circular with its address to leave');
    // opened from the message, without signing in: the page asks first
    const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
    const p2 = await ctx2.newPage();
    p2.on('pageerror', (e) => errors.push(`unsubscribe: ${e.message}`));
    try {
      await p2.goto(BASE + leave);
      const leaveButton = p2.getByRole('button', { name: /^(unsubscribe|abbestellen)$/i });
      await leaveButton.waitFor();
      assert.ok(!p2.url().includes(leave.slice(-32)), 'the mark leaves the address bar');
      await a11y('leave list mail', p2);
      await leaveButton.click();
      await p2.getByText(/you are unsubscribed|sie haben die rundschreiben/i).waitFor();
    } finally {
      await ctx2.close();
    }
  } finally {
    await call('PUT', '/api/v1/admin/plugins/sdk/example.notes/options', {});
    await call('PUT', '/api/v1/admin/settings', { mail: prevMail.config.mail });
    smtp.close();
  }

  // events: the plugin counts changes of a page; paused, its events fail
  // and wait for an administrator, who delivers one again and discards one
  const evCat = await call('POST', '/api/v1/categories', { titles: { en: `Events ${run}` } });
  const evPage = await call('POST', '/api/v1/elements', { category_id: evCat.id, type: 'core.html', title: `Counted ${run}`, body: { format: 'html', source: '<p>One</p>' } });
  const countOf = async () => (await call('GET', `/api/v1/x/example.notes/changes/${evPage.id}`)).changes;
  for (let i = 0; i < 75 && (await countOf()) < 1; i++) await new Promise((r) => setTimeout(r, 200));
  assert.equal(await countOf(), 1, 'the creation was counted');
  await call('PUT', '/api/v1/admin/limits', { values: { 'core.plugins.event_max_attempts': 1 } });
  await call('PUT', '/api/v1/x/example.notes/changes/paused', { paused: true });
  try {
    for (const [rev, text] of [[1, 'Two'], [2, 'Three']]) {
      await call('PUT', `/api/v1/elements/${evPage.id}`, { lang: 'en', title: `Counted ${run}`, body: { format: 'html', source: `<p>${text}</p>` }, base_rev: rev });
    }
    let failed = [];
    for (let i = 0; i < 100 && failed.length < 2; i++) {
      failed = (await call('GET', '/api/v1/admin/plugins/sdk/example.notes/events?state=failed')).entries.filter((x) => x.object_id === evPage.id);
      if (failed.length < 2) await new Promise((r) => setTimeout(r, 200));
    }
    assert.equal(failed.length, 2, 'both changes failed while paused');
    await call('PUT', '/api/v1/x/example.notes/changes/paused', { paused: false });
    await call('PUT', '/api/v1/admin/limits', { values: { 'core.plugins.event_max_attempts': null } });
    await page.goto(BASE + '/app/admin/plugins');
    await idle();
    const events = page.locator('section', { has: page.getByRole('heading', { name: /^(events of|ereignisse von) example\.notes$/i }) });
    await events.getByText(/counting is paused/).first().waitFor();
    await a11y('SDK plugin events with failed ones');
    const [newer, older] = failed;
    await events.getByRole('button', { name: new RegExp(`^(try again: event|erneut versuchen: ereignis) ${older.id}$`, 'i') }).click();
    await page.locator('.ew-toasts', { hasText: /delivered again|erneut zugestellt/i }).waitFor();
    for (let i = 0; i < 75 && (await countOf()) < 2; i++) await new Promise((r) => setTimeout(r, 200));
    assert.equal(await countOf(), 2, 'the event delivered again was counted');
    await events.getByRole('button', { name: new RegExp(`^(discard: event|verwerfen: ereignis) ${newer.id}$`, 'i') }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(discard|verwerfen)$/i }).click();
    await page.locator('.ew-toasts', { hasText: /event was discarded|ereignis wurde verworfen/i }).waitFor();
    const left = await call('GET', '/api/v1/admin/plugins/sdk/example.notes/events?state=failed');
    assert.ok(!left.entries.some((x) => x.id === newer.id || x.id === older.id), 'no failed event left');
  } finally {
    await call('PUT', '/api/v1/x/example.notes/changes/paused', { paused: false });
    await call('PUT', '/api/v1/admin/limits', { values: { 'core.plugins.event_max_attempts': null } });
  }
});

test('core plugins: origin check, warning, confirmation for external sources, trusted sources', async () => {
  // runs early: entering a trusted source needs a sign-in within 15 minutes
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  const install = async (source) => {
    const form = page.locator('form', { has: page.getByRole('heading', { name: /^(install a core plugin|core-plugin installieren)$/i }) });
    await form.getByLabel(/^(source|quelle)/i).fill(source);
    await form.locator('button[type=submit]').click();
    return page.getByRole('dialog', { name: /^(install core plugin|core-plugin installieren)$/i });
  };
  // an unknown source: warning, the box must be ticked
  let dlg = await install(`https://git.example.com/e2e-${run}/kanban`);
  await dlg.waitFor();
  await dlg.getByText(/same rights as the wiki|dieselben rechte wie das wiki/i).waitFor();
  await dlg.locator('.ew-badge', { hasText: /^(external|extern)$/i }).waitFor();
  const accept = dlg.getByRole('checkbox', { name: /install this core plugin anyway|installiere dieses core-plugin trotzdem/i });
  assert.equal(await accept.isChecked(), false);
  await a11y('external core plugin warning');
  await dlg.locator('button[type=submit]').click();
  await dlg.locator('.ew-form-alert', { hasText: /checkbox|kontrollkästchen/i }).waitFor();
  await dlg.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
  await dlg.waitFor({ state: 'detached' });

  // enter the source as trusted: the same address is now the organisation's
  const panel = page.locator('section', { has: page.getByRole('heading', { name: /^(trusted sources|vertrauenswürdige quellen)$/i }) });
  await panel.getByLabel(/^(address or directory|adresse oder verzeichnis)/i).fill(`https://git.example.com/e2e-${run}`);
  await panel.getByLabel(/^(note|notiz)/i).fill('E2E team');
  await panel.getByRole('button', { name: /^(add|eintragen)$/i }).click();
  await page.locator('section code', { hasText: `https://git.example.com/e2e-${run}` }).first().waitFor();
  await idle();
  await a11y('trusted sources');
  dlg = await install(`https://git.example.com/e2e-${run}/kanban.git`);
  await dlg.waitFor();
  await dlg.locator('.ew-badge', { hasText: /^organisation$/i }).waitFor();
  assert.equal(await dlg.getByRole('checkbox').count(), 0, 'no confirmation box for a trusted source');
  await dlg.getByText(/same rights as the wiki|dieselben rechte wie das wiki/i).waitFor();
  await dlg.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
  await dlg.waitFor({ state: 'detached' });
  // a sibling address is not covered by the entry
  dlg = await install(`https://git.example.com/e2e-${run}-evil/kanban`);
  await dlg.locator('.ew-badge', { hasText: /^(external|extern)$/i }).waitFor();
  await dlg.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
  await dlg.waitFor({ state: 'detached' });

  // the origin of the installed core plugins is shown
  assert.ok(await page.locator('table .ew-badge', { hasText: /^(official|offiziell)$/i }).count() >= 1);

  // switch external sources off and on again, remove the entry
  const allow = page.getByRole('checkbox', { name: /allow core plugins from external sources|core-plugins aus externen quellen erlauben/i });
  await allow.uncheck();
  await page.locator('.ew-toasts', { hasText: /saved|gespeichert/i }).waitFor();
  dlg = null;
  const form = page.locator('form', { has: page.getByRole('heading', { name: /^(install a core plugin|core-plugin installieren)$/i }) });
  await form.getByLabel(/^(source|quelle)/i).fill('https://git.example.com/elsewhere/x');
  await form.locator('button[type=submit]').click();
  await page.locator('.ew-toasts', { hasText: /switched off|ausgeschaltet/i }).waitFor();
  assert.equal(await page.getByRole('dialog').count(), 0);
  await allow.check();
  await page.getByRole('button', { name: new RegExp(`^(remove source|quelle) https://git.example.com/e2e-${run}`, 'i') }).click();
  await page.getByRole('dialog').getByRole('button', { name: /^(remove|entfernen)$/i }).click();
  await page.locator('.ew-toasts', { hasText: /source removed|quelle entfernt/i }).waitFor();
  // removing the source re-renders the view: wait for it, or the form filled below is replaced
  await page.locator('section code', { hasText: `https://git.example.com/e2e-${run}` }).first().waitFor({ state: 'detached' });
  await idle();

  // access data for private sources: saved, never shown again, removable
  const creds = page.locator('section', { has: page.getByRole('heading', { name: /^(access data for plugin sources|zugangsdaten für plugin-quellen)$/i }) });
  const secret = `e2e-token-${run}`;
  await creds.getByLabel(/^(address \(prefix\)|adresse \(präfix\))/i).fill(`https://git.example.com/private-${run}`);
  await creds.getByLabel(/^token/i).fill(secret);
  await creds.getByRole('button', { name: /^(save access data|zugangsdaten speichern)$/i }).click();
  await page.locator('.ew-toasts', { hasText: /access data saved|zugangsdaten gespeichert/i }).waitFor();
  await creds.locator('code', { hasText: `https://git.example.com/private-${run}` }).waitFor();
  await creds.getByRole('cell', { name: 'x-access-token' }).waitFor();
  await idle();
  assert.equal(await page.content().then((html) => html.includes(secret)), false, 'the token is never shown again');
  assert.equal(await creds.getByLabel(/^token/i).inputValue(), '', 'the field is emptied after saving');
  await a11y('access data for plugin sources');
  // a reference to the environment of the server is refused
  const logged = errors.length;
  await creds.getByLabel(/^(address \(prefix\)|adresse \(präfix\))/i).fill(`https://git.example.com/env-${run}`);
  await creds.getByLabel(/^token/i).fill('${EWIKI_DATABASE_URL}');
  await creds.getByRole('button', { name: /^(save access data|zugangsdaten speichern)$/i }).click();
  await page.locator('.ew-toasts', { hasText: /config\.yaml/i }).waitFor();
  // the refusal above is expected (400): not counted as an error
  errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 400/.test(e)));
  await page.getByRole('button', { name: new RegExp(`^(remove the access data for|zugangsdaten für) https://git.example.com/private-${run}`, 'i') }).click();
  await page.getByRole('dialog').getByRole('button', { name: /^(remove|entfernen)$/i }).click();
  await page.locator('.ew-toasts', { hasText: /access data removed|zugangsdaten entfernt/i }).waitFor();
});

test('upload a PDF as file element and find its text', async () => {
  await page.goto(BASE + '/');
  await idle();
  await page.locator('.ew-tree a').first().click();
  await idle();
  await page.getByRole('link', { name: /new page|neue seite/i }).click();
  await idle();
  await page.locator('main select').first().selectOption('core.attachment');
  await idle();
  await page.getByLabel(/^(title|titel)/i).fill(`File ${run}`);
  // a tiny PDF with one line of text
  const text = `walrus${run}`;
  const stream = `BT /F1 18 Tf 72 720 Td (${text}) Tj ET`;
  const pdf = `%PDF-1.4\n1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n2 0 obj << /Type /Pages /Kids [3 0 R] /Count 1 >> endobj\n3 0 obj << /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >> endobj\n4 0 obj << /Length ${stream.length} >> stream\n${stream}\nendstream endobj\n5 0 obj << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> endobj\ntrailer << /Root 1 0 R >>\n%%EOF\n`;
  await page.locator('.ewa-editor input[type=file]').setInputFiles({ name: 'report.pdf', mimeType: 'application/pdf', buffer: Buffer.from(pdf) });
  await page.waitForFunction(() => /report\.pdf/.test(document.querySelector('.ewa-status')?.textContent ?? ''));
  await a11y('file editor');
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  assert.ok(await page.locator('iframe.ew-attachment-pdf').count() > 0, 'pdf preview shown');
  await a11y('file element');
  await page.goto(`${BASE}/app/search?q=${text}`);
  await idle();
  await page.waitForSelector('.ew-result');
});

test('two-factor setup dialog', async () => {
  await page.goto(BASE + '/app/profile');
  await idle();
  await page.getByRole('button', { name: /^(set up the authenticator app|authenticator-app einrichten)$/i }).click();
  await page.locator('dialog[open] .ew-secret').waitFor();
  assert.match(await page.locator('dialog[open] .ew-secret').innerText(), /^[A-Z2-7 ]{20,}$/);
  await a11y('authenticator app setup dialog');
  await page.keyboard.press('Escape');
});

test('administration of the sign-in factors', async () => {
  await page.goto(BASE + '/app/admin/mfa');
  await idle();
  await page.getByRole('heading', { name: /^(sign-in factors|anmeldefaktoren)$/i, level: 1 }).waitFor();
  const cfg = await call('GET', '/api/v1/admin/mfa');
  assert.ok(cfg.factors.some((f) => f.id === 'webauthn' && f.factor === 1), 'passkeys are factor 1');
  assert.ok(cfg.factors.some((f) => f.id === 'totp' && f.factor === 2), 'authenticator app is factor 2');
  await a11y('sign-in factors administration');
  // saving without changes keeps the configuration
  await page.getByRole('button', { name: /^(save|speichern)$/i }).last().click();
  await page.getByText(/^(saved\.|gespeichert\.)$/i).first().waitFor();
  assert.deepEqual(await call('GET', '/api/v1/admin/mfa'), cfg);
});

// insertBlock opens "Insert block", finds the block by its name in the
// search and opens its dialog (the dialog of the block is returned).
async function insertBlock(name) {
  await page.getByRole('button', { name: /^(insert block|baustein einfügen)$/i }).click();
  const picker = page.locator('dialog[open]').last();
  await picker.getByRole('searchbox', { name: /^(search blocks|baustein suchen)$/i }).fill(name);
  await picker.locator(`li[role=treeitem][data-block="${name}"]`).click();
  const dlg = page.locator('dialog[open]').last();
  await dlg.locator('.ewe-macro-params').waitFor();
  return dlg;
}

async function newPage(type, title) {
  await page.goto(BASE + '/');
  await idle();
  await page.locator('.ew-tree a').first().click();
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  await page.getByRole('link', { name: /new page|neue seite/i }).click();
  await idle();
  if (type !== 'core.html') {
    await page.locator('main select').first().selectOption(type);
    await idle();
  }
  await page.getByLabel(/^(title|titel)/i).fill(title);
}

test('insert macros with the macro dialog', async () => {
  await newPage('core.html', `Macros ${run}`);
  const ed = page.locator('.ewe-prose');
  await ed.click();
  await page.keyboard.type('Intro text');
  // the menu "Insert block": a search and the blocks in groups (a tree)
  await page.getByRole('button', { name: /^(insert block|baustein einfügen)$/i }).click();
  const picker = page.locator('dialog[open]');
  const tree = picker.getByRole('tree');
  await tree.waitFor();
  await a11y('block menu');
  assert.ok(await tree.getByRole('treeitem', { name: /^(text and emphasis|text und hervorhebung)$/i }).count());
  // keyboard: down into the tree, right opens a group, down to its first block
  await page.keyboard.press('ArrowDown');
  const first = tree.locator('[role=treeitem][data-group]').first();
  assert.equal(await first.getAttribute('aria-expanded'), 'false');
  await page.keyboard.press('ArrowRight');
  assert.equal(await first.getAttribute('aria-expanded'), 'true');
  await page.keyboard.press('ArrowDown');
  assert.equal(await page.evaluate(() => document.activeElement?.closest('ul[role=group]') !== null), true);
  // screen readers hear the name; the description only when the choice
  // stays a moment (not on every arrow key)
  const spoken = picker.locator('.ewe-macro-spoken');
  assert.equal(await spoken.textContent(), '');
  await page.waitForFunction(() => (document.querySelector('dialog[open] .ewe-macro-spoken')?.textContent ?? '').length > 10);
  assert.equal(await picker.locator('[aria-live]').filter({ hasText: /./ }).count() >= 1, true);
  await page.keyboard.press('ArrowLeft');
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('aria-expanded')), 'true');
  await page.keyboard.press('ArrowLeft');
  assert.equal(await first.getAttribute('aria-expanded'), 'false');
  // the search finds a block across the groups (German and English names)
  await picker.getByRole('searchbox').fill('hinweis');
  if (await picker.locator('li[data-block="panel"]:visible').count() === 0) await picker.getByRole('searchbox').fill('panel');
  await picker.locator('li[data-block="panel"]').waitFor();
  assert.equal(await picker.locator('li[data-block="toc"]:visible').count(), 0);
  await a11y('block menu with a search');
  await page.keyboard.press('Enter');
  const dialog = page.locator('dialog[open]').last();
  await dialog.locator('.ewe-macro-params').waitFor();
  assert.ok(await dialog.locator('select').first().isDisabled(), 'the chosen block stays chosen');
  assert.equal(await dialog.locator('select').first().inputValue(), 'panel');
  await dialog.locator('select').nth(1).selectOption('warning');
  await dialog.getByLabel(/^(title|titel)/i).fill('Careful');
  await a11y('macro dialog');
  await dialog.locator('button[type=submit]').click();
  await page.waitForSelector('.ewe-prose .ewe-macro[data-macro="panel"]');
  // the placeholder text of the body is selected: typing replaces it
  await page.keyboard.type('Panel body');
  // the edit button of the macro opens the dialog for this macro
  await page.locator('.ewe-macro[data-macro="panel"]').getByRole('button', { name: /^(edit block|baustein bearbeiten)/i }).click();
  assert.ok(await page.locator('dialog[open] select').first().isDisabled(), 'existing macro is edited');
  await page.locator('dialog[open]').getByLabel(/^(title|titel)/i).fill('Very careful');
  await page.locator('dialog[open] button[type=submit]').click();
  await page.locator('dialog[open]').waitFor({ state: 'detached' });
  // below the panel: insert a second macro
  await page.locator('.ewe-prose > p').first().click();
  await page.keyboard.press('Control+End');
  await insertBlock('toc');
  await page.locator('dialog[open] button[type=submit]').click();
  await page.waitForSelector('.ewe-prose .ewe-macro[data-macro="toc"]');
  // the property report with its own controls (sources, filters, columns)
  await page.keyboard.press('Control+End');
  await insertBlock('properties');
  await page.locator('dialog[open]').getByRole('button', { name: /^(add filter|filter hinzufügen)$/i }).waitFor();
  // the source builder: a building block by click
  await page.locator('dialog[open]').getByRole('button', { name: /^(add category|kategorie hinzufügen)$/i }).click();
  await page.locator('dialog[open] .ew-source-zonebox--include .ew-source').first().waitFor();
  await page.locator('dialog[open]').getByRole('button', { name: /^(add filter|filter hinzufügen)$/i }).click();
  await page.locator('dialog[open]').getByLabel(/^(condition|bedingung)$/i).first().waitFor();
  await a11y('property report macro dialog');
  await page.locator('dialog[open] button[type=submit]').click();
  await page.waitForSelector('.ewe-prose .ewe-macro[data-macro="properties"]');
  await a11y('visual editor with macros');
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  assert.ok(await page.locator('.ew-content .ew-macro-panel--warning').count() === 1, 'panel rendered');
  assert.match(await page.locator('.ew-macro-panel').innerText(), /Very careful/);
  assert.match(await page.locator('.ew-macro-panel').innerText(), /Panel body/);
  assert.ok(await page.locator('.ew-content .ew-toc, .ew-content .ew-macro--toc').count() === 1, 'toc rendered');
  await a11y('page with macros');
});

test('editor: macros with parts, pictures of blocks, preview keeps the work, leaving asks, icon names, phone menu', async () => {
  await newPage('core.html', `Parts ${run}`);
  const ed = page.locator('.ewe-prose');
  await ed.click();
  await page.keyboard.type('Intro');
  // an accordion starts with two parts; the help says how to add more
  const dialog = await insertBlock('accordion');
  assert.match(await dialog.locator('.ew-help').first().innerText(), /\+ (Part|Teil)/);
  await dialog.locator('button[type=submit]').click();
  const acc = page.locator('.ewe-macro[data-macro="accordion"]');
  await acc.waitFor();
  // the title of the first part is selected: typing replaces it
  await page.keyboard.type(`Question A${run}`);
  await acc.getByRole('button', { name: /^(add part|teil hinzufügen)$/i }).click();
  await page.keyboard.type(`Question C${run}`);
  await page.keyboard.press('Enter');
  await page.keyboard.type('Answer C');
  // the horizontal rule of the toolbar starts a new part; typing goes on below it
  await page.getByRole('button', { name: /^(horizontal line|trennlinie)$/i }).click();
  await page.keyboard.type(`Question D${run}`);
  assert.equal(await acc.locator('.ewe-macro-body > hr').count(), 3, 'four parts');
  assert.match(await acc.locator('.ewe-macro-body').innerText(), new RegExp(`Question A${run}[\\s\\S]*Question C${run}[\\s\\S]*Answer C[\\s\\S]*Question D${run}`));
  // a block without content shows how it looks
  await page.locator('.ewe-prose > p').first().click();
  await insertBlock('buttons');
  await dialog.getByLabel(/^(text of button 1|text der schaltfläche 1)/i).fill(`Go${run}`);
  await dialog.getByLabel(/^(link of button 1|link der schaltfläche 1)/i).fill('/');
  // every choice has a name, no bare values like "start"
  assert.ok(!(await dialog.locator('option').allInnerTexts()).some((x) => /^(start|center|end|row|full|stack|primary|secondary)$/.test(x)), 'named options');
  await dialog.locator('button[type=submit]').click();
  const pic = page.locator('.ewe-macro[data-macro="buttons"] .ewe-macro-picture');
  await pic.locator('a', { hasText: `Go${run}` }).waitFor();
  assert.equal(await pic.getAttribute('inert'), '', 'the picture takes no focus and no clicks');
  // the picture says it all: no settings as text in the head
  assert.equal((await page.locator('.ewe-macro[data-macro="buttons"] .ewe-macro-params').textContent()).trim(), '');
  // the mode button names the mode it switches to
  await page.getByRole('button', { name: /^(markdown mode|markdown-modus)$/i }).click();
  assert.match(await page.locator('textarea.ewe-markdown').inputValue(), new RegExp(`:::accordion[\\s\\S]*### Question A${run}[\\s\\S]*---`));
  await page.getByRole('button', { name: /^(visual mode|visueller modus)$/i }).click();
  await ed.waitFor();
  // icon buttons show their name on hover (the browser's title is not shown twice)
  const editBtn = acc.getByRole('button', { name: /^(edit block|baustein bearbeiten)$/i });
  await editBtn.hover();
  const tip = page.locator('.ew-tooltip');
  await tip.filter({ hasText: /^(edit block|baustein bearbeiten)$/i }).waitFor();
  assert.equal(await editBtn.getAttribute('title'), null);
  await page.keyboard.press('Escape');
  await tip.waitFor({ state: 'hidden' });
  await a11y('editor with parts and a picture of a block');
  // the edit mode is a switch with a name of its own (a toggle button)
  const sw = page.locator('.ew-pos--header-tools .ew-switch-btn');
  assert.equal(await sw.getAttribute('aria-pressed'), 'true');
  assert.match(await sw.evaluate((b) => b.textContent), /(Edit|Bearbeiten)/);
  // the preview keeps the changes as a draft; its links open in a new tab
  await page.getByRole('button', { name: /^(preview|vorschau)$/i }).click();
  const pv = page.locator('dialog[open] .ew-preview');
  await pv.waitFor();
  assert.match(await pv.innerText(), /saved as a draft|als Entwurf gespeichert/);
  assert.equal(await pv.locator('a', { hasText: `Go${run}` }).getAttribute('target'), '_blank');
  await page.waitForURL(/\/d\/\d+\/edit$/);
  await page.keyboard.press('Escape');
  await pv.waitFor({ state: 'detached' });
  // an answer that does not come from the wiki (a proxy, a firewall) says so, with the address
  await page.route('**/api/v1/elements/preview', (r) => r.fulfill({ status: 403, contentType: 'text/plain', body: 'forbidden' }));
  await page.getByRole('button', { name: /^(preview|vorschau)$/i }).click();
  const foreign = page.getByText(/elements\/preview/).first();
  await foreign.waitFor();
  assert.match(await foreign.innerText(), /(did not come from the wiki|kam nicht vom Wiki)[\s\S]*forbidden/);
  await page.unroute('**/api/v1/elements/preview');
  // leaving with unsaved changes asks first: keep editing, then discard
  await ed.locator('p').first().click();
  await page.keyboard.type(' more');
  const here = page.url();
  await page.locator('.ew-tree a').first().click();
  const ask = page.getByRole('alertdialog');
  await ask.waitFor();
  await a11y('question before leaving with unsaved changes');
  await ask.getByRole('button', { name: /^(keep editing|weiter bearbeiten)$/i }).click();
  await ask.waitFor({ state: 'detached' });
  assert.equal(page.url(), here);
  assert.match(await ed.innerText(), /Intro more/);
  await page.getByRole('link', { name: /^(cancel|abbrechen)$/i }).click();
  await ask.getByRole('button', { name: /^(discard changes|änderungen verwerfen)$/i }).click();
  await page.waitForURL((u) => !/\/edit$/.test(u.pathname));
  await idle();
  // the draft has the state of the preview (without " more")
  const drafts = await call('GET', '/api/v1/drafts');
  const d = (drafts.items ?? drafts).find((x) => x.title === `Parts ${run}`);
  assert.ok(d, 'draft kept');
  await call('DELETE', `/api/v1/drafts/${d.id}`);
  // phone: the page starts with its content; one button opens the menu
  // (navigation and sidebar), another one search and tools
  const size = page.viewportSize();
  try {
    await page.setViewportSize({ width: 390, height: 800 });
    await page.goto(`${BASE}/`);
    await idle();
    const drawer = page.locator('#ewc-sidebar');
    const tools = page.locator('#ewc-tools');
    assert.ok(await drawer.isHidden(), 'menu closed at first');
    assert.ok(await tools.isHidden(), 'tools closed at first');
    const menu = page.locator('.ewc-sidebar-toggle');
    await menu.click();
    assert.equal(await menu.getAttribute('aria-expanded'), 'true');
    await drawer.waitFor();
    // portrait: across the whole width, below the bar
    const box0 = await drawer.boundingBox();
    assert.ok(box0.width >= 389 && box0.y > 0, `portrait menu: ${JSON.stringify(box0)}`);
    await a11y('phone menu open');
    await page.keyboard.press('Escape');
    assert.equal(await menu.getAttribute('aria-expanded'), 'false');
    assert.ok(await drawer.isHidden());
    assert.equal(await page.evaluate(() => document.activeElement?.classList.contains('ewc-sidebar-toggle')), true, 'focus back on the menu button');
    const toolsButton = page.locator('.ewc-tools-toggle');
    await toolsButton.click();
    await tools.locator('.ew-pos--header-tools').waitFor();
    assert.equal(await toolsButton.getAttribute('aria-expanded'), 'true');
    await a11y('phone tools open');
    await page.keyboard.press('Escape');
    assert.ok(await tools.isHidden());
    // landscape: the menu is a drawer of the full height with its own close button
    await page.setViewportSize({ width: 844, height: 390 });
    await idle();
    assert.ok(await drawer.isHidden() && await tools.isHidden(), 'closed in landscape too');
    await menu.click();
    const box1 = await drawer.boundingBox();
    assert.ok(box1.y === 0 && box1.height >= 389 && box1.width < 844 * 0.8, `landscape drawer: ${JSON.stringify(box1)}`);
    await a11y('phone landscape menu open');
    await drawer.getByRole('button', { name: /^(close menu|menü schließen)$/i }).click();
    assert.ok(await drawer.isHidden());
    await page.setViewportSize({ width: 390, height: 800 });
    await idle();
    // a long press on an icon button names it instead of pressing it
    const cdp = await page.context().newCDPSession(page);
    const box = await menu.boundingBox();
    const touch = (type) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: type === 'touchEnd' ? [] : [{ x: box.x + box.width / 2, y: box.y + box.height / 2 }] });
    await touch('touchStart');
    await tip.waitFor({ state: 'visible', timeout: 3000 });
    await page.waitForTimeout(1000); // a finger that stays longer (found in the CI)
    await touch('touchEnd');
    await page.waitForTimeout(300);
    assert.equal(await menu.getAttribute('aria-expanded'), 'false', 'the long press did not open the menu');
    await cdp.detach();
  } finally {
    if (size) await page.setViewportSize(size);
  }
});

test('cell colors: chosen in the editor from the palette, kept in Markdown, shown in the page, the table stays editable', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Colors ${run}` } })).id;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Plan ${run}`,
    body: { format: 'markdown', source: '| Task | State |\n| --- | --- |\n| Roof | done |\n| Walls | late |\n' } });
  await page.goto(`${BASE}/e/${el.id}/edit`);
  await idle();
  const ed = page.locator('.ewe-prose');
  await ed.locator('td', { hasText: 'done' }).click();
  await page.getByRole('button', { name: /^(cell color|zellfarbe)$/i }).click();
  const dlg = page.getByRole('dialog');
  await dlg.getByLabel(/^(background|hintergrund)/i).selectOption('green');
  await a11y('dialog of the cell color');
  await dlg.getByRole('button', { name: /^(apply|übernehmen)$/i }).click();
  await ed.locator('td.ew-cell--green', { hasText: 'done' }).waitFor();
  await ed.locator('td', { hasText: 'late' }).click();
  await page.getByRole('button', { name: /^(cell color|zellfarbe)$/i }).click();
  await page.getByRole('dialog').getByLabel(/^(background|hintergrund)/i).selectOption('red');
  await page.getByRole('dialog').getByRole('button', { name: /^(apply|übernehmen)$/i }).click();
  await ed.locator('td.ew-cell--red', { hasText: 'late' }).waitFor();
  // more colors: a swatch, and one's own color code; the text color follows by itself
  await ed.locator('th', { hasText: 'Task' }).click();
  await page.getByRole('button', { name: /^(cell color|zellfarbe)$/i }).click();
  const more = page.getByRole('dialog');
  await more.getByLabel(/^(background|hintergrund)/i).selectOption('more');
  await more.getByRole('button', { name: /^(blue, dark|blau, dunkel)$/i }).click();
  assert.equal(await more.getByLabel(/^(color code|farbcode)/i).inputValue(), '#1d4ed8');
  await a11y('dialog of more cell colors');
  await more.getByRole('button', { name: /^(apply|übernehmen)$/i }).click();
  await ed.locator('th[data-ew-bg="#1d4ed8"]', { hasText: 'Task' }).waitFor();
  await ed.locator('th', { hasText: 'State' }).click();
  await page.getByRole('button', { name: /^(cell color|zellfarbe)$/i }).click();
  await page.getByRole('dialog').getByLabel(/^(background|hintergrund)/i).selectOption('more');
  await page.getByRole('dialog').getByLabel(/^(color code|farbcode)/i).fill('#FFD8A8');
  await page.getByRole('dialog').getByRole('button', { name: /^(apply|übernehmen)$/i }).click();
  await ed.locator('th[data-ew-bg="#ffd8a8"]', { hasText: 'State' }).waitFor();
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  await page.waitForURL((u) => !u.pathname.endsWith('/edit'));
  await idle();
  // free colors with the text of more contrast (white on dark blue, black on light orange)
  const dark = page.locator('.ew-content th[data-ew-bg="#1d4ed8"]');
  await dark.waitFor();
  assert.equal(await dark.evaluate((x) => getComputedStyle(x).color), 'rgb(255, 255, 255)');
  assert.equal(await page.locator('.ew-content th[data-ew-bg="#ffd8a8"]').evaluate((x) => getComputedStyle(x).color), 'rgb(0, 0, 0)');
  // the page: the colors of the palette (contrast checked by axe)
  await page.locator('.ew-content td.ew-cell--green', { hasText: 'done' }).waitFor();
  await page.locator('.ew-content td.ew-cell--red', { hasText: 'late' }).waitFor();
  await a11y('table with cell colors');
  // stored as a table in HTML inside the Markdown; read again as a table of the editor
  const stored = await call('GET', `/api/v1/elements/${el.id}?edit=1`);
  assert.equal(stored.body.format, 'markdown');
  assert.match(stored.body.source, /<td class="ew-cell--green">done<\/td>/);
  await page.goto(`${BASE}/e/${el.id}/edit`);
  await idle();
  await ed.locator('td.ew-cell--red', { hasText: 'late' }).waitFor();
  assert.equal(await ed.locator('table').count(), 1, 'an editable table, not a block of HTML');
  // no color: back to a plain cell
  await ed.locator('td', { hasText: 'done' }).click();
  await page.getByRole('button', { name: /^(cell color|zellfarbe)$/i }).click();
  await page.getByRole('dialog').getByLabel(/^(background|hintergrund)/i).selectOption('');
  await page.getByRole('dialog').getByRole('button', { name: /^(apply|übernehmen)$/i }).click();
  assert.equal(await ed.locator('td.ew-cell--green').count(), 0);
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  await page.waitForURL((u) => !u.pathname.endsWith('/edit'));
  await idle();
});

test('page properties: a block in the content shows chosen properties formatted, the properties above the content only while editing', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Props ${run}` } })).id;
  await call('POST', '/api/v1/x/core.properties/defs', { category_id: cat, key: 'phase', type: 'status', show_on_page: true, labels: { en: 'Phase', de: 'Phase' },
    options: { choices: [{ value: 'Plan', color: 'blue' }, { value: 'Build', color: 'yellow' }] } });
  await call('POST', '/api/v1/x/core.properties/defs', { category_id: cat, key: 'budget', type: 'integer', show_on_page: true, labels: { en: 'Budget', de: 'Budget' } });
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Bridge ${run}`,
    body: { format: 'markdown', source: 'Facts:\n\n::pageproperties{show=selected keys="budget,phase"}\n' },
    fields: { 'core.properties': { values: { phase: 'Build', budget: 4200 } } } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  // the block: the chosen properties in their order, formatted like above the content
  const block = page.locator('.ew-content .ewprop-block');
  await block.locator('.ew-status', { hasText: 'Build' }).waitFor();
  assert.deepEqual(await block.locator('th[scope=row]').allTextContents(), ['Budget', 'Phase']);
  // the properties above the content: by default only while editing (or
  // in the edit mode of the page read)
  const modeBtn = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await modeBtn.getAttribute('aria-pressed')) === 'true') { await modeBtn.click(); await idle(); }
  assert.equal(await page.locator('section.ewprop').count(), 0, 'not shown while reading by default');
  await a11y('block of page properties');
  await page.goto(`${BASE}/e/${el.id}/edit`);
  await idle();
  await page.locator('section.ewprop').waitFor();
  // in the editor shown only: its form edits them (two ways at once could
  // overwrite each other), also with the edit mode on
  assert.equal(await page.locator('section.ewprop .ewprop-actions button', { hasText: /^((edit|add) properties|eigenschaften (bearbeiten|hinzufügen))$/i }).count(), 0, 'no quick editing in the editor');
  // shown always when the placement says so (without "only while editing")
  try {
    await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [
      { block: 'core.properties', position: 'element-header', sort: 105, include_pages: true },
    ] });
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    await block.locator('.ew-status', { hasText: 'Build' }).waitFor();
    await page.locator('section.ewprop').waitFor();
  } finally {
    await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [] });
  }
});

test('visual editor: Markdown input, tables, Markdown mode, keyboard', async () => {
  await newPage('core.html', `Visual ${run}`);
  const ed = page.locator('.ewe-prose');
  await ed.click();
  // Markdown typed in the visual editor becomes formatting
  await page.keyboard.type('## Section\nSome **strong** and `code` text\n- [ ] open task\nsecond\n\n');
  assert.equal(await ed.locator('h2').innerText(), 'Section');
  assert.ok(await ed.locator('strong').count() === 1 && await ed.locator('code').count() === 1, 'inline marks from Markdown');
  assert.equal(await ed.locator('li.ewe-task').count(), 2, 'task list items');
  await ed.locator('li.ewe-task input[type=checkbox]').first().check();
  // a table; the table tools appear inside it, Tab moves to the next cell
  await page.getByRole('button', { name: /^(insert table|tabelle einfügen)$/i }).click();
  await page.keyboard.type('Head');
  await page.keyboard.press('Tab');
  await page.keyboard.type('Second');
  await page.getByRole('button', { name: /^(insert row below|zeile unterhalb einfügen)$/i }).click();
  assert.equal(await ed.locator('table tr').count(), 4, 'row added');
  await a11y('visual editor in a table');
  // toolbar: Alt+F10 from the text, arrow keys inside, Escape back to the text
  await page.keyboard.press('Alt+F10');
  assert.equal(await page.evaluate(() => document.activeElement?.closest('[role=toolbar]') !== null), true, 'Alt+F10 focuses the toolbar');
  await page.keyboard.press('ArrowRight');
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('tabindex')), '0', 'roving tab index');
  await page.keyboard.press('Escape');
  assert.equal(await page.evaluate(() => document.activeElement?.classList.contains('ewe-prose')), true, 'Escape returns to the text');
  // Escape, then Tab leaves the editor (no keyboard trap) also inside a table
  // (controls inside the text, like task checkboxes, come first)
  await page.keyboard.press('Escape');
  let left = false;
  for (let i = 0; i < 10 && !left; i++) {
    await page.keyboard.press('Tab');
    left = await page.evaluate(() => !document.activeElement?.closest('.ewe-prose'));
  }
  assert.ok(left, 'Esc + Tab leaves the editor');
  // Markdown mode shows the source and keeps changes made there
  await page.getByRole('button', { name: /^(markdown mode|markdown-modus)$/i }).click();
  const src = page.locator('textarea.ewe-markdown');
  const md = await src.inputValue();
  assert.match(md, /## Section/);
  assert.match(md, /- \[x\] open task\n- \[ \] second/);
  assert.match(md, /\| Head \| Second \|/);
  await src.fill(md + '\nAdded in *Markdown*\n');
  await a11y('editor in Markdown mode');
  await page.getByRole('button', { name: /^(visual mode|visueller modus)$/i }).click();
  await ed.locator('em', { hasText: 'Markdown' }).waitFor();
  // inline macro from its own toolbar button: the selected text becomes its text
  await ed.locator('em', { hasText: 'Markdown' }).dblclick();
  await page.getByRole('button', { name: /^(text color and font|textfarbe und schrift)$/i }).click();
  const sd = page.locator('dialog[open]');
  assert.equal(await sd.getByLabel(/^text\b(?! ?colou?r)/i).first().inputValue(), 'Markdown');
  await sd.getByLabel(/^(text color|textfarbe)$/i).selectOption('red');
  await sd.locator('button[type=submit]').click();
  await ed.locator('.ewe-macro_inline[data-macro="style"]').waitFor();
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  const content = page.locator('.ew-content').first();
  assert.equal(await content.locator('input[type=checkbox][checked]').count(), 1, 'checked task saved');
  assert.match(await content.locator('table').innerText(), /Head/);
  assert.equal(await content.locator('.ew-style.ew-fg-red', { hasText: 'Markdown' }).count(), 1, 'styled text');
});

test('own anchors of headings and sizes of images: kept through the visual editor, the image dialog sets them, the page shows them', async () => {
  const cat = await m6Category();
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Sizes ${run}`,
    body: { format: 'markdown', source: '## Costs {#budget}\n\n![Touch icon](/apple-touch-icon.png){width=40}\n\n[To the costs](#budget)\n' } });
  await page.goto(`${BASE}/e/${el.id}/edit`);
  const ed = page.locator('.ewe-prose');
  // ProseMirror puts separator images of its own next to an image
  const image = ed.getByRole('img', { name: 'Touch icon' });
  await image.waitFor();
  assert.equal(await ed.locator('h2').getAttribute('data-anchor'), 'budget', 'the anchor is kept in the editor');
  // Enter on the selected image opens its settings with the size
  await image.click();
  await page.keyboard.press('Enter');
  const dlg = page.locator('dialog[open]');
  assert.equal(await dlg.getByLabel(/^(width in pixels|breite in pixeln)/i).inputValue(), '40');
  await dlg.getByLabel(/^(height in pixels|höhe in pixeln)/i).fill('99999');
  await dlg.locator('button[type=submit]').click();
  await dlg.getByRole('alert').filter({ hasText: /4000/ }).waitFor();
  await dlg.getByLabel(/^(width in pixels|breite in pixeln)/i).fill('60');
  await dlg.getByLabel(/^(height in pixels|höhe in pixeln)/i).fill('50');
  await a11y('image settings with the size');
  await dlg.locator('button[type=submit]').click();
  await dlg.waitFor({ state: 'detached' });
  await page.getByRole('button', { name: /^(markdown mode|markdown-modus)$/i }).click();
  const md = await page.locator('textarea.ewe-markdown').inputValue();
  assert.match(md, /^## Costs \{#budget\}$/m);
  assert.match(md, /!\[Touch icon\]\(\/apple-touch-icon\.png\)\{width=60 height=50\}/);
  await page.getByRole('button', { name: /^(visual mode|visueller modus)$/i }).click();
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  const content = page.locator('.ew-content').first();
  assert.equal(await content.locator('h2#budget').count(), 1, 'the own anchor on the page');
  assert.equal(await content.locator('img[width="60"][height="50"]').count(), 1, 'the size on the page');
  assert.equal(await content.locator('a[href="#budget"]').count(), 1, 'the link to the anchor');
});

test('live editing: two editors see each other', async () => {
  const cat = await m6Category();
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Live ${run}`, body: { format: 'markdown', source: '## Shared\n\nStart text.\n' } });
  // a second editor in its own browser context (own session)
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`second editor: ${e.message}`));
  try {
    await p2.goto(BASE + '/app/login');
    await p2.getByLabel(/user ?name|benutzername/i).fill(USER);
    await p2.getByLabel(/^(password|passwort)/i).fill(PASSWORD);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    await page.goto(`${BASE}/e/${el.id}/edit`);
    await page.waitForFunction(() => /nobody|niemand/i.test(document.querySelector('.ewe-live')?.textContent ?? ''), null, { timeout: 15000 });
    await p2.goto(`${BASE}/e/${el.id}/edit`);
    await p2.waitForFunction(() => document.querySelectorAll('.ewe-live .ewe-peers li').length === 2, null, { timeout: 15000 });
    await a11y('live editing with another editor');
    // typing in one editor appears in the other, with the cursor of the writer
    await page.locator('.ewe-prose h2').click();
    await page.keyboard.press('End');
    await page.keyboard.type(` live${run}`);
    await p2.waitForFunction((x) => document.querySelector('.ewe-prose')?.textContent?.includes(x), `live${run}`, { timeout: 10000 });
    await p2.locator('.ewe-prose .ewe-cursor').waitFor();
    // the shared document is not duplicated when the second editor joins
    assert.equal(await p2.locator('.ewe-prose h2').count(), 1);
    // everybody is listed with the color and shape of the cursor
    assert.equal(await p2.locator('.ewe-peers li').count(), 2);
    const shape = await p2.locator('.ewe-peers li').nth(1).locator('.ewe-peer-mark').innerText();
    assert.ok((await p2.locator('.ewe-prose .ewe-cursor-label').innerText()).startsWith(shape), 'cursor shows the shape of the list');
    // Markdown source live: one switches, both are in the source and see each other
    await page.getByRole('button', { name: /^(markdown mode|markdown-modus)$/i }).click();
    const src1 = page.locator('textarea.ewe-markdown'), src2 = p2.locator('textarea.ewe-markdown');
    await src2.waitFor();
    assert.match(await src2.inputValue(), new RegExp(`## Shared live${run}`));
    await src2.click();
    await p2.keyboard.press('Control+End');
    await p2.keyboard.type(`\nsource${run}`);
    await page.waitForFunction((x) => document.querySelector('textarea.ewe-markdown')?.value.includes(x), `source${run}`, { timeout: 10000 });
    await page.locator('.ewe-md-mirror .ewe-md-caret').waitFor({ state: 'attached' });
    await a11y('live editing in the Markdown source');
    // back to the visual editor for everybody, with the text from the source
    await p2.getByRole('button', { name: /^(visual mode|visueller modus)$/i }).click();
    await page.locator('.ewe-prose').waitFor();
    await page.waitForFunction((x) => document.querySelector('.ewe-prose')?.textContent?.includes(x), `source${run}`, { timeout: 10000 });
    assert.ok(await src1.isHidden(), 'the first editor followed back to the visual editor');
    // saving in one editor: the other continues on the new revision without conflict
    await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
    await p2.locator('.ew-notice--info[role=status]').waitFor();
    await p2.locator('.ewe-prose h2').click();
    await p2.keyboard.press('End');
    await p2.keyboard.type('!');
    await opens('e', () => p2.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), p2);
    const saved = await call('GET', `/api/v1/elements/${el.id}?edit=1`);
    assert.match(saved.body.source, new RegExp(`## Shared live${run}!`));
  } finally {
    await ctx2.close();
  }
});

test('shared notes: write together in the page view, saved automatically', async () => {
  const cat = await m6Category();
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.notes', title: `Notes ${run}`, body: { format: 'markdown', source: '- [ ] agenda\n' } });
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`second editor: ${e.message}`));
  try {
    await p2.goto(BASE + '/app/login');
    await p2.getByLabel(/user ?name|benutzername/i).fill(USER);
    await p2.getByLabel(/^(password|passwort)/i).fill(PASSWORD);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    await page.goto(`${BASE}/e/${el.id}`);
    await page.locator('.ewn .ewe-prose').waitFor();
    await page.waitForFunction(() => /nobody|niemand/i.test(document.querySelector('.ewn .ewe-live')?.textContent ?? ''), null, { timeout: 15000 });
    await p2.goto(`${BASE}/e/${el.id}`);
    await p2.waitForFunction(() => document.querySelectorAll('.ewn .ewe-live .ewe-peers li').length === 2, null, { timeout: 15000 });
    await a11y('shared notes');
    // the second person writes, the first sees it; the first one (leader) saves
    await p2.locator('.ewn .ewe-prose li p').first().click();
    await p2.keyboard.press('End');
    await p2.keyboard.press('Enter');
    await p2.locator('.ewn .ewe-prose li').nth(1).waitFor();
    await p2.keyboard.type(`minutes${run}`);
    await page.waitForFunction((x) => document.querySelector('.ewn .ewe-prose')?.textContent?.includes(x), `minutes${run}`, { timeout: 10000 });
    await p2.waitForFunction(() => /saved|gespeichert/i.test(document.querySelector('.ewn-status')?.textContent ?? ''), null, { timeout: 20000 });
    const saved = await call('GET', `/api/v1/elements/${el.id}?edit=1`);
    assert.match(saved.body.source, new RegExp(`- \\[ \\] agenda\\n- \\[ \\] minutes${run}`));
  } finally {
    await ctx2.close();
  }
});

test('e-mail addresses, sign-ins and invitations', async () => {
  const logged = errors.length;
  // profile: addresses and sign-ins
  await page.goto(`${BASE}/app/profile`);
  await idle();
  await page.locator('#ew-em-h').waitFor();
  assert.ok(await page.locator('#ew-id-h').isVisible(), 'sign-ins section');
  // without configured e-mail, adding an address explains why it does not work
  await page.getByLabel(/^(add an address|adresse hinzufügen)/i).fill(`me${run}@example.org`);
  await page.getByRole('button', { name: /^(add|hinzufügen)$/i }).click();
  await page.locator('.ew-section form .ew-form-alert', { hasText: /e-mail|e-mail-versand|sending/i }).waitFor();
  await a11y('profile with e-mail addresses and sign-ins');
  // administration: invite somebody and add a confirmed address
  await page.goto(`${BASE}/app/admin/users`);
  await idle();
  await page.getByRole('button', { name: /^(invite|einladen)$/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByLabel(/^(e-mail address|e-mail-adresse)/i).fill(`guest${run}@example.org`);
  await dlg.getByLabel(/^(display name|anzeigename)/i).fill(`Guest ${run}`);
  await a11y('invite dialog');
  await dlg.locator('button[type=submit]').click();
  await dlg.waitFor({ state: 'detached' });
  const row = page.locator('tr', { hasText: `Guest ${run}` });
  await row.locator('.ew-badge', { hasText: /invited|eingeladen/i }).waitFor();
  await row.getByRole('button', { name: /^(e-mail & sign-ins|e-mail & anmeldungen):/i }).click();
  const idDlg = page.locator('dialog[open]');
  await idDlg.getByLabel(/^(add an address|adresse hinzufügen)/i).fill(`guest.work${run}@example.org`);
  await idDlg.getByRole('button', { name: /^(add|hinzufügen)$/i }).click();
  await idDlg.locator('th', { hasText: `guest.work${run}@example.org` }).waitFor();
  await idDlg.getByText(/no personal feed|keine persönlichen feed/i).waitFor();
  await a11y('e-mail and sign-ins of a user');
  await page.keyboard.press('Escape');
  // the feed keys of an account: names only, delete all (here the own account)
  const key = await call('POST', '/api/v1/me/feed-keys', { name: `Admin reader ${run}` });
  await page.reload();
  await idle();
  await page.getByRole('button', { name: /^(e-mail & sign-ins|e-mail & anmeldungen): admin@local$/i }).click();
  const fkDlg = page.locator('dialog[open]');
  await fkDlg.getByText(`Admin reader ${run}`).waitFor();
  assert.ok(!(await fkDlg.textContent()).includes(key.token), 'the dialog never shows the key');
  await fkDlg.getByRole('button', { name: /^(delete all feed keys|alle feed-schlüssel löschen)$/i }).click();
  await page.getByRole('dialog').last().getByRole('button', { name: /^(delete all feed keys|alle feed-schlüssel löschen)$/i }).click();
  await fkDlg.getByText(/no personal feed|keine persönlichen feed/i).waitFor();
  assert.equal((await call('GET', '/api/v1/me/feed-keys')).length, 0);
  await page.keyboard.press('Escape');
  // deleting a person: the confirmation says that the permissions they gave stay as they are
  const gone = await call('POST', '/api/v1/admin/users', { username: `gone${run}`.toLowerCase().slice(0, 30), password: 'Passw0rd!Passw0rd', display_name: `Gone ${run}` });
  await page.goto(`${BASE}/app/admin/users?q=${encodeURIComponent(`gone${run}`.toLowerCase().slice(0, 30))}`);
  await idle();
  await page.locator('tr', { hasText: `Gone ${run}` }).getByRole('button', { name: /^(delete|löschen)/i }).click();
  const delDlg = page.getByRole('dialog').last();
  await delDlg.getByText(/(permissions they gave stay as they are|rechte, die die person vergeben hat, bleiben)/i).waitFor();
  await a11y('delete a person');
  const deleted = page.waitForResponse((r) => r.request().method() === 'DELETE' && r.url().endsWith(`/api/v1/admin/users/${gone.id}`));
  await delDlg.getByRole('button', { name: /^(delete|löschen)$/i }).click();
  assert.equal((await deleted).status(), 204);
  // confirmation and link pages with invalid tokens
  await page.goto(`${BASE}/app/verify-email?token=invalid`);
  await page.locator('.ew-notice--error').waitFor();
  assert.equal(new URL(page.url()).search, '', 'token removed from the address bar');
  await a11y('e-mail confirmation');
  // the refusals above are expected (400): not counted as errors
  errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 400/.test(e)));
});

test('sessions: see where one is signed in and sign out elsewhere', async () => {
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`second browser: ${e.message}`));
  try {
    await p2.goto(BASE + '/app/login');
    await p2.getByLabel(/user ?name|benutzername/i).fill(USER);
    await p2.getByLabel(/^(password|passwort)/i).fill(PASSWORD);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    await page.goto(`${BASE}/app/profile`);
    await idle();
    const sec = page.locator('section', { has: page.locator('#ew-ses-h') });
    await sec.locator('.ew-badge', { hasText: /this session|diese sitzung/i }).waitFor();
    assert.ok(await sec.getByRole('button', { name: /^(sign out|abmelden):/i }).count() >= 1, 'the other session can be ended');
    await a11y('profile with sessions');
    await sec.getByRole('button', { name: /^(sign out everywhere else|überall sonst abmelden)$/i }).click();
    await page.locator('dialog[open]').getByRole('button', { name: /^(sign out everywhere else|überall sonst abmelden)$/i }).click();
    await sec.getByRole('button', { name: /^(sign out|abmelden):/i }).first().waitFor({ state: 'detached' });
    // the other browser is signed out, this one is not
    const me2 = await p2.evaluate(async () => (await (await __e2eFetch('/api/v1/auth/me')).json()).user);
    assert.equal(me2, null, 'other session ended');
    assert.ok((await call('GET', '/api/v1/auth/me')).user, 'own session kept');
  } finally {
    await ctx2.close();
  }
});

test('sign-in providers: several instances, mapping preview', async () => {
  const logged = errors.length;
  await page.goto(`${BASE}/app/admin/oidc`);
  await idle();
  const choice = page.getByLabel(/^(provider|anbieter)/i).first();
  await choice.waitFor();
  await page.getByRole('button', { name: /^(add provider|anbieter hinzufügen)$/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByLabel(/^(id|kennung)/i).fill(`p${run}`);
  await dlg.getByLabel(/^(name on the login page|name auf der anmeldeseite)/i).fill(`Partner ${run}`);
  await dlg.locator('button[type=submit]').click();
  await dlg.waitFor({ state: 'detached' });
  await page.locator('legend', { hasText: `oidc-p${run}` }).waitFor();
  assert.equal(await choice.inputValue(), `p${run}`, 'the new instance is selected');
  await a11y('sign-in provider instances');
  // preview of a sign-in at the new instance (JIT on by default)
  await page.getByLabel(/^(user ?name|benutzername)/i).last().fill(`dora${run}`);
  await page.getByRole('button', { name: /^(show preview|vorschau anzeigen)$/i }).click();
  await page.locator('.ew-test-result dd', { hasText: /new account|neues konto/i }).waitFor();
  await a11y('sign-in preview');
  // remove it again
  await page.getByRole('button', { name: /^(remove provider|anbieter entfernen)$/i }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(remove provider|anbieter entfernen)$/i }).click();
  await page.locator('legend', { hasText: /oidc$/ }).waitFor();
  const s = await call('GET', '/api/v1/admin/settings');
  assert.ok(!(s.config.plugin_settings?.['auth.oidc']?.instances ?? []).some((x) => x.id === `p${run}`), 'instance removed');
  errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 400/.test(e)));
});

test('SCIM provisioning clients', async () => {
  const before = await call('GET', '/api/v1/admin/settings');
  const oidc = before.config.plugin_settings?.['auth.oidc'] ?? {};
  await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'auth.oidc': { ...oidc, issuer: 'https://idp.example.invalid', client_id: 'wiki' } } });
  try {
    await page.goto(`${BASE}/app/admin/scim`);
    await idle();
    await page.getByRole('button', { name: /^(add scim client|scim-zugang anlegen)$/i }).click();
    const dlg = page.locator('dialog[open]');
    await dlg.getByLabel(/^name/i).fill(`Entra ${run}`);
    await a11y('add SCIM client');
    await dlg.locator('button[type=submit]').click();
    const tok = page.locator('dialog[open]', { hasText: /scim_|token/i });
    await tok.getByLabel(/^token/i).waitFor();
    assert.match(await tok.getByLabel(/^token/i).inputValue(), /^scim_/);
    assert.match(await tok.getByLabel(/^(tenant url|tenant-url)/i).inputValue(), /\/scim\/v2$/);
    await a11y('SCIM token');
    await page.keyboard.press('Escape');
    const row = page.locator('tr', { hasText: `Entra ${run}` });
    await row.waitFor();
    await row.getByRole('button', { name: /^(delete|löschen):/i }).click();
    await page.locator('dialog[open]').getByRole('button', { name: /^(delete|löschen)$/i }).click();
    await row.waitFor({ state: 'detached' });
  } finally {
    await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'auth.oidc': oidc } });
  }
});

// TOTP code of a base32 secret (RFC 6238) for the second-factor tests
function totpCode(secret, offset = 0) {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  let bits = '';
  for (const ch of secret.replace(/[\s=]/g, '').toUpperCase()) bits += alphabet.indexOf(ch).toString(2).padStart(5, '0');
  const key = Buffer.from(bits.match(/.{8}/g).map((b) => parseInt(b, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30000) + offset));
  const mac = createHmac('sha1', key).update(counter).digest();
  const o = mac[mac.length - 1] & 0xf;
  return String((mac.readUInt32BE(o) & 0x7fffffff) % 1000000).padStart(6, '0');
}

test('second factor at sign-in and passkeys', async () => {
  const name = `mfa${run}`;
  const pw = 'Mfa-Passw0rd-1!';
  await call('POST', '/api/v1/admin/users', { username: name, password: pw, display_name: `MFA ${run}` });
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`mfa user: ${e.message}`));
  const login = async () => {
    await p2.goto(BASE + '/app/login');
    await p2.getByLabel(/user ?name|benutzername/i).fill(name);
    await p2.getByLabel(/^(password|passwort)/i).fill(pw);
    await p2.keyboard.press('Enter');
  };
  try {
    await login();
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    // the authenticator app (set up through the API of the signed-in browser)
    const secret = await p2.evaluate(async () => {
      const r = await __e2eFetch('/api/v1/me/mfa/totp/begin', { method: 'POST', headers: { 'X-Requested-With': 'ewiki', 'Content-Type': 'application/json' }, body: '{}' });
      return (await r.json()).secret;
    });
    const enabled = await p2.evaluate(async (code) => (await __e2eFetch('/api/v1/me/mfa/totp/finish', { method: 'POST', headers: { 'X-Requested-With': 'ewiki', 'Content-Type': 'application/json' }, body: JSON.stringify({ code }) })).status, totpCode(secret));
    assert.equal(enabled, 204);
    // a passkey with a virtual authenticator of the browser
    const cdp = await ctx2.newCDPSession(p2);
    await cdp.send('WebAuthn.enable');
    const { authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', { options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } });
    // the virtual authenticator answers passkey requests at once, also the offer
    // in the user name field: switch that off where a person would not pick it
    const presence = (enabled) => cdp.send('WebAuthn.setAutomaticPresenceSimulation', { authenticatorId, enabled });
    await p2.goto(BASE + '/app/profile');
    await p2.locator('#ew-mfa-h').waitFor();
    await a11y('sign-in factors in the profile', p2);
    await p2.getByRole('button', { name: /^(add security key|sicherheitsschlüssel hinzufügen)$/i }).click();
    const dlg = p2.locator('dialog[open]');
    await dlg.getByLabel(/^name/i).fill('Virtual');
    // passkeys are factor 1 here: every key is a passkey
    assert.ok(await dlg.getByLabel(/^(as passkey|als passkey)$/i).isChecked());
    await dlg.locator('button[type=submit]').click();
    await dlg.waitFor({ state: 'detached' });
    await p2.locator('.ew-subsection table th', { hasText: 'Virtual' }).waitFor();
    // sign out: the password alone is not enough any more
    await p2.evaluate(() => __e2eFetch('/api/v1/auth/logout', { method: 'POST', headers: { 'X-Requested-With': 'ewiki' } }));
    await presence(false);
    await login();
    await p2.getByRole('heading', { name: /^(confirm sign-in|anmeldung bestätigen)$/i }).waitFor();
    await a11y('second factor step', p2);
    // the authenticator app (the only factor 2 of this account)
    assert.equal(await p2.locator('input[name=mfa-method]').count(), 0);
    await p2.getByLabel(/code/i).first().fill(totpCode(secret, 1));
    await p2.keyboard.press('Enter');
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    // remove the authenticator app in the profile (the chain would ask it after the passkey too)
    await p2.goto(BASE + '/app/profile');
    await p2.getByRole('button', { name: /^(remove the authenticator app|authenticator-app entfernen)$/i }).click();
    await p2.locator('dialog[open]').getByRole('button', { name: /^(remove the authenticator app|authenticator-app entfernen)$/i }).click();
    await p2.getByRole('button', { name: /^(set up the authenticator app|authenticator-app einrichten)$/i }).waitFor();
    const me = async () => p2.evaluate(async () => (await (await __e2eFetch('/api/v1/auth/me')).json()).user?.username);
    const logout = () => p2.evaluate(() => __e2eFetch('/api/v1/auth/logout', { method: 'POST', headers: { 'X-Requested-With': 'ewiki' } }));
    // the passkey from the suggestions of the user name field (picked at once by the virtual authenticator)
    await logout();
    await presence(true);
    await p2.goto(BASE + '/app/login');
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    assert.equal(await me(), name);
    // the passkey button: sign-in without password (offer in the field switched off)
    await call('PUT', '/api/v1/admin/auth/login', { passkey_autofill: false, auto_redirect: '', buttons: {} });
    try {
      await logout();
      await p2.goto(BASE + '/app/login');
      await p2.getByRole('button', { name: /^(sign in with a passkey|mit passkey anmelden)$/i }).click();
      await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
      assert.equal(await me(), name);
    } finally {
      await call('PUT', '/api/v1/admin/auth/login', { passkey_autofill: true, auto_redirect: '', buttons: {} });
    }
  } finally {
    await ctx2.close();
  }
});

test('sign-in page: provider buttons, direct link, automatic redirect, passkeys in the user name field', async () => {
  const logged = errors.length;
  const before = (await call('GET', '/api/v1/admin/settings')).config.plugin_settings?.['auth.oidc'] ?? {};
  // a provider with its own sign-in page that cannot be reached: every start ends on the sign-in page with an error
  await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'auth.oidc': { ...before, name: `IdP ${run}`, issuer: 'http://127.0.0.1:9', client_id: 'wiki', instances: [] } } });
  const label = `Company ${run}`;
  await call('PUT', '/api/v1/admin/auth/login', { passkey_autofill: true, auto_redirect: '', buttons: { oidc: { order: 1, label, hidden: false } } });
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`sign-in page: ${e.message}`));
  const user = () => p2.getByLabel(/user ?name|benutzername/i);
  try {
    await p2.goto(BASE + '/app/login');
    await p2.getByRole('link', { name: new RegExp(label) }).waitFor();
    // passkeys in the suggestions of the user name field (where the browser offers it)
    const conditional = await p2.evaluate(async () => !!(await window.PublicKeyCredential?.isConditionalMediationAvailable?.()));
    assert.equal(await user().getAttribute('autocomplete'), conditional ? 'username webauthn' : 'username');
    await a11y('sign-in page with a provider button', p2);
    // hidden button, autofill off
    await call('PUT', '/api/v1/admin/auth/login', { passkey_autofill: false, auto_redirect: '', buttons: { oidc: { order: 1, label, hidden: true } } });
    await p2.goto(BASE + '/app/login');
    await user().waitFor();
    assert.equal(await user().getAttribute('autocomplete'), 'username');
    assert.equal(await p2.getByRole('link', { name: new RegExp(label) }).count(), 0, 'hidden button');
    // the direct link still leads to the hidden provider (here: back with an error, no loop)
    await p2.goto(BASE + '/app/login?via=oidc');
    await p2.waitForURL((u) => u.pathname === '/app/login' && u.searchParams.has('error'));
    await user().waitFor();
    // automatic redirect: straight to the provider, back on errors without a loop
    await call('PUT', '/api/v1/admin/auth/login', { passkey_autofill: false, auto_redirect: 'oidc', buttons: { oidc: { order: 1, label, hidden: true } } });
    await p2.goto(BASE + '/app/login');
    await p2.waitForURL((u) => u.pathname === '/app/login' && u.searchParams.has('error'));
    await p2.locator('.ew-form-alert').filter({ hasText: /\S/ }).first().waitFor();
    // emergency access: the full page
    await p2.goto(BASE + '/app/login?local=1');
    await user().waitFor();
    assert.ok(new URL(p2.url()).searchParams.has('local'), 'stays on the page');
    await a11y('sign-in page, emergency access', p2);
  } finally {
    await ctx2.close();
  }
  // the administration: settings of the sign-in page
  await page.goto(`${BASE}/app/admin/settings`);
  await idle();
  const form = page.locator('form[aria-labelledby="ew-login-admin-h"]');
  await form.waitFor();
  await a11y('settings of the sign-in page');
  assert.equal(await form.getByLabel(/^(redirect automatically to|automatisch weiterleiten zu)/i).inputValue(), 'oidc');
  await form.getByLabel(/^(redirect automatically to|automatisch weiterleiten zu)/i).selectOption('');
  await form.getByLabel(/suggest passkeys|passkeys im feld/i).check();
  await form.getByLabel(/^(show the button|knopf auf der anmeldeseite)/i).check();
  await form.getByLabel(/^(text of the button|text des knopfs)/i).fill(`Staff ${run}`);
  await form.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toasts', { hasText: /sign-in page is saved|anmeldeseite ist gespeichert/i }).waitFor();
  const lp = await call('GET', '/api/v1/admin/auth/login');
  assert.equal(lp.auto_redirect, '');
  assert.equal(lp.passkey_autofill, true);
  assert.deepEqual(lp.buttons.oidc, { order: 1, hidden: false, label: `Staff ${run}` });
  // clean up
  await call('PUT', '/api/v1/admin/auth/login', { passkey_autofill: true, auto_redirect: '', buttons: {} });
  await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'auth.oidc': before } });
  errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of (4\d\d|502)/.test(e)));
});

test('settings: exported as a file, imported with a preview of the changes', async () => {
  const prev = await call('GET', '/api/v1/admin/settings');
  try {
    await call('PUT', '/api/v1/admin/settings', { ui: { ...prev.config.ui, site_name: `Exported ${run}` } });
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    const part = page.locator('section[aria-labelledby="ew-settings-transfer"]');
    await part.waitFor();
    const [dl] = await Promise.all([page.waitForEvent('download'), part.getByRole('button', { name: /^(export settings|einstellungen exportieren)$/i }).click()]);
    const text = readFileSync(await dl.path(), 'utf8');
    assert.match(text, /^kind: settings$/m);
    assert.ok(text.includes(`Exported ${run}`), 'the export holds the settings');
    // another name now; the import shows the change first and applies it when confirmed
    await call('PUT', '/api/v1/admin/settings', { ui: { ...prev.config.ui, site_name: `Renamed ${run}` } });
    await part.getByLabel(/^(settings file|einstellungsdatei)$/i).setInputFiles({ name: 'settings.yaml', mimeType: 'application/yaml', buffer: Buffer.from(text) });
    await part.getByRole('button', { name: /^(check the file|datei prüfen)$/i }).click();
    const dlg = page.getByRole('dialog', { name: /^(import of the settings|import der einstellungen)$/i });
    await dlg.getByRole('row', { name: /ui\.site_name/ }).waitFor();
    assert.equal((await call('GET', '/api/v1/admin/settings')).config.ui.site_name, `Renamed ${run}`, 'the preview changes nothing');
    await a11y('import of the settings: preview');
    await dlg.getByRole('button', { name: /^(apply the changes|änderungen übernehmen)$/i }).click();
    await page.locator('.ew-toasts', { hasText: /settings changed|einstellungen geändert/i }).waitFor();
    assert.equal((await call('GET', '/api/v1/admin/settings')).config.ui.site_name, `Exported ${run}`);
    await page.waitForLoadState('load');
  } finally {
    await call('PUT', '/api/v1/admin/settings', { ui: prev.config.ui });
  }
});

test('e-mail notifications in the profile: every kind with its name, also those of plugins', async () => {
  const prevMail = await call('GET', '/api/v1/admin/settings');
  await call('PUT', '/api/v1/admin/settings', { mail: { ...prevMail.config.mail, enabled: true, transport: 'smtp', from: prevMail.config.mail.from || 'wiki@example.invalid',
    smtp: { ...prevMail.config.mail.smtp, host: '127.0.0.1', port: 9, security: 'none', username: '', password: '' } } });
  try {
    await page.goto(`${BASE}/app/profile`);
    await idle();
    const box = page.getByRole('group', { name: /^(notify me about|benachrichtigen bei)/i });
    await box.waitFor();
    const text = await box.innerText();
    // no text key instead of a name (plugins register kinds with the key of their name)
    assert.doesNotMatch(text, /notify\.|workflow\.(process|kind)\./, text);
    assert.match(text, /messages of workflows|nachrichten von workflows/i);
    // the kind of an SDK plugin by its name from the manifest (example.notes)
    await box.getByRole('checkbox', { name: /^(a note of the example plugin for you|eine notiz des beispiel-plugins für sie)$/i }).waitFor();
  } finally {
    await call('PUT', '/api/v1/admin/settings', { mail: prevMail.config.mail });
  }
});

test('create an account yourself: switched on by the administrators, link by e-mail, then sign in', async () => {
  const smtp = await smtpFake();
  const prevMail = await call('GET', '/api/v1/admin/settings');
  await call('PUT', '/api/v1/admin/settings', { mail: { ...prevMail.config.mail, enabled: true, transport: 'smtp', from: prevMail.config.mail.from || 'wiki@example.invalid',
    smtp: { ...prevMail.config.mail.smtp, host: '127.0.0.1', port: smtp.port, security: 'none', username: '', password: '' } } });
  const addr = `self${run}@example.invalid`;
  const pw = 'Selbst-Angelegt-2026!';
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`registration: ${e.message}`));
  try {
    // switched off: no link on the sign-in page
    await p2.goto(BASE + '/app/login');
    await p2.locator('input[name=username]').waitFor();
    assert.equal(await p2.getByRole('link', { name: /^(create an account|konto anlegen)$/i }).count(), 0);
    // the administrators switch it on (only this domain)
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    const form = page.locator('form[aria-labelledby="ew-login-admin-h"]');
    await form.getByLabel(/^(people may create a local account|personen dürfen selbst)/i).check();
    await form.getByLabel(/^(allowed domains|erlaubte domains)/i).fill('example.invalid');
    await a11y('settings of the registration');
    await form.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-toasts', { hasText: /sign-in page is saved|anmeldeseite ist gespeichert/i }).waitFor();
    const lp = await call('GET', '/api/v1/admin/auth/login');
    assert.deepEqual(lp.registration, { enabled: true, domains: ['example.invalid'], groups: [] });
    // the person registers
    await p2.goto(BASE + '/app/login');
    await p2.getByRole('link', { name: /^(create an account|konto anlegen)$/i }).click();
    await p2.locator('input[name=email]').waitFor();
    await a11y('registration form', p2);
    await p2.locator('input[name=email]').fill(`self${run}@other.invalid`);
    await p2.locator('input[name=name]').fill(`Self ${run}`);
    await p2.locator('input[name=new-password]').fill(pw);
    await p2.locator('input[name=new-password-2]').fill(pw);
    await p2.getByRole('button', { name: /^(create account|konto anlegen)$/i }).click();
    await p2.locator('.ew-form-alert', { hasText: /domain/i }).waitFor();
    await p2.locator('input[name=email]').fill(addr);
    await p2.locator('input[name=new-password-2]').fill(pw + 'x');
    await p2.getByRole('button', { name: /^(create account|konto anlegen)$/i }).click();
    await p2.locator('.ew-form-alert', { hasText: /not the same|nicht gleich/i }).waitFor();
    await p2.locator('input[name=new-password-2]').fill(pw);
    await p2.getByRole('button', { name: /^(create account|konto anlegen)$/i }).click();
    await p2.locator('.ew-notice--ok', { hasText: addr }).waitFor();
    await a11y('registration sent', p2);
    // the link from the e-mail creates the account
    // sent before the answer (the link is secret and never queued)
    const mail = smtp.mails.find((m) => m.to.includes(addr));
    const link = /\/app\/register\/confirm\?token=[A-Za-z0-9_-]+/.exec(mail?.text ?? '')?.[0];
    assert.ok(link, `link in the e-mail: ${mail?.text}`);
    await p2.goto(BASE + link);
    await p2.locator('.ew-notice--ok', { hasText: addr }).waitFor();
    assert.equal(new URL(p2.url()).search, '', 'token left the address bar');
    await a11y('registration confirmed', p2);
    // sign in with the address
    await p2.locator('main a[href="/app/login?local=1"]').click();
    await p2.locator('input[name=username]').fill(addr);
    await p2.locator('input[type=password]').fill(pw);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    const me = await p2.evaluate(async () => (await (await __e2eFetch('/api/v1/auth/me')).json()).user);
    assert.equal(me?.email, addr);
    assert.ok(!me?.is_admin, 'no administrator');
  } finally {
    await ctx2.close();
    const lp = await call('GET', '/api/v1/admin/auth/login');
    await call('PUT', '/api/v1/admin/auth/login', { passkey_autofill: lp.passkey_autofill, auto_redirect: lp.auto_redirect, buttons: lp.buttons, registration: { enabled: false, domains: [], groups: [] } });
    await call('PUT', '/api/v1/admin/settings', { mail: prevMail.config.mail });
    smtp.close();
  }
});

test('forgot your password: link by e-mail, new password, switch off in the administration', async () => {
  const smtp = await smtpFake();
  const prevMail = await call('GET', '/api/v1/admin/settings');
  await call('PUT', '/api/v1/admin/settings', { mail: { ...prevMail.config.mail, enabled: true, transport: 'smtp', from: prevMail.config.mail.from || 'wiki@example.invalid',
    smtp: { ...prevMail.config.mail.smtp, host: '127.0.0.1', port: smtp.port, security: 'none', username: '', password: '' } } });
  const addr = `self${run}@example.invalid`; // created by the registration test
  const pw = `Neu-Gesetzt-${run}!`;
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`password reset: ${e.message}`));
  try {
    await p2.goto(BASE + '/app/login');
    await p2.getByRole('link', { name: /^(forgot your password\?|passwort vergessen\?)$/i }).click();
    // (if this fails: where the page went and what it shows)
    await p2.locator('input[name=email]').waitFor().catch(async (e) => {
      throw new Error(`no form to ask for the link at ${p2.url()}: ${(await p2.locator('main').innerText().catch(() => '?')).slice(0, 300)} (${e.message.split('\n')[0]})`);
    });
    await a11y('forgot password form', p2);
    await p2.locator('input[name=email]').fill(addr);
    await p2.getByRole('button', { name: /^(send link|link senden)$/i }).click();
    await p2.locator('.ew-notice--ok', { hasText: addr }).waitFor();
    // the mail goes out in the background (same answer for every address)
    const deadline = Date.now() + 15000;
    let mail;
    while (!(mail = smtp.mails.find((m) => m.to.includes(addr))) && Date.now() < deadline) await p2.waitForTimeout(50);
    const link = /\/app\/password-reset\/confirm\?token=[A-Za-z0-9_-]+/.exec(mail?.text ?? '')?.[0];
    assert.ok(link, `link in the e-mail: ${mail?.text}`);
    await p2.goto(BASE + link);
    await p2.locator('input[name=new-password]').waitFor();
    assert.equal(new URL(p2.url()).search, '', 'token left the address bar');
    await a11y('new password form', p2);
    await p2.locator('input[name=new-password]').fill(pw);
    await p2.locator('input[name=new-password-2]').fill(pw);
    await p2.getByRole('button', { name: /^(save password|passwort speichern)$/i }).click();
    await p2.locator('.ew-notice--ok').waitFor();
    await p2.locator('main a[href="/app/login?local=1"]').click();
    await p2.locator('input[name=username]').fill(addr);
    await p2.locator('input[type=password]').fill(pw);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    // switched off in the administration: no link any more
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    const form = page.locator('form[aria-labelledby="ew-login-admin-h"]');
    await form.getByLabel(/^(offer .forgot your password|„passwort vergessen)/i).uncheck();
    await form.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-toasts', { hasText: /sign-in page is saved|anmeldeseite ist gespeichert/i }).waitFor();
    assert.equal((await call('GET', '/api/v1/admin/auth/login')).password_reset, false);
    const guest = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
    try {
      const g = await guest.newPage();
      await g.goto(BASE + '/app/login');
      await g.locator('input[name=username]').waitFor();
      assert.equal(await g.getByRole('link', { name: /^(forgot your password\?|passwort vergessen\?)$/i }).count(), 0);
    } finally { await guest.close(); }
  } finally {
    await ctx2.close();
    const lp = await call('GET', '/api/v1/admin/auth/login');
    await call('PUT', '/api/v1/admin/auth/login', { ...lp, providers: undefined, registration_here: undefined, mail_ready: undefined, password_reset: true });
    await call('PUT', '/api/v1/admin/settings', { mail: prevMail.config.mail });
    smtp.close();
  }
});

test('a decision signed with a passkey, its verification and the verify page', async () => {
  const name = `sig${run}`;
  const pw = 'Sig-Passw0rd-1!x';
  await call('POST', '/api/v1/admin/users', { username: name, password: pw, display_name: `Signer ${run}` });
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Signed ${run}` } })).id;
  await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'authenticated', permissions: 1 });
  const wf = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Contract ${run}`, body: {
    description: 'E2E', fields: [{ id: 'amount', label: 'Amount', type: 'number' }],
    steps: [
      { id: 'check', name: 'Check', type: 'task', sign: 'advanced', assignees: [{ type: 'user', value: name }],
        actions: [{ id: 'ok', label: 'Agree', next: 'done', note: 'optional' }] },
      { id: 'done', name: 'Done', type: 'end', outcome: 'success' }] } });
  const x = await call('POST', `/api/v1/x/workflow.process/elements/${wf.id}/instances`, { data: { amount: 1200 } });
  // the editor offers the signature of the step
  await page.goto(`${BASE}/e/${wf.id}/edit`);
  await idle();
  assert.equal(await page.locator('.ewf-step-row').first().getByLabel(/^(signature of the decisions|signatur der entscheidungen)/i).inputValue(), 'advanced');
  await a11y('workflow editor with signature');
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`signer: ${e.message}`));
  try {
    const cdp = await ctx2.newCDPSession(p2);
    await cdp.send('WebAuthn.enable');
    await cdp.send('WebAuthn.addVirtualAuthenticator', { options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } });
    await p2.goto(BASE + '/app/login');
    await p2.getByLabel(/user ?name|benutzername/i).fill(name);
    await p2.getByLabel(/^(password|passwort)/i).fill(pw);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    // without a passkey the decision cannot be signed yet
    await p2.goto(`${BASE}/e/${wf.id}?case=${x.id}`);
    await p2.locator('dialog[open]').getByRole('button', { name: /^agree$/i }).click();
    await p2.getByText(/cannot sign this decision yet|noch nicht signieren/i).waitFor();
    await a11y('decision without a way to sign', p2);
    // set up the passkey in the profile
    await p2.goto(BASE + '/app/profile');
    await p2.getByRole('button', { name: /^(add security key|sicherheitsschlüssel hinzufügen)$/i }).click();
    const kd = p2.locator('dialog[open]');
    await kd.getByLabel(/^name/i).fill('Virtual');
    await kd.locator('button[type=submit]').click();
    await kd.waitFor({ state: 'detached' });
    // sign the decision
    await p2.goto(`${BASE}/e/${wf.id}?case=${x.id}`);
    await p2.locator('dialog[open]').getByRole('button', { name: /^agree$/i }).click();
    const form = p2.locator('dialog[open] form');
    await form.getByText(/you sign with|sie signieren mit/i).waitFor();
    await form.getByLabel(/^(note|notiz)/i).fill('Checked against the offer');
    await a11y('decision with signature', p2);
    await form.getByRole('button', { name: /^(sign and agree|signieren und agree)$/i }).click();
    await form.waitFor({ state: 'detached' });
    const done = await call('GET', `/api/v1/x/workflow.process/instances/${x.id}`);
    assert.equal(done.status, 'done');
    const sig = done.events.find((e) => e.action === 'ok')?.signature;
    assert.ok(sig, 'the decision carries its signature');
    // the evidence: valid, checks listed, export
    await p2.goto(`${BASE}/e/${wf.id}?case=${x.id}`);
    await p2.locator('dialog[open]').getByRole('button', { name: /^(signed – check|signiert – prüfen)$/i }).click();
    const sd = p2.locator('dialog[open]', { has: p2.getByRole('heading', { name: /^(signature|signatur)$/i }) });
    await sd.getByText(/the signature is valid|die signatur ist gültig/i).waitFor();
    await sd.getByText(/ml-dsa-65/i).waitFor();
    await a11y('signature verification', p2);
    const exp = await p2.evaluate(async (id) => (await __e2eFetch(`/api/v1/signatures/${id}/export`)).text(), sig);
    assert.match(exp, /"public_key"/);
    // the verify page: the export is valid, a changed one is not
    await p2.goto(BASE + '/app/signatures/verify');
    await a11y('verify page', p2);
    await p2.getByLabel(/^(exported signature|exportierte signatur)/i).setInputFiles({ name: 'sig.json', mimeType: 'application/json', buffer: Buffer.from(exp) });
    await p2.getByText(/the signature is valid|die signatur ist gültig/i).waitFor();
    const bad = JSON.parse(exp);
    bad.record.decision.note = 'Something else';
    await p2.getByLabel(/^(exported signature|exportierte signatur)/i).setInputFiles({ name: 'bad.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(bad)) });
    await p2.getByText(/the signature is not valid|die signatur ist nicht gültig/i).waitFor();
    await a11y('verify page with an invalid signature', p2);
  } finally {
    await ctx2.close();
  }
});

test('the simple editor as personal choice', async () => {
  await call('PUT', '/api/v1/me', { prefs: { editor: 'simple' } });
  try {
    const prefs = await call('GET', '/api/v1/me/prefs');
    assert.equal(prefs.prefs.editor, 'simple');
    await newPage('core.html', `Simple ${run}`);
    const ed = page.locator('.ewh-editable');
    await ed.click();
    await page.keyboard.type(`Simple text koala${run}`);
    await page.getByRole('button', { name: /^bold$|^fett$/i }).click();
    await page.keyboard.type(' bold');
    await a11y('simple editor');
    const id = await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
    await idle();
    assert.match(await page.locator('.ew-content').first().innerText(), new RegExp(`koala${run}`));
    // saved as Markdown, whichever editor was used
    const el = await call('GET', `/api/v1/elements/${id}?edit=1`);
    assert.equal(el.body.format, 'markdown');
    assert.match(el.body.source, new RegExp(`koala${run}`));
    assert.match(el.body.source, /\*\*\s*bold\s*\*\*/);
    // unknown settings and values are refused (the browser logs the 400 responses)
    const logged = errors.length;
    await assert.rejects(call('PUT', '/api/v1/me', { prefs: { editor: 'fancy' } }));
    await assert.rejects(call('PUT', '/api/v1/me', { prefs: { nope: 'x' } }));
    await page.waitForTimeout(100);
    errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 400/.test(e)));
  } finally {
    await call('PUT', '/api/v1/me', { prefs: { editor: '' } });
  }
});

test('hint on long sentences: offered by the site, chosen by the person, marks without changing the text', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config;
  const long = 'This sentence is written on purpose with many more words than the limit allows, so the hint shows it as a long sentence today.';
  const source = `Short start.\n\n${long}\n\nThe Donaudampfschifffahrtsgesellschaft sails with \`AVeryLongIdentifierInCodeIsNotCounted\`.\n\n\`\`\`\n${long}\n\`\`\`\n`;
  const pick = (re) => page.getByRole('combobox', { name: re });
  const RH_PROFILE = /^(hint on long sentences|hinweis auf lange sätze)$/i;
  const summary = page.locator('.ew-rh-summary');
  try {
    // off by default: no choice in the profile, no hint in the editor
    await page.goto(`${BASE}/app/profile`);
    await idle();
    assert.equal(await pick(RH_PROFILE).count(), 0, 'no choice while the site has it off');
    // the administration offers it
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    await pick(/^(hint|hinweis)$/i).selectOption('offered');
    await a11y('settings with the readability hint');
    await page.locator('form').filter({ has: pick(/^(hint|hinweis)$/i) }).getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-toast', { hasText: /saved|gespeichert/i }).first().waitFor();
    assert.equal((await call('GET', '/api/v1/site')).readability.mode, 'offered');
    // offered: still off for the person until switched on in the profile
    await page.goto(`${BASE}/app/profile`);
    await idle();
    await pick(RH_PROFILE).selectOption('on');
    await page.locator('form').filter({ has: pick(RH_PROFILE) }).getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-toast', { hasText: /saved|gespeichert/i }).first().waitFor();
    await a11y('profile with the readability hint');
    const p = await call('GET', '/api/v1/me/prefs');
    assert.equal(p.prefs.readability, 'on');
    assert.equal(p.readability.active, true);

    // the visual editor: a long sentence and a long word marked; code is not counted
    const cat = await m6Category();
    const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Readability ${run}`, body: { format: 'markdown', source } });
    await page.goto(`${BASE}/e/${el.id}/edit`);
    await idle();
    await summary.filter({ hasText: /1 long sentence, 1 long word|1 langer satz, 1 langes wort/i }).waitFor();
    const ed = page.locator('.ewe-prose');
    assert.equal(await ed.locator('.ewe-rh-sentence').count(), 1, 'the long sentence is marked (not the one in the code block)');
    assert.equal(await ed.locator('.ewe-rh-word').innerText(), 'Donaudampfschifffahrtsgesellschaft');
    assert.ok((await ed.getAttribute('aria-describedby')).split(' ').includes(await summary.getAttribute('id')), 'the summary describes the editor');
    assert.equal(await page.locator('.ew-rh [aria-live], .ew-rh [role=status], .ew-rh[aria-live]').count(), 0, 'not announced while typing');
    // the list on demand: the places, and a place selects its text
    const toggle = page.getByRole('button', { name: /^(show places|stellen zeigen)$/i });
    await toggle.click();
    assert.equal(await toggle.getAttribute('aria-expanded'), 'true');
    const places = page.getByRole('region', { name: /^(long sentences and words|lange sätze und wörter)$/i }).getByRole('button');
    assert.equal(await places.count(), 2);
    await a11y('editor with the readability hint and its list');
    await places.first().click();
    assert.match(await page.evaluate(() => document.getSelection()?.toString() ?? ''), /^This sentence is written on purpose/);
    // typing changes the summary (after a pause), the list keeps its height
    const height = await page.locator('.ew-rh').evaluate((x) => x.getBoundingClientRect().height);
    await ed.locator('p', { hasText: 'Short start.' }).click();
    await page.keyboard.press('End');
    await page.keyboard.type(` ${long}`);
    await summary.filter({ hasText: /2 long sentences|2 lange sätze/i }).waitFor();
    assert.equal(await page.locator('.ew-rh').evaluate((x) => x.getBoundingClientRect().height), height, 'the hint keeps its height');
    // the Markdown source: the places only (no marks in the text)
    await page.getByRole('button', { name: /^(markdown mode|markdown-modus)$/i }).click();
    await summary.filter({ hasText: /2 long sentences, 1 long word|2 lange sätze, 1 langes wort/i }).waitFor();
    await page.getByRole('button', { name: /^(visual mode|visueller modus)$/i }).click();
    // saved without any trace of the marks
    await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
    const saved = (await call('GET', `/api/v1/elements/${el.id}?edit=1`)).body.source;
    assert.ok(!/ewe-rh|ew-rh/.test(saved), 'no marks in the saved text');
    assert.equal(saved.split(long).length - 1, 3, 'the text as written');
    // the dark scheme
    await call('PUT', '/api/v1/scheme', { scheme: 'dark' });
    try {
      await page.goto(`${BASE}/e/${el.id}/edit`);
      await idle();
      await summary.filter({ hasText: /2 long sentences|2 lange sätze/i }).waitFor();
      await page.getByRole('button', { name: /^(show places|stellen zeigen)$/i }).click();
      await a11y('editor with the readability hint, dark');
    } finally { await call('PUT', '/api/v1/scheme', { scheme: '' }); }
    // nothing moves while the editing page loads with the hint
    const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 }, storageState: await page.context().storageState() });
    try {
      const r = await layoutShift(ctx, `${BASE}/e/${el.id}/edit`);
      assert.ok(r.sum < CLS_LIMIT, `layout shift ${r.sum.toFixed(3)}: ${r.text}`);
    } finally { await ctx.close(); }

    // the simple editor: marks drawn by the browser, the text unchanged
    await call('PUT', '/api/v1/me', { prefs: { editor: 'simple' } });
    await page.goto(`${BASE}/e/${el.id}/edit`);
    await idle();
    await page.locator('.ewh-editable').waitFor();
    await summary.filter({ hasText: /2 long sentences, 1 long word|2 lange sätze, 1 langes wort/i }).waitFor();
    assert.equal(await page.evaluate(() => globalThis.CSS?.highlights?.get('ew-rh-sentence')?.size), 2);
    assert.equal(await page.locator('.ewh-editable [class*="rh"]').count(), 0, 'no elements added to the text');
    await a11y('simple editor with the readability hint');

    // on for everybody: the person switches it off for themselves
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before.ui, readability: { mode: 'on' } } });
    await call('PUT', '/api/v1/me', { prefs: { readability: 'off', editor: '' } });
    await page.goto(`${BASE}/e/${el.id}/edit`);
    await idle();
    await page.locator('.ewe-prose').waitFor();
    assert.equal(await page.locator('.ew-rh').count(), 0, 'switched off by the person');
  } finally {
    await call('PUT', '/api/v1/me', { prefs: { readability: '', editor: '' } });
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui });
  }
});

test('workflow: HR application from template, start and handle a case', async () => {
  // the meta data of the editor arrives after the template is chosen: the
  // editor draws again and must keep the choice (regression: "Use template"
  // then did nothing)
  let release;
  const held = new Promise((r) => { release = r; });
  await page.route('**/api/v1/x/workflow.process/meta', async (route) => { await held; await route.continue(); }, { times: 1 });
  await newPage('workflow.process', `Application ${run}`);
  await page.locator('.ewf-template:not(.ewf-add-step) select').selectOption('hr');
  const meta = page.waitForResponse((r) => r.url().endsWith('/api/v1/x/workflow.process/meta'));
  release();
  await meta;
  await page.waitForFunction(() => document.querySelector('.ewf-template:not(.ewf-add-step) select')?.value === 'hr');
  await page.getByRole('button', { name: /use template|vorlage verwenden/i }).click();
  await page.waitForFunction(() => document.querySelectorAll('.ewf-step-row').length >= 4);
  assert.ok(await page.locator('.ewf-step-row--email').count() >= 2, 'template contains e-mail steps');
  await a11y('workflow editor');
  // add an approval step and change its type to a condition
  await page.locator('.ewf-add-step select').selectOption('approval');
  await page.getByRole('button', { name: /^(add step|schritt hinzufügen)$/i }).click();
  await page.waitForSelector('.ewf-step-row--approval');
  const last = page.locator('.ewf-step-row').last();
  await last.locator('.ewf-step-type').selectOption('condition');
  await page.waitForSelector('.ewf-step-row--condition');
  await a11y('workflow editor with approval and condition steps');
  await page.locator('.ewf-step-row').last().getByRole('button', { name: /^(delete|löschen)/i }).last().click();
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  await page.waitForSelector('.ewf-cases');
  await a11y('workflow page');
  // only the assignees of a step carry it out: make the test user a member of the group hr
  const me = await call('GET', '/api/v1/auth/me');
  const groups = await call('GET', '/api/v1/groups');
  let hr = groups.find((g) => g.name === 'hr');
  if (!hr) hr = { id: (await call('POST', '/api/v1/admin/groups', { name: 'hr' })).id };
  if (!me.user.groups.includes(hr.id)) await call('PUT', `/api/v1/admin/users/${me.user.id}`, { groups: [...me.user.groups, hr.id] });
  await page.getByRole('button', { name: /start new case|neuen vorgang starten/i }).click();
  const form = page.locator('dialog[open]');
  await form.waitFor();
  await form.getByLabel(/full name|vor- und nachname/i).fill(`Ada ${run}`);
  await form.getByLabel(/^e-mail/i).fill('ada@example.com');
  await form.getByLabel(/^(position|stelle)/i).selectOption({ index: 1 });
  await form.locator('input[type=file]').setInputFiles({ name: 'cv.pdf', mimeType: 'application/pdf', buffer: Buffer.from('%PDF-1.4\n%%EOF\n') });
  await form.getByLabel(/agree|zustimme/i).check();
  await a11y('workflow start form');
  await form.locator('button[type=submit]').click();
  // the new case opens in a dialog
  await page.waitForFunction((t) => document.querySelector('dialog[open] h2')?.textContent?.includes(t), `Ada ${run}`);
  await a11y('workflow case dialog');
  await page.locator('dialog[open]').getByRole('button', { name: /invite to interview|zum gespräch einladen/i }).click();
  const note = page.locator('dialog[open] form');
  await note.waitFor();
  await note.locator('button[type=submit]').click();
  await page.waitForFunction(() => /interview|gespräch/i.test(document.querySelector('.ewf-cases tbody')?.textContent ?? ''));
  await page.goto(BASE + '/app/tasks');
  await idle();
  await page.waitForSelector('main h1');
  await a11y('my tasks');
});

test('workflow 2: automatic steps, deadline, triggers and a signed webhook really work', async () => {
  // an own category: the trigger "new page here" plus the step "create a page
  // here" form a chain (stopped after 5 links) that keeps adding pages in the
  // background; in a shared category those pages leaked into other tests
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Workflow 2 ${run}` } })).id;
  const job = (name) => call('POST', `/api/v1/admin/jobs/${name}/run`, {});
  const me = await call('GET', '/api/v1/auth/me');
  const wf = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Onboarding ${run}`, body: {
    description: 'E2E', fields: [{ id: 'name', label: 'Name', type: 'text', required: true }, { id: 'amount', label: 'Amount', type: 'number' }],
    triggers: [
      { id: 'pages', type: 'content', name: 'New pages', title: '{{trigger.object.title}}', sources: `category:${cat}`, events: ['create'], data: { name: '{{trigger.object.title}}', amount: '1' } },
      { id: 'hook', type: 'webhook', name: 'Shop', title: '{{trigger.data.who}}', data: { name: '{{trigger.data.who}}', amount: '{{trigger.data.n}}' } }],
    steps: [
      { id: 'calc', name: 'Compute', type: 'set', next: 'note', set: [{ field: 'total', formula: 'amount * 2' }] },
      { id: 'note', name: 'Message', type: 'notify', next: 'mk', notify: { to: 'starter', channel: 'inbox', subject: `Case {{case.title}} ${run}` } },
      { id: 'mk', name: 'Page', type: 'create', next: 'check', create: { category: cat, title: `Welcome {{field.name}} ${run}`, store_url: 'page' } },
      { id: 'check', name: 'Check', assignees: [{ type: 'starter', value: '' }], actions: [{ id: 'ok', label: 'Done', next: 'done' }],
        deadline: { days: 3, workdays: true, warn: [24], escalate: { action: 'notify', notify: { to: 'starter', subject: 'late', channel: 'inbox' } } } },
      { id: 'done', name: 'Finished', type: 'end', outcome: 'success' }] } });
  // the editor shows triggers, deadline and the new steps accessibly
  await page.goto(`${BASE}/e/${wf.id}/edit`);
  await idle();
  await page.locator('#ewf-triggers-h').waitFor();
  await page.getByRole('button', { name: /^(create secret|geheimnis erzeugen)$/i }).click();
  const secret = await page.getByLabel(/^(secret|geheimnis)$/i).inputValue();
  assert.equal(secret.length, 64, 'the secret is shown once');
  await a11y('workflow 2 editor with triggers and secret');
  // start a case with the start form; the automatic steps run in the worker
  await page.goto(`${BASE}/e/${wf.id}`);
  await idle();
  await page.getByRole('button', { name: /start new case|neuen vorgang starten/i }).click();
  const form = page.locator('dialog[open]');
  await form.getByLabel(/^name/i).fill(`Ada ${run}`);
  await form.getByLabel(/^amount/i).fill('21');
  await form.locator('button[type=submit]').click();
  await page.waitForFunction((t) => document.querySelector('dialog[open] h2')?.textContent?.includes(t), `Ada ${run}`);
  await page.keyboard.press('Escape');
  await job('workflow.process.timers');
  const list = await call('GET', `/api/v1/x/workflow.process/elements/${wf.id}/instances`);
  const mine = list.instances.find((x) => x.title === `Ada ${run}`);
  assert.ok(mine, 'case started');
  const x = await call('GET', `/api/v1/x/workflow.process/instances/${mine.id}`);
  assert.equal(x.step, 'check', `case waits in the task: ${JSON.stringify(x)}`);
  assert.equal(x.data.total, '42');
  assert.match(String(x.data.page), /\/e\/\d+$/, 'page created');
  assert.ok(x.due_at, 'deadline set');
  const inbox = await call('GET', '/api/v1/me/inbox');
  assert.ok(inbox.items.some((n) => n.title === `Case Ada ${run} ${run}`), 'message of the notify step');
  // the task in the case dialog: values of the steps, deadline, action
  await page.reload();
  await idle();
  await page.locator('.ewf-cases').getByRole('button', { name: `Ada ${run}`, exact: true }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByText(/deadline|frist/i).first().waitFor();
  await a11y('workflow 2 case with deadline and values');
  // the administrator changes the deadline, with "find a time" for the
  // people of the step (here the starter, who did not share busy times)
  await dlg.getByRole('button', { name: /^(change deadline|frist ändern) …$/i }).click();
  const dd = page.locator('dialog[open]').last();
  const newDue = new Date(Date.now() + 9 * 24 * 3600 * 1000);
  const ymd = `${newDue.getFullYear()}-${String(newDue.getMonth() + 1).padStart(2, '0')}-${String(newDue.getDate()).padStart(2, '0')}`;
  await dd.getByLabel(/^(day|tag)/i).fill(ymd);
  await dd.getByLabel(/^(time|uhrzeit)/i).fill('15:30');
  await dd.locator('summary', { hasText: /find a time for the deadline|zeit für die frist finden/i }).click();
  await dd.getByRole('button', { name: /^(show busy times|belegte zeiten zeigen)$/i }).click();
  await dd.locator('.ew-find-people li').first().waitFor();
  await a11y('workflow 2 change of a deadline with find a time');
  const moved = page.waitForResponse((r) => r.url().endsWith(`/instances/${mine.id}/deadline`) && r.request().method() === 'POST');
  await dd.locator('button[type=submit]').click();
  assert.equal((await moved).status(), 200, 'deadline changed');
  await page.locator('.ew-toast', { hasText: /deadline changed|frist geändert/i }).first().waitFor();
  const movedCase = await call('GET', `/api/v1/x/workflow.process/instances/${mine.id}`);
  assert.equal(new Date(movedCase.due_at).getTime(), new Date(`${ymd}T15:30`).getTime(), 'the new deadline');
  assert.ok(movedCase.events.some((ev) => ev.action === 'deadline'), 'the change is in the history');
  await page.locator('dialog[open]').getByRole('button', { name: /^done$/i }).waitFor();
  await dlg.getByRole('button', { name: /^done$/i }).click();
  await page.locator('dialog[open] form button[type=submit]').click();
  await page.waitForFunction(() => !document.querySelector('dialog[open] form'));
  assert.equal((await call('GET', `/api/v1/x/workflow.process/instances/${mine.id}`)).status, 'done');
  // trigger: the page created by the case started another case (content trigger) – and a new page too
  await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Trigger page ${run}`, body: { format: 'html', source: '<p>x</p>' } });
  // the change reaches the queue right after its commit; the worker decides
  const started = async (title) => {
    for (let i = 0; i < 10; i++) {
      await job('workflow.process.triggers');
      await job('workflow.process.timers');
      const r = await call('GET', `/api/v1/x/workflow.process/elements/${wf.id}/instances`);
      const c = r.instances.find((y) => y.title === title);
      if (c) return c;
      await page.waitForTimeout(300);
    }
    return null;
  };
  assert.ok(await started(`Trigger page ${run}`), 'content trigger started a case');
  // signed webhook from another system (no session, no CSRF header)
  const body = JSON.stringify({ who: `Hook ${run}`, n: 5 });
  const ts = String(Math.floor(Date.now() / 1000));
  const sig = createHmac('sha256', secret).update(`${ts}.${body}`).digest('hex');
  const url = `${BASE}/api/v1/x/workflow.process/hooks/${wf.id}/pages`;
  const hook = `${BASE}/api/v1/x/workflow.process/hooks/${wf.id}/hook`;
  const post = (u, s) => globalThis.fetch(u, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Ewiki-Timestamp': ts, 'X-Ewiki-Signature': `sha256=${s}` }, body });
  assert.equal((await post(hook, '0'.repeat(64))).status, 403, 'wrong signature');
  assert.equal((await post(url, sig)).status, 403, 'not a webhook trigger');
  assert.equal((await post(hook, sig)).status, 202, 'signed webhook accepted');
  const hooked = await started(`Hook ${run}`);
  assert.ok(hooked, 'webhook started a case');
  assert.equal((await call('GET', `/api/v1/x/workflow.process/instances/${hooked.id}`)).data.total, '10');
  assert.ok(me.user.id > 0);
  // a date of the start form that sets a deadline: "find a time" with the
  // people of that step, a proposal takes its day
  const dated = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Dated ${run}`, body: {
    fields: [{ id: 'until', label: 'Answer until', type: 'date' }],
    steps: [{ id: 'answer', name: 'Answer', assignees: [{ type: 'starter' }], actions: [{ id: 'ok', label: 'OK', next: 'end' }], deadline: { field: 'until' } },
      { id: 'end', name: 'End', type: 'end', outcome: 'success' }] } });
  await page.goto(`${BASE}/e/${dated.id}`);
  await idle();
  await page.getByRole('button', { name: /start new case|neuen vorgang starten/i }).click();
  const sf = page.locator('dialog[open]');
  await sf.locator('summary', { hasText: /find a time for the deadline|zeit für die frist finden/i }).click();
  await sf.getByRole('button', { name: /^(show busy times|belegte zeiten zeigen)$/i }).click();
  await sf.locator('.ew-find-people li').first().waitFor();
  await a11y('workflow start form with find a time for a deadline', page);
  await page.keyboard.press('Escape');
});

test('workflow 2: parallel branches, form of a step, hand-over and deputy', async () => {
  const cat = await m6Category();
  const job = (name) => call('POST', `/api/v1/admin/jobs/${name}/run`, {});
  const me = await call('GET', '/api/v1/auth/me');
  const other = `dep${run}`;
  await call('POST', '/api/v1/admin/users', { username: other, password: 'Dep-Passw0rd-1!', display_name: `Deputy ${run}` });
  const wf = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Contracts ${run}`, body: {
    description: 'E2E', fields: [{ id: 'contract', label: 'Contract', type: 'text', required: true }, { id: 'departments', label: 'Departments', type: 'textarea', required: true },
      { id: 'note', label: 'Review note', type: 'textarea', later: true }],
    steps: [
      { id: 'par', name: 'Reviews', type: 'parallel', next: 'decide', parallel: { branches: ['review'], for_each: 'departments' } },
      { id: 'review', name: 'Review', assignees: [{ type: 'starter', value: '' }], actions: [{ id: 'ok', label: 'Reviewed', next: 'decide' }], form: [{ field: 'note', mode: 'required' }] },
      { id: 'decide', name: 'Decide', assignees: [{ type: 'starter', value: '' }], actions: [{ id: 'sign', label: 'Sign', next: 'done' }] },
      { id: 'done', name: 'Finished', type: 'end', outcome: 'success' }] } });
  // the editor shows the parallel step and the form of the step
  await page.goto(`${BASE}/e/${wf.id}/edit`);
  await idle();
  await page.locator('.ewf-step-row--parallel').waitFor();
  await page.locator('.ewf-step-row').nth(1).locator('summary', { hasText: /form of this step|formular dieses schritts/i }).click();
  await a11y('workflow editor with parallel step and step form');
  const c = await call('POST', `/api/v1/x/workflow.process/elements/${wf.id}/instances`, { data: { contract: `NDA ${run}`, departments: 'Legal\nPurchasing' } });
  await job('workflow.process.timers');
  const tasks = (await call('GET', '/api/v1/x/workflow.process/tasks')).tasks.filter((x) => x.title.startsWith(`NDA ${run} – `));
  assert.equal(tasks.length, 2, 'one branch per department');
  // the parent shows its branches
  await page.goto(`${BASE}/e/${wf.id}?case=${c.id}`);
  await idle();
  await page.locator('dialog[open] .ewf-branches li').nth(1).waitFor();
  await a11y('case with branches');
  await page.keyboard.press('Escape');
  // a branch task: the form of the step asks for the note; hand-over dialog
  await page.goto(`${BASE}/app/tasks`);
  await idle();
  await page.getByRole('button', { name: tasks[0].title }).click();
  let dlg = page.locator('dialog[open]');
  await dlg.getByRole('button', { name: /^(hand over|weitergeben)/i }).click();
  let form = page.locator('dialog[open] form');
  await form.getByLabel(/person who takes over|person, die übernimmt/i).waitFor();
  await a11y('hand-over dialog');
  await page.keyboard.press('Escape');
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: tasks[0].title }).click();
  dlg = page.locator('dialog[open]');
  await dlg.getByRole('button', { name: /^reviewed$/i }).click();
  form = page.locator('dialog[open] form');
  await form.locator('button[type=submit]').click();
  await form.getByText(/review note|notiz/i).first().waitFor(); // required field of the step
  await form.getByLabel(/^review note/i).fill('fine');
  await a11y('decision with the form of the step');
  await form.locator('button[type=submit]').click();
  await page.waitForFunction(() => !document.querySelector('dialog[open] form'));
  await call('POST', `/api/v1/x/workflow.process/instances/${tasks[1].id}/actions`, { action: 'ok', data: { note: 'ok too' } });
  await job('workflow.process.timers');
  const x = await call('GET', `/api/v1/x/workflow.process/instances/${c.id}`);
  assert.equal(x.step, 'decide', `after both branches: ${x.step}`);
  // deputy in "My tasks"
  await page.goto(`${BASE}/app/tasks`);
  await idle();
  await page.getByLabel(/deputy \(user name\)|vertretung \(benutzername\)/i).fill(other);
  const until = new Date(Date.now() + 7 * 864e5).toISOString().slice(0, 10);
  await page.getByLabel(/^(until|bis)/i).fill(until);
  await page.getByRole('button', { name: /^(save deputy|vertretung speichern)$/i }).click();
  await page.getByRole('button', { name: /^(end the deputyship|vertretung beenden)$/i }).waitFor();
  await a11y('my tasks with deputy');
  await page.getByRole('button', { name: /^(end the deputyship|vertretung beenden)$/i }).click();
  await page.getByRole('button', { name: /^(save deputy|vertretung speichern)$/i }).waitFor();
  assert.ok(me.user.id > 0);
});

test('workflow 2: decision links in e-mails, test run, evaluation and retention options', async () => {
  await m6Category();
  // an own category that every signed-in user may read (the addressee must see the case)
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Flows ${run}` } })).id;
  await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'authenticated', permissions: 1 });
  const job = (name) => call('POST', `/api/v1/admin/jobs/${name}/run`, {});
  // a real e-mail delivery: a small SMTP server receives the task e-mail
  const smtp = await smtpFake();
  const prevMail = await call('GET', '/api/v1/admin/settings');
  await call('PUT', '/api/v1/admin/settings', { mail: { ...prevMail.config.mail, enabled: true, transport: 'smtp', from: prevMail.config.mail.from || 'wiki@example.invalid',
    smtp: { ...prevMail.config.mail.smtp, host: '127.0.0.1', port: smtp.port, security: 'none', username: '', password: '' } } });
  const who = `lnk${run}`;
  await call('POST', '/api/v1/admin/users', { username: who, password: 'Lnk-Passw0rd-1!', display_name: `Linda ${run}`, email: `${who}@example.invalid` });
  // the administrator allows decisions from e-mails without signing in
  await page.goto(`${BASE}/app/admin/workflow`);
  await idle();
  const allow = page.getByLabel(/decisions from e-mails without signing in|entscheidungen aus e-mails ohne anmeldung/i);
  await allow.check();
  await a11y('workflow admin page');
  await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.waitForFunction(async () => (await (await __e2eFetch('/api/v1/admin/settings')).json()).config.plugin_settings?.['workflow.process']?.links_without_login === true);
  try {
    const wf = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Leave ${run}`, body: {
      description: 'E2E', links: true, link_hours: 48, retention: { days: 365, mode: 'anonymize' }, fields: [{ id: 'reason', label: 'Reason', type: 'text', required: true }],
      steps: [
        { id: 'mail', name: 'Inform', type: 'email', next: 'check', email: { to: 'outside@example.invalid', subject: 'Hi', body: 'x' } },
        { id: 'check', name: 'Check', assignees: [{ type: 'user', value: who }], actions: [{ id: 'ok', label: 'Agree', next: 'done' }, { id: 'no', label: 'Refuse', next: 'done', note: 'required' }] },
        { id: 'done', name: 'Finished', type: 'end', outcome: 'success' }] } });
    // the editor shows the options of the process
    await page.goto(`${BASE}/e/${wf.id}/edit`);
    await idle();
    await page.getByLabel(/decision links in task e-mails|entscheidungslinks in aufgaben-e-mails/i).waitFor();
    assert.equal(await page.getByLabel(/keep completed cases|abgeschlossene fälle aufbewahren/i).inputValue(), '365');
    assert.equal(await page.getByLabel(/^(links valid for|links gültig für)/i).inputValue(), '2');
    await a11y('workflow editor options');
    // a case: the task e-mail carries one link per decision
    const c = await call('POST', `/api/v1/x/workflow.process/elements/${wf.id}/instances`, { data: { reason: `Holiday ${run}` } });
    const out = await call('GET', `/api/v1/admin/mail/outbox?q=${encodeURIComponent(`${who}@example.invalid`)}`);
    assert.ok(out[0], 'task e-mail queued');
    // administrators never see the token, only the recipient gets it
    const shown = (await call('GET', `/api/v1/admin/mail/outbox/${out[0].id}`)).body;
    assert.match(shown, /\/workflow\/link\?t=\[hidden\]/, `outbox hides the link: ${shown}`);
    await job('mail');
    const body = smtp.mails.find((m) => m.to.includes(`${who}@example.invalid`))?.text ?? '';
    const tok = (body.split('\n').find((l) => l.startsWith('- Agree: ')) ?? '').split('?t=')[1]?.trim();
    assert.ok(tok, `link in the delivered e-mail: ${body}`);
    assert.ok(!(await call('GET', `/api/v1/admin/mail/outbox/${out[0].id}`)).body.includes(tok), 'token gone after delivery');
    // signed in as someone else: the page says so and does not decide
    await page.goto(`${BASE}/app/workflow/link?t=${tok}`);
    await page.getByText(/sent to another person|an eine andere person/i).waitFor();
    assert.equal(new URL(page.url()).search, '', 'the token leaves the address bar');
    await a11y('decision link of another person');
    // without signing in: confirm the decision
    const guest = await browser.newPage({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
    try {
      await guest.goto(`${BASE}/app/workflow/link?t=${tok}`);
      const confirm = guest.getByRole('button', { name: /^(confirm|bestätigen): agree$/i });
      await confirm.waitFor();
      await guest.getByText(/valid until|gilt bis/i).waitFor();
      await a11y('decision link without signing in', guest);
      await confirm.click();
      await guest.getByText(/^(done|erledigt):/i).waitFor();
      await a11y('decision link done', guest);
      // once only
      await guest.goto(`${BASE}/app/workflow/link?t=${tok}`);
      await guest.getByRole('alert').waitFor();
    } finally { await guest.close(); }
    const x = await call('GET', `/api/v1/x/workflow.process/instances/${c.id}`);
    assert.equal(x.status, 'done', `decided by the link: ${x.status}`);
    // a test run from the page: all tasks come to the tester, nothing leaves the wiki
    await page.goto(`${BASE}/e/${wf.id}`);
    await idle();
    await page.getByRole('button', { name: /^(start test run|testlauf starten)$/i }).click();
    const form = page.locator('dialog[open] form');
    await form.getByLabel(/^reason/i).fill('Try');
    await a11y('test run start');
    await form.locator('button[type=submit]').click();
    const dlg = page.locator('dialog[open]');
    await dlg.locator('.ew-badge', { hasText: /test run|testlauf/i }).waitFor();
    await dlg.getByText(/skipped|übersprungen/i).waitFor();
    await dlg.getByRole('button', { name: /^agree$/i }).waitFor();
    await a11y('test run case');
    await page.keyboard.press('Escape');
    // the evaluation
    await page.locator('.ewf-stats summary').click();
    await page.locator('.ewf-stats table tbody tr').first().waitFor();
    await a11y('workflow evaluation');
  } finally {
    const s = await call('GET', '/api/v1/admin/settings');
    await call('PUT', '/api/v1/admin/settings', { mail: prevMail.config.mail,
      plugin_settings: { 'workflow.process': { ...(s.config.plugin_settings?.['workflow.process'] ?? {}), links_without_login: false } } });
    smtp.close();
  }
});

/** Creates a test CA and an S/MIME certificate for addr with OpenSSL; returns the files. */
function smimeFiles(addr) {
  const dir = mkdtempSync(join(tmpdir(), 'ewiki-smime-'));
  const ssl = (...a) => execFileSync('openssl', a, { cwd: dir, stdio: 'pipe' });
  ssl('req', '-x509', '-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:P-256', '-nodes', '-keyout', 'ca.key', '-out', 'ca.pem', '-days', '30',
    '-subj', '/CN=E2E S-MIME CA', '-addext', 'basicConstraints=critical,CA:TRUE', '-addext', 'keyUsage=critical,keyCertSign');
  ssl('req', '-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:P-256', '-nodes', '-keyout', 's.key', '-out', 's.csr', '-subj', '/CN=E2E Sender');
  writeFileSync(join(dir, 'ext.cnf'), `subjectAltName=email:${addr}\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=emailProtection\n`);
  ssl('x509', '-req', '-in', 's.csr', '-CA', 'ca.pem', '-CAkey', 'ca.key', '-CAcreateserial', '-out', 's.pem', '-days', '20', '-extfile', 'ext.cnf');
  ssl('pkcs12', '-export', '-inkey', 's.key', '-in', 's.pem', '-certfile', 'ca.pem', '-out', 's.p12', '-passout', 'pass:e2e-secret');
  return { dir, p12: join(dir, 's.p12'), ca: join(dir, 'ca.pem'), ssl };
}

test('S/MIME: certificate of the organisation in the administration, signed e-mails', async () => {
  const addr = `smime${run}@example.invalid`;
  const files = smimeFiles(addr);
  const smtp = await smtpFake();
  const prevMail = await call('GET', '/api/v1/admin/settings');
  await call('PUT', '/api/v1/admin/settings', { mail: { ...prevMail.config.mail, enabled: true, transport: 'smtp', from: addr,
    smtp: { ...prevMail.config.mail.smtp, host: '127.0.0.1', port: smtp.port, security: 'none', username: '', password: '' } } });
  let certID = 0;
  try {
    await page.goto(`${BASE}/app/admin/smime`);
    await idle();
    await page.getByRole('heading', { name: /certificates of the organisation|zertifikate der organisation/i }).waitFor();
    await a11y('S/MIME administration');
    await page.getByRole('button', { name: /^(upload certificate|zertifikat hochladen)$/i }).first().click();
    const dlg = page.locator('dialog[open]');
    await dlg.getByLabel(/^(file|datei)/i).setInputFiles(files.p12);
    await dlg.getByLabel(/^(password of the file|passwort der datei)/i).fill('e2e-secret');
    await dlg.getByLabel(/^(label|bezeichnung)/i).fill(`E2E ${run}`);
    await a11y('S/MIME upload dialog');
    await dlg.locator('button[type=submit]').click();
    await dlg.waitFor({ state: 'detached' });
    const row = page.locator('table tbody tr', { hasText: `E2E ${run}` });
    await row.waitFor();
    // valid for 20 days: shown as expiring soon
    await row.getByText(/in 20 (days|tagen)/i).waitFor();
    await a11y('S/MIME certificate list');
    const cert = (await call('GET', '/api/v1/x/signature.smime/certs?scope=org')).find((c) => c.label === `E2E ${run}`);
    certID = cert.id;
    // the details show the fingerprint to compare
    await row.getByRole('button', { name: /^details:/i }).click();
    const det = page.locator('dialog[open]');
    await det.getByText(cert.fingerprint).waitFor();
    await det.getByText(cert.serial).waitFor();
    // revocation: the test certificate names no revocation list or OCSP server
    await det.getByText(/revocation not checked yet|widerruf noch nicht geprüft/i).waitFor();
    await det.getByRole('button', { name: /^(check now|jetzt prüfen)$/i }).click();
    await page.locator('.ew-toast', { hasText: /could not be checked|ließ sich nicht prüfen/i }).first().waitFor();
    await a11y('S/MIME certificate details');
    await det.getByRole('button', { name: /close|schließen/i }).first().click();
    await det.waitFor({ state: 'detached' });
    // the test e-mail is signed, and OpenSSL verifies it with the CA
    await call('POST', '/api/v1/admin/mail/test', { to: `rcpt${run}@example.invalid` });
    const m = smtp.mails.find((x) => x.to.includes(`rcpt${run}@example.invalid`));
    assert.ok(m, 'test e-mail delivered');
    assert.match(m.raw, /multipart\/signed; protocol="application\/pkcs7-signature"; micalg=sha-256/);
    writeFileSync(join(files.dir, 'mail.eml'), m.raw);
    files.ssl('smime', '-verify', '-in', 'mail.eml', '-CAfile', 'ca.pem', '-purpose', 'smimesign', '-out', 'content.txt');
    assert.match(readFileSync(join(files.dir, 'content.txt'), 'utf8'), /test message/i);
    // the profile explains personal certificates
    await page.goto(`${BASE}/app/profile`);
    await idle();
    await page.getByRole('heading', { name: /^(s\/mime certificate|s\/mime-zertifikat)$/i }).waitFor();
    await a11y('profile with S/MIME');
  } finally {
    if (certID) await call('DELETE', `/api/v1/x/signature.smime/certs/${certID}`);
    await call('PUT', '/api/v1/admin/settings', { mail: prevMail.config.mail });
    smtp.close();
    rmSync(files.dir, { recursive: true, force: true });
  }
});

/**
 * A minimal IMAP server for the tests (without TLS, user wiki, password
 * secret), with just what the wiki uses: LOGIN, SELECT, UID SEARCH UNSEEN,
 * UID FETCH BODY.PEEK[], UID STORE, EXPUNGE, LOGOUT.
 */
function imapFake(messages) {
  const mail = new Map(messages.map((m, i) => [i + 1, Buffer.from(m, 'utf8')]));
  const seen = new Set();
  const server = net.createServer((sock) => {
    let buf = '';
    sock.write('* OK e2e IMAP\r\n');
    sock.on('data', (chunk) => {
      buf += chunk.toString('utf8');
      let i;
      while ((i = buf.indexOf('\r\n')) >= 0) {
        const line = buf.slice(0, i);
        buf = buf.slice(i + 2);
        const [tag, ...rest] = line.split(' ');
        const cmd = rest.join(' ');
        const up = cmd.toUpperCase();
        const ok = () => sock.write(`${tag} OK done\r\n`);
        if (up.startsWith('LOGIN ')) {
          if (cmd === 'LOGIN "wiki" "secret"') ok(); else sock.write(`${tag} NO wrong password\r\n`);
        } else if (up.startsWith('SELECT ')) { sock.write('* FLAGS (\\Seen \\Deleted)\r\n'); ok(); }
        else if (up === 'UID SEARCH UNSEEN') {
          sock.write(`* SEARCH ${[...mail.keys()].filter((u) => !seen.has(u)).join(' ')}\r\n`); ok();
        } else if (up.startsWith('UID FETCH ')) {
          const uid = Number(cmd.split(' ')[2]);
          const m = mail.get(uid);
          if (m) { sock.write(`* 1 FETCH (UID ${uid} BODY[] {${m.length}}\r\n`); sock.write(m); sock.write(')\r\n'); }
          ok();
        } else if (up.startsWith('UID STORE ')) { seen.add(Number(cmd.split(' ')[2])); ok(); }
        else if (up === 'LOGOUT') { sock.write(`* BYE\r\n${tag} OK bye\r\n`); sock.end(); }
        else if (up === 'EXPUNGE') ok();
        else sock.write(`${tag} BAD unknown\r\n`);
      }
    });
    sock.on('error', () => undefined);
  });
  return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve({
    port: server.address().port, unread: () => [...mail.keys()].filter((u) => !seen.has(u)).length, close: () => server.close() })));
}

/** A minimal SMTP server for the tests: keeps the decoded text of every message. */
function smtpFake() {
  const mails = [];
  const server = net.createServer((sock) => {
    let buf = '', data = false, msg = { to: [], raw: '' };
    const say = (x) => sock.write(`${x}\r\n`);
    say('220 e2e ESMTP');
    sock.on('data', (chunk) => {
      buf += chunk.toString('utf8');
      let i;
      while ((i = buf.indexOf('\r\n')) >= 0) {
        const line = buf.slice(0, i);
        buf = buf.slice(i + 2);
        if (data) {
          if (line === '.') {
            data = false;
            const body = msg.raw.split('\r\n\r\n').slice(1).join('\r\n\r\n');
            msg.text = body.replace(/=\r\n/g, '').replace(/=([0-9A-F]{2})/g, (_, h) => String.fromCharCode(parseInt(h, 16))).replace(/\r\n/g, '\n');
            msg.text = Buffer.from(msg.text, 'latin1').toString('utf8');
            mails.push(msg);
            msg = { to: [], raw: '' };
            say('250 ok');
          } else msg.raw += `${line.startsWith('..') ? line.slice(1) : line}\r\n`;
          continue;
        }
        const up = line.toUpperCase();
        if (up.startsWith('EHLO') || up.startsWith('HELO')) { sock.write('250-e2e\r\n'); say('250 8BITMIME'); }
        else if (up.startsWith('RCPT TO:')) { msg.to.push(line.slice(8).replace(/[<> ]/g, '')); say('250 ok'); }
        else if (up === 'DATA') { data = true; say('354 go'); }
        else if (up === 'QUIT') { say('221 bye'); sock.end(); }
        else say('250 ok');
      }
    });
    sock.on('error', () => undefined);
  });
  return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve({ port: server.address().port, mails, close: () => server.close() })));
}

test('workflow 3: a new account starts onboarding with permissions, group and archive', async () => {
  const job = (name) => call('POST', `/api/v1/admin/jobs/${name}/run`, {});
  await job('identity.events');
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `People ${run}` } })).id;
  const docs = (await call('POST', '/api/v1/categories', { titles: { en: `Handbook ${run}` } })).id;
  const arch = (await call('POST', '/api/v1/categories', { titles: { en: `Archive ${run}` } })).id;
  const grp = await call('POST', '/api/v1/admin/groups', { name: `Newcomers ${run}` });
  const pack = await call('POST', '/api/v1/elements', { category_id: docs, type: 'core.html', title: `Pack ${run}`, body: { format: 'markdown', source: 'hi' } });
  const wf = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Onboarding ${run}`, body: {
    description: 'E2E', no_manual: true, fields: [{ id: 'who', label: 'Who', type: 'text' }, { id: 'page', label: 'Page', type: 'text' }],
    triggers: [{ id: 'new', type: 'event', event: 'user.created', title: 'Welcome {{trigger.data.username}}', data: { who: '{{trigger.data.username}}', page: String(pack.id) } },
      { id: 'grp', type: 'event', event: 'group.member_removed', group: grp.id, off: true }],
    steps: [
      { id: 'grant', name: 'Read', type: 'access', next: 'join', access: { mode: 'grant', category: docs, subject: 'user', user: '{{field.who}}', level: 'reader', days: 30 } },
      { id: 'join', name: 'Join', type: 'membership', next: 'move', membership: { mode: 'add', group: grp.id, user: '{{field.who}}' } },
      { id: 'move', name: 'Archive', type: 'move', next: 'done', move: { element: '{{field.page}}', category: arch } },
      { id: 'done', name: 'Done', type: 'end', outcome: 'success' }] } });
  // the editor shows the account trigger and the new steps
  await page.goto(`${BASE}/e/${wf.id}/edit`);
  await idle();
  await page.getByText(/only people who manage accounts|nur personen, die konten verwalten/i).first().waitFor();
  await page.locator('.ewf-step-row').first().getByLabel(/^(for days|für tage)/i).waitFor();
  assert.equal(await page.locator('.ewf-step-row').first().getByLabel(/^(for days|für tage)/i).inputValue(), '30');
  await page.locator('.ewf-step-row').nth(1).getByLabel(/^(group|gruppe)/i).waitFor();
  await a11y('workflow editor with account trigger and account steps');
  // a new person: the whole chain runs
  const who = `newbie${run}`;
  const u = await call('POST', '/api/v1/admin/users', { username: who, password: 'Newbie-Passw0rd-1!', display_name: `Newbie ${run}` });
  await job('identity.events');
  await job('workflow.process.triggers');
  for (let i = 0; i < 3; i++) await job('workflow.process.timers');
  const list = await call('GET', `/api/v1/x/workflow.process/elements/${wf.id}/instances?status=`);
  assert.equal(list.instances.length, 1, 'one onboarding case');
  const x = await call('GET', `/api/v1/x/workflow.process/instances/${list.instances[0].id}`);
  assert.equal(x.status, 'done', `onboarding: ${x.status} ${x.last_error ?? ''}`);
  assert.ok((await call('GET', `/api/v1/admin/groups/${grp.id}/members`)).includes(u.id), 'member of the group');
  assert.equal((await call('GET', `/api/v1/elements/${pack.id}`)).category_id, arch, 'page archived');
  // the case shows what happened
  await page.goto(`${BASE}/e/${wf.id}?case=${x.id}`);
  await idle();
  const dlg = page.locator('dialog[open]');
  await dlg.getByText(/permission granted|berechtigung vergeben/i).waitFor();
  await dlg.getByText(/page moved|seite verschoben/i).waitFor();
  await a11y('case with account steps');
  await page.keyboard.press('Escape');
  // the members of the group: remove and add again in the administration
  await page.goto(`${BASE}/app/admin/groups`);
  await idle();
  await page.getByRole('button', { name: new RegExp(`(members of|mitglieder von) .?newcomers ${run}`, 'i') }).click();
  const md = page.locator('dialog[open]');
  await md.getByRole('button', { name: new RegExp(`${who}`, 'i') }).click();
  await md.getByText(/no members|keine mitglieder/i).waitFor();
  const opt = (await md.locator('option', { hasText: who }).first().textContent()) ?? '';
  await md.getByLabel(/^(add to the group|zur gruppe hinzufügen)/i).selectOption({ label: opt });
  await md.getByRole('button', { name: /^(add to the group|zur gruppe hinzufügen)$/i }).click();
  await md.getByRole('button', { name: new RegExp(`${who}`, 'i') }).waitFor();
  await a11y('group members dialog');
  await page.keyboard.press('Escape');
  assert.ok((await call('GET', `/api/v1/admin/groups/${grp.id}/members`)).includes(u.id), 'member again');
});

test('workflow: the step "Upload or confirm a file" – upload in the case dialog, then confirm, light and dark', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Contracts ${run}` } })).id;
  const wf = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Contract ${run}`, body: {
    description: 'E2E', fields: [{ id: 'title', label: 'Title', type: 'text', required: true }, { id: 'contract', label: 'Contract', type: 'file' }],
    steps: [
      { id: 'sign', name: 'Signed contract', type: 'upload', assignees: [{ type: 'starter' }], next: 'check', upload: { mode: 'upload', field: 'contract', label: 'Upload contract' } },
      { id: 'check', name: 'Check', type: 'upload', assignees: [{ type: 'starter' }], next: 'done', next_else: 'sign',
        upload: { mode: 'confirm', field: 'contract', label: 'Contract is fine', reject_label: 'Not signed' } },
      { id: 'done', name: 'Done', type: 'end', outcome: 'success' }] } });
  try {
    // the editor shows both purposes
    await page.goto(`${BASE}/e/${wf.id}/edit`);
    await idle();
    assert.equal(await page.locator('.ewf-step-row--upload').count(), 2);
    await page.locator('.ewf-step-row--upload').first().getByLabel(/^(file field|dateifeld)/i).waitFor();
    await a11y('workflow editor with upload and confirm steps');
    for (const scheme of ['light', 'dark']) {
      await call('PUT', '/api/v1/scheme', { scheme });
      await page.goto(`${BASE}/e/${wf.id}`);
      await idle();
      await page.getByRole('button', { name: /start new case|neuen vorgang starten/i }).click();
      const form = page.locator('dialog[open]');
      await form.getByLabel(/^(title|titel)/i).fill(`Lease ${scheme} ${run}`);
      await form.locator('button[type=submit]').click();
      await page.waitForFunction((x) => document.querySelector('dialog[open] h2')?.textContent?.includes(x), `Lease ${scheme} ${run}`);
      // upload: the action asks for the file
      await page.locator('dialog[open]').getByRole('button', { name: /^upload contract$/i }).click();
      const up = page.locator('dialog[open] form');
      await up.locator('input[type=file]').setInputFiles({ name: 'lease.pdf', mimeType: 'application/pdf', buffer: Buffer.from('%PDF-1.4\n%%EOF\n') });
      await a11y(`upload step dialog (${scheme})`);
      await up.locator('button[type=submit]').click();
      await page.locator('.ew-toast', { hasText: /^upload contract/i }).first().waitFor();
      // confirm (the next task of the same person): open the case again;
      // the file is shown with the two decisions
      const open = (await call('GET', `/api/v1/x/workflow.process/elements/${wf.id}/instances`)).instances.find((c) => c.title === `Lease ${scheme} ${run}`);
      await page.goto(`${BASE}/e/${wf.id}?case=${open.id}`);
      await idle();
      await page.locator('dialog[open]').getByRole('button', { name: /^contract is fine$/i }).waitFor();
      await page.locator('dialog[open]').getByRole('link', { name: /lease\.pdf/i }).waitFor();
      await a11y(`confirm step (${scheme})`);
      await page.locator('dialog[open]').getByRole('button', { name: /^contract is fine$/i }).click();
      await page.locator('dialog[open] form button[type=submit]').click();
      const done = (await call('GET', `/api/v1/x/workflow.process/elements/${wf.id}/instances`)).instances.find((c) => c.title === `Lease ${scheme} ${run}`);
      assert.ok(done, 'the case exists');
      const status = () => call('GET', `/api/v1/x/workflow.process/instances/${done.id}`).then((x) => x.status);
      for (let i = 0; i < 50 && await status() !== 'done'; i++) await page.waitForTimeout(100);
      assert.equal(await status(), 'done');
      await page.keyboard.press('Escape');
    }
  } finally {
    await call('PUT', '/api/v1/scheme', { scheme: '' });
  }
});

test('workflow: the step "Shell command" in the editor, its approval asked for on publishing', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Shell flows ${run}` } })).id;
  const wf = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Shell ${run}`, body: {
    description: 'E2E', fields: [{ id: 'host', label: 'Host', type: 'text', required: true }],
    steps: [{ id: 'done', name: 'Done', type: 'end', outcome: 'success' }] } });
  await page.goto(`${BASE}/e/${wf.id}/edit`);
  await idle();
  await page.locator('.ewf-add-step select').selectOption('shell');
  await page.getByRole('button', { name: /^(add step|schritt hinzufügen)$/i }).click();
  const row = page.locator('.ewf-step-row--shell');
  await row.waitFor();
  // shell commands are off in this wiki: the editor says so
  await row.getByRole('note').filter({ hasText: /shell_enabled/ }).waitFor();
  await row.getByLabel(/^name/i).first().fill('Check the host');
  await row.getByLabel(/^(next step|nächster schritt)/i).first().selectOption({ label: 'Done' });
  const command = `echo checked-${run}`;
  await row.getByLabel(/^(command|befehl)/i).fill(command);
  // values only as environment variables, chosen per field
  await row.getByRole('group', { name: /^(values for the command|werte für den befehl)$/i }).getByLabel(/EWIKI_FIELD_HOST/).check();
  await a11y('workflow editor with a shell step');
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  const body = (await call('GET', `/api/v1/elements/${wf.id}?lang=en&edit=1`)).body;
  const step = body.steps.find((x) => x.type === 'shell');
  // the name typed first, then the next step and the command: none of them
  // lost (a redraw on leaving the name once replaced the next field)
  assert.equal(step.name, 'Check the host');
  assert.equal(step.next, 'done');
  assert.equal(step.shell.command, command);
  assert.deepEqual(step.shell.fields, ['host']);
  // publishing asked for the approval: the command is listed, with where it is used
  await page.goto(`${BASE}/app/admin/shell`);
  await idle();
  const listed = page.locator('tr', { hasText: command });
  await listed.waitFor();
  await listed.getByRole('link', { name: new RegExp(`^(workflow, step|workflow, schritt) ${step.id}$`, 'i') }).waitFor();
  await a11y('shell commands with a workflow step');
});

test('workflow editor: moving on from the key of a row never loses the value typed next', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Typing ${run}` } })).id;
  const wf = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Typing ${run}`, body: {
    description: 'E2E', fields: [], steps: [{ id: 'done', name: 'Done', type: 'end', outcome: 'success' }] } });
  await page.goto(`${BASE}/e/${wf.id}/edit`);
  await idle();
  await page.locator('.ewf-add-step select').selectOption('props');
  await page.getByRole('button', { name: /^(add step|schritt hinzufügen)$/i }).click();
  const row = page.locator('.ewf-step-row--props');
  await row.waitFor();
  await row.getByLabel(/^name/i).first().fill('Mark');
  // a row of property values: the key, then the value
  await row.getByRole('button', { name: /^(add a row|zeile hinzufügen)$/i }).click();
  const key = row.getByRole('textbox', { name: /^(property \(key\)|eigenschaft \(schlüssel\))/i }).first();
  await key.fill('status');
  const value = row.getByRole('textbox', { name: /^(value|wert)$/i }).first();
  await value.click();
  await page.keyboard.type('approved');
  assert.equal(await value.inputValue(), 'approved', 'the value typed after the key stays');
  assert.equal(await key.inputValue(), 'status');
});

test('date picker: every day read in full, keys for day, week, month and year, no day outside the range', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Picker ${run}` } })).id;
  const wf = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Picker ${run}`, body: {
    description: 'E2E', fields: [{ id: 'from', label: 'First day', type: 'date' }], steps: [{ id: 'done', name: 'Done', type: 'end', outcome: 'success' }] } });
  await page.goto(`${BASE}/e/${wf.id}`);
  await idle();
  await page.getByRole('button', { name: /start new case|neuen vorgang starten/i }).click();
  const form = page.locator('dialog[open]').first();
  const input = form.getByLabel(/^first day/i);
  await input.fill('2026-11-25');
  // the button says which field and which day
  const open = form.getByRole('button', { name: /^(choose date for|datum wählen für) first day/i });
  assert.match(await open.getAttribute('aria-label'), /(Wednesday, (25 November|November 25), 2026|Mittwoch, 25\. November 2026)$/);
  await open.click();
  const picker = page.getByRole('dialog', { name: /^(choose a date|datum wählen)$/i });
  await picker.waitFor();
  const focused = () => page.evaluate(() => document.activeElement?.getAttribute('aria-label') ?? '');
  assert.match(await focused(), /Wednesday, (25 November|November 25), 2026|Mittwoch, 25\. November 2026/);
  await page.keyboard.press('ArrowRight');
  assert.match(await focused(), /Thursday, (26 November|November 26), 2026|Donnerstag, 26\. November 2026/);
  await page.keyboard.press('ArrowDown');
  assert.match(await focused(), /(3 December|December 3), 2026|3\. Dezember 2026/);
  await page.keyboard.press('PageDown');
  assert.match(await focused(), /(3 January|January 3), 2027|3\. Jänner 2027|3\. Januar 2027/);
  // the month is announced in a live region
  assert.match(await picker.locator('[aria-live="polite"]').innerText(), /January 2027|Jänner 2027|Januar 2027/);
  await page.keyboard.press('Shift+PageUp');
  assert.match(await focused(), /(3 January|January 3), 2026|3\. Jänner 2026|3\. Januar 2026/);
  await a11y('date picker');
  await page.keyboard.press('Enter');
  await picker.waitFor({ state: 'detached' });
  assert.equal(await input.inputValue(), '2026-01-03');
  assert.match(await page.evaluate(() => document.activeElement?.getAttribute('aria-label') ?? ''), /^(choose date for|datum wählen für) first day/i, 'the focus is back on the button');
  // a day before the minimum is announced and cannot be chosen
  await input.evaluate((el) => { el.min = '2026-01-03'; });
  await open.click();
  await picker.waitFor();
  await page.keyboard.press('ArrowLeft');
  assert.match(await focused(), /not available|nicht wählbar/);
  await page.keyboard.press('Enter');
  assert.equal(await picker.count(), 1, 'still open');
  await page.keyboard.press('Escape');
  await picker.waitFor({ state: 'detached' });
  assert.equal(await input.inputValue(), '2026-01-03');
  await page.keyboard.press('Escape');
});

test('workflow: the start button carries the label of the workflow, set in the editor', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Leave ${run}` } })).id;
  const wf = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Leave ${run}`, body: {
    description: 'E2E', fields: [{ id: 'from', label: 'First day', type: 'date' }], steps: [{ id: 'done', name: 'Done', type: 'end', outcome: 'success' }] } });
  await page.goto(`${BASE}/e/${wf.id}/edit`);
  await idle();
  await page.getByLabel(/^(label of the start button|beschriftung der startschaltfläche)/i).fill(`New leave request ${run}`);
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  // the button and the title of the start form
  await page.getByRole('button', { name: `New leave request ${run}` }).click();
  await page.locator('dialog[open] h2', { hasText: `New leave request ${run}` }).waitFor();
  await a11y('start form with an own label');
  await page.keyboard.press('Escape');
});

test('workflow: people, groups and roles together handle a step; a name this wiki does not know is shown', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Owls ${run}` } })).id;
  const group = await call('POST', '/api/v1/admin/groups', { name: `Owls ${run}` });
  const me = (await call('GET', '/api/v1/auth/me')).user;
  const wf = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Owls ${run}`, body: {
    description: 'E2E', fields: [], steps: [
      { id: 'check', name: 'Check', type: 'task', assignees: [{ type: 'role', value: `Nobody ${run}` }], actions: [{ id: 'ok', label: 'Done', next: 'done' }] },
      { id: 'done', name: 'Done', type: 'end', outcome: 'success' }] } });
  await page.goto(`${BASE}/e/${wf.id}/edit`);
  await idle();
  const box = page.locator('.ewf-assignees').first();
  // the role from the definition is not in this wiki: it stays listed with a warning
  await box.getByText(new RegExp(`Nobody ${run}`)).waitFor();
  await a11y('assignees of a step');
  // the person who started the case, a person and a group together
  await box.getByRole('checkbox', { name: /^(person who started the case|person, die den vorgang gestartet hat)$/i }).check();
  await pickPerson(box, me.username);
  await chooseEntry(box, /^(groups|gruppen)$/i, `Owls ${run}`);
  await box.getByRole('button', { name: new RegExp(`^(remove Nobody ${run}|Nobody ${run} entfernen)$`, 'i') }).click();
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  const saved = (await call('GET', `/api/v1/elements/${wf.id}?edit=1`)).body.steps[0].assignees;
  assert.equal(saved.length, 3, JSON.stringify(saved));
  assert.deepEqual(saved[0], { type: 'starter', value: '' });
  assert.equal(saved[1].type, 'user');
  assert.match(saved[1].value, new RegExp(`^${me.username}`));
  assert.deepEqual(saved[2], { type: 'group', value: `#${group.id}` });
  // the overview of the process names all of them
  await page.locator('.ewf-overview summary').click();
  await page.locator('.ewf-assignee', { hasText: `Owls ${run}` }).waitFor();
});

test('workflow 3b: a case writes Word, PDF and Excel files and a calendar entry', async () => {
  const job = (name) => call('POST', `/api/v1/admin/jobs/${name}/run`, {});
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Requests ${run}` } })).id;
  const recs = (await call('POST', '/api/v1/categories', { titles: { en: `Records ${run}` } })).id;
  const cal = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.events', title: `Dates ${run}`, body: { view: 'list' } });
  const wf = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Records ${run}`, body: {
    description: 'E2E', fields: [{ id: 'who', label: 'Name', type: 'text', required: true }],
    steps: [
      { id: 'doc', name: 'Record', type: 'file', next: 'meet', file: { category: recs, name: 'Record {{field.who}}', formats: ['docx', 'pdf', 'xlsx'], content: '# Record\nFor {{field.who}}', data: true, store_url: 'doc' } },
      { id: 'meet', name: 'Meeting', type: 'calendar', next: 'done', calendar: { calendar: cal.id, title: 'Talk {{field.who}}', start: '+2d', minutes: 45, store_id: 'event' } },
      { id: 'done', name: 'Done', type: 'end', outcome: 'success' }] } });
  await page.goto(`${BASE}/e/${wf.id}/edit`);
  await idle();
  const rows = page.locator('.ewf-step-row');
  await rows.first().getByRole('group', { name: /^(formats|formate)$/i }).waitFor();
  assert.ok(await rows.first().getByLabel(/^word \(\.docx\)$/i).isChecked(), 'Word chosen');
  await rows.nth(1).getByLabel(/^(start|beginn)/i).waitFor();
  assert.equal(await rows.nth(1).getByLabel(/^(start|beginn)/i).inputValue(), '+2d');
  await a11y('workflow editor with file and calendar steps');
  // a case from the page
  await page.goto(`${BASE}/e/${wf.id}`);
  await idle();
  await page.getByRole('button', { name: /^(start|starten)/i }).first().click();
  const form = page.locator('dialog[open] form');
  await form.getByLabel(/^name/i).fill(`Lea ${run}`);
  await form.locator('button[type=submit]').click();
  await page.locator('dialog[open]').waitFor();
  await page.keyboard.press('Escape');
  // the steps run in the background: run the job until the case is done
  // (under load one run may not reach the end)
  // the start may still be on its way: wait for the case to exist
  let list;
  for (let i = 0; i < 50; i++) {
    list = await call('GET', `/api/v1/x/workflow.process/elements/${wf.id}/instances?status=`);
    if (list.instances?.length) break;
    await page.waitForTimeout(100);
  }
  assert.ok(list.instances?.length, 'the case was started');
  let x;
  for (let i = 0; i < 20; i++) {
    await job('workflow.process.timers');
    x = await call('GET', `/api/v1/x/workflow.process/instances/${list.instances[0].id}`);
    if (x.status === 'done' || x.last_error) break;
  }
  assert.equal(x.status, 'done', `files and calendar: ${x.status} ${x.last_error ?? ''}`);
  // the files are in the media library with their category
  await page.goto(`${BASE}/app/media?category=${recs}`);
  await idle();
  for (const ext of ['docx', 'pdf', 'xlsx']) await page.getByRole('button', { name: `Record Lea ${run} (${ext.toUpperCase()})` }).waitFor();
  await a11y('media library with generated files');
  const ev = await call('GET', `/api/v1/x/content.events/events/${x.data.event}`);
  assert.equal(ev.event.title, `Talk Lea ${run}`);
  assert.equal((new Date(ev.event.ends_at) - new Date(ev.event.starts_at)) / 60000, 45);
  // the history of the case names both steps
  await page.goto(`${BASE}/e/${wf.id}?case=${x.id}`);
  await idle();
  const dlg = page.locator('dialog[open]');
  await dlg.getByText(/file written|datei erzeugt/i).waitFor();
  await dlg.getByText(/calendar entry created|kalendereintrag angelegt/i).waitFor();
  await a11y('case with file and calendar steps');
  await page.keyboard.press('Escape');
});

test('editor: Ctrl+S saves a draft instead of the dialog of the browser, never publishes, once also when pressed quickly', async () => {
  const cat = await m6Category();
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Keys ${run}`, body: { format: 'html', source: '<p>Before</p>' } });
  const mine = async () => {
    const all = await call('GET', '/api/v1/drafts');
    return (all.items ?? all).filter((x) => x.element_id === el.id);
  };
  try {
    await page.goto(`${BASE}/e/${el.id}/edit`);
    await idle();
    assert.equal(await page.getByRole('button', { name: /^(save as draft|als entwurf speichern)$/i }).getAttribute('aria-keyshortcuts'), 'Control+S Meta+S');
    await page.locator('.ewe-prose p').first().click();
    await page.keyboard.press('End');
    await page.keyboard.type(` after${run}`);
    const here = page.url();
    // pressed three times quickly: one draft
    await page.keyboard.press('ControlOrMeta+s');
    await page.keyboard.press('ControlOrMeta+s');
    await page.keyboard.press('ControlOrMeta+s');
    await page.locator('.ew-toast', { hasText: /^(draft saved|entwurf gespeichert)\.$/i }).first().waitFor();
    await idle();
    assert.equal(page.url(), here, 'the editor stays open');
    const drafts = await mine();
    assert.equal(drafts.length, 1, 'one draft');
    const d = await call('GET', `/api/v1/drafts/${drafts[0].id}`);
    assert.match(JSON.stringify(d.body), new RegExp(`after${run}`));
    // the page itself is unchanged: nothing was published
    const pub = await call('GET', `/api/v1/elements/${el.id}`);
    assert.doesNotMatch(pub.html, new RegExp(`after${run}`));
    // a later change goes into the same draft; leaving does not ask (all is saved)
    await page.keyboard.type('!');
    await page.keyboard.press('ControlOrMeta+s');
    await page.locator('.ew-toast', { hasText: /^(draft saved|entwurf gespeichert)\.$/i }).nth(1).waitFor();
    await idle();
    assert.equal((await mine()).length, 1, 'still one draft');
    await page.getByRole('link', { name: /^(cancel|abbrechen)$/i }).click();
    await page.waitForURL((u) => !/\/edit$/.test(u.pathname));
  } finally {
    for (const d of await mine()) await call('DELETE', `/api/v1/drafts/${d.id}`);
    await call('DELETE', `/api/v1/elements/${el.id}`);
  }
});

test('drafts, preview, templates and publishing with options', async () => {
  const cat = await m6Category();
  await page.goto(`${BASE}/c/${cat}/new`);
  await idle();
  await page.getByLabel(/^(title|titel)/i).fill(`Draft ${run}`);
  await page.locator('.ewe-prose').click();
  await page.keyboard.type(`Draft text wombat${run}`);
  // preview without saving
  await page.getByRole('button', { name: /^(preview|vorschau)$/i }).click();
  await page.locator('dialog[open]').getByText(`wombat${run}`).waitFor();
  await a11y('preview dialog');
  await page.locator('dialog[open]').getByRole('button', { name: /close|schließen/i }).click();
  // save as draft: listed in the category, not published
  await page.getByRole('button', { name: /^(save as draft|als entwurf speichern)$/i }).click();
  await page.waitForURL(/\/d\/\d+\/edit$/);
  await page.goto(`${BASE}/c/${cat}`);
  await idle();
  await page.locator('.ew-drafts a', { hasText: `Draft ${run}` }).click();
  await page.waitForURL(/\/d\/\d+\/edit$/);
  await idle();
  // save as template
  await page.getByRole('button', { name: /^(save as template|als vorlage speichern)$/i }).click();
  await page.locator('dialog[open]').getByLabel(/^(name)/i).fill(`Template ${run}`);
  await page.locator('dialog[open] button[type=submit]').click();
  await page.locator('dialog[open]').waitFor({ state: 'detached' });
  // publish with options
  await page.getByRole('button', { name: /publish with options|veröffentlichen mit optionen/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByLabel(/notify watchers|beobachter benachrichtigen/i).waitFor();
  await a11y('publish dialog');
  await opens('e', () => dlg.locator('button[type=submit]').click(), page);
  await idle();
  assert.match(await page.locator('main').innerText(), new RegExp(`wombat${run}`));
  // the template is offered for new pages
  await page.goto(`${BASE}/c/${cat}/new`);
  await idle();
  const tpl = page.getByLabel(/^(template|vorlage)$/i);
  await tpl.waitFor();
  await tpl.selectOption({ label: `Template ${run}` });
  await page.waitForFunction((n) => document.querySelector('.ewe-prose')?.textContent?.includes(n), `wombat${run}`);
  // the template is changed: name, description and the content from the editor
  await page.locator('.ewe-prose').first().click();
  await page.keyboard.press('End');
  await page.keyboard.type(` numbat${run}`);
  await page.getByRole('button', { name: /^(manage templates|vorlagen verwalten)$/i }).click();
  const mgr = page.locator('dialog[open]').first();
  await mgr.getByRole('button', { name: new RegExp(`^(edit|bearbeiten): Template ${run}$`, 'i') }).click();
  const ed = page.locator('dialog[open]').last();
  await ed.getByLabel(/^name/i).fill(`Template ${run} v2`);
  await ed.getByLabel(/^(description|beschreibung)/i).fill(`changed ${run}`);
  await ed.getByRole('checkbox', { name: /^(replace title, content and tags|titel, inhalt und schlagwörter)/i }).check();
  await a11y('change a template');
  await ed.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await mgr.getByText(`Template ${run} v2`).waitFor();
  const changed = (await call('GET', '/api/v1/templates')).find((x) => x.name === `Template ${run} v2`);
  assert.equal(changed?.description, `changed ${run}`, 'description changed');
  assert.match(JSON.stringify((await call('GET', `/api/v1/templates/${changed.id}`)).body), new RegExp(`numbat${run}`), 'content from the editor');
  // and deleted
  await mgr.getByRole('button', { name: new RegExp(`^(delete|löschen): Template ${run} v2$`, 'i') }).click();
  await page.locator('.ew-toast', { hasText: /template deleted|vorlage gelöscht/i }).first().waitFor();
  assert.equal((await call('GET', '/api/v1/templates')).some((x) => x.id === changed.id), false, 'the template is gone');
  await mgr.getByRole('button', { name: /close|schließen/i }).first().click();
});

test('template variables: asked for when a page is created from the template, put in as plain text; their kind set when editing the template', async () => {
  const cat = await m6Category();
  const made = await call('POST', '/api/v1/templates', { name: `Offer ${run}`, type: 'core.html', lang: 'en', title: 'Offer',
    body: { format: 'markdown', source: 'Dear :variable{name=Customer}, plan :variable{name=Plan}.' },
    variables: [{ name: 'Customer', type: 'text', required: true }] });
  await page.goto(`${BASE}/c/${cat}/new`);
  await idle();
  await page.getByLabel(/^(template|vorlage)$/i).selectOption({ label: `Offer ${run}` });
  const dlg = page.locator('dialog[open]');
  await dlg.getByLabel(/^Customer/).waitFor();
  await a11y('values of template variables');
  // a required value is asked for at its field; nothing is applied without it
  await dlg.locator('button[type=submit]').click();
  await dlg.getByLabel(/^Customer/).and(page.locator('[aria-invalid="true"]')).waitFor();
  assert.equal(await page.locator('dialog[open]').count(), 1, 'the dialog stays open');
  await dlg.getByLabel(/^Customer/).fill(`<b>ACME</b> ${run}`);
  await dlg.getByLabel(/^Plan/).fill('Basic');
  await dlg.locator('button[type=submit]').click();
  await dlg.waitFor({ state: 'detached' });
  await page.waitForFunction((n) => document.querySelector('.ewe-prose')?.textContent?.includes(n), `<b>ACME</b> ${run}`);
  const prose = await page.locator('.ewe-prose').first().innerText();
  assert.match(prose, /plan Basic\./, 'the second value is in');
  assert.equal(await page.locator('.ewe-prose b').count(), 0, 'a value is text, never markup');
  // the kind of a variable is set under "Manage templates"
  await page.getByRole('button', { name: /^(manage templates|vorlagen verwalten)$/i }).click();
  const mgr = page.locator('dialog[open]').first();
  await mgr.getByRole('button', { name: new RegExp(`^(edit|bearbeiten): Offer ${run}$`, 'i') }).click();
  const ed = page.locator('dialog[open]').last();
  const plan = ed.getByRole('group', { name: 'Plan' });
  await plan.getByLabel(/^(kind|art)$/i).selectOption('list');
  await plan.getByLabel(/^(options|auswahl)$/i).fill('Basic\nPlus');
  await plan.getByRole('checkbox', { name: /required|pflicht/i }).check();
  await a11y('variables of a template');
  await ed.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /template saved|vorlage gespeichert/i }).first().waitFor();
  const vars = (await call('GET', `/api/v1/templates/${made.id}`)).variables;
  assert.deepEqual(vars.map((v) => `${v.name}:${v.type}:${!!v.required}:${(v.options ?? []).join('|')}`), ['Customer:text:true:', 'Plan:list:true:Basic|Plus']);
  await mgr.getByRole('button', { name: /close|schließen/i }).first().click();
  await call('DELETE', `/api/v1/templates/${made.id}`);
});

test('a scheduled draft: its schedule cancelled in the editor, then the draft discarded', async () => {
  const cat = await m6Category();
  const d = await call('POST', '/api/v1/drafts', { category_id: cat, type: 'core.html', lang: 'en', title: `Later ${run}`, body: { format: 'html', source: '<p>later</p>' } });
  await call('POST', `/api/v1/drafts/${d.id}/publish`, { category_id: cat, at: new Date(Date.now() + 7 * 86400000).toISOString(), notify: false, options: {} });
  await page.goto(`${BASE}/app/d/${d.id}/edit`);
  await idle();
  await page.getByRole('button', { name: /^(cancel schedule|veröffentlichung abbrechen|zeitplan aufheben|planung aufheben)/i }).click();
  await page.locator('.ew-toast', { hasText: /scheduled publication cancelled|geplante veröffentlichung/i }).first().waitFor();
  assert.equal((await call('GET', `/api/v1/drafts/${d.id}`)).publish_at ?? null, null, 'the schedule is gone');
  await idle();
  await page.getByRole('button', { name: /^(discard draft|entwurf verwerfen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /draft discarded|entwurf verworfen/i }).first().waitFor();
  const gone = await page.evaluate(async (id) => (await __e2eFetch(`/api/v1/drafts/${id}`)).status, d.id);
  assert.equal(gone, 404, 'the draft is gone');
});

// the tree of the category pickers (decision of the project owner of
// 26.12.2026): every category of a level can be reached with the keyboard
// and the mouse, also beyond the first page of a large level
test('the tree of a category picker: keyboard, mouse and a level larger than one page', async () => {
  // below an existing category: a new space would push others out of the list of spaces
  const space = await firstSpace();
  const top = await call('POST', '/api/v1/categories', { parent_id: space.id, titles: { en: `Tree top ${run}`, de: `Baum oben ${run}` } });
  for (let i = 0; i < 205; i++) await call('POST', '/api/v1/categories', { parent_id: top.id, titles: { en: `Branch ${String(i).padStart(3, '0')} ${run}`, de: `Zweig ${String(i).padStart(3, '0')} ${run}` } });
  const last = (await call('GET', `/api/v1/categories?parent=${top.id}`)).at(-1);
  const leaf = await call('POST', '/api/v1/categories', { parent_id: last.id, titles: { en: `Leaf ${run}`, de: `Blatt ${run}` } });
  const el = await call('POST', '/api/v1/elements', { category_id: top.id, type: 'core.html', title: `Tree page ${run}`, body: { format: 'html', source: '<p>text</p>' } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  await page.getByRole('button', { name: /^(move|verschieben)$/i }).click();
  const dlg = page.locator('dialog[open]');
  // the button names the field and the chosen category with the way to it
  const pick = dlg.getByRole('button', { name: /^(target category|zielkategorie)/i });
  await pick.click();
  const tree = page.locator('dialog[open].ew-cattree-dialog');
  const treeEl = tree.getByRole('tree');
  // the search has the focus; Tab goes to the chosen category in the tree
  const chosen = tree.getByRole('treeitem', { selected: true });
  await chosen.waitFor();
  assert.match(await chosen.textContent(), new RegExp(`(tree top|baum oben) ${run}`, 'i'), 'the category of the page is chosen');
  await page.keyboard.press('Tab');
  await expectFocus(chosen);
  const below = `[role=treeitem][aria-level="${Number(await chosen.getAttribute('aria-level')) + 1}"]`; // its level
  await a11y('category tree');
  // keyboard: right opens the level, down goes through it; at the end of a
  // page the next one comes, nothing ends while there are more
  await page.keyboard.press('ArrowRight');
  await treeEl.locator(below).first().waitFor();
  assert.equal(await chosen.getAttribute('aria-expanded'), 'true', 'the level is open');
  for (let i = 0; i < 201; i++) await page.keyboard.press('ArrowDown'); // 200 categories, then "load more"
  await tree.getByRole('status').filter({ hasText: /5 more categor|5 weitere kategor/i }).waitFor();
  assert.equal(await treeEl.locator(below).count(), 205, 'every category of the level');
  for (let i = 0; i < 4; i++) await page.keyboard.press('ArrowDown');
  const lastItem = treeEl.locator(below).last();
  await expectFocus(lastItem);
  assert.equal(await lastItem.getAttribute('aria-setsize'), '205', 'the size of the level once it is complete');
  // mouse: the arrow opens the level of the last category, a click selects, a double click chooses
  await lastItem.locator('.ew-cattree-twisty').click();
  const leafItem = treeEl.getByRole('treeitem', { name: new RegExp(`^(leaf|blatt) ${run}`, 'i') });
  await leafItem.waitFor();
  await leafItem.dblclick();
  await tree.waitFor({ state: 'detached' });
  await pick.filter({ hasText: new RegExp(`(leaf|blatt) ${run}`, 'i') }).waitFor();
  await a11y('category picker chosen');
  await dlg.locator('button[type=submit]').click();
  await page.locator('.ew-toast', { hasText: /page moved|seite verschoben/i }).first().waitFor();
  assert.equal((await call('GET', `/api/v1/elements/${el.id}`)).category_id, leaf.id, 'moved into the chosen category');
});

test('a page duplicated, the copy moved to another category, an older version viewed and restored', async () => {
  const from = (await call('POST', '/api/v1/categories', { titles: { en: `From ${run}`, de: `Von ${run}` } })).id;
  const to = (await call('POST', '/api/v1/categories', { titles: { en: `To ${run}`, de: `Nach ${run}` } })).id;
  const el = await call('POST', '/api/v1/elements', { category_id: from, type: 'core.html', title: `Original ${run}`, body: { format: 'html', source: '<p>first text</p>' } });
  await call('PUT', `/api/v1/elements/${el.id}`, { lang: 'en', title: `Original ${run}`, body: { format: 'html', source: '<p>second text</p>' }, base_rev: 1 });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  // duplicate: the copy opens
  await page.getByRole('button', { name: /^(duplicate|duplizieren)$/i }).click();
  await page.locator('.ew-toast', { hasText: /page duplicated|seite dupliziert/i }).first().waitFor();
  // (the toast comes after the copy was made; it opens at its readable address)
  const copy = (await call('GET', `/api/v1/categories/${from}`)).elements.find((x) => x.id !== el.id)?.id;
  assert.ok(copy, 'the copy exists');
  await page.goto(`${BASE}/e/${copy}`);
  await idle();
  // move the copy
  await page.getByRole('button', { name: /^(move|verschieben)$/i }).click();
  const dlg = page.locator('dialog[open]');
  const de = (await page.evaluate(() => document.documentElement.lang)).startsWith('de');
  await pickCategory(dlg, /^(target category|zielkategorie)/i, de ? `Nach ${run}` : `To ${run}`);
  await a11y('move a page');
  await dlg.locator('button[type=submit]').click();
  await page.locator('.ew-toast', { hasText: /page moved|seite verschoben/i }).first().waitFor();
  assert.equal((await call('GET', `/api/v1/elements/${copy}`)).category_id, to, 'the copy is in the other category');
  // the original: view version 1, then restore it
  await page.goto(`${BASE}/e/${el.id}/history`);
  await idle();
  await page.getByRole('button', { name: /^(view version 1|version 1 .* ansehen)/i }).click();
  await page.locator('dialog[open]').getByText('first text').waitFor();
  await a11y('an older version');
  await page.locator('dialog[open]').getByRole('button', { name: /close|schließen/i }).first().click();
  await page.getByRole('button', { name: /^(restore version 1|version 1 .* wiederherstellen)/i }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(restore|wiederherstellen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /version restored|version wiederhergestellt/i }).first().waitFor();
  assert.match((await call('GET', `/api/v1/elements/${el.id}`)).html, /first text/, 'version 1 is current again');
  const off = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await off.getAttribute('aria-pressed')) === 'true') { await off.click(); await idle(); }
});

test('audit log: export, settings saved, a destination added, tested and removed', async () => {
  await page.goto(`${BASE}/app/admin/audit`);
  await idle();
  // export of what is shown
  const [csv] = await Promise.all([page.waitForEvent('download'), page.getByRole('link', { name: /^CSV$/ }).click()]);
  assert.match(csv.suggestedFilename(), /\.csv$/);
  // settings: saved as they are
  await page.goto(`${BASE}/app/admin/audit?tab=settings`);
  await idle();
  await page.locator('form.ew-form').getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /^(saved|gespeichert)/i }).first().waitFor();
  // a destination: the standard output of the server
  await page.getByRole('button', { name: /^(add destination|ziel hinzufügen)$/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByLabel(/^name/i).fill(`Console ${run}`);
  await dlg.getByLabel(/^(type|art|typ)$/i).selectOption('stdout');
  await a11y('a destination of the audit log');
  await dlg.locator('button[type=submit]').click();
  await page.getByRole('rowheader', { name: `Console ${run}` }).waitFor();
  await page.getByRole('button', { name: new RegExp(`^(test|testen): Console ${run}$`, 'i') }).click();
  await page.locator('.ew-toast', { hasText: /test entry sent|testeintrag gesendet/i }).first().waitFor();
  await page.getByRole('button', { name: new RegExp(`^(delete|löschen): Console ${run}$`, 'i') }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(delete|löschen)$/i }).click();
  await page.getByRole('rowheader', { name: `Console ${run}` }).waitFor({ state: 'detached' });
  // an SDK plugin that receives the audit log (grant audit.export, confirmed
  // in the development mode): shown with its state, not set up here
  const sinks = page.getByRole('table', { name: /^(plugins that receive the audit log|plugins, die das audit-protokoll erhalten)$/i });
  await sinks.getByRole('rowheader', { name: 'example.hello' }).waitFor();
  await a11y('plugins that receive the audit log');
});

test('import from other systems: an import file uploaded in parts, checked, its report read, tested and imported, checked again, one named on the server, an interrupted upload resumed, deleted', async () => {
  const fixture = new URL('./fixtures/space.ewikiimport', import.meta.url).pathname;
  const data = readFileSync(fixture);
  const sum = createHash('sha256').update(data).digest('hex');
  const lang = await page.evaluate(() => document.documentElement.lang);
  const de = /^de/.test(lang);
  const before = (await call('GET', '/api/v1/admin/imports')).map((r) => r.id);
  await page.goto(`${BASE}/app/admin/import`);
  await idle();
  await a11y('import page');
  const upload = page.locator('form[aria-labelledby="ew-import-upload-h"]');
  await upload.getByLabel(/^(import file|import-datei)/i).setInputFiles(fixture);
  await upload.getByLabel(/^(sha-256 checksum|sha-256-prüfsumme)/i).fill(sum);
  await upload.getByRole('button', { name: /^(upload|hochladen)$/i }).click();
  // the check runs in the background; the row follows it in place
  const newRun = async () => (await call('GET', '/api/v1/admin/imports')).find((r) => !before.includes(r.id) && !r.server_path);
  for (const deadline = Date.now() + 15000; !(await newRun()) && Date.now() < deadline;) await page.waitForTimeout(200);
  const run = await newRun();
  assert.ok(run, 'the upload started a run');
  const row = page.locator(`tr[data-run="${run.id}"]`);
  await row.getByText(/^(checked without problems|ohne probleme geprüft)$/i).waitFor({ timeout: 30000 });
  // the category the import goes into (before the report lists the categories)
  const intoName = `Import ${Date.now()}`;
  const into = await call('POST', '/api/v1/categories', { titles: { en: intoName } });
  // the report: what the file holds, no problems, the questions before the import
  await row.getByRole('link', { name: 'space.ewikiimport' }).click();
  await page.getByRole('heading', { name: /space\.ewikiimport/ }).waitFor();
  await page.getByText(/^(the check found no problems\.|die prüfung hat keine probleme gefunden\.)$/i).waitFor();
  assert.equal(await page.getByRole('row', { name: de ? /^Versionen 2$/ : /^Versions 2$/ }).count(), 1, 'two versions counted');
  await a11y('import report');
  // the import: where it goes, a test run that writes nothing, then the import
  const write = page.locator('section[aria-labelledby="ew-import-write-h"]');
  await pickCategory(write, /^(import into|importieren nach)/i, intoName);
  // calendars are carried over unless the box is unticked
  assert.equal(await write.getByRole('checkbox', { name: /^(carry over calendars and events|kalender und termine übernehmen)$/i }).isChecked(), true, 'calendars by default');
  await write.getByRole('button', { name: /^(start test run|testlauf starten)$/i }).click();
  await page.getByRole('heading', { name: /^(result of the test run|ergebnis des testlaufs)$/i }).waitFor({ timeout: 30000 });
  await page.getByText(/^(nothing was refused\.|nichts wurde abgelehnt\.)$/i).waitFor();
  const tested = await call('GET', `/api/v1/admin/imports/${run.id}`);
  assert.equal(tested.state, 'tested', 'the test run is done');
  assert.equal(tested.result.counts.element, 1, 'the test run counts the page');
  // the types found for the properties, and a field the source did not
  // show: left unchecked, it stays for the editors of the page
  await write.locator('summary', { hasText: /^(types of the properties|typen der eigenschaften) \(3\)$/i }).click();
  await write.getByRole('row', { name: /^internal_note (formatted text|formatierter text)$/i }).waitFor();
  const hiddenField = write.getByRole('checkbox', { name: /^internal note \(1 (value|wert)\)$/i });
  assert.equal(await hiddenField.isChecked(), false, 'a field the source did not show stays hidden unless chosen');
  const below = async () => (await call('GET', '/api/v1/categories/tree')).filter((n) => n.parent_id === into.id).length;
  assert.equal(await below(), 0, 'the test run wrote nothing');
  await a11y('import test run');
  await write.getByRole('button', { name: /^(import|importieren)$/i }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(import|importieren)$/i }).click();
  await page.getByRole('heading', { name: /^(result of the import|ergebnis des imports)$/i }).waitFor({ timeout: 30000 });
  const written = await call('GET', `/api/v1/admin/imports/${run.id}`);
  assert.equal(written.state, 'written', 'imported');
  assert.equal(written.result.counts.revision, 2, 'both versions imported');
  assert.equal(await below(), 1, 'the space is a category below the target');
  assert.equal(written.result.counts.property, 1, 'the shown property imported');
  assert.equal(written.result.counts.calendar, 1, 'the calendar imported');
  assert.equal(written.result.counts.event, 1, 'its event imported');
  assert.equal(written.result.counts.property_hidden, 2, 'the hidden fields kept for the editors');
  await a11y('import written');
  // the report to download, as PDF and as CSV
  for (const [name, ext] of [[/^(report as pdf|bericht als pdf)$/i, 'pdf'], [/^(report as csv|bericht als csv)$/i, 'csv']]) {
    const [dl] = await Promise.all([page.waitForEvent('download'), page.getByRole('link', { name }).click()]);
    assert.equal(dl.suggestedFilename(), `import-${run.id}-report.${ext}`, `the report as ${ext}`);
  }
  // the imported page: the property for everybody, the hidden field only
  // in the properties of the editors, shown to everybody from there
  const space = (await call('GET', '/api/v1/categories/tree')).find((n) => n.parent_id === into.id);
  const home = (await call('GET', `/api/v1/categories/${space.id}`)).elements[0];
  await page.goto(`${BASE}/e/${home.id}`);
  await idle();
  // the properties above the content in the edit mode (by default only while editing)
  const editMode = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  const wasEditing = (await editMode.getAttribute('aria-pressed')) === 'true';
  if (!wasEditing) { await editMode.click(); await idle(); }
  await page.locator('.ewprop-list', { hasText: 'Owner' }).waitFor();
  assert.equal(await page.locator('.ewprop-list', { hasText: 'for the team' }).count(), 0, 'the hidden field is not among the properties');
  await page.getByRole('button', { name: /^(edit properties|eigenschaften bearbeiten)/i }).click();
  const propsDlg = page.locator('dialog[open]');
  await propsDlg.getByRole('heading', { name: /^(only for editors|nur für bearbeitende)$/i }).waitFor();
  await a11y('properties with a hidden imported field');
  await propsDlg.getByRole('button', { name: /^(show to everybody|für alle anzeigen): internal note$/i }).click();
  await page.locator('.ew-toast', { hasText: /internal note/i }).first().waitFor();
  // the other one removed for good, after a confirmation
  await propsDlg.getByRole('button', { name: /^(remove|entfernen): old note$/i }).click();
  await page.locator('dialog[open]').last().getByRole('button', { name: /^(remove|entfernen)$/i }).click();
  await propsDlg.getByRole('button', { name: /^(remove|entfernen): old note$/i }).waitFor({ state: 'detached' });
  assert.deepEqual((await call('GET', `/api/v1/x/core.properties/elements/${home.id}/hidden`)).items, [], 'no hidden value left');
  await page.keyboard.press('Escape');
  await propsDlg.waitFor({ state: 'detached' });
  await page.reload();
  await idle();
  await page.locator('.ewprop-list', { hasText: 'for the team' }).waitFor();
  if (!wasEditing && (await editMode.getAttribute('aria-pressed')) === 'true') { await editMode.click(); await idle(); }
  // back to the report of the run
  await page.goto(`${BASE}/app/admin/import?run=${run.id}`);
  await idle();
  await page.getByRole('link', { name: /^(all import files|alle import-dateien)$/i }).click();
  await idle();
  // the old identifier of the page: its old address leads to it, the
  // administrator deletes the old identifiers of the source with one click
  assert.equal(written.result.counts.old_id, 1, 'the old identifier kept');
  const oldIDs = page.locator('section[aria-labelledby="ew-import-oldids-h"]');
  const oldRow = oldIDs.getByRole('row', { name: /^e2etest 1 0 / });
  await oldRow.waitFor();
  const oldAddress = await page.request.get(`${BASE}/pages/viewpage.action?pageId=4711`, { maxRedirects: 0 });
  assert.equal(oldAddress.status(), 301, 'the old address is a redirect');
  assert.match(oldAddress.headers().location ?? '', new RegExp(`^/(e/${home.id}$|[^?]+$)`), 'to the imported page');
  const landed = await page.request.get(`${BASE}${oldAddress.headers().location}`, { maxRedirects: 5 });
  assert.equal(landed.status(), 200, 'the target exists');
  await a11y('import old identifiers');
  await oldRow.getByRole('button', { name: `${de ? 'Alte Kennungen löschen' : 'Delete old identifiers'}: e2etest` }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(delete old identifiers|alte kennungen löschen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /e2etest/ }).first().waitFor();
  await idle();
  await oldIDs.getByRole('row', { name: /^e2etest / }).waitFor({ state: 'detached' });
  assert.notEqual((await page.request.get(`${BASE}/pages/viewpage.action?pageId=4711`, { maxRedirects: 0 })).status(), 301, 'deleted: no redirect any more');
  // the same file in the import folder of the server (set up by the test run)
  const server = page.locator('form[aria-labelledby="ew-import-path-h"]');
  await server.getByLabel(/^(path on the server|pfad auf dem server)/i).fill('space.ewikiimport');
  await server.getByLabel(/^(sha-256 checksum|sha-256-prüfsumme)/i).fill(sum);
  // wait for the answer itself: the page may have been idle before the click
  const created = page.waitForResponse((r) => new URL(r.url()).pathname === '/api/v1/admin/imports/path' && r.request().method() === 'POST');
  await server.getByRole('button', { name: /^(check file on the server|datei auf dem server prüfen)$/i }).click();
  const answer = await created;
  assert.equal(answer.status(), 201, `the file on the server: ${await answer.text()}`);
  const onServer = await answer.json();
  assert.ok(!before.includes(onServer.id) && onServer.server_path === 'space.ewikiimport', 'the file on the server has a run');
  await page.locator(`tr[data-run="${onServer.id}"]`).getByText(/^(checked without problems|ohne probleme geprüft)$/i).waitFor({ timeout: 30000 });
  // checked again (the imported run above is written: it is not checked again)
  const rechecked = page.waitForResponse((r) => new URL(r.url()).pathname === `/api/v1/admin/imports/${onServer.id}/check` && r.request().method() === 'POST');
  await page.locator(`tr[data-run="${onServer.id}"]`).getByRole('button', { name: `${de ? 'Erneut prüfen' : 'Check again'}: space.ewikiimport` }).click();
  assert.equal((await rechecked).status(), 200, 'checked again');
  await page.locator(`tr[data-run="${onServer.id}"]`).getByText(/^(checked without problems|ohne probleme geprüft)$/i).waitFor({ timeout: 30000 });
  // an upload that stopped after its first part goes on with the same file
  const stopped = await call('POST', '/api/v1/admin/imports', { name: 'space.ewikiimport', bytes: data.length, sha256: sum });
  await page.reload();
  await idle();
  const srow = page.locator(`tr[data-run="${stopped.id}"]`);
  await srow.getByRole('button', { name: `${de ? 'Hochladen fortsetzen' : 'Go on with the upload'}: space.ewikiimport` }).click();
  const resume = page.locator(`form[aria-label="${de ? 'Hochladen fortsetzen' : 'Go on with the upload'}: space.ewikiimport"]`);
  await resume.locator('input[type=file]').setInputFiles(fixture);
  await a11y('import resume');
  await resume.getByRole('button', { name: /^(go on with the upload|hochladen fortsetzen)$/i }).click();
  await page.locator(`tr[data-run="${stopped.id}"]`).getByText(/^(checked without problems|ohne probleme geprüft)$/i).waitFor({ timeout: 30000 });
  // undo: the first run was edited (its properties), so the dialog names
  // that and removes nothing; the file on the server, written as well, is
  // undone as a whole, its category goes to the trash
  await page.goto(`${BASE}/app/admin/import?run=${run.id}`);
  await idle();
  await page.getByRole('button', { name: `${de ? 'Import rückgängig machen …' : 'Undo the import …'}: space.ewikiimport` }).click();
  const refusedUndo = page.locator('dialog[open]');
  await refusedUndo.getByText(/cannot be undone|lässt sich nicht rückgängig machen/i).waitFor();
  await refusedUndo.getByRole('listitem').filter({ hasText: /properties of the page|eigenschaften der seite/i }).first().waitFor();
  await a11y('import undo refused');
  await refusedUndo.getByRole('button', { name: /^(close|schließen)$/i }).last().click();
  await refusedUndo.waitFor({ state: 'detached' });
  assert.equal((await call('GET', `/api/v1/admin/imports/${run.id}`)).state, 'written', 'the edited import stays');
  await call('PUT', `/api/v1/admin/imports/${onServer.id}/answers`, { target: into.id });
  const settle = async (id, step, want) => {
    await call('POST', `/api/v1/admin/imports/${id}/${step}`);
    for (const deadline = Date.now() + 30000; Date.now() < deadline; await page.waitForTimeout(200)) {
      const now = await call('GET', `/api/v1/admin/imports/${id}`);
      if (now.state === want) return now;
    }
    assert.fail(`${step} did not end in ${want}`);
  };
  await settle(onServer.id, 'test', 'tested');
  await settle(onServer.id, 'write', 'written');
  const spaces = async () => (await call('GET', '/api/v1/categories/tree')).filter((n) => n.parent_id === into.id).length;
  assert.equal(await spaces(), 2, 'the second import wrote its space');
  await page.goto(`${BASE}/app/admin/import?run=${onServer.id}`);
  await idle();
  await page.getByRole('button', { name: `${de ? 'Import rückgängig machen …' : 'Undo the import …'}: space.ewikiimport` }).click();
  const undo = page.locator('dialog[open]');
  await undo.getByRole('heading', { name: /^(categories|kategorien)/i }).waitFor();
  await a11y('import undo');
  await undo.getByRole('button', { name: /^(undo|rückgängig machen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /undone|rückgängig gemacht/i }).first().waitFor();
  await idle();
  assert.equal((await call('GET', `/api/v1/admin/imports/${onServer.id}`)).state, 'undone', 'undone');
  assert.equal(await spaces(), 1, 'its space is in the trash');
  await page.goto(`${BASE}/app/admin/import`);
  await idle();
  // deleted: the uploaded ones with their file, the one on the server only its report
  for (const id of [stopped.id, onServer.id, run.id]) {
    await page.locator(`tr[data-run="${id}"]`).getByRole('button', { name: `${de ? 'Löschen' : 'Delete'}: space.ewikiimport` }).click();
    await page.locator('dialog[open]').getByRole('button', { name: /^(delete|löschen)$/i }).click();
    await page.locator('.ew-toast', { hasText: /deleted|gelöscht/i }).first().waitFor();
    await idle();
    await page.locator(`tr[data-run="${id}"]`).waitFor({ state: 'detached' });
  }
  assert.equal((await call('GET', '/api/v1/admin/imports')).some((r) => !before.includes(r.id)), false, 'all deleted');
});

/** freshSession signs in again in an own context, for changes that need a
 * fresh sign-in (the main session may be older than that by now). */
async function freshSession(label) {
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`${label}: ${e.message}`));
  await p2.goto(`${BASE}/app/login`);
  const cookies = p2.getByRole('region', { name: /^(cookies and similar storage|cookies und ähnliche speicher)$/i });
  if (await cookies.count()) await cookies.getByRole('button', { name: /^(only necessary|nur notwendige)$/i }).click();
  await p2.getByLabel(/user ?name|benutzername/i).fill(USER);
  await p2.getByLabel(/^(password|passwort)/i).fill(PASSWORD);
  await p2.keyboard.press('Enter');
  await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
  return { page: p2, close: () => ctx2.close() };
}

test('signing e-mail: an SDK plugin chosen as the signer, back to the S/MIME plugin of the wiki', async () => {
  // choosing the signer needs a fresh sign-in: an own session
  const fresh = await freshSession('signing e-mail');
  const p2 = fresh.page;
  try {
    await p2.goto(`${BASE}/app/admin/mail`);
    await p2.waitForLoadState('networkidle');
    const form = p2.locator('form[aria-labelledby="ew-signer-h"]');
    const choice = form.getByLabel(/^(signer|signierer)$/i);
    await choice.selectOption('example.hello');
    const saved = p2.waitForResponse((r) => new URL(r.url()).pathname === '/api/v1/admin/mail/signer' && r.request().method() === 'PUT');
    await form.getByRole('button', { name: /^(save signer|signierer speichern)$/i }).click();
    assert.equal((await saved).status(), 200, 'signer saved');
    await p2.waitForLoadState('networkidle');
    assert.equal((await call('GET', '/api/v1/admin/mail/signer')).plugin, 'example.hello', 'the plugin signs');
    assert.equal(await p2.locator('form[aria-labelledby="ew-signer-h"]').getByLabel(/^(signer|signierer)$/i).inputValue(), 'example.hello', 'the choice is shown');
    await a11y('signing e-mail', p2);
    // back to the S/MIME plugin of the wiki (the other tests send e-mail)
    await p2.locator('form[aria-labelledby="ew-signer-h"]').getByLabel(/^(signer|signierer)$/i).selectOption('');
    const back = p2.waitForResponse((r) => new URL(r.url()).pathname === '/api/v1/admin/mail/signer' && r.request().method() === 'PUT');
    await p2.locator('form[aria-labelledby="ew-signer-h"]').getByRole('button', { name: /^(save signer|signierer speichern)$/i }).click();
    assert.equal((await back).status(), 200, 'back to S/MIME');
    assert.equal((await call('GET', '/api/v1/admin/mail/signer')).plugin, '', 'the S/MIME plugin signs again');
  } finally {
    await fresh.close();
  }
});

test('share a page, notification bell, assigned watches', async () => {
  const cat = await m6Category();
  // the test user is a member of the group hr (also when the workflow test did not get that far)
  const me = await call('GET', '/api/v1/auth/me');
  let hr = (await call('GET', '/api/v1/groups')).find((g) => g.name === 'hr');
  if (!hr) hr = { id: (await call('POST', '/api/v1/admin/groups', { name: 'hr' })).id };
  if (!me.user.groups.includes(hr.id)) await call('PUT', `/api/v1/admin/users/${me.user.id}`, { groups: [...me.user.groups, hr.id] });
  // share dialog on a page (does not change permissions; checks recipients)
  await page.goto(`${BASE}/app/search?q=wombat${run}`);
  await idle();
  await page.locator('.ew-result a').first().click();
  await idle();
  await page.getByRole('button', { name: /^(share|teilen):/i }).click();
  const dlg = page.locator('dialog[open]');
  await chooseEntry(dlg, /^(groups|gruppen)$/i, 'hr');
  await dlg.getByRole('button', { name: /^(check recipients|empfänger prüfen)$/i }).click();
  await dlg.getByText(/recipient|empfänger/i).first().waitFor();
  await a11y('share dialog');
  await dlg.getByRole('button', { name: /close|schließen/i }).first().click();
  // the bell opens the notification panel (the workflow test left a message of its notify step)
  const shared = (await call('GET', '/api/v1/me/inbox?limit=20')).items[0];
  assert.ok(shared, 'there is a notification');
  await page.getByRole('button', { name: /^(notifications|benachrichtigungen)/i }).click();
  await page.locator('.ew-inbox').waitFor();
  await a11y('notification panel');
  // a notification is deleted; the panel stays open
  await page.locator('.ew-inbox').getByRole('button', { name: `${/^de/.test(await page.evaluate(() => document.documentElement.lang)) ? 'Benachrichtigung löschen' : 'Delete notification'}: ${shared.title}` }).first().click();
  await page.locator('.ew-inbox').getByRole('heading', { name: /^(notifications|benachrichtigungen)$/i }).waitFor();
  for (const deadline = Date.now() + 5000; (await call('GET', '/api/v1/me/inbox?limit=20')).items.some((n) => n.id === shared.id) && Date.now() < deadline;) await page.waitForTimeout(100);
  assert.equal((await call('GET', '/api/v1/me/inbox?limit=20')).items.some((n) => n.id === shared.id), false, 'notification deleted');
  assert.equal(await page.locator('.ew-inbox').isVisible(), true, 'the panel stays open');
  await page.keyboard.press('Escape');
  // assign a watch to the group hr (the test user is a member) and see it in the profile
  const a = await call('POST', '/api/v1/admin/watch-assignments', { subject_type: 'group', subject_id: hr.id, target_type: 'category', target_id: cat, mode: 'link', frequency: 'daily', mandatory: false, note: `note ${run}` });
  await page.goto(`${BASE}/app/admin/watches`);
  await idle();
  // a second one is assigned in the dialog (the first group and category offered), then removed
  const before = (await call('GET', '/api/v1/admin/watch-assignments')).length;
  await page.getByRole('button', { name: /^(assign watch|beobachtung zuweisen)$/i }).click();
  await page.locator('dialog[open]').getByLabel(/^(note|hinweis)/i).fill(`second ${run}`);
  await a11y('watch assignment dialog');
  await page.locator('dialog[open] button[type=submit]').click();
  await page.locator('.ew-toast', { hasText: /^(saved|gespeichert)/i }).first().waitFor();
  const all = await call('GET', '/api/v1/admin/watch-assignments');
  assert.equal(all.length, before + 1, 'assigned in the dialog');
  const second = all.find((x) => x.note === `second ${run}`);
  const lang = await page.evaluate(() => document.documentElement.lang);
  const labelOf = (verb, x) => `${verb}: ${x.subject_name} – ${x.target_titles[lang] || x.target_titles.en || Object.values(x.target_titles)[0]}`;
  await idle();
  await page.getByRole('button', { name: labelOf(/^de/.test(lang) ? 'Löschen' : 'Delete', second), exact: true }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(delete|löschen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /deleted|gelöscht/i }).first().waitFor();
  // the first one: its note changed in the dialog
  const first = all.find((x) => x.id === a.id);
  await idle();
  await page.getByRole('button', { name: labelOf(/^de/.test(lang) ? 'Bearbeiten' : 'Edit', first), exact: true }).click();
  await page.locator('dialog[open]').getByLabel(/^(note|hinweis)/i).fill(`note ${run} changed`);
  // wait for the answer itself (an earlier toast "saved" may still be shown)
  await Promise.all([
    page.waitForResponse((r) => r.request().method() === 'PUT' && new URL(r.url()).pathname === `/api/v1/admin/watch-assignments/${a.id}` && r.ok()),
    page.locator('dialog[open] button[type=submit]').click(),
  ]);
  await page.locator('dialog[open]').waitFor({ state: 'detached' });
  await page.goto(`${BASE}/app/profile`);
  await idle();
  const sec = page.locator('section[aria-labelledby=ew-wa-h]');
  await sec.getByText(`note ${run} changed`).waitFor();
  const box = sec.getByRole('checkbox').first();
  await box.uncheck();
  // the notice of this change (the profile has more status regions, such as those of personal data)
  await page.locator('.ew-toasts', { hasText: /(unsubscribed|abbestellt)/i }).waitFor();
  await call('DELETE', `/api/v1/admin/watch-assignments/${a.id}`);
});

test('choice of several: a long list gets a filter and keys, people appear after 2 letters, the length is a setting', async () => {
  // more groups than the default of 5 checkboxes
  for (let i = 1; i <= 6; i++) await call('POST', '/api/v1/admin/groups', { name: `Quokka ${run} ${i}` });
  const openShare = async () => {
    await page.goto(`${BASE}/app/search?q=wombat${run}`);
    await idle();
    await page.locator('.ew-result a').first().click();
    await idle();
    await page.getByRole('button', { name: /^(share|teilen):/i }).click();
    return page.locator('dialog[open]');
  };
  let dlg = await openShare();
  const label = /^(groups|gruppen)$/i;
  const list = dlg.getByRole('listbox', { name: label });
  assert.equal(await list.getAttribute('aria-multiselectable'), 'true');
  const chosen = list.locator('[role=option][aria-selected=true]');
  const chips = dlg.getByRole('list', { name: /^(chosen|ausgewählt): (groups|gruppen)$/i }).getByRole('listitem');
  // the filter narrows the list; arrow down goes into it
  await dlg.getByRole('textbox', { name: label }).fill(`Quokka ${run}`);
  assert.equal(await list.getByRole('option').count(), 6);
  await page.keyboard.press('ArrowDown');
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('role')), 'listbox');
  // Space chooses, Shift+arrow chooses the next one too
  await page.keyboard.press('Space');
  await page.keyboard.press('Shift+ArrowDown');
  assert.equal(await chosen.count(), 2);
  assert.equal(await chips.count(), 2);
  assert.match(await list.getAttribute('aria-activedescendant'), /-o\d+$/);
  await a11y('choice list with a filter');
  // Ctrl+A chooses all shown entries, a second time none; Ctrl+Space chooses the active one
  await page.keyboard.press('ControlOrMeta+a');
  assert.equal(await chosen.count(), 6);
  await page.keyboard.press('ControlOrMeta+a');
  assert.equal(await chosen.count(), 0);
  await page.keyboard.press('Control+Space');
  assert.equal(await chosen.count(), 1);
  // typing a letter goes to the filter; the chosen entry stays chosen although hidden
  await page.keyboard.press('x');
  assert.equal(await dlg.getByRole('textbox', { name: label }).inputValue(), `Quokka ${run}x`);
  assert.equal(await list.getByRole('option').count(), 0);
  assert.equal(await chips.count(), 1);
  // removed with the button of the chip
  await chips.first().getByRole('button').click();
  assert.equal(await chips.count(), 0);
  // people: nothing with one letter, hits from two letters
  const people = dlg.getByRole('textbox', { name: /^(people|personen)/i });
  await people.fill('a');
  await dlg.getByText(/please type at least 2 letters|bitte geben sie mindestens 2 buchstaben ein/i).waitFor();
  assert.equal(await dlg.getByRole('listbox', { name: /^(people|personen)/i }).isVisible(), false);
  await pickPerson(dlg, 'admin');
  assert.equal(await dlg.getByRole('list', { name: /^(chosen|ausgewählt): (people|personen)$/i }).getByRole('listitem').count(), 1);
  await dlg.getByRole('button', { name: /^(check recipients|empfänger prüfen)$/i }).click();
  await dlg.getByText(/recipient|empfänger/i).first().waitFor();
  await dlg.getByRole('button', { name: /close|schließen/i }).first().click();
  // with a higher setting the same groups are checkboxes
  const settings = (await call('GET', '/api/v1/admin/settings')).config;
  try {
    await call('PUT', '/api/v1/admin/settings', { ui: { ...settings.ui, choice_checkboxes: 50 } });
    dlg = await openShare();
    await dlg.getByRole('checkbox', { name: `Quokka ${run} 1`, exact: true }).waitFor();
    assert.equal(await dlg.getByRole('listbox', { name: label }).count(), 0);
    await dlg.getByRole('button', { name: /close|schließen/i }).first().click();
  } finally {
    await call('PUT', '/api/v1/admin/settings', { ui: settings.ui });
  }
});

test('comments and reactions switched off on a category, on again on one page, off for the whole site', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Quiet ${run}`, de: `Ruhig ${run}` } })).id;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Quiet page ${run}`, body: { format: 'markdown', source: 'quiet' } });
  // the category page shows its reactions
  await page.goto(`${BASE}/c/${cat}`);
  await idle();
  await page.locator('.ewre-section .ewre-add').first().waitFor();
  // off in the category settings: here and below nothing of them is shown
  await page.goto(`${BASE}/c/${cat}/settings?tab=features`);
  await idle();
  await page.getByRole('combobox', { name: /^(comments|kommentare)$/i }).selectOption('off');
  await page.getByRole('combobox', { name: /^(reactions|reaktionen)$/i }).selectOption('off');
  await a11y('switches of a category');
  const saved = page.waitForResponse((r) => new URL(r.url()).pathname === `/api/v1/categories/${cat}/switches` && r.request().method() === 'PUT');
  await page.locator('.ew-settings-actions').getByRole('button', { name: /^(save|speichern)$/i }).click();
  assert.equal((await saved).status(), 200, 'switches saved');
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  await page.locator('.ew-content').first().waitFor();
  assert.equal(await page.locator('section.ewcm').count(), 0, 'no comments');
  assert.equal(await page.locator('.ewre:not([hidden])').count(), 0, 'no reactions');
  // on again for this page, in the editor (saved with the page)
  await page.goto(`${BASE}/e/${el.id}/edit`);
  await idle();
  const sw = page.locator('details.ew-editor-switches');
  await sw.locator('summary').click();
  await sw.getByRole('combobox', { name: /^(comments|kommentare)$/i }).selectOption('on');
  await a11y('switches of a page');
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  await page.waitForURL(/\/e\/\d+$/);
  await idle();
  await page.locator('section.ewcm').waitFor();
  assert.equal(await page.locator('.ewre:not([hidden])').count(), 0, 'reactions stay off');
  // off for the whole site: no page can switch them on
  await call('PUT', '/api/v1/x/core.comments/settings', { enabled: false });
  try {
    await page.reload();
    await idle();
    await page.locator('.ew-content').first().waitFor();
    assert.equal(await page.locator('section.ewcm').count(), 0, 'off for the site');
    await page.goto(`${BASE}/e/${el.id}/edit`);
    await idle();
    await page.locator('details.ew-editor-switches summary').click();
    assert.equal(await page.locator('details.ew-editor-switches').getByRole('combobox', { name: /^(comments|kommentare)$/i }).isDisabled(), true, 'cannot be switched on here');
    await page.locator('details.ew-editor-switches').getByText(/whole site|ganze website/i).first().waitFor();
  } finally {
    await call('PUT', '/api/v1/x/core.comments/settings', { enabled: true });
  }
});

test('comments on a page', async () => {
  await page.goto(`${BASE}/app/search?q=quokka${run}`);
  await idle();
  // the positions of a page are filled once: its blocks load their data once
  let loads = 0;
  const count = (r) => { if (/\/comments(\?|$)/.test(new URL(r.url()).pathname + new URL(r.url()).search) && r.method() === 'GET') loads++; };
  page.on('request', count);
  await page.locator('.ew-result a').first().click();
  await idle();
  await page.waitForSelector('.ewcm');
  page.off('request', count);
  assert.equal(loads, 1, 'the comments of the page are loaded once');
  // the click navigates inside the app: the network may still have been idle
  // when idle() looked, so wait again until the page is drawn for good (it
  // may be drawn a second time, for example after a change of the template)
  await idle();
  // comments are small pages: the editor of pages loads when the person
  // goes into the field
  assert.equal(await page.locator('.ewcm .ewe-prose').count(), 0, 'no editor before it is needed');
  await page.locator('form.ewcm-form').last().locator('textarea.ewcm-plain').click();
  const newComment = page.locator('form.ewcm-form').last().locator('.ewe-prose');
  await newComment.waitFor();
  await newComment.fill(`Nice page ${run}`);
  // the frame of the page is built again while the person types (as when
  // the settings of another template arrive): what was typed stays
  await page.evaluate(() => window.dispatchEvent(new Event('ewiki:relayout')));
  await idle();
  assert.equal((await page.locator('form.ewcm-form').last().locator('textarea.ewcm-plain').inputValue()).trim(), `Nice page ${run}`, 'typed text kept when the page is drawn anew');
  await page.getByRole('button', { name: /add comment|kommentar hinzufügen/i }).click();
  await page.waitForFunction((t) => document.querySelector('.ewcm-list')?.textContent?.includes(t), `Nice page ${run}`);
  await page.locator('.ewcm-item').first().getByRole('button', { name: /^(reply|antworten)$/i }).click();
  // in Markdown, with a block: a heading fits below the heading of the
  // comments, its id carries the id of the comment
  const replyForm = page.locator('.ewcm-item form');
  await replyForm.getByRole('button', { name: /^(markdown mode|markdown-modus)$/i }).click();
  await replyForm.locator('textarea.ewe-markdown').fill('A **reply**\n\n# Details\n\n- one\n- two\n\n:::panel{type="info"}\nA note in a block\n:::\n');
  await replyForm.locator('button[type=submit]').click();
  await page.waitForSelector('.ewcm-replies .ewcm-item');
  const shown = page.locator('.ewcm-replies .ewcm-text').first();
  assert.equal(await shown.locator('strong').textContent(), 'reply', 'bold text in a comment');
  assert.equal(await shown.locator('h3').textContent(), 'Details', 'a heading of a comment is one level below the comments');
  assert.match(await shown.locator('h3').getAttribute('id'), /^c[0-9]+-details$/, 'the id of a heading carries the id of the comment');
  assert.equal(await shown.locator('li').count(), 2, 'a list in a comment');
  assert.match(await shown.locator('.ew-macro--panel').textContent(), /A note in a block/, 'a block in a comment');
  await a11y('comments');
  // the reply is changed (the editor opens in the mode chosen last: back to
  // the visual mode for the tests after this one), then deleted
  const reply = page.locator('.ewcm-replies .ewcm-item').first();
  await reply.getByRole('button', { name: /^(edit|bearbeiten)$/i }).click();
  await reply.locator('form textarea.ewe-markdown').fill('A changed reply');
  await reply.locator('form').getByRole('button', { name: /^(visual mode|visueller modus)$/i }).click();
  await reply.locator('form .ewe-prose').waitFor();
  await reply.locator('form button[type=submit]').click();
  await page.locator('.ew-toast', { hasText: /comment saved|kommentar gespeichert/i }).first().waitFor();
  await page.locator('.ewcm-replies .ewcm-item', { hasText: 'A changed reply' }).waitFor();
  await page.locator('.ewcm-replies .ewcm-item').first().getByRole('button', { name: /^(delete|löschen)$/i }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(delete|löschen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /comment deleted|kommentar gelöscht/i }).first().waitFor();
  await page.waitForFunction(() => !document.querySelector('.ewcm-list')?.textContent?.includes('A changed reply'));
});

test('approval of comments', async () => {
  // the whole site: the page of the administration (saved unchanged: off)
  await page.goto(`${BASE}/app/admin/comments`);
  await idle();
  const site = page.getByLabel(/^(new comments wait for approval|neue kommentare warten)/i);
  assert.equal(await site.isChecked(), false);
  await a11y('approval of comments on the whole site');
  await page.locator('main').getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /approval of comments saved|freigabe von kommentaren gespeichert/i }).first().waitFor();
  // one page: comments wait for approval
  await page.goto(`${BASE}/app/search?q=quokka${run}`);
  await idle();
  await page.locator('.ew-result a').first().click();
  await idle();
  await page.waitForSelector('.ewcm');
  const box = page.locator('.ewcm-moderation-box');
  await box.locator('summary').click();
  await box.getByLabel(/^(approval of comments|freigabe von kommentaren)/i).selectOption('on');
  await a11y('approval of comments of a page');
  await box.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /approval of comments saved|freigabe von kommentaren gespeichert/i }).first().waitFor();
  await page.reload();
  await idle();
  await page.locator('.ewcm .ew-help', { hasText: /wait for approval|warten hier auf eine freigabe/i }).waitFor();
  await page.locator('form.ewcm-form').last().locator('textarea.ewcm-plain').fill(`Waiting ${run}`);
  await page.getByRole('button', { name: /add comment|kommentar hinzufügen/i }).click();
  await page.locator('.ew-toast', { hasText: /waits for approval|wartet auf eine freigabe/i }).first().waitFor();
  const waiting = page.locator('.ewcm-item', { hasText: `Waiting ${run}` });
  await waiting.locator('.ewcm-pending').waitFor();
  await a11y('a comment waiting for approval');
  await waiting.getByRole('button', { name: /^(approve the comment|kommentar von .* freigeben)/i }).click();
  await page.locator('.ew-toast', { hasText: /comment approved|kommentar freigegeben/i }).first().waitFor();
  await page.waitForFunction((t) => ![...document.querySelectorAll('.ewcm-item')].some((x) => x.textContent?.includes(t) && x.querySelector('.ewcm-pending')), `Waiting ${run}`);
  // back to "as above"
  const box2 = page.locator('.ewcm-moderation-box');
  await box2.locator('summary').click();
  await box2.getByLabel(/^(approval of comments|freigabe von kommentaren)/i).selectOption('');
  await box2.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /approval of comments saved|freigabe von kommentaren gespeichert/i }).first().waitFor();
});

test('edit category texts and the default page from the category view', async () => {
  // the first top-level category; a new wiki gives it no default page (the
  // welcome page lies in the category Website): one is placed on its start page
  const [top] = (await call('GET', '/api/v1/categories?parent=0')).filter((c) => !c.personal_root);
  if (!(await call('GET', `/api/v1/categories/${top.id}/start-page`)).elements.length) {
    const el = await call('POST', '/api/v1/elements', { category_id: top.id, type: 'core.html', title: `Start ${run}`, body: { format: 'markdown', source: 'Start text' } });
    await call('PUT', `/api/v1/categories/${top.id}/start-page/${el.id}`, { shown: true });
  }
  await page.goto(BASE + '/');
  await idle();
  await page.locator('.ew-tree a').first().click();
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  // texts are in the settings (tab General), saved with the settings
  const at = new URL(page.url()).pathname;
  await page.locator('main').getByRole('link', { name: /^(category settings|kategorie-einstellungen)$/i }).click();
  await page.getByRole('tab', { name: /^(general|allgemein)$/i, selected: true }).waitFor();
  await idle();
  await page.getByLabel(/^(tags)/i).fill(`start, e2e${run}`);
  await page.getByRole('tab', { name: /^(general|allgemein) \((changed|geändert)\)$/i }).waitFor();
  await a11y('category settings with a change');
  await saveSettings();
  await page.goto(BASE + at);
  await idle();
  await page.waitForSelector(`.ew-tags a[href*="e2e${run}"]`);
  assert.ok(await page.locator('.ew-default-element').getByRole('link', { name: /^(edit page|seite bearbeiten)$/i }).count() === 1, 'edit button for the default page');
});

test('menus, blocks and positions', async () => {
  // menu at a position of the active template, item pointing to a category
  await page.goto(BASE + '/app/admin/menus');
  await idle();
  await page.getByRole('button', { name: /^(add menu|menü hinzufügen)$/i }).click();
  let dlg = page.locator('dialog[open]').first();
  await dlg.waitFor();
  await dlg.getByLabel(/^(menu name|menüname)/i).fill(`Menu ${run}`);
  await dlg.locator('select').first().selectOption('sidebar-bottom');
  // items are listed; one item is edited at a time in its own dialog
  await dlg.getByRole('button', { name: /^(add item|eintrag hinzufügen)$/i }).click();
  const item = page.locator('dialog[open]').last();
  await item.getByLabel(/^(label|beschriftung) \(en\)/i).fill(`Item ${run}`);
  await a11y('menu item dialog');
  await item.locator('button[type=submit]').click();
  // a target is required
  await page.waitForFunction(() => /target|ziel/i.test([...document.querySelectorAll('dialog[open] .ew-form-alert')].pop()?.textContent ?? ''));
  const menuCat = `Menu target ${run}`;
  const menuSpace = await firstSpace();
  await call('POST', '/api/v1/categories', { parent_id: menuSpace.id, titles: { en: menuCat, de: menuCat } });
  await pickCategory(item, /^(category|kategorie)\b/i, menuCat);
  await item.locator('button[type=submit]').click();
  await dlg.locator('.ewm-edit-title', { hasText: `Item ${run}` }).waitFor();
  await a11y('menu dialog');
  await dlg.locator('button[type=submit]').last().click();
  await page.waitForSelector(`.ew-pos--sidebar-bottom a:has-text("Item ${run}")`);
  await a11y('menu administration');
  // a menu is an element: edited on its own page as well, with versions
  const made = (await call('GET', '/api/v1/x/core.menu/menus?all=1')).find((m) => m.name === `Menu ${run}`);
  assert.equal(made.category_id, 0, 'a new menu lies in the category Website');
  await page.goto(`${BASE}/e/${made.id}/edit`);
  await idle();
  const ed = page.locator('.ewm-editor');
  await ed.locator('.ewm-edit-title', { hasText: `Item ${run}` }).waitFor();
  await ed.getByLabel(/^position/i).selectOption('footer');
  await a11y('menu as an element in the editor');
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  await page.waitForURL((u) => u.pathname === `/e/${made.id}`);
  await page.goto(BASE + '/');
  await idle();
  await page.waitForSelector(`.ew-pos--footer a:has-text("Item ${run}")`);
  assert.equal((await call('GET', `/api/v1/elements/${made.id}/revisions`)).length, 2, 'the change is a version of the menu');
  // the old address leads to the menus under Content → By type, items as a table
  await page.goto(BASE + '/app/admin/menus');
  await page.waitForURL((u) => u.pathname === '/app/admin/elements' && u.searchParams.get('type') === 'core.menu');
  await page.getByRole('button', { name: new RegExp(`^(edit|bearbeiten) Menu ${run}$`, 'i') }).click();
  dlg = page.locator('dialog[open]').first();
  await dlg.locator('table.ewm-edit-table').getByRole('rowheader', { name: new RegExp(`Item ${run}`) }).waitFor();
  await a11y('menu items as a table');
  await page.keyboard.press('Escape');
  // a new menu while placing: created in the category Website and placed at once
  const before = await call('GET', '/api/v1/placements/site');
  try {
    await page.goto(`${BASE}/app/admin/templates?tab=placements`);
    await idle();
    await openPosition('footer');
    await page.getByRole('button', { name: /^(new menu here|neues menü hier) …$/i }).click();
    const nd = page.locator('dialog[open]').last();
    await nd.getByLabel(/^(menu name|menüname)/i).fill(`Placed new ${run}`);
    await nd.locator('button[type=submit]').click();
    await page.locator('.ew-placement-pos').getByText(new RegExp(`Placed new ${run}`)).first().waitFor();
    await saveTemplateView();
    const created = (await call('GET', '/api/v1/x/core.menu/menus?all=1')).find((m) => m.name === `Placed new ${run}`);
    assert.ok(created && created.category_id === 0, 'the new menu lies in the category Website');
    assert.ok((await call('GET', '/api/v1/placements/site')).placements.some((p) => p.block === `core.menu/${created.id}` && p.position === 'footer'), 'placed where it was created');
    await call('DELETE', `/api/v1/x/core.menu/menus/${created.id}`);
  } finally {
    await call('PUT', '/api/v1/placements/site', { placements: before.placements });
  }
  // a block: an element of the type Block, placed from its own page
  const bcat = await call('POST', '/api/v1/categories', { titles: { en: `Blocks ${run}` } });
  const blk = await call('POST', '/api/v1/elements', { category_id: bcat.id, type: 'core.block', title: `Contact ${run}`, body: { format: 'html', source: `<p><strong>Contact</strong> block${run}</p>` } });
  assert.equal(blk.hidden, true, 'a block is never listed');
  await page.goto(BASE + `/e/${blk.id}`);
  await idle();
  const where = page.locator('.ewb-where');
  await where.getByText(/not placed yet|noch nicht platziert/i).waitFor();
  await where.getByRole('button', { name: /^(place the block|baustein platzieren)$/i }).click();
  dlg = page.locator('dialog[open]');
  await dlg.waitFor();
  await dlg.getByLabel(/^position$/i).selectOption('footer');
  await a11y('place block dialog');
  await dlg.locator('button[type=submit]').click();
  await where.locator('li').first().waitFor();
  await a11y('where a block is shown');
  await page.goto(BASE + `/c/${bcat.id}`);
  await idle();
  await page.waitForSelector(`.ew-pos--footer .ewb-block:has-text("block${run}")`);
  // the blocks are offered in the placement of the administration
  // the old address of the placement leads to the positions of the site's template
  await page.goto(BASE + '/app/admin/placement');
  await page.waitForURL((u) => u.pathname === '/app/admin/templates' && u.searchParams.has('edit') && u.searchParams.get('tab') === 'placements');
  await page.locator('button.ew-sch-posbtn').first().waitFor();
  // position preview
  await page.goto(BASE + '/?positions=1');
  await idle();
  await page.waitForSelector('.ew-show-positions .ew-pos--content-top');
  await page.getByRole('button', { name: /^(hide positions|positionen ausblenden)$/i }).click();
  assert.equal(await page.locator('.ew-show-positions').count(), 0);
  // the template in use is marked on the plugin page
  await page.goto(BASE + '/app/admin/plugins');
  await idle();
  assert.ok(await page.getByText(/template in use|verwendete vorlage/i).count() >= 1);
  assert.ok(await page.getByRole('button', { name: /^(use as template|als vorlage verwenden):/i }).count() >= 1);
});

test('CMS template', async () => {
  const set = (tpl) => page.evaluate(async (tpl) => {
    const h = { 'Content-Type': 'application/json', 'X-Requested-With': 'ewiki' };
    const cur = await (await __e2eFetch('/api/v1/admin/settings', { headers: h })).json();
    const res = await __e2eFetch('/api/v1/admin/settings', { method: 'PUT', headers: h, body: JSON.stringify({ ui: { ...cur.config.ui, template: tpl } }) });
    if (!res.ok) throw new Error(await res.text());
  }, tpl);
  await set('theme.cms');
  try {
    await page.goto(BASE + '/');
    await idle();
    await page.waitForSelector('.ewcms-header .ewcms-nav-list a');
    await a11y('cms template');
    await page.setViewportSize({ width: 420, height: 800 });
    const burger = page.locator('.ewcms-burger');
    await burger.click();
    assert.equal(await burger.getAttribute('aria-expanded'), 'true');
    assert.ok(await page.locator('.ewcms-nav.is-open').isVisible(), 'off-canvas navigation opens');
    await a11y('cms template mobile navigation');
    await page.keyboard.press('Escape');
    assert.equal(await burger.getAttribute('aria-expanded'), 'false');
    // the modern variant inherits layout and settings and only restyles
    await page.setViewportSize({ width: 1280, height: 900 });
    await set('theme.cms.modern');
    await page.goto(BASE + '/');
    await idle();
    await page.waitForSelector('body.ewcms.ewcms-modern .ewcms-header .ewcms-nav-list a');
    await a11y('cms modern template');
  } finally {
    await page.setViewportSize({ width: 1280, height: 900 });
    await set('theme.wiki');
  }
});

test('templates on phones and tablets: content first, menu and tools closed, nothing too large', async () => {
  const set = (tpl) => call('GET', '/api/v1/admin/settings').then((cur) => call('PUT', '/api/v1/admin/settings', { ui: { ...cur.config.ui, template: tpl } }));
  // portrait and landscape of the usual sizes (WCAG 1.4.10 asks for 320 px)
  const sizes = [[320, 640], [375, 812], [414, 896], [768, 1024], [1024, 768], [640, 320], [812, 375], [896, 414], [1024, 600]];
  const tools = { 'theme.wiki': ['#ewc-sidebar', '#ewc-tools'], 'theme.cms': ['#ewcms-nav', '#ewcms-tools'], 'theme.cms.modern': ['#ewcms-nav', '#ewcms-tools'] };
  // what the later tests find again: the template and the size of the window before
  const before = { template: (await call('GET', '/api/v1/admin/settings')).config.ui.template, viewport: page.viewportSize() };
  try {
    for (const tpl of Object.keys(tools)) {
      await set(tpl);
      for (const [w, hgt] of sizes) {
        await page.setViewportSize({ width: w, height: hgt });
        await page.goto(BASE + '/');
        await idle();
        const where = `${tpl} ${w}×${hgt}`;
        for (const sel of tools[tpl]) assert.ok(await page.locator(sel).isHidden(), `${where}: ${sel} closed at first`);
        const m = await page.evaluate(() => ({ scroll: document.documentElement.scrollWidth, head: document.querySelector('header')?.getBoundingClientRect().height ?? 0 }));
        assert.ok(m.scroll <= w, `${where}: no sideways scrolling (${m.scroll})`);
        // the header leaves the screen to the content: at most a fifth of the height (a bar of 72 px always fits)
        assert.ok(m.head <= Math.max(72, hgt * 0.2), `${where}: header ${m.head} px`);
      }
    }
  } finally {
    await page.setViewportSize(before.viewport);
    await set(before.template);
  }
});

test('templates: a layout that is replaced stops acting (menu open on the phone, back to a category with another template)', async () => {
  const before = { ui: (await call('GET', '/api/v1/admin/settings')).config.ui, viewport: page.viewportSize() };
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Other template ${run}` } })).id;
  try {
    await call('PUT', `/api/v1/categories/${cat}`, { template: 'theme.cms' });
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before.ui, template: 'theme.wiki' } });
    await page.setViewportSize({ width: 390, height: 700 });
    await page.goto(`${BASE}/c/${cat}`);
    await idle();
    await page.locator('.ewcms-app').first().waitFor();
    // to the start page inside the same page of the browser (the wiki template)
    await page.locator('.ewcms-app a[href="/"]').first().click();
    await page.locator('.ewc-app').first().waitFor();
    await idle();
    // the menu of the wiki template is open: the page behind it does not scroll
    await page.locator('.ewc-sidebar-toggle').click();
    await page.waitForFunction(() => document.documentElement.classList.contains('ewc-menu-open'));
    // back, without closing the menu: the category has the CMS template
    await page.goBack();
    await page.locator('.ewcms-app').first().waitFor();
    await idle();
    assert.equal(await page.evaluate(() => document.documentElement.classList.contains('ewc-menu-open')), false, 'the page can scroll again');
    // the phone is turned and back: the layout that is gone does not react any more
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.setViewportSize({ width: 390, height: 700 });
    await idle();
    assert.equal(await page.evaluate(() => document.documentElement.classList.contains('ewc-menu-open')), false, 'still scrolls after the turn');
  } finally {
    await page.setViewportSize(before.viewport);
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui });
    await call('DELETE', `/api/v1/categories/${cat}`).catch(() => {});
  }
});

test('templates: the overview has the tabs for all templates; "Edit" opens the tabs of one template; changes are not lost on leaving', async () => {
  let key = '';
  try {
    await page.goto(`${BASE}/app/admin/templates`);
    await idle();
    const tabNames = async () => (await page.getByRole('tab').allTextContents()).map((x) => x.trim().toLowerCase());
    const de = (await page.evaluate(() => document.documentElement.lang)).startsWith('de');
    assert.deepEqual(await tabNames(), de ? ['übersicht', 'eigene schriften', 'importieren', 'papierkorb'] : ['overview', 'own fonts', 'import', 'trash']);
    // a template of code: its settings and positions, no designer
    await page.getByRole('button', { name: /^(edit|bearbeiten): wiki \/ (documentation|dokumentation)$/i }).click();
    await page.waitForURL((u) => u.searchParams.get('edit') === 'theme.wiki');
    await page.getByRole('heading', { level: 1, name: /^(edit template|template bearbeiten): wiki \/ (documentation|dokumentation)$/i }).waitFor();
    assert.deepEqual(await tabNames(), de ? ['einstellungen', 'positionen', 'platzierungen'] : ['settings', 'positions', 'placements']);
    assert.equal(await page.getByRole('tab', { name: /^(settings|einstellungen)$/i }).getAttribute('aria-selected'), 'true');
    await page.locator('.ew-tplset-form').waitFor();
    await a11y('the edit view of a template');
    // its positions: how it is built, nothing to place there
    await page.getByRole('tab', { name: /^(positions|positionen)$/i }).click();
    await page.waitForURL((u) => u.searchParams.get('edit') === 'theme.wiki' && u.searchParams.get('tab') === 'positions');
    await page.getByRole('heading', { name: /^(positions of this template|positionen dieses templates)$/i }).waitFor();
    assert.equal(await page.locator('.ew-placement').count(), 0, 'no placement on the tab of the positions');
    await a11y('the positions of a template');
    // its placements: for this template
    await page.getByRole('tab', { name: /^(placements|platzierungen)$/i }).click();
    await page.waitForURL((u) => u.searchParams.get('edit') === 'theme.wiki' && u.searchParams.get('tab') === 'placements');
    await page.locator('.ew-placement').first().waitFor();
    // the dashboard is the same for every template: a link to its own page
    await page.getByRole('heading', { name: /^dashboard$/i }).waitFor();
    assert.equal(await page.getByRole('group', { name: /^(tiles for the own dashboard|kacheln für das eigene dashboard)$/i }).count(), 0, 'the offered tiles are under Appearance → Dashboard');
    // "back" in the browser returns to the overview
    await page.goBack();
    await page.waitForURL((u) => !u.searchParams.has('edit'));
    await page.getByRole('tab', { name: /^(overview|übersicht)$/i, selected: true }).waitFor();
    // wait until the overview is drawn and loaded: once the copy request
    // never came when the button was clicked right after going back
    await idle();
    // a copy of a template of data opens in its designer, the third tab
    const created = page.waitForResponse((r) => r.url().endsWith('/api/v1/x/core.template/templates') && r.request().method() === 'POST');
    await page.getByRole('button', { name: /^(duplicate|kopieren|duplizieren): wiki \((data|daten)\)$/i }).click();
    const tpl = await (await created).json();
    key = tpl.key;
    await page.locator('.ewd-structure').waitFor();
    assert.deepEqual(await tabNames(), de ? ['einstellungen', 'positionen', 'platzierungen', 'designer'] : ['settings', 'positions', 'placements', 'designer']);
    assert.equal(await page.getByRole('tab', { name: /^designer$/i }).getAttribute('aria-selected'), 'true');
    assert.equal(new URL(page.url()).searchParams.get('edit'), tpl.id);
    // the edit view is one unit: Save and Cancel below every tab, no own
    // button in the designer; a change that is not saved stays while the
    // tabs change, its tab says so, and leaving the view asks first
    assert.equal(await page.locator('.ewd-designer').getByRole('button', { name: /^(save|speichern)$/i }).count(), 0, 'no own save button in the designer');
    const nameField = page.locator('.ewd-designer input[type=text]').first();
    await nameField.fill(`Unsaved ${run}`);
    await nameField.dispatchEvent('change');
    await page.getByRole('tab', { name: /^designer \((changed|geändert)\)$/i }).waitFor();
    await page.getByRole('tab', { name: /^(settings|einstellungen)$/i }).click();
    await page.locator('.ew-settings-actions').getByRole('button', { name: /^(save|speichern)$/i }).waitFor();
    await page.getByRole('tab', { name: /^designer/i }).click();
    assert.equal(await nameField.inputValue(), `Unsaved ${run}`, 'the change is still there');
    await page.getByRole('link', { name: /^(all templates|alle templates)$/i }).click();
    const ask = page.locator('dialog[open]');
    await ask.getByText(/(not saved yet|noch nicht gespeichert)/i).waitFor();
    await a11y('leaving the edit view of a template with changes');
    await ask.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
    assert.equal(await nameField.inputValue(), `Unsaved ${run}`, 'the change is still there after cancel');
    await page.getByRole('link', { name: /^(all templates|alle templates)$/i }).click();
    await ask.getByRole('button', { name: /^(discard changes|änderungen verwerfen)$/i }).click();
    await page.waitForURL((u) => !u.searchParams.has('edit'));
    // earlier addresses of the tabs lead to the edit view
    await page.goto(`${BASE}/app/admin/templates?tab=positions`);
    await idle();
    await page.waitForURL((u) => u.searchParams.has('edit') && u.searchParams.get('tab') === 'positions');
  } finally {
    if (key) await call('DELETE', `/api/v1/x/core.template/templates/${key}`);
  }
});

test('templates: settings with defaults, contrast warning, live preview, reset; the website uses them', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config.ui;
  const url = '/api/v1/admin/templates/theme.cms/settings';
  try {
    await call('DELETE', url);
    // "Edit" on the card leads to the settings of its template
    await page.goto(`${BASE}/app/admin/templates`);
    await idle();
    await page.getByRole('button', { name: /^(edit|bearbeiten): (website|cms|.*cms.*)/i }).first().click();
    assert.equal(await page.getByRole('tab', { name: /^(settings|einstellungen)$/i }).getAttribute('aria-selected'), 'true');
    await page.goto(`${BASE}/app/admin/templates?tab=settings&t=theme.cms`);
    await idle();
    const form = page.locator('.ew-tplset-form');
    await form.getByRole('group', { name: /^(colours|farben)$/i }).waitFor();
    await form.getByRole('group', { name: /^(logos)$/i }).waitFor();
    const colorField = form.locator('[data-setting="primary_color"]');
    await colorField.getByText(/^(default|vorgabe): #0a3760/i).waitFor();
    // the preview is the website with the draft
    const frame = page.frameLocator('iframe.ew-tplset-frame');
    await frame.locator('.ewcms-app').first().waitFor();
    // too little contrast to white: a warning, gone again with a dark colour
    await colorField.locator('input[type=color]').fill('#ffee00');
    const warning = colorField.locator('.ew-warning');
    await warning.getByText(/(contrast to|der kontrast zu) #ffffff/i).waitFor();
    // saving would be refused: the form names a colour that passes
    await form.locator('.ew-tplset-problem', { hasText: /would pass|würde reichen/i }).waitFor();
    await colorField.locator('input[type=color]').fill('#7a1f1f');
    await warning.waitFor({ state: 'hidden' });
    await page.waitForFunction(() => {
      const doc = document.querySelector('iframe.ew-tplset-frame')?.contentDocument;
      const app = doc?.querySelector('.ewcms-app');
      return !!app && doc.defaultView.getComputedStyle(app).getPropertyValue('--ewcms-primary-l').trim() === '#7a1f1f';
    });
    // a colour of the dark scheme and a font, written as CSS variables of the template
    await form.locator('[data-setting="page_bg_dark"] input[type=color]').fill('#101820');
    await form.locator('[data-setting="font"] select').selectOption('inter');
    // the colour scheme by default (the core adds it to every template with
    // dark colours); the preview shows it unless this person chose one
    await form.locator('[data-setting="color_scheme"] select').selectOption('dark');
    await page.waitForFunction(() => {
      const doc = document.querySelector('iframe.ew-tplset-frame')?.contentDocument;
      return !!doc?.body && (doc.documentElement.dataset.schemeChoice ? true : doc.body.classList.contains('ewc-dark'));
    });
    await page.waitForFunction(() => /html body\.ewc-dark \.ewcms-app\.ewcms-app \{[^}]*--ewcms-page-bg: #101820/.test(document.querySelector('iframe.ew-tplset-frame')?.contentDocument?.getElementById('ew-template-look')?.textContent ?? '')
      && /--ewcms-font: "Inter Variable"/.test(document.querySelector('iframe.ew-tplset-frame')?.contentDocument?.getElementById('ew-template-look')?.textContent ?? ''));
    // a text and a logo (its size comes from the file)
    await form.getByLabel(/^(copyright line|copyright-zeile)/i).fill(`© {year} Settings ${run}`);
    await form.getByLabel(/^(copyright line|copyright-zeile)/i).press('Tab');
    await frame.getByText(`© ${new Date().getFullYear()} Settings ${run}`).waitFor();
    const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAgAAAAGCAIAAABxZ0isAAAAXUlEQVR4nAXBMQEAMAgEsVfCjIiKYK6SV3IzIiqCGUVNJBHiiCssEE+skJJITnITJyQv2UQqojjFLVxQvGILyYQ55hobzDNrpCaa09zGDc1rtpGGGM5wBw8Mb9jhA/3OQpEMoO8GAAAAAElFTkSuQmCC', 'base64');
    await form.locator('[data-setting="logo"] input[type=file]').setInputFiles({ name: 'logo.png', mimeType: 'image/png', buffer: png });
    await frame.locator('img.ewcms-logo-img[width="8"][height="6"]').first().waitFor();
    // the image appears in the form too, with the size the server read
    await form.locator('[data-setting="logo"] img[width="8"][height="6"]').waitFor();
    await a11y('the settings of a template with its preview');
    await saveTemplateView();
    let cur = await call('GET', url);
    assert.deepEqual([...cur.changed].sort(), ['color_scheme', 'copyright', 'font', 'logo', 'page_bg_dark', 'primary_color']);
    assert.equal(cur.values.logo.width, 8, 'the size of the file');
    assert.equal((await call('GET', '/api/v1/site')).templates.find((x) => x.id === 'theme.cms').color_scheme, 'dark', 'the site names the scheme of the settings');
    // the website with the template uses them
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before, template: 'theme.cms' } });
    await page.goto(`${BASE}/`);
    await idle();
    await page.getByText(`© ${new Date().getFullYear()} Settings ${run}`).waitFor();
    // the scheme of the settings is dark (unless this person chose one): the dark colours apply
    if (await page.evaluate(() => !document.documentElement.dataset.schemeChoice)) {
      assert.ok(await page.evaluate(() => document.body.classList.contains('ewc-dark')), 'dark by the settings');
      assert.equal(await page.locator('.ewcms-app').first().evaluate((el) => getComputedStyle(el).getPropertyValue('--ewcms-page-bg').trim()), '#101820');
    } else {
      assert.equal(await page.locator('.ewcms-app').first().evaluate((el) => getComputedStyle(el).getPropertyValue('--ewcms-primary-l').trim()), '#7a1f1f');
    }
    // the wiki template takes its own logo and mark (on narrow screens) from its settings
    const hash = cur.values.logo.hash;
    await call('PUT', '/api/v1/admin/templates/theme.wiki/settings', { values: { logo: hash, mark: hash, logo_height: 60 } });
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before, template: 'theme.wiki' } });
    await page.goto(`${BASE}/`);
    await idle();
    const wikiLogo = page.locator(`.ewc-brand img.ewc-logo[src="/api/v1/files/${hash}"][width="8"][height="6"]`);
    await wikiLogo.waitFor();
    assert.equal(await page.locator(`.ewc-brand source[srcset="/api/v1/files/${hash}"]`).count(), 1, 'the mark on narrow screens');
    assert.equal(await wikiLogo.evaluate((el) => getComputedStyle(el).height), '60px', 'the height of the settings');
    // back to the default: one setting, then all
    await page.goto(`${BASE}/app/admin/templates?tab=settings&t=theme.cms`);
    await idle();
    await form.getByRole('button', { name: /^(back to the default|auf die vorgabe zurücksetzen): (copyright line|copyright-zeile)$/i }).click();
    assert.equal(await form.getByLabel(/^(copyright line|copyright-zeile)/i).inputValue(), '');
    await saveTemplateView();
    cur = await call('GET', url);
    assert.deepEqual([...cur.changed].sort(), ['color_scheme', 'font', 'logo', 'page_bg_dark', 'primary_color']);
    await page.locator('.ew-tplset-form').getByRole('button', { name: /^(reset all|alles zurücksetzen)$/i }).click();
    // the toast of the save before may still be shown: wait for the answer itself
    const deleted = page.waitForResponse((r) => r.url().endsWith(url) && r.request().method() === 'DELETE');
    await page.locator('dialog[open]').getByRole('button', { name: /^(reset all|alles zurücksetzen)$/i }).click();
    assert.equal((await deleted).status(), 204);
    cur = await call('GET', url);
    assert.equal(cur.changed.length, 0);
  } finally {
    await call('DELETE', url);
    await call('DELETE', '/api/v1/admin/templates/theme.wiki/settings');
    await call('PUT', '/api/v1/admin/settings', { ui: before });
  }
});

test('templates of data: their design values are their settings, checked like the design; the website uses them', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config.ui;
  const c = await call('POST', '/api/v1/x/core.template/templates', { names: { en: `Data settings ${run}`, de: `Daten-Einstellungen ${run}` }, copy_of: 'core.template/example-wiki' });
  const url = `/api/v1/admin/templates/${encodeURIComponent(c.id)}/settings`;
  try {
    await page.goto(`${BASE}/app/admin/templates?tab=settings&t=${encodeURIComponent(c.id)}`);
    await idle();
    const form = page.locator('.ew-tplset-form');
    const primary = form.locator('[data-setting="primary"]');
    await primary.getByText(/^(default|vorgabe): #0b5cad/i).waitFor();
    await form.getByRole('group', { name: /^(logos)$/i }).waitFor();
    // the preview is the website with the design and the draft
    await primary.locator('input[type=color]').fill('#1a3a6b');
    await page.waitForFunction(() => {
      const doc = document.querySelector('iframe.ew-tplset-frame')?.contentDocument;
      return !!doc?.body && doc.defaultView.getComputedStyle(doc.body).getPropertyValue('--ew-primary').trim() === '#1a3a6b';
    });
    // text in the colour of the background: the form warns, the server refuses the draft
    const text = form.locator('[data-setting="text"]');
    await text.locator('input[type=color]').fill('#ffffff');
    await text.locator('.ew-warning').waitFor();
    await form.locator('.ew-tplset-problem').getByText(/contrast|kontrast/i).waitFor();
    await form.getByRole('button', { name: /^(back to the default|auf die vorgabe zurücksetzen): text$/i }).click();
    await form.locator('.ew-tplset-problem').waitFor({ state: 'hidden' });
    // a logo and a mark for narrow screens (PNG; the size comes from the file)
    const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAgAAAAGCAIAAABxZ0isAAAAXUlEQVR4nAXBMQEAMAgEsVfCjIiKYK6SV3IzIiqCGUVNJBHiiCssEE+skJJITnITJyQv2UQqojjFLVxQvGILyYQ55hobzDNrpCaa09zGDc1rtpGGGM5wBw8Mb9jhA/3OQpEMoO8GAAAAAElFTkSuQmCC', 'base64');
    await form.locator('[data-setting="logo"] input[type=file]').setInputFiles({ name: 'logo.png', mimeType: 'image/png', buffer: png });
    await form.locator('[data-setting="logo"] img[width="8"][height="6"]').waitFor();
    await form.locator('[data-setting="mark"] input[type=file]').setInputFiles({ name: 'mark.png', mimeType: 'image/png', buffer: png });
    await form.locator('[data-setting="mark"] img[width="8"][height="6"]').waitFor();
    await a11y('the settings of a template of data');
    await saveTemplateView();
    const cur = await call('GET', url);
    assert.deepEqual([...cur.changed].sort(), ['logo', 'mark', 'primary']);
    // the website with this template: its colour, its logo and on narrow screens its mark
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before, template: c.id } });
    await page.goto(`${BASE}/`);
    await idle();
    assert.equal(await page.evaluate(() => getComputedStyle(document.body).getPropertyValue('--ew-primary').trim()), '#1a3a6b');
    const src = `/api/v1/files/${cur.values.logo.hash}`;
    await page.locator(`.ewd-brand img.ewd-logo[src="${src}"]`).waitFor();
    assert.equal(await page.locator(`.ewd-brand source[srcset="${src}"]`).count(), 1, 'the mark on narrow screens');
  } finally {
    await call('PUT', '/api/v1/admin/settings', { ui: before });
    await call('DELETE', url);
    await call('DELETE', `/api/v1/x/core.template/templates/${c.key}`);
    await call('DELETE', `/api/v1/x/core.template/templates/${c.key}?purge=1`);
  }
});

test('default blocks of a template: the wishes with their state, created and placed once, nothing overwritten', async () => {
  const cms = await call('GET', '/api/v1/placements/site?template=theme.cms');
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Site parts ${run}` } });
  let applied = null;
  try {
    await call('PUT', '/api/v1/placements/site?template=theme.cms', { placements: [{ block: 'core.lang', position: 'footer', sort: 1 }] });
    await page.goto(`${BASE}/app/admin/templates?edit=theme.cms&tab=placements`);
    await idle();
    const box = page.getByRole('region', { name: /^(default blocks|standard-bausteine)$/i });
    await box.getByText(/footer links|links im fuß/i).waitFor();
    assert.ok(await box.getByText(/^(to create|wird angelegt)$/i).count() >= 2, 'the wishes are open');
    await pickCategory(box, /^(category of the content blocks|kategorie der inhaltsblöcke)/i, `Site parts ${run}`);
    await a11y('default blocks of a template');
    await box.getByRole('button', { name: /^(create default blocks|standard-bausteine anlegen)$/i }).click();
    const dlg = page.locator('dialog[open]');
    await dlg.getByText(/footer text|text im fuß/i).waitFor();
    const res = page.waitForResponse((r) => r.url().endsWith('/api/v1/admin/templates/wishes') && r.request().method() === 'POST');
    await dlg.getByRole('button', { name: /^(create default blocks|standard-bausteine anlegen)$/i }).click();
    const r = await res;
    assert.equal(r.status(), 200);
    applied = await r.json();
    assert.equal(applied.created.length, 2, 'the menu and the content block');
    await page.getByRole('region', { name: /^(default blocks|standard-bausteine)$/i }).getByText(/^(all default blocks are there\.|alle standard-bausteine sind da\.)$/i).waitFor();
    // placed for the website template; its own placement stays
    const after = (await call('GET', '/api/v1/placements/site?template=theme.cms')).placements.map((x) => `${x.block}@${x.position}`);
    for (const want of ['core.lang@footer', 'core.search@header-tools', `${applied.created.find((b) => b.startsWith('core.menu/'))}@footer-2`, `${applied.created.find((b) => b.startsWith('core.blocks/'))}@footer-1`]) {
      assert.ok(after.includes(want), `placed: ${want} in ${after}`);
    }
    // the content block is not the page of its category
    assert.deepEqual((await call('GET', `/api/v1/categories/${cat.id}/start-page`)).elements, []);
  } finally {
    await call('PUT', '/api/v1/placements/site?template=theme.cms', { placements: cms.placements });
    for (const b of applied?.created ?? []) {
      const [kind, id] = b.split('/');
      if (kind === 'core.menu') await call('DELETE', `/api/v1/x/core.menu/menus/${id}`).catch(() => {});
      if (kind === 'core.blocks') await call('DELETE', `/api/v1/elements/${id}`).catch(() => {});
    }
  }
});

test('default blocks of a template of data: wished for in the designer, saved with the design', async () => {
  const tpl = await call('POST', '/api/v1/x/core.template/templates', { names: { en: `Wishing ${run}` }, copy_of: 'core.template/example-wiki' });
  try {
    await page.goto(`${BASE}/app/admin/templates?edit=${encodeURIComponent(tpl.id)}&tab=designer`);
    const box = page.getByRole('region', { name: /^(default blocks|standard-bausteine)$/i });
    await box.waitFor();
    await box.getByRole('button', { name: /^(add a default block|standard-baustein hinzufügen)$/i }).click();
    const wish = page.getByRole('region', { name: /^(default blocks|standard-bausteine)$/i }).locator('fieldset.ewd-wish').first();
    await wish.getByLabel(/^(kind|art)$/i).selectOption('core.menu');
    const again = page.getByRole('region', { name: /^(default blocks|standard-bausteine)$/i }).locator('fieldset.ewd-wish').first();
    await again.getByLabel(/^name \(en\)$/i).fill(`Side ${run}`);
    await again.getByLabel(/^name \(en\)$/i).press('Tab');
    await page.getByRole('region', { name: /^(default blocks|standard-bausteine)$/i }).locator('fieldset.ewd-wish').first().getByLabel(/^position$/i).selectOption('sidebar');
    await a11y('default blocks in the designer');
    const saved = page.waitForResponse((r) => r.url().includes(`/api/v1/x/core.template/templates/${tpl.key}`) && r.request().method() === 'PUT');
    await page.locator('.ew-settings-actions').getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);
    const ws = await call('GET', `/api/v1/admin/templates/wishes?template=${encodeURIComponent(tpl.id)}`);
    assert.deepEqual(ws.map((w) => [w.instance, w.names?.en, w.position, w.state]), [['core.menu', `Side ${run}`, 'sidebar', 'todo']]);
  } finally {
    await call('DELETE', `/api/v1/x/core.template/templates/${tpl.key}`).catch(() => {});
  }
});

test('placements belong to their template: each template keeps its own, switching shows them, the other stay', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config.ui;
  const wiki = await call('GET', '/api/v1/placements/site?template=theme.wiki');
  const cms = await call('GET', '/api/v1/placements/site?template=theme.cms');
  const footerCount = async () => {
    const b = page.locator('button.ew-sch-posbtn[data-schema-position="footer"]');
    await b.waitFor();
    return Number(/\d+/.exec(await b.locator('.ew-sch-count').textContent())[0]);
  };
  try {
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before, template: 'theme.wiki' } });
    await call('PUT', '/api/v1/placements/site?template=theme.wiki', { placements: [{ block: 'core.lang', position: '' }] });
    await call('PUT', '/api/v1/placements/site?template=theme.cms', { placements: [{ block: 'core.lang', position: 'footer', sort: 1 }] });
    // the tab of each template shows its own
    await page.goto(`${BASE}/app/admin/templates?edit=theme.cms&tab=placements`);
    await idle();
    const inCms = await footerCount();
    await page.goto(`${BASE}/app/admin/templates?edit=theme.wiki&tab=placements`);
    await idle();
    assert.equal(await footerCount(), inCms - 1, 'the language is in the footer of the website template only');
    // a page shows the placements of its template
    const langInFooter = () => page.locator('footer .ew-lang, footer [data-block="core.lang"]').count();
    await page.goto(`${BASE}/`);
    await idle();
    assert.equal(await langInFooter(), 0, 'not with the wiki template');
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before, template: 'theme.cms' } });
    await page.goto(`${BASE}/`);
    await idle();
    assert.ok(await langInFooter() > 0, 'in the footer with the website template');
    // back to the wiki: its placements are unchanged
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before, template: 'theme.wiki' } });
    const w = await call('GET', '/api/v1/placements/site?template=theme.wiki');
    assert.deepEqual(w.placements.map((x) => [x.block, x.position]), [['core.lang', '']]);
  } finally {
    await call('PUT', '/api/v1/placements/site?template=theme.wiki', { placements: wiki.placements });
    await call('PUT', '/api/v1/placements/site?template=theme.cms', { placements: cms.placements });
    await call('PUT', '/api/v1/admin/settings', { ui: before });
  }
});

test('the content area of a page in the designer: areas built like the frame, by keyboard; a category with this template shows it', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config.ui;
  const tpl = await call('POST', '/api/v1/x/core.template/templates', { names: { en: `No aside ${run}` }, copy_of: 'core.template/example-wiki' });
  // the template of a category of its own (the page is built with it before the frame is)
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `No aside ${run}` } });
  await call('PUT', `/api/v1/categories/${cat.id}`, { template: tpl.id });
  const el = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'core.html', title: `Narrow ${run}`, body: { format: 'markdown', source: 'Text.' } });
  try {
    await page.goto(`${BASE}/app/admin/templates?edit=${encodeURIComponent(tpl.id)}&tab=designer`);
    const area = page.locator('.ewd-page-structure');
    await area.waitFor();
    await area.scrollIntoViewIfNeeded();
    // the area with the side column: its required position stays, the side column goes
    await area.getByRole('button', { name: /^side:/ }).click();
    const props = page.locator('.ewd-props');
    await props.getByRole('button', { name: /^(remove|entfernen): (page|seite): (side column|seitenspalte)$/i }).click();
    assert.equal(await props.getByRole('button', { name: /^(remove|entfernen): (page|seite): (properties|eigenschaften)$/i }).count(), 0, 'a required position cannot be removed');
    assert.equal(await props.getByRole('button', { name: /^(delete area|bereich löschen)$/i }).isDisabled(), true, 'an area with a required position cannot be deleted');
    // the width of the area with the keyboard (row) and its least height (handle)
    await area.getByRole('button', { name: /^(row|zeile) 3 /i }).click();
    const width = props.getByRole('slider', { name: /^(width of|breite von) side/i });
    await width.focus();
    await page.keyboard.press('ArrowLeft');
    await page.keyboard.press('ArrowLeft');
    assert.equal(await page.locator('.ewd-props').getByRole('slider', { name: /^(width of|breite von) side/i }).getAttribute('aria-valuenow'), '18');
    await area.getByRole('button', { name: /^side:/ }).click();
    const height = page.locator('.ewd-props').getByRole('slider', { name: /^(height of|höhe von) side$/i });
    await height.focus();
    await page.keyboard.press('ArrowUp');
    assert.equal(await page.locator('.ewd-props').getByRole('slider', { name: /^(height of|höhe von) side$/i }).getAttribute('aria-valuenow'), '2');
    // a new row: its area takes the position no area holds; taken out and
    // added again; then the area deleted (the row with it)
    await area.getByRole('button', { name: /^(add row|zeile hinzufügen)$/i }).click();
    assert.equal(await area.getByRole('button', { name: /^area-1: (page|seite): (side column|seitenspalte)$/i }).count(), 1, 'the side column is in the new area');
    await page.locator('.ewd-props').getByRole('button', { name: /^(remove|entfernen): (page|seite): (side column|seitenspalte)$/i }).click();
    await page.locator('.ewd-props .ew-form-alert').waitFor();
    await page.locator('.ewd-props').getByRole('button', { name: /^(add|hinzufügen)$/i }).click();
    assert.equal(await area.getByRole('button', { name: /^area-1: (page|seite): (side column|seitenspalte)$/i }).count(), 1, 'added again');
    await page.locator('.ewd-props').getByRole('button', { name: /^(delete area|bereich löschen)$/i }).click();
    assert.equal(await area.getByRole('button', { name: /^area-1:/ }).count(), 0, 'the area is gone');
    await a11y('the content area of a page in the designer');
    // the preview: the page read and edited
    await page.locator('.ewd-preview input').first().fill(`/e/${el.id}`);
    await page.locator('.ewd-preview input').first().press('Tab');
    await page.locator('.ewd-preview').getByRole('button', { name: /^(edit|bearbeiten)$/i }).click();
    assert.equal(await page.locator('.ewd-preview').getByRole('button', { name: /^(edit|bearbeiten)$/i }).getAttribute('aria-pressed'), 'true');
    assert.match(await page.locator('iframe.ewd-frame').getAttribute('src'), new RegExp(`/e/${el.id}/edit\\?ewd-preview=1$`));
    // a block in the side column before the design loses it
    await call('PUT', `/api/v1/placements/site?template=${encodeURIComponent(tpl.id)}`, { placements: [{ block: 'core.element.watch', position: 'element-aside' }] });
    const saved = page.waitForResponse((r) => new URL(r.url()).pathname.endsWith(`/templates/${tpl.key}`) && r.request().method() === 'PUT');
    await page.locator('.ew-settings-actions').getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);
    const design = (await call('GET', `/api/v1/x/core.template/templates/${tpl.key}`)).template.design;
    const side = design.page.rows.flatMap((r) => r.blocks).find((b) => b.id === 'side');
    assert.deepEqual(side.positions, ['element-properties']);
    assert.equal(side.width, 18);
    assert.equal(side.height, 2);
    // the server refuses blocks there, the page has no such position
    const logged = errors.length;
    await assert.rejects(call('PUT', `/api/v1/placements/site?template=${encodeURIComponent(tpl.id)}`, { placements: [{ block: 'core.element.watch', position: 'element-aside' }] }));
    // the refusal above is expected (400): not counted as an error
    errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 400/.test(e)));
    // the page in the category with this template: its layout, without the side column
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    await page.locator('[data-page-block="body"]').waitFor();
    assert.equal(await page.locator('[data-position="element-aside"]').count(), 0, 'no side column on the page');
    assert.equal(await page.locator('[data-page-block="side"] [data-position="element-properties"]').count(), 1);
    // the template warns about the block at the position it lost: on its card and in its placements
    await page.goto(`${BASE}/app/admin/templates`);
    await idle();
    const card = page.locator(`li[data-template="${tpl.id}"]`);
    await card.locator('.ew-notice--warn').waitFor();
    await card.getByText(/^(which blocks\?|welche bausteine\?)$/i).click();
    assert.match(await card.locator('.ew-notice--warn li').first().textContent(), /element-aside/);
    await a11y('a template with a block at a position it does not have');
    // the placement offers only its positions
    await page.goto(`${BASE}/app/admin/templates?edit=${encodeURIComponent(tpl.id)}&tab=placements`);
    await idle();
    await page.locator('.ew-notice--warn').first().waitFor();
    await page.locator('.ew-placement-view').getByRole('button', { name: /^(page|seite)$/i }).click();
    await page.locator('button.ew-sch-posbtn[data-schema-position="element-content"]').waitFor();
    assert.equal(await page.locator('button.ew-sch-posbtn[data-schema-position="element-aside"]').count(), 0);
  } finally {
    await call('PUT', '/api/v1/admin/settings', { ui: before });
    await call('DELETE', `/api/v1/categories/${cat.id}`).catch(() => {});
    await call('DELETE', `/api/v1/x/core.template/templates/${tpl.key}`).catch(() => {});
  }
});

test('switching to a template without placements offers to take over those of the template before', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config.ui;
  const tpl = await call('POST', '/api/v1/x/core.template/templates', { names: { en: `Take over ${run}` }, copy_of: 'core.template/example-wiki' });
  const site = await call('GET', `/api/v1/placements/site?template=${encodeURIComponent(before.template)}`);
  try {
    // the template of the site has a placement of its own
    await call('PUT', `/api/v1/placements/site?template=${encodeURIComponent(before.template)}`, { placements: [...site.placements, { block: 'core.lang', position: 'footer', sort: 99 }] });
    await page.goto(`${BASE}/app/admin/templates`);
    await idle();
    const card = page.locator(`li[data-template="${tpl.id}"]`);
    await card.getByRole('button', { name: /^(use for the website|für die website verwenden):/i }).click();
    const dialog = page.getByRole('dialog');
    await dialog.waitFor();
    await a11y('offer to take over the placements');
    const copied = page.waitForResponse((r) => new URL(r.url()).pathname === '/api/v1/placements/copy');
    // the page reloads itself afterwards: waited for, so no call of a later
    // step (or test) runs into the reload
    const reloaded = page.waitForEvent('load');
    await dialog.getByRole('button', { name: /^(take over|übernehmen)$/i }).click();
    assert.equal((await copied).status(), 200);
    await reloaded;
    const usage = await call('GET', '/api/v1/admin/templates/usage');
    assert.ok(usage.placements[tpl.id] > 0, 'the new template has the placements now');
    const mine = await call('GET', `/api/v1/placements/site?template=${encodeURIComponent(tpl.id)}`);
    assert.ok(mine.placements.some((x) => x.block === 'core.lang' && x.position === 'footer'));
  } finally {
    await call('PUT', '/api/v1/admin/settings', { ui: before });
    await call('PUT', `/api/v1/placements/site?template=${encodeURIComponent(before.template)}`, { placements: site.placements });
    await call('DELETE', `/api/v1/x/core.template/templates/${tpl.key}`).catch(() => {});
  }
});

test('elements that show a category: overview with description, pages and subcategories; list of pages; the display changed in the editor', async () => {
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Zoo ${run}` }, descriptions: { en: 'All about the zoo.' }, tags: ['zoo'] });
  await call('POST', '/api/v1/categories', { titles: { en: `Birds ${run}` }, parent_id: cat.id });
  for (const title of ['Okapi', 'Lynx', 'Otter']) await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'core.html', title: `${title} ${run}`, body: { format: 'markdown', source: `About the ${title}.` } });
  const ov = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'content.category.overview', title: `Zoo overview ${run}`,
    body: { category_id: 0, display: { view: 'cards', sort: 'title' }, description: true, subcategories: true } });
  await page.goto(`${BASE}/e/${ov.id}`);
  await idle();
  const widget = page.locator('.ewcat');
  await widget.getByText('All about the zoo.').waitFor();
  await widget.locator('.ew-overview--cards').waitFor();
  assert.equal(await widget.locator('.ew-overview--cards li').count(), 3, 'the three pages, not the overview itself');
  assert.deepEqual(await widget.locator('.ew-overview--cards h3').allTextContents(), [`Lynx ${run}`, `Okapi ${run}`, `Otter ${run}`], 'by title');
  await widget.getByRole('link', { name: `Birds ${run}` }).waitFor();
  await a11y('an element that shows a category');
  // the display is the element's: a table, chosen in the editor
  await page.goto(`${BASE}/e/${ov.id}/edit`);
  await idle();
  await page.getByLabel(/^(kind|art)$/i).selectOption('table');
  await page.getByLabel(/^(show the subcategories|die unterkategorien zeigen)$/i).uncheck();
  await a11y('the editor of an element that shows a category');
  const saved = page.waitForResponse((r) => new URL(r.url()).pathname === `/api/v1/elements/${ov.id}` && r.request().method() === 'PUT');
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  assert.equal((await saved).status(), 200);
  await page.goto(`${BASE}/e/${ov.id}`);
  await idle();
  await page.locator('.ewcat .ew-overview--table table').waitFor();
  assert.equal(await page.locator('.ewcat').getByRole('link', { name: `Birds ${run}` }).count(), 0, 'no subcategories any more');
  // a list of pages: the pages only
  const list = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'content.category.pages', title: `Zoo pages ${run}`, body: { category_id: 0, display: { view: 'list' } } });
  await page.goto(`${BASE}/e/${list.id}`);
  await idle();
  await page.locator('.ewcat .ew-overview--list').waitFor();
  assert.equal(await page.locator('.ewcat').getByText('All about the zoo.').count(), 0, 'no description');
});

test('templates: placements of a template in the schematic', async () => {
  const before = await call('GET', '/api/v1/placements/site');
  try {
    // the search, hidden on phones only
    await call('PUT', '/api/v1/placements/site', { placements: [{ block: 'core.search', position: 'footer', sort: 10, options: { hide: ['mobile'] } }] });
    await page.goto(`${BASE}/app/admin/templates?tab=placements`);
    await idle();
    assert.equal(await page.getByRole('tab', { name: /^(placements|platzierungen)$/i }).getAttribute('aria-selected'), 'true');
    const footer = page.locator('button.ew-sch-posbtn[data-schema-position="footer"]');
    const count = async () => Number(/\d+/.exec(await footer.locator('.ew-sch-count').textContent())[0]);
    const n = await count();
    assert.ok(n >= 1, 'the search is in the footer');
    await openPosition('footer');
    const sec = page.locator('.ew-placement-pos');
    const badge = sec.getByText(/^(hidden on this device|auf diesem gerät ausgeblendet)$/i);
    assert.equal(await badge.count(), 0, 'shown on a desktop');
    await page.locator('.ew-sch-devices button[data-device="phone"]').click();
    await page.locator('button.ew-sch-posbtn[data-schema-position="footer"]').click();
    await badge.waitFor();
    // on a phone the tools of the wiki template are behind their button
    assert.equal(await page.locator('button.ew-sch-posbtn[data-schema-position="header-tools"]').getAttribute('data-state'), 'behind');
    await a11y('positions and placements on a phone');
    await page.locator('.ew-sch-devices button[data-device="desktop"]').click();
    // the dashboard is the same for every template: arranged under Appearance → Dashboard,
    // not among the pages of a template (decision 17)
    assert.equal(await page.locator('.ew-placement-view').getByRole('button', { name: /^(dashboard)$/i }).count(), 0, 'no dashboard in the placements of a template');
    // the page of a category has the positions of a page; each view lists only its own parts there
    // (decision of the project owner, 30.11.2026)
    for (const [name, mine, other] of [[/^(category start page|kategorie-startseite)$/i, 'core.category.title', 'core.element.title'], [/^(page|seite)$/i, 'core.element.title', 'core.category.title']]) {
      await page.locator('.ew-placement-view').getByRole('button', { name }).click();
      await page.locator('button.ew-sch-posbtn[data-schema-position="element-header"]').click();
      const at = page.locator('.ew-placement-pos');
      await at.locator('select[data-key="' + mine + '@element-header:where"]').waitFor();
      assert.equal(await at.locator('select[data-key="' + other + '@element-header:where"]').count(), 0, `${mine} without ${other}`);
    }
    // add a block at the footer, a second one there; then save
    await page.locator('button.ew-sch-posbtn[data-schema-position="footer"]').click();
    const add = page.getByRole('combobox', { name: /^(block to add at footer|baustein für fußbereich)$/i });
    await add.selectOption('core.lang');
    await sec.getByRole('button', { name: /^(show|anzeigen)$/i }).click();
    await footer.locator('.ew-sch-count', { hasText: new RegExp(`^${n + 1} `) }).waitFor();
    await saveTemplateView();
    const saved = await call('GET', '/api/v1/placements/site');
    assert.ok(saved.placements.some((p) => p.block === 'core.lang' && p.position === 'footer'), JSON.stringify(saved.placements));
    assert.ok(saved.placements.some((p) => p.block === 'core.search' && p.position === 'footer'));
  } finally {
    await call('PUT', '/api/v1/placements/site', { placements: before.placements });
  }
});

test('templates of data look like their templates of code: colours, fonts, headings and logo, light and dark, on every device', async () => {
  // the examples of the designer are the counterparts of the wiki template
  // and of "Website (CMS) modern" (docs: what the designer cannot express)
  const pairs = [['theme.wiki', 'core.template/example-wiki'], ['theme.cms.modern', 'core.template/example-cms']];
  const devices = [[1280, 800], [820, 1180], [390, 844]];
  const before = { ui: (await call('GET', '/api/v1/admin/settings')).config.ui, viewport: page.viewportSize() };
  // the welcome page itself: the start page of the category Website is
  // arranged per template (placements belong to their template)
  const welcome = `${BASE}/e/${(await call('GET', '/api/v1/categories/0/start-page')).elements[0]}`;
  const look = () => page.evaluate(() => {
    const bg = (el) => {
      for (let e = el; e; e = e.parentElement) {
        const c = getComputedStyle(e).backgroundColor;
        if (c && c !== 'rgba(0, 0, 0, 0)' && c !== 'transparent') return c;
      }
      return getComputedStyle(document.documentElement).backgroundColor;
    };
    const first = (f) => f.split(',')[0].replace(/"/g, '').trim();
    const h1 = document.querySelector('main h1');
    const p = document.querySelector('main .ew-pos--element-content p');
    const a = document.querySelector('main a[href]');
    // the link to the start page: the logo of Enterprise Wiki like the
    // templates of code (and the name of the site next to it when it has one)
    const brand = document.querySelector('header a[href="/"]');
    return { page: bg(p), text: getComputedStyle(p).color, link: getComputedStyle(a).color,
      font: first(getComputedStyle(p).fontFamily), headingFont: first(getComputedStyle(h1).fontFamily),
      heading: getComputedStyle(h1).color, headingSize: Math.round(parseFloat(getComputedStyle(h1).fontSize)),
      logo: brand?.querySelector('img')?.getAttribute('src') ?? null, brandText: brand?.textContent?.trim() ?? '' };
  });
  try {
    for (const scheme of ['light', 'dark']) {
      await call('PUT', '/api/v1/scheme', { scheme });
      for (const [w, hgt] of devices) {
        await page.setViewportSize({ width: w, height: hgt });
        for (const [code, data] of pairs) {
          const got = {};
          for (const id of [code, data]) {
            await call('PUT', '/api/v1/admin/settings', { ui: { ...before.ui, template: id } });
            await page.goto(welcome);
            await idle();
            await page.locator('main h1').first().waitFor();
            got[id] = await look();
            // the header in one line like the template of code (an empty
            // area takes no room: regression, the tools wrapped)
            got[id].headerHeight = await page.evaluate(() => Math.round(document.querySelector('header')?.getBoundingClientRect().height ?? 0));
          }
          if (code === 'theme.wiki' && w === 1280) {
            assert.ok(got[data].headerHeight <= got[code].headerHeight * 1.5 + 8, `header of ${data}: ${got[data].headerHeight} px, ${code}: ${got[code].headerHeight} px`);
          }
          delete got[data].headerHeight;
          delete got[code].headerHeight;
          assert.deepEqual(got[data], got[code], `${data} like ${code} (${scheme}, ${w} px)`);
        }
      }
    }
    // guests see "Log in" as a primary button in the header of a template of
    // data: its text keeps its colour (regression: it took the colour of the
    // header, contrast 2.1)
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before.ui, template: 'core.template/example-wiki' } });
    const guest = await browser.newContext({ viewport: { width: 1280, height: 800 }, bypassCSP: true });
    try {
      const g = await guest.newPage();
      await g.goto(`${BASE}/`);
      await g.locator('header a.ew-btn--primary').first().waitFor();
      await a11y('a template of data for guests', g);
    } finally { await guest.close(); }
  } finally {
    await call('PUT', '/api/v1/scheme', { scheme: '' }).catch(() => {});
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui });
    await page.setViewportSize(before.viewport);
  }
});

test('templates: the schematic of each device shows the positions where the page has them', async () => {
  const set = (tpl) => call('GET', '/api/v1/admin/settings').then((cur) => call('PUT', '/api/v1/admin/settings', { ui: { ...cur.config.ui, template: tpl } }));
  // the sizes of the devices of the schematic (core/templateSchema.ts)
  const devices = { desktop: [1280, 800], tablet: [820, 1180], phone: [390, 844], 'phone-landscape': [844, 390] };
  const ids = ['theme.wiki', 'theme.cms', 'theme.cms.modern', 'core.template/example-wiki', 'core.template/example-cms', 'core.template/example-university'];
  const before = { template: (await call('GET', '/api/v1/admin/settings')).config.ui.template, viewport: page.viewportSize() };
  try {
    // what the schematics say, device by device
    await page.goto(`${BASE}/app/admin/templates`);
    await idle();
    const schema = {};
    for (const d of Object.keys(devices)) {
      const b = page.locator(`.ew-sch-devices button[data-device="${d}"]`);
      await b.click();
      assert.equal(await b.getAttribute('aria-pressed'), 'true');
      await page.locator(`.ew-sch[data-device="${d}"]`).first().waitFor();
      schema[d] = await page.evaluate((ids) => Object.fromEntries(ids.map((id) => [id,
        [...document.querySelectorAll(`.ew-sch[data-template="${CSS.escape(id)}"] [data-schema-position]`)].map((x) => [x.dataset.schemaPosition, x.dataset.state])])), ids);
      if (d === 'phone') await a11y('the overview of templates on a phone');
    }
    // the page in the same size: closed behind a button, hidden, or shown
    const real = (names) => page.evaluate((names) => {
      const main = document.getElementById('main');
      // closed: inside an element that is not shown and that a button opens
      // (the button itself is not shown while there is nothing behind it)
      const closed = (el) => {
        // an area with nothing placed in it takes no room at all (wherever
        // the schematic puts it): "empty" matches every state
        if (!el.closest('.ewd-block--area')?.querySelector('.ew-pos:not(:empty)') && el.closest('.ewd-block--area')) return 'empty';
        for (let x = el; x; x = x.parentElement) {
          if (!x.id || x.checkVisibility()) continue;
          if ([...document.querySelectorAll(`button[aria-controls="${CSS.escape(x.id)}"]`)].some((b) => b.getAttribute('aria-expanded') === 'false')) return true;
        }
        return false;
      };
      return [...document.querySelectorAll('.ew-pos[data-position]')].filter((el) => !main?.contains(el) && names.includes(el.dataset.position))
        .map((el) => [el.dataset.position, closed(el) === 'empty' ? 'empty' : closed(el) ? 'behind' : el.parentElement.checkVisibility() ? 'shown' : 'hidden']);
    }, names);
    for (const id of ids) {
      await set(id);
      for (const [d, [w, hgt]] of Object.entries(devices)) {
        const want = schema[d][id];
        assert.ok(want.length > 0, `${id} has a schematic`);
        await page.setViewportSize({ width: w, height: hgt });
        // nothing remembered from earlier tests (a hidden side column)
        await page.evaluate(() => { for (const k of Object.keys(localStorage)) if (k === 'ewc-sidebar' || k.startsWith('ewd-collapsed:')) localStorage.removeItem(k); });
        await page.goto(BASE + '/');
        await idle();
        const got = new Map(await real(want.map(([p]) => p)));
        const where = `${id} on ${d}`;
        for (const [p, st] of want) {
          assert.ok(got.has(p), `${where}: the page has ${p}`);
          if (got.get(p) === 'empty') continue;
          if (st === 'shown') assert.notEqual(got.get(p), 'behind', `${where}: ${p} is not behind a button`);
          else assert.equal(got.get(p), st, `${where}: ${p} is ${st}`);
        }
        // what is shown comes in the same order as on the page
        const shown = want.filter(([, st]) => st === 'shown').map(([p]) => p);
        assert.deepEqual([...got.keys()].filter((p) => shown.includes(p) && got.get(p) !== 'empty'), shown.filter((p) => got.get(p) !== 'empty'), `${where}: order`);
      }
    }
  } finally {
    await page.setViewportSize(before.viewport);
    await set(before.template);
  }
});

/** moreAction chooses an action of a category in "More actions" (edit mode). */
async function moreAction(name) {
  const more = page.locator('main').getByRole('button', { name: /^(more actions|weitere aktionen)$/i });
  if ((await more.getAttribute('aria-expanded')) !== 'true') await more.click();
  await page.locator('main .ew-more-panel').getByRole('button', { name }).click();
}

/** saveSettings saves the category settings (one unit: the button Save
 * below the tabs) and waits until the page shows the saved state. */
async function saveSettings() {
  const loaded = page.waitForResponse((r) => /\/api\/v1\/categories\/\d+$/.test(new URL(r.url()).pathname) && r.request().method() === 'GET');
  await page.locator('.ew-settings-actions').getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /^(saved|gespeichert)\.?$/i }).first().waitFor();
  await loaded;
  await idle();
}

/** saveTemplateView saves the edit view of a template (one unit: the
 * button Save below the tabs) and waits until no tab has changes left. */
async function saveTemplateView() {
  await page.locator('.ew-settings-actions').getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /^(saved|gespeichert)\.?$/i }).first().waitFor();
  await page.waitForFunction(() => ![...document.querySelectorAll('main [role=tab]')].some((x) => /\((changed|geändert)\)$/.test(x.textContent ?? '')));
}

/** Opens a position in the schematic of the placements (Administration →
 * Templates → Positions and placements, or the placement of a category),
 * first choosing the page shown in the content when given. */
async function openPosition(pos, view) {
  if (view) await page.locator('.ew-placement-view').getByRole('button', { name: view }).click();
  const b = page.locator(`button.ew-sch-posbtn[data-schema-position="${pos}"]`).first();
  await b.click();
  assert.equal(await b.getAttribute('aria-pressed'), 'true');
  await page.locator('.ew-placement-pos h3', { hasText: `(${pos})` }).waitFor();
}

/** Calls the API with the browser session (the page must be on the wiki). */
const callOnce = (method, path, body) => page.evaluate(async ([method, path, body]) => {
  const res = await __e2eFetch(path, { method, headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'ewiki' }, body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await res.text();
  if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${text}`);
  return text ? JSON.parse(text) : null;
}, [method, path, body]);

/**
 * call is callOnce; a reading call (GET) that a reload of the page cut off
 * (some views reload themselves shortly after saving, such as the settings)
 * is asked again once the page has loaded. A changing call is never
 * repeated: it may have reached the server already.
 */
const call = async (method, path, body) => {
  try {
    return await callOnce(method, path, body);
  } catch (e) {
    if (method !== 'GET' || !/Execution context was destroyed/.test(String(e))) throw e;
    await page.waitForLoadState('load');
    await idle();
    return callOnce(method, path, body);
  }
};

let m6Cat = 0;
async function m6Category() {
  if (!m6Cat) {
    await page.goto(BASE + '/');
    await idle();
    const c = await call('POST', '/api/v1/categories', { titles: { en: `M6 ${run}` } });
    m6Cat = c.id;
  }
  return m6Cat;
}

test('multilevel menu: dropdown with a submenu', async () => {
  const cat = await m6Category();
  const sub = await call('POST', '/api/v1/x/core.menu/menus', { name: `Sub ${run}`, location: '', items: [
    { type: 'category', category_id: cat }, { type: 'url', label: { en: `Deep ${run}` }, url: '/app/search' }] });
  await call('POST', '/api/v1/x/core.menu/menus', { name: `Main ${run}`, location: 'header-nav', items: [
    { type: 'heading', label: { en: `Group ${run}` }, children: [{ type: 'menu', menu_id: sub.id, label: { en: `More ${run}` } }] }] });
  await page.goto(BASE + '/');
  await idle();
  const toggle = page.getByRole('button', { name: `Group ${run}` });
  await toggle.waitFor();
  assert.equal(await toggle.getAttribute('aria-expanded'), 'false');
  await toggle.click();
  assert.equal(await toggle.getAttribute('aria-expanded'), 'true');
  // every target at least 24 × 24 px (WCAG 2.5.8; found by axe in the CI)
  for (const b of await page.locator('.ew-overview--tree .ew-tree-open, .ew-overview--tree .ew-tree-toggle').all()) {
    const box = await b.boundingBox();
    assert.ok(box && box.width >= 24 && box.height >= 24, `target of ${JSON.stringify(box)}`);
  }
  const more = page.getByRole('button', { name: `More ${run}` });
  await more.click();
  await page.getByRole('link', { name: `Deep ${run}` }).waitFor();
  await a11y('open multilevel menu');
  await page.keyboard.press('Escape');
  assert.equal(await more.getAttribute('aria-expanded'), 'false');
});

test('watch a page and subscribe to a category feed', async () => {
  const cat = await m6Category();
  await call('PUT', `/api/v1/categories/${cat}`, { feed: 'recursive' });
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Watched ${run}`, body: { format: 'html', source: '<p>x</p>' } });
  await page.goto(BASE + `/e/${el.id}`);
  await idle();
  await page.getByRole('button', { name: /^(watch|beobachten)$/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByLabel(/new content|neuer inhalt/i).check();
  await a11y('watch dialog');
  await dlg.locator('button[type=submit]').click();
  await page.getByRole('button', { name: /^(watching|beobachtet)$/i }).waitFor();
  await page.goto(BASE + `/c/${cat}`);
  await idle();
  assert.equal(await page.locator('link[rel=alternate][type="application/atom+xml"]').count(), 1);
  await page.getByRole('button', { name: /^feed:/i }).click();
  const dlg2 = page.locator('dialog[open]');
  await dlg2.locator('input[readonly]').first().waitFor();
  // the public addresses carry no key
  assert.doesNotMatch(await dlg2.locator('input[readonly]').first().inputValue(), /token=/);
  await a11y('feed dialog');
  // a personal link: a key of its own, shown once
  const before = (await call('GET', '/api/v1/me/feed-keys')).length;
  await dlg2.getByRole('button', { name: /^(create a personal link|persönlichen link erzeugen)$/i }).click();
  await dlg2.getByText(/shown only this once|nur dieses eine mal gezeigt/i).waitFor();
  const personal = dlg2.locator('.ew-feed-personal input[readonly]');
  assert.equal(await personal.count(), 2, 'Atom and RSS');
  const url = await personal.first().inputValue();
  assert.match(url, /token=ft_[0-9a-f]{96}/);
  const keys = await call('GET', '/api/v1/me/feed-keys');
  assert.equal(keys.length, before + 1);
  assert.ok(!JSON.stringify(keys).includes(/token=(ft_[0-9a-f]+)/.exec(url)[1]), 'the list never has the key');
  // the feed reader reads with the key, without a session
  const res = await page.request.fetch(url, { headers: { cookie: '' } });
  assert.equal(res.status(), 200);
  await a11y('feed dialog with a personal link');
  await page.keyboard.press('Escape');
  await call('DELETE', `/api/v1/me/feed-keys/${keys[0].id}`);
});

test('blog: posts, search and new post', async () => {
  const cat = await m6Category();
  const blogCat = await call('POST', '/api/v1/categories', { parent_id: cat, titles: { en: `News ${run}` } });
  const blog = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.blog', title: `Blog ${run}`,
    body: { category_id: blogCat.id, recursive: true, per_page: 2, layout: 'cards', feed: true, show_date: true, show_author: true, intro: { format: 'markdown', source: 'Our **news**' } } });
  for (const n of [1, 2, 3]) {
    await call('POST', '/api/v1/elements', { via: blog.id, category_id: blogCat.id, type: 'core.html', title: `Post ${n} ${run}`, body: { format: 'html', source: `<p>About giraffes ${n}</p>` }, tags: [`tag${n % 2}`] });
  }
  await page.goto(BASE + `/e/${blog.id}`);
  await idle();
  // on its own page the controls of the blog are blocks of the page
  await page.locator('.ew-pos--element-header .ewb-search').waitFor();
  await page.locator('.ew-pos--element-toolbar').getByRole('button', { name: /^(new post|neuer beitrag)$/i }).waitFor();
  assert.equal(await page.locator('.ewb-toolbar').count(), 0, 'no toolbar of its own on the page of the blog');
  assert.equal(await page.locator('.ewb-post').count(), 2);
  await a11y('blog');
  await page.getByRole('button', { name: /older posts|ältere beiträge/i }).click();
  await page.waitForFunction(() => document.querySelectorAll('.ewb-post').length === 1);
  await page.getByRole('searchbox', { name: /search the blog|im blog suchen/i }).fill('giraffes');
  await page.locator('.ewb-search button[type=submit]').click();
  await page.waitForFunction(() => document.querySelectorAll('.ewb-hit').length === 3);
  // moved for this page: the search below the content, the feed hidden
  await call('PUT', `/api/v1/placements/instance?target=${blog.id}`, { placements: [{ block: 'content.blog.search', position: 'element-footer', sort: 1 }, { block: 'content.blog.feed', position: '' }] });
  await page.reload();
  await idle();
  await page.locator('.ew-pos--element-footer .ewb-search').waitFor();
  assert.equal(await page.getByRole('button', { name: /^feed:/i }).count(), 0, 'feed hidden');
  await page.getByRole('searchbox', { name: /search the blog|im blog suchen/i }).fill('giraffes');
  await page.locator('.ewb-search button[type=submit]').click();
  await page.waitForFunction(() => document.querySelectorAll('.ewb-hit').length === 3);
  // embedded (default element of a category): the blog shows its controls itself
  const front = await call('POST', '/api/v1/categories', { parent_id: cat, titles: { en: `Front ${run}` } });
  const shown = await call('POST', '/api/v1/elements', { category_id: front.id, type: 'content.blog', title: `Front blog ${run}`, body: { category_id: blogCat.id, per_page: 2 } });
  await call('PUT', `/api/v1/categories/${front.id}/start-page/${shown.id}`, { shown: true });
  await page.goto(BASE + `/c/${front.id}`);
  await idle();
  await page.locator('.ewb-toolbar .ewb-search').waitFor();
  await page.locator('.ewb-toolbar').getByRole('button', { name: /^(new post|neuer beitrag)$/i }).click();
  await page.waitForURL(/\/c\/\d+\/new\?type=core\.html&via=\d+&return=/);
});

test('labels of an instance: own texts of the blog per language', async () => {
  const cat = await m6Category();
  const blog = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.blog', title: `Labelled ${run}`, body: { category_id: cat } });
  await page.goto(`${BASE}/e/${blog.id}`);
  await idle();
  await page.locator('.ew-pos--element-header .ewb-search').waitFor();
  await page.getByRole('button', { name: /^(labels|beschriftungen)$/i }).click();
  const dlg = page.locator('dialog[open]');
  const group = dlg.getByRole('group', { name: /^(new post|neuer beitrag)$/i });
  await group.waitFor();
  await a11y('labels of an instance');
  await group.getByRole('textbox', { name: /^(english|englisch)$/i }).fill('Write an article');
  await group.getByRole('textbox', { name: /^(german|deutsch)$/i }).fill('Artikel schreiben');
  await dlg.locator('button[type=submit]').click();
  await page.getByRole('button', { name: /^(write an article|artikel schreiben)$/i }).waitFor();
  const l = await call('GET', `/api/v1/elements/${blog.id}/labels`);
  const np = l.labels.find((x) => x.key === 'content.blog.new_post');
  assert.equal(np.value.en, 'Write an article');
  assert.equal(np.value.de, 'Artikel schreiben');
});

test('permissions of an instance: a blog editor without page permissions, own permissions', async () => {
  const cat = await m6Category();
  const blog = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.blog', title: `Rights blog ${run}`, body: { category_id: cat } });
  const name = `blogger${run}`;
  const pw = 'Blog-Passw0rd-1!';
  const u = await call('POST', '/api/v1/admin/users', { username: name, password: pw, display_name: `Blogger ${run}` });
  await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'user', subject_id: u.id, permissions: 1 });
  await page.goto(BASE + `/e/${blog.id}`);
  await idle();
  await page.getByRole('button', { name: /^(permissions|rechte)$/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByText(/independent of the permissions for pages|unabhängig von den rechten für seiten/i).waitFor({ state: 'attached' }); // an explanation: hidden unless the person shows help texts
  await dlg.getByLabel(/^(applies to|gilt für)/i).selectOption('user');
  await pickPerson(dlg, name);
  await dlg.getByRole('button', { name: /^(add a person, group or role|person, gruppe oder rolle hinzufügen)$/i }).click();
  const rule = dlg.getByRole('group', { name: new RegExp(`Blogger ${run}`) });
  await rule.getByRole('checkbox', { name: /^(write posts|beiträge schreiben)/i }).check();
  await rule.getByRole('checkbox', { name: /^(change all posts|alle beiträge ändern)/i }).check();
  await a11y('permissions of an instance');
  await dlg.getByRole('tab', { name: /(changed|geändert)\)$/i }).waitFor();
  await dlg.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /^(saved|gespeichert)/i }).first().waitFor();
  await dlg.waitFor({ state: 'detached' });
  const r = await call('GET', `/api/v1/elements/${blog.id}/rights`);
  assert.deepEqual(r.rules.filter((x) => x.subject_id === u.id).map((x) => [x.subject_id, x.actions]), [[u.id, ['content.blog.edit', 'content.blog.write']]]);
  // whoever created the blog manages it by a rule of the blog
  assert.deepEqual(r.rules.filter((x) => x.subject_id !== u.id).map((x) => x.actions), [['content.blog.manage']]);
  // the person sees their own permissions (no rules of others)
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`blogger: ${e.message}`));
  try {
    await p2.goto(BASE + '/app/login?local=1');
    await p2.locator('input[name=username]').fill(name);
    await p2.locator('input[type=password]').fill(pw);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((x) => !x.pathname.startsWith('/app/login'));
    await p2.goto(BASE + `/e/${blog.id}`);
    await p2.getByRole('button', { name: /^(permissions|rechte)$/i }).click();
    const own = p2.locator('dialog[open]');
    await own.getByText(/you have these permissions here|diese rechte haben sie hier/i).waitFor();
    await own.getByText(/^(change all posts|alle beiträge ändern)$/i).waitFor();
    await own.getByText(/^(change own posts|eigene beiträge ändern)$/i).waitFor();
    await own.getByText(/^(write posts|beiträge schreiben)$/i).waitFor();
    assert.equal(await own.getByRole('checkbox').count(), 0, 'no rules to change');
    await own.getByRole('button', { name: /close|schließen/i }).first().click();
    // a post in the real editor on behalf of the blog, without page permissions
    await p2.getByRole('button', { name: /^(new post|neuer beitrag)$/i }).click();
    await p2.waitForURL(/\/c\/\d+\/new\?type=core\.html&via=\d+&return=/);
    await p2.getByLabel(/^(title|titel)/i).fill(`Via ${run}`);
    await p2.locator('.ewe-prose').click();
    await p2.keyboard.type(`Written by the blogger ${run}`);
    assert.equal(await opens('e', () => p2.locator('form.ew-edit-form button[type=submit]').first().click(), p2), blog.id);
    const posts = await call('GET', `/api/v1/x/content.blog/elements/${blog.id}/posts?lang=en`);
    const written = posts.items.find((x) => x.title === `Via ${run}`);
    assert.ok(written, 'the post is in the blog');
    assert.equal((await call('GET', `/api/v1/elements/${written.id}`)).owner_instance, blog.id, 'written on behalf of the blog');
  } finally { await ctx2.close(); }
});

test('parts of managing: given alone in the rule editor, locked under manage; the look alone in the settings', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Parts ${run}` } })).id;
  const name = `looker${run}`;
  const pw = 'Look-Passw0rd-1!';
  const u = await call('POST', '/api/v1/admin/users', { username: name, password: pw, display_name: `Looker ${run}` });
  await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'user', subject_id: u.id, permissions: 1, actions: ['core.categories.look'] });
  // the rule editor: the parts in a group of their own; manage ticks and locks them
  await page.goto(BASE + `/c/${cat}/settings?tab=permissions`);
  await idle();
  await page.getByRole('button', { name: new RegExp(`^(edit permissions of|rechte von) .*Looker ${run}`, 'i') }).click();
  const dlg = page.locator('dialog[open]');
  const parts = dlg.getByRole('group', { name: /^(parts of managing|teile der verwaltung)$/i });
  const look = parts.getByRole('checkbox', { name: /^(change the look of the category|aussehen der kategorie ändern)/i });
  const del = parts.getByRole('checkbox', { name: /^(delete the category|kategorie löschen)/i });
  const manage = dlg.getByRole('checkbox', { name: /^(manage category|kategorie verwalten)/i });
  assert.ok(await look.isChecked() && await look.isEnabled(), 'the part given is ticked');
  assert.ok(!(await del.isChecked()), 'the others are not');
  await manage.check();
  assert.ok(await del.isChecked() && await del.isDisabled() && await look.isDisabled(), 'manage includes every part');
  await a11y('rule editor with the parts of managing');
  await manage.uncheck();
  assert.ok(await look.isChecked() && await look.isEnabled() && !(await del.isChecked()), 'the single choice comes back');
  await dlg.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
  await dlg.waitFor({ state: 'detached' });
  // the person with the look alone: only its tabs, the other settings locked
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`looker: ${e.message}`));
  try {
    await p2.goto(BASE + '/app/login?local=1');
    await p2.locator('input[name=username]').fill(name);
    await p2.locator('input[type=password]').fill(pw);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((x) => !x.pathname.startsWith('/app/login'));
    await p2.goto(BASE + `/c/${cat}/settings`);
    await p2.getByRole('tab', { name: /^(appearance and content|darstellung und inhalte)$/i }).waitFor();
    assert.equal(await p2.getByRole('tab', { name: /^(insights|auswertung)$/i }).count(), 0, 'no insights without the part');
    assert.equal(await p2.getByRole('tab', { name: /^(export and import|export und import)$/i }).count(), 0, 'no export without the part');
    await p2.getByText(/^(some settings are locked|einige einstellungen sind gesperrt)/i).first().waitFor();
    assert.ok(await p2.getByRole('textbox', { name: /^(title|titel)/i }).first().isDisabled(), 'the texts need their own part');
    await p2.getByRole('tab', { name: /^(appearance and content|darstellung und inhalte)$/i }).click();
    const accent = p2.getByRole('checkbox', { name: /^(own accent color|eigene akzentfarbe)$/i });
    await accent.waitFor();
    assert.ok(await accent.isEnabled(), 'the look can be changed');
    const types = p2.getByRole('group', { name: /^(allowed element types|erlaubte elementtypen)$/i });
    assert.ok(await types.getByRole('checkbox').first().isDisabled(), 'the allowed types are the rules of the category');
    await a11y('category settings with the look alone', p2);
    await accent.check();
    const saved = p2.waitForResponse((r) => r.url().endsWith(`/api/v1/categories/${cat}/settings`) && r.request().method() === 'PUT');
    await p2.getByRole('button', { name: /^(save|speichern)$/i }).first().click();
    assert.equal((await saved).status(), 200);
    const st = await call('GET', `/api/v1/categories/${cat}/settings`);
    assert.ok(st.own.accent, 'the accent colour is saved');
  } finally { await ctx2.close(); }
});

test('groups of a category: created in the tab Groups, filled, named with the category in the permission dialog', async () => {
  const title = `Team ${run}`;
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: title, de: title } })).id;
  const member = await call('POST', '/api/v1/admin/users', { username: `gm${run}`, password: 'Group-Passw0rd-1!', display_name: `Grace ${run}` });
  await page.goto(BASE + `/c/${cat}/settings?tab=groups`);
  await idle();
  await page.getByRole('button', { name: /^(new group|neue gruppe)$/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByLabel(/^(name)/i).fill('Editors');
  await dlg.getByLabel(/^(applies in|gilt in)/i).selectOption('subtree');
  await dlg.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await dlg.waitFor({ state: 'detached' });
  const sec = page.getByRole('region', { name: 'Editors' });
  await sec.waitFor();
  await pickPerson(sec, `Grace ${run}`);
  await sec.getByRole('button', { name: /^(add people to|personen zu) editors/i }).click();
  // the list of members (not the choice in the picker) shows her once saved
  await sec.locator('.ew-member-list li', { hasText: `Grace ${run}` }).waitFor();
  const groups = await call('GET', `/api/v1/categories/${cat}/groups`);
  assert.deepEqual(groups.map((g) => [g.name, g.scope, g.members.map((m) => m.id)]), [['Editors', 'subtree', [member.id]]]);
  await a11y('groups of a category');
  // edited, a member removed, a second group deleted again
  await sec.getByRole('button', { name: /^(edit editors|editors bearbeiten)$/i }).click();
  const ed = page.locator('dialog[open]');
  await ed.getByLabel(/^(description|beschreibung)/i).fill('Who writes');
  await ed.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await ed.waitFor({ state: 'detached' });
  await page.getByRole('region', { name: 'Editors' }).getByText('Who writes').waitFor();
  await call('PUT', `/api/v1/category-groups/${groups[0].id}/members/${member.id}`, {}); // (already a member: no change)
  await page.getByRole('region', { name: 'Editors' }).getByRole('button', { name: new RegExp(`^(remove|entfernen) Grace ${run}|Grace ${run} aus Editors entfernen`, 'i') }).click();
  await page.getByRole('region', { name: 'Editors' }).getByText(/^(no members|keine mitglieder)/i).waitFor();
  await page.getByRole('button', { name: /^(new group|neue gruppe)$/i }).click();
  const nd2 = page.locator('dialog[open]');
  await nd2.getByLabel(/^(name)/i).fill('Interim');
  await nd2.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await nd2.waitFor({ state: 'detached' });
  await page.getByRole('region', { name: 'Interim' }).getByRole('button', { name: /^(delete interim|interim löschen)$/i }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(delete|löschen)$/i }).click();
  await page.getByRole('region', { name: 'Interim' }).waitFor({ state: 'detached' });
  await pickPerson(page.getByRole('region', { name: 'Editors' }), `Grace ${run}`);
  await page.getByRole('region', { name: 'Editors' }).getByRole('button', { name: /^(add people to|personen zu) editors/i }).click();
  await page.getByRole('region', { name: 'Editors' }).locator('.ew-member-list li', { hasText: `Grace ${run}` }).waitFor();
  // the permission dialog offers it with the name of its category
  await page.getByRole('tab', { name: /^(permissions|berechtigungen)$/i }).click();
  await page.getByRole('button', { name: /^(add permission|berechtigung hinzufügen)$/i }).click();
  const add = page.locator('dialog[open]');
  const opt = add.locator('option', { hasText: `${title} / Editors` });
  assert.equal(await opt.count(), 1, 'the group of the category is offered');
  await add.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
  // the first rules of a new subcategory offer it too (it applies below)
  await page.goto(`${BASE}/c/${cat}`);
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') await edit.click();
  await idle();
  await page.getByRole('button', { name: /new subcategory|neue unterkategorie/i }).click();
  const nd = page.locator('dialog[open]');
  await nd.getByRole('tab', { name: /^(permissions|berechtigungen)$/i }).click();
  await nd.getByRole('button', { name: /^(add permission|berechtigung hinzufügen)$/i }).click();
  const inner = page.locator('dialog[open]').last();
  await inner.locator('option', { hasText: `${title} / Editors` }).waitFor({ state: 'attached' });
  await inner.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
  await nd.getByRole('button', { name: /^(cancel|abbrechen)$/i }).first().click();
  // sharing a page there offers it as well
  const pg = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Plan ${run}`, body: { format: 'markdown', source: 'x' } });
  await page.goto(`${BASE}/e/${pg.id}`);
  await idle();
  await page.getByRole('button', { name: /^(share|teilen)/i }).first().click();
  const sd = page.locator('dialog[open]');
  await sd.getByText(`${title} / Editors`).first().waitFor();
  await sd.getByRole('button', { name: /close|schließen/i }).first().click();
});

test('placement: scope for a category – by default only the category itself, pages and subcategories when chosen', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Scope ${run}` } })).id;
  const sub = (await call('POST', '/api/v1/categories', { titles: { en: `Scope sub ${run}` }, parent_id: cat })).id;
  const inIt = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `In scope ${run}`, body: { format: 'markdown', source: 'x' } });
  try {
    await page.goto(`${BASE}/c/${cat}/settings?tab=placement`);
    await idle();
    await openPosition('header-tools');
    await page.getByRole('combobox', { name: /^(position of search|position von suche)$/i }).selectOption('footer');
    // the schematic follows the block to the footer
    assert.equal(await page.locator('button.ew-sch-posbtn[data-schema-position="footer"]').getAttribute('aria-pressed'), 'true');
    const pages = page.getByRole('checkbox', { name: /^(also on the pages of this category|auch auf den seiten dieser kategorie): (search|suche)$/i });
    const subs = page.getByRole('checkbox', { name: /^(also in the subcategories|auch in den unterkategorien): (search|suche)$/i });
    assert.ok(!(await pages.isChecked()) && !(await subs.isChecked()), 'by default only the category itself');
    await subs.check();
    await subs.uncheck();
    await page.locator('[aria-live=polite]', { hasText: /subcategories|unterkategorien/i }).waitFor({ state: 'attached' });
    assert.ok(!(await pages.isChecked()) && !(await subs.isChecked()), 'both unchecked after redrawing');
    await a11y('scope of a placement');
    await saveSettings();
    const stored = (await call('GET', `/api/v1/placements/category?target=${cat}`)).placements.find((p) => p.block === 'core.search');
    assert.ok(!stored.include_pages && !stored.include_subcategories, 'stored with its scope');
    // the page of the category: search in the footer
    await page.goto(`${BASE}/c/${cat}`);
    await idle();
    await page.locator('.ew-pos--footer form[role=search]').waitFor();
    // a page in it and the subcategory: the placement of the site (header)
    for (const url of [`${BASE}/e/${inIt.id}`, `${BASE}/c/${sub}`]) {
      await page.goto(url);
      await idle();
      await page.locator('.ew-pos--header-tools form[role=search]').waitFor();
      assert.equal(await page.locator('.ew-pos--footer form[role=search]').count(), 0, `no search in the footer: ${url}`);
    }
    // a block hidden in the category gets the same scope: hidden here and on
    // its pages, but not in the subcategories
    await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [] });
    await page.goto(`${BASE}/c/${cat}/settings?tab=placement`);
    await idle();
    await openPosition('header-tools');
    await page.getByRole('combobox', { name: /^(position of search|position von suche)$/i }).selectOption('');
    const hidden = page.getByRole('region', { name: /^(hidden in this category|in dieser kategorie ausgeblendet)$/i });
    await hidden.getByText(/^(search|suche)$/i).waitFor();
    const hsubs = hidden.getByRole('checkbox', { name: /^(also in the subcategories|auch in den unterkategorien): (search|suche)$/i });
    const hpages = hidden.getByRole('checkbox', { name: /^(also on the pages of this category|auch auf den seiten dieser kategorie): (search|suche)$/i });
    assert.ok(!(await hsubs.isChecked()) && !(await hpages.isChecked()), 'hidden only in the category itself by default');
    await hpages.check();
    await page.locator('[aria-live=polite]', { hasText: /pages|seiten/i }).waitFor({ state: 'attached' });
    await a11y('scope of a hidden block');
    await saveSettings();
    const hiddenRow = (await call('GET', `/api/v1/placements/category?target=${cat}`)).placements.find((p) => p.block === 'core.search');
    assert.ok(hiddenRow && hiddenRow.position === '' && hiddenRow.include_pages && !hiddenRow.include_subcategories, 'stored hidden, with its pages, without the subcategories');
    await page.goto(`${BASE}/c/${cat}`);
    await idle();
    await page.locator('main').waitFor();
    assert.equal(await page.locator('form[role=search]').count(), 0, 'no search in the category');
    await page.goto(`${BASE}/c/${sub}`);
    await idle();
    await page.locator('.ew-pos--header-tools form[role=search]').waitFor();
    // and back to what is inherited
    await page.goto(`${BASE}/c/${cat}/settings?tab=placement`);
    await idle();
    await hidden.getByRole('button', { name: /^(show as above again|wieder wie darüber anzeigen): (search|suche)$/i }).click();
    assert.equal(await hidden.count(), 0, 'nothing hidden any more');
    await saveSettings();
    assert.equal((await call('GET', `/api/v1/placements/category?target=${cat}`)).placements.length, 0, 'nothing of its own');
  } finally {
    await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [] });
  }
});

test('placement: search in the footer for the site, no category tree in one category, the user menu stays', async () => {
  const cat = await m6Category();
  try {
    await page.goto(`${BASE}/app/admin/templates?tab=placements`);
    await idle();
    await page.getByRole('heading', { name: /^(placement of the building blocks|platzierung der bausteine)$/i }).waitFor();
    await openPosition('header-tools');
    await a11y('placement administration');
    await page.getByRole('combobox', { name: /^(position of search|position von suche)$/i }).selectOption('footer');
    await saveTemplateView();
    await page.locator('.ew-pos--footer form[role=search]').waitFor();
    assert.equal(await page.locator('.ew-pos--header-tools form[role=search]').count(), 0, 'search left the header');
    // a category without the category tree (its subcategories too)
    await page.goto(`${BASE}/c/${cat}/settings?tab=placement`);
    await idle();
    await openPosition('sidebar');
    await page.getByRole('combobox', { name: /^(position of category tree|position von kategoriebaum)$/i }).selectOption('');
    await a11y('placement of a category');
    await saveSettings();
    await page.goto(`${BASE}/c/${cat}`);
    await idle();
    await page.locator('.ew-pos--footer form[role=search]').waitFor();
    assert.equal(await page.locator('nav.ew-tree').count(), 0, 'no tree in the category');
    await page.goto(`${BASE}/`);
    await idle();
    await page.locator('nav.ew-tree').waitFor();
    // a menu is a block of its own: placed a second time in the footer
    const menu = await call('POST', '/api/v1/x/core.menu/menus', { name: `Placed ${run}`, location: 'sidebar', items: [{ label: { en: 'Home', de: 'Start' }, type: 'url', url: '/' }] });
    try {
      await page.goto(`${BASE}/app/admin/templates?tab=placements`);
      await idle();
      await openPosition('sidebar');
      await page.getByRole('combobox', { name: new RegExp(`^(position of|position von) (menu|menü): placed ${run}$`, 'i') }).waitFor();
      await call('PUT', '/api/v1/placements/site', { placements: [{ block: `core.menu/${menu.id}`, position: 'sidebar', sort: 1 }, { block: `core.menu/${menu.id}`, position: 'footer', sort: 1 }] });
      await page.goto(`${BASE}/`);
      await idle();
      await page.locator('.ew-pos--footer nav', { hasText: 'Home' }).first().waitFor();
      await page.locator('.ew-pos--sidebar nav', { hasText: 'Home' }).first().waitFor();
      await a11y('a menu placed twice');
    } finally {
      await call('DELETE', `/api/v1/x/core.menu/menus/${menu.id}`);
    }
    // the user menu cannot get lost: hidden on the site, it still appears
    await call('PUT', '/api/v1/placements/site', { placements: [{ block: 'core.user', position: '' }] });
    await page.reload();
    await idle();
    await page.locator('.ew-user-menu').waitFor();
  } finally {
    await call('PUT', '/api/v1/placements/site', { placements: [] });
    await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [] });
  }
});

test('arrange one page: title hidden (kept for screen readers), share below the content', async () => {
  const cat = await m6Category();
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Arranged ${run}`, body: { format: 'html', source: '<p>arranged</p>' } });
  try {
    // the site placement offers the positions of a page
    await page.goto(`${BASE}/app/admin/templates?tab=placements`);
    await idle();
    await openPosition('element-toolbar', /^(page|seite)$/i);
    await page.getByRole('heading', { name: /^(page: toolbar|seite: werkzeugleiste) \(element-toolbar\)$/i }).waitFor();
    await openPosition('element-header');
    await page.getByRole('combobox', { name: /^(position of title of the page|position von titel der seite)$/i }).waitFor();
    await a11y('the placements of a page in the schematic');
    // the page: title in the header, actions in the toolbar
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    await page.locator('.ew-pos--element-header h1', { hasText: `Arranged ${run}` }).waitFor();
    await page.locator('.ew-pos--element-toolbar[role=group]').getByRole('button', { name: /^(share|teilen)/i }).waitFor();
    const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
    if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
    await page.getByRole('button', { name: /^(arrange page|seite anordnen)$/i }).click();
    const dlg = page.locator('dialog[open]');
    await dlg.getByRole('combobox', { name: /^(position of title of the page|position von titel der seite)$/i }).selectOption('');
    await dlg.getByRole('combobox', { name: /^(position of share|position von teilen)$/i }).selectOption('element-footer');
    // the management of the page cannot be hidden, and only positions of a page are offered
    const manage = dlg.getByRole('combobox', { name: /^(position of managing the page|position von seite verwalten)/i });
    // (an element page is read and edited in one layout: also the areas of the editing)
    assert.deepEqual(await manage.locator('option').evaluateAll((o) => o.map((x) => x.value)), ['element-header', 'element-toolbar', 'element-info', 'element-format', 'element-content', 'element-properties', 'element-aside', 'element-fields', 'element-footer', 'element-controls']);
    await a11y('arranging one page');
    await dlg.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-toast', { hasText: /placement saved|platzierung gespeichert/i }).first().waitFor();
    await page.locator('dialog[open]').waitFor({ state: 'detached' });
    await page.locator('.ew-pos--element-footer').getByRole('button', { name: /^(share|teilen)/i }).waitFor();
    assert.equal(await page.locator('.ew-pos--element-header h1').count(), 0, 'no visible title');
    assert.equal(await page.getByRole('heading', { level: 1, name: `Arranged ${run}` }).count(), 1, 'the heading stays for screen readers');
    await a11y('page without a visible title');
    const lv = await call('GET', `/api/v1/placements/instance?target=${el.id}`);
    assert.deepEqual(lv.placements.map((x) => `${x.block}@${x.position}`).sort(), ['core.element.title@', 'core.share@element-footer']);
    const off = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
    if ((await off.getAttribute('aria-pressed')) === 'true') { await off.click(); await idle(); }
  } finally {
    await call('PUT', `/api/v1/placements/instance?target=${el.id}`, { placements: [] });
  }
});

test('placement in the editor: set while creating a page, changed while editing, only the parts of its type', async () => {
  const cat = await m6Category();
  let id = 0;
  try {
    await page.goto(`${BASE}/c/${cat}/new`);
    await idle();
    await page.getByLabel(/^(title|titel)/i).fill(`Placed ${run}`);
    await page.locator('.ewe-prose').click();
    await page.keyboard.type('placed text');
    const section = page.locator('details.ew-editor-placement');
    await section.locator('summary').click();
    const title = section.getByRole('combobox', { name: /^(position of title of the page|position von titel der seite)$/i });
    await title.waitFor();
    // a page of the type "page": the parts of the blog are not offered
    assert.equal(await section.getByRole('combobox', { name: /blog/i }).count(), 0, 'no parts of another type');
    await title.selectOption('');
    await section.getByRole('combobox', { name: /^(position of share|position von teilen)$/i }).selectOption('element-footer');
    await a11y('placement in the editor of a new page');
    await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
    await page.waitForURL(/\/e\/\d+$/);
    id = Number(new URL(page.url()).pathname.split('/').pop());
    await idle();
    // saved for the page that was created
    let lv = await call('GET', `/api/v1/placements/instance?target=${id}`);
    assert.deepEqual(lv.placements.map((x) => `${x.block}@${x.position}`).sort(), ['core.element.title@', 'core.share@element-footer']);
    await page.locator('.ew-pos--element-footer').getByRole('button', { name: /^(share|teilen)/i }).waitFor();
    assert.equal(await page.locator('.ew-pos--element-header h1').count(), 0, 'no visible title');
    // editing: the section shows the own placement; changed with the page
    await page.goto(`${BASE}/e/${id}/edit`);
    await idle();
    await page.locator('details.ew-editor-placement summary').click();
    const share = page.locator('details.ew-editor-placement').getByRole('combobox', { name: /^(position of share|position von teilen)$/i });
    assert.equal(await share.inputValue(), 'element-footer');
    await share.selectOption('element-toolbar');
    await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
    await page.waitForURL(new RegExp(`/e/${id}$`));
    lv = await call('GET', `/api/v1/placements/instance?target=${id}`);
    assert.deepEqual(lv.placements.map((x) => `${x.block}@${x.position}`).sort(), ['core.element.title@', 'core.share@element-toolbar']);
    // not opened: saving the page leaves the placement as it is
    await page.goto(`${BASE}/e/${id}/edit`);
    await idle();
    await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
    await page.waitForURL(new RegExp(`/e/${id}$`));
    lv = await call('GET', `/api/v1/placements/instance?target=${id}`);
    assert.equal(lv.placements.length, 2);
  } finally {
    if (id) await call('DELETE', `/api/v1/elements/${id}`).catch(() => undefined);
  }
});

test('one layout for reading and editing: empty areas take no room in every template, on every device', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config.ui;
  const cat = await m6Category();
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Layout ${run}`, body: { format: 'html', source: '<p>Some text.</p>' } });
  const size = page.viewportSize();
  // empty areas are not shown; a side column without anything is gone; no
  // scrolling to the side
  const check = () => page.evaluate(() => {
    const bad = [];
    for (const p of document.querySelectorAll('main .ew-pos[data-position^="element-"]')) {
      if (!p.childElementCount && getComputedStyle(p).display !== 'none') bad.push(`${p.dataset.position} empty but shown`);
    }
    // an area, and a row, with nothing in them is gone (and leaves no gap)
    for (const area of document.querySelectorAll('main .ew-page-block, main .ew-page-row')) {
      const used = [...area.querySelectorAll('.ew-pos')].some((c) => c.childElementCount) || !!area.querySelector(':scope > :not(.ew-pos):not(.ew-page-block)');
      if (!used && getComputedStyle(area).display !== 'none') bad.push(`empty ${area.dataset.pageBlock ? `area ${area.dataset.pageBlock}` : `row ${area.dataset.pageRow}`} shown`);
    }
    if (document.documentElement.scrollWidth > document.documentElement.clientWidth + 1) bad.push('scrolls to the side');
    return bad;
  });
  try {
    for (const tpl of ['theme.wiki', 'theme.cms', 'theme.cms.modern', 'core.template/example-wiki', 'core.template/example-cms', 'core.template/example-university']) {
      await call('PUT', '/api/v1/admin/settings', { ui: { ...before, template: tpl } });
      for (const width of [1280, 820, 390]) {
        await page.setViewportSize({ width, height: 900 });
        for (const path of [`/e/${el.id}`, `/e/${el.id}/edit`]) {
          await page.goto(`${BASE}${path}`);
          await idle();
          await page.locator('[data-position="element-content"]').first().waitFor();
          if (path.endsWith('/edit')) await page.locator('.ew-pos--element-controls').getByRole('button', { name: /^(publish|veröffentlichen)$/i }).waitFor();
          assert.deepEqual(await check(), [], `${tpl}, ${width} px, ${path}`);
          if (width === 1280) await a11y(`${tpl}: ${path.endsWith('/edit') ? 'editing' : 'reading'} a page`);
        }
      }
    }
  } finally {
    if (size) await page.setViewportSize(size);
    await call('PUT', '/api/v1/admin/settings', { ui: before });
  }
});

test('editing page: one layout with the page; tags and the formatting bar in the side column, the parts of the editing stay; typed text survives', async () => {
  const cat = await m6Category();
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Edited ${run}`, body: { format: 'html', source: '<p>edit me</p>' } });
  try {
    // read: the areas of the editing are empty and take no room
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    for (const p of ['element-format', 'element-fields', 'element-properties', 'element-controls']) {
      assert.equal(await page.locator(`.ew-pos--${p}`).evaluate((x) => [x.childElementCount, getComputedStyle(x).display]).then(([n, d]) => n === 0 && d === 'none'), true, `${p} empty while reading`);
    }
    // default: the formatting bar above the content, tags and comment below, the control panel at the end
    await page.goto(`${BASE}/e/${el.id}/edit`);
    await idle();
    await page.locator('.ew-pos--element-format [role=toolbar]').waitFor();
    await page.locator('.ew-pos--element-fields').getByRole('textbox', { name: /^(tags|schlagwörter)/i }).waitFor();
    await page.locator('.ew-pos--element-controls').getByRole('button', { name: /^(publish|veröffentlichen)$/i }).waitFor();
    // blocks of the page only with "show while editing"
    assert.equal(await page.locator('.ew-pos--element-toolbar').getByRole('button', { name: /^(watch|beobachten)/i }).count(), 0, 'watching only while reading');
    // the category arranges its page; hiding a part of the editing is not possible (it comes back)
    await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [
      { block: 'core.editor.tags', position: 'element-properties', sort: 1, include_pages: true },
      { block: 'core.editor.format', position: 'element-properties', sort: 2, include_pages: true },
      { block: 'core.editor.actions', position: '', include_pages: true },
      { block: 'core.element.watch', position: 'element-toolbar', sort: 20, options: { on_edit: true }, include_pages: true },
    ] });
    await page.goto(`${BASE}/e/${el.id}/edit`);
    await idle();
    // (found by its label: with suggestions the field becomes a combobox)
    const tags = page.locator('.ew-pos--element-properties[role=complementary]').getByLabel(/^(tags|schlagwörter)/i);
    await tags.waitFor();
    await page.locator('.ew-pos--element-properties [role=toolbar]').waitFor();
    assert.equal(await page.locator('.ew-pos--element-format').evaluate((x) => getComputedStyle(x).display), 'none', 'the empty formatting area takes no room');
    await page.locator('.ew-pos--element-controls').getByRole('button', { name: /^(publish|veröffentlichen)$/i }).waitFor();
    await page.locator('.ew-pos--element-toolbar').getByRole('button', { name: /^(watch|beobachten)/i }).waitFor();
    await a11y('editing page arranged');
    // the parts keep what was typed when the positions are filled again
    // typing asks for tag suggestions (wait for the answer: it must not be cut off by leaving the page)
    const suggestions = page.waitForResponse((r) => r.url().includes('/api/v1/tags?prefix=') && r.ok());
    await tags.fill(`arranged${run}`);
    await suggestions;
    // (as when the template is switched: all positions are filled again)
    await page.evaluate(() => document.dispatchEvent(new Event('ewiki:template')));
    await idle();
    assert.equal(await tags.inputValue(), `arranged${run}`, 'typed text kept');
    await page.getByRole('textbox', { name: /^(title|titel)/i }).fill(`Edited again ${run}`);
    assert.equal(await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click()), el.id);
    const saved = await call('GET', `/api/v1/elements/${el.id}`);
    assert.equal(saved.title, `Edited again ${run}`);
    assert.deepEqual(saved.tags, [`arranged${run}`]);
  } finally {
    await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [] });
  }
});

test('buttons of the formatting toolbar: chosen by a category; saving the settings keeps the other values', async () => {
  const cat = await m6Category();
  const sub = await call('POST', '/api/v1/categories', { parent_id: cat, titles: { en: `Simple ${run}` } });
  const el = await call('POST', '/api/v1/elements', { category_id: sub.id, type: 'core.html', title: `Few buttons ${run}`, body: { format: 'html', source: '<p>x</p>' } });
  const before = (await call('GET', '/api/v1/admin/settings')).config;
  try {
    // the category chooses bold, italic and link
    await page.goto(`${BASE}/c/${sub.id}/settings`);
    await idle();
    const fs = page.getByRole('group', { name: /^(buttons of the formatting toolbar|knöpfe der formatierungsleiste)$/i });
    await fs.getByRole('radio', { name: /^(a choice|auswahl)$/i }).check();
    for (const b of await fs.getByRole('checkbox').all()) await b.uncheck();
    await a11y('choice of the toolbar buttons');
    // nothing chosen is refused with a message
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-form-alert', { hasText: /at least one button|mindestens einen knopf/i }).waitFor();
    for (const n of [/^(bold|fett)$/i, /^(italic|kursiv)$/i, /^link$/i]) await fs.getByRole('checkbox', { name: n }).check();
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-toast', { hasText: /saved|gespeichert/i }).first().waitFor();
    assert.deepEqual((await call('GET', `/api/v1/categories/${sub.id}`)).category.editor_tools, ['strong', 'em', 'link']);
    // the editor shows only these (and the switch to Markdown)
    await page.goto(`${BASE}/e/${el.id}/edit`);
    await idle();
    const bar = page.locator('.ew-pos--element-format [role=toolbar]');
    await bar.getByRole('button', { name: /^(bold|fett)$/i }).waitFor();
    const names = await bar.locator('button, select').evaluateAll((xs) => xs.filter((x) => !x.hidden).map((x) => x.getAttribute('aria-label') ?? x.textContent));
    assert.equal(names.length, 4, `bold, italic, link, Markdown: ${names}`);
    assert.equal(await bar.getByRole('button', { name: /^(image|bild)$/i }).count(), 0, 'image hidden');
    // the general settings keep values the form does not show (personal arrangement, the site's toolbar)
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before.ui, personal_placement: true, editor_tools: ['*'] }, retention: { ...before.retention, mail_days: 17 } });
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    await page.getByRole('checkbox', { name: /^(allow personal arrangement|persönliche anordnung erlauben)/i }).waitFor();
    assert.equal(await page.getByRole('checkbox', { name: /^(allow personal arrangement|persönliche anordnung erlauben)/i }).isChecked(), true);
    await page.locator('form').filter({ has: page.getByRole('checkbox', { name: /^(allow personal arrangement|persönliche anordnung erlauben)/i }) }).getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-toast', { hasText: /saved|gespeichert/i }).first().waitFor();
    const after = (await call('GET', '/api/v1/admin/settings')).config;
    assert.equal(after.ui.personal_placement, true, 'personal arrangement kept');
    assert.equal(after.retention.mail_days, 17, 'retention of the mail outbox kept');
  } finally {
    // the settings page reloads itself after saving: a change sent while it
    // reloads would be cut off (and is never repeated), so wait for it
    await page.waitForLoadState('load');
    await idle();
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui, retention: before.retention });
  }
});

test('own dashboard: default tiles, arranged with the dialog and with the mouse, offered tiles', async () => {
  const me = (await call('GET', '/api/v1/auth/me')).user;
  const before = (await call('GET', '/api/v1/admin/settings')).config;
  try {
    await page.goto(`${BASE}/app/dashboard`);
    await idle();
    await page.getByRole('heading', { level: 1, name: /^(my dashboard|mein dashboard)$/i }).waitFor();
    for (const n of [/^(notifications|benachrichtigungen)$/i, /^(edited by me last|zuletzt von mir bearbeitet)$/i, /^(changed recently|zuletzt geändert)$/i, /^(watched pages|beobachtete seiten)$/i]) {
      await page.locator('.ew-dashboard').getByRole('heading', { level: 2, name: n }).waitFor();
    }
    await a11y('own dashboard');
    // without the mouse: the dialog puts "Changed recently" over the full width
    await page.getByRole('button', { name: /^(arrange tiles|kacheln anordnen)$/i }).click();
    const dlg = page.locator('dialog[open]');
    await dlg.getByRole('combobox', { name: /^(position of changed recently|position von zuletzt geändert)$/i }).selectOption('dashboard-wide');
    // only positions of the dashboard are offered
    const opts = await dlg.getByRole('combobox', { name: /^(position of changed recently|position von zuletzt geändert)$/i }).locator('option').evaluateAll((o) => o.map((x) => x.value));
    assert.deepEqual(opts.filter(Boolean), ['dashboard-wide', 'dashboard-1', 'dashboard-2', 'dashboard-3']);
    await a11y('arranging the dashboard');
    await dlg.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('dialog[open]').waitFor({ state: 'detached' });
    await page.locator('.ew-pos--dashboard-wide').getByRole('heading', { name: /^(changed recently|zuletzt geändert)$/i }).waitFor();
    // with the mouse: the notifications go to column 3
    await page.getByRole('button', { name: /^(move with the mouse|mit der maus verschieben)$/i }).click();
    await page.locator('.ew-tile[draggable="true"]').first().waitFor();
    const saved = page.waitForResponse((r) => r.url().includes('/api/v1/placements/user') && r.request().method() === 'PUT');
    await page.locator('.ew-tile', { has: page.getByRole('heading', { name: /^(notifications|benachrichtigungen)$/i }) }).dragTo(page.locator('.ew-pos--dashboard-3'));
    assert.equal((await saved).status(), 200);
    await page.locator('.ew-pos--dashboard-3').getByRole('heading', { name: /^(notifications|benachrichtigungen)$/i }).waitFor();
    const own = await call('GET', `/api/v1/placements/user?target=${me.id}`);
    assert.ok(own.placements.some((p) => p.block === 'core.dash.notifications' && p.position === 'dashboard-3'), 'notifications in column 3');
    assert.ok(own.placements.some((p) => p.block === 'core.dash.recent' && p.position === 'dashboard-wide'), 'recent kept over the full width');
    // the administration offers fewer tiles: watched pages disappear
    // (Administration → Appearance → Dashboard, the same for every template)
    await page.goto(`${BASE}/app/admin/dashboard`);
    await idle();
    await a11y('administration: dashboard');
    const offered = page.getByRole('group', { name: /^(tiles for the own dashboard|kacheln für das eigene dashboard)$/i });
    await offered.getByRole('checkbox', { name: /^(watched pages|beobachtete seiten)$/i }).uncheck();
    await offered.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-toast', { hasText: /offered tiles saved|angebotene kacheln gespeichert/i }).first().waitFor();
    await page.goto(`${BASE}/app/dashboard`);
    await idle();
    await page.locator('.ew-dashboard').getByRole('heading', { level: 2, name: /^(edited by me last|zuletzt von mir bearbeitet)$/i }).waitFor();
    assert.equal(await page.locator('.ew-dashboard').getByRole('heading', { name: /^(watched pages|beobachtete seiten)$/i }).count(), 0, 'not offered');
  } finally {
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui });
    await call('PUT', `/api/v1/placements/user?target=${me.id}`, { placements: [] });
  }
});

test('dashboard as the start page: set under Appearance → Dashboard, tiles of the plugins, the state of the wiki', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config;
  try {
    // the settings page points there
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    await page.getByRole('link', { name: /^dashboard$/i }).first().click();
    await page.waitForURL(/\/admin\/dashboard$/);
    await idle();
    await page.getByRole('checkbox', { name: /^(own dashboard as the start page|eigenes dashboard als startseite)$/i }).check();
    const put = page.waitForResponse((r) => r.url().endsWith('/api/v1/admin/settings') && r.request().method() === 'PUT');
    await page.getByRole('region', { name: /^(start page|startseite)$/i }).getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await put).status(), 200);
    assert.equal((await call('GET', '/api/v1/admin/settings')).config.ui.dashboard_home, true, 'saved');
    // the start page is the own dashboard now
    const status = page.waitForResponse((r) => r.url().includes('/api/v1/admin/status'));
    const forms = page.waitForResponse((r) => r.url().includes('/api/v1/x/content.forms/submissions/recent'));
    const events = page.waitForResponse((r) => r.url().includes('/api/v1/x/content.events/upcoming'));
    await page.goto(`${BASE}/`);
    await page.waitForURL(/\/dashboard$/);
    for (const r of await Promise.all([status, forms, events])) assert.equal(r.status(), 200, r.url());
    const board = page.locator('.ew-dashboard');
    for (const n of [/^(state of the wiki|zustand des wikis)$/i, /^(upcoming events|nächste termine)$/i, /^(new submissions|neue einsendungen)$/i, /^(cases i started|von mir gestartete vorgänge)$/i]) {
      await board.getByRole('heading', { level: 2, name: n }).waitFor();
    }
    // the state names problems with a word, the version is there
    await board.locator('.ew-tile-status').getByText(/^(version)$/i).waitFor();
    await a11y('dashboard with all tiles');
    // the start page of the site stays reachable
    // (the start page of the site may lead on to its only category; its address may turn readable at once)
    const home = page.waitForEvent('framenavigated', { predicate: (f) => f === page.mainFrame() && /^\/(app\/start|c\/\d+)$/.test(new URL(f.url()).pathname) });
    await page.getByRole('link', { name: /^(go to the start page of the wiki|zur startseite des wikis)$/i }).click();
    await home;
    await idle();
    assert.equal(await page.locator('.ew-dashboard').count(), 0, 'the start page of the site, not the dashboard');
  } finally {
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui });
  }
});

/** The start page of a category as it was before the automatic overview
 * went (decision of the project owner, 30.11.2026): its first page and an
 * overview of its pages in the display set in the category, both ticked
 * "Show on the category start page". Returns the overview element. */
async function startPageWithOverview(cat, first) {
  const ov = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.category.overview', title: `Overview ${run}`,
    body: { category_id: 0, display: { view: 'list' }, inherit_display: true, description: false, subcategories: true } });
  await call('PATCH', `/api/v1/elements/${ov.id}`, { hidden: true });
  for (const id of [first, ov.id]) await call('PUT', `/api/v1/categories/${cat}/start-page/${id}`, { shown: true });
  return ov;
}

test('category display: cards set in the settings, tree, featured page arranged on the page', async () => {
  const top = await call('POST', '/api/v1/categories', { titles: { en: `Manual ${run}` } });
  const sub = await call('POST', '/api/v1/categories', { parent_id: top.id, titles: { en: `Chapter ${run}` } });
  const mk = (c, title) => call('POST', '/api/v1/elements', { category_id: c, type: 'core.html', title, body: { format: 'markdown', source: `${title} text` } });
  const one = await mk(top.id, `First ${run}`);
  const two = await mk(top.id, `Second ${run}`);
  const deep = await mk(sub.id, `Deep ${run}`);
  // no automatic overview: nothing on the start page until something is placed there
  await page.goto(`${BASE}/c/${top.id}`);
  await idle();
  assert.equal(await page.locator('.ew-default-element, .ewcat').count(), 0, 'an empty start page');
  const ovEl = await startPageWithOverview(top.id, one.id);
  // the display is chosen in the settings (tab "Appearance and content")
  await page.goto(`${BASE}/c/${top.id}/settings?tab=appearance`);
  await idle();
  const fs = page.getByRole('group', { name: /^(display of the pages|darstellung der seiten)$/i });
  await fs.getByLabel(/^(display|darstellung)$/i).selectOption('own');
  await fs.getByLabel(/^(kind|art)$/i).selectOption('cards');
  await a11y('category display settings');
  const put = page.waitForResponse((r) => r.url().endsWith(`/api/v1/categories/${top.id}/settings`) && r.request().method() === 'PUT');
  await page.locator('.ew-settings-actions').getByRole('button', { name: /^(save|speichern)$/i }).click();
  assert.equal((await put).status(), 200);
  assert.equal((await call('GET', `/api/v1/categories/${top.id}/settings`)).own.display.view, 'cards');
  // the overview on the start page shows cards (as set in the category); the subcategory inherits them
  const ov = page.waitForResponse((r) => r.url().includes(`/api/v1/x/content.category/elements/${ovEl.id}/overview`));
  await page.goto(`${BASE}/c/${top.id}`);
  assert.equal((await ov).status(), 200);
  await idle();
  await page.locator('.ew-overview--cards').getByRole('link', { name: `Second ${run}` }).waitFor();
  // its title is that of the first default element in the content, which shows no heading of its own
  // (decision of the project owner, 30.11.2026)
  await page.locator(`.ew-pos--element-content .ew-default-element[aria-label="First ${run}"]`, { hasText: `First ${run} text` }).waitFor();
  // (in the edit mode with the number of the category in front)
  assert.match(await page.locator('main h1:not(.sr-only)').textContent(), new RegExp(`(^|\\s)First ${run}$`));
  assert.equal(await page.locator('.ew-default-element').getByRole('heading', { name: `First ${run}` }).count(), 0);
  await a11y('category page with cards');
  // the tree: the chapter opens with its pages
  await call('PUT', `/api/v1/categories/${top.id}/settings`, { display: { view: 'tree' } });
  await page.goto(`${BASE}/c/${top.id}`);
  await idle();
  const toggle = page.locator('.ew-overview--tree').getByRole('button', { name: `Chapter ${run}` });
  await toggle.click();
  await page.locator('.ew-overview--tree').getByRole('link', { name: `Deep ${run}` }).waitFor();
  assert.equal(await toggle.getAttribute('aria-expanded'), 'true');
  await a11y('category page with a tree');
  // arranging the category page: the second page is featured in the side column
  await call('PUT', `/api/v1/categories/${top.id}/settings`, { display: { view: 'list' } });
  await page.goto(`${BASE}/c/${top.id}`);
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  // (the placement of the category, its start page first)
  await moreAction(/^(place|platzieren)$/i);
  const dlg = page.locator('dialog[open]');
  assert.equal(await dlg.locator('.ew-placement-view button[data-key="view:category"]').getAttribute('aria-pressed'), 'true');
  await dlg.locator('button.ew-sch-posbtn[data-schema-position="element-aside"]').click();
  const add = dlg.locator('.ew-placement-addat');
  await add.locator('select').selectOption(`core.category.element/${two.id}`);
  await add.getByRole('button').click();
  // a default element applies only to the start page of its category
  await dlg.locator('.ew-placement-pos').getByText(/^(only on the start page of this category|nur auf der startseite dieser kategorie)$/i).first().waitFor();
  await a11y('placing on the start page of a category');
  const saved = page.waitForResponse((r) => r.url().includes(`/api/v1/placements/category?`) && r.request().method() === 'PUT');
  await dlg.getByRole('button', { name: /^(save|speichern)$/i }).click();
  assert.equal((await saved).status(), 200);
  const batch = page.waitForResponse((r) => r.url().includes('/api/v1/elements/batch'));
  await page.locator('dialog[open]').waitFor({ state: 'detached' });
  assert.equal((await batch).status(), 200);
  await page.locator('.ew-pos--element-aside').getByRole('heading', { name: `Second ${run}` }).waitFor();
  const off = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await off.getAttribute('aria-pressed')) === 'true') { await off.click(); await idle(); }
  assert.ok(one.id > 0 && deep.id > 0);
});

test('start page of a category: the box in the properties of a page places it, its state comes from the placement', async () => {
  const c = await call('POST', '/api/v1/categories', { titles: { en: `Start ${run}` } });
  const mk = (title) => call('POST', '/api/v1/elements', { category_id: c.id, type: 'core.html', title, body: { format: 'markdown', source: `${title} text` } });
  const hello = await mk(`Hello ${run}`);
  // no page is on the start page by itself
  assert.deepEqual((await call('GET', `/api/v1/categories/${c.id}/start-page`)).elements, []);
  const props = async () => {
    await page.goto(`${BASE}/e/${hello.id}`);
    await idle();
    const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
    if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
    await page.getByRole('button', { name: /^(properties|eigenschaften)$/i }).click();
    const dlg = page.locator('dialog[open]');
    await dlg.waitFor();
    return { dlg, box: dlg.getByRole('checkbox', { name: /^(show on the category start page|auf der kategorie-startseite anzeigen)/i }) };
  };
  let { dlg, box } = await props();
  assert.equal(await box.isChecked(), false);
  await box.check();
  await a11y('properties of a page with the start page box');
  const set = page.waitForResponse((r) => r.url().endsWith(`/api/v1/categories/${c.id}/start-page/${hello.id}`) && r.request().method() === 'PUT');
  await dlg.locator('button[type=submit]').click();
  assert.equal((await set).status(), 200);
  await page.goto(`${BASE}/c/${c.id}`);
  await idle();
  await page.locator(`.ew-pos--element-content .ew-default-element[aria-label="Hello ${run}"]`).waitFor();
  // ticked again when opened; unticked, it leaves the start page
  ({ dlg, box } = await props());
  assert.equal(await box.isChecked(), true);
  await box.uncheck();
  await dlg.locator('button[type=submit]').click();
  await page.locator('dialog[open]').waitFor({ state: 'detached' });
  assert.deepEqual((await call('GET', `/api/v1/categories/${c.id}/start-page`)).elements, []);
  // placed by hand in the content: ticked as well
  await call('PUT', `/api/v1/placements/category?target=${c.id}`, { placements: [{ block: `core.category.element/${hello.id}`, position: 'element-content', sort: 10 }] });
  ({ dlg, box } = await props());
  assert.equal(await box.isChecked(), true);
  await dlg.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
  const off = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await off.getAttribute('aria-pressed')) === 'true') { await off.click(); await idle(); }
});

test('change type: a page becomes shared notes from the edit mode, with a new version', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Types ${run}` } })).id;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Round ${run}`, body: { format: 'markdown', source: 'Agenda of the round' } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  try {
    await page.getByRole('button', { name: /^(change type|typ wechseln)$/i }).click();
    const dlg = page.getByRole('dialog');
    await dlg.getByLabel(/^(new type|neuer typ)/i).selectOption('content.notes');
    await a11y('dialog to change the type');
    await dlg.getByRole('button', { name: /^(change type|typ wechseln)$/i }).click();
    await page.getByText(/(the type was changed|der typ wurde gewechselt)/i).first().waitFor();
    await page.locator('.ewn').waitFor();
    assert.equal((await call('GET', `/api/v1/elements/${el.id}`)).type, 'content.notes');
    assert.equal((await call('GET', `/api/v1/elements/${el.id}/revisions?lang=en`)).length, 2);
  } finally {
    const off = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
    if ((await off.getAttribute('aria-pressed')) === 'true') { await off.click(); await idle(); }
  }
});

test('expiry date: set in the edit mode with an action, shown on the button, removed again', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Expiry ${run}` } })).id;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Offer ${run}`, body: { format: 'markdown', source: 'Valid until spring' } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  try {
    await page.getByRole('button', { name: /^(expiry date|ablaufdatum)$/i }).click();
    const dlg = page.getByRole('dialog');
    await dlg.getByLabel(/^(date and time|datum und uhrzeit)/i).fill('2040-03-01T09:30');
    await dlg.getByLabel(/^(then|dann)$/i).selectOption('tag');
    await dlg.getByLabel(/^(tag|schlagwort)$/i).fill('expired');
    await a11y('dialog of the expiry date');
    await dlg.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.getByRole('button', { name: /^(expires|läuft ab) /i }).waitFor();
    const l = (await call('GET', `/api/v1/elements/${el.id}/lifecycle`)).lifecycle;
    assert.equal(l.action, 'tag');
    assert.equal(l.tag, 'expired');
    assert.equal(new Date(l.due_at).getFullYear(), 2040);
    // removed again
    await page.getByRole('button', { name: /^(expires|läuft ab) /i }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(remove the expiry date|ablaufdatum entfernen)$/i }).click();
    await page.getByRole('button', { name: /^(expiry date|ablaufdatum)$/i }).waitFor();
    assert.equal((await call('GET', `/api/v1/elements/${el.id}/lifecycle`)).lifecycle, null);
  } finally {
    const off = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
    if ((await off.getAttribute('aria-pressed')) === 'true') { await off.click(); await idle(); }
  }
});

test('page from another category: shows the original, editing goes to the original and comes back, on the start page', async () => {
  const a = await call('POST', '/api/v1/categories', { titles: { en: `Source ${run}` } });
  const b = await call('POST', '/api/v1/categories', { titles: { en: `Shown ${run}` } });
  const src = await call('POST', '/api/v1/elements', { category_id: a.id, type: 'core.html', title: `Holidays ${run}`, body: { format: 'html', source: '<p>Ask the desk</p>' } });
  const ref = await call('POST', '/api/v1/elements', { category_id: b.id, type: 'content.category.page', title: `Holidays here ${run}`, body: { element_id: src.id } });
  await page.goto(`${BASE}/e/${ref.id}`);
  await idle();
  // the original: its title and content, a note with the way to it; the path is that of this category
  await page.locator('main h1', { hasText: `Holidays ${run}` }).waitFor();
  await page.locator('.ew-content', { hasText: 'Ask the desk' }).first().waitFor();
  assert.equal(await page.getByRole('link', { name: /^(show the original page|originale seite anzeigen)$/i }).getAttribute('href') !== null, true);
  await page.locator('.ew-breadcrumbs a', { hasText: `Shown ${run}` }).waitFor();
  await a11y('page from another category');
  // editing goes to the original and comes back here
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  const orig = page.getByRole('link', { name: /^(edit the original|original bearbeiten)$/i });
  assert.ok((await orig.getAttribute('href')).startsWith(`/e/${src.id}/edit`), 'edits the original');
  await orig.click();
  await idle();
  await page.locator('.ewe-prose').fill('Ask the desk today');
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  await page.waitForURL((u) => u.pathname === `/e/${ref.id}`);
  await idle();
  await page.locator('.ew-content', { hasText: 'Ask the desk today' }).first().waitFor();
  // on the start page of its category like a page
  await call('PUT', `/api/v1/categories/${b.id}/start-page/${ref.id}`, { shown: true });
  await page.goto(`${BASE}/c/${b.id}`);
  await idle();
  await page.locator('.ew-default-element', { hasText: 'Ask the desk today' }).waitFor();
  assert.ok((await page.locator('.ew-default-element').getByRole('link', { name: /^(edit page|seite bearbeiten)$/i }).getAttribute('href')).startsWith(`/e/${src.id}/edit`));
  const off = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await off.getAttribute('aria-pressed')) === 'true') { await off.click(); await idle(); }
});

test('link element: set the address in the editor, people who may edit see where it leads, readers go to a page or an address directly', async () => {
  // the address on the internet for the test (http on purpose; the server checks https and http alike)
  const site = http.createServer((req, res) => { res.setHeader('Content-Type', 'text/html'); res.end('<!doctype html><html lang="en"><title>Elsewhere</title><main><h1>Elsewhere</h1></main></html>'); });
  await new Promise((r) => site.listen(0, '127.0.0.1', r));
  const away = `http://127.0.0.1:${site.address().port}/docs`;
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Links ${run}` } });
  await call('POST', `/api/v1/categories/${cat.id}/acl`, { subject_type: 'guest', permissions: 1 });
  const target = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'core.html', title: `Travel policy ${run}`, body: { format: 'html', source: '<p>Book trains first.</p>' } });
  const toPage = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'content.link', title: `Travel ${run}`, body: { element_id: target.id } });
  const toWeb = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'content.link', title: `Manual ${run}`, body: {} });
  const guest = await browser.newPage({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  try {
    // the editor: an address on the internet
    await page.goto(`${BASE}/e/${toWeb.id}/edit`);
    await idle();
    await page.getByLabel(/^(leads to|führt zu)$/i).selectOption('url');
    await page.getByLabel(/^(address|adresse)/i).fill(away);
    await a11y('editor of a link');
    await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
    await page.waitForURL((u) => u.pathname === `/e/${toWeb.id}` || u.pathname.endsWith(`manual-${run}`));
    await idle();
    // who may edit sees the entry with a note and the target
    await page.getByText(/this entry is a link|dieser eintrag ist ein link/i).waitFor();
    assert.equal(await page.locator('.ew-content a.ewl-target').getAttribute('href'), away);
    await a11y('link element for someone who may edit it');
    // a reader goes to the address directly
    await guest.goto(`${BASE}/e/${toWeb.id}`);
    await guest.waitForURL(away);
    await guest.getByRole('heading', { name: 'Elsewhere' }).waitFor();
    // … and to the page of the wiki
    await guest.goto(`${BASE}/e/${toPage.id}`);
    await guest.locator('main h1', { hasText: `Travel policy ${run}` }).waitFor();
    await guest.locator('.ew-content', { hasText: 'Book trains first.' }).first().waitFor();
    assert.ok(!guest.url().includes(`/e/${toPage.id}`), `the address of the page: ${guest.url()}`);
  } finally {
    await guest.close();
    site.close();
  }
});

test('PDF as a flip book: pages as pictures, turned with buttons and keys, the text of the page for screen readers', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Reports ${run}` } })).id;
  // a PDF with two pages of text (uncompressed content streams)
  const pdf = (texts) => {
    let b = '%PDF-1.4\n';
    const offs = [];
    const obj = (x) => { offs.push(b.length); b += x; };
    obj('1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n');
    obj(`2 0 obj << /Type /Pages /Kids [${texts.map((_, i) => `${4 + 2 * i} 0 R`).join(' ')}] /Count ${texts.length} >> endobj\n`);
    obj('3 0 obj << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> endobj\n');
    texts.forEach((x, i) => {
      const cs = `BT /F1 18 Tf 72 720 Td (${x}) Tj ET`;
      obj(`${4 + 2 * i} 0 obj << /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents ${5 + 2 * i} 0 R /Resources << /Font << /F1 3 0 R >> >> >> endobj\n`);
      obj(`${5 + 2 * i} 0 obj << /Length ${cs.length} >> stream\n${cs}\nendstream endobj\n`);
    });
    const xref = b.length;
    b += `xref\n0 ${offs.length + 1}\n0000000000 65535 f \n` + offs.map((o) => `${String(o).padStart(10, '0')} 00000 n \n`).join('');
    b += `trailer << /Size ${offs.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
    return b;
  };
  const book = await page.evaluate(async ([c, data]) => {
    const fd = new FormData();
    fd.append('meta', JSON.stringify({ category_id: c, title: 'Annual report' }));
    fd.append('file', new File([data], 'report.pdf', { type: 'application/pdf' }));
    const r = await __e2eFetch('/api/v1/media', { method: 'POST', body: fd, headers: { 'X-Requested-With': 'ewiki' } });
    return (await r.json()).id;
  }, [cat, pdf(['First page about otters', 'Second page about beavers'])]);
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Report ${run}`, body: { format: 'markdown', source: `::pdf{medium=${book}}\n` } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const fb = page.locator('.ew-pdfbook');
  const img = fb.locator('img.ew-pdfbook-page');
  await img.waitFor();
  const loaded = () => page.waitForFunction(() => { const i = document.querySelector('.ew-pdfbook img.ew-pdfbook-page'); return i && i.complete && i.naturalWidth > 0; });
  await loaded();
  assert.match(await img.getAttribute('alt'), /annual report, (page|seite) 1 (of|von) 2/i);
  // the next page with the button; the last page has no next
  await fb.getByRole('button', { name: /^(next page|nächste seite)$/i }).click();
  await page.waitForFunction(() => /2/.test(document.querySelector('.ew-pdfbook img.ew-pdfbook-page')?.getAttribute('alt') ?? ''));
  await loaded();
  assert.equal(await fb.getByRole('button', { name: /^(next page|nächste seite)$/i }).isDisabled(), true);
  // the text of the page, for screen readers
  const toggle = fb.getByRole('button', { name: /^(show the text of the page|text der seite anzeigen)$/i });
  await toggle.click();
  await fb.getByRole('region', { name: /text of the page|text der seite/i }).getByText('Second page about beavers').waitFor();
  assert.equal(await fb.getByRole('button', { name: /^(hide the text of the page|text der seite ausblenden)$/i }).getAttribute('aria-expanded'), 'true');
  await a11y('PDF as a flip book with the text of the page');
  // the arrow keys turn the pages while the focus is in the book; the text follows
  await fb.focus();
  await page.keyboard.press('ArrowLeft');
  await fb.getByRole('region', { name: /text of the page|text der seite/i }).getByText('First page about otters').waitFor();
  assert.match(await img.getAttribute('alt'), /(page|seite) 1 (of|von) 2/i);
  // the page number
  const num = fb.getByLabel(/^(page|seite)$/i);
  await num.fill('2');
  await num.press('Enter');
  await fb.getByRole('region', { name: /text of the page|text der seite/i }).getByText('Second page about beavers').waitFor();
});

test('handbook: chapters from categories and pages, read in the handbook with navigation, previous and next, title page, editing goes to the original', async () => {
  const top = await call('POST', '/api/v1/categories', { titles: { en: `Guide ${run}` } });
  const sub = await call('POST', '/api/v1/categories', { parent_id: top.id, titles: { en: `Part ${run}` } });
  const other = await call('POST', '/api/v1/categories', { titles: { en: `Loose ${run}` } });
  const mk = (c, title) => call('POST', '/api/v1/elements', { category_id: c, type: 'core.html', title, body: { format: 'html', source: `<p>${title} text</p>` } });
  const one = await mk(top.id, `Start ${run}`);
  const deep = await mk(sub.id, `Deep ${run}`);
  const loose = await mk(other.id, `Loose page ${run}`);
  // the own category with its subcategories, a single page, a title page
  const book = await call('POST', '/api/v1/elements', { category_id: top.id, type: 'content.handbook', title: `Book ${run}`,
    body: { intro: { format: 'markdown', source: 'Read this first.' }, sources: [{ kind: 'category', id: 0, subcategories: true }, { kind: 'page', id: loose.id }], cover: true } });
  await page.goto(`${BASE}/e/${book.id}/edit`);
  await idle();
  await page.locator('.ewhb-sources li').nth(1).waitFor();
  await a11y('editor of a handbook');
  await page.goto(`${BASE}/e/${book.id}`);
  await idle();
  // the title page: intro and contents (with the heading of the subcategory)
  await page.locator('.ewhb-intro', { hasText: 'Read this first.' }).waitFor();
  const contents = page.locator('main .ewhb-contents');
  assert.deepEqual((await contents.locator('.ewhb-toc li').allTextContents()).map((x) => x.trim()), [`Start ${run}`, `Part ${run}`, `Deep ${run}`, `Loose page ${run}`]);
  await a11y('title page of a handbook');
  // next leads to the first chapter, read in the handbook
  const pagenav = page.getByRole('navigation', { name: /^(previous and next chapter|voriges und nächstes kapitel)$/i });
  // (the address may turn readable at once: the wait starts before the click)
  await reaches((u) => u.pathname === `/e/${book.id}` && u.searchParams.get('chapter') === String(one.id),
    () => pagenav.getByRole('link', { name: new RegExp(`Start ${run}`) }).click());
  await idle();
  await page.locator('.ew-content', { hasText: `Start ${run} text` }).first().waitFor();
  // the navigation marks the chapter; the path leads through the handbook; previous to the title page
  const nav = page.locator('nav.ewhb-nav');
  assert.equal(await nav.getByRole('link', { name: `Start ${run}` }).getAttribute('aria-current'), 'page');
  await page.locator('.ew-breadcrumbs a', { hasText: `Book ${run}` }).waitFor();
  assert.equal(await pagenav.locator('a[rel=prev]').getAttribute('href'), `/e/${book.id}`);
  await a11y('chapter of a handbook');
  // a page of another category is a chapter too, read here
  await nav.getByRole('link', { name: `Loose page ${run}` }).click();
  await idle();
  await page.locator('.ew-content', { hasText: `Loose page ${run} text` }).first().waitFor();
  assert.equal(await pagenav.locator('a[rel=next]').count(), 0, 'the last chapter');
  // editing a chapter goes to the original and comes back to the chapter
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  const orig = page.getByRole('link', { name: /^(edit the original|original bearbeiten)$/i });
  assert.ok((await orig.getAttribute('href')).startsWith(`/e/${loose.id}/edit`));
  await orig.click();
  await idle();
  await page.locator('.ewe-prose').fill(`Loose page ${run} changed`);
  await reaches((u) => u.pathname === `/e/${book.id}` && u.searchParams.get('chapter') === String(loose.id),
    () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click());
  await idle();
  await page.locator('.ew-content', { hasText: `Loose page ${run} changed` }).first().waitFor();
  const off = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await off.getAttribute('aria-pressed')) === 'true') { await off.click(); await idle(); }
  assert.ok(deep.id > 0);
});

test('category display: table with a property column, accordion, tabs with the keyboard, A–Z, timeline, all one below the other', async () => {
  const c = await call('POST', '/api/v1/categories', { titles: { en: `Views ${run}` } });
  const mk = (title) => call('POST', '/api/v1/elements', { category_id: c.id, type: 'core.html', title, body: { format: 'markdown', source: `Body of ${title}` } });
  const intro = await mk(`Intro ${run}`); // the default page: shown in full above the overview
  const ovEl = await startPageWithOverview(c.id, intro.id);
  const apple = await mk(`Apple ${run}`);
  const zebra = await mk(`Zebra ${run}`);
  const pear = await mk(`Pear ${run}`);
  for (const [el, room] of [[apple, 'B 12'], [zebra, 'A 1'], [pear, 'C 7']]) {
    await call('PUT', `/api/v1/x/core.properties/elements/${el.id}`, { values: { room }, free: { room: { type: 'text', label: 'Room' } } });
  }
  const show = async (display) => {
    await call('PUT', `/api/v1/categories/${c.id}/settings`, { display });
    const ov = page.waitForResponse((r) => r.url().includes(`/api/v1/x/content.category/elements/${ovEl.id}/overview`));
    await page.goto(`${BASE}/c/${c.id}`);
    assert.equal((await ov).status(), 200);
    await idle();
  };
  // the table: the column is chosen in the settings among those offered
  await page.goto(`${BASE}/c/${c.id}/settings?tab=appearance`);
  await idle();
  const fs = page.getByRole('group', { name: /^(display of the pages|darstellung der seiten)$/i });
  await fs.getByLabel(/^(display|darstellung)$/i).selectOption('own');
  await fs.getByLabel(/^(kind|art)$/i).selectOption('table');
  await fs.getByRole('checkbox', { name: 'Room' }).check();
  const put = page.waitForResponse((r) => r.url().endsWith(`/api/v1/categories/${c.id}/settings`) && r.request().method() === 'PUT');
  await page.locator('.ew-settings-actions').getByRole('button', { name: /^(save|speichern)$/i }).click();
  assert.equal((await put).status(), 200);
  assert.deepEqual((await call('GET', `/api/v1/categories/${c.id}/settings`)).own.display.columns, ['room']);
  const q = page.waitForResponse((r) => r.url().includes('/api/v1/x/core.properties/query'));
  const ov = page.waitForResponse((r) => r.url().includes(`/api/v1/x/content.category/elements/${ovEl.id}/overview`));
  await page.goto(`${BASE}/c/${c.id}`);
  assert.equal((await ov).status(), 200);
  assert.equal((await q).status(), 200);
  await idle();
  const table = page.locator('.ew-overview-table');
  await table.getByRole('columnheader', { name: /room/i }).getByRole('button').click();
  assert.equal(await table.getByRole('columnheader', { name: /room/i }).getAttribute('aria-sort'), 'ascending');
  assert.deepEqual(await table.locator('tbody th').allTextContents(), [`Zebra ${run}`, `Apple ${run}`, `Pear ${run}`]);
  await a11y('category page as a table');
  // the accordion: opened with the button, the content was loaded at once
  const batch = page.waitForResponse((r) => r.url().includes('/api/v1/elements/batch') && r.url().includes(String(apple.id)));
  await show({ view: 'accordion' });
  assert.equal((await batch).status(), 200);
  const acc = page.locator('.ew-accordion').getByRole('button', { name: `Apple ${run}` });
  await acc.click();
  assert.equal(await acc.getAttribute('aria-expanded'), 'true');
  await page.locator('.ew-accordion').getByText(`Body of Apple ${run}`).waitFor();
  await a11y('category page as an accordion');
  // the tabs: arrow keys move between the tabs
  await show({ view: 'tabs', sort: 'title' });
  const first = page.getByRole('tab', { name: `Apple ${run}` });
  assert.equal(await first.getAttribute('aria-selected'), 'true');
  await first.focus();
  await page.keyboard.press('ArrowRight');
  const second = page.getByRole('tab', { name: `Pear ${run}` });
  assert.equal(await second.getAttribute('aria-selected'), 'true');
  assert.equal(await page.evaluate(() => document.activeElement?.textContent), `Pear ${run}`);
  await page.getByRole('tabpanel').getByText(`Body of Pear ${run}`).waitFor();
  await page.keyboard.press('End');
  assert.equal(await page.getByRole('tab', { name: `Zebra ${run}` }).getAttribute('aria-selected'), 'true');
  await a11y('category page as tabs');
  // A–Z: the letters lead to their pages
  await show({ view: 'az' });
  const letters = page.getByRole('navigation', { name: /^(first letters|anfangsbuchstaben)$/i });
  assert.deepEqual(await letters.getByRole('link').allTextContents(), ['A', 'P', 'Z']);
  await letters.getByRole('link', { name: 'Z' }).click();
  await page.locator('.ew-az').getByRole('link', { name: `Zebra ${run}` }).waitFor();
  await a11y('category page as an A–Z index');
  // the timeline and all one below the other
  await show({ view: 'timeline', date: 'created' });
  assert.equal(await page.locator('.ew-timeline time').count(), 3);
  await a11y('category page as a timeline');
  await show({ view: 'all' });
  for (const n of ['Apple', 'Zebra', 'Pear']) await page.locator('.ew-all-pages').getByRole('heading', { name: `${n} ${run}` }).waitFor();
  await page.locator('.ew-all-pages').getByText(`Body of Zebra ${run}`).waitFor();
  await a11y('category page with all pages one below the other');
  // on a small phone (320 px) nothing makes the page scroll sideways (WCAG 1.4.10)
  const size = page.viewportSize();
  try {
    await page.setViewportSize({ width: 320, height: 720 });
    for (const view of ['table', 'tabs', 'az', 'timeline', 'all', 'accordion']) {
      await show({ view, columns: ['room'] });
      const over = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      assert.ok(over <= 0, `${view}: the page scrolls sideways by ${over} px on a small phone`);
    }
  } finally {
    if (size) await page.setViewportSize(size);
  }
  assert.ok(intro.id > 0);
});

test('layout blocks: a section with options from the macro dialog, an icon box with the icon picker, grid, tabs with the keyboard, accordion; desktop and phone', async () => {
  // a block in the content gets its options in the dialog of the macro
  await newPage('core.html', `Layout ${run}`);
  await page.locator('.ewe-prose').click();
  await page.keyboard.type('Intro');
  const macroDlg = await insertBlock('section');
  await macroDlg.getByRole('button', { name: /^(options|optionen)$/i }).click();
  const opts = page.locator('dialog[open]').last();
  await opts.locator('summary', { hasText: /^(background|hintergrund)$/i }).click();
  await opts.getByLabel(/^(background colour: own colour|hintergrundfarbe: eigene farbe)$/i).check();
  await opts.getByLabel(/^(background colour|hintergrundfarbe)$/i).fill('#102040');
  await opts.locator('summary', { hasText: /^(text|schrift)$/i }).click();
  await opts.getByLabel(/^(text colour: own colour|textfarbe: eigene farbe)$/i).check();
  await opts.getByLabel(/^(text colour|textfarbe)$/i).fill('#ffffff');
  await opts.getByRole('button', { name: /^(apply|übernehmen)$/i }).click();
  await macroDlg.getByText(/^(2 option\(s\) set|2 option\(en\) gesetzt)$/i).waitFor();
  await a11y('macro dialog with options');
  await macroDlg.locator('button[type=submit]').click();
  await page.waitForSelector('.ewe-prose .ewe-macro[data-macro="section"]');
  await page.keyboard.type('Section body');
  // an icon box: the icon from the picker (search), the whole box one link
  await page.keyboard.press('Control+End');
  const iconDlg = await insertBlock('iconbox');
  await iconDlg.getByRole('button', { name: /^(choose an icon|symbol auswählen)$/i }).click();
  const picker = page.locator('dialog[open]').last();
  await picker.getByLabel(/^(search|suchen)$/i).fill('rocket');
  const rocket = picker.getByRole('button', { name: /^(rocket|Rakete \(rocket\))$/ });
  await rocket.waitFor();
  await a11y('icon picker');
  // the German search words are shipped with the icons
  const de = await page.evaluate(async () => {
    const url = document.querySelector('.ew-iconpick-grid .ew-icon')?.getAttribute('style') ?? '';
    const base = /url\("([^"]+)\/(outline|filled)\//.exec(url)?.[1];
    const r = base ? await __e2eFetch(`${base}/terms.de.json`) : null;
    return r?.ok ? (await r.json()).words.rocket : null;
  });
  assert.deepEqual(de, ['Rakete']);
  await rocket.click();
  await iconDlg.locator('code', { hasText: 'rocket' }).waitFor();
  await iconDlg.getByLabel(/^(title|titel)/i).fill('Launch');
  await iconDlg.getByLabel(/^(link \(the whole box\)|link \(der ganze kasten\))/i).fill('/app/search');
  await iconDlg.locator('button[type=submit]').click();
  await page.waitForSelector('.ewe-prose .ewe-macro[data-macro="iconbox"]');
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  const frame = page.locator('.ew-content .ew-bo', { hasText: 'Section body' });
  await frame.waitFor();
  assert.deepEqual(await frame.evaluate((el) => { const c = getComputedStyle(el); return [c.backgroundColor, c.color]; }), ['rgb(16, 32, 64)', 'rgb(255, 255, 255)']);
  // the icon shows its file, the box is one link
  const icon = page.locator('.ewl-iconbox .ew-icon[data-icon="rocket"]');
  const url = await icon.evaluate((el) => getComputedStyle(el).getPropertyValue('--ew-icon'));
  assert.match(url, /\/assets\/icons\/[^/]+\/outline\/rocket\.svg/);
  assert.equal((await page.request.get(BASE + url.match(/url\("([^"]+)"\)/)[1])).status(), 200);
  assert.equal(await page.locator('.ewl-iconbox a').count(), 1);
  // without a label screen readers read the name of the icon
  await page.getByRole('img', { name: 'rocket', exact: true }).waitFor();
  await page.getByRole('link', { name: 'Launch' }).waitFor();
  // grid, tabs and accordion on one page
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Layout ${run}` } })).id;
  const src = ':::grid{desktop=3 tablet=2}\nOne\n***\nTwo\n***\nThree\n:::\n\n:::tabs{label="Steps"}\n## First\nText A\n***\n## Second\nText B\n***\n## Third\nText C\n:::\n\n:::accordion{single=true first=true}\n### Question one\nAnswer one\n***\n### Question two\nAnswer two\n:::\n\n::buttons{text1="Start" link1="/" text2="More" link2="/app/search" layout=full}\n';
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Blocks ${run}`, body: { format: 'markdown', source: src } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const tabs = page.getByRole('tablist', { name: 'Steps' });
  await tabs.waitFor();
  await page.getByRole('tab', { name: 'First' }).focus();
  await page.keyboard.press('ArrowRight');
  assert.equal(await page.getByRole('tab', { name: 'Second' }).getAttribute('aria-selected'), 'true');
  await page.getByRole('tabpanel', { name: 'Second' }).getByText('Text B').waitFor();
  assert.ok(!(await page.getByText('Text A').isVisible()), 'only the chosen tab is shown');
  await page.keyboard.press('End');
  assert.equal(await page.getByRole('tab', { name: 'Third' }).getAttribute('aria-selected'), 'true');
  // the accordion keeps one open
  assert.ok(await page.getByText('Answer one').isVisible());
  await page.locator('summary', { hasText: 'Question two' }).click();
  await page.getByText('Answer two').waitFor();
  assert.ok(!(await page.getByText('Answer one').isVisible()), 'only one part open');
  assert.equal(await page.locator('.ewl-grid').evaluate((g) => getComputedStyle(g).gridTemplateColumns.split(' ').length), 3);
  await a11y('layout blocks (desktop)');
  const size = page.viewportSize();
  try {
    await page.setViewportSize({ width: 375, height: 800 });
    assert.equal(await page.locator('.ewl-grid').evaluate((g) => getComputedStyle(g).gridTemplateColumns.split(' ').length), 1);
    const wide = await page.evaluate(() => {
      const w = document.documentElement.clientWidth;
      const out = [];
      for (const e of document.querySelectorAll('body *')) {
        if (e.getBoundingClientRect().right <= w + 1) continue;
        // inside an area that scrolls by itself (a wide table) is fine
        let p = e.parentElement;
        let inScroller = false;
        while (p) { const o = getComputedStyle(p).overflowX; if (o === 'auto' || o === 'scroll' || o === 'hidden') { inScroller = true; break; } p = p.parentElement; }
        if (!inScroller) out.push(`${e.tagName.toLowerCase()}.${[...e.classList].join('.')} ${Math.round(e.getBoundingClientRect().right)} in ${e.closest('.ew-panel')?.outerHTML.slice(0, 300) ?? ''}`);
      }
      return { scroll: document.documentElement.scrollWidth - w, out: out.slice(0, 6) };
    });
    assert.ok(wide.scroll <= 0, `the page scrolls sideways: ${JSON.stringify(wide)}`);
    await a11y('layout blocks (phone)');
  } finally {
    if (size) await page.setViewportSize(size);
  }
});

test('formulas: TeX set as MathML, nothing else of it reaches the page', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Formulas ${run}` } })).id;
  const src = 'Pythagoras: :math{tex="a^2 + b^2 = c^2"} in a line.\n\n:math{tex="\\\\sum_{i=1}^{n} i = \\\\frac{n(n+1)}{2}" display=block}\n\n' +
    '```math\n\\int_0^1 x\\,dx\n```\n\nColour: :math{tex="\\\\color{red}{x}"}. Hostile: :math{tex="\\\\href{javascript:alert(1)}{x} \\\\style{color:red}{y}"} and :math{tex="\\\\frac{"}\n';
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Formulas ${run}`, body: { format: 'markdown', source: src } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  await page.waitForFunction(() => document.querySelectorAll('.ew-content math').length >= 4);
  const info = await page.evaluate(() => {
    const maths = [...document.querySelectorAll('.ew-content math')];
    return {
      count: maths.length,
      ns: maths.every((m) => m.namespaceURI === 'http://www.w3.org/1998/Math/MathML'),
      block: maths.filter((m) => m.getAttribute('display') === 'block').length,
      bad: document.querySelectorAll('.ew-content math a, .ew-content math [href], .ew-content math [style], .ew-content math script, .ew-content math foreignObject').length,
      error: document.querySelectorAll('.ew-math--error').length,
      text: document.querySelector('.ew-content')?.textContent ?? '',
    };
  });
  assert.equal(info.count, 4, 'four formulas set');
  assert.ok(info.ns, 'as MathML');
  assert.equal(info.block, 2, 'two on their own line');
  assert.equal(info.bad, 0, 'no links, styles or scripts in a formula');
  assert.equal(info.error, 2, 'what is not allowed or not valid TeX stays as TeX');
  assert.ok(info.text.includes('\\frac{'), 'the TeX of the broken formula is readable');
  await a11y('formulas');
});

test('diagrams from text: drawn in a frame without access to the wiki, the text stays readable', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Diagrams ${run}` } })).id;
  const src = '```mermaid\nflowchart LR\n  A[Request] --> B{Approved?}\n  B -->|yes| C[Order okapi]\n  B -->|no| D[Reply]\n```\n\n' +
    '```mermaid\nthis is not a diagram <img src=x onerror=alert(1)>\n```\n';
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Diagrams ${run}`, body: { format: 'markdown', source: src } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const frames = page.locator('.ew-content iframe.ew-diagram-frame');
  assert.equal(await frames.count(), 2);
  assert.equal(await frames.first().getAttribute('sandbox'), 'allow-scripts', 'a frame without its own origin');
  await page.frameLocator('.ew-content iframe.ew-diagram-frame >> nth=0').locator('svg').getByText('Order okapi').waitFor();
  // the frame reaches neither the page nor the cookies of the wiki
  const f = page.frames().find((x) => x.url().endsWith('/app/diagram-frame'));
  assert.ok(f, 'the frame is there');
  const reach = await f.evaluate(() => {
    let parentDoc = true;
    try { parentDoc = !!window.parent.document.body; } catch { parentDoc = false; }
    let cookie = '';
    try { cookie = document.cookie; } catch { cookie = ''; }
    return { parentDoc, cookie, origin: window.origin };
  });
  assert.deepEqual(reach, { parentDoc: false, cookie: '', origin: 'null' });
  // its height follows the drawing
  assert.ok((await frames.first().boundingBox()).height > 60, 'the frame is as high as the drawing');
  // a text that is no diagram: a note, and the text below (never as HTML)
  await page.locator('.ew-diagram').nth(1).getByText(/could not be drawn|ließ sich nicht zeichnen/i).waitFor();
  assert.equal(await page.locator('.ew-content img[src="x"]').count(), 0, 'no HTML from the text of a diagram');
  await page.locator('.ew-diagram').first().locator('summary').click();
  await page.locator('.ew-diagram').first().getByText('A[Request] --> B{Approved?}').waitFor();
  await a11y('diagrams from text');
});

test('emoji: found by a word, chosen with the keyboard, inserted as text', async () => {
  await newPage('core.html', `Emoji ${run}`);
  await page.locator('.ewe-prose').click();
  await page.keyboard.type('Thanks ');
  await page.getByRole('button', { name: /^(insert emoji|emoji einfügen)$/i }).click();
  const dlg = page.locator('dialog[open]').last();
  const search = dlg.getByRole('combobox', { name: /^(search emoji|emoji suchen)$/i });
  await search.waitFor();
  // the groups without a search
  const list = dlg.getByRole('listbox', { name: /^emoji$/i });
  assert.ok(await list.getByRole('option').count() > 20, 'a group of emoji');
  await search.fill('thumbs up');
  await dlg.getByRole('status').filter({ hasText: /found|gefunden/ }).waitFor();
  const first = list.getByRole('option').first();
  assert.equal(await first.getAttribute('aria-selected'), 'true', 'the first one is active');
  await a11y('emoji dialog');
  await search.press('ArrowRight');
  await search.press('ArrowLeft');
  const chosen = (await first.locator('[aria-hidden="true"]').textContent()).trim();
  await search.press('Enter');
  await dlg.waitFor({ state: 'detached' });
  // the dialog loses its open attribute at once, but its close event (which
  // inserts the emoji) comes a moment later: wait for the text, not the dialog
  await page.waitForFunction((want) => document.querySelector('.ewe-prose')?.textContent?.includes(want), `Thanks ${chosen}`, { timeout: 5000 })
    .catch(async () => assert.fail(`inserted at the cursor: ${JSON.stringify(await page.locator('.ewe-prose').textContent())}`));
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  await page.locator('.ew-content').getByText(`Thanks ${chosen}`).waitFor();
});

test('wiki blocks: include a page chosen by title, a date, page tree with filter, search box for a category, new page from a template, spaces', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Wiki blocks ${run}` } })).id;
  const sub = (await call('POST', '/api/v1/categories', { titles: { en: `Chapter ${run}` }, parent_id: cat })).id;
  const md = (source) => ({ format: 'markdown', source });
  const rules = await call('POST', '/api/v1/elements', { category_id: sub, type: 'core.html', title: `Okapi rules ${run}`, body: md('Long text.\n\n:::excerpt\nIn short: lights off.\n:::\n') });
  await call('POST', '/api/v1/elements', { category_id: sub, type: 'core.html', title: `Zebra notes ${run}`, body: md('zebra') });
  const tpl = await call('POST', '/api/v1/templates', { name: `Minutes ${run}`, type: 'core.html', lang: 'en', title: 'Minutes', global: true, body: md('## Agenda\n\nokapi agenda') });
  // the page to include is chosen by its title, not by a number
  await newPage('core.html', `Hub ${run}`);
  await page.locator('.ewe-prose').click();
  await page.keyboard.type('Intro');
  const dlg = await insertBlock('include');
  const pick = dlg.getByRole('group', { name: /^(page|seite)$/i });
  await pick.getByRole('searchbox', { name: /^(search element|element suchen)$/i }).fill(`Okapi rules ${run}`);
  await pick.locator('option', { hasText: `Okapi rules ${run}` }).waitFor();
  await pick.locator('select.ew-picker-list').selectOption(String(rules.id));
  await dlg.getByLabel(/^(only the excerpt|nur den auszug)$/i).check();
  await a11y('macro dialog with a page picker');
  await dlg.locator('button[type=submit]').click();
  await page.waitForSelector('.ewe-prose .ewe-macro[data-macro="include"]');
  // a date in the text, chosen with the date field of the browser
  await page.keyboard.press('Control+End');
  await page.keyboard.type('Review on ');
  const dd = await insertBlock('date');
  await dd.locator('input[type=date]').fill('2026-12-15');
  await a11y('date dialog');
  await dd.locator('button[type=submit]').click();
  await page.waitForSelector('.ewe-prose .ewe-macro_inline[data-macro="date"]');
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  await page.locator('time.ew-date[datetime="2026-12-15"]').waitFor();
  await page.locator('.ew-include').getByText('In short: lights off.').waitFor();
  assert.equal(await page.locator('.ew-include').getByText('Long text.').count(), 0, 'only the excerpt');
  await page.locator('.ew-include').getByRole('link', { name: `Okapi rules ${run}` }).waitFor();
  // page tree, search box and the button for a new page on one page
  const src = `::pagetree{category=${cat} open=false}\n\n::searchbox{category=${sub} label="Search the chapter"}\n\n::newpage{template=${tpl.id} category=${sub}}\n\n::spacelist{layout=list}\n\n::spacedetails\n`;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Blocks ${run}`, body: md(src) });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const tree = page.getByRole('navigation', { name: new RegExp(`^(pages of|seiten von) Wiki blocks ${run}$`, 'i') });
  await tree.waitFor();
  assert.ok(!(await tree.getByRole('link', { name: `Zebra notes ${run}` }).isVisible()), 'closed at first');
  await tree.getByLabel(/^(filter the tree|baum filtern)$/i).fill('zebra');
  await tree.getByRole('link', { name: `Zebra notes ${run}` }).waitFor();
  assert.ok(!(await tree.getByRole('link', { name: `Okapi rules ${run}` }).isVisible()), 'the filter hides what does not match');
  await tree.getByRole('status').filter({ hasText: /1/ }).waitFor();
  await tree.getByLabel(/^(filter the tree|baum filtern)$/i).fill('');
  await tree.getByRole('link', { name: `Okapi rules ${run}` }).waitFor({ state: 'hidden' });
  await page.getByRole('navigation', { name: /^(spaces|bereiche)$/i }).getByRole('link', { name: `Wiki blocks ${run}` }).waitFor();
  await page.locator('.ew-spacedetails').getByRole('link', { name: `Wiki blocks ${run}` }).waitFor();
  await a11y('page tree, search box, new page button, spaces');
  // the search box searches in its category; the search page can widen it
  await page.getByLabel('Search the chapter').fill('okapi');
  await page.getByLabel('Search the chapter').press('Enter');
  await page.waitForURL(new RegExp(`/search\\?.*category=${sub}`));
  await idle();
  const only = page.getByLabel(new RegExp(`^(only in|nur in) .*Chapter ${run}`, 'i'));
  assert.ok(await only.isChecked());
  await page.locator('.ew-result').first().waitFor();
  assert.deepEqual(await page.locator('.ew-result h3').allTextContents(), [`Okapi rules ${run}`]);
  await a11y('search in a category');
  await only.uncheck();
  await page.getByRole('button', { name: /^(search|suchen)$/i }).last().click();
  await page.waitForURL((u) => u.pathname === '/app/search' && !u.search.includes('category='));
  // the button opens a new page in the chapter, filled from the template
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  await page.getByRole('link', { name: new RegExp(`(new page|neue seite): Minutes ${run}`, 'i') }).click();
  await page.waitForURL(new RegExp(`/c/${sub}/new\\?type=core\\.html&template=${tpl.id}`));
  await idle();
  await page.locator('.ewe-prose').getByText('okapi agenda').waitFor();
  assert.equal(await page.getByLabel(/^(title|titel)/i).first().inputValue(), 'Minutes');
  await a11y('new page from a template');
  await page.getByRole('link', { name: /^(cancel|abbrechen)$/i }).click();
});

test('files of a page: a file uploaded from the page is attached to it and listed, although the page does not show it; detached again', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Attach ${run}` } })).id;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Attach ${run}`, body: { format: 'markdown', source: 'Text only.\n\n::attachments\n' } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const list = page.locator('.ew-attachments');
  await list.getByText(/^(no files\.|keine dateien\.)$/i).waitFor();
  await list.getByRole('button', { name: /^(upload a file|datei hochladen)$/i }).click();
  const dlg = page.locator('dialog[open]').last();
  assert.equal(await dlg.getByRole('checkbox', { name: /^(attach to this page|an diese seite anhängen)$/i }).isChecked(), true, 'attached by default');
  await dlg.locator('input[type=file]').setInputFiles({ name: `beside-${run}.txt`, mimeType: 'text/plain', buffer: Buffer.from('a list') });
  await a11y('upload attached to a page');
  await dlg.locator('button[type=submit]').click();
  await list.getByRole('link', { name: `beside-${run}` }).first().waitFor();
  const files = await call('GET', `/api/v1/media?used_by=${el.id}`);
  assert.equal(files.length, 1, 'one of the files of the page');
  assert.equal(files[0].element_id, el.id, 'attached to the page');
  // detached in the details of the file
  await call('PATCH', `/api/v1/media/${files[0].id}`, { element_id: 0 });
  assert.equal((await call('GET', `/api/v1/media?used_by=${el.id}`)).length, 0, 'detached');
});

test('code blocks and attachments: colours, line numbers, copy, language in the editor; list of files with upload', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Code ${run}` } })).id;
  const md = (source) => ({ format: 'markdown', source });
  const code = 'package main\n\nfunc main() {\n\treturn\n}';
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Code ${run}`, body: md('```go lines\n' + code + '\n```\n\n::attachments{source=category}\n') });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const block = page.locator('.ew-codeblock').first();
  await block.locator('.hljs-keyword').first().waitFor();
  assert.equal(await block.locator('.hljs-keyword').first().evaluate((k) => getComputedStyle(k).color), 'rgb(207, 34, 46)');
  assert.equal(await block.locator('.ew-code-lang').textContent(), 'Go');
  // line numbers for the eye only
  assert.equal(await block.locator('.ew-code-gutter').getAttribute('aria-hidden'), 'true');
  assert.equal((await block.locator('.ew-code-gutter').textContent()).split('\n').length, 5);
  // copy gives the code alone
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], { origin: BASE });
  await block.getByRole('button', { name: /^(copy code|code kopieren)$/i }).click();
  await block.getByRole('button', { name: /^(copied|kopiert)$/i }).waitFor();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), code);
  // the list of files: empty, then a file uploaded right there
  const list = page.locator('.ew-attachments');
  await list.getByText(/^(no files\.|keine dateien\.)$/i).waitFor();
  await a11y('code block and attachments');
  await list.getByRole('button', { name: /^(upload a file|datei hochladen)$/i }).click();
  const dlg = page.locator('dialog[open]').last();
  await dlg.locator('input[type=file]').setInputFiles({ name: `handbook-${run}.txt`, mimeType: 'text/plain', buffer: Buffer.from('hello') });
  await dlg.locator('button[type=submit]').click();
  await list.getByRole('link', { name: `handbook-${run}` }).first().waitFor();
  await list.getByRole('link', { name: new RegExp(`^(download|herunterladen)\\s*:\\s*handbook-${run}$`, 'i') }).waitFor();
  await a11y('attachments with a file');
  // the language of a code block is chosen in the editor
  await page.goto(`${BASE}/e/${el.id}/edit`);
  await idle();
  await page.locator('.ewe-prose pre').click();
  await page.getByRole('button', { name: /^(language and line numbers|sprache und zeilennummern)$/i }).click();
  const cd = page.locator('dialog[open]').last();
  await cd.getByLabel(/^(language|sprache)$/i).selectOption('python');
  await cd.getByLabel(/^(line numbers|zeilennummern)$/i).uncheck();
  await a11y('code block settings');
  await cd.locator('button[type=submit]').click();
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen|save|speichern)$/i }).first().click(), page);
  await idle();
  await page.locator('.ew-codeblock .ew-code-lang', { hasText: 'Python' }).waitFor();
  assert.equal(await page.locator('.ew-code-gutter').count(), 0);
});

test('title bar: path and title in one band with a background per category, inherited, nothing twice', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Area ${run}` } })).id;
  const sub = (await call('POST', '/api/v1/categories', { titles: { en: `Team ${run}` }, parent_id: cat })).id;
  const el = await call('POST', '/api/v1/elements', { category_id: sub, type: 'core.html', title: `Welcome ${run}`, body: { format: 'markdown', source: 'Hello' } });
  // before: path and title as two blocks
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  await page.getByRole('navigation', { name: /^(breadcrumbs|brotkrümelnavigation|pfad)/i }).first().waitFor();
  assert.equal(await page.locator('.ew-titlebar').count(), 0);
  try {
    // the title bar for the area: element and category pages, with a background
    const opts = { bg_color: '#102040', text_color: '#ffffff', padding_top: 4 };
    await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [
      { block: 'core.element.titlebar', position: 'element-header', sort: 5, options: opts, include_pages: true, include_subcategories: true },
      { block: 'core.category.titlebar', position: 'element-header', sort: 5, options: opts, include_subcategories: true },
    ] });
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    const bar = page.locator('.ew-titlebar');
    await bar.waitFor();
    // path and title inside, the single blocks left out: one heading, one path
    assert.equal(await bar.locator('h1').textContent(), `Welcome ${run}`);
    assert.equal(await page.locator('main h1:not(.sr-only)').count(), 1);
    assert.equal(await page.locator('main .ew-breadcrumbs').count(), 1);
    assert.equal(await bar.locator('.ew-breadcrumbs a', { hasText: `Area ${run}` }).count(), 1);
    const frame = page.locator('.ew-bo', { has: bar });
    assert.equal(await frame.evaluate((f) => getComputedStyle(f).backgroundColor), 'rgb(16, 32, 64)');
    await a11y('title bar of a page');
    // the subcategory page inherits it (its title: the name of the category, no page is on its start page)
    await page.goto(`${BASE}/c/${sub}`);
    await idle();
    await page.locator('.ew-titlebar h1', { hasText: `Team ${run}` }).waitFor();
    assert.equal(await page.locator('.ew-titlebar .ew-breadcrumbs a', { hasText: `Area ${run}` }).count(), 1);
    assert.equal(await page.locator('main h1:not(.sr-only)').count(), 1);
    await a11y('title bar of a category');
  } finally {
    await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [] });
  }
});

test('colour of headings: a setting of the wiki template; on a block with colours of its own the headings keep its text colour, in every template', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config.ui;
  const url = '/api/v1/admin/templates/theme.wiki/settings';
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Headings ${run}` } })).id;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Headed ${run}`, body: { format: 'markdown', source: `## Part ${run}\n\nText.` } });
  const colorOf = (sel) => page.locator(sel).first().evaluate((x) => getComputedStyle(x).color);
  const show = async () => { await page.goto(`${BASE}/e/${el.id}`); await idle(); await page.locator('.ew-titlebar h1').waitFor(); };
  try {
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before, template: 'theme.wiki' } });
    await call('PUT', '/api/v1/scheme', { scheme: 'light' });
    await call('PUT', url, { values: { heading: '#0b5cad' } });
    await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [
      { block: 'core.element.titlebar', position: 'element-header', sort: 5, options: { bg_color: '#102040', text_color: '#ffffff' }, include_pages: true },
    ] });
    await show();
    assert.equal(await colorOf(`main h2:has-text("Part ${run}")`), 'rgb(11, 92, 173)', 'the headings of the content');
    assert.equal(await colorOf('.ew-titlebar h1'), 'rgb(255, 255, 255)', 'on the dark title bar: its text colour');
    await a11y('headings with a colour of their own');
    // the website templates and the template of data: the same on a dark title bar
    // (a block with a background of its own always has a text colour of its own)
    for (const tpl of ['theme.cms', 'theme.cms.modern', 'core.template/example-cms']) {
      // every template has placements of its own: the same dark title bar for each
      await call('PUT', `/api/v1/placements/category?target=${cat}&template=${encodeURIComponent(tpl)}`, { placements: [
        { block: 'core.element.titlebar', position: 'element-header', sort: 5, options: { bg_color: '#102040', text_color: '#ffffff' }, include_pages: true },
      ] });
      await call('PUT', '/api/v1/admin/settings', { ui: { ...before, template: tpl } });
      await show();
      assert.equal(await colorOf('.ew-titlebar h1'), 'rgb(255, 255, 255)', `${tpl}: the title on the dark bar`);
      await a11y(`headings on a dark block (${tpl})`);
    }
    // the larger headings of the website: also in its template of data
    assert.equal(await colorOf(`main h2:has-text("Part ${run}")`), 'rgb(15, 23, 42)', 'the heading colour of the template of data');
  } finally {
    await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [] });
    await call('DELETE', url).catch(() => {});
    await call('PUT', '/api/v1/scheme', { scheme: '' }).catch(() => {});
    await call('PUT', '/api/v1/admin/settings', { ui: before });
  }
});

test('layout of an element type: the pages of one type get the title bar, others keep their layout', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Typed ${run}` } })).id;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Typed page ${run}`, body: { format: 'markdown', source: 'x' } });
  try {
    // in the view of the type under Administration → Content, for the active template
    await page.goto(`${BASE}/app/admin/elements?type=core.html`);
    await idle();
    const sec = page.getByRole('region', { name: /^(arrangement of the pages of this type|anordnung der seiten dieses typs)$/i });
    const add = sec.getByRole('group', { name: /^(show a building block|baustein anzeigen)$/i });
    await add.getByLabel(/^(building block|baustein)$/i).selectOption('core.element.titlebar');
    await add.getByLabel(/^(position)$/i).selectOption('element-header');
    await add.getByRole('button').click();
    await sec.getByRole('combobox', { name: /^(position of title bar \(path and title\)|position von titelleiste \(pfad und titel\))$/i }).waitFor();
    await a11y('layout of an element type');
    await sec.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-toast', { hasText: /placement saved|platzierung gespeichert/i }).first().waitFor();
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    await page.locator('.ew-titlebar h1', { hasText: `Typed page ${run}` }).waitFor();
    assert.equal(await page.locator('main h1:not(.sr-only)').count(), 1);
    await a11y('a page with the layout of its type');
  } finally {
    await call('PUT', '/api/v1/placements/type?target=core.html', { placements: [] });
  }
});

test('shared block: the selection saved as a block of its own, included, changed in one place', async () => {
  await newPage('core.html', `Shared ${run}`);
  await page.locator('.ewe-prose').click();
  await page.keyboard.type(`Reception okapi ${run}`);
  await page.keyboard.press('Control+A');
  await page.getByRole('button', { name: /^(insert block|baustein einfügen)$/i }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(save the selection as a shared block|auswahl als gemeinsamen baustein speichern)$/i }).click();
  const dlg = page.locator('dialog[open]').last();
  await dlg.getByLabel(/^(title|titel)/i).first().fill(`Reception ${run}`);
  await a11y('save a shared block');
  await dlg.locator('button[type=submit]').click();
  await page.waitForSelector('.ewe-prose .ewe-macro[data-macro="include"]');
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  await page.locator('.ew-content').getByText(`Reception okapi ${run}`).waitFor();
  // the block itself: never listed, changed in one place
  const found = await call('GET', `/api/v1/elements?q=${encodeURIComponent(`Reception ${run}`)}&type=core.block`);
  const blk = found.items.find((x) => x.title === `Reception ${run}`);
  assert.ok(blk, 'the block was made');
  await call('PUT', `/api/v1/elements/${blk.id}`, { lang: 'en', title: `Reception ${run}`, body: { format: 'markdown', source: `Reception lynx ${run}` } });
  await page.reload();
  await idle();
  await page.locator('.ew-content').getByText(`Reception lynx ${run}`).waitFor();
});

test('block templates: save selected blocks, insert them into another page', async () => {
  await newPage('core.html', `Source ${run}`);
  const prose = page.locator('.ewe-prose');
  await prose.click();
  await page.keyboard.type(`Opening hours ${run}`);
  await page.keyboard.press('Enter');
  await page.keyboard.type('Monday to Friday');
  await page.keyboard.press('Control+A');
  // in the menu "Insert block": save the selection as a template
  await page.getByRole('button', { name: /^(insert block|baustein einfügen)$/i }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(save as block template|als baustein-vorlage speichern)$/i }).click();
  const save = page.locator('dialog[open]').last();
  await save.getByLabel(/^(name)/i).first().fill(`Hours ${run}`);
  await a11y('save a block template');
  await save.locator('button[type=submit]').click();
  await page.locator('.ew-toast', { hasText: /block template saved|baustein-vorlage gespeichert/i }).first().waitFor();
  await page.getByRole('link', { name: /^(cancel|abbrechen)$/i }).click();
  // another page: the template inserted at the cursor
  await newPage('core.html', `Target ${run}`);
  await page.locator('.ewe-prose').click();
  await page.keyboard.type('Intro');
  await page.keyboard.press('Enter');
  // the templates are a group of the menu "Insert block"
  await page.getByRole('button', { name: /^(insert block|baustein einfügen)$/i }).click();
  const ins = page.locator('dialog[open]').last();
  await ins.getByRole('treeitem', { name: /^(block templates|baustein-vorlagen)$/i }).waitFor();
  await ins.getByRole('searchbox').fill(`Hours ${run}`);
  await a11y('insert a block template');
  await ins.getByRole('treeitem', { name: `Hours ${run}`, exact: true }).click();
  await page.locator('.ewe-prose').getByText(`Opening hours ${run}`).waitFor();
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  await page.locator('.ew-content').getByText('Monday to Friday').waitFor();
});

test('blocks: news as tiles with a tag filter, live search, a picture opens large, a background video with a pause button', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Tiles ${run}` } })).id;
  const md = (source) => ({ format: 'markdown', source });
  await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Gnu report ${run}`, body: md('gnu text'), tags: ['hr'] });
  await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Gnu budget ${run}`, body: md('gnu money'), tags: ['finance'] });
  // a large picture and a video of the media library
  const upload = (name, bytes, mime) => page.evaluate(async ([c, n, b, m]) => {
    const fd = new FormData();
    fd.append('meta', JSON.stringify({ category_id: c, title: n }));
    fd.append('file', new File([new Uint8Array(b)], n, { type: m }));
    const r = await __e2eFetch('/api/v1/media', { method: 'POST', body: fd, headers: { 'X-Requested-With': 'ewiki' } });
    return (await r.json()).id;
  }, [cat, name, [...bytes], mime]);
  const png = await page.evaluate(async () => {
    const c = document.createElement('canvas'); c.width = 1600; c.height = 900;
    const x = c.getContext('2d'); x.fillStyle = '#3366aa'; x.fillRect(0, 0, 1600, 900);
    const b = await new Promise((r) => c.toBlob(r, 'image/png'));
    return [...new Uint8Array(await b.arrayBuffer())];
  });
  const img = await upload(`wide-${run}.png`, png, 'image/png');
  const fs = await import('node:fs');
  const vid = await upload(`loop-${run}.webm`, fs.readFileSync(new URL('./fixtures/background.webm', import.meta.url)), 'video/webm');
  assert.ok(img > 0 && vid > 0, 'uploaded');
  const opts = `padding_top:4 bg_video:/api/v1/media/${vid}/view overlay_color:#000000 overlay_opacity:70 text_color:#ffffff`;
  const src = `::news{layout=tiles columns=3 tag_buttons=true source="category:${cat}"}\n\n::searchbox{category=${cat} label="Find here"}\n\n![A wide picture](/api/v1/media/${img}/view)\n\n:::section{options="${opts}"}\nText on a video\n:::\n`;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Tiles page ${run}`, body: md(src) });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  // tiles with the filter by tag
  const tiles = page.locator('.ew-news--tiles');
  await tiles.waitFor();
  const filter = page.getByRole('group', { name: /^(filter by tag|nach schlagwort filtern)$/i });
  await filter.getByRole('button', { name: '#finance' }).click();
  assert.equal(await filter.getByRole('button', { name: '#finance' }).getAttribute('aria-pressed'), 'true');
  assert.ok(await tiles.getByRole('link', { name: `Gnu budget ${run}` }).isVisible());
  assert.ok(!(await tiles.getByRole('link', { name: `Gnu report ${run}` }).isVisible()), 'filtered out');
  await filter.getByRole('button', { name: /^(all|alle)$/i }).click();
  assert.ok(await tiles.getByRole('link', { name: `Gnu report ${run}` }).isVisible());
  // live results under the search box
  await page.getByLabel('Find here').fill('gnu');
  const live = page.locator('.ew-searchbox-live');
  await live.getByRole('link', { name: `Gnu budget ${run}` }).waitFor();
  await live.getByRole('link', { name: /^(show all results|alle treffer zeigen)$/i }).waitFor();
  await a11y('tiles, filter and live search');
  await page.getByLabel('Find here').press('Escape');
  assert.ok(await live.isHidden());
  // the picture is shown smaller than it is: a link opens it large
  const zoom = page.getByRole('link', { name: 'A wide picture' });
  await zoom.click();
  await page.locator('dialog[open] .ew-lightbox-img').waitFor();
  await page.keyboard.press('Escape');
  // the background video: under the overlay, with a button that stops it
  const frame = page.locator('.ew-bo--video');
  await frame.waitFor();
  assert.equal(await frame.locator('video').getAttribute('aria-hidden'), 'true');
  const btn = frame.getByRole('button', { name: /^(pause the video|video anhalten|play the video|video abspielen)$/i });
  await btn.waitFor();
  await btn.click();
  await a11y('a background video');
});

test('hero: heights per view; the text stays whole on a phone, also on a background video with an aspect ratio', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Heroes ${run}` } })).id;
  const vid = await page.evaluate(async ([c, n, b]) => {
    const fd = new FormData();
    fd.append('meta', JSON.stringify({ category_id: c, title: n }));
    fd.append('file', new File([new Uint8Array(b)], n, { type: 'video/webm' }));
    const r = await __e2eFetch('/api/v1/media', { method: 'POST', body: fd, headers: { 'X-Requested-With': 'ewiki' } });
    return (await r.json()).id;
  }, [cat, `hero-${run}.webm`, [...(await import('node:fs')).readFileSync(new URL('./fixtures/background.webm', import.meta.url))]]);
  const long = Array.from({ length: 12 }, (_, i) => `Line ${i} of the introduction to the okapi house.`).join(' ');
  const opts = `aspect:16-9 bg_video:/api/v1/media/${vid}/view overlay_color:#000000 overlay_opacity:70 text_color:#ffffff`;
  const src = `:::hero{title="Okapi house ${run}" height=half phone_height=window background=dark}\nWelcome.\n:::\n\n:::hero{title="Video ${run}" options="${opts}"}\n${long} The last words.\n:::\n`;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Heroes ${run}`, body: { format: 'markdown', source: src } });
  const size = page.viewportSize();
  try {
    for (const [w, hgt, name] of [[1280, 800, 'desktop'], [375, 700, 'phone']]) {
      await page.setViewportSize({ width: w, height: hgt });
      await page.goto(`${BASE}/e/${el.id}`);
      await idle();
      const m = await page.evaluate(() => {
        const [a, b] = [...document.querySelectorAll('.ewl-hero')];
        const last = [...b.querySelectorAll('p')].pop();
        const frame = b.closest('.ew-bo--video') ?? b;
        return { a: a.getBoundingClientRect().height, win: innerHeight, header: parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--ewd-header-h') || getComputedStyle(document.documentElement).getPropertyValue('--ew-header-h')) || 0,
          lastBottom: last.getBoundingClientRect().bottom, frameBottom: frame.getBoundingClientRect().bottom, video: !!b.closest('.ew-bo--video') || !!b.querySelector('video') };
      });
      if (name === 'desktop') assert.ok(m.a >= Math.min(m.win * 0.5, 34 * 16) - 2, `half the window on the desktop: ${JSON.stringify(m)}`);
      else assert.ok(m.a >= m.win - m.header - 2, `the window below the header on the phone: ${JSON.stringify(m)}`);
      // the text on the video is never cut by the aspect ratio
      assert.ok(m.lastBottom <= m.frameBottom + 1, `${name}: the last words are inside the hero: ${JSON.stringify(m)}`);
      await page.getByText('The last words.', { exact: false }).waitFor();
    }
    await a11y('heroes with heights');
  } finally {
    if (size) await page.setViewportSize(size);
  }
});

test('cards and tiles: each at least 12 rem wide in the room of the content, on every width', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Cards ${run}` } })).id;
  for (let i = 0; i < 4; i++) await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Tile ${i} ${run}`, body: { format: 'markdown', source: 'x' } });
  const cards = Array.from({ length: 4 }, (_, i) => `**Card ${i}**\n\nSome words about okapis.`).join('\n\n---\n\n');
  const src = `:::cards{columns=4}\n${cards}\n:::\n\n::news{layout=tiles columns=4 source="category:${cat}"}\n`;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Cards ${run}`, body: { format: 'markdown', source: src } });
  const size = page.viewportSize();
  try {
    for (const [w, hgt] of [[1280, 800], [1024, 768], [800, 1000], [375, 760]]) {
      await page.setViewportSize({ width: w, height: hgt });
      await page.goto(`${BASE}/e/${el.id}`);
      await idle();
      await page.locator('.ewl-card').first().waitFor();
      await page.locator('.ew-news--tiles .ew-news-item').first().waitFor();
      const m = await page.evaluate(() => {
        const rem = parseFloat(getComputedStyle(document.documentElement).fontSize);
        const widths = (sel) => [...document.querySelectorAll(sel)].map((e) => e.getBoundingClientRect().width);
        const box = (sel) => document.querySelector(sel).getBoundingClientRect().width;
        return { rem, cards: widths('.ewl-card'), tiles: widths('.ew-news--tiles .ew-news-item'), cardsBox: box('.ewl-cards'), tilesBox: box('.ew-news--tiles'),
          over: document.documentElement.scrollWidth - document.documentElement.clientWidth };
      });
      // each at least 12 rem, unless the whole area is narrower (then one column, full width)
      for (const [k, box] of [['cards', m.cardsBox], ['tiles', m.tilesBox]]) {
        for (const x of m[k]) assert.ok(x >= Math.min(12 * m.rem, box) - 1, `${w} px: ${k} ${Math.round(x)} px wide in ${Math.round(box)} px: ${JSON.stringify(m)}`);
      }
      assert.ok(m.over <= 0, `${w} px: the page scrolls sideways by ${m.over} px`);
    }
    await a11y('cards and tiles');
  } finally {
    if (size) await page.setViewportSize(size);
  }
});

test('own CSS of a template: switched off by default, checked while typing, used only while allowed', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config;
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Styled ${run}` } })).id;
  const tpl = await call('POST', '/api/v1/x/core.template/templates', { names: { en: `Styled ${run}` }, copy_of: 'core.template/example-wiki' });
  try {
    // switched off: the designer says so
    await page.goto(`${BASE}/app/admin/templates`);
    await idle();
    await page.getByRole('button', { name: `${await page.evaluate(() => document.documentElement.lang === 'de' ? 'Bearbeiten' : 'Edit')}: Styled ${run}` }).click();
    await page.getByRole('tab', { name: /^designer$/i }).click();
    await page.locator('.ewd-structure').waitFor();
    await page.getByText(/own css is switched off|eigenes css ist abgeschaltet/i).first().waitFor();
    // switched on in the settings
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before.ui, custom_css: true } });
    await page.goto(`${BASE}/app/admin/templates`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^(edit|bearbeiten): Styled ${run}$`, 'i') }).click();
    await page.getByRole('tab', { name: /^designer$/i }).click();
    const css = page.getByLabel(/^css$/i);
    await css.waitFor();
    await css.fill('h1 { letter-spacing: 3px; }\n@import "https://evil.example/x.css";');
    await page.getByText(/^(line 2: @import is not allowed|zeile 2: @import ist nicht erlaubt)$/i).waitFor();
    await a11y('own CSS with a problem');
    // the unit is not saved while the designer has problems: the message
    // names the tab, gets the focus, and the change stays
    await css.dispatchEvent('change');
    await page.getByRole('tab', { name: /^(settings|einstellungen)$/i }).click();
    await page.locator('.ew-settings-actions').getByRole('button', { name: /^(save|speichern)$/i }).click();
    const failed = page.locator('.ew-settings-actions [role=alert]');
    await failed.getByText(/^(“designer” was not saved|„designer“ wurde nicht gespeichert)/i).waitFor();
    assert.ok(await failed.evaluate((el) => el === document.activeElement), 'the message has the focus');
    assert.equal(await page.getByRole('tab', { name: /^designer/i }).getAttribute('aria-selected'), 'true', 'the tab with the problem is shown');
    assert.match(await css.inputValue(), /@import/);
    await css.fill('h1 { letter-spacing: 3px; }');
    await css.dispatchEvent('change');
    await page.getByText(/^(no problems|keine probleme)/i).first().waitFor();
    const saved = page.waitForResponse((r) => r.url().endsWith(`/api/v1/x/core.template/templates/${tpl.key}`) && r.request().method() === 'PUT');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);
    // used for a category: the wiki applies it
    await call('PUT', `/api/v1/categories/${cat}`, { template: tpl.id });
    await page.goto(`${BASE}/c/${cat}`);
    await idle();
    const spacing = () => page.locator('main h1').first().evaluate((x) => getComputedStyle(x).letterSpacing);
    assert.equal(await spacing(), '3px');
    // switched off: no longer used
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before.ui, custom_css: false } });
    await page.goto(`${BASE}/c/${cat}`);
    await idle();
    assert.notEqual(await spacing(), '3px');
  } finally {
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui });
    await call('PUT', `/api/v1/categories/${cat}`, { template: '' }).catch(() => {});
    await call('DELETE', `/api/v1/x/core.template/templates/${tpl.key}`).catch(() => {});
  }
});

test('designer: a menu bar in the main colour, lines at rows and areas, headings as bars; chosen in the designer, the wiki shows them', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Bars ${run}` } })).id;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Barred ${run}`, body: { format: 'markdown', source: `## Section ${run}\n\nText.` } });
  const tpl = await call('POST', '/api/v1/x/core.template/templates', { names: { en: `Bars ${run}` }, copy_of: 'core.template/example-wiki' });
  try {
    // in the designer: the style of headings and the lines of a row
    await page.goto(`${BASE}/app/admin/templates?edit=${encodeURIComponent(tpl.id)}&tab=designer`);
    await idle();
    await page.locator('.ewd-structure').waitFor();
    await page.getByLabel(/^(style of headings|art der überschriften)$/i).selectOption('bar');
    await a11y('designer with the style of headings');
    const saved = page.waitForResponse((r) => r.url().endsWith(`/api/v1/x/core.template/templates/${tpl.key}`) && r.request().method() === 'PUT');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);
    const cur = (await call('GET', `/api/v1/x/core.template/templates/${tpl.key}`)).template;
    const d = cur.design;
    assert.equal(d.tokens.heading_style, 'bar', 'saved by the designer');
    // the row of the menu in the main colour with a line below it; a line at the end of the side column
    const head = d.rows.find((r) => r.id === 'head');
    head.background = 'primary';
    head.lines = ['bottom'];
    const side = d.rows.find((r) => r.id === 'body').blocks.find((b) => b.id === 'side');
    side.lines = ['end'];
    await call('PUT', `/api/v1/x/core.template/templates/${tpl.key}`, { version: cur.version, design: d });
    // a line the row cannot have is named, with where and why
    const bad = structuredClone(d);
    bad.rows.find((r) => r.id === 'head').lines = ['start'];
    const { problems } = await call('POST', '/api/v1/x/core.template/check', { design: bad });
    assert.ok(problems.some((x) => /lines: each of \[top bottom\] at most once/.test(x.text)), JSON.stringify(problems));
    await call('PUT', `/api/v1/categories/${cat}`, { template: tpl.id });
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    const style = (sel, props) => page.locator(sel).first().evaluate((x, ps) => Object.fromEntries(ps.map((p) => [p, getComputedStyle(x)[p]])), props);
    const row = await style('.ewd-row[data-row="head"]', ['backgroundColor', 'color', 'borderBottomStyle', 'borderBottomColor']);
    assert.equal(row.backgroundColor, 'rgb(11, 92, 173)', 'the row in the main colour');
    assert.equal(row.color, 'rgb(255, 255, 255)', 'its text in the colour on the main colour');
    assert.equal(row.borderBottomStyle, 'solid', 'a line below the row');
    assert.equal(row.borderBottomColor, 'rgb(255, 255, 255)', 'on the main colour the line has the colour of its text');
    const sideCol = await style('.ewd-block[data-block="side"]', ['borderInlineEndStyle', 'borderTopStyle']);
    assert.deepEqual([sideCol.borderInlineEndStyle, sideCol.borderTopStyle], ['solid', 'none'], 'a line at the end of the side column only');
    const h2 = await style(`main h2:has-text("Section ${run}")`, ['backgroundColor', 'color']);
    assert.deepEqual([h2.backgroundColor, h2.color], ['rgb(11, 92, 173)', 'rgb(255, 255, 255)'], 'the heading as a bar');
    await a11y('a menu bar in the main colour and headings as bars');
  } finally {
    await call('PUT', `/api/v1/categories/${cat}`, { template: '' }).catch(() => {});
    await call('DELETE', `/api/v1/x/core.template/templates/${tpl.key}`).catch(() => {});
  }
});

test('options of a placed block: background with checked contrast, hidden on the phone, spacing; the wiki shows it', async () => {
  const before = await call('GET', '/api/v1/placements/site');
  try {
    await page.goto(`${BASE}/app/admin/templates?tab=placements`);
    await idle();
    await openPosition('sidebar');
    await page.getByRole('button', { name: /^(options|optionen): (my favorites|meine favoriten)$/i }).first().click();
    const dlg = page.locator('dialog[open]');
    await dlg.getByText(/^(no problems|keine probleme)\.$/i).waitFor();
    // a background of its own needs a text color of its own, with enough contrast
    await dlg.locator('summary', { hasText: /^(background|hintergrund)$/i }).click();
    await dlg.getByLabel(/^(background colour: own colour|hintergrundfarbe: eigene farbe)$/i).check();
    await dlg.getByLabel(/^(background colour|hintergrundfarbe)$/i).fill('#102040');
    await dlg.locator('.ew-bo-problems').getByText(/(needs its own text colour|braucht eine eigene textfarbe)/i).waitFor();
    await dlg.locator('summary', { hasText: /^(text|schrift)$/i }).click();
    await dlg.getByLabel(/^(text colour: own colour|textfarbe: eigene farbe)$/i).check();
    await dlg.getByLabel(/^(text colour|textfarbe)$/i).fill('#3a4a6a');
    await dlg.locator('.ew-bo-problems').getByText(/(contrast of|einen kontrast von)/i).waitFor();
    await a11y('options of a block with a problem');
    await dlg.getByLabel(/^(text colour|textfarbe)$/i).fill('#ffffff');
    await dlg.getByText(/^(no problems|keine probleme)\.$/i).waitFor();
    // the sample shows the look at once
    assert.equal(await dlg.locator('.ew-bo[data-bo="sample"]').evaluate((el) => getComputedStyle(el).backgroundColor), 'rgb(16, 32, 64)');
    // hidden on the phone; more spacing at the top on the desktop
    await dlg.getByRole('group', { name: /^(hide on|ausblenden auf)$/i }).getByLabel(/^(phone|handy)$/i).check();
    await dlg.locator('summary', { hasText: /^(size and spacing|größe und abstand)$/i }).click();
    await dlg.getByLabel(/^(inner spacing top – desktop|innenabstand oben – desktop)$/i).selectOption({ label: '2 rem' });
    await a11y('options of a block');
    await dlg.getByRole('button', { name: /^(apply|übernehmen)$/i }).click();
    await page.getByRole('button', { name: /^(options \(set\)|optionen \(gesetzt\)): (my favorites|meine favoriten)$/i }).first().waitFor();
    const saved = page.waitForResponse((r) => new URL(r.url()).pathname.endsWith('/api/v1/placements/site') && r.request().method() === 'PUT');
    await page.locator('.ew-settings-actions').getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);
    // the wiki: the block in its frame with the options
    await page.goto(`${BASE}/`);
    await idle();
    const frame = page.locator('.ew-bo', { has: page.locator('.ewfav') }).first();
    await frame.waitFor();
    const look = await frame.evaluate((el) => { const c = getComputedStyle(el); return [c.backgroundColor, c.color, c.paddingTop]; });
    assert.deepEqual(look, ['rgb(16, 32, 64)', 'rgb(255, 255, 255)', '32px']);
    await a11y('a block with options in the wiki');
    const size = page.viewportSize();
    try {
      await page.setViewportSize({ width: 375, height: 800 });
      assert.equal(await frame.evaluate((el) => getComputedStyle(el).display), 'none');
    } finally {
      if (size) await page.setViewportSize(size);
    }
  } finally {
    await call('PUT', '/api/v1/placements/site', { placements: before.placements });
  }
});

test('template designer: visual and with the keyboard, room and contrast help, undo and redo, views by hand, live preview', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config;
  let key = '';
  try {
    await page.goto(`${BASE}/app/admin/templates`);
    await idle();
    const created = page.waitForResponse((r) => r.url().endsWith('/api/v1/x/core.template/templates') && r.request().method() === 'POST');
    await page.getByRole('button', { name: /^(duplicate|kopieren|duplizieren): (website modern \(data\)|website modern \(daten\))$/i }).click();
    key = (await (await created).json()).key;
    await page.locator('.ewd-structure').waitFor();
    await page.getByText(/^(no problems|keine probleme)/i).waitFor();
    // the preview is the wiki itself with the draft
    await page.waitForFunction(() => document.querySelector('iframe.ewd-frame')?.contentDocument?.body?.classList.contains('ewd-preview'));
    await a11y('the visual designer');
    // choose a block with the keyboard and give it more positions side by side than it has room for
    await page.getByRole('button', { name: /^tools \((area|bereich)\)$/i }).focus();
    await page.keyboard.press('Enter');
    const positions = page.locator('.ewd-designer').getByLabel(/^(positions|positionen)$/i);
    await positions.fill('header-tools, tool-b, tool-c');
    await page.keyboard.press('Tab');
    await page.locator('.ewd-props').getByText(/(3 positions side by side need at least 13|3 positionen nebeneinander brauchen mindestens 13)/i).waitFor();
    const fit = page.getByLabel(/^(as wide as its content|so breit wie sein inhalt)$/i);
    if (await fit.isChecked()) { await fit.uncheck(); }
    const width = page.getByLabel(/^(width \(rem\)|breite \(rem\))$/i);
    await width.fill('10');
    await page.keyboard.press('Tab');
    await page.locator('.ewd-problems').getByText(/its 3 positions side by side need 13.0 rem, the area is 10 rem wide/).waitFor();
    await a11y('the visual designer with a problem');
    // undo step by step back to the shipped state, redo once
    const undo = page.getByRole('button', { name: /^(undo|rückgängig)/i });
    while (await undo.isEnabled()) await undo.click();
    await page.getByText(/^(no problems|keine probleme)/i).waitFor();
    await page.getByRole('button', { name: /^(redo|wiederholen)/i }).click();
    await page.getByRole('button', { name: /^tools \((area|bereich)\)$/i }).click();
    assert.match(await page.locator('.ewd-designer').getByLabel(/^(positions|positionen)$/i).inputValue(), /tool-b/);
    while (await undo.isEnabled()) await undo.click();
    // contrast help: a text color that is too light, then the suggestion
    await page.getByLabel(/^text$/i).fill('#bbbbbb');
    const take = page.getByRole('button', { name: /^(text – background: take |text – hintergrund: )#[0-9a-f]{6}( übernehmen)?$/i });
    await take.waitFor();
    await take.click();
    // the text is also shown on the subtle background: take the suggestion there too
    const more = page.locator('.ewd-contrast .ewd-bad button');
    while (await more.count()) await more.first().click();
    assert.equal(await page.locator('.ewd-contrast .ewd-bad').count(), 0);
    await page.getByText(/^(no problems|keine probleme)/i).waitFor();
    // a color shows in the preview at once
    await page.getByLabel(/^(main colour|hauptfarbe)$/i).fill('#7a1f5c');
    await page.waitForFunction(() => getComputedStyle(document.querySelector('iframe.ewd-frame').contentDocument.body).getPropertyValue('--ew-primary').trim() === '#7a1f5c');
    // the phone: adjusted by hand, then automatic again
    await page.getByRole('button', { name: /^(row 4 \(body\)|zeile 4 \(body\))$/i }).click();
    await page.getByRole('button', { name: /^(adjust the phone by hand|handy von hand anpassen)$/i }).click();
    await page.getByText(/^(adjusted by hand\.|von hand angepasst\.)$/i).waitFor();
    await page.getByRole('button', { name: /^(automatic again|wieder automatisch)$/i }).click();
    await page.getByRole('button', { name: /^(adjust the phone by hand|handy von hand anpassen)$/i }).waitFor();
    // the preview as a phone
    await page.getByRole('button', { name: /^(phone|handy) \(375 px\)$/i }).click();
    await page.waitForFunction(() => {
      const f = document.querySelector('iframe.ewd-frame');
      return f?.getAttribute('width') === '375' && f.contentDocument?.body?.classList.contains('ewd-preview');
    });
    await page.locator('.ewd-hints h3', { hasText: /(phone|handy)/i }).waitFor();
    // the height of the sticky header, measured in the preview
    await page.locator('.ewd-hints li', { hasText: /(sticky header|klebende kopf) (is|ist) \d+ px/i }).waitFor();
    // dark colors: a first dark palette that passes every pair, its own
    // contrast list, and the preview in the dark scheme; the copy brings the
    // dark colours of its template, so they are switched off and on again
    const darkOn = page.getByLabel(/^(offer dark colours|dunkle farben anbieten)$/i);
    if (await darkOn.isChecked()) {
      await darkOn.uncheck();
      await page.getByRole('heading', { name: /^(contrast of the dark colours|kontrast der dunklen farben)$/i }).waitFor({ state: 'detached' });
    }
    await darkOn.check();
    await page.getByRole('heading', { name: /^(contrast of the dark colours|kontrast der dunklen farben)$/i }).waitFor();
    assert.equal(await page.locator('.ewd-contrast .ewd-bad').count(), 0, 'the first dark palette passes every pair');
    await page.getByRole('group', { name: /^(colour scheme of the preview|farbschema der vorschau)$/i }).getByRole('button', { name: /^(dark|dunkel)$/i }).click();
    await page.waitForFunction(() => {
      const b = document.querySelector('iframe.ewd-frame')?.contentDocument?.body;
      return !!b && b.classList.contains('ewd-preview') && b.classList.contains('ewc-dark') && getComputedStyle(b).getPropertyValue('--ew-bg').trim() === '#1d2125';
    });
    await a11y('the designer with dark colours');
    await page.getByRole('group', { name: /^(colour scheme of the preview|farbschema der vorschau)$/i }).getByRole('button', { name: /^(light|hell)$/i }).click();
    await page.waitForFunction(() => {
      const b = document.querySelector('iframe.ewd-frame')?.contentDocument?.body;
      return !!b && b.classList.contains('ewd-preview') && !b.classList.contains('ewc-dark');
    });
    // the text shows the same design
    await page.getByRole('button', { name: /^(as text \(json\)|als text \(json\))$/i }).click();
    const design = JSON.parse(await page.getByLabel(/^(design \(text\)|design \(text\))$/i).inputValue());
    assert.equal(design.tokens.primary, '#7a1f5c');
    assert.equal(design.tokens.dark?.bg, '#1d2125');
    assert.equal(design.options.color_scheme, 'system');
    assert.equal(design.rows[1].mobile.drawer[0], 'menu');
    await page.getByRole('button', { name: /^(visual|visuell)$/i }).click();
    const saved = page.waitForResponse((r) => r.url().endsWith(`/api/v1/x/core.template/templates/${key}`) && r.request().method() === 'PUT');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);
    await a11y('the visual designer, phone preview');
    // the website template of data (dark header) for the whole wiki: every
    // part has enough contrast there too, on the desktop and on a phone
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before.ui, template: `core.template/${key}` } });
    await page.goto(`${BASE}/`);
    await idle();
    assert.ok(await page.evaluate((k) => document.body.classList.contains(`ewd-${k}`), String(key)));
    await a11y('the wiki with the website template of data (desktop)');
    const size = page.viewportSize();
    try {
      await page.setViewportSize({ width: 375, height: 800 });
      await page.goto(`${BASE}/`);
      await idle();
      await a11y('the wiki with the website template of data (phone)');
    } finally {
      if (size) await page.setViewportSize(size);
    }
    // the same template in the dark scheme (its dark colors)
    await call('PUT', '/api/v1/scheme', { scheme: 'dark' });
    await page.goto(`${BASE}/`);
    await idle();
    assert.equal(await page.evaluate(() => getComputedStyle(document.body).getPropertyValue('--ew-bg').trim()), '#1d2125');
    await a11y('the wiki with the website template of data, dark');
  } finally {
    await call('PUT', '/api/v1/scheme', { scheme: '' }).catch(() => {});
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui });
    if (key) {
      await call('DELETE', `/api/v1/x/core.template/templates/${key}`).catch(() => {});
      await call('DELETE', `/api/v1/x/core.template/templates/${key}?purge=1`).catch(() => {});
    }
  }
});

test('blocks B, part 1: progress bar, counter, timeline, dialog with a button, tooltip; with the keyboard and reduced motion', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Blocks B ${run}` } })).id;
  const src = [
    '::progress{label="Renovation" value=40}',
    '',
    '::counter{value=1234 label="Members" suffix="+"}',
    '',
    ':::timeline{label="History" direction=horizontal}',
    '### 2024',
    'Founded',
    '***',
    '### 2025',
    'Grown',
    ':::',
    '',
    ':::dialog{button="Opening hours" title="When we are open"}',
    'Monday to Friday, 8 to 17.',
    ':::',
    '',
    'Our :tooltip[API]{tip="Programming interface"} is documented.',
    '',
  ].join('\n');
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Blocks B ${run}`, body: { format: 'markdown', source: src } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  // progress: a named bar with its value as text
  const bar = page.getByRole('progressbar', { name: 'Renovation' });
  assert.equal(await bar.getAttribute('aria-valuenow'), '40');
  assert.ok(await page.getByText('40 %').isVisible());
  // counter: counts up once in view and ends with the whole number
  const counter = page.locator('.ewl-counter');
  await counter.scrollIntoViewIfNeeded();
  await page.waitForFunction(() => /1[.,]234 \+$/.test(document.querySelector('.ewl-counter-shown')?.textContent ?? ''));
  assert.match(await counter.locator('.sr-only').textContent(), /1[.,]234 \+/);
  // timeline: entries in order; horizontal in a region the keyboard reaches
  const region = page.getByRole('region', { name: 'History' });
  assert.equal(await region.getAttribute('tabindex'), '0');
  assert.equal(await region.getByRole('listitem').count(), 2);
  // dialog: opens with the button, Escape closes, the focus returns
  const open = page.getByRole('button', { name: 'Opening hours' });
  await open.focus();
  await page.keyboard.press('Enter');
  const dlg = page.getByRole('dialog', { name: 'When we are open' });
  await dlg.getByText('Monday to Friday').waitFor();
  await a11y('a dialog opened by a button');
  await page.keyboard.press('Escape');
  await dlg.waitFor({ state: 'hidden' });
  assert.ok(await open.evaluate((b) => b === document.activeElement), 'the focus returns to the button');
  await open.click();
  await dlg.getByRole('button', { name: /^(close|schließen)$/i }).click();
  await dlg.waitFor({ state: 'hidden' });
  await page.waitForFunction(() => document.activeElement?.textContent === 'Opening hours');
  // tooltip: on focus and pointing, Escape hides it; read as the description of the word
  const word = page.getByRole('button', { name: 'API' });
  const tip = page.getByRole('tooltip');
  await word.focus();
  await tip.waitFor();
  assert.equal(await page.locator('.ewl-tip-bubble').textContent(), 'Programming interface');
  // the pointer leaving the word does not hide what the focus shows (found in CI)
  await word.hover();
  await page.mouse.move(0, 0);
  await page.waitForTimeout(400);
  const state = () => page.evaluate(() => { const b = document.querySelector('.ewl-tip-bubble'); return JSON.stringify({ focus: document.activeElement?.className, hasFocus: document.hasFocus(), hidden: b?.hidden, dismissed: b?.dataset.dismissed, visible: b && getComputedStyle(b).display, fv: document.querySelector('.ewl-tip-button')?.matches(':focus-visible') }); });
  assert.ok(await tip.isVisible(), `stays while the word has the focus: ${await state()}`);
  assert.equal(await word.evaluate((b) => document.getElementById(b.getAttribute('aria-describedby'))?.textContent), 'Programming interface');
  await page.keyboard.press('Escape');
  await tip.waitFor({ state: 'hidden' });
  await page.locator('h1').first().focus();
  await word.hover();
  await tip.waitFor();
  await tip.hover(); // the pointer can move onto it (WCAG 1.4.13)
  await page.waitForTimeout(300);
  assert.ok(await tip.isVisible(), 'stays while the pointer is on it');
  await a11y('blocks B, part 1');
  // reduced motion: the counter shows the number at once, nothing moves
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.reload();
  await idle();
  await page.locator('.ewl-counter').scrollIntoViewIfNeeded();
  assert.equal(await page.locator('.ewl-counter-shown').count(), 0, 'no moving copy');
  assert.match(await page.locator('.ewl-counter-value').textContent(), /1[.,]234 \+/);
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  // the phone: the horizontal timeline goes top to bottom, nothing scrolls sideways
  const size = page.viewportSize();
  await page.setViewportSize({ width: 375, height: 800 });
  try {
    await page.reload();
    await idle();
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), 'no sideways scrolling');
    assert.equal(await page.locator('.ewl-timeline--horizontal').evaluate((x) => getComputedStyle(x).display), 'block');
    await a11y('blocks B, part 1 (phone)');
  } finally {
    if (size) await page.setViewportSize(size);
  }
});

test('blocks B, part 2: quote, logo bar with a picture of the media library, tag cloud, changes of a page, contributors', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `People ${run}` } })).id;
  const md = (source) => ({ format: 'markdown', source });
  const a = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Tagged ${run}`, body: md('x'), tags: [`walrus${run}`, 'common'] });
  await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Tagged two ${run}`, body: md('y'), tags: [`walrus${run}`] });
  await call('PUT', `/api/v1/elements/${a.id}`, { lang: 'en', title: `Tagged ${run}`, base_rev: 1, comment: 'second try', body: md('x2') });
  const logo = await page.evaluate(async ([c, n]) => {
    const cv = document.createElement('canvas'); cv.width = 200; cv.height = 60;
    const x = cv.getContext('2d'); x.fillStyle = '#204080'; x.fillRect(0, 0, 200, 60);
    const blob = await new Promise((r) => cv.toBlob(r, 'image/png'));
    const fd = new FormData();
    fd.append('meta', JSON.stringify({ category_id: c, title: n }));
    fd.append('file', new File([blob], n, { type: 'image/png' }));
    const r = await __e2eFetch('/api/v1/media', { method: 'POST', body: fd, headers: { 'X-Requested-With': 'ewiki' } });
    return (await r.json()).id;
  }, [cat, `logo-${run}.png`]);
  const src = [
    ':::testimonial{name="Mira Example" role="Team lead"}',
    'New colleagues find their way in a few days.',
    ':::',
    '',
    ':::logos{label="Our partners" grey=true}',
    `[![Acme](/api/v1/media/${logo}/view)](https://acme.example)`,
    ':::',
    '',
    `::tagcloud{category=${cat}}`,
    '',
    `::pagechanges{page=${a.id}}`,
    '',
    `::contributors{page=${a.id}}`,
    '',
  ].join('\n');
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `People page ${run}`, body: md(src) });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  // the quote with the name of the person
  await page.locator('figure.ewl-quote figcaption', { hasText: 'Mira Example' }).waitFor();
  // logos: a named list; the logo is a link named by its text alternative
  const partners = page.getByRole('list', { name: 'Our partners' });
  await partners.getByRole('link', { name: 'Acme' }).waitFor();
  // the tag cloud: the tags lead to their pages, the count is part of the name
  const cloud = page.getByRole('navigation', { name: 'Tags' });
  const walrus = cloud.getByRole('link', { name: new RegExp(`^#walrus${run} \\(2 pages\\)$`) });
  assert.match(await walrus.getAttribute('href'), new RegExp(`tags=walrus${run}`));
  // changes and contributors
  await page.locator('.ew-pagechanges-list li', { hasText: 'second try' }).waitFor();
  assert.equal(await page.locator('.ew-pagechanges a', { hasText: /whole history|ganze verlauf/i }).getAttribute('href'), `/e/${a.id}/history`);
  assert.ok(await page.locator('.ew-contributors li').count() >= 1);
  await a11y('blocks B, part 2');
  await walrus.click();
  await page.waitForURL(/\/search\?/);
  await page.getByRole('link', { name: `Tagged two ${run}` }).waitFor();
  // the phone: nothing scrolls sideways
  await page.goto(`${BASE}/e/${el.id}`);
  const size = page.viewportSize();
  await page.setViewportSize({ width: 375, height: 800 });
  try {
    await idle();
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), 'no sideways scrolling');
    await a11y('blocks B, part 2 (phone)');
  } finally {
    if (size) await page.setViewportSize(size);
  }
});

test('a jump inside the page (#name) keeps the page as it is: no new drawing, tabs and closed sections open', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Jumps ${run}` } })).id;
  const src = [
    ':::tabs',
    '### First',
    '',
    'First tab',
    '',
    '***',
    '',
    '### Second',
    '',
    'Second tab',
    ':::',
    '',
    '[To the second tab](#ewl-tab-1-2) · [To the hidden part](#deep-part) · [To the end](#the-end)',
    '',
    ':::expand{title="More details"}',
    '::anchor{name=deep-part}',
    '',
    'The hidden part',
    ':::',
    '',
    ...Array.from({ length: 60 }, (_, i) => `Line ${i + 1}\n`),
    '::anchor{name=the-end}',
    '',
    'The end of the page',
    '',
  ].join('\n');
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Jumps ${run}`, body: { format: 'markdown', source: src } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  await page.evaluate(() => { window.__ewMark = document.querySelector('.ewl-tabs'); });
  const same = () => page.evaluate(() => !!window.__ewMark?.isConnected);
  // a link to a tab selects it
  await page.getByRole('link', { name: 'To the second tab' }).click();
  await page.getByRole('tab', { name: 'Second', selected: true }).waitFor();
  assert.ok(await page.getByText('Second tab', { exact: true }).isVisible());
  // a link into a closed section opens it
  await page.getByRole('link', { name: 'To the hidden part' }).click();
  await page.getByText('The hidden part', { exact: true }).waitFor();
  assert.equal(await page.locator('details', { hasText: 'The hidden part' }).evaluate((d) => d.open), true);
  // a link down the page scrolls there; the focus stays where the link sent it, not on the title
  const link = page.getByRole('link', { name: 'To the end' });
  await link.focus();
  await page.keyboard.press('Enter');
  await page.waitForFunction(() => location.hash === '#the-end');
  await page.waitForFunction(() => document.getElementById('the-end').getBoundingClientRect().top < window.innerHeight);
  assert.notEqual(await page.evaluate(() => document.activeElement?.tagName), 'H1', 'the focus does not jump to the title');
  // back: the same page, still not drawn anew
  await page.goBack();
  await page.waitForFunction(() => location.hash === '#deep-part');
  assert.ok(await same(), 'the page was not drawn anew');
  // another page is still a new page
  await page.getByRole('link', { name: `Jumps ${run}` }).first().click();
  await page.waitForFunction(() => !window.__ewMark?.isConnected);
});

test('blocks C, part 1: price table, picture with hotspots, before and after, countdown', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Offers ${run}` } })).id;
  const pics = [];
  for (const [i, color] of [['a', '#204080'], ['b', '#c06020']].entries()) {
    pics.push(await page.evaluate(async ([c, n, col]) => {
      const cv = document.createElement('canvas'); cv.width = 400; cv.height = 200;
      const x = cv.getContext('2d'); x.fillStyle = col; x.fillRect(0, 0, 400, 200);
      const blob = await new Promise((r) => cv.toBlob(r, 'image/png'));
      const fd = new FormData();
      fd.append('meta', JSON.stringify({ category_id: c, title: n }));
      fd.append('file', new File([blob], n, { type: 'image/png' }));
      const r = await __e2eFetch('/api/v1/media', { method: 'POST', body: fd, headers: { 'X-Requested-With': 'ewiki' } });
      return (await r.json()).id;
    }, [cat, `offer-${i[1]}-${run}.png`, color]));
  }
  const src = [
    ':::pricing{featured=2 badge="Best choice"}',
    '### Starter',
    '',
    '**free**',
    '',
    '- One area',
    '',
    '***',
    '',
    '### Team',
    '',
    '**5 € per person**',
    '',
    '- All areas',
    ':::',
    '',
    `:::hotspots{image="/api/v1/media/${pics[0]}/view" alt="Plan of the office"}`,
    '- 20/30: The entrance',
    '- 80/70: The kitchen',
    ':::',
    '',
    `::compare{before="/api/v1/media/${pics[0]}/view" before_alt="Blue wall" after="/api/v1/media/${pics[1]}/view" after_alt="Orange wall" start=40}`,
    '',
    '::countdown{date=2099-12-31 time=23:00 label="Until the turn of the century" reached="Happy new century"}',
    '',
    '::countdown{date=2000-01-01 label="Long ago" reached="It is over"}',
    '',
  ].join('\n');
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Offers ${run}`, body: { format: 'markdown', source: src } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  // price table: the highlighted plan says so in words
  const team = page.locator('.ewl-plan--featured');
  assert.equal(await team.locator('.ewl-plan-badge').textContent(), 'Best choice');
  await team.getByRole('heading', { name: 'Team' }).waitFor();
  // hotspots: a point is a link to its text below the picture
  const point = page.getByRole('link', { name: /^(point|punkt) 2$/i });
  await point.focus();
  await page.keyboard.press('Enter');
  await page.waitForFunction(() => location.hash.startsWith('#ewl-hs-'));
  assert.equal(await page.evaluate(() => document.querySelector(':target')?.textContent), 'The kitchen');
  // before and after: a slider with the keyboard
  const slider = page.getByRole('slider', { name: /^(border between|grenze zwischen) before and after$/i });
  assert.equal(await slider.inputValue(), '40');
  assert.match(await slider.getAttribute('aria-valuetext'), /^60 % After$/);
  await slider.focus();
  await page.keyboard.press('ArrowRight');
  await page.keyboard.press('ArrowRight');
  assert.equal(await slider.inputValue(), '42');
  assert.equal(await page.locator('.ewl-compare').evaluate((x) => x.style.getPropertyValue('--ewl-compare')), '42%');
  assert.equal(await page.getByRole('img', { name: 'Orange wall' }).count(), 1);
  // countdown: the time left, the date stays; reached: the text for afterwards
  const cd = page.locator('.ewl-countdown').first();
  await cd.locator('.ewl-countdown-unit', { hasText: /^(days|tage)$/i }).waitFor();
  assert.match(await cd.locator('time').getAttribute('datetime'), /^2099-12-31T23:00:00/);
  await cd.getByRole('button', { name: /^(pause|anhalten)$/i }).click();
  assert.equal(await cd.getByRole('button', { name: /^(play|abspielen)$/i }).getAttribute('aria-pressed'), 'true');
  const past = page.locator('.ewl-countdown').nth(1);
  await past.getByText('It is over').waitFor();
  assert.equal(await past.getByRole('button').count(), 0, 'no pause button once reached');
  await a11y('blocks C, part 1');
  // the phone: nothing scrolls sideways
  const size = page.viewportSize();
  await page.setViewportSize({ width: 375, height: 800 });
  try {
    await page.reload();
    await idle();
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), 'no sideways scrolling');
    await a11y('blocks C, part 1 (phone)');
  } finally {
    if (size) await page.setViewportSize(size);
  }
});

test('drawing: draw in a page with the button of the toolbar, the text alternative, the picture for readers, change it later', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Sketches ${run}` } })).id;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Sketch page ${run}`, body: { format: 'markdown', source: 'Intro' } });
  await page.goto(`${BASE}/e/${el.id}/edit`);
  await idle();
  // the drawing code is not loaded before anyone draws
  const loadedBefore = await page.evaluate(() => performance.getEntriesByType('resource').some((r) => r.name.includes('/assets/excalidraw/')));
  assert.equal(loadedBefore, false, 'the drawing code is loaded only when drawing');
  await page.locator('.ewe-prose p').first().click();
  await page.keyboard.press('End');
  await page.keyboard.press('Enter');
  const dlg = await insertBlock('drawing');
  await a11y('drawing block dialog');
  await dlg.getByRole('button', { name: /^(draw|zeichnen)$/i }).click();
  const draw = page.locator('dialog.ewdraw-dialog[open]');
  const surface = draw.getByRole('application', { name: /^(drawing surface|zeichenfläche)$/i });
  await surface.locator('canvas').first().waitFor();
  // a rectangle with the tool of the toolbar (key R), drawn with the mouse
  const box = await surface.boundingBox();
  // the focus starts in the first field; the tool keys work on the surface
  await page.mouse.click(box.x + 40, box.y + box.height - 120);
  await page.keyboard.press('r');
  await page.mouse.move(box.x + box.width / 2 - 80, box.y + box.height / 2 - 40);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width / 2 + 80, box.y + box.height / 2 + 40, { steps: 8 });
  await page.mouse.up();
  // Escape on the surface belongs to the drawing: the dialog stays open
  await page.keyboard.press('Escape');
  assert.equal(await draw.count(), 1, 'Escape on the surface does not close the dialog');
  // without a text alternative it is not saved
  await draw.getByRole('button', { name: /^(done|fertig)$/i }).click();
  await draw.getByRole('alert').filter({ hasText: /people who cannot see it|menschen, die sie nicht sehen/i }).waitFor();
  await draw.getByLabel(/^(text alternative|alternativtext)/i).fill('A box for the plan');
  await draw.getByLabel(/^(description|beschreibung)/i).fill('The first step of the plan');
  await draw.getByRole('button', { name: /^(done|fertig)$/i }).click();
  await draw.waitFor({ state: 'detached' });
  // the block shows the new drawing; it is an element of the category
  await dlg.getByRole('img', { name: 'A box for the plan' }).waitFor();
  assert.ok(await page.evaluate(() => [...document.querySelectorAll('link[rel=stylesheet]')].some((l) => l.href.includes('/assets/excalidraw/'))), 'the style of the drawing came from the wiki');
  await dlg.locator('button[type=submit]').click();
  await page.waitForSelector('.ewe-prose .ewe-macro[data-macro="drawing"]');
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  const fig = page.locator('figure.ewdraw');
  const img = fig.getByRole('img', { name: 'A box for the plan' });
  await img.waitFor();
  assert.match(await img.getAttribute('src'), /^data:image\/svg\+xml;base64,/);
  assert.ok(Number(await img.getAttribute('width')) > 100 && Number(await img.getAttribute('height')) > 50, 'the picture reserves its size');
  assert.equal(await fig.locator('figcaption').textContent(), 'The first step of the plan');
  await a11y('page with a drawing');
  // reading the page loads no drawing code
  await page.reload();
  await idle();
  assert.equal(await page.evaluate(() => performance.getEntriesByType('resource').some((r) => r.name.includes('/assets/excalidraw/'))), false);
  // changed later: a new version, the page shows it
  await page.goto(`${BASE}/e/${el.id}/edit`);
  await idle();
  await page.locator('.ewe-macro[data-macro="drawing"]').getByRole('button', { name: /^(edit block|baustein bearbeiten)/i }).click();
  const again = page.locator('dialog[open]').last();
  await again.getByRole('button', { name: /^(change drawing|zeichnung ändern)$/i }).click();
  const draw2 = page.locator('dialog.ewdraw-dialog[open]');
  await draw2.getByRole('application').locator('canvas').first().waitFor();
  assert.equal(await draw2.getByLabel(/^(text alternative|alternativtext)/i).inputValue(), 'A box for the plan');
  // closing with changes asks first; keep drawing
  const box2 = await draw2.getByRole('application').boundingBox();
  await page.keyboard.press('o');
  await page.mouse.move(box2.x + 60, box2.y + 60);
  await page.mouse.down();
  await page.mouse.move(box2.x + 140, box2.y + 120, { steps: 6 });
  await page.mouse.up();
  await draw2.getByLabel(/^(text alternative|alternativtext)/i).fill('A box and a circle');
  await draw2.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
  const ask = page.locator('dialog[open]').last();
  await ask.getByText(/changes will be lost|änderungen gehen verloren/i).waitFor();
  await ask.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
  await draw2.getByRole('button', { name: /^(done|fertig)$/i }).click();
  await draw2.waitFor({ state: 'detached' });
  await again.getByRole('img', { name: 'A box and a circle' }).waitFor();
  await again.locator('button[type=submit]').click();
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  await page.locator('figure.ewdraw').getByRole('img', { name: 'A box and a circle' }).waitFor();
});

test('drawing together: two editors draw on the same drawing, the list of people, saving tells the other', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Board ${run}` } })).id;
  const svg = readFileSync(join(import.meta.dirname, '../../plugins/content_drawing/testdata/excalidraw.svg'), 'utf8');
  const scene = { type: 'excalidraw', version: 2, elements: [{ id: 'start', type: 'rectangle', x: 0, y: 0, width: 120, height: 60, version: 3, versionNonce: 7, seed: 1, angle: 0,
    strokeColor: '#1e1e1e', backgroundColor: 'transparent', fillStyle: 'solid', strokeWidth: 2, strokeStyle: 'solid', roughness: 1, opacity: 100, groupIds: [],
    frameId: null, roundness: null, isDeleted: false, boundElements: null, updated: 1, link: null, locked: false }], appState: { viewBackgroundColor: '#ffffff' } };
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.drawing', title: `Board ${run}`, lang: 'en', body: { alt: 'A box', scene, svg } });
  const shapes = async () => (await call('GET', `/api/v1/elements/${el.id}?edit=1`)).body.scene.elements;
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`second editor: ${e.message}`));
  const open = async (p) => {
    await p.goto(`${BASE}/e/${el.id}/edit`);
    await p.getByRole('button', { name: /^(change drawing|zeichnung ändern)$/i }).click();
    const d = p.locator('dialog.ewdraw-dialog[open]');
    await d.getByRole('application').locator('canvas').first().waitFor();
    return d;
  };
  try {
    await p2.goto(BASE + '/app/login');
    await p2.getByLabel(/user ?name|benutzername/i).fill(USER);
    await p2.getByLabel(/^(password|passwort)/i).fill(PASSWORD);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    const d1 = await open(page);
    await d1.getByRole('list', { name: /^(drawing now|zeichnen gerade)$/i }).getByText(/nobody else|niemand sonst/i).waitFor();
    const d2 = await open(p2);
    // both see each other in the list (name with the shape of the pointer)
    await d1.getByRole('list', { name: /^(drawing now|zeichnen gerade)$/i }).getByRole('listitem').nth(1).waitFor();
    assert.equal(await d2.getByRole('list', { name: /^(drawing now|zeichnen gerade)$/i }).getByRole('listitem').count(), 2);
    await a11y('drawing together');
    // the first draws an ellipse; the second saves: the saved drawing has it
    const box = await d1.getByRole('application').boundingBox();
    await page.mouse.click(box.x + 40, box.y + box.height - 120);
    await page.keyboard.press('o');
    await page.mouse.move(box.x + box.width / 2 + 100, box.y + box.height / 2);
    await page.mouse.down();
    await page.mouse.move(box.x + box.width / 2 + 220, box.y + box.height / 2 + 80, { steps: 8 });
    await page.mouse.up();
    // the second hears that others changed the drawing (screen readers)
    await p2.waitForFunction(() => /others changed the drawing|andere haben die zeichnung geändert/i.test(document.getElementById('ew-live')?.textContent ?? ''), null, { timeout: 10000 });
    await d2.getByRole('button', { name: /^(done|fertig)$/i }).click();
    await d2.waitFor({ state: 'detached' });
    await opens('e', () => p2.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), p2);
    assert.deepEqual((await shapes()).map((s) => s.type).sort(), ['ellipse', 'rectangle'], 'the shape of the other is in the saved drawing');
    // the first hears of the new version; its own save builds on it
    await page.locator('.ew-notice--info[role=status]').waitFor();
    await d1.getByRole('button', { name: /^(done|fertig)$/i }).click();
    await d1.waitFor({ state: 'detached' });
    await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
    assert.equal((await shapes()).length, 2);
  } finally {
    await ctx2.close();
  }
});

test('blocks B, part 3: person card, changing words, ticker, slider; pause buttons and reduced motion', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Motion ${run}` } })).id;
  const src = [
    ':::personcard{name="Mira Example" role="Support" email="mira@example.com" phone="+43 1 234"}',
    'Answers questions about the wiki.',
    ':::',
    '',
    '::rotating{before="We build" words="wikis|sites|tools" after="together"}',
    '',
    ':::ticker{label="News"}',
    '- First news',
    '- Second news',
    ':::',
    '',
    ':::slider{label="Steps" auto=true}',
    'Step one',
    '***',
    'Step two',
    '***',
    'Step three',
    ':::',
    '',
  ].join('\n');
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Motion ${run}`, body: { format: 'markdown', source: src } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  // person card
  await page.getByRole('link', { name: 'mira@example.com' }).waitFor();
  assert.equal(await page.getByRole('link', { name: '+43 1 234' }).getAttribute('href'), 'tel:+431234');
  // changing words: the heading keeps all words for screen readers; one shows; pause stops it
  const rot = page.locator('.ewl-rot');
  assert.equal(await page.getByRole('heading', { name: 'We build wikis, sites, tools together' }).count(), 1);
  const shown = () => rot.locator('.ewl-rot-word.is-active').textContent();
  const first = await shown();
  await page.mouse.move(0, 0);
  await page.waitForFunction((f) => document.querySelector('.ewl-rot-word.is-active')?.textContent !== f, first, { timeout: 6000 });
  const pause = rot.getByRole('button', { name: /^(pause|anhalten)$/i });
  await pause.click();
  assert.equal(await rot.getByRole('button', { name: /^(play|abspielen)$/i }).getAttribute('aria-pressed'), 'true');
  await page.mouse.move(0, 0);
  const now = await shown();
  await page.waitForTimeout(3000);
  assert.equal(await shown(), now, 'paused');
  // ticker: the list is there once for screen readers; it runs and can be paused
  const ticker = page.getByRole('region', { name: 'News' });
  assert.equal(await ticker.getByRole('listitem').count(), 2, 'the copy is hidden from screen readers');
  await ticker.getByRole('button', { name: /^(pause|anhalten)$/i }).click();
  assert.equal(await ticker.evaluate((x) => getComputedStyle(x.querySelector('.ewl-ticker-track')).animationPlayState), 'paused');
  // slider: one part at a time, next and a button per part, it changes by itself until paused
  const slider = page.getByRole('region', { name: 'Steps' });
  await slider.getByRole('button', { name: /^(pause|anhalten)$/i }).click();
  assert.ok(await slider.getByText('Step one').isVisible());
  assert.ok(!(await slider.getByText('Step two').isVisible()));
  await slider.getByRole('button', { name: /^(next|weiter)/i }).click();
  assert.ok(await slider.getByText('Step two').isVisible());
  assert.equal(await slider.getByRole('button', { name: /^(part 2 of 3|teil 2 von 3)$/i }).getAttribute('aria-current'), 'true');
  await slider.getByRole('button', { name: /^(part 3 of 3|teil 3 von 3)$/i }).click();
  assert.ok(await slider.getByText('Step three').isVisible());
  assert.equal(await slider.locator('.ewl-slides').getAttribute('aria-live'), 'polite', 'announced while paused');
  await a11y('blocks B, part 3');
  // reduced motion: nothing moves, nothing changes by itself, everything readable
  await page.emulateMedia({ reducedMotion: 'reduce' });
  try {
    await page.reload();
    await idle();
    assert.equal(await page.locator('.ewl-rot--ready').count(), 0, 'all words stand');
    assert.ok(await page.locator('.ewl-rot-word', { hasText: 'wikis' }).isVisible() && await page.locator('.ewl-rot-word', { hasText: 'tools' }).isVisible());
    assert.equal(await page.locator('.ewl-ticker--run').count(), 0, 'the ticker stands');
    assert.equal(await page.getByRole('region', { name: 'Steps' }).getByRole('button', { name: /^(pause|anhalten)$/i }).count(), 0, 'no change by itself');
    await a11y('blocks B, part 3, reduced motion');
  } finally {
    await page.emulateMedia({ reducedMotion: 'no-preference' });
  }
  // the phone: nothing scrolls sideways
  const size = page.viewportSize();
  await page.setViewportSize({ width: 375, height: 800 });
  try {
    await page.reload();
    await idle();
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), 'no sideways scrolling');
  } finally {
    if (size) await page.setViewportSize(size);
  }
});

test('blocks B, part 4: a chart from a table, drawn by the server, with the table for everyone', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Charts ${run}` } })).id;
  const src = [
    ':::chart{title="Visits" type="line" unit="h"}',
    '| Month | Vienna | Graz |',
    '| --- | --- | --- |',
    '| Jan | 10 | 4,5 |',
    '| Feb | 12 | 6 |',
    '| Mar | 9 | 8 |',
    ':::',
    '',
    ':::chart{title="Shares" type="pie" table="open"}',
    '| Kind | Count |',
    '| --- | --- |',
    '| Pages | 3 |',
    '| Files | 1 |',
    ':::',
  ].join('\n');
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Chart ${run}`, body: { format: 'markdown', source: src } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const charts = page.locator('figure.ewl-chart');
  assert.equal(await charts.count(), 2);
  // one picture with a name for screen readers; the numbers stay as a table
  const svg = charts.first().locator('svg[role="img"]');
  assert.match(await svg.getAttribute('aria-label'), /^Visits\. (Line chart|Liniendiagramm)/);
  assert.equal(await charts.first().locator('polyline').count(), 2);
  assert.ok(await charts.first().locator('details table').isHidden(), 'the table is folded');
  await charts.first().locator('summary').click();
  assert.match(await charts.first().locator('details table').innerText(), /Graz[\s\S]*4[.,]5 h/);
  assert.ok(await charts.nth(1).locator('details table').isVisible(), 'open table');
  assert.equal(await charts.nth(1).locator('.ewl-chart-slice').count(), 2);
  assert.match(await charts.nth(1).locator('.ewl-chart-legend').innerText(), /Pages · 75/);
  assert.equal(await page.locator('.ew-macro-error').count(), 0);
  await a11y('charts');
});

test('blocks B, part 5: an external video loads only after consent, from an allowed service', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config.media ?? {};
  // the allowed service, answered here (the test runs without the internet)
  await page.route('https://video.example.com/**', (r) => r.fulfill({ status: 200, contentType: 'text/html', body: '<!doctype html><title>player</title><p>player</p>' }));
  try {
    // an administrator allows the service in the settings (Media)
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    const allow = page.getByLabel(/^(services allowed for external videos and embeds|erlaubte dienste für externe videos und einbettungen)/i);
    await allow.fill('https://video.example.com');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).first().click();
    await page.locator('.ew-toasts', { hasText: /saved|gespeichert/i }).waitFor();
    assert.deepEqual((await call('GET', '/api/v1/admin/settings')).config.media.embed_allow, ['https://video.example.com']);
    const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Embeds ${run}` } })).id;
    const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Embed ${run}`,
      body: { format: 'markdown', source: '::embed{address="https://video.example.com/v/1" title="Intro video" caption="Part 1"}' } });
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    const fig = page.locator('figure.ewl-embed');
    // first only the box: it names the service, nothing is loaded
    assert.equal(await fig.locator('iframe').count(), 0);
    assert.match(await fig.innerText(), /video\.example\.com/);
    await a11y('external video before consent');
    await fig.getByRole('checkbox', { name: /video\.example\.com/ }).check();
    await fig.getByRole('button', { name: /^(load content|inhalt laden)$/i }).click();
    const frame = fig.locator('iframe');
    await frame.waitFor();
    assert.equal(await frame.getAttribute('title'), 'Intro video');
    assert.equal(await frame.getAttribute('src'), 'https://video.example.com/v/1');
    assert.match(await frame.getAttribute('sandbox'), /allow-scripts/);
    assert.ok(!/allow-top-navigation/.test(await frame.getAttribute('sandbox')), 'no navigation of the page');
    await page.frameLocator('figure.ewl-embed iframe').getByText('player').waitFor();
    // remembered in this browser: the next visit loads it at once, and the consent can be taken back
    await page.reload();
    await idle();
    await frame.waitFor();
    await page.getByRole('button', { name: /video\.example\.com/ }).click();
    await page.getByRole('status').filter({ hasText: /video\.example\.com/ }).waitFor();
    await page.reload();
    await idle();
    await fig.getByRole('button', { name: /^(load content|inhalt laden)$/i }).waitFor();
    assert.equal(await fig.locator('iframe').count(), 0);
  } finally {
    await page.unroute('https://video.example.com/**');
    await call('PUT', '/api/v1/admin/settings', { media: { ...before, embed_allow: before.embed_allow ?? [] } });
  }
});

test('map: a place on OpenStreetMap, loaded only after consent, the place always in words', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config.media ?? {};
  // the map service, answered here (the test runs without the internet)
  await page.route('https://www.openstreetmap.org/**', (r) => r.fulfill({ status: 200, contentType: 'text/html', body: '<!doctype html><title>map</title><p>the map</p>' }));
  try {
    await call('PUT', '/api/v1/admin/settings', { media: { ...before, embed_allow: ['https://www.openstreetmap.org'] } });
    const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Maps ${run}` } })).id;
    const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Map ${run}`,
      body: { format: 'markdown', source: '::map{place="Main entrance, Example Street 1" lat=46.6167 lon=14.2653 zoom=17}' } });
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    const fig = page.locator('figure.ewl-map');
    // the place stands in words; nothing of the service is loaded yet
    await fig.locator('figcaption').getByText('Main entrance, Example Street 1').waitFor();
    assert.equal(await fig.locator('iframe').count(), 0);
    assert.match(await fig.innerText(), /www\.openstreetmap\.org/);
    assert.match(await fig.getByRole('link').getAttribute('href'), /^https:\/\/www\.openstreetmap\.org\/\?mlat=46\.616700&mlon=14\.265300#map=17\//);
    await a11y('map before consent');
    await fig.getByRole('button', { name: /^(load content|inhalt laden)$/i }).click();
    const frame = fig.locator('iframe');
    await frame.waitFor();
    assert.equal(await frame.getAttribute('title'), 'Map: Main entrance, Example Street 1');
    assert.match(await frame.getAttribute('src'), /^https:\/\/www\.openstreetmap\.org\/export\/embed\.html\?bbox=[0-9.,-]+&layer=mapnik&marker=46\.616700%2C14\.265300$/);
    await page.frameLocator('figure.ewl-map iframe').getByText('the map').waitFor();
    await fig.locator('figcaption').getByText('Main entrance, Example Street 1').waitFor();
    await a11y('map loaded');
  } finally {
    await page.unroute('https://www.openstreetmap.org/**');
    await call('PUT', '/api/v1/admin/settings', { media: { ...before, embed_allow: before.embed_allow ?? [] } });
  }
});

test('newsletter sign-up (external): the browser sends the address straight to an allowed provider', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config.media ?? {};
  // the allowed provider, answered here (the test runs without the internet)
  let sent = null;
  await page.route('https://news.example.com/**', async (r) => {
    sent = { method: r.request().method(), body: r.request().postData() ?? '' };
    await r.fulfill({ status: 200, contentType: 'text/html', body: '<!doctype html><html lang="en"><title>Thanks</title><p>Thanks for subscribing</p></html>' });
  });
  try {
    // an administrator allows the provider in the settings (Media)
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    await page.getByLabel(/^(services allowed for newsletter sign-ups|erlaubte dienste für newsletter-anmeldungen)/i).fill('https://news.example.com');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).first().click();
    await page.locator('.ew-toasts', { hasText: /saved|gespeichert/i }).waitFor();
    assert.deepEqual((await call('GET', '/api/v1/admin/settings')).config.media.form_allow, ['https://news.example.com']);
    const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Newsletter ${run}` } })).id;
    const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Newsletter ${run}`,
      body: { format: 'markdown', source: ':::newsletter-signup-external{address="https://news.example.com/subscribe" title="Our newsletter" hidden="list=7" name_field="FNAME" privacy="https://news.example.com/privacy"}\nOnce a month.\n:::\n' } });
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    const box = page.getByRole('region', { name: 'Our newsletter' });
    // it says where the address goes before it goes there
    const email = box.getByRole('textbox', { name: /^(e-mail address|e-mail-adresse)$/i });
    assert.match(await email.getAttribute('aria-describedby').then((id) => page.locator(`#${id}`).innerText()), /news\.example\.com/);
    await a11y('newsletter sign-up');
    // the browser checks the address first
    await box.getByRole('button', { name: /^(subscribe|anmelden)$/i }).click();
    assert.equal(sent, null, 'nothing sent without an address');
    await box.getByRole('textbox', { name: /^name$/i }).fill('Anna Example');
    await email.fill('anna@example.com');
    await box.getByRole('button', { name: /^(subscribe|anmelden)$/i }).click();
    await page.getByText('Thanks for subscribing').waitFor();
    assert.equal(sent.method, 'POST');
    assert.deepEqual(Object.fromEntries(new URLSearchParams(sent.body)), { list: '7', FNAME: 'Anna Example', email: 'anna@example.com' });
  } finally {
    await page.unroute('https://news.example.com/**');
    // back to the wiki (the helpers call the API from the page)
    await page.goto(`${BASE}/`);
    await call('PUT', '/api/v1/admin/settings', { media: { ...before, form_allow: before.form_allow ?? [] } });
  }
});

test('images of other servers: a note with a link until the administration allows the server', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config.media ?? {};
  // the other server, answered here (the test runs without the internet)
  let asked = 0;
  await page.route('https://img.example.com/**', async (r) => {
    asked++;
    await r.fulfill({ status: 200, contentType: 'image/png', body: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==', 'base64') });
  });
  try {
    const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Pictures ${run}` } })).id;
    const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Pictures ${run}`, lang: 'en',
      body: { format: 'markdown', source: 'Our team: ![The team](https://img.example.com/team.png)\n' } });
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    // not allowed: a note with a link, and the browser never asked the server
    const note = page.locator('.ew-ext-img');
    await note.waitFor();
    assert.match(await note.innerText(), /The team/);
    assert.equal(await note.getByRole('link').getAttribute('href'), 'https://img.example.com/team.png');
    assert.equal(await page.locator('img[src^="https://img.example.com"]').count(), 0);
    assert.equal(asked, 0, 'the other server was asked before it was allowed');
    await a11y('note for an image of another server');
    // an administrator allows the server in the settings (Media)
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    await page.getByLabel(/^(servers allowed for images in content|erlaubte server für bilder in inhalten)/i).fill('https://img.example.com');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).first().click();
    await page.locator('.ew-toasts', { hasText: /saved|gespeichert/i }).waitFor();
    assert.deepEqual((await call('GET', '/api/v1/admin/settings')).config.media.image_allow, ['https://img.example.com']);
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    const img = page.getByRole('img', { name: 'The team' });
    await img.waitFor();
    await page.waitForFunction(() => [...document.images].some((i) => i.src.startsWith('https://img.example.com') && i.complete && i.naturalWidth > 0));
    assert.equal(await page.locator('.ew-ext-img').count(), 0);
  } finally {
    await page.unroute('https://img.example.com/**');
    await page.goto(`${BASE}/`);
    await call('PUT', '/api/v1/admin/settings', { media: { ...before, image_allow: before.image_allow ?? [], image_allow_all: false } });
  }
});

test('blocks B, part 6: the sign-in box leads guests to the sign-in page and back, and signs out', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Members ${run}` } })).id;
  await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'guest', permissions: 1 });
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Members ${run}`,
    body: { format: 'markdown', source: '::login{title="Members" text="Log in for more." member="Welcome back."}' } });
  const path = `/e/${el.id}`;
  // signed in: the name, the dashboard, Log out
  await page.goto(BASE + path);
  await idle();
  const box = page.getByRole('region', { name: 'Members' });
  await box.getByText(/^(signed in as|angemeldet als) /i).waitFor();
  await box.getByText('Welcome back.').waitFor();
  assert.equal(await box.getByText('Log in for more.').count(), 0, 'no guest text for members');
  assert.equal(await box.getByRole('link', { name: /^(my dashboard|mein dashboard)$/i }).getAttribute('href'), '/app/dashboard');
  await box.getByRole('button', { name: /^(log out|abmelden)$/i }).waitFor();
  await a11y('sign-in box, signed in');
  // a guest: through the box to the sign-in page and back to this page; then Log out there
  const guest = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  try {
    const g = await guest.newPage();
    await g.goto(BASE + path);
    const gbox = g.getByRole('region', { name: 'Members' });
    await gbox.getByText('Log in for more.').waitFor();
    await gbox.locator('a[href^="/app/login?next="]').waitFor(); // the script gave the way back
    const link = gbox.getByRole('link', { name: /^(log in|anmelden)$/i });
    const here = new URL(g.url()).pathname; // the address of the page (with its name)
    assert.equal(await link.getAttribute('href'), `/app/login?next=${encodeURIComponent(here)}`);
    assert.equal(await gbox.locator('input').count(), 0, 'the box takes no password itself');
    await link.click();
    await g.locator('input[name=username]').fill(USER);
    await g.locator('input[type=password]').fill(PASSWORD);
    await g.keyboard.press('Enter');
    await g.waitForURL((u) => u.pathname === here);
    await gbox.getByRole('button', { name: /^(log out|abmelden)$/i }).click();
    await g.waitForURL((u) => u.pathname === '/');
    await g.goto(BASE + path);
    await gbox.getByRole('link', { name: /^(log in|anmelden)$/i }).waitFor();
  } finally {
    await guest.close();
  }
  // the session of this test is still there
  assert.ok((await call('GET', '/api/v1/auth/me')).user?.id, 'own session kept');
});

test('web application firewall: shipped off, switched on it blocks at once, log only and back from the settings page', async () => {
  const before = (await call('GET', '/api/v1/admin/plugins')).installed.find((p) => p.id === 'core.waf');
  assert.ok(before && !before.enabled && before.default_off, 'shipped but off');
  await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'core.waf': {} } });
  await call('POST', '/api/v1/admin/plugins/core.waf/enable');
  const attack = () => page.evaluate(async () => (await __e2eFetch('/api/v1/elements?x=%3Cscript%3Ealert(document.cookie)%3C%2Fscript%3E')).status);
  const save = async (mode) => {
    await page.getByLabel(/^(mode|betrieb)/i).selectOption(mode);
    // wait for this save itself: the toast of the one before may still show
    const saved = page.waitForResponse((r) => r.request().method() === 'PUT' && r.url().includes('/api/v1/admin/settings'));
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);
    assert.equal((await call('GET', '/api/v1/x/core.waf/status')).mode, mode);
  };
  try {
    await page.goto(`${BASE}/app/admin/waf`);
    await idle();
    await page.getByRole('heading', { name: /^(web application firewall)$/i }).waitFor();
    // the default: blocking, shown as such
    await page.getByRole('status').filter({ hasText: /(blocking|sperrt)/i }).first().waitFor();
    assert.equal(await page.getByLabel(/^(mode|betrieb)/i).inputValue(), 'block');
    await a11y('web application firewall');
    assert.equal(await attack(), 403);
    // log only, when chosen: the attack passes
    await save('detect');
    assert.notEqual(await attack(), 403);
    await save('block');
    // an attack in the address is refused, the wiki's own pages still load
    assert.equal(await attack(), 403);
    await page.goto(`${BASE}/`);
    await idle();
  } finally {
    await call('POST', '/api/v1/admin/plugins/core.waf/disable');
    await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'core.waf': {} } });
  }
});

test('template designer, part 3: a warning for standard positions, widths by dragging, header while scrolling, side column, footer on the phone, printing', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config;
  const tpl = await call('POST', '/api/v1/x/core.template/templates', { names: { en: `Behaviour ${run}` }, copy_of: 'core.template/example-wiki' });
  const size = page.viewportSize();
  try {
    await page.goto(`${BASE}/app/admin/templates`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^(edit|bearbeiten): Behaviour ${run}$`, 'i') }).click();
    await page.getByRole('tab', { name: /^designer$/i }).click();
    await page.locator('.ewd-structure').waitFor();
    await page.getByText(/^(no problems|keine probleme)/i).first().waitFor();
    // removing a standard position: the designer names the building blocks standing there
    await page.getByRole('button', { name: /^tools \((area|bereich)\)$/i }).click();
    const positions = page.locator('.ewd-designer').getByLabel(/^(positions|positionen)$/i);
    await positions.fill('tool-x');
    await page.keyboard.press('Tab');
    const warning = page.getByRole('dialog');
    await warning.getByText(/\b(search|suche)\b/i).waitFor();
    await a11y('the warning for a standard position');
    await warning.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
    // cancelled: the position stays
    await page.waitForFunction((id) => document.getElementById(id)?.value === 'header-tools', await positions.getAttribute('id'));
    // the widths of a row: a slider for each block, here with the keyboard
    await page.getByRole('button', { name: /^(row 3 \(body\)|zeile 3 \(body\))$/i }).click();
    const slider = page.getByRole('slider', { name: /^(width of pages|breite von seiten)$/i });
    assert.equal(await slider.getAttribute('aria-valuenow'), '16');
    await slider.focus();
    await page.keyboard.press('ArrowRight');
    await page.keyboard.press('PageUp');
    await page.waitForFunction(() => document.querySelector('.ewd-widthbar-handle')?.getAttribute('aria-valuenow') === '21');
    // and with the mouse: dragging the edge to the right makes the block wider
    // (by about 3 rem: the bar shows the room of the row, so the content keeps enough)
    const box = await slider.boundingBox();
    const step = await page.locator('.ewd-widthbar').evaluate((x) => (x.clientWidth / 88) * 3);
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    await page.mouse.down();
    await page.mouse.move(box.x + box.width / 2 + step, box.y + box.height / 2, { steps: 5 });
    await page.mouse.up();
    await page.waitForFunction(() => Number(document.querySelector('.ewd-widthbar-handle')?.getAttribute('aria-valuenow')) > 21);
    const dragged = await page.locator('.ewd-widthbar-handle').getAttribute('aria-valuenow');
    await a11y('the widths of a row');
    // the side column: sticky and collapsible; the options of the header and of printing
    await page.getByRole('button', { name: /^(pages|seiten) \((area|bereich)\)$/i }).click();
    assert.equal(await page.getByLabel(/^(width \(rem\)|breite \(rem\))$/i).inputValue(), dragged);
    await page.getByLabel(/^(stays in view while scrolling|bleibt beim scrollen sichtbar)/i).check();
    await page.getByLabel(/^(can be hidden|lässt sich ausblenden)/i).check();
    await page.getByLabel(/^(the sticky header gets lower|der klebende kopf wird beim scrollen niedriger)/i).check();
    await page.getByLabel(/^(the sticky header goes away|der klebende kopf verschwindet)/i).check();
    await page.getByLabel(/^(print only the content|nur den inhalt drucken)$/i).check();
    await page.getByLabel(/^(boxed layout|gerahmtes layout)$/i).check();
    // a footer that folds on the phone needs a name for every area
    await page.getByRole('button', { name: /^(row 4 \(foot\)|zeile 4 \(foot\))$/i }).click();
    await page.getByLabel(/^(open and close on the phone|auf dem handy auf- und zuklappen)$/i).check();
    await page.locator('.ewd-problems').getByText(/needs a name for every area/).waitFor();
    await a11y('the designer with the behaviours');
    await page.getByLabel(/^(open and close on the phone|auf dem handy auf- und zuklappen)$/i).uncheck();
    await page.getByText(/^(no problems|keine probleme)/i).first().waitFor();
    // deleting an area that lies in a drawer on tablet and phone also takes
    // it out of these views (else the server refuses the design)
    await page.getByRole('button', { name: /^tools \((area|bereich)\)$/i }).click();
    await page.getByRole('button', { name: /^(delete area|bereich löschen)$/i }).click();
    await page.getByText(/^(no problems|keine probleme)/i).first().waitFor();
    const saved = page.waitForResponse((r) => r.url().endsWith(`/api/v1/x/core.template/templates/${tpl.key}`) && r.request().method() === 'PUT');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);
    // the footer folds on the phone: give it a name and something to show (the tools of the header)
    const cur = (await call('GET', `/api/v1/x/core.template/templates/${tpl.key}`)).template;
    const d = cur.design;
    assert.deepEqual([d.options.header_shrink, d.options.header_hide, d.options.print_plain, d.options.boxed], [true, true, true, true]);
    const side = d.rows.find((r) => r.id === 'body').blocks.find((b) => b.id === 'side');
    assert.deepEqual([side.width, side.sticky, side.collapsible], [Number(dragged), true, true]);
    const head = d.rows.find((r) => r.id === 'head');
    head.blocks = head.blocks.filter((b) => b.id !== 'tools');
    const foot = d.rows.find((r) => r.id === 'foot');
    foot.collapse_mobile = true;
    foot.blocks[0].label = { en: 'Tools', de: 'Werkzeuge' };
    foot.blocks[0].positions = ['header-tools'];
    await call('PUT', `/api/v1/x/core.template/templates/${tpl.key}`, { version: cur.version, design: d });
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before.ui, template: `core.template/${tpl.key}` } });
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`${BASE}/`);
    await idle();
    await page.evaluate(() => { document.querySelector('.ewd-main').style.minHeight = '4000px'; });
    // boxed: the page is a box of the content width in the middle
    const app = await page.locator('.ewd-app').evaluate((x) => { const r = x.getBoundingClientRect(); return { boxed: x.classList.contains('ewd-boxed'), max: getComputedStyle(x).maxWidth, left: r.left, right: innerWidth - r.right }; });
    assert.ok(app.boxed && app.max !== 'none' && Math.abs(app.left - app.right) < 2, JSON.stringify(app));
    // the side column stays in view and can be hidden; the browser keeps that
    const aside = page.locator('aside#ewd-side');
    assert.equal(await aside.evaluate((x) => getComputedStyle(x).position), 'sticky');
    const hide = page.getByRole('button', { name: /^(hide pages|seiten ausblenden)$/i });
    assert.equal(await hide.getAttribute('aria-expanded'), 'true');
    await hide.click();
    assert.ok(!(await aside.isVisible()));
    const show = page.getByRole('button', { name: /^(show pages|seiten einblenden)$/i });
    assert.equal(await show.getAttribute('aria-expanded'), 'false');
    await page.reload();
    await idle();
    assert.ok(!(await aside.isVisible()), 'still hidden after loading again');
    await show.click();
    await aside.waitFor();
    // the header: lower once scrolled, away while scrolling down, back when scrolling up or with the focus
    const header = page.locator('header.ewd-landmark');
    await page.evaluate(() => { document.querySelector('.ewd-main').style.minHeight = '4000px'; });
    // the focus must not be in the header (it never hides what has the focus)
    await page.evaluate(() => document.activeElement?.blur());
    await page.evaluate(() => window.scrollTo(0, 600));
    await page.waitForFunction(() => document.querySelector('header.ewd-landmark').classList.contains('ewd-shrunk') && document.querySelector('header.ewd-landmark').classList.contains('ewd-away'));
    await page.evaluate(() => window.scrollTo(0, 300));
    await page.waitForFunction(() => !document.querySelector('header.ewd-landmark').classList.contains('ewd-away'));
    await page.evaluate(() => window.scrollTo(0, 900));
    await page.waitForFunction(() => document.querySelector('header.ewd-landmark').classList.contains('ewd-away'));
    await header.locator('a').first().focus();
    await page.waitForFunction(() => !document.querySelector('header.ewd-landmark').classList.contains('ewd-away'));
    await page.evaluate(() => window.scrollTo(0, 0));
    await page.waitForFunction(() => !document.querySelector('header.ewd-landmark').classList.contains('ewd-shrunk'));
    await a11y('the wiki with a sticky side column (desktop)');
    // printing: only the content
    await page.emulateMedia({ media: 'print' });
    assert.ok(!(await header.isVisible()));
    assert.ok(!(await aside.isVisible()));
    assert.ok(await page.locator('main').isVisible());
    await page.emulateMedia({ media: 'screen' });
    // the phone: the footer folds, the side column neither sticks nor has its button
    await page.setViewportSize({ width: 375, height: 800 });
    await page.goto(`${BASE}/`);
    await idle();
    assert.ok(!(await page.getByRole('button', { name: /^(hide pages|seiten ausblenden)$/i }).isVisible()));
    const fold = page.getByRole('button', { name: /^(tools|werkzeuge)$/i });
    assert.equal(await fold.getAttribute('aria-expanded'), 'false');
    assert.ok(!(await page.locator('#ewd-footer-body').isVisible()));
    await fold.click();
    assert.equal(await fold.getAttribute('aria-expanded'), 'true');
    await page.locator('#ewd-footer-body').waitFor();
    await a11y('the wiki with a footer that folds (phone)');
  } finally {
    if (size) await page.setViewportSize(size);
    await page.emulateMedia({ media: 'screen' }).catch(() => {});
    await page.evaluate(() => { try { for (const k of Object.keys(localStorage)) if (k.startsWith('ewd-collapsed:')) localStorage.removeItem(k); } catch { /* nothing kept */ } }).catch(() => {});
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui });
    await call('DELETE', `/api/v1/x/core.template/templates/${tpl.key}`).catch(() => {});
  }
});

test('template designer, part 3c: own fonts, rights per template, trying a template only for oneself', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config;
  const tpl = await call('POST', '/api/v1/x/core.template/templates', { names: { en: `Fonts ${run}` }, copy_of: 'core.template/example-wiki' });
  let fontId = 0;
  try {
    // the fonts have their own tab
    await page.goto(`${BASE}/app/admin/templates?tab=fonts`);
    await idle();
    assert.equal(await page.getByRole('tab', { name: /^(own fonts|eigene schriften)$/i }).getAttribute('aria-selected'), 'true');
    // upload a font: license and confirmation needed
    const fonts = page.getByRole('region', { name: /^(own fonts|eigene schriften)$/i });
    // two files of a family in the usual formats; weight and style come from their names
    await fonts.getByLabel(/^(font files|schriftdateien)/i).setInputFiles(['caladea-bold.ttf', 'caladea-italic.woff'].map((f) => new URL(`./fixtures/${f}`, import.meta.url).pathname));
    const bold = fonts.getByRole('group', { name: 'caladea-bold.ttf' });
    const italic = fonts.getByRole('group', { name: 'caladea-italic.woff' });
    assert.equal(await bold.getByLabel(/^(weight|stärke)$/i).inputValue(), '700');
    assert.equal(await bold.getByLabel(/^(style|stil)$/i).inputValue(), 'normal');
    assert.equal(await italic.getByLabel(/^(weight|stärke)$/i).inputValue(), '400');
    assert.equal(await italic.getByLabel(/^(style|stil)$/i).inputValue(), 'italic');
    const name = fonts.getByLabel(/^(name in the designer|name im designer)$/i);
    assert.equal(await name.inputValue(), 'caladea', 'the name comes from the file');
    await name.fill(`Inter ${run}`);
    const logged = errors.length;
    const refused = page.waitForResponse((r) => r.url().endsWith('/api/v1/x/core.template/fonts') && r.request().method() === 'POST');
    await fonts.getByRole('button', { name: /^(upload a font|schrift hochladen)$/i }).click();
    assert.equal((await refused).status(), 400, 'without the confirmation');
    await page.locator('.ew-toast', { hasText: /confirm/i }).first().waitFor();
    // refused on purpose: the browser logs the answer 400
    errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 400/.test(e)));
    await fonts.getByLabel(/^(i confirm|ich bestätige)/i).check();
    await fonts.getByRole('button', { name: /^(upload a font|schrift hochladen)$/i }).click();
    await page.getByRole('region', { name: /^(own fonts|eigene schriften)$/i }).getByText(`Inter ${run}`).waitFor();
    fontId = (await call('GET', '/api/v1/x/core.template/fonts')).find((f) => f.name === `Inter ${run}`).id;
    // each file can be downloaded, unchanged
    const dl = page.getByRole('link', { name: new RegExp(`^(download 700 \\(truetype\\) of Inter ${run}|700 \\(truetype\\) von Inter ${run} herunterladen)$`, 'i') });
    const file = await page.evaluate(async (u) => { const r = await __e2eFetch(u); return [r.status, r.headers.get('content-type'), (await r.arrayBuffer()).byteLength]; }, await dl.getAttribute('href'));
    assert.deepEqual(file, [200, 'font/ttf', 84492]);
    await a11y('own fonts');
    // the designer offers it; the wiki loads it from itself
    await page.getByRole('tab', { name: /^(overview|übersicht)$/i }).click();
    await page.getByRole('button', { name: new RegExp(`^(edit|bearbeiten): Fonts ${run}$`, 'i') }).click();
    await page.getByRole('tab', { name: /^designer$/i }).click();
    await page.locator('.ewd-structure').waitFor();
    await page.locator('.ewd-designer').getByLabel(/^(font|schrift)$/i).selectOption({ label: `Inter ${run}` });
    const saved = page.waitForResponse((r) => r.url().endsWith(`/api/v1/x/core.template/templates/${tpl.key}`) && r.request().method() === 'PUT');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);
    assert.equal((await call('GET', `/api/v1/x/core.template/templates/${tpl.key}`)).template.design.tokens.font, `own-${fontId}`);
    // a used font cannot be removed: the list says where it is used instead
    await page.goto(`${BASE}/app/admin/templates?tab=fonts`);
    await idle();
    await page.getByRole('region', { name: /^(own fonts|eigene schriften)$/i }).getByText(new RegExp(`(used by|verwendet von) .*Fonts ${run}`)).waitFor();
    await page.getByRole('tab', { name: /^(overview|übersicht)$/i }).click();
    // rights: all signed-in people may change it (the administrator manages it anyway)
    await page.getByRole('button', { name: new RegExp(`^(rights|rechte): Fonts ${run}$`, 'i') }).click();
    const dlg = page.getByRole('dialog');
    const edit = dlg.getByRole('group', { name: /^(may change it|darf es ändern)$/i });
    await edit.getByRole('button', { name: /^(add person, group or role|person, gruppe oder rolle hinzufügen)$/i }).click();
    await edit.getByLabel(/^(applies to|gilt für)$/i).selectOption('authenticated');
    await a11y('the rights of a template');
    await dlg.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await dlg.waitFor({ state: 'detached' });
    const got = (await call('GET', `/api/v1/x/core.template/templates/${tpl.key}`)).template;
    assert.deepEqual([got.edit_subjects, got.manage_subjects, got.may], [[{ type: 'authenticated' }], [], { edit: true, manage: true }]);
    // only for me: the wiki with this template in this browser, a bar says so
    await page.goto(`${BASE}/app/admin/templates`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^(only for me|nur für mich): Fonts ${run}$`, 'i') }).click();
    await page.waitForURL(`${BASE}/`);
    await idle();
    const bar = page.getByRole('region', { name: /^(template only for you|template nur für sie)$/i });
    await bar.waitFor();
    assert.ok(await page.evaluate((k) => document.body.classList.contains(`ewd-${k}`), tpl.key), 'the tried template is shown');
    const loaded = await page.evaluate(async (id) => { await document.fonts.ready; return [...document.fonts].some((f) => f.family.includes(`ewd-own-${id}`) && f.status === 'loaded'); }, fontId);
    assert.ok(loaded, 'the own font is loaded from the wiki');
    await a11y('the wiki with a template tried only for oneself');
    // the site still has its template for everybody else
    assert.equal((await call('GET', '/api/v1/admin/settings')).config.ui.template, before.ui.template);
    await bar.getByRole('button', { name: /^(back to the template of the site|zurück zum template der website)$/i }).click();
    await page.waitForLoadState('load');
    await idle();
    assert.equal(await bar.count(), 0);
    assert.ok(!(await page.evaluate((k) => document.body.classList.contains(`ewd-${k}`), tpl.key)));
    // tried again, then used for everybody
    await page.goto(`${BASE}/app/admin/templates`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^(only for me|nur für mich): Fonts ${run}$`, 'i') }).click();
    await page.waitForURL(`${BASE}/`);
    await bar.waitFor();
    await bar.getByRole('button', { name: /^(use for everybody|für alle verwenden)$/i }).click();
    await page.waitForFunction(() => !document.querySelector('.ew-try-bar') && document.readyState === 'complete', null, { timeout: 10000 });
    assert.equal((await call('GET', '/api/v1/admin/settings')).config.ui.template, tpl.id);
    // no template uses the font any more: it can be removed
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui });
    await call('DELETE', `/api/v1/x/core.template/templates/${tpl.key}`);
    await call('DELETE', `/api/v1/x/core.template/templates/${tpl.key}?purge=1`);
    await page.goto(`${BASE}/app/admin/templates?tab=fonts`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^(delete|löschen): Inter ${run}$`, 'i') }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(delete|löschen)$/i }).click();
    await page.getByRole('region', { name: /^(own fonts|eigene schriften)$/i }).getByText(`Inter ${run}`).waitFor({ state: 'detached' });
    assert.ok(!(await call('GET', '/api/v1/x/core.template/fonts')).some((f) => f.id === fontId));
    fontId = 0;
  } finally {
    await page.evaluate(() => { try { for (const k of Object.keys(localStorage)) if (k.startsWith('ewiki:try-template:')) localStorage.removeItem(k); } catch { /* nothing kept */ } }).catch(() => {});
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui });
    await call('DELETE', `/api/v1/x/core.template/templates/${tpl.key}`).catch(() => {});
    await call('DELETE', `/api/v1/x/core.template/templates/${tpl.key}?purge=1`).catch(() => {});
    if (fontId) await call('DELETE', `/api/v1/x/core.template/fonts/${fontId}`).catch(() => {});
  }
});

test('templates of data: copy, check while typing, save, versions, use for the site, export, import, trash; desktop, tablet and phone without sideways scrolling, drawers, sticky header only when low enough', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config;
  const imports = [];
  let key = '';
  let drawerMenu = 0;
  try {
    await page.goto(`${BASE}/app/admin/templates`);
    await idle();
    await a11y('administration of templates');
    // copy the shipped wiki template: the text of its design opens
    const created = page.waitForResponse((r) => r.url().endsWith('/api/v1/x/core.template/templates') && r.request().method() === 'POST');
    await page.getByRole('button', { name: /^(duplicate|kopieren|duplizieren): wiki \((data|daten)\)$/i }).click();
    const tpl = await (await created).json();
    key = tpl.key;
    // the designer opens visually; the text view shows the same design
    await page.locator('.ewd-structure').waitFor();
    await page.getByRole('button', { name: /^(as text \(json\)|als text \(json\))$/i }).click();
    const text = page.getByLabel(/^(design \(text\)|design \(text\))$/i);
    await text.waitFor();
    await page.getByText(/^(no problems|keine probleme)/i).waitFor();
    // a color with too little contrast is shown at once, saving is refused
    const design = JSON.parse(await text.inputValue());
    design.tokens.text = '#bbbbbb';
    await text.fill(JSON.stringify(design, null, 2));
    await page.locator('.ewd-problems').getByText(/contrast/i).first().waitFor();
    await a11y('a template with problems');
    design.tokens.text = '#102040';
    design.tokens.primary = '#7a1f5c';
    await text.fill(JSON.stringify(design, null, 2));
    await page.getByText(/^(no problems|keine probleme)/i).waitFor();
    // the limits, as the server checks them
    await page.locator('.ewd-limits summary').click();
    await page.locator('.ewd-limits').getByText(/36 rem/).waitFor();
    const saved = page.waitForResponse((r) => r.url().endsWith(`/api/v1/x/core.template/templates/${key}`) && r.request().method() === 'PUT');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);
    // the versions: the saved one is current, the first can be taken back into the text
    await page.locator('.ewd-versions li', { hasText: /version 2/i }).getByText(/current|aktuell/i).waitFor();
    await page.getByRole('button', { name: /^(take into the text: version 1|in den text übernehmen: version 1)$/i }).click();
    assert.ok(!(await text.inputValue()).includes('#7a1f5c'), 'version 1 is in the text');
    // use it for the site (the page loads again); version 1 in the text is not saved, so leaving asks first
    await page.getByRole('tab', { name: /^designer \((changed|geändert)\)$/i }).waitFor();
    await page.getByRole('link', { name: /^(all templates|alle templates)$/i }).click();
    await page.locator('dialog[open]').getByRole('button', { name: /^(discard changes|änderungen verwerfen)$/i }).click();
    await page.getByRole('tab', { name: /^(overview|übersicht)$/i }).click();
    const reloaded = page.waitForEvent('load');
    await page.getByRole('button', { name: /^(use for the website|für die website verwenden): (copy of wiki \(data\)|kopie von wiki \(daten\))$/i }).click();
    // the copy has no placements: when the template before has some, the
    // wiki offers to take them over (not here)
    const offer = page.locator('dialog[open]');
    if (await Promise.race([reloaded.then(() => false), offer.waitFor().then(() => true)])) {
      await offer.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
    }
    await reloaded;
    await page.goto(`${BASE}/`);
    await idle();
    assert.ok(await page.evaluate((k) => document.body.classList.contains(`ewd-${k}`), String(key)), 'the template of data is used');
    assert.equal(await page.evaluate(() => getComputedStyle(document.body).getPropertyValue('--ew-primary').trim()), '#7a1f5c');
    await page.getByRole('banner').waitFor();
    // the footer is one landmark (empty here, so it takes no room)
    assert.equal(await page.locator('footer.ewd-landmark').count(), 1);
    await a11y('the wiki with a template of data (desktop)');
    const size = page.viewportSize();
    try {
      for (const [w, h, name] of [[800, 1000, 'tablet'], [375, 760, 'phone'], [320, 640, 'small phone']]) {
        await page.setViewportSize({ width: w, height: h });
        await page.goto(`${BASE}/`);
        await idle();
        const over = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
        assert.ok(over <= 0, `${name}: the page scrolls sideways by ${over} px`);
        // the side column is a drawer: closed, opened by its button, closed with Escape
        const btn = page.getByRole('button', { name: /^(▸ )?(pages|seiten)$/i });
        assert.equal(await btn.getAttribute('aria-expanded'), 'false');
        await btn.click();
        assert.equal(await btn.getAttribute('aria-expanded'), 'true');
        await page.getByRole('complementary', { name: /^(pages|seiten)$/i }).waitFor();
        await a11y(`the wiki with a template of data (${name}, drawer open)`);
        await page.getByRole('complementary', { name: /^(pages|seiten)$/i }).getByRole('link').first().focus();
        await page.keyboard.press('Escape');
        assert.equal(await btn.getAttribute('aria-expanded'), 'false');
        assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('aria-controls')), 'ewd-side', 'the focus returns to the button');
      }
      // a sticky header takes at most a quarter of the height of the window,
      // else it scrolls with the page (a phone held sideways, large text)
      const headerPosition = () => page.evaluate(() => getComputedStyle(document.querySelector('header.ewd-landmark')).position);
      await page.setViewportSize({ width: 1280, height: 800 });
      await page.goto(`${BASE}/`);
      await idle();
      assert.equal(await headerPosition(), 'sticky');
      await page.setViewportSize({ width: 900, height: 180 });
      await page.waitForFunction(() => getComputedStyle(document.querySelector('header.ewd-landmark')).position === 'static');
      await page.setViewportSize({ width: 1280, height: 800 });
      await page.waitForFunction(() => getComputedStyle(document.querySelector('header.ewd-landmark')).position === 'sticky');
      // a drawer open in a sticky header scrolls in itself: opened far down
      // the page, the header stays and the menu is in sight (the open menu
      // made the header too high before, it stopped sticking and the menu
      // was thousands of pixels above the window)
      {
        const c0 = (await call('GET', `/api/v1/x/core.template/templates/${key}`)).template;
        const d0 = structuredClone(c0.design);
        const head = d0.rows.find((r) => r.blocks.some((b) => b.id === 'menu'));
        const toolsId = head.blocks.find((b) => b.id !== 'menu' && b.kind !== 'logo' && b.id !== 'brand')?.id;
        head.mobile = { ...(head.mobile ?? {}), drawer: ['menu', ...(toolsId ? [toolsId] : [])] };
        d0.rows = d0.rows.filter((r) => r === head || r.role !== 'banner');
        await call('PUT', `/api/v1/x/core.template/templates/${key}`, { version: c0.version, design: d0 });
        // a menu of its own in the header (the test does not rely on the
        // menus of tests before it; an empty drawer has no button)
        drawerMenu = (await call('POST', '/api/v1/x/core.menu/menus', { name: `Drawer ${run}`, location: 'header-nav',
          items: Array.from({ length: 8 }, (_, i) => ({ label: { en: `Entry ${i + 1}`, de: `Eintrag ${i + 1}` }, type: 'url', url: '/' })) })).id;
        const long = await call('POST', '/api/v1/elements', { category_id: await m6Category(), type: 'core.html', title: `Long ${run}`,
          body: { format: 'markdown', source: Array.from({ length: 150 }, (_, i) => `Paragraph ${i} of a long page.`).join('\n\n') } });
        await page.setViewportSize({ width: 375, height: 760 });
        await page.goto(`${BASE}/e/${long.id}`);
        await idle();
        await page.evaluate(() => window.scrollTo(0, 3000));
        await page.waitForFunction(() => getComputedStyle(document.querySelector('header.ewd-landmark')).position === 'sticky');
        await page.locator('[aria-controls="ewd-menu"]').click();
        const box = await page.evaluate(() => {
          const r = document.getElementById('ewd-menu').getBoundingClientRect();
          return { top: r.top, bottom: r.bottom, h: innerHeight, pos: getComputedStyle(document.querySelector('header.ewd-landmark')).position, y: scrollY };
        });
        assert.equal(box.pos, 'sticky', 'the header stays sticky with the menu open');
        assert.ok(box.top >= 0 && box.bottom <= box.h + 1 && box.y > 1000, `the open menu is in the window: ${JSON.stringify(box)}`);
        // the last entry of the first level (entries of closed submenus stay hidden)
        const lastEntry = page.locator('#ewd-menu a:visible, #ewd-menu button:visible').last();
        await lastEntry.focus();
        const lb = await lastEntry.boundingBox();
        assert.ok(lb && lb.y >= 0 && lb.y + lb.height <= box.h + 1, `the last entry is reached in the drawer: ${JSON.stringify(lb)}`);
        await a11y('a menu open in a sticky header on a phone');
        await page.keyboard.press('Escape');
        await call('PUT', `/api/v1/x/core.template/templates/${key}`, { version: c0.version + 1, design: c0.design });
        await page.setViewportSize({ width: 1280, height: 800 });
      }
      // the menu as a button with a drawer also on the desktop ("burger")
      const cur = (await call('GET', `/api/v1/x/core.template/templates/${key}`)).template;
      const dd = cur.design;
      const row = dd.rows.find((r) => r.blocks.some((b) => b.id === 'menu'));
      row.desktop = { drawer: ['menu'] };
      await call('PUT', `/api/v1/x/core.template/templates/${key}`, { version: cur.version, design: dd });
      await page.goto(`${BASE}/`);
      await idle();
      const burger = page.getByRole('button', { name: /^(☰ )?(main navigation|hauptnavigation)$/i });
      await burger.waitFor();
      assert.equal(await burger.getAttribute('aria-expanded'), 'false');
      const shown = () => page.evaluate(() => getComputedStyle(document.getElementById('ewd-menu')).display !== 'none');
      assert.ok(!(await shown()), 'the menu waits behind its button');
      await burger.click();
      assert.equal(await burger.getAttribute('aria-expanded'), 'true');
      assert.ok(await shown(), 'the open menu is shown');
      await a11y('a menu in a drawer on the desktop');
      await burger.click();
      assert.equal(await burger.getAttribute('aria-expanded'), 'false');
      // a drawer with nothing in it has no button (the rule of the stylesheet
      // in a real browser; :has() inside :has() made it void before)
      await page.evaluate(() => { for (const p of document.querySelectorAll('#ewd-menu .ew-pos')) p.replaceChildren(); });
      assert.equal(await page.evaluate(() => getComputedStyle(document.querySelector('[aria-controls="ewd-menu"]')).display), 'none', 'no button for an empty drawer');
    } finally {
      if (size) await page.setViewportSize(size);
    }
    // export a template, import the file, to the trash, restore, delete for good
    await page.goto(`${BASE}/app/admin/templates`);
    await page.locator('.ew-admin-panel h1').waitFor();
    const download = page.waitForEvent('download');
    await page.getByRole('button', { name: /^(export|exportieren): (website modern \(data\)|website modern \(daten\))$/i }).click();
    const exported = readFileSync(await (await download).path(), 'utf8');
    assert.match(exported, /"format": "ewiki-template"/);
    // the import and the trash have their own tabs; the import opens the
    // designer of the new template, "All templates" leads back
    const tab = (name) => page.getByRole('tab', { name });
    const overviewTab = tab(/^(overview|übersicht)$/i);
    const trashTab = tab(/^(trash|papierkorb)$/i);
    await tab(/^(import|importieren)$/i).click();
    const imported = page.waitForResponse((r) => r.url().endsWith('/api/v1/x/core.template/templates/import') && r.request().method() === 'POST');
    await page.getByLabel(/^(template file \(json\)|template-datei \(json\))$/i).setInputFiles({ name: 'website.template.json', mimeType: 'application/json', buffer: Buffer.from(exported) });
    const importedKey = (await (await imported).json()).key;
    imports.push(importedKey);
    await page.locator('.ewd-structure').waitFor();
    assert.equal(await tab(/^designer$/i).getAttribute('aria-selected'), 'true');
    await page.getByRole('link', { name: /^(all templates|alle templates)$/i }).click();
    const del = page.getByRole('button', { name: /^(delete|löschen): (website modern \(data\)|website modern \(daten\))$/i });
    const restore = page.getByRole('button', { name: /^(restore|wiederherstellen): (website modern \(data\)|website modern \(daten\))$/i });
    await overviewTab.click();
    await del.click();
    await page.locator('dialog[open]').getByRole('button', { name: /^(delete|löschen)$/i }).click();
    await del.waitFor({ state: 'detached' });
    await trashTab.click();
    await restore.click();
    await restore.waitFor({ state: 'detached' });
    await overviewTab.click();
    await del.click();
    await page.locator('dialog[open]').getByRole('button', { name: /^(delete|löschen)$/i }).click();
    await del.waitFor({ state: 'detached' });
    await trashTab.click();
    await a11y('the trash of templates');
    const purged = page.waitForResponse((r) => r.url().includes(`/templates/${importedKey}?purge=1`));
    await page.getByRole('button', { name: /^(delete permanently|endgültig löschen): (website modern \(data\)|website modern \(daten\))$/i }).click();
    await page.locator('dialog[open]').getByRole('button', { name: /^(delete permanently|endgültig löschen)$/i }).click();
    assert.equal((await purged).status(), 204);
    await restore.waitFor({ state: 'detached' });
    imports.length = 0;
  } finally {
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui });
    if (drawerMenu) await call('DELETE', `/api/v1/x/core.menu/menus/${drawerMenu}`).catch(() => {});
    if (key) await call('DELETE', `/api/v1/x/core.template/templates/${key}`);
    for (const k of imports) {
      // to the trash first (it may be there already), then for good
      await call('DELETE', `/api/v1/x/core.template/templates/${k}`).catch(() => {});
      await call('DELETE', `/api/v1/x/core.template/templates/${k}?purge=1`).catch(() => {});
    }
  }
});

test('a hidden page: not listed for readers, marked for editors, reachable by its link', async () => {
  const cat = await m6Category();
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Quiet ${run}`, body: { format: 'html', source: '<p>quiet</p>' } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  await page.getByRole('button', { name: /^(properties|eigenschaften)$/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByRole('checkbox', { name: /^(hidden|unsichtbar)/i }).check();
  await a11y('element properties with hidden');
  await dlg.locator('button[type=submit]').click();
  await page.getByRole('note').filter({ hasText: /this page is hidden|diese seite ist unsichtbar/i }).waitFor();
  assert.equal((await call('GET', `/api/v1/elements/${el.id}`)).hidden, true);
  await page.goto(`${BASE}/c/${cat}`);
  await idle();
  // the editor sees it in the category, marked
  const item = page.locator('.ew-list li', { hasText: `Quiet ${run}` });
  await item.getByText(/^(hidden|unsichtbar)$/i).waitFor();
  // readers: not listed (checked through the API of the category)
  assert.ok((await call('GET', `/api/v1/categories/${cat}`)).elements.some((x) => x.id === el.id && x.hidden), 'listed for editors, marked');
  // leave the edit mode as it was for the next tests
  const off = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await off.getAttribute('aria-pressed')) === 'true') { await off.click(); await idle(); }
});

test('rights of a page: rules replace those of the category, taking them over, a rule, the note on the page', async () => {
  const cat = await m6Category();
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Guarded ${run}`, body: { format: 'html', source: '<p>guarded</p>' } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  const openRights = async () => {
    await page.getByRole('button', { name: /^(rights|rechte)$/i }).click();
    const d = page.getByRole('dialog', { name: /^(rights of|rechte von)/i });
    await d.getByRole('table').waitFor();
    return d;
  };
  const saveRights = async (d) => {
    await d.getByRole('button', { name: /^(save|speichern)$/i }).last().click();
    await page.locator('.ew-toast', { hasText: /^(saved|gespeichert)/i }).first().waitFor();
    await d.waitFor({ state: 'detached' });
  };
  let dlg = await openRights();
  // without rules of its own the rights of the category apply; they can be taken over
  await dlg.getByText(/the rights of the category apply|es gelten die rechte der kategorie/i).waitFor();
  await a11y('element rights');
  // the classification and the rules are saved together, with the button of the dialog
  await dlg.getByLabel(/^(classification of the page|einstufung der seite)/i).selectOption('1');
  await dlg.getByRole('tab', { name: /(changed|geändert)\)$/i }).waitFor();
  // closing with changes asks first; keep editing
  await page.keyboard.press('Escape');
  await page.getByRole('dialog').last().getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
  await saveRights(dlg);
  const acl = await call('GET', `/api/v1/elements/${el.id}/acl`);
  assert.equal(acl.classification, 1);
  assert.equal(acl.rules.length, 0);
  // take over the rights of the category: shown as taken over, given with Save
  dlg = await openRights();
  await dlg.getByRole('button', { name: /^(take over the rights of the category|rechte der kategorie übernehmen)$/i }).click();
  await dlg.getByText(/these rules replace|diese regeln ersetzen/i).waitFor();
  await dlg.getByRole('cell', { name: /^(taken over|übernommen)$/i }).first().waitFor();
  assert.equal((await call('GET', `/api/v1/elements/${el.id}/acl`)).rules.length, 0, 'nothing before saving');
  await saveRights(dlg);
  const taken = await call('GET', `/api/v1/elements/${el.id}/acl`);
  assert.ok(taken.rules.length >= 1, 'rules taken over');
  for (const x of taken.rules) await call('DELETE', `/api/v1/element-acl/${x.id}`);
  dlg = await openRights();
  // beside the rules the tab of the additional permissions: a page has none
  await dlg.getByRole('tab', { name: /^(additional permissions|zusätzliche rechte)$/i }).click();
  await dlg.getByText(/^(no additional permissions available|keine zusätzlichen rechte vorhanden)\.$/i).waitFor();
  await a11y('element rights: additional permissions');
  await dlg.getByRole('tab', { name: /^(additional permissions|zusätzliche rechte)$/i }).press('ArrowLeft');
  assert.equal(await dlg.getByRole('tab', { name: /^(permissions|rechte)$/i }).getAttribute('aria-selected'), 'true');
  // a rule for all signed-in people, view only
  await dlg.getByRole('button', { name: /^(add rule|regel hinzufügen)$/i }).click();
  const add = page.locator('dialog[open]').last();
  await add.getByLabel(/^(applies to|gilt für)/i).selectOption('authenticated');
  await a11y('element rights: add a rule');
  await add.locator('button[type=submit]').click();
  await dlg.getByRole('cell', { name: /^(new|neu)$/i }).waitFor();
  // change it before saving: also edit
  await dlg.getByRole('button', { name: /^(edit permissions of|rechte von .* bearbeiten)/i }).click();
  const ed = page.locator('dialog[open]').last();
  await ed.getByRole('checkbox', { name: /^(edit|bearbeiten)$/i }).check();
  await a11y('element rights: edit a rule');
  await ed.locator('button[type=submit]').click();
  await dlg.locator('table').getByText(/^(view, edit|ansehen, bearbeiten)$/i).waitFor();
  await saveRights(dlg);
  const after = await call('GET', `/api/v1/elements/${el.id}/acl`);
  assert.deepEqual(after.rules.map((x) => [x.subject_type, x.permissions]), [['authenticated', 3]]);
  // remove it: marked, kept again, removed and saved
  dlg = await openRights();
  await dlg.getByRole('button', { name: /^(remove rule for|regel für .* entfernen)/i }).click();
  await dlg.getByRole('cell', { name: /^(to be removed|wird entfernt)$/i }).waitFor();
  // Cancel drops it (after asking)
  await dlg.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
  await page.getByRole('dialog').last().getByRole('button', { name: /^(discard changes|änderungen verwerfen)$/i }).click();
  await dlg.waitFor({ state: 'detached' });
  assert.equal((await call('GET', `/api/v1/elements/${el.id}/acl`)).rules.length, 1, 'cancelled: the rule stays');
  dlg = await openRights();
  await dlg.getByRole('button', { name: /^(remove rule for|regel für .* entfernen)/i }).click();
  await saveRights(dlg);
  assert.equal((await call('GET', `/api/v1/elements/${el.id}/acl`)).rules.length, 0);
  await page.reload();
  await idle();
  // the central overview lists the rule on the page; the page notes its own rights
  await call('POST', `/api/v1/elements/${el.id}/acl`, { subject_type: 'authenticated', permissions: 1 });
  await page.reload();
  await idle();
  await page.getByRole('note').filter({ hasText: /this page has rights of its own|diese seite hat eigene rechte/i }).waitFor();
  await page.goto(`${BASE}/app/admin/permissions?subject_type=authenticated`);
  await page.locator('tr.ew-perm-element').filter({ hasText: `Guarded ${run}` }).waitFor();
  await a11y('permission overview with a page rule');
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const off = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await off.getAttribute('aria-pressed')) === 'true') { await off.click(); await idle(); }
});

test('FAQ: sections, questions, filter and quick add', async () => {
  const cat = await m6Category();
  const faqCat = await call('POST', '/api/v1/categories', { parent_id: cat, titles: { en: `Help ${run}` } });
  const faq = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.faq', title: `FAQ ${run}`,
    body: { category_id: faqCat.id, recursive: true, search: true, feed: true } });
  const sec = await call('POST', '/api/v1/categories', { via: faq.id, parent_id: faqCat.id, titles: { en: `Accounts ${run}` } });
  await call('POST', '/api/v1/elements', { via: faq.id, type: 'core.html', title: 'How do I reset my password?', category_id: sec.id, body: { format: 'markdown', source: 'Use the **reset** link.' } });
  await call('POST', '/api/v1/elements', { via: faq.id, category_id: faqCat.id, type: 'core.html', title: 'Who helps me?', body: { format: 'markdown', source: 'The help desk.' } });
  await page.goto(BASE + `/e/${faq.id}`);
  await idle();
  // on its own page the controls of the FAQ are blocks of the page
  await page.locator('.ew-pos--element-header .ewq-search').waitFor();
  await page.locator('.ew-pos--element-toolbar').getByRole('button', { name: /^(expand all|alle aufklappen)$/i }).waitFor();
  assert.equal(await page.locator('.ewq-toolbar').count(), 0, 'no toolbar of its own on the page of the FAQ');
  await a11y('faq');
  await page.getByRole('searchbox', { name: /search the faq|faq durchsuchen/i }).fill('password');
  await page.waitForFunction(() => /1/.test(document.querySelector('.ewq-status')?.textContent ?? ''));
  assert.ok(await page.getByText('Use the').isVisible(), 'matching answer opened');
  assert.equal(await page.locator('details.ewq-q:not([hidden])').count(), 1);
  await page.getByRole('searchbox', { name: /search the faq|faq durchsuchen/i }).fill('');
  await page.getByRole('button', { name: /^(new question|neue frage)$/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByLabel(/^(question|frage)/i).fill(`Quick ${run}?`);
  await dlg.getByLabel(/^(answer|antwort)/i).fill('Yes.');
  await a11y('faq question dialog');
  await dlg.locator('button[type=submit]').click();
  await page.locator(`summary:has-text("Quick ${run}?")`).waitFor();
  // edit mode: edit and delete a question directly in the FAQ
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  await page.locator('.ewq-edit').first().waitFor({ state: 'attached' });
  const quick = page.locator('details.ewq-q', { hasText: `Quick ${run}?` });
  await quick.evaluate((d) => { d.open = true; });
  await quick.getByRole('button', { name: /^(edit|bearbeiten):/i }).click();
  const ed = page.locator('dialog[open]');
  await ed.getByLabel(/^(question|frage)/i).fill(`Quicker ${run}?`);
  await a11y('faq edit question dialog');
  await ed.locator('button[type=submit]').click();
  await page.locator(`summary:has-text("Quicker ${run}?")`).waitFor();
  const quicker = page.locator('details.ewq-q', { hasText: `Quicker ${run}?` });
  // (the edited question is open again: its address is #q-ID)
  await quicker.locator('.ewq-edit').waitFor({ state: 'attached' });
  await quicker.evaluate((d) => { d.open = true; });
  await quicker.getByRole('button', { name: /^(delete|löschen):/i }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(delete|löschen)$/i }).click();
  await page.locator(`summary:has-text("Quicker ${run}?")`).waitFor({ state: 'detached' });
  // sections: rename and delete
  const section = page.locator('details.ewq-section', { hasText: `Accounts ${run}` });
  await section.locator(':scope > .ewq-section-body > .ewq-edit').waitFor({ state: 'attached' });
  await section.evaluate((d) => { d.open = true; });
  await section.getByRole('button', { name: /^(edit section|abschnitt bearbeiten):/i }).click();
  await page.locator('dialog[open] input[lang="en"]').fill(`Logins ${run}`);
  await page.locator('dialog[open] button[type=submit]').click();
  const renamed = page.locator('details.ewq-section', { hasText: `Logins ${run}` });
  await renamed.locator(':scope > .ewq-section-body > .ewq-edit').waitFor({ state: 'attached' });
  await renamed.evaluate((d) => { d.open = true; });
  await renamed.getByRole('button', { name: /^(delete section|abschnitt löschen):/i }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(delete|löschen)$/i }).click();
  await page.locator('details.ewq-section', { hasText: `Logins ${run}` }).waitFor({ state: 'detached' });
  await edit.click();
  await idle();
});

test('event calendar: views, details and registration', async () => {
  const cat = await m6Category();
  const cal = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.events', title: `Calendar ${run}`,
    body: { view: 'month', ical: true, categories: [{ label: 'Training', color: '#1f845a' }] } });
  const start = new Date();
  start.setDate(start.getDate() + 2);
  start.setHours(10, 0, 0, 0);
  await call('POST', `/api/v1/x/content.events/calendars/${cal.id}/events`, { title: `Workshop ${run}`, starts_at: start.toISOString(),
    ends_at: new Date(start.getTime() + 7200000).toISOString(), tz: 'Europe/Vienna', category: 'training', registration: true, capacity: 10, reminders: [1440], location: 'Room 1' });
  await call('POST', `/api/v1/x/content.events/calendars/${cal.id}/events`, { title: `Stand-up ${run}`, starts_at: start.toISOString(), tz: 'Europe/Vienna', rrule: 'FREQ=WEEKLY;COUNT=6' });
  await page.goto(BASE + `/e/${cal.id}`);
  await idle();
  await page.evaluate(() => sessionStorage.clear());
  await page.reload();
  await idle();
  await page.locator('.ewe-month').waitFor();
  await a11y('calendar month');
  await page.getByRole('button', { name: new RegExp(`Workshop ${run}`) }).first().click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByText('Room 1').waitFor();
  await a11y('event details');
  await dlg.getByRole('button', { name: /^(register|anmelden)$/i }).click();
  const reg = page.locator('dialog[open]').last();
  await reg.locator('button[type=submit]').click();
  await page.waitForFunction(() => !document.querySelector('dialog[open]'));
  await page.getByRole('button', { name: /^(week|woche)$/i }).click();
  await page.locator('.ewe-week').waitFor();
  await a11y('calendar week');
  await page.getByRole('button', { name: /^(list|liste)$/i }).click();
  await page.locator('.ewe-list').waitFor();
  assert.ok(await page.locator('.ewe-list .ew-badge--ok').count() >= 1, 'own registration shown');
  await a11y('calendar list');
  await page.getByRole('button', { name: /^(new event|neuer termin)$/i }).click();
  const form = page.locator('dialog[open]');
  await form.getByLabel(/^(title|titel)/i).fill(`New ${run}`);
  await form.getByLabel(/^(repeat|wiederholen)/i).selectOption('WEEKLY');
  await a11y('event form');
  await form.locator('button[type=submit]').click();
  await page.getByRole('button', { name: new RegExp(`New ${run}`) }).first().waitFor();

  const toastOn = (re) => page.locator('.ew-toast', { hasText: re }).first().waitFor();
  // closes the open dialogs one after the other, as a person would
  const closeAll = async () => {
    await idle();
    while (await page.locator('dialog[open]').count()) {
      // a dialog may close itself meanwhile (after reloading): then the next one
      await page.locator('dialog[open]').last().getByRole('button', { name: /^(close|schließen)$/i }).first().click({ timeout: 3000 }).catch(() => undefined);
    }
  };
  const details = async (title) => {
    await page.getByRole('button', { name: new RegExp(title) }).first().click();
    const d = page.locator('dialog[open]').last();
    await d.waitFor();
    return d;
  };
  // the event as a file for the own calendar
  let d = await details(`Workshop ${run}`);
  const ics = page.waitForEvent('download');
  await d.getByRole('link', { name: /^(add to my calendar \(\.ics\)|in meinen kalender \(\.ics\))$/i }).click();
  assert.match(readFileSync(await (await ics).path(), 'utf8'), /BEGIN:VCALENDAR[\s\S]*Workshop/);
  // participants: the own registration, removed by the manager
  await d.getByRole('button', { name: /^(participants|teilnehmende)$/i }).click();
  const parts = page.locator('dialog[open]').last();
  await parts.getByRole('button', { name: /^(remove|entfernen)/i }).first().click();
  await page.getByRole('dialog').last().getByRole('button', { name: /^(remove|entfernen)$/i }).click();
  await toastOn(/^(removed|abgemeldet)$/i);
  // registered again, seen in "my registrations", then cancelled
  await closeAll();
  d = await details(`Workshop ${run}`);
  await d.getByRole('button', { name: /^(register|anmelden)$/i }).click();
  await page.locator('dialog[open]').last().locator('button[type=submit]').click();
  await closeAll();
  await page.getByRole('button', { name: /^(my registrations|meine anmeldungen)$/i }).click();
  const mine = page.locator('dialog[open]').last();
  await mine.getByText(`Workshop ${run}`).first().waitFor();
  await a11y('my registrations');
  await mine.getByRole('button', { name: /^(close|schließen)$/i }).last().click();
  d = await details(`Workshop ${run}`);
  await d.getByRole('button', { name: /^(cancel registration|abmelden)$/i }).click();
  await toastOn(/^(cancelled|abgemeldet)$/i);
  // edit the event
  await closeAll();
  d = await details(`Workshop ${run}`);
  await d.getByRole('button', { name: /^(edit|bearbeiten)$/i }).click();
  const ef = page.locator('dialog[open]').last();
  await ef.getByLabel(/^(location|ort)/i).fill('Room 2');
  await ef.locator('button[type=submit]').click();
  await toastOn(/event saved|termin gespeichert/i);
  // one date of the series changed, then like the series again
  await closeAll();
  d = await details(`Stand-up ${run}`);
  await d.getByRole('button', { name: /^(edit this occurrence only|nur diesen termin bearbeiten)$/i }).click();
  const of = page.locator('dialog[open]').last();
  await of.getByLabel(/^(title|titel)/i).fill(`Stand-up moved ${run}`);
  await of.locator('button[type=submit]').click();
  await page.getByRole('button', { name: new RegExp(`Stand-up moved ${run}`) }).first().waitFor();
  d = await details(`Stand-up moved ${run}`);
  await d.getByRole('button', { name: /^(reset changes|änderung zurücksetzen)$/i }).click();
  await page.getByRole('dialog').last().getByRole('button', { name: /^(reset changes|änderung zurücksetzen)$/i }).click();
  await toastOn(/follows the series again|entspricht wieder der serie/i);
  // the subscription address of the calendar answers with the calendar
  await closeAll();
  await page.getByRole('button', { name: /^(subscribe|abonnieren)$/i }).click();
  const subDlg = page.locator('dialog[open]').last();
  const feed = await subDlg.getByLabel(/^(calendar address|adresse des kalenders)$/i).first().inputValue();
  assert.doesNotMatch(feed, /token=/);
  // a personal link for the calendar app: a key of its own, shown once
  await subDlg.getByRole('button', { name: /^(create a personal link|persönlichen link erzeugen)$/i }).click();
  const personal = await subDlg.locator('.ew-feed-personal').getByLabel(/^(calendar address|adresse des kalenders)$/i).inputValue();
  assert.match(personal, /token=ft_[0-9a-f]{96}/);
  assert.match(await subDlg.getByRole('link', { name: /personal link in the calendar app|persönlichen link in der kalender-app/i }).getAttribute('href'), /^webcal:.*token=ft_/);
  const personalIcs = await page.request.fetch(personal, { headers: { cookie: '' } });
  assert.match(await personalIcs.text(), /BEGIN:VCALENDAR[\s\S]*Workshop/);
  await a11y('calendar subscription with a personal link');
  await subDlg.getByRole('button', { name: /^(close|schließen)$/i }).last().click();
  for (const k of await call('GET', '/api/v1/me/feed-keys')) await call('DELETE', `/api/v1/me/feed-keys/${k.id}`);
  // opened in the browser, the address delivers the calendar as a file
  const sub = page.waitForEvent('download');
  await page.goto(feed).catch(() => undefined);
  assert.match(readFileSync(await (await sub).path(), 'utf8'), /BEGIN:VCALENDAR[\s\S]*Workshop/);
  // delete the event
  await page.goto(BASE + `/e/${cal.id}`);
  await idle();
  d = await details(`Workshop ${run}`);
  await d.getByRole('button', { name: /^(delete|löschen)$/i }).click();
  await page.getByRole('dialog').last().getByRole('button', { name: /^(delete|löschen)$/i }).click();
  await toastOn(/event deleted|termin gelöscht/i);
});

test('team page and business card', async () => {
  await page.goto(BASE + '/app/profile');
  await idle();
  await page.getByLabel(/^(job title|funktion)/i).fill('Wiki gardener');
  await page.locator('#ew-card button[type=submit]').click();
  await page.waitForTimeout(300);
  await a11y('profile with business card');
  const cat = await m6Category();
  const g = await call('POST', '/api/v1/admin/groups', { name: `Team ${run}` });
  const me = (await call('GET', '/api/v1/auth/me')).user;
  await call('PUT', `/api/v1/admin/users/${me.id}`, { groups: [...(me.groups ?? []), g.id] });
  const team = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.team', title: `Team ${run}`,
    body: { groups: [g.id], fields: ['photo', 'job_title', 'email'], layout: 'cards' } });
  await page.goto(BASE + `/e/${team.id}`);
  await idle();
  await page.getByText('Wiki gardener').waitFor();
  await a11y('team page');
  // contact details for guests: a choice in the editor (the administrator may)
  await page.goto(`${BASE}/e/${team.id}/edit`);
  await idle();
  const pub = page.getByLabel(/^(show the contact details to guests too|kontaktdaten auch gästen zeigen)$/i);
  assert.equal(await pub.isChecked(), false, 'not public at first');
  await pub.check();
  await a11y('team editor');
  assert.equal(await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen|save|speichern)$/i }).first().click()), team.id);
  const saved = await call('GET', `/api/v1/elements/${team.id}?edit=1`);
  assert.equal(saved.body?.public, true, 'saved as public');
});

test('people blocks: a profile card chosen by name and the people of a group', async () => {
  const g = await call('POST', '/api/v1/admin/groups', { name: `Crew ${run}` });
  const u = await call('POST', '/api/v1/admin/users', { username: `crew${run}`, password: 'Passw0rd!Passw0rd', display_name: `Crew Okapi ${run}`, email: `crew${run}@example.com`, groups: [g.id] });
  await call('PUT', `/api/v1/admin/users/${u.id}/profile`, { job_title: 'Deck officer' });
  await newPage('core.html', `People ${run}`);
  await page.locator('.ewe-prose').click();
  const dlg = await insertBlock('profilecard');
  const name = `Crew Okapi ${run}`;
  await pickPerson(dlg, name);
  await a11y('profile card dialog');
  await dlg.locator('button[type=submit]').click();
  await page.waitForSelector('.ewe-prose .ewe-macro[data-macro="profilecard"]');
  const dlg2 = await insertBlock('people');
  await dlg2.locator('select').filter({ has: page.locator(`option[value="${g.id}"]`) }).selectOption(String(g.id));
  await dlg2.locator('button[type=submit]').click();
  await page.waitForSelector('.ewe-prose .ewe-macro[data-macro="people"]');
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  await page.locator('.ewt--card').getByText('Deck officer').waitFor();
  await page.locator('.ew-macro--people').getByText(name).waitFor();
  await a11y('people blocks');
});

test('decisions: a decision in a page, the report of decisions and the data for reports in the administration', async () => {
  const person = `Decider Lynx ${run}`;
  await call('POST', '/api/v1/admin/users', { username: `decider${run}`, password: 'Passw0rd!Passw0rd', display_name: person, email: `decider${run}@example.com` });
  await newPage('core.html', `Decisions ${run}`);
  await page.locator('.ewe-prose').click();
  const title = `Choose okapi ${run}`;
  const dlg2 = await insertBlock('decisions');
  await dlg2.locator('button[type=submit]').click();
  await page.waitForSelector('.ewe-prose .ewe-macro[data-macro="decisions"]');
  const dlg = await insertBlock('decision');
  await dlg.getByLabel(/^(decision in short|entscheidung in kürze)/i).fill(title);
  await dlg.getByLabel(/^status/i).selectOption('decided');
  await dlg.getByLabel(/^(day|datum)/i).fill('2026-11-20');
  // the responsible person, chosen by name, and a text
  await pickPerson(dlg, person);
  await dlg.getByLabel(/^(responsible \(text|verantwortlich \(text)/i).fill('Board');
  await a11y('decision dialog');
  await dlg.locator('button[type=submit]').click();
  await page.waitForSelector('.ewe-prose .ewe-macro[data-macro="decision"]');
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  await page.locator('.ew-decision-title', { hasText: title }).waitFor();
  await page.locator('.ew-decisions tr', { hasText: title }).getByText(/^(decided|entschieden)$/i).waitFor();
  await page.locator('.ew-decision-meta', { hasText: `${person}, Board` }).waitFor();
  await page.locator('.ew-decisions tr', { hasText: title }).getByText(`${person}, Board`).waitFor();
  await a11y('decision and report');
  await page.goto(BASE + '/app/admin/data');
  await idle();
  await page.getByRole('button', { name: /^(show entries|einträge zeigen): (decisions|entscheidungen)$/i }).click();
  await page.locator('.ew-admin-panel table tr', { hasText: title }).getByText(person, { exact: true }).waitFor();
  await a11y('data for reports');
  await page.getByRole('button', { name: /^(build again|neu aufbauen): (decisions|entscheidungen)$/i }).click();
  await page.getByRole('button', { name: /^(show entries|einträge zeigen): (decisions|entscheidungen)$/i }).waitFor();
  // "my decisions": only those I am the responsible person of
  const me = (await call('GET', '/api/v1/auth/me')).user;
  const mine = await call('POST', '/api/v1/elements', { category_id: await m6Category(), type: 'core.html', title: `My decisions ${run}`,
    body: { format: 'markdown', source: `:::decision{title="Mine okapi ${run}" status=open person=${me.id}}\n:::\n\n::decisions{who=mine}\n` } });
  await page.goto(`${BASE}/e/${mine.id}`);
  const myReport = page.getByRole('region', { name: /^(my decisions|meine entscheidungen)$/i });
  await myReport.locator('tr', { hasText: `Mine okapi ${run}` }).waitFor();
  assert.equal(await myReport.locator('tr', { hasText: title }).count(), 0, 'decisions of others are not listed');
  await a11y('my decisions');
});

test('tasks in pages: the report ticks a task (the page is saved), My tasks lists the own open tasks', async () => {
  const me = (await call('GET', '/api/v1/auth/me')).user;
  const src = `- [ ] Check okapi ${run} @${me.username} :date{value=2026-01-05}\n- [ ] Feed lynx ${run} @${me.username}\n- [ ] Nobody's walrus ${run}\n\n::tasks{}\n`;
  const pg = await call('POST', '/api/v1/elements', { category_id: await m6Category(), type: 'core.html', title: `Tasks ${run}`, body: { format: 'markdown', source: src } });
  await page.goto(`${BASE}/e/${pg.id}`);
  await idle();
  const report = page.getByRole('region', { name: /^(tasks|aufgaben)$/i });
  const row = report.locator('tr', { hasText: `Check okapi ${run}` });
  await row.getByText(/^(overdue|überfällig)$/i).waitFor();
  assert.equal(await report.locator('tr', { hasText: `Nobody's walrus ${run}` }).count(), 0, 'a task without a person or a date is no task of the report');
  await a11y('report of tasks');
  // ticking saves the page: only this checkbox changes
  const box = row.getByRole('checkbox', { name: new RegExp(`^(done|erledigt): check okapi ${run}`, 'i') });
  const saved = page.waitForResponse((r) => /\/api\/v1\/x\/core\.html\/tasks\/\d+\/1$/.test(r.url()));
  await box.check();
  assert.equal((await saved).status(), 200);
  await report.getByRole('status').getByText(/^(task done|aufgabe erledigt)/i).waitFor();
  const after = await call('GET', `/api/v1/elements/${pg.id}?edit=1`);
  assert.equal(after.body.source, src.replace('- [ ] Check okapi', '- [x] Check okapi'));
  // the second task of the same page ticks from the new version
  const saved2 = page.waitForResponse((r) => /\/api\/v1\/x\/core\.html\/tasks\/\d+\/2$/.test(r.url()));
  await report.locator('tr', { hasText: `Feed lynx ${run}` }).getByRole('checkbox').check();
  assert.equal((await saved2).status(), 200);
  const saved3 = page.waitForResponse((r) => /\/api\/v1\/x\/core\.html\/tasks\/\d+\/2$/.test(r.url()));
  await report.locator('tr', { hasText: `Feed lynx ${run}` }).getByRole('checkbox').uncheck();
  assert.equal((await saved3).status(), 200);
  // My tasks: the own open tasks in pages
  await page.goto(`${BASE}/app/tasks`);
  await idle();
  await page.getByRole('heading', { level: 1, name: /^(my tasks|meine aufgaben)$/i }).waitFor();
  const section = page.getByRole('region', { name: /^(my open tasks in pages|meine offenen aufgaben in seiten)$/i });
  await section.locator('tr', { hasText: `Feed lynx ${run}` }).getByRole('checkbox').waitFor();
  assert.equal(await section.locator('tr', { hasText: `Check okapi ${run}` }).count(), 0, 'done tasks are not listed');
  await a11y('my tasks');
});

test('editor: suggestions of blocks while typing ("/" and ":name"), the task with person and date', async () => {
  const me = (await call('GET', '/api/v1/auth/me')).user;
  await newPage('core.html', `Suggest ${run}`);
  const ed = page.locator('.ewe-prose');
  await ed.click();
  // "/" at the start of a paragraph: the blocks, the task first
  await page.keyboard.type('/');
  const list = page.getByRole('listbox', { name: /^(blocks|bausteine)$/i });
  await list.waitFor();
  assert.match(await ed.getAttribute('aria-activedescendant') ?? '', /^ewe-suggest/);
  await a11y('suggestions of blocks');
  await page.keyboard.type('task');
  await list.getByRole('option', { name: /^(task with person and date|aufgabe mit person und datum)/i, selected: true }).waitFor();
  await page.keyboard.press('Enter');
  const dlg = page.locator('dialog[open]').last();
  await dlg.getByLabel(/^(task|aufgabe)/i).first().fill(`Water the okapi ${run}`);
  await pickPerson(dlg, me.username);
  await dlg.getByLabel(/^(due|fällig)/i).fill('2026-12-24');
  await a11y('task dialog');
  await dlg.getByRole('button', { name: /^(insert|einfügen)$/i }).click();
  await ed.locator('li.ewe-task', { hasText: `Water the okapi ${run}` }).waitFor();
  assert.equal(await ed.locator('li.ewe-task', { hasText: `Water the okapi ${run}` }).locator('.ewe-chip, .ewe-macro-inline, [data-macro="date"]').count() > 0, true, 'the date is a block in the text');
  assert.equal(await ed.getByText('/task').count(), 0, 'the typed text is replaced');
  // ":name" in the text: Escape closes, the text stays
  await ed.locator('p').last().click();
  await page.keyboard.press('End');
  await page.keyboard.press('Enter');
  await page.keyboard.press('Enter');
  await page.keyboard.type('Due :dat');
  await list.getByRole('option', { name: /^(date|datum)/i }).first().waitFor();
  await page.keyboard.press('Escape');
  await list.waitFor({ state: 'detached' });
  await ed.getByText('Due :dat').waitFor();
  // Markdown: "::" opens the dialog of the block
  await page.getByRole('button', { name: /^(markdown mode|markdown-modus)$/i }).click();
  const src = page.locator('textarea.ewe-markdown');
  assert.match(await src.inputValue(), new RegExp(`- \\[ \\] Water the okapi ${run} @${me.username} :date(\\[\\])?\\{value=2026-12-24\\}`));
  await src.press('Control+End');
  await src.pressSequentially('\n\n::tasks');
  await list.getByRole('option', { name: /^(report of tasks|aufgaben-bericht)/i }).waitFor();
  await src.press('Enter');
  const mdlg = page.locator('dialog[open]').last();
  await mdlg.locator('.ewe-macro-params').waitFor();
  await mdlg.locator('button[type=submit]').click();
  await page.waitForFunction(() => /\n::tasks\{?/.test(document.querySelector('textarea.ewe-markdown').value) && !document.querySelector('textarea.ewe-markdown').value.includes('::tasks\n::tasks'));
  assert.equal((await src.inputValue()).match(/::tasks/g).length, 1, 'the typed name is replaced by the block');
  await page.getByRole('button', { name: /^(visual mode|visueller modus)$/i }).click();
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  await page.getByRole('region', { name: /^(tasks|aufgaben)$/i }).locator('tr', { hasText: `Water the okapi ${run}` }).waitFor();
});

test('dates in pages: an appointment with the date block, the report of dates, a calendar with the category as a source', async () => {
  const cat = await m6Category();
  const soon = new Date(Date.now() + 5 * 86400000).toISOString().slice(0, 10);
  // the date block: a title makes it an appointment, with start and end
  await newPage('core.html', `Dates ${run}`);
  await page.locator('.ewe-prose').click();
  await page.keyboard.type('We meet on ');
  const dlg = await insertBlock('date');
  await dlg.getByLabel(/^(date|datum)/i).first().fill(soon);
  await dlg.getByLabel(/^(title of the appointment|titel des termins)/i).fill(`Okapi meeting ${run}`);
  await dlg.getByLabel(/^(starts at|beginn)/i).fill('10:00');
  await dlg.getByLabel(/^(ends at|ende)/i).fill('11:30');
  await a11y('date dialog with an appointment');
  await dlg.locator('button[type=submit]').click();
  await page.locator('.ewe-prose').press('End');
  await page.keyboard.press('Enter');
  const dlg2 = await insertBlock('dates');
  await dlg2.locator('button[type=submit]').click();
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  await page.locator('time.ew-date', { hasText: /10:00–11:30/ }).waitFor();
  const report = page.getByRole('region', { name: /^(dates|termine)$/i });
  await report.locator('tr', { hasText: `Okapi meeting ${run}` }).getByText('10:00–11:30').waitFor();
  await a11y('report of dates');
  // a calendar with the category as a source: the appointment, read-only, with a link to the page
  const found = (await call('GET', `/api/v1/elements?q=${encodeURIComponent(`Dates ${run}`)}&limit=5`)).items.find((x) => x.title === `Dates ${run}`);
  const pageId = found.id, pageCat = found.category_id;
  const cal = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.events', title: `Page dates ${run}`,
    body: { view: 'list', page_tasks: true, more_sources: `category:${pageCat}` } });
  await page.goto(`${BASE}/e/${cal.id}`);
  await idle();
  // the view chosen last is kept: the list shows the next weeks
  await page.getByRole('button', { name: /^(list|liste)$/i }).click();
  await page.locator('.ewe-list').waitFor();
  await page.getByRole('button', { name: new RegExp(`Okapi meeting ${run}`) }).first().click();
  const det = page.locator('dialog[open]').last();
  const link = det.getByRole('link', { name: `Dates ${run}` });
  await link.waitFor();
  assert.equal(await link.getAttribute('href'), `/e/${pageId}`);
  assert.equal(await det.getByRole('button', { name: /^(edit|bearbeiten)$/i }).count(), 0, 'read-only here');
  await a11y('appointment of a page in a calendar');
  await det.getByRole('button', { name: /^(close|schließen)$/i }).first().click();
  // the settings: pages are chosen by their title
  await page.goto(`${BASE}/e/${cal.id}/edit`);
  await idle();
  const sources = page.locator('fieldset.ew-source-builder').first();
  await sources.getByRole('button', { name: /^(add elements|elemente \(ids\) hinzufügen)/i }).click();
  await sources.getByRole('button', { name: /^(choose a page|seite wählen)$/i }).click();
  const pick = page.locator('dialog[open]').last();
  await pick.getByRole('searchbox').first().fill(`Dates ${run}`);
  await page.waitForFunction((n) => [...document.querySelectorAll('dialog[open] .ew-picker-list option')].some((o) => o.textContent.startsWith(`${n} –`)), `Dates ${run}`);
  const opt = await page.evaluate((n) => [...document.querySelectorAll('dialog[open] .ew-picker-list option')].find((o) => o.textContent.startsWith(`${n} –`))?.value, `Dates ${run}`);
  await pick.locator('.ew-picker-list').selectOption(opt);
  await a11y('choosing a page as a source');
  await pick.getByRole('button', { name: /^(add the page|seite hinzufügen)$/i }).click();
  assert.equal(await sources.getByRole('textbox', { name: /^(elements \(ids\)|elemente \(ids\))$/i }).inputValue(), String(pageId));
  // (measured at the top: a check box scrolled under the sticky header counts as too small)
  await page.evaluate(() => window.scrollTo(0, 0));
  await a11y('calendar settings with pages as a source');
  await sources.getByRole('button', { name: /^(remove elements|elemente \(ids\) entfernen)/i }).click();
});

test('a calendar with another calendar as a source: its name and colour here, hidden on opening, shown by the reader, set in the settings', async () => {
  const cat = await m6Category();
  const other = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.events', title: `Holidays ${run}`, body: { view: 'list' } });
  const start = new Date(Date.now() + 26 * 3600 * 1000);
  start.setMinutes(0, 0, 0);
  await call('POST', `/api/v1/x/content.events/calendars/${other.id}/events`, { title: `Day off ${run}`, starts_at: start.toISOString(), ends_at: new Date(start.getTime() + 3600 * 1000).toISOString(), tz: 'UTC' });
  const key = `calendar:${other.id}`;
  const cal = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.events', title: `Team ${run}`,
    body: { view: 'list', more_sources: key, source_settings: [{ source: key, name: `Days off ${run}`, color: '#1f845a', hidden: true }] } });
  await page.goto(`${BASE}/e/${cal.id}`);
  await idle();
  await page.getByRole('button', { name: /^(list|liste)$/i }).click();
  await page.locator('.ewe-app').waitFor();
  const shown = page.getByRole('group', { name: /^(calendars|kalender)$/i }).getByRole('checkbox', { name: `Days off ${run}` });
  assert.equal(await shown.isChecked(), false, 'hidden on opening');
  assert.equal(await page.getByRole('button', { name: `Day off ${run}` }).count(), 0, 'its events are hidden');
  await shown.check();
  await page.getByRole('button', { name: `Day off ${run}` }).first().waitFor();
  await a11y('a calendar with another calendar shown');
  // the settings: name, colour and shown on opening per source
  await page.goto(`${BASE}/e/${cal.id}/edit`);
  await idle();
  const row = page.locator('fieldset.ewe-src-row', { hasText: key });
  assert.equal(await row.getByLabel(/^(name here|name hier)/i).inputValue(), `Days off ${run}`);
  await row.getByRole('checkbox', { name: /^(shown when the calendar opens|beim öffnen des kalenders angezeigt)$/i }).check();
  await page.evaluate(() => window.scrollTo(0, 0));
  await a11y('calendar settings with the display of further calendars');
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen|save|speichern)$/i }).first().click(), page);
  await idle();
  const saved = await call('GET', `/api/v1/elements/${cal.id}?edit=1`);
  assert.deepEqual(saved.body?.source_settings, [{ source: key, name: `Days off ${run}`, color: '#1f845a' }], 'shown on opening now');
});

test('a block readers may close (notice bar): closed it stays closed in this browser until its text changes', async () => {
  const cat = await m6Category();
  const body = (text) => ({ format: 'markdown', source: `:::panel{type=info options="closable:true"}\n### Move notice ${run}\n\n${text}\n:::\n\nAfter the notice: [the start page](/).\n` });
  const pg = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Notice ${run}`, body: body('The wiki moves on Friday.') });
  await page.goto(`${BASE}/e/${pg.id}`);
  await idle();
  const close = page.getByRole('button', { name: new RegExp(`^(close|schließen): move notice ${run}$`, 'i') });
  await close.waitFor();
  await a11y('a block readers may close');
  await close.click();
  await page.getByText('The wiki moves on Friday.').waitFor({ state: 'hidden' });
  assert.equal(await page.evaluate(() => document.activeElement?.textContent), 'the start page', 'the focus goes on to what follows');
  await page.reload();
  await idle();
  await page.getByText('After the notice:').waitFor();
  assert.equal(await page.getByText('The wiki moves on Friday.').isVisible(), false, 'closed after reloading');
  // a new text: shown again
  const cur = await call('GET', `/api/v1/elements/${pg.id}`);
  await call('PUT', `/api/v1/elements/${pg.id}`, { lang: cur.shown_lang, title: `Notice ${run}`, body: body('The move is postponed to Monday.') });
  await page.reload();
  await idle();
  await page.getByText('The move is postponed to Monday.').waitFor();
  await close.waitFor();
});

test('block options: a name for screen readers, scrolling in itself, sides and corners, underline, sticky', async () => {
  const cat = await m6Category();
  const lines = Array.from({ length: 30 }, (_, i) => `- Date ${i + 1}`).join('\n');
  const source = `:::panel{type=info options="label:Termin%C3%BCbersicht%20${run} scroll_height:6"}\n${lines}\n:::\n\n`
    + ':::panel{type=info options="border_style:solid border_width:3 border_color:#0b3a6b border_sides:start radius:12 radius_corners:end underline_style:wavy underline_color:#0b3a6b"}\nA [link to the start](/) here.\n:::\n\n'
    + `:::panel{type=info options="sticky:true"}\nStays in view ${run}\n:::\n`;
  const pg = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Options more ${run}`, body: { format: 'markdown', source } });
  const size = page.viewportSize();
  try {
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`${BASE}/e/${pg.id}`);
    await idle();
    // scrolls in itself: a region with its name, reached with the keyboard
    const region = page.getByRole('region', { name: `Terminübersicht ${run}` });
    await region.waitFor();
    const r = await region.evaluate((el) => ({ tab: el.tabIndex, overflow: getComputedStyle(el).overflowY, scrolls: el.scrollHeight > el.clientHeight }));
    assert.deepEqual(r, { tab: 0, overflow: 'auto', scrolls: true });
    await region.focus();
    await page.keyboard.press('End');
    await page.waitForFunction((n) => { const el = [...document.querySelectorAll('[role=region]')].find((x) => x.getAttribute('aria-label') === n); return el && el.scrollTop > 0; }, `Terminübersicht ${run}`);
    // the border on the start of the line only, rounded at its end, links underlined wavy
    const b = await page.getByRole('link', { name: 'link to the start' }).evaluate((a) => {
      const frame = a.closest('.ew-bo');
      const cs = getComputedStyle(frame);
      return { start: cs.borderLeftWidth, top: cs.borderTopWidth, rTopEnd: cs.borderTopRightRadius, rTopStart: cs.borderTopLeftRadius, line: getComputedStyle(a).textDecorationLine, style: getComputedStyle(a).textDecorationStyle };
    });
    assert.deepEqual(b, { start: '3px', top: '0px', rTopEnd: '12px', rTopStart: '0px', line: 'underline', style: 'wavy' });
    // sticky: the last block of its area, it fits on the screen
    const sticky = page.getByText(`Stays in view ${run}`);
    await page.waitForFunction((n) => { const f = [...document.querySelectorAll('.ew-bo')].find((x) => x.textContent.includes(n)); return f && getComputedStyle(f).position === 'sticky'; }, `Stays in view ${run}`);
    assert.ok(await sticky.isVisible());
    await page.evaluate(() => window.scrollTo(0, 0));
    await a11y('blocks with a name, scrolling in itself, sides and corners');
    // on the phone it does not stick
    await page.setViewportSize({ width: 390, height: 800 });
    await page.waitForFunction((n) => { const f = [...document.querySelectorAll('.ew-bo')].find((x) => x.textContent.includes(n)); return f && getComputedStyle(f).position !== 'sticky'; }, `Stays in view ${run}`);
  } finally {
    if (size) await page.setViewportSize(size);
  }
});

test('template: the header lies on a hero banner below it, solid again once it is scrolled away', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config;
  const tpl = await call('POST', '/api/v1/x/core.template/templates', { names: { en: `Overlay ${run}` }, copy_of: 'core.template/example-cms' });
  const cur = (await call('GET', `/api/v1/x/core.template/templates/${tpl.key}`)).template;
  cur.design.options.header_overlay = true;
  cur.design.options.sticky_header = true;
  await call('PUT', `/api/v1/x/core.template/templates/${tpl.key}`, { version: cur.version, design: cur.design });
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Overlay ${run}` }, guest_visible: true });
  const blk = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'core.block', title: `Hero ${run}`,
    body: { format: 'markdown', source: `:::hero{title="Welcome okapi ${run}" background=dark}\nA website on the wiki.\n:::\n` } });
  // the placements of the category for the template it will show
  await call('PUT', `/api/v1/placements/category?target=${cat.id}&template=${encodeURIComponent(`core.template/${tpl.key}`)}`, { placements: [{ block: `core.blocks/${blk.id}`, position: 'hero', sort: 1 }] });
  const size = page.viewportSize();
  try {
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before.ui, template: `core.template/${tpl.key}` } });
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`${BASE}/c/${cat.id}`);
    await idle();
    const header = page.locator('header.ewd-landmark');
    await page.locator('header.ewd-landmark.ewd-overlay').waitFor();
    await page.evaluate(() => { document.querySelector('.ewd-main').style.minHeight = '4000px'; });
    const look = () => page.evaluate(() => {
      const hd = document.querySelector('header.ewd-landmark');
      const hero = document.querySelector('.ewl-hero');
      const frame = hero.closest('.ew-bo') ?? hero;
      const row = hd.querySelector('.ewd-row:last-child');
      return { bg: getComputedStyle(row).backgroundColor, color: getComputedStyle(row).color, hero: getComputedStyle(hero).color,
        top: Math.round(frame.getBoundingClientRect().top - hd.getBoundingClientRect().top), left: Math.round(frame.getBoundingClientRect().left),
        width: Math.round(frame.getBoundingClientRect().width - hd.getBoundingClientRect().width), solid: hd.classList.contains('ewd-overlay--solid') };
    });
    let l = await look();
    // on the banner: no background of its own, the color of the banner's text, the banner from the top under it over the whole width
    assert.deepEqual([l.bg, l.color, l.top, l.width, l.solid], ['rgba(0, 0, 0, 0)', l.hero, 0, 0, false], JSON.stringify(l));
    await a11y('the header on a hero banner');
    // scrolled away: solid again
    await page.evaluate(() => window.scrollTo(0, 1500));
    await page.waitForFunction(() => document.querySelector('header.ewd-landmark').classList.contains('ewd-overlay--solid'));
    // (the background comes back with a short transition)
    await page.waitForFunction(() => getComputedStyle(document.querySelector('header.ewd-landmark .ewd-row:last-child')).backgroundColor !== 'rgba(0, 0, 0, 0)');
    await a11y('the header after the banner');
    await page.evaluate(() => window.scrollTo(0, 0));
    await page.waitForFunction(() => !document.querySelector('header.ewd-landmark').classList.contains('ewd-overlay--solid'));
    // a page without a banner: the header as it is
    await page.goto(`${BASE}/`);
    await idle();
    await header.waitFor();
    assert.equal(await page.locator('header.ewd-landmark.ewd-overlay').count(), 0);
  } finally {
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui });
    await call('PUT', `/api/v1/placements/category?target=${cat.id}`, { placements: [] });
    if (size) await page.setViewportSize(size);
  }
});

test('template: the path switched off for a template in the placement (pages and categories), shown again for one category', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config;
  const tpl = 'core.template/example-wiki';
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Path ${run}` } })).id;
  const pg = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Path ${run}`, body: { format: 'markdown', source: 'Text.' } });
  try {
    await call('PUT', '/api/v1/admin/settings', { ui: { ...before.ui, template: tpl } });
    await page.goto(`${BASE}/e/${pg.id}`);
    await idle();
    await page.locator('main .ew-breadcrumbs').waitFor();
    await call('PUT', `/api/v1/placements/template?target=${encodeURIComponent(tpl)}`, { placements: [{ block: 'core.element.path', position: '' }, { block: 'core.category.path', position: '' }] });
    await page.goto(`${BASE}/e/${pg.id}`);
    await idle();
    await page.getByRole('heading', { level: 1, name: `Path ${run}` }).waitFor();
    assert.equal(await page.locator('.ew-breadcrumbs').count(), 0, 'no path on a page');
    await page.goto(`${BASE}/c/${cat}`);
    await idle();
    assert.equal(await page.locator('.ew-breadcrumbs').count(), 0, 'no path on a category page');
    // one category shows it again
    await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [{ block: 'core.element.path', position: 'element-header', sort: 5, include_pages: true }] });
    await page.goto(`${BASE}/e/${pg.id}`);
    await idle();
    await page.locator('.ew-breadcrumbs').waitFor();
  } finally {
    await call('PUT', `/api/v1/placements/template?target=${encodeURIComponent(tpl)}`, { placements: [] });
    await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [] });
    await call('PUT', '/api/v1/admin/settings', { ui: before.ui });
  }
});

test('theme blocks B: own text for "page not found", reading progress', async () => {
  const logged = errors.length;
  const cat = await m6Category();
  const own = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Lost ${run}`, body: { format: 'html', source: `<p>Lost okapi ${run}: try the search.</p>` } });
  // the administration chooses the page in the settings
  await page.goto(`${BASE}/app/admin/settings`);
  await idle();
  const box = page.getByLabel(/^(own text for “page not found”|eigener text für „seite nicht gefunden“)/i);
  await box.check();
  const form = page.locator('form', { has: box });
  const sub = form.locator('fieldset.ew-subfield', { has: page.locator('legend', { hasText: /^(page with the text for “page not found”|seite mit dem text für „seite nicht gefunden“)$/i }) });
  await sub.locator('input.ew-input[type=search]:not(.ew-picker-filter)').fill(`Lost ${run}`);
  await page.waitForFunction((n) => [...document.querySelectorAll('.ew-picker-list option')].some((o) => o.textContent.includes(n)), `Lost ${run}`);
  await pickOption(sub.locator('.ew-picker-list'), `Lost ${run}`);
  await a11y('settings with an own text for errors');
  const saved = page.waitForResponse((r) => r.url().endsWith('/api/v1/admin/settings') && r.request().method() === 'PUT');
  await form.getByRole('button', { name: /^(save|speichern)$/i }).last().click();
  assert.equal((await saved).status(), 200);
  assert.equal((await call('GET', '/api/v1/admin/settings')).config.ui.not_found_element, own.id);
  await page.goto(`${BASE}/e/99999999`);
  await page.locator('main').getByText(`Lost okapi ${run}: try the search.`).waitFor();
  await a11y('own text for "page not found"');
  const s = (await call('GET', '/api/v1/admin/settings')).config;
  await call('PUT', '/api/v1/admin/settings', { ui: { ...s.ui, not_found_element: 0 } });
  // reading progress placed above the content of a category with a long page
  await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [{ block: 'core.readprogress', position: 'content-top', sort: 1, include_pages: true }] });
  const long = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Long ${run}`, body: { format: 'html', source: Array.from({ length: 80 }, (_, i) => `<p>Paragraph ${i} of a long page.</p>`).join('') } });
  await page.goto(`${BASE}/e/${long.id}`);
  await idle();
  const bar = page.locator('.ew-readprogress');
  await bar.waitFor();
  assert.equal(await bar.getAttribute('aria-hidden'), 'true');
  await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
  await page.waitForFunction(() => Number(getComputedStyle(document.querySelector('.ew-readprogress')).getPropertyValue('--ew-read')) > 0.9);
  await call('PUT', `/api/v1/placements/category?target=${cat}`, { placements: [] });
  errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 404/.test(e)));
});

test('maintenance: read-only with a message, then closed; administrators keep working, guests see why', async () => {
  const logged = errors.length;
  try {
    const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Maintenance ${run}` } })).id;
    await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'guest', permissions: 1 });
    const pg = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Moving ${run}`, body: { format: 'html', source: '<p>Lynx and okapi</p>' } });
    await page.goto(`${BASE}/app/admin/maintenance`);
    await idle();
    await page.getByLabel(/^(mode|modus)/i).selectOption('read_only');
    await page.getByLabel(/^(message|hinweis) \((english|englisch)\)/i).fill(`Moving the server ${run}.`);
    await a11y('maintenance settings');
    const saved = page.waitForResponse((r) => r.url().endsWith('/api/v1/admin/maintenance') && r.request().method() === 'PUT');
    const reloadedOn = page.waitForEvent('load'); // the page reloads itself after saving
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);
    await reloadedOn;
    await idle();
    // the administrator: a bar, and changes still work
    await page.getByRole('region', { name: /^(maintenance|wartung)$/i }).getByText(/as an administrator you can still change|als administrator können sie weiterhin/i).waitFor();
    await call('PUT', `/api/v1/elements/${pg.id}`, { lang: 'en', title: `Moving ${run}`, body: { format: 'html', source: '<p>Lynx and okapi, checked</p>' } });
    // a guest reads, sees the message, and cannot change anything
    const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
    const guest = await ctx.newPage();
    await guest.goto(`${BASE}/e/${pg.id}`);
    await guest.getByRole('region', { name: /^(maintenance|wartung)$/i }).getByText(`Moving the server ${run}.`).waitFor();
    await guest.locator('main').getByText('Lynx and okapi, checked').waitFor();
    await a11y('read-only for maintenance (guest)', guest);
    // closed: guests see only the page that says so, with the way to sign in
    const m = await call('GET', '/api/v1/admin/maintenance');
    await call('PUT', '/api/v1/admin/maintenance', { ...m, mode: 'closed' });
    await guest.goto(`${BASE}/e/${pg.id}`);
    await guest.getByRole('heading', { level: 1, name: /^(maintenance|wartung)$/i }).waitFor();
    await guest.getByText(`Moving the server ${run}.`).waitFor();
    assert.equal(await guest.getByText('Lynx and okapi').count(), 0);
    await guest.getByRole('link', { name: /^(sign in \(administrators\)|anmelden \(administration\))$/i }).waitFor();
    await a11y('closed for maintenance (guest)', guest);
    await ctx.close();
    // off again
    await page.goto(`${BASE}/app/admin/maintenance`);
    await idle();
    await page.getByLabel(/^(mode|modus)/i).selectOption('');
    const off = page.waitForResponse((r) => r.url().endsWith('/api/v1/admin/maintenance') && r.request().method() === 'PUT');
    // the page reloads itself after saving: waited for, so the next test
    // does not run into the reload
    const reloaded = page.waitForEvent('load');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await off).status(), 200);
    await reloaded;
    assert.equal((await call('GET', '/api/v1/admin/maintenance')).mode, '');
  } finally {
    // never leave the wiki in maintenance (the jobs of the later tests would wait)
    await call('PUT', '/api/v1/admin/maintenance', { mode: '' }).catch(() => undefined);
  }
  errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 503/.test(e)));
});

test('consent: privacy policy accepted before use, cookie banner with categories, proof for the administration', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Legal ${run}` } })).id;
  await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'guest', permissions: 1 });
  const pol = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Privacy ${run}`, body: { format: 'html', source: `<p>We keep okapi data ${run}.</p>` } });
  const other = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Notes ${run}`, body: { format: 'html', source: '<p>Lynx notes</p>' } });
  const name = `cons${run}`.toLowerCase().slice(0, 30);
  const pw = 'Passw0rd!Passw0rd';
  await call('POST', '/api/v1/admin/users', { username: name, password: pw, display_name: `Consent ${run}` });
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  try {
    // the administration switches it on
    await page.goto(`${BASE}/app/admin/consent`);
    await idle();
    await page.getByLabel(/^(ask for consent to cookies|nach der zustimmung zu cookies fragen)/i).check();
    await page.getByLabel(/^(consent required|zustimmung zwingend)$/i).first().check();
    await page.getByLabel(/^(signed-in people accept the privacy policy|angemeldete personen stimmen der datenschutzerklärung zu)/i).check();
    const sub = page.locator('fieldset.ew-subfield', { has: page.locator('legend', { hasText: /^(page with the privacy policy|seite mit der datenschutzerklärung)$/i }) });
    await sub.locator('input.ew-input[type=search]:not(.ew-picker-filter)').fill(`Privacy ${run}`);
    await page.waitForFunction((n) => [...document.querySelectorAll('.ew-picker-list option')].some((o) => o.textContent.includes(n)), `Privacy ${run}`);
    await sub.locator('.ew-picker-list').selectOption(String(pol.id));
    await page.getByLabel(/^(guests|gäste)/i).selectOption('required');
    await a11y('consent settings');
    const saved = page.waitForResponse((r) => r.url().endsWith('/api/v1/admin/consent') && r.request().method() === 'PUT');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);

    // a person signs in: first the policy, the wiki only after accepting
    const p2 = await ctx.newPage();
    p2.on('pageerror', (e) => errors.push(`consent user: ${e.message}`));
    await p2.goto(`${BASE}/app/login`);
    // the cookie banner (required: modal) comes first, also on the sign-in page
    const cookies = p2.getByRole('dialog', { name: /^(cookies and similar storage|cookies und ähnliche speicher)$/i });
    await cookies.waitFor();
    await a11y('cookie banner', p2);
    await p2.keyboard.press('Escape');
    assert.ok(await cookies.isVisible(), 'Escape does not dismiss the required banner');
    await cookies.getByRole('button', { name: /^(only necessary|nur notwendige)$/i }).click();
    await cookies.waitFor({ state: 'detached' });
    await p2.getByLabel(/user ?name|benutzername/i).fill(name);
    await p2.getByLabel(/^(password|passwort)/i).fill(pw);
    await p2.keyboard.press('Enter');
    // signed in: the policy comes before the wiki
    const dlg = p2.getByRole('dialog', { name: /^(privacy policy|datenschutzerklärung)$/i });
    await dlg.getByText(`We keep okapi data ${run}.`).waitFor();
    assert.equal(await dlg.getByRole('button', { name: /^(later|später)/i }).count(), 0, 'only administrators may postpone');
    await a11y('privacy policy to accept', p2);
    await p2.keyboard.press('Escape');
    assert.ok(await dlg.isVisible(), 'Escape does not dismiss the policy');
    await dlg.getByRole('button', { name: /^(accept|zustimmen)$/i }).click();
    await dlg.waitFor({ state: 'detached' });
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    await p2.goto(`${BASE}/e/${other.id}`);
    await p2.locator('main').getByText('Lynx notes').waitFor();
    assert.equal(await p2.evaluate(() => JSON.parse(localStorage.getItem('ewiki.consent.cookies')).cats.length), 0);
    // the profile shows it and opens the choice again, with the categories
    await p2.goto(`${BASE}/app/profile`);
    await p2.getByText(/you accepted the privacy policy \(version 1\)|sie haben der datenschutzerklärung \(version 1\)/i).waitFor();
    await p2.getByRole('button', { name: /^(cookie settings|cookie-einstellungen)$/i }).click();
    const again = p2.getByRole('region', { name: /^(cookies and similar storage|cookies und ähnliche speicher)$/i });
    await again.getByRole('button', { name: /^(choose|auswählen)$/i }).click();
    await again.getByLabel(/^(external media|externe medien)$/i).check();
    await a11y('cookie settings with categories', p2);
    await again.getByRole('button', { name: /^(save choice|auswahl speichern)$/i }).click();
    assert.equal(await p2.evaluate(() => JSON.parse(localStorage.getItem('ewiki.consent.cookies')).cats.join()), 'external_media');
    await p2.close();

    // a guest: the policy is required as well (kept in the browser)
    const g = await ctx.browser().newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
    const gp = await g.newPage();
    await gp.goto(`${BASE}/e/${other.id}`);
    await gp.getByRole('dialog', { name: /^(privacy policy|datenschutzerklärung)$/i }).getByRole('button', { name: /^(accept|zustimmen)$/i }).click();
    await gp.getByRole('dialog', { name: /^(cookies and similar storage|cookies und ähnliche speicher)$/i }).getByRole('button', { name: /^(only necessary|nur notwendige)$/i }).click();
    await gp.locator('main').getByText('Lynx notes').waitFor();
    await g.close();

    // the administration: asked as well, may postpone; the proof lists the person
    await page.goto(`${BASE}/app/admin/consent`);
    const adlg = page.getByRole('dialog', { name: /^(privacy policy|datenschutzerklärung)$/i });
    await adlg.getByRole('button', { name: /^(later|später)/i }).click();
    const cb = page.getByRole('dialog', { name: /^(cookies and similar storage|cookies und ähnliche speicher)$/i });
    await cb.getByRole('button', { name: /^(accept all|alle akzeptieren)$/i }).click();
    await idle();
    await page.getByRole('table', { name: /^(who accepted the privacy policy|wer der datenschutzerklärung zugestimmt hat)$/i }).getByRole('cell', { name: name, exact: true }).waitFor();
    await page.getByRole('link', { name: /^(download all as csv|alle als csv herunterladen)$/i }).waitFor();
    await a11y('consent proof');
  } finally {
    await ctx.close();
    await call('PUT', '/api/v1/admin/consent', { cookies: { enabled: false }, privacy: { enabled: false } }).catch(() => undefined);
    await page.evaluate(() => localStorage.removeItem('ewiki.consent.cookies'));
  }
});

test('statistics with consent: purposes switched on, people agree or decline, guests choose in the banner, counts and readers', async () => {
  await call('POST', '/api/v1/admin/plugins/site.stats/enable');
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Counted ${run}` } })).id;
  await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'guest', permissions: 1 });
  await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'authenticated', permissions: 1 });
  const title = `Okapi stats ${run}`;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title, body: { format: 'html', source: `<p>Counted okapi ${run}</p>` } });
  const name = `stat${run}`.toLowerCase().slice(0, 30);
  const pw = 'Passw0rd!Passw0rd';
  await call('POST', '/api/v1/admin/users', { username: name, password: pw, display_name: `Reader ${run}` });
  const counting = /^(statistics of reading|statistik des lesens)$/i;
  const readers = /^(who read a page|wer eine seite gelesen hat)$/i;
  // a signed-in page answers each purpose not chosen yet (agree or decline)
  const answer = async (pg, purpose, agree) => {
    const d = pg.getByRole('dialog', { name: purpose });
    await d.waitFor();
    await d.getByRole('button', { name: agree ? /^(agree|zustimmen)$/i : /^(decline|ablehnen)$/i }).click();
    await d.waitFor({ state: 'detached' });
  };
  // a browser without a screen names itself so (HeadlessChrome) and would not be counted as a reader
  const userAgent = 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0 Safari/537.36';
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true, userAgent });
  let statsID = 0;
  try {
    // the administration switches the two purposes and the cookie banner on
    await page.goto(`${BASE}/app/admin/consent`);
    await idle();
    await page.getByLabel(/^(ask for consent to cookies|nach der zustimmung zu cookies fragen)/i).check();
    for (const legend of [/^(consent: statistics of reading|einwilligung: statistik des lesens)$/i, /^(consent: who read a page|einwilligung: wer eine seite gelesen hat)$/i]) {
      const box = page.locator('fieldset', { has: page.locator(':scope > legend', { hasText: legend }) });
      await box.getByLabel(/^(ask for this consent|nach dieser einwilligung fragen)$/i).check();
    }
    await a11y('consent to purposes of plugins');
    const saved = page.waitForResponse((r) => r.url().endsWith('/api/v1/admin/consent') && r.request().method() === 'PUT');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);

    // the administrator is asked as well and declines both (voluntary)
    await page.goto(`${BASE}/app/admin/stats`);
    await answer(page, counting, false);
    await answer(page, readers, false);
    await page.getByRole('region', { name: /^(cookies and similar storage|cookies und ähnliche speicher)$/i }).getByRole('button', { name: /^(only necessary|nur notwendige)$/i }).click();
    // no statistics yet: the administration creates those of the whole site
    await idle();
    await page.getByText(/^(there are no statistics yet|es gibt noch keine statistik)/i).waitFor();
    await a11y('statistics without instances');
    // the databases of IP ranges: none in the test build, said so; the monthly update is off by default
    await page.getByRole('heading', { name: /^(databases of ip ranges in use|genutzte datenbanken der ip-bereiche)$/i }).waitFor();
    await page.getByText(/^(country|land): (none|keine)$/i).waitFor();
    assert.equal(await page.getByLabel(/^(update the shipped databases every month|mitgelieferte datenbanken monatlich aktualisieren)/i).isChecked(), false);
    // the record of processing activities in the administration, also as CSV
    await page.goto(`${BASE}/app/admin/privacy`);
    await idle();
    await page.getByRole('heading', { level: 2, name: /^(account|konto) core\.account$/i }).waitFor();
    assert.match(await page.getByRole('link', { name: /^(download the record as csv|verzeichnis als csv herunterladen)$/i }).getAttribute('href'), /format=csv/);
    await a11y('record of processing activities');
    await page.goto(`${BASE}/app/admin/stats`);
    await idle();
    await page.getByRole('button', { name: /^(create statistics for the whole site|statistik für die ganze website anlegen)$/i }).click();
    await page.waitForURL((u) => /^\/e\/\d+/.test(u.pathname));
    statsID = Number(new URL(page.url()).pathname.split('/')[2]);
    // counted only after consent, readers kept; a group never counted
    await page.goto(`${BASE}/e/${statsID}/edit`);
    await idle();
    await page.getByLabel(/^(guests|gäste)$/i).selectOption('consent');
    await page.getByLabel(/^(signed-in people|angemeldete personen)$/i).selectOption('consent');
    await page.getByLabel(/^(keep who read a page|speichern, wer eine seite gelesen hat)/i).check();
    // few readers in the test: show every value (the default hides rare ones)
    await page.getByLabel(/^(hide values seen fewer times than|werte ausblenden, die seltener vorkommen als)/i).fill('0');
    await page.getByText(/^(groups that are never counted|gruppen, die nie gezählt werden)$/i).first().waitFor();
    await a11y('statistics settings');
    const put = page.waitForResponse((r) => r.url().endsWith(`/api/v1/elements/${statsID}`) && r.request().method() === 'PUT');
    await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
    assert.equal((await put).status(), 200);
    await page.waitForURL((u) => !u.pathname.endsWith('/edit'));
    await page.getByText(/^(these statistics count the whole site|diese statistik zählt die ganze website)/i).waitFor();

    // a person agrees to both and reads the page
    const p2 = await ctx.newPage();
    p2.on('pageerror', (e) => errors.push(`statistics user: ${e.message}`));
    await p2.goto(`${BASE}/app/login`);
    await p2.getByRole('region', { name: /^(cookies and similar storage|cookies und ähnliche speicher)$/i }).getByRole('button', { name: /^(only necessary|nur notwendige)$/i }).click();
    await p2.getByLabel(/user ?name|benutzername/i).fill(name);
    await p2.getByLabel(/^(password|passwort)/i).fill(pw);
    await p2.keyboard.press('Enter');
    await p2.getByRole('dialog', { name: counting }).waitFor();
    await a11y('consent to a purpose', p2);
    await answer(p2, counting, true);
    await answer(p2, readers, true);
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    // the page comes rendered by the server; the application reports it once it runs
    const read = p2.waitForResponse((r) => r.url().endsWith('/api/v1/x/site.stats/hit'));
    await p2.goto(`${BASE}/e/${el.id}`);
    await p2.locator('main').getByText(`Counted okapi ${run}`).waitFor();
    assert.equal((await read).status(), 204);
    // the profile lists the consents; one is withdrawn there
    await p2.goto(`${BASE}/app/profile`);
    const mine = p2.getByRole('region', { name: /^(consents|einwilligungen)$/i });
    await mine.getByText(/^(you agreed\.|sie haben zugestimmt\.)$/i).first().waitFor();
    assert.equal(await mine.getByText(/^(you agreed\.|sie haben zugestimmt\.)$/i).count(), 2);
    await a11y('consents in the profile', p2);
    // what the wiki keeps about the person: every kind, with the number of their entries
    const keeps = p2.getByRole('region', { name: /^(what the wiki keeps about you|was das wiki über sie speichert)$/i });
    await keeps.locator('details', { hasText: /^(account|konto) \(/i }).first().locator('summary').click();
    await keeps.getByText(/^(legal basis|rechtsgrundlage)$/i).first().waitFor();
    await a11y('what the wiki keeps about a person', p2);
    // a copy of the person's data: asked for, built in the background, then a download
    await keeps.getByRole('button', { name: /^(ask for a copy of my data|kopie meiner daten anfordern)$/i }).click();
    await keeps.getByRole('status').filter({ hasText: /^(asked for|angefordert)/i }).waitFor();
    const copy = keeps.getByRole('link', { name: /^(download the copy of|kopie vom) /i });
    await copy.waitFor({ timeout: 60000 });
    assert.match(await copy.getAttribute('href'), /^\/api\/v1\/me\/privacy\/exports\/\d+\/file$/);
    // downloaded through the page, as a person does it
    const [zip] = await Promise.all([p2.waitForEvent('download'), copy.click()]);
    assert.match(zip.suggestedFilename(), /^personal-data-\d+\.zip$/);
    await a11y('copy of personal data', p2);
    // a request to delete the person's data; an administrator rejects it with a reason
    await keeps.getByLabel(/^(why do you want your data deleted\?|warum sollen ihre daten gelöscht werden\?)$/i).fill('I am leaving.');
    await keeps.getByRole('button', { name: /^(request deletion of my data|löschung meiner daten beantragen)$/i }).click();
    await keeps.getByRole('status').filter({ hasText: /^(your request was sent|ihr antrag wurde gesendet)/i }).waitFor();
    await keeps.getByText(/^(open|offen)$/i).waitFor();
    await a11y('request to delete personal data', p2);
    await page.goto(`${BASE}/app/admin/erasure`);
    await idle();
    await page.getByRole('heading', { level: 1, name: /^(requests to delete data|anträge auf löschung von daten)$/i }).waitFor();
    const rejectBtn = page.getByRole('button', { name: /^(reject the request of|antrag von) .+/i }).filter({ hasText: /reject|ablehnen/i }).first();
    const reqSec = page.locator('section', { has: rejectBtn });
    await reqSec.getByLabel(/^(reason for|grund für) /i).fill('A contract is still running.');
    await rejectBtn.click();
    await page.getByRole('status').filter({ hasText: /(rejected|abgelehnt)$/i }).waitFor();
    await a11y('requests to delete data');
    await p2.reload();
    await keeps.getByText(/a contract is still running\./i).waitFor();
    // a new request, withdrawn by the person; then one the administrator confirms
    const reason = keeps.getByLabel(/^(why do you want your data deleted\?|warum sollen ihre daten gelöscht werden\?)$/i);
    const ask = keeps.getByRole('button', { name: /^(request deletion of my data|löschung meiner daten beantragen)$/i });
    await reason.fill('Second thoughts.');
    await ask.click();
    await keeps.getByRole('button', { name: /^(withdraw the request|antrag zurückziehen)$/i }).click();
    await keeps.getByRole('status').filter({ hasText: /^(the request was withdrawn|der antrag wurde zurückgezogen)/i }).waitFor();
    await reason.fill('Please delete my data.');
    await ask.click();
    await keeps.getByText(/^(open|offen)$/i).waitFor();
    await page.goto(`${BASE}/app/admin/erasure`);
    await idle();
    await page.getByRole('button', { name: /^(confirm the request of|antrag von) .+/i }).filter({ hasText: /confirm|bestätigen/i }).first().click();
    await page.getByRole('status').filter({ hasText: /(confirmed|bestätigt)$/i }).waitFor();
    const withdrawn = p2.waitForResponse((r) => r.url().endsWith('/api/v1/me/consent') && r.request().method() === 'POST');
    await mine.getByRole('button', { name: /^(withdraw consent|einwilligung widerrufen): (statistics of reading|statistik des lesens)$/i }).click();
    assert.equal((await withdrawn).status(), 200);
    await mine.getByText(/^(you declined\.|sie haben abgelehnt\.)$/i).waitFor();
    await p2.close();

    // a guest: the purposes are in the cookie banner; counted after choosing
    const g = await ctx.browser().newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true, userAgent });
    try {
      const gp = await g.newPage();
      await gp.goto(`${BASE}/e/${el.id}`);
      const banner = gp.getByRole('region', { name: /^(cookies and similar storage|cookies und ähnliche speicher)$/i });
      await banner.getByRole('button', { name: /^(choose|auswählen)$/i }).click();
      await banner.getByLabel(counting).check();
      assert.equal(await banner.getByLabel(readers).count(), 1, 'every purpose is offered to guests');
      await a11y('purposes in the cookie banner', gp);
      await banner.getByRole('button', { name: /^(save choice|auswahl speichern)$/i }).click();
      await banner.waitFor({ state: 'detached' });
      const read = gp.waitForResponse((r) => r.url().endsWith('/api/v1/x/site.stats/hit'));
      await gp.reload();
      await gp.locator('main').getByText(`Counted okapi ${run}`).waitFor();
      assert.equal((await read).status(), 204);
    } finally {
      await g.close();
    }

    // the statistics: the counts arrive with the next writing (every few
    // seconds): one read of the person, one of the guest after choosing
    const entry = page.getByRole('button', { name: `${title} (2)`, exact: true });
    for (const deadline = Date.now() + 60_000; ; await page.waitForTimeout(500)) {
      await page.goto(`${BASE}/app/admin/stats`);
      await page.getByRole('heading', { level: 2, name: /^(pages read most|am meisten gelesene seiten)$/i }).waitFor();
      if (await entry.count()) break;
      assert.ok(Date.now() < deadline, 'the reads are counted');
    }
    // the other counts: the device of the two readers (a browser on a desktop)
    await page.getByRole('table', { name: /^(device|gerät)$/i }).getByRole('rowheader', { name: /^desktop$/i }).waitFor();
    await a11y('statistics');
    // reports of an SDK plugin made from the hits (grant analytics.read):
    // the plugin refuses its first batch, so the wiki sends it again a
    // minute later; then its summary is a table on this page
    const reportSection = page.getByRole('region', { name: /^(reports of extensions|berichte von erweiterungen)$/i });
    const summaryTable = reportSection.getByRole('table', { name: /^(summary|übersicht) \((example plugin|beispiel-plugin)\)$/i });
    for (const deadline = Date.now() + 150_000; ; await page.waitForTimeout(5000)) {
      await call('POST', '/api/v1/admin/jobs/plugin.analytics/run', {});
      await page.goto(`${BASE}/app/admin/stats`);
      // the reports in the order of the manifest: the pages seen most, the summary
      await reportSection.getByLabel(/^(report|bericht)$/i).selectOption('1');
      await summaryTable.or(reportSection.getByText(/^(nothing counted yet|noch nichts gezählt)/i)).first().waitFor();
      // the columns in order: named, searches, views
      if (await summaryTable.count() && Number(await summaryTable.locator('tbody td').last().textContent()) > 0) break;
      assert.ok(Date.now() < deadline, 'the plugin receives the hits and reports them');
    }
    await a11y('reports of an SDK plugin on the statistics page');
    // the properties of the visits: the browser of the two readers, then
    // combined with the system (from the single visits)
    const props = page.locator('section.ews-props');
    await props.getByLabel(/^(property|merkmal)$/i).selectOption('browser');
    await props.getByRole('button', { name: /^(show|anzeigen)$/i }).click();
    await props.getByRole('table', { name: /^browser$/i }).getByRole('rowheader', { name: /^Chrome$/ }).waitFor();
    await props.getByLabel(/^(property|merkmal)$/i).selectOption('os');
    await props.getByLabel(/^(property 1|merkmal 1)$/i).selectOption('browser');
    await props.getByLabel(/^(value 1|wert 1)$/i).fill('Chrome');
    await props.getByRole('button', { name: /^(show|anzeigen)$/i }).click();
    await props.getByText(/^(from the single visits|aus den einzelbesuchen)/i).waitFor();
    await props.getByRole('table', { name: /^(operating system|betriebssystem)$/i }).getByRole('rowheader', { name: /^Linux$/ }).waitFor();
    // the CSV of these values: its own link name, with the filter
    const propsCSV = props.getByRole('link', { name: /^(download these values as csv|diese werte als csv herunterladen)$/i });
    assert.match(await propsCSV.getAttribute('href'), /dim=os&.*filter=browser%3AChrome&format=csv$/);
    await a11y('properties of the visits');
    // the CSV of the days chosen
    const dl = page.waitForEvent('download');
    await page.getByRole('link', { name: /^(download as csv|als csv herunterladen)$/i }).click();
    const file = await dl;
    assert.match(file.suggestedFilename(), /^statistics(-30-days)?\.csv$/);
    assert.match(readFileSync(await file.path(), 'utf8'), new RegExp(`,element,${el.id},${title},`));
    await entry.click();
    const dlg = page.getByRole('dialog', { name: title });
    await dlg.getByRole('table', { name: /^(reads per day|aufrufe je tag)$/i }).waitFor();
    await dlg.getByRole('listitem').filter({ hasText: `Reader ${run}:` }).waitFor();
    await a11y('reads of one page', page);
    await page.keyboard.press('Escape');
    await dlg.waitFor({ state: 'detached' });

    // the block on a page: shown to who may see statistics, released for all readers
    const blockPage = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Block ${run}`, body: { format: 'markdown', source: `Walrus ${run}\n\n::stats{days=30}\n` } });
    await page.goto(`${BASE}/e/${blockPage.id}`);
    const block = page.locator('main section.ews-block');
    await block.getByText(/^(\d+ reads in the last 30 days|\d+ Aufrufe in den letzten 30 Tagen)$/).waitFor();
    await a11y('statistics block');
    const released = page.waitForResponse((r) => r.url().endsWith(`/api/v1/x/site.stats/elements/${blockPage.id}/public`) && r.request().method() === 'PUT');
    await block.getByRole('button', { name: /^(show the numbers to all readers|zahlen allen lesenden zeigen)$/i }).click();
    assert.equal((await released).status(), 200);
    await block.getByText(/^(the numbers of this page are shown to all its readers\.|die zahlen dieser seite sehen alle, die sie lesen dürfen\.)$/i).waitFor();
    const g2 = await ctx.browser().newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true, userAgent });
    try {
      const gp = await g2.newPage();
      await gp.goto(`${BASE}/e/${blockPage.id}`);
      await gp.locator('main').getByText(`Walrus ${run}`).waitFor();
      const banner = gp.getByRole('region', { name: /^(cookies and similar storage|cookies und ähnliche speicher)$/i });
      if (await banner.count()) await banner.getByRole('button', { name: /^(only necessary|nur notwendige)$/i }).click();
      await gp.locator('main section.ews-block').getByText(/^(\d+ reads in the last 30 days|\d+ Aufrufe in den letzten 30 Tagen)$/).waitFor();
      assert.equal(await gp.locator('main [data-ew-widget="site.stats.public"]').count(), 0, 'guests cannot change the release');
    } finally {
      await g2.close();
    }

    // the guided erasure needs a fresh sign-in: an own session of the administrator
    const g3 = await ctx.browser().newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
    try {
      const ap = await g3.newPage();
      ap.on('pageerror', (e) => errors.push(`erasure: ${e.message}`));
      await ap.goto(`${BASE}/app/login`);
      const cookies = ap.getByRole('region', { name: /^(cookies and similar storage|cookies und ähnliche speicher)$/i });
      if (await cookies.count()) await cookies.getByRole('button', { name: /^(only necessary|nur notwendige)$/i }).click();
      await ap.getByLabel(/user ?name|benutzername/i).fill(USER);
      await ap.getByLabel(/^(password|passwort)/i).fill(PASSWORD);
      await ap.keyboard.press('Enter');
      await ap.waitForURL((u) => !u.pathname.startsWith('/app/login'));
      // the confirmed request: the preview, then the erasure of the person
      await ap.goto(`${BASE}/app/admin/erasure`);
      await ap.getByRole('heading', { level: 1, name: /^(requests to delete data|anträge auf löschung von daten)$/i }).waitFor();
      const shown = `Reader ${run}`; // the display name
      await ap.getByRole('button', { name: `Erase data: ${shown}` }).or(ap.getByRole('button', { name: `Daten löschen: ${shown}` })).click();
      const dlg = ap.getByRole('dialog').filter({ has: ap.getByRole('table') });
      await dlg.getByRole('table', { name: new RegExp(shown, 'i') }).waitFor();
      await a11y('preview of an erasure', ap);
      const erased = ap.waitForResponse((r) => /\/api\/v1\/admin\/privacy\/erase\/\d+$/.test(r.url()) && r.request().method() === 'POST');
      await dlg.getByRole('button', { name: new RegExp(`^(erase ${shown}|${shown} löschen)$`, 'i') }).click();
      assert.equal((await erased).status(), 200);
      await ap.getByRole('status').filter({ hasText: /(was erased|wurde gelöscht)\.$/i }).waitFor();
      // what extensions still erase: listed on the same page
      await ap.getByRole('heading', { level: 2, name: /^(erasing in extensions|löschen in erweiterungen)$/i }).waitFor();
      await a11y('requests to delete data after an erasure', ap);
      // without a request: from the accounts, with a reason
      const gone = `erased${run}`.toLowerCase().slice(0, 30);
      await call('POST', '/api/v1/admin/users', { username: gone, password: pw, display_name: `Gone ${run}` });
      await ap.goto(`${BASE}/app/admin/users?q=${encodeURIComponent(gone)}`);
      await ap.getByRole('button', { name: new RegExp(`^(erase data|daten löschen): ${gone}(@|$)`, 'i') }).click();
      const d2 = ap.getByRole('dialog');
      await d2.getByRole('button', { name: new RegExp(`^(erase ${gone}|${gone}\\S* löschen)`, 'i') }).click();
      await d2.getByRole('alert').filter({ hasText: /(please give a reason|bitte geben sie einen grund an)/i }).waitFor();
      await d2.getByLabel(/^(reason \(into the audit log\)|grund \(für das audit-protokoll\))$/i).fill('Test account, no longer needed.');
      const erased2 = ap.waitForResponse((r) => /\/api\/v1\/admin\/privacy\/erase\/\d+$/.test(r.url()) && r.request().method() === 'POST');
      await d2.getByRole('button', { name: new RegExp(`^(erase ${gone}|${gone}\\S* löschen)`, 'i') }).click();
      assert.equal((await erased2).status(), 200);
      await d2.waitFor({ state: 'detached' });
      assert.equal((await call('GET', `/api/v1/admin/users?q=${encodeURIComponent(gone)}`)).some((u) => u.username === gone), false, 'the account is gone');
    } finally {
      await g3.close();
    }
  } finally {
    await ctx.close();
    await call('PUT', '/api/v1/admin/consent', { cookies: { enabled: false }, purposes: { 'site.stats.counting': { enabled: false }, 'site.stats.readers': { enabled: false } } }).catch(() => undefined);
    if (statsID) await call('DELETE', `/api/v1/elements/${statsID}`).catch(() => undefined);
    await call('POST', '/api/v1/admin/plugins/site.stats/disable').catch(() => undefined);
    await page.evaluate(() => localStorage.removeItem('ewiki.consent.cookies'));
  }
});

test('editor: the menu of a block – right click, long press on a touch screen, context menu key; duplicate, move, delete, undo', async () => {
  const cat = await m6Category();
  const src = `:::panel{type=info}\nFirst okapi ${run}\n:::\n\n:::panel{type=warning}\nSecond lynx ${run}\n:::\n\nThe end.\n`;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Menu ${run}`, body: { format: 'markdown', source: src } });
  await page.goto(`${BASE}/e/${el.id}/edit`);
  await idle();
  const blocks = page.locator('.ewe-prose > .ewe-macro');
  await blocks.nth(1).waitFor();
  const order = async () => (await blocks.allInnerTexts()).map((x) => (x.includes('okapi') ? 'okapi' : x.includes('lynx') ? 'lynx' : '?')).join(',');
  const menu = page.getByRole('menu', { name: /^(actions for|aktionen für) /i });
  // right click on the head of a block: the menu, the first entry has the focus
  await blocks.nth(0).locator('.ewe-macro-name').click({ button: 'right' });
  await menu.waitFor();
  assert.match(await page.evaluate(() => document.activeElement?.textContent ?? ''), /^(edit|bearbeiten)$/i);
  await a11y('the menu of a block');
  // arrow keys, then Duplicate
  await page.keyboard.press('ArrowDown');
  assert.match(await page.evaluate(() => document.activeElement?.textContent ?? ''), /^(move up|nach oben)$/i);
  await menu.getByRole('menuitem', { name: /^(duplicate|duplizieren)$/i }).click();
  assert.equal(await menu.count(), 0, 'closed after the choice');
  assert.equal(await order(), 'okapi,okapi,lynx');
  // right click in the text of a block: the browser's own menu, not ours
  await blocks.nth(0).locator('.ewe-macro-body p').first().click({ button: 'right' });
  assert.equal(await menu.count(), 0, 'no block menu in the text');
  await page.keyboard.press('Escape');
  // Escape closes and gives the focus back
  const editBtn = blocks.nth(2).getByRole('button', { name: /^(edit block|baustein bearbeiten)/i });
  await editBtn.focus();
  await page.keyboard.press('Shift+F10');
  await menu.waitFor();
  await page.keyboard.press('Escape');
  assert.equal(await menu.count(), 0);
  assert.ok(await editBtn.evaluate((b) => b === document.activeElement), 'the focus is back on the button');
  // the context menu key on a button of the head: Move up
  await page.keyboard.press('ContextMenu');
  await menu.waitFor();
  await menu.getByRole('menuitem', { name: /^(move up|nach oben)$/i }).click();
  assert.equal(await order(), 'okapi,lynx,okapi');
  // a long press on a touch screen: the menu; Delete, then undo
  const box = await blocks.nth(1).locator('.ewe-macro-name').boundingBox();
  await blocks.nth(1).locator('.ewe-macro-name').dispatchEvent('pointerdown', { pointerType: 'touch', isPrimary: true, clientX: box.x + 4, clientY: box.y + 4, bubbles: true });
  await menu.waitFor();
  await blocks.nth(1).locator('.ewe-macro-name').dispatchEvent('pointerup', { pointerType: 'touch', isPrimary: true, bubbles: true });
  await menu.getByRole('menuitem', { name: /^(delete|löschen)$/i }).click();
  assert.equal(await order(), 'okapi,okapi');
  await page.keyboard.press('Control+z');
  assert.equal(await order(), 'okapi,lynx,okapi');
  // leave without saving
  page.once('dialog', (d) => d.accept());
  await page.goto(`${BASE}/e/${el.id}`);
  const leave = page.locator('dialog[open]').getByRole('button', { name: /^(discard|verwerfen)/i });
  if (await leave.count()) await leave.click();
});

test('editor: blocks move with the mouse, the buttons and Alt+Arrow keys; their width and height with the handles and the keyboard', async () => {
  const cat = await m6Category();
  const src = `:::panel{type=info}\nFirst okapi ${run}\n:::\n\n:::panel{type=warning}\nSecond lynx ${run}\n:::\n\nThe end.\n`;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Move ${run}`, body: { format: 'markdown', source: src } });
  // a page that starts with a block: no invalid selection when live editing starts
  const warned = [];
  const onWarn = (m) => { if (m.type() === 'warning' && /TextSelection endpoint/.test(m.text())) warned.push(m.text()); };
  page.on('console', onWarn);
  await page.goto(`${BASE}/e/${el.id}/edit`);
  await idle();
  const blocks = page.locator('.ewe-prose > .ewe-macro');
  await blocks.nth(1).waitFor();
  const order = async () => (await blocks.allInnerTexts()).map((x) => (x.includes('okapi') ? 'okapi' : x.includes('lynx') ? 'lynx' : '?')).join(',');
  assert.equal(await order(), 'okapi,lynx');
  // buttons
  await blocks.nth(1).getByRole('button', { name: /^(move up|nach oben)/i }).click();
  assert.equal(await order(), 'lynx,okapi');
  await blocks.nth(0).getByRole('button', { name: /^(move up|nach oben)/i }).click(); // already at the top: nothing
  assert.equal(await order(), 'lynx,okapi');
  // keyboard: Alt+ArrowDown with the cursor in the first block
  await blocks.nth(0).locator('.ewe-macro-body p').first().click();
  await page.keyboard.press('Alt+ArrowDown');
  assert.equal(await order(), 'okapi,lynx');
  // mouse: drag the head of the second block above the first
  const head = blocks.nth(1).locator('.ewe-macro-head');
  await head.dragTo(blocks.nth(0), { targetPosition: { x: 40, y: 4 } });
  assert.equal(await order(), 'lynx,okapi');
  // and onto the text below: after it (moved, never copied)
  await blocks.nth(0).locator('.ewe-macro-head').dragTo(page.locator('.ewe-prose > p').last(), { targetPosition: { x: 20, y: 18 } });
  assert.equal(await order(), 'okapi,lynx');
  await blocks.nth(1).locator('.ewe-macro-head').dragTo(blocks.nth(0), { targetPosition: { x: 40, y: 4 } });
  assert.equal(await order(), 'lynx,okapi');
  // width: keyboard on the handle (a slider), then the mouse
  const size = blocks.nth(0).getByRole('slider', { name: /^(width of|breite von)/i });
  await size.focus();
  await page.keyboard.press('Home');
  assert.match(await size.getAttribute('aria-valuetext'), /^16 rem$/);
  await page.keyboard.press('ArrowRight');
  assert.match(await size.getAttribute('aria-valuetext'), /^24 rem$/);
  await a11y('editor with move buttons and width handle');
  await page.keyboard.press('End');
  assert.match(await size.getAttribute('aria-valuetext'), /^(full width|volle breite)$/i);
  const box = await blocks.nth(0).boundingBox();
  const sb = await size.boundingBox();
  await page.mouse.move(sb.x + sb.width / 2, sb.y + sb.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + 32 * 16 + 4, sb.y + sb.height / 2, { steps: 5 });
  await page.mouse.up();
  assert.match(await size.getAttribute('aria-valuetext'), /^32 rem$/);
  // least height: keyboard on the lower handle, then the mouse
  const hsize = blocks.nth(0).getByRole('slider', { name: /^(minimum height of|mindesthöhe von)/i });
  await hsize.focus();
  assert.match(await hsize.getAttribute('aria-valuetext'), /^(automatic|automatisch)$/i);
  await page.keyboard.press('ArrowUp');
  assert.match(await hsize.getAttribute('aria-valuetext'), /^4 rem$/);
  await page.keyboard.press('Home');
  assert.match(await hsize.getAttribute('aria-valuetext'), /^(automatic|automatisch)$/i);
  const hb = await hsize.boundingBox();
  const top = (await blocks.nth(0).boundingBox()).y;
  await page.mouse.move(hb.x + hb.width / 2, hb.y + hb.height / 2);
  await page.mouse.down();
  await page.mouse.move(hb.x + hb.width / 2, top + 20 * 16 + 4, { steps: 5 });
  await page.mouse.up();
  assert.match(await hsize.getAttribute('aria-valuetext'), /^20 rem$/);
  const bh = (await blocks.nth(0).boundingBox()).height;
  assert.ok(bh >= 20 * 16 - 1, `block is at least 20 rem high (${bh})`);
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  const md = (await call('GET', `/api/v1/elements/${el.id}?edit=1`)).body.source;
  assert.ok(md.indexOf('lynx') < md.indexOf('okapi'), 'saved in the new order');
  assert.match(md, /max_width:32/);
  assert.match(md, /min_height:20/);
  page.off('console', onWarn);
  assert.deepEqual(warned, []);
});

test('menu item pointing to an existing element; new blog from the menu dialog', async () => {
  const cat = await m6Category();
  await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Pickable ${run}`, body: { format: 'html', source: '<p>x</p>' } });
  await page.goto(BASE + '/app/admin/menus');
  await idle();
  await page.getByRole('button', { name: /^(add menu|menü hinzufügen)$/i }).click();
  const dlg = page.locator('dialog[open]').first();
  await dlg.getByLabel(/^(menu name|menüname)/i).fill(`Picker ${run}`);
  await dlg.locator('select').first().selectOption('sidebar-bottom');
  await dlg.getByRole('button', { name: /^(add item|eintrag hinzufügen)$/i }).click();
  const item = page.locator('dialog[open]').last();
  await item.getByLabel(/^(target|ziel)$/i).selectOption('element');
  // existing elements are listed without choosing a category first
  await item.getByLabel(/^(search element|element suchen)/i).fill(`Pickable ${run}`);
  await page.waitForFunction((n) => [...document.querySelectorAll('dialog[open] .ew-picker-list option')].some((o) => o.textContent.includes(n)), `Pickable ${run}`);
  await pickOption(item.locator('.ew-picker-list'), `Pickable ${run}`);
  await a11y('menu item dialog with element picker');
  // a blog can be created right here: without a source a category is created
  await item.getByRole('button', { name: /^(new element|neues element)$/i }).click();
  const nd = page.locator('dialog[open]').last();
  await nd.getByLabel(/^(element type|elementtyp)/i).selectOption('content.blog');
  await nd.getByLabel(/^(title|titel)/i).fill(`Quickblog ${run}`);
  await a11y('new element dialog');
  await nd.locator('button[type=submit]').click();
  await page.waitForFunction((n) => [...document.querySelectorAll('dialog[open] .ew-picker-list option:checked')].some((o) => o.textContent.includes(n)), `Quickblog ${run}`);
  await item.locator('button[type=submit]').click();
  await dlg.locator('.ewm-edit-title', { hasText: `Quickblog ${run}` }).waitFor();
  await dlg.locator('button[type=submit]').last().click();
  await page.waitForSelector(`.ew-pos--sidebar-bottom a:has-text("Quickblog ${run}")`);
});

test('short URL and the elements administration', async () => {
  const cat = await m6Category();
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Shorty ${run}`, body: { format: 'html', source: '<p>short</p>' } });
  // record the element requests: if the search ever times out again, the message shows what happened
  const seen = [];
  // with the category filter and, for answers, how many rows came back
  const describe = (u) => { const p = new URL(u).searchParams; return `q=${p.get('q') ?? ''} category=${p.get('category') ?? ''}`; };
  const onReq = (r) => { if (r.url().includes('/api/v1/elements?')) seen.push(`request ${describe(r.url())}`); };
  const onRes = (r) => {
    if (!r.url().includes('/api/v1/elements?')) return;
    const i = seen.push(`response ${describe(r.url())} status=${r.status()}`) - 1;
    r.json().then((j) => { seen[i] += ` total=${j.total} rows=${j.items?.length} ids=${(j.items ?? []).map((x) => x.id).join(',')}`; }).catch(() => undefined);
  };
  page.on('request', onReq);
  page.on('response', onRes);
  try {
    await page.goto(BASE + '/app/admin/elements?tab=all');
    await idle();
    await page.getByRole('searchbox', { name: /search element|element suchen/i }).fill(`Shorty ${run}`);
    await page.waitForFunction((n) => document.querySelectorAll('.ew-admin-results tbody tr').length === 1 && document.querySelector('.ew-admin-results tbody')?.textContent?.includes(n), `Shorty ${run}`);
  } catch (e) {
    const state = await page.evaluate(() => ({ url: location.href, rows: document.querySelectorAll('.ew-admin-results tbody tr').length,
      search: [...document.querySelectorAll('input[type=search]')].map((x) => x.value), status: document.querySelector('.ew-admin-panel [role=status]')?.textContent,
      filters: [...document.querySelectorAll('.ew-filters select, .ew-filters input:not([type=search])')].map((x) => `${x.name || x.id}=${x.value}`),
      titles: [...document.querySelectorAll('.ew-admin-results tbody th')].map((x) => x.textContent) })).catch(() => null);
    throw new Error(`${e.message}\npage: ${JSON.stringify(state)}\nrequests: ${seen.join(' | ')}`);
  } finally {
    page.off('request', onReq);
    page.off('response', onRes);
  }
  await a11y('elements administration');
  await page.getByRole('button', { name: new RegExp(`^(properties|eigenschaften): Shorty ${run}`, 'i') }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByLabel(/^(short url|kurz-url)/i).fill(`Kurz ${run}`);
  await dlg.getByLabel(/^(preview image|vorschaubild)/i).fill('/brand/mark.webp');
  await a11y('element properties');
  await dlg.locator('button[type=submit]').click();
  await page.waitForSelector(`.ew-admin-results code:has-text("/kurz-${run}")`);
  await page.goto(BASE + `/kurz-${run}`);
  await idle();
  await page.locator('h1', { hasText: `Shorty ${run}` }).waitFor();
  assert.equal(new URL(page.url()).pathname, `/kurz-${run}`);
  assert.ok(el.id > 0);
  // preview image for link previews (set in the properties dialog above)
  const saved = await call('GET', `/api/v1/elements/${el.id}`);
  assert.equal(saved.preview_image, '/brand/mark.webp');
});

test('content by type: every type in use once, its uses with name and place, filtered by template, the arrangement of its pages', async () => {
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Stock ${run}` } });
  const el = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'core.html', title: `Stocked ${run}`, body: { format: 'html', source: '<p>x</p>' } });
  await call('PUT', `/api/v1/categories/${cat.id}/start-page/${el.id}`, { shown: true });
  await page.goto(BASE + '/app/admin/elements');
  await idle();
  const tab = page.getByRole('tab', { name: /^(by type|nach typ)$/i });
  assert.equal(await tab.getAttribute('aria-selected'), 'true');
  await page.getByRole('searchbox', { name: /^(filter types|typen filtern)$/i }).fill('core.html');
  const row = page.locator('tbody tr', { has: page.locator('code', { hasText: /^core\.html$/ }) });
  await row.waitFor();
  await a11y('content by type');
  await row.locator('th a').click();
  await page.waitForURL((u) => u.searchParams.get('type') === 'core.html');
  await idle();
  // the page as element and as placement on the start page of its category
  await page.getByRole('searchbox', { name: /^(search name or place|name oder ort suchen)$/i }).fill(`Stocked ${run}`);
  const uses = page.locator('.ew-admin-results tbody tr');
  await page.waitForFunction(() => document.querySelectorAll('.ew-admin-results tbody tr').length === 2);
  assert.equal(await uses.locator('th a', { hasText: `Stocked ${run}` }).count(), 2);
  assert.equal(await uses.locator('td a', { hasText: `Stock ${run}` }).count(), 2);
  // the arrangement of the pages of the type, for the active template
  await page.getByRole('heading', { name: /^(arrangement of the pages of this type|anordnung der seiten dieses typs)$/i }).waitFor();
  await a11y('uses of a type');
  // another template: the placement of the start page belongs to the active one
  const tpl = page.getByLabel(/^template$/i);
  const other = await tpl.evaluate((s) => [...s.options].map((o) => o.value).find((v) => v && v !== s.value));
  await tpl.selectOption(other);
  await page.waitForFunction(() => document.querySelectorAll('.ew-admin-results tbody tr').length === 1);
  await page.getByRole('tab', { name: /^(all elements|alle elemente)$/i }).click();
  await page.getByRole('searchbox', { name: /search element|element suchen/i }).waitFor();
});

test('guest cache administration', async () => {
  await page.goto(BASE + '/app/admin/cache');
  await idle();
  await page.getByRole('button', { name: /clear cache|cache leeren/i }).waitFor();
  await a11y('cache administration');
});

test('translate the interface: plural forms, filters, import and export', async () => {
  await page.goto(`${BASE}/app/admin/languages?edit=de&filter=all&q=inbox.new`);
  await idle();
  await page.locator('.ew-tr-table tbody tr').first().waitFor();
  await a11y('translation editor');
  const one = page.locator('.ew-tr-table input').first();
  await one.fill(`{n} neue Nachricht ${run}`);
  // wait for the save itself (navigating away earlier would cancel it)
  await Promise.all([
    page.waitForResponse((r) => r.url().includes('/api/v1/admin/i18n/de') && r.request().method() === 'PUT'),
    page.getByRole('button', { name: /^(save|speichern)$/i }).first().click(),
  ]);
  await idle();
  await page.goto(`${BASE}/app/admin/languages?edit=de&filter=custom`);
  await idle();
  assert.equal(await page.locator('.ew-tr-table input').first().inputValue(), `{n} neue Nachricht ${run}`);
  // import and export
  await page.locator('details.ew-panel summary').click();
  const href = await page.getByRole('link', { name: /^(export|exportieren)$/i }).getAttribute('href');
  assert.match(href, /\/api\/v1\/admin\/i18n\/de\/export\?format=xliff/);
  await a11y('translation import and export');
  const msgs = await call('GET', '/api/v1/i18n/de');
  assert.equal(msgs['inbox.new_one'], `{n} neue Nachricht ${run}`);
  await call('PUT', '/api/v1/admin/i18n/de', { 'inbox.new_one': '' });
});

test('translate a category', async () => {
  const cat = await m6Category();
  await page.goto(`${BASE}/c/${cat}`);
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  await moreAction(/^(translations|übersetzungen)/i);
  const dlg = page.locator('dialog[open]');
  await dlg.locator('table').waitFor();
  await a11y('category translations');
  await dlg.getByRole('button', { name: /^(translate|übersetzen):/i }).first().click();
  const tr = page.locator('dialog[open]');
  await tr.getByLabel(/^(title|titel)/i).fill(`M6 übersetzt ${run}`);
  await a11y('translate category dialog');
  await tr.locator('button[type=submit]').click();
  await page.locator('dialog[open]').waitFor({ state: 'detached' });
  // the save may still be on its way: poll the API
  let c;
  for (let i = 0; i < 20; i++) {
    c = await call('GET', `/api/v1/categories/${cat}`);
    if (c.category.translations.every((x) => x.status === 'original' || x.status === 'current')) break;
    await page.waitForTimeout(250);
  }
  assert.ok(c.category.translations.every((x) => x.status === 'original' || x.status === 'current'), JSON.stringify(c.category.translations));
});

test('reactions, favorites and page properties', async () => {
  const cat = await m6Category();
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `M11 page ${run}`, body: { format: 'html', source: '<p>m11</p>' } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  // the address bar shows the readable path
  await page.waitForFunction((r) => location.pathname.endsWith(`/m11-page-${r}`) && !location.pathname.startsWith('/e/'), run);
  // reactions: picker, keyboard, toggle
  await page.getByRole('button', { name: /^(add reaction|reaktion hinzufügen)/i }).first().click();
  const picker = page.locator('.ewre-picker');
  await picker.waitFor();
  await a11y('reaction picker');
  await page.keyboard.press('ArrowRight');
  await page.keyboard.press('Enter');
  await page.locator('.ewre-btn[aria-pressed="true"]').first().waitFor();
  // pressed again: the reaction is taken back
  await page.locator('.ewre-btn[aria-pressed="true"]').first().click();
  await page.locator('.ewre-btn[aria-pressed="true"]').waitFor({ state: 'detached' });
  // given again, then removed by whoever manages the reactions (the administrator here)
  await page.getByRole('button', { name: /^(add reaction|reaktion hinzufügen)/i }).first().click();
  await page.locator('.ewre-picker').waitFor();
  await page.keyboard.press('Enter');
  await page.locator('.ewre-btn[aria-pressed="true"]').first().waitFor();
  await page.getByRole('button', { name: /^(manage reactions|reaktionen verwalten): /i }).first().click();
  const reactions = page.locator('dialog[open]');
  await reactions.getByRole('button', { name: /^(remove|entfernen): /i }).first().click();
  await page.locator('.ew-toast', { hasText: /removed|entfernt/i }).first().waitFor();
  await page.keyboard.press('Escape');
  await reactions.waitFor({ state: 'detached' });
  await page.locator('.ewre-btn[aria-pressed="true"]').waitFor({ state: 'detached' });
  // favorites: star in the actions, list in the sidebar
  await page.getByRole('button', { name: /^(☆|★)?\s*(favorite|favorit)$/i }).click();
  await page.locator('.ewfav a', { hasText: `M11 page ${run}` }).waitFor();
  // a second favorite (the category, after the page), then the page moved down in the profile
  await call('POST', '/api/v1/x/core.favorites/', { type: 'category', id: cat });
  await page.goto(`${BASE}/app/profile`);
  await idle();
  await page.getByRole('button', { name: new RegExp(`^(down|nach unten): M11 page ${run}$`, 'i') }).click();
  await page.locator('.ewfav-manage li').last().filter({ hasText: `M11 page ${run}` }).waitFor();
  await call('DELETE', `/api/v1/x/core.favorites/category/${cat}`);
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  // properties: quick editing in edit mode with a free property
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  await page.getByRole('button', { name: /^(add properties|eigenschaften hinzufügen)/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByRole('button', { name: /^(add property|eigenschaft hinzufügen)$/i }).click();
  const add = page.locator('dialog[open]').last();
  await add.getByLabel(/^(name)/i).fill('Owner');
  await a11y('add a free property');
  await add.locator('button[type=submit]').click();
  await dlg.getByLabel(/^owner/i).fill(`Ada ${run}`);
  // a formatted text: Markdown, shown formatted
  await dlg.getByRole('button', { name: /^(add property|eigenschaft hinzufügen)$/i }).click();
  const addRich = page.locator('dialog[open]').last();
  await addRich.getByLabel(/^(name)/i).fill('Plan');
  await addRich.getByLabel(/^(type|typ)$/i).selectOption('richtext');
  await addRich.locator('button[type=submit]').click();
  await dlg.getByLabel(/^plan/i).fill(`**Step one** of ${run}`);
  await a11y('properties dialog');
  await dlg.locator('button[type=submit]').click();
  await page.locator('.ewprop-list', { hasText: `Ada ${run}` }).waitFor();
  await page.locator('.ewprop-list .ewprop-richtext strong', { hasText: 'Step one' }).waitFor();
  await a11y('page with reactions, favorites and properties');
  // definitions in the category settings: the dialog to define one
  await page.goto(`${BASE}/c/${cat}/settings?tab=properties`);
  await idle();
  await a11y('property definitions');
  await page.getByRole('button', { name: /^(define a property|eigenschaft definieren)$/i }).click();
  const def = page.locator('dialog[open]');
  await def.getByLabel(/^(key|schlüssel)/i).fill(`status_${run}`.toLowerCase().replace(/[^a-z0-9_]/g, '_'));
  await def.getByLabel(/^name/i).first().fill('Status');
  await def.getByLabel(/^(type|typ)$/i).selectOption('status');
  await def.getByRole('button', { name: /^(add value|wert hinzufügen)$/i }).click();
  await def.getByLabel(/^(value|wert)$/i).first().fill('Open');
  await a11y('define a property');
  await def.locator('details summary').click();
  await a11y('define a property: more settings');
  await def.locator('button[type=submit]').click();
  await def.waitFor({ state: 'detached', timeout: 5000 }).catch(async () => { throw new Error(`definition dialog: ${await def.locator('.ew-form-alert').innerText()}`); });
  await page.locator('.ew-table code', { hasText: `status_${run}`.toLowerCase().replace(/[^a-z0-9_]/g, '_') }).waitFor();
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  await page.getByRole('button', { name: /^(☆|★)?\s*(favorite|favorit)$/i }).click(); // remove again
});

test('carousel and mega menu', async () => {
  const cat = await m6Category();
  const c = await call('POST', '/api/v1/x/core.carousel/carousels', { name: `News ${run}`, position: 'content-top', autoplay: 5, enabled: true });
  await call('POST', `/api/v1/x/core.carousel/carousels/${c.id}/slides`, { title: `Slide A ${run}`, text: 'First', link: '/app/search' });
  await call('POST', `/api/v1/x/core.carousel/carousels/${c.id}/slides`, { title: `Slide B ${run}`, text: 'Second' });
  const m = await call('POST', '/api/v1/x/core.menu/menus', { name: `Mega ${run}`, location: 'header-nav', style: 'mega', items: [
    { label: { en: `Mega ${run}`, de: `Mega ${run}` }, type: 'heading', children: [
      { label: { en: 'Column', de: 'Spalte' }, type: 'heading', children: [{ type: 'category', category_id: cat, description: { en: 'Where to start', de: 'Hier anfangen' } }] }] }] });
  await page.goto(BASE + '/');
  await idle();
  const car = page.locator('.ewcar', { hasText: `Slide A ${run}` });
  await car.waitFor();
  await car.getByRole('button', { name: /^(next slide|nächste folie)$/i }).click();
  await car.locator('.ewcar-slide:not([hidden])', { hasText: `Slide B ${run}` }).waitFor();
  await a11y('carousel');
  const btn = page.getByRole('button', { name: `Mega ${run}` });
  await btn.click();
  await page.locator('.ewmm-panel:not([hidden])').waitFor();
  assert.equal(await btn.getAttribute('aria-expanded'), 'true');
  await a11y('mega menu');
  await page.keyboard.press('Escape');
  await page.waitForFunction(() => !document.querySelector('.ewmm-panel:not([hidden])'));
  await call('DELETE', `/api/v1/x/core.menu/menus/${m.id}`);
  await call('DELETE', `/api/v1/x/core.carousel/carousels/${c.id}`);
  // administration pages
  for (const section of ['carousels', 'reactions']) {
    await page.goto(`${BASE}/app/admin/${section}`);
    await idle();
    await page.waitForSelector('.ew-admin-panel h1');
    await a11y(`admin/${section}`);
  }
});

test('page not found: suggestions', async () => {
  await page.goto(`${BASE}/nowhere-${run}/m11-page-${run}`);
  await idle();
  await page.locator('#ew-nf-sugg').waitFor();
  await a11y('page not found with suggestions');
});

test('switch language', async () => {
  await page.goto(BASE + '/');
  await idle();
  await page.locator('.ew-lang select').selectOption('de');
  await page.waitForFunction(() => document.documentElement.lang === 'de');
  assert.equal(await page.locator('a.ew-skip').textContent(), 'Zum Inhalt springen');
  await page.getByRole('button', { name: 'Suchen' }).waitFor({ timeout: 5000 }).catch(() => assert.fail('header widgets translated'));
  // focus returns to the language selector once the header has been re-rendered
  await page.waitForFunction(() => document.activeElement?.closest('.ew-lang') !== null, null, { timeout: 5000 })
    .catch(() => assert.fail('focus stays on the language selector'));
});

test('a further site on its own host name: separate content, shared account', async () => {
  const name = `e2e${run}`.replace(/[^a-z0-9]/g, '');
  const host = `${name}.localhost`;
  const other = new URL(BASE);
  other.hostname = host;
  await page.goto(`${BASE}/app/admin/sites`);
  await idle();
  await page.getByRole('button', { name: /^(New site|Neue Site)$/ }).click();
  const dlg = page.getByRole('dialog');
  await dlg.getByLabel(/^Name/).fill(name);
  await dlg.getByLabel(/^(Title|Titel)/).fill(`E2E ${run}`);
  await dlg.getByLabel(/^(Host names|Hostnamen)/).fill(host);
  await a11y('new site dialog');
  await dlg.getByRole('button', { name: /^(Save|Speichern)$/ }).click();
  await page.getByRole('cell', { name: host }).waitFor();
  // the new site answers on its host name, as a separate wiki (no session yet)
  await page.goto(other.origin + '/app/login');
  await idle();
  await page.getByLabel(/user ?name|benutzername/i).fill(USER);
  await page.getByLabel(/^(password|passwort)/i).fill(PASSWORD);
  await page.locator('form.ew-login button[type=submit]').click();
  await page.waitForSelector('.ew-user-menu');
  const site = await page.evaluate(async () => (await __e2eFetch('/api/v1/site')).json());
  assert.equal(site.site, name, 'site of the host name');
  // pages of the main site do not exist here
  const hits = async (origin) => page.evaluate(async (u) => (await (await __e2eFetch(u, { credentials: 'include' })).json()).elements?.length ?? 0, `${origin}/api/v1/search?q=quokka${run}`);
  assert.equal(await hits(other.origin), 0, 'content of another site is not visible');
  await a11y('further site');
  // back on the main site: delete it
  await page.goto(`${BASE}/app/admin/sites`);
  await idle();
  await page.getByRole('button', { name: new RegExp(`^(Delete|Löschen): E2E ${run}$`) }).click();
  await page.getByRole('dialog').getByRole('button', { name: /^(Delete|Löschen)$/ }).click();
  await page.getByRole('cell', { name: host }).waitFor({ state: 'detached' });
});

test('images in pages in several sizes: set in the settings, the browser takes a smaller one, the page keeps the room', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Sizes ${run}` } })).id;
  const pic = await page.evaluate(async ([c]) => {
    const cv = document.createElement('canvas'); cv.width = 1200; cv.height = 300;
    const x = cv.getContext('2d'); x.fillStyle = '#3366aa'; x.fillRect(0, 0, 1200, 300);
    const b = await new Promise((r) => cv.toBlob(r, 'image/png'));
    const fd = new FormData();
    fd.append('meta', JSON.stringify({ category_id: c, title: 'Wide', alt: 'A wide blue area' }));
    fd.append('file', new File([b], 'wide.png', { type: 'image/png' }));
    const r = await __e2eFetch('/api/v1/media', { method: 'POST', body: fd, headers: { 'X-Requested-With': 'ewiki' } });
    return (await r.json()).id;
  }, [cat]);
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Wide ${run}`, body: { format: 'html', source: `<p><img src="/api/v1/media/${pic}/view" alt="A wide blue area"></p>` } });
  const before = (await call('GET', '/api/v1/admin/settings')).config.media ?? {};
  try {
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    const widths = page.getByLabel(/^(sizes of images in pages|größen der bilder in seiten)/i);
    await widths.fill('300, 600');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).first().click();
    await page.locator('.ew-toasts', { hasText: /saved|gespeichert/i }).first().waitFor();
    assert.deepEqual((await call('GET', '/api/v1/admin/settings')).config.media.image_widths, [300, 600]);
    // a narrow window: the browser loads a smaller size; width and height keep the room
    const size = page.viewportSize();
    try {
      await page.setViewportSize({ width: 390, height: 800 });
      await page.goto(`${BASE}/e/${el.id}`);
      await idle();
      const img = page.locator('.ew-content img[alt="A wide blue area"]');
      await img.waitFor();
      assert.equal(await img.getAttribute('width'), '1200');
      assert.equal(await img.getAttribute('height'), '300');
      assert.match(await img.getAttribute('srcset'), new RegExp(`/api/v1/media/${pic}/view\\?w=300 300w, /api/v1/media/${pic}/view\\?w=600 600w, /api/v1/media/${pic}/view 1200w`));
      await page.waitForFunction((n) => { const i = document.querySelector(`.ew-content img[alt="A wide blue area"]`); return i && i.complete && i.naturalWidth > 0 && n; }, true);
      const shown = await img.evaluate((i) => ({ current: i.currentSrc, natural: i.naturalWidth }));
      assert.match(shown.current, /\?w=(300|600)$/, `a smaller size: ${shown.current}`);
      assert.ok(shown.natural < 1200, `loaded ${shown.natural} pixels wide`);
    } finally {
      await page.setViewportSize(size);
    }
    // a wrong entry is refused with a message (the 400 is expected)
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    const logged = errors.length;
    await page.getByLabel(/^(sizes of images in pages|größen der bilder in seiten)/i).fill('600, 300');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).first().click();
    await page.locator('.ew-form-alert, .ew-toast', { hasText: /image_widths/ }).first().waitFor();
    errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 400/.test(e)));
  } finally {
    await call('PUT', '/api/v1/admin/settings', { media: { ...before, image_widths: before.image_widths ?? [] } });
    await call('DELETE', `/api/v1/elements/${el.id}`);
  }
});

test('e-mail addresses in pages: hidden in the HTML, shown as written in the browser, also for guests and screen readers', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Contact ${run}` } })).id;
  await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'guest', permissions: 1 });
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Contact ${run}`,
    body: { format: 'html', source: `<p>Write to <a href="mailto:office${run}@example.com?subject=Hello">the office</a> or desk${run}@example.com.</p>` } });
  try {
    const raw = await call('GET', `/api/v1/elements/${el.id}`);
    assert.ok(!raw.html.includes(`@example.com`), 'no address in the HTML');
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    const link = page.getByRole('link', { name: 'the office' });
    await link.waitFor();
    assert.equal(await link.getAttribute('href'), `mailto:office${run}@example.com?subject=Hello`);
    await page.locator('.ew-content', { hasText: `desk${run}@example.com` }).first().waitFor();
    assert.equal(await page.locator('.ew-content [data-ew-mail]').count(), 0, 'all restored');
    await a11y('page with e-mail addresses');
    // guests (a contact page for everybody) see the addresses as written too
    const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 } });
    const g = await ctx.newPage();
    try {
      await g.goto(`${BASE}/e/${el.id}`);
      // the page for guests comes first; the wiki then shows the content with the addresses
      await g.waitForFunction(() => !!document.querySelector('.ew-content a[href^="mailto:"]'));
      const gl = g.getByRole('link', { name: 'the office' });
      assert.equal(await gl.getAttribute('href'), `mailto:office${run}@example.com?subject=Hello`);
      await g.locator('.ew-content', { hasText: `desk${run}@example.com` }).first().waitFor();
    } finally {
      await ctx.close();
    }
  } finally {
    await call('DELETE', `/api/v1/elements/${el.id}`);
    await call('DELETE', `/api/v1/categories/${cat}`);
  }
});

test('a view of an SDK plugin on the page of a file: read with the rights of the person', async () => {
  await page.goto(`${BASE}/app/media`);
  await idle();
  await page.locator('.ew-media-toolbar').getByRole('button', { name: /^(Upload|Hochladen)$/ }).click();
  const dlg = page.getByRole('dialog');
  await dlg.locator('input[type=file]').setInputFiles({ name: `lines-${run}.txt`, mimeType: 'text/plain', buffer: Buffer.from('one\ntwo\nthree\n') });
  // the first category the user may add files to is preselected
  await dlg.locator('.ew-catpick-value').first().filter({ hasText: /\S/ }).waitFor();
  await dlg.getByLabel(/^(Title|Titel)/).fill(`Lines ${run}`);
  await dlg.locator('form').getByRole('button', { name: /^(Upload|Hochladen)$/ }).click();
  const tile = page.getByRole('button', { name: new RegExp(`^Lines ${run}`) });
  await tile.waitFor();
  await tile.click();
  const details = page.getByRole('dialog', { name: `Lines ${run}` });
  await details.getByRole('heading', { name: /^(views of extensions|ansichten von erweiterungen)$/i }).waitFor();
  await details.getByRole('button', { name: /^(lines \(example plugin\)|zeilen \(beispiel-plugin\))$/i }).click();
  await details.getByText(/^(the file has 3 lines\. the first ones:|die datei hat 3 zeilen\. die ersten:)$/i).waitFor();
  await a11y('a view of an SDK plugin for a file');
  await page.keyboard.press('Escape');
  await details.waitFor({ state: 'detached' });
});

test('media library: files of every source with their places, filter by source', async () => {
  await page.goto(`${BASE}/app/media`);
  await idle();
  const space = await firstSpace();
  const cat = await call('POST', '/api/v1/categories', { parent_id: space.id, titles: { en: `Sources ${run}` } });
  const up = async (name, text) => (await page.request.post(`${BASE}/api/v1/files`, { headers: { 'X-Requested-With': 'ewiki' },
    multipart: { file: { name, mimeType: 'text/plain', buffer: Buffer.from(text) } } })).json();
  const att = await up(`attached-${run}.txt`, `attached ${run}`);
  const drafted = await up(`drafted-${run}.txt`, `drafted ${run}`);
  const el = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'core.attachment', title: `Attached ${run}`, body: { file: { hash: att.hash, name: att.name } } });
  const draft = await call('POST', '/api/v1/drafts', { category_id: cat.id, type: 'core.attachment', title: `Drafted ${run}`, body: { file: { hash: drafted.hash, name: drafted.name } } });
  await page.goto(`${BASE}/app/media?category=${cat.id}`);
  await idle();
  const attTile = page.getByRole('button', { name: new RegExp(`^attached-${run}\\.txt`) });
  const draftTile = page.getByRole('button', { name: new RegExp(`^drafted-${run}\\.txt`) });
  await attTile.waitFor();
  await draftTile.waitFor();
  // the source is shown as text on the tile
  await attTile.getByText(/^(Attachment|Anhang)$/).waitFor();
  await draftTile.getByText(/^(Draft|Entwurf)$/).waitFor();
  await a11y('media library with files of every source');
  // only drafts: the attachment goes, the draft stays (keyboard)
  const sources = page.getByRole('group', { name: /^(Source|Quelle)$/ });
  for (const name of [/^(Media library|Medienbibliothek)$/, /^(Attachment|Anhang)$/, /^(Page|Seite)$/]) {
    await sources.getByRole('checkbox', { name }).focus();
    await page.keyboard.press('Space');
  }
  await attTile.waitFor({ state: 'detached' });
  await draftTile.waitFor();
  await sources.getByRole('checkbox', { name: /^(Attachment|Anhang)$/ }).check();
  // the details name the places; the link leads there
  await attTile.click();
  const det = page.getByRole('dialog', { name: `attached-${run}.txt` });
  await det.getByRole('heading', { name: /^(Where the file is used|Wo die Datei vorkommt)$/ }).waitFor();
  await det.getByRole('link', { name: /^(Open the file|Datei öffnen)$/ }).waitFor();
  await a11y('details of a file of an attachment');
  await det.getByRole('link', { name: `Attached ${run}` }).click();
  await page.waitForURL(new RegExp(`/e/${el.id}$`));
  await call('DELETE', `/api/v1/drafts/${draft.id}`);
});

test('media library: upload with rights options, details, image editor', async () => {
  const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAgAAAAGCAIAAABxZ0isAAAAXUlEQVR4nAXBMQEAMAgEsVfCjIiKYK6SV3IzIiqCGUVNJBHiiCssEE+skJJITnITJyQv2UQqojjFLVxQvGILyYQ55hobzDNrpCaa09zGDc1rtpGGGM5wBw8Mb9jhA/3OQpEMoO8GAAAAAElFTkSuQmCC', 'base64');
  await page.goto(`${BASE}/app/media`);
  await idle();
  await a11y('media library');
  await page.locator('.ew-media-toolbar').getByRole('button', { name: /^(Upload|Hochladen)$/ }).click();
  const dlg = page.getByRole('dialog');
  await dlg.locator('input[type=file]').setInputFiles({ name: `pic-${run}.png`, mimeType: 'image/png', buffer: png });
  // the first category the user may add files to is preselected
  await dlg.locator('.ew-catpick-value').first().filter({ hasText: /\S/ }).waitFor();
  await dlg.getByLabel(/^(Title|Titel)/).fill(`Pic ${run}`);
  await dlg.getByLabel(/^(Alternative text|Alternativtext)/).fill('Coloured test pattern');
  await dlg.getByLabel(/^(Watermark|Wasserzeichen)$/).selectOption('viewer_view');
  await a11y('upload dialog');
  await dlg.locator('form').getByRole('button', { name: /^(Upload|Hochladen)$/ }).click();
  const tile = page.getByRole('button', { name: new RegExp(`^Pic ${run}`) });
  await tile.waitFor();
  await tile.click();
  const details = page.getByRole('dialog', { name: `Pic ${run}` });
  await details.getByRole('button', { name: /^(Edit image|Bild bearbeiten)$/ }).waitFor();
  await a11y('media details');
  await details.getByRole('button', { name: /^(Edit image|Bild bearbeiten)$/ }).click();
  const editor = page.getByRole('dialog', { name: /(Edit image|Bild bearbeiten):/ });
  await editor.getByRole('button', { name: /^(Rotate right|Nach rechts drehen)$/ }).click();
  // a fixed aspect ratio: the height follows the width
  await editor.getByLabel(/^(aspect ratio|seitenverhältnis)$/i).selectOption('16:9');
  await editor.getByLabel(/^(width|breite)$/i).first().fill('32');
  assert.equal(await editor.getByLabel(/^(height|höhe)$/i).first().inputValue(), '18');
  // the original ratio: of the image as it is now (6×8 after turning right)
  await editor.getByLabel(/^(aspect ratio|seitenverhältnis)$/i).selectOption('original');
  await editor.getByLabel(/^(width|breite)$/i).first().fill('30');
  assert.equal(await editor.getByLabel(/^(height|höhe)$/i).first().inputValue(), '40');
  await editor.getByLabel(/^(aspect ratio|seitenverhältnis)$/i).selectOption('');
  // a free angle: out of range refused, 45 degrees turned (6×8 → 10×10)
  await editor.getByLabel(/^(angle in degrees|winkel in grad)/i).fill('200');
  await editor.getByRole('button', { name: /^(rotate by the angle|um den winkel drehen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /from -180 to 180|von -180 bis 180/i }).first().waitFor();
  await editor.getByLabel(/^(angle in degrees|winkel in grad)/i).fill('45');
  await editor.getByRole('button', { name: /^(rotate by the angle|um den winkel drehen)$/i }).click();
  await a11y('image editor');
  await editor.getByRole('button', { name: /^(Save as new version|Als neue Version speichern)$/ }).click();
  await editor.waitFor({ state: 'detached' });
  // version 2, turned right (6×8) and by 45 degrees: 10×10
  await details.getByText(/10×10/).first().waitFor();
  const inner = () => page.getByRole('dialog').last();
  // texts
  await details.getByRole('button', { name: /^(edit texts|texte bearbeiten)$/i }).click();
  await inner().getByLabel(/^(title|titel)/i).fill(`Pic renamed ${run}`);
  await inner().getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /^(saved\.|gespeichert\.)$/i }).first().waitFor();
  // the dialog is named after the new title (heading and accessible name)
  const det = page.getByRole('dialog', { name: `Pic renamed ${run}` });
  await det.waitFor();
  // version 1 back (as a new version): 8×6 again
  await det.getByRole('button', { name: /^(restore|wiederherstellen)$/i }).last().click();
  await page.locator('.ew-toast', { hasText: /version restored|version wiederhergestellt/i }).first().waitFor();
  await det.getByText(/8×6/).first().waitFor();
  // a new version uploaded
  await det.getByRole('button', { name: /^(upload a new version|neue version hochladen)$/i }).click();
  await inner().locator('input[type=file]').setInputFiles({ name: `pic-${run}.png`, mimeType: 'image/png', buffer: png });
  await inner().locator('form').getByRole('button', { name: /^(upload|hochladen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /saved as version 4|als version 4 gespeichert/i }).first().waitFor();
  // own rights for this file, then shown again in the settings
  await det.getByRole('button', { name: /^(rights and protection|rechte und schutz)$/i }).click();
  await inner().getByRole('checkbox', { name: /^(own rights for this file|eigene rechte für diese datei)/i }).check();
  await inner().getByRole('button', { name: /^(save|speichern)$/i }).click();
  await det.getByRole('button', { name: /^(rights and protection|rechte und schutz)$/i }).click();
  await inner().getByRole('checkbox', { name: /^(own rights for this file|eigene rechte für diese datei)/i }).waitFor();
  assert.equal(await inner().getByRole('checkbox', { name: /^(own rights for this file|eigene rechte für diese datei)/i }).isChecked(), true);
  await a11y('media rights');
  await inner().getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
  // make an area unreadable, then delete the older versions that still show it
  await det.getByRole('button', { name: /^(Edit image|Bild bearbeiten)$/ }).click();
  const ed2 = page.getByRole('dialog', { name: /(Edit image|Bild bearbeiten):/ });
  await ed2.getByLabel('X', { exact: true }).fill('0');
  await ed2.getByLabel('Y', { exact: true }).fill('0');
  await ed2.getByLabel(/^(Width|Breite)$/).fill('4');
  await ed2.getByLabel(/^(Height|Höhe)$/).fill('3');
  await ed2.getByLabel(/^(How|Wie)$/).selectOption('fill');
  await ed2.getByRole('button', { name: /^(Make the area unreadable|Bereich unkenntlich machen)$/ }).click();
  await ed2.getByRole('listitem').filter({ hasText: /^(Make unreadable|Unkenntlich machen)$/ }).waitFor();
  await a11y('image editor: make unreadable');
  await ed2.getByRole('button', { name: /^(Save as new version|Als neue Version speichern)$/ }).click();
  // right after saving: delete the older versions (they still show the original)
  const ask = page.getByRole('dialog').last();
  await ask.getByText(/still show what you made unreadable|zeigen noch, was Sie unkenntlich gemacht haben/).waitFor();
  await ask.getByRole('button', { name: /^(Delete older versions|Ältere Versionen löschen)$/ }).click();
  await page.locator('.ew-toast', { hasText: /^(4 older versions deleted\.|4 ältere Versionen gelöscht\.)/ }).first().waitFor();
  const det2 = page.getByRole('dialog', { name: `Pic renamed ${run}` });
  await det2.getByRole('button', { name: /^(restore|wiederherstellen)$/i }).first().waitFor({ state: 'detached' });
  assert.equal(await det2.getByRole('button', { name: /^(Delete older versions|Ältere Versionen löschen)$/ }).count(), 0);
  // download
  const dl = page.waitForEvent('download');
  await det2.getByRole('link', { name: /^(download|herunterladen)$/i }).click();
  assert.equal(readFileSync(await (await dl).path()).subarray(1, 4).toString(), 'PNG');
  // delete
  await det2.getByRole('button', { name: /^(delete|löschen)$/i }).click();
  await page.getByRole('dialog').last().getByRole('button', { name: /^(delete|löschen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /file deleted|datei gelöscht/i }).first().waitFor();
  await page.getByRole('button', { name: new RegExp(`^Pic renamed ${run}`) }).waitFor({ state: 'detached' });
});

test('office programs: default viewer setting, refusal without a configured server', async () => {
  await page.goto(`${BASE}/app/admin/settings`);
  await idle();
  const viewer = page.getByLabel(/^(Default viewer for files|Standard-Anzeige für Dateien)/);
  await viewer.waitFor();
  const options = await viewer.locator('option').evaluateAll((os) => os.map((o) => o.value));
  assert.ok(options.includes('internal') && options.includes('office.collabora'), `viewer options: ${options}`);
  // "always open externally" needs an office program as default
  const ext = page.getByLabel(/^(Always open files directly|Dateien immer direkt)/);
  assert.equal(await ext.isDisabled(), true);
  await viewer.selectOption('office.collabora');
  assert.equal(await ext.isDisabled(), false);
  await viewer.selectOption('internal');
  await a11y('settings with media');
  // a document; Collabora is active but has no server: the office page refuses with a message
  const id = await page.evaluate(async (name) => {
    const cats = await (await __e2eFetch('/api/v1/categories')).json();
    const fd = new FormData();
    fd.append('meta', JSON.stringify({ category_id: cats[0].id, title: name }));
    fd.append('file', new File(['PK not really a docx'], `${name}.docx`));
    const r = await __e2eFetch('/api/v1/media', { method: 'POST', body: fd, headers: { 'X-Requested-With': 'ewiki' } });
    return (await r.json()).id;
  }, `doc-${run}`);
  assert.ok(id > 0);
  await page.goto(`${BASE}/app/office/${id}?viewer=office.collabora`);
  await idle();
  await page.getByRole('alert').filter({ hasText: /./ }).first().waitFor();
  await a11y('office page refusal');
  await page.getByRole('button', { name: /^(Back|Zurück)$/ }).click();
});

test('demo content: create, browse accessibly, remove', async () => {
  await page.goto(`${BASE}/app/admin/demo`);
  await idle();
  await a11y('demo administration');
  await page.getByRole('button', { name: /^(Create demo|Demo anlegen)$/ }).click();
  await page.waitForURL(/\/demo$/, { timeout: 60000 });
  await idle();
  // the first page of the demo: the two areas
  await page.locator('main .ewl-iconbox a[href^="/c/"]').nth(1).waitFor();
  await a11y('demo home page');
  // the start page of the site is now the demo's page for visitors: what
  // the wiki can do, no path, the way into the tour
  await page.goto(`${BASE}/`);
  await idle();
  await page.locator('.ewl-iconbox').nth(11).waitFor();
  assert.equal(await page.locator('.ew-breadcrumbs').count(), 0);
  assert.equal(await page.locator('main h1').count(), 1);
  await a11y('demo start page');
  // … on the phone too
  const wide = page.viewportSize();
  await page.setViewportSize({ width: 390, height: 844 });
  try {
    await idle();
    await a11y('demo start page on the phone');
  } finally {
    await page.setViewportSize(wide);
  }
  // the first button leads into the example company
  await opens('c', () => page.locator('main a.ewl-cta[href^="/c/"]').first().click(), page);
  await idle();
  const company = new URL(page.url()).pathname;
  await a11y('demo company');
  // the menu of the demo
  for (const name of [/^(Tour|Rundgang)$/, /^(News|Neuigkeiten)$/]) {
    await page.goto(`${BASE}/demo`);
    await idle();
    await page.getByRole('navigation').getByRole('link', { name }).first().click();
    await idle();
    await a11y(`demo ${name}`);
  }
  // as administrator, every page of the demo opens without an error, is
  // accessible, and its editor opens (no "access denied" anywhere)
  const failed = [];
  const seen = new Set();
  const queue = ['/demo'];
  const editors = new Set();
  const inDemo = (p) => /^\/(demo|wiki\/demo)(\/|$|\?)|^\/(e|c)\/\d+$/.test(p);
  const errorTitle = /^(access denied|not found|something went wrong|zugriff verweigert|nicht gefunden|etwas ist schiefgelaufen)/i;
  while (queue.length && seen.size < 130) {
    const p = queue.shift();
    if (seen.has(p)) continue;
    seen.add(p);
    await page.goto(BASE + p);
    await idle();
    const h1 = (await page.locator('main h1').first().textContent().catch(() => '')) ?? '';
    if (errorTitle.test(h1.trim())) { failed.push(`${p}: ${h1}`); continue; }
    await a11y(`demo page ${p}`);
    // the large logo once, in the header (the small "e" may appear elsewhere)
    const logos = await page.locator('img[src*="/brand/logo"]:visible').count();
    if (logos > 1) failed.push(`${p}: the large logo ${logos} times`);
    const links = await page.$$eval('main a[href^="/"], header nav a[href^="/"]', (as) => as.map((a) => a.getAttribute('href') ?? ''));
    for (const l of links) {
      const path = l.split('#')[0];
      if (/\/edit(\?|$)/.test(path)) editors.add(path);
      else if (inDemo(path) && !seen.has(path)) queue.push(path);
    }
  }
  assert.ok(seen.size > 60, `demo pages visited: ${seen.size}`);
  // the property database always (the crawl above stops after 130 pages, in tree order)
  const db = (await call('GET', '/api/v1/elements?type=content.propdb&limit=5')).items[0];
  assert.ok(db, 'the demo has a property database');
  await page.goto(`${BASE}/e/${db.id}`);
  await idle();
  await a11y('demo property database');
  for (const p of [...editors].slice(0, 25)) {
    await page.goto(BASE + p);
    await idle();
    const h1 = (await page.locator('main h1').first().textContent().catch(() => '')) ?? '';
    if (errorTitle.test(h1.trim())) failed.push(`${p}: ${h1}`);
  }
  assert.deepEqual(failed, [], 'demo pages with errors');
  // the same pages in the dark colour scheme (the choice "dark" of the
  // person, also for the categories with their own template, e.g. the CMS
  // ones and the templates of data): every component takes its colours from the variables, axe checks
  // the contrast
  const uiBefore = (await call('GET', '/api/v1/admin/settings')).config.ui;
  await call('PUT', '/api/v1/admin/settings', { ui: { ...uiBefore, template: 'theme.wiki' } });
  await call('PUT', '/api/v1/scheme', { scheme: 'dark' });
  try {
    let dark = 0;
    let cms = 0;
    // (the start page of the site has the website template: a CMS page)
    for (const p of [...seen, '/', `/e/${db.id}`, ...[...editors].slice(0, 3)]) {
      await page.goto(BASE + p);
      await idle();
      // a template with light colours only stays light
      if (!(await page.evaluate(() => document.body.classList.contains('ewc-dark')))) continue;
      dark++;
      if (await page.locator('.ewcms-app').count()) cms++;
      await a11y(`dark: demo page ${p}`);
    }
    assert.ok(dark > 10, `demo pages checked in the dark scheme: ${dark}`);
    assert.ok(cms > 0, 'the CMS pages of the demo are checked in the dark scheme too');
  } finally {
    await call('PUT', '/api/v1/scheme', { scheme: '' });
    await call('PUT', '/api/v1/admin/settings', { ui: uiBefore });
  }
  // the carousel of the demo is placed for the start page of the company
  // only; elsewhere (the demo home, the tour) there is none
  await page.goto(`${BASE}/demo`);
  await idle();
  assert.equal(await page.locator('.ew-pos--content-top .ewcar-pos').count(), 0, 'no carousel on the tour');
  // one arrow per toggle in the tree of the side column
  const arrow = page.locator('.ew-sidebar-tree .ew-tree-toggle, aside .ew-tree-toggle').first();
  if (await arrow.count()) {
    assert.equal(await arrow.evaluate((b) => getComputedStyle(b, '::before').content), 'none', 'a single arrow in the tree');
  }
  await page.goto(BASE + company);
  await idle();
  await page.locator('.ew-pos--content-top .ewcar-pos').waitFor();
  await a11y('demo carousel');
  // the tour: from the first station to the last with "Next", each with
  // "Previous" (but the first), the station "Menus, placement and carousel"
  // explains where the carousel is
  await page.goto(`${BASE}/demo`);
  await idle();
  await page.locator('main .ewl-iconbox a[href^="/c/"]').nth(1).click();
  await idle();
  // the start page of the tour is its handbook: its contents lead to the first station
  await page.locator('.ewhb-toc a').first().click();
  await idle();
  let stations = 1;
  let explained = false;
  assert.equal(await page.locator('.ew-pagenav-prev').count(), 0, 'the first station has no previous one');
  for (;;) {
    if (await page.locator('main').getByText(/content-top/).count()) explained = true;
    const next = page.locator('.ew-pagenav-next');
    if (!(await next.count())) break;
    await next.click();
    await idle();
    stations++;
    assert.equal(await page.locator('.ew-pagenav-prev').count(), 1, `station ${stations} has a previous one`);
    assert.ok(stations < 60, 'the tour ends');
  }
  assert.ok(stations > 20, `stations walked through: ${stations}`);
  assert.ok(explained, 'a station explains where the carousel is');
  await a11y('demo last station');
  await page.goto(`${BASE}/app/admin/demo`);
  await idle();
  await page.getByRole('button', { name: /^(Remove demo|Demo entfernen)$/ }).click();
  await page.getByRole('dialog').getByRole('button', { name: /^(Remove demo|Demo entfernen)$/ }).click();
  await page.getByRole('button', { name: /^(Create demo|Demo anlegen)$/ }).waitFor();
  const res = await page.evaluate(async () => (await __e2eFetch('/api/v1/resolve?path=/demo')).status);
  assert.equal(res, 404);
});

test('light and dark: block, profile, guest cookie, no flash', async () => {
  await page.goto(BASE + '/');
  await idle();
  const before = (await call('GET', '/api/v1/placements/site')).placements;
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Schemes ${run}` } });
  await call('POST', `/api/v1/categories/${cat.id}/acl`, { subject_type: 'guest', permissions: 1 });
  const el = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'core.html', title: `Scheme page ${run}`, body: { format: 'markdown', source: 'Light and dark.\n' } });
  await call('PUT', '/api/v1/placements/site', { placements: [...before, { block: 'core.scheme', position: 'footer', sort: 99 }] });
  const group = (pg) => pg.getByRole('group', { name: /^(colour scheme|farbschema)$/i });
  const shown = (pg) => pg.evaluate(() => [document.documentElement.dataset.shown, document.body.classList.contains('ewc-dark')]);
  try {
    // a person: the default of the template (as the device is set; the browser is light)
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    const g = group(page);
    assert.equal(await g.getByRole('button', { name: /^auto$/i }).getAttribute('aria-pressed'), 'true', 'default: as the system');
    assert.deepEqual(await shown(page), ['light', false]);
    await g.getByRole('button', { name: /^(dark|dunkel)$/i }).click();
    await page.waitForFunction(() => document.body.classList.contains('ewc-dark'));
    assert.equal(await g.getByRole('button', { name: /^(dark|dunkel)$/i }).getAttribute('aria-pressed'), 'true');
    assert.equal((await call('GET', '/api/v1/me/prefs')).prefs.scheme, 'dark', 'kept in the personal settings');
    await a11y('scheme block, dark');
    // the page the server sends is already dark (no light flash while it loads)
    const html = await page.evaluate(async () => (await __e2eFetch('/')).text());
    assert.match(html, /<html[^>]* data-scheme="dark"/);
    await page.reload();
    await idle();
    assert.deepEqual(await shown(page), ['dark', true], 'dark after reloading');
    // the profile: back to the default of the template
    await page.goto(`${BASE}/app/profile`);
    await idle();
    const sel = page.getByRole('combobox', { name: /^(colour scheme|farbschema)$/i });
    assert.equal(await sel.inputValue(), 'dark');
    await a11y('profile with the colour scheme, dark');
    await sel.selectOption('');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).first().click();
    await page.locator('.ew-toast', { hasText: /^(saved|gespeichert)/i }).first().waitFor();
    assert.deepEqual(await shown(page), ['light', false], 'the default again');
    assert.equal((await call('GET', '/api/v1/me/prefs')).prefs.scheme, undefined);

    // a guest whose device is dark: dark by default; the choice is kept in a cookie
    const guest = await browser.newContext({ viewport: { width: 1280, height: 900 }, colorScheme: 'dark', bypassCSP: true });
    try {
      const gp = await guest.newPage();
      await gp.goto(`${BASE}/e/${el.id}`);
      await group(gp).waitFor();
      assert.deepEqual(await shown(gp), ['dark', true], 'guest: as the device is set');
      await a11y('guest page, dark device', gp);
      await group(gp).getByRole('button', { name: /^(light|hell)$/i }).click();
      await gp.waitForFunction(() => !document.body.classList.contains('ewc-dark'));
      const cookie = (await guest.cookies()).find((c) => c.name === 'ewiki_scheme');
      assert.ok(cookie && cookie.value === 'light' && cookie.httpOnly && cookie.sameSite === 'Lax', `guest cookie: ${JSON.stringify(cookie)}`);
      await gp.reload();
      await group(gp).waitFor();
      assert.deepEqual(await shown(gp), ['light', false], 'guest: light after reloading');
      assert.equal(await gp.evaluate(() => document.documentElement.dataset.schemeChoice), 'light');
    } finally {
      await guest.close();
    }
  } finally {
    await call('PUT', '/api/v1/scheme', { scheme: '' });
    await call('PUT', '/api/v1/placements/site', { placements: before });
  }
});

test('marks of the product: favicon, the logo in the header, powered by, no seal without a license', async () => {
  await page.goto(BASE + '/');
  await idle();
  for (const [p, type] of [['/favicon.ico', /icon/], ['/apple-touch-icon.png', /png/], ['/brand/mark.webp', /webp/], ['/brand/seal.webp', /webp/], ['/brand/logo-ink.webp', /webp/]]) {
    const r = await page.request.get(BASE + p);
    assert.equal(r.status(), 200, p);
    assert.match(r.headers()['content-type'] ?? '', type, p);
    assert.match(r.headers()['cache-control'] ?? '', /max-age=86400/, p);
  }
  assert.equal(await page.locator('link[rel="icon"]').getAttribute('href'), '/favicon.ico');
  // the logo in the header (no own logo set): named "Enterprise Wiki", or
  // decorative with the name of the site next to it
  const brandLink = page.locator('header a[href="/"]:has(img[src="/brand/logo.webp"])').first();
  const logo = brandLink.locator('img');
  assert.ok(await logo.evaluate((i) => i.complete && i.naturalWidth > 0), 'the logo is loaded');
  const siteName = (await call('GET', '/api/v1/site')).name;
  const linkName = siteName === 'Enterprise Wiki' ? await logo.getAttribute('alt') : await brandLink.innerText();
  assert.equal(linkName.trim(), siteName, 'the link to the start page is named after the site');
  assert.equal(await logo.getAttribute('alt'), siteName === 'Enterprise Wiki' ? 'Enterprise Wiki' : '');
  // powered by: the "e" and the text; the seal only with a valid license (none here)
  const powered = page.locator('.ew-powered').first();
  assert.match(await powered.innerText(), /enterprise wiki/i);
  assert.equal(await powered.locator('img[src="/brand/mark.webp"]').count(), 1);
  assert.equal(await page.locator('img[src="/brand/seal.webp"]').count(), 0, 'no seal without a license');
  assert.equal((await call('GET', '/api/v1/site')).licensed, false);
  // on paper: the grey logo (with the name of the site); on screen hidden
  const pb = page.locator('.ew-print-brand');
  assert.equal(await pb.isVisible(), false);
  await page.emulateMedia({ media: 'print' });
  try {
    assert.equal(await pb.isVisible(), true, 'printed brand');
    assert.equal(await pb.locator('img').getAttribute('src'), '/brand/logo-ink.webp');
  } finally {
    await page.emulateMedia({ media: 'screen' });
  }
  // administration: the active item carries the "e"; no seal without a license
  await page.goto(BASE + '/app/admin/license');
  await idle();
  const cur = page.locator('.ew-adminnav-panel a[aria-current="page"]');
  assert.match(await cur.evaluate((a) => getComputedStyle(a).backgroundImage), /brand\/mark\.webp/);
  assert.equal(await page.locator('.ew-admin-seal, .ew-license-seal').count(), 0);
  await a11y('administration with the marks');
});

test('keys and certificates: the inventory with the quantum traffic light, in the security menu, light and dark', async () => {
  await page.goto(`${BASE}/app/admin/keys`);
  await idle();
  await page.getByRole('heading', { level: 1, name: /^(keys and certificates|schlüssel und zertifikate)$/i }).waitFor();
  // the light in words (never colour alone), the vault and the license key listed
  const vault = page.locator('tr[data-key="core/vault"]');
  await vault.waitFor();
  // the browser tests run with the vault in the mode pq (scripts/precheck.sh, CI)
  assert.match(await vault.innerText(), /ML-KEM-1024/);
  assert.match(await vault.innerText(), /green|grün/i);
  const lic = page.locator('tr[data-key="core/license@1"]');
  assert.match(await lic.innerText(), /yellow|gelb/i);
  assert.match(await lic.innerText(), /Ed25519/);
  await page.getByRole('status').filter({ hasText: /\d+ (red|rot)/i }).waitFor();
  // the inventory as a CBOM (CycloneDX 1.7) for the tools of an organisation
  const [cbom] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name: /^(download as cbom|als cbom herunterladen)$/i }).click()]);
  const bom = JSON.parse(readFileSync(await cbom.path(), 'utf8'));
  assert.equal(bom.bomFormat, 'CycloneDX');
  assert.equal(bom.specVersion, '1.7');
  assert.ok(bom.components.some((c) => c.name === 'core/vault'), 'the vault in the CBOM');
  assert.ok(bom.components.some((c) => c.bomRef === undefined && c['bom-ref'] === 'crypto/algorithm/ML-DSA-65'), 'the methods in the CBOM');
  // reachable from the menu of the administration
  await page.getByRole('button', { name: /^(security and privacy|sicherheit und datenschutz)/i }).click();
  await page.getByRole('link', { name: /^(keys and certificates|schlüssel und zertifikate)$/i }).waitFor();
  await page.keyboard.press('Escape');
  await a11y('keys and certificates');
  await a11yVariants('keys and certificates', '/app/admin/keys');
  // renewing the seal is a request, confirmed and approved with signatures
  // (K3b): a keeper (core.keys.manage) and an approver (core.keys.approve),
  // each with a passkey in a browser of their own
  const pw = 'Keys-Passw0rd-1!x';
  const settle = async (p) => {
    await p.waitForLoadState('networkidle');
    await p.waitForFunction(() => !document.querySelector('main[aria-busy="true"]'));
  };
  const person = async (n, perms) => {
    const u = await call('POST', '/api/v1/admin/users', { username: `${n}${run}`, password: pw, display_name: `${n} ${run}` });
    const role = await call('POST', '/api/v1/admin/roles', { name: `Keys ${n} ${run}`, permissions: perms });
    await call('PUT', `/api/v1/admin/users/${u.id}`, { roles: [role.id] });
    const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
    const p = await ctx.newPage();
    p.on('pageerror', (e) => errors.push(`${n}: ${e.message}`));
    const cdp = await ctx.newCDPSession(p);
    await cdp.send('WebAuthn.enable');
    await cdp.send('WebAuthn.addVirtualAuthenticator', { options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } });
    await p.goto(BASE + '/app/login');
    await p.getByLabel(/user ?name|benutzername/i).fill(`${n}${run}`);
    await p.getByLabel(/^(password|passwort)/i).fill(pw);
    await p.keyboard.press('Enter');
    await p.waitForURL((url) => !url.pathname.startsWith('/app/login'));
    await p.goto(BASE + '/app/profile');
    await p.getByRole('button', { name: /^(add security key|sicherheitsschlüssel hinzufügen)$/i }).click();
    const kd = p.locator('dialog[open]');
    await kd.getByLabel(/^name/i).fill('Virtual');
    await kd.locator('button[type=submit]').click();
    await kd.waitFor({ state: 'detached' });
    return { ctx, p };
  };
  const keeper = await person('keeper', ['core.keys.manage']);
  const approver = await person('approver', ['core.keys.approve']);
  try {
    const kp = keeper.p;
    const ap = approver.p;
    const done = (p) => p.locator('.ew-toast', { hasText: /^(done|erledigt)\.?$/i }).first().waitFor();
    const waits = (p) => p.locator('.ew-toast', { hasText: /waits for approvals|wartet auf freigaben/i }).first().waitFor();
    const renew = async () => {
      await kp.goto(`${BASE}/app/admin/keys`);
      await settle(kp);
      const seal = kp.locator('tr[data-key^="core/seal@"]').filter({ has: kp.getByRole('button', { name: /^(renew|.*erneuern)/i }) });
      await seal.getByRole('button', { name: /^(renew|.*erneuern)/i }).click();
      await kp.locator('dialog[open]').getByRole('button', { name: /^(renew|erneuern)$/i }).click();
    };
    const policy = async (approvals) => {
      await kp.goto(`${BASE}/app/admin/keys`);
      await settle(kp);
      await kp.locator('tr[data-policy="core.keys.renew"]').getByRole('button', { name: /^(change|ändern)/i }).click();
      const pd = kp.locator('dialog[open]');
      await pd.getByLabel(/^(approvals of other people|freigaben anderer personen)/i).fill(String(approvals));
      return pd;
    };
    const approve = async () => {
      await ap.goto(`${BASE}/app/admin/keys`);
      await settle(ap);
      await ap.locator('[data-request][data-state="open"]').first().getByRole('button', { name: /^(approve with signature|mit signatur freigeben)/i }).click();
      await done(ap);
    };
    // single person (the default): the signed confirmation is enough; a new
    // version signs, the old one is retired
    await renew();
    await done(kp);
    await kp.goto(`${BASE}/app/admin/keys`);
    await settle(kp);
    await kp.locator('tr[data-key^="core/seal@"]', { hasText: /only verifies since|prüft nur noch seit/i }).first().waitFor();
    await kp.locator('[data-request][data-state="done"]').first().waitFor();
    assert.match(await kp.locator('tr[data-policy="core.keys.renew"]').innerText(), /everybody who may approve|alle, die schlüssel-aktionen freigeben/i);
    await a11y('approvals of key actions', kp);
    // four eyes: a stronger policy applies at once
    const pd = await policy(1);
    // who approves: nobody chosen means everybody with the permission
    await pd.getByRole('group', { name: /^(who approves|wer freigibt)$/i }).waitFor();
    await a11y('policy of a key action', kp);
    await pd.locator('button[type=submit]').click();
    await kp.locator('.ew-toast', { hasText: /policy saved|richtlinie gespeichert/i }).first().waitFor();
    // a request can be withdrawn while it waits
    await renew();
    await waits(kp);
    await kp.goto(`${BASE}/app/admin/keys`);
    await settle(kp);
    await kp.locator('[data-request][data-state="open"]').first().getByRole('button', { name: /^(withdraw|zurückziehen)/i }).click();
    await kp.locator('dialog[open]').getByRole('button', { name: /^(withdraw|zurückziehen)$/i }).click();
    await kp.locator('.ew-toast', { hasText: /request withdrawn|antrag zurückgezogen/i }).first().waitFor();
    await kp.locator('[data-request][data-state="cancelled"]').first().waitFor();
    // now a renewal waits for the approver, who approves it with a signature
    await renew();
    await waits(kp);
    await approve();
    await a11y('a request approved', ap);
    // the emergency code (K3c): made and split in the browser, shown once
    await kp.goto(`${BASE}/app/admin/keys`);
    await settle(kp);
    await kp.getByRole('button', { name: /^(make an emergency code|notfall-code anlegen)$/i }).click();
    const md = kp.locator('dialog[open]');
    await md.getByLabel(/^(number of shares|anzahl der teile)/i).fill('3');
    await md.getByLabel(/^(shares needed|nötige teile)/i).fill('2');
    await md.locator('button[type=submit]').click();
    const sharesDialog = kp.locator('dialog[open]', { has: kp.locator('.ew-share-code') });
    await sharesDialog.waitFor();
    const shares = await sharesDialog.locator('.ew-share-code').allInnerTexts();
    assert.equal(shares.length, 3);
    assert.match(shares[0], /^EWK1-2-1-/);
    await a11y('shares of the emergency code', kp);
    await sharesDialog.getByRole('button', { name: /^(i have printed the shares|ich habe die teile gedruckt)$/i }).click();
    await kp.getByRole('status').filter({ hasText: /2 (of|von) 3/ }).waitFor();
    // four eyes still apply: the renewal waits; two shares carry it out
    await renew();
    await waits(kp);
    await kp.goto(`${BASE}/app/admin/keys`);
    await settle(kp);
    await kp.locator('[data-request][data-state="open"]').first().getByRole('button', { name: /^(use the emergency code|notfall-code verwenden)/i }).click();
    const ud = kp.locator('dialog[open]');
    await ud.getByLabel(/^(shares|teile)/i).fill(`${shares[2].toLowerCase()}\n${shares[0]}`);
    await a11y('use the emergency code', kp);
    await ud.locator('button[type=submit]').click();
    await done(kp);
    await kp.getByRole('status').filter({ hasText: /no emergency code|keinen notfall-code/i }).waitFor();
    // the key backup (K4b): a request (single person by default), made once
    // by the person who asked, then checked by a test run
    const backupPart = kp.locator('section[aria-labelledby="ew-keys-backup-h"]');
    await backupPart.getByRole('note').filter({ hasText: /no backup|keine sicherung/i }).waitFor();
    const askBackup = async (shares) => {
      await backupPart.getByRole('button', { name: /^(ask for a backup|sicherung beantragen)$/i }).click();
      const bd = kp.locator('dialog[open]');
      if (shares) {
        await bd.getByLabel(/^(form|form)$/i).selectOption('shares');
        await bd.getByLabel(/^(number of shares|anzahl der teile)/i).fill('3');
        await bd.getByLabel(/^(shares needed|nötige teile)/i).fill('2');
      }
      await a11y('ask for a key backup', kp);
      await bd.locator('button[type=submit]').click();
      await done(kp);
      await backupPart.getByRole('button', { name: /^(make the backup|sicherung erstellen)$/i }).waitFor();
    };
    await askBackup(false);
    await backupPart.getByRole('button', { name: /^(make the backup|sicherung erstellen)$/i }).click();
    const bm = kp.locator('dialog[open]');
    const recovery = 'correct horse battery staple e2e';
    await bm.getByLabel(/^(recovery password|wiederherstellungs-passwort)/i).fill(recovery);
    await bm.getByLabel(/^(repeat the password|passwort wiederholen)/i).fill('another password e2e');
    await bm.locator('button[type=submit]').click();
    await bm.getByText(/passwords differ|passwörter sind verschieden/i).waitFor();
    await bm.getByLabel(/^(repeat the password|passwort wiederholen)/i).fill(recovery);
    await a11y('make a key backup', kp);
    const [backupFile] = await Promise.all([kp.waitForEvent('download'), bm.locator('button[type=submit]').click()]);
    const backupPath = await backupFile.path();
    const sealed = JSON.parse(readFileSync(backupPath, 'utf8'));
    assert.equal(sealed.kind, 'ewiki-key-backup');
    assert.equal(sealed.kdf, 'argon2id');
    assert.ok(!JSON.stringify(sealed).includes(recovery), 'no password in the backup');
    await backupPart.getByRole('status').filter({ hasText: /last backup|letzte sicherung/i }).waitFor();
    assert.equal(await backupPart.getByRole('button', { name: /^(make the backup|sicherung erstellen)$/i }).count(), 0, 'made once');
    // the test run with the file: a wrong password fails, the right one passes
    const testRun = async (fill) => {
      await backupPart.getByRole('button', { name: /^(test run|probelauf)$/i }).click();
      const td = kp.locator('dialog[open]');
      await fill(td);
      await td.locator('button[type=submit]').click();
      return td;
    };
    const wrong = await testRun(async (td) => {
      await td.getByLabel(/^(backup file|sicherungsdatei)/i).setInputFiles(backupPath);
      await td.getByLabel(/^(recovery password|wiederherstellungs-passwort)/i).fill('not the password at all');
    });
    await wrong.locator('.ew-form-error, [role=alert]').first().waitFor();
    await wrong.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
    await testRun(async (td) => {
      await td.getByLabel(/^(backup file|sicherungsdatei)/i).setInputFiles(backupPath);
      await td.getByLabel(/^(recovery password|wiederherstellungs-passwort)/i).fill(recovery);
      await a11y('test run of a key backup', kp);
    });
    await kp.locator('.ew-toast', { hasText: /test run passed|probelauf bestanden/i }).first().waitFor();
    await backupPart.getByRole('status').filter({ hasText: /test run passed|probelauf bestanden/i }).waitFor();
    // the second form: shares (2 of 3), shown once; two of them pass the test run
    await askBackup(true);
    await backupPart.getByRole('button', { name: /^(make the backup|sicherung erstellen)$/i }).click();
    await kp.locator('dialog[open] button[type=submit]').click();
    const backupShares = kp.locator('dialog[open]', { has: kp.locator('.ew-share-code') });
    await backupShares.waitFor();
    const bshares = await backupShares.locator('.ew-share-code').allInnerTexts();
    assert.equal(bshares.length, 3);
    assert.match(bshares[0], /^EWK1-2-1-/);
    await a11y('shares of the key backup', kp);
    await backupShares.getByRole('button', { name: /^(i have printed the shares|ich habe die teile gedruckt)$/i }).click();
    await testRun(async (td) => {
      await td.getByLabel(/^(or the shares|oder die teile)/i).fill(`${bshares[1]}\n${bshares[2]}`);
    });
    await kp.locator('.ew-toast', { hasText: /test run passed|probelauf bestanden/i }).first().waitFor();
    // back to a single person: weaker, so a request under the current policy
    const back = await policy(0);
    await back.locator('button[type=submit]').click();
    await waits(kp);
    await approve();
    const pols = await call('GET', '/api/v1/admin/keys/policies');
    assert.equal(pols.policies.find((x) => x.action === 'core.keys.renew').approvals, 0);
    // a fixed order: the steps one after the other, editable by keyboard
    const cd = await policy(0);
    await cd.getByLabel(/^(how approvals count|wie freigaben zählen)/i).selectOption('chain');
    await cd.getByRole('button', { name: /^(add a step|schritt hinzufügen)$/i }).click();
    await cd.getByRole('button', { name: /^(add a step|schritt hinzufügen)$/i }).click();
    await cd.getByLabel(/^(step 2|schritt 2)$/i).selectOption('roles');
    await cd.getByRole('button', { name: /^(move step 2 up|schritt 2 nach oben)$/i }).waitFor();
    assert.equal(await cd.getByLabel(/^(approvals of other people|freigaben anderer personen)/i).isVisible(), false, 'k of n fields hidden for a fixed order');
    await a11y('policy with a fixed order', kp);
    await cd.getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
    // a trust list (K2d): an authority added and removed through requests
    const caPem = readFileSync(smimeFiles('trust@example.com').ca, 'utf8');
    await kp.goto(`${BASE}/app/admin/keys`);
    await settle(kp);
    const mailList = kp.locator('[data-trust="core.mail"]');
    await mailList.getByRole('button', { name: /^(add an authority|zertifizierungsstelle hinzufügen)/i }).click();
    await kp.locator('dialog[open]').getByLabel(/^(certificate of the authority|zertifikat der zertifizierungsstelle)/i).fill(caPem);
    await kp.locator('dialog[open] button[type=submit]').click();
    await done(kp);
    await kp.goto(`${BASE}/app/admin/keys`);
    await settle(kp);
    await kp.locator('[data-trust="core.mail"]').getByRole('row', { name: /E2E S-MIME CA/ }).waitFor();
    await a11y('trust lists', kp);
    await kp.locator('[data-trust="core.mail"]').getByRole('button', { name: /^(remove|.*entfernen)/i }).click();
    await kp.locator('dialog[open]').getByRole('button', { name: /^(remove|entfernen)$/i }).click();
    await done(kp);
    await kp.goto(`${BASE}/app/admin/keys`);
    await settle(kp);
    await kp.locator('[data-trust="core.mail"]').getByText(/^(no authorities on this list|keine zertifizierungsstellen auf dieser liste)/i).waitFor();
  } finally {
    await keeper.ctx.close();
    await approver.ctx.close();
  }
  await page.goto(`${BASE}/app/admin/keys`);
  await idle();
  // the key log shows the renewal and its check finds the chain complete
  await page.getByRole('row', { name: /core\/seal@/ }).filter({ hasText: /renewed|erneuert/i }).first().waitFor();
  await page.getByRole('button', { name: /^(check the log|logbuch prüfen)$/i }).click();
  await page.getByRole('status').filter({ hasText: /complete and unchanged|vollständig und unverändert/i }).waitFor();
  await page.getByRole('status').filter({ hasText: /anchors checked|verankerungen geprüft/i }).waitFor();
  await a11y('key log');
  // time stamps of the checkpoints (anchor outside the wiki): set an
  // authority, see the pending checkpoints, try to stamp now (nothing
  // listens at that port: the error is shown at once), then switch it off
  const anchor = page.locator('section[aria-labelledby="ew-keys-anchor-h"]');
  await anchor.getByRole('status').filter({ hasText: /no time-stamping authority|kein zeitstempeldienst/i }).waitFor();
  await anchor.getByLabel(/^(address of the time-stamping authority|adresse des zeitstempeldienstes)/i).fill('http://127.0.0.1:9/');
  await anchor.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /time-stamping authority is saved|zeitstempeldienst ist gespeichert/i }).first().waitFor();
  await anchor.getByRole('status').filter({ hasText: /checkpoints with a time stamp|kontrollpunkte mit zeitstempel/i }).waitFor();
  await a11y('time stamps of the key log');
  await anchor.getByRole('button', { name: /^(stamp now|jetzt stempeln)$/i }).click();
  await page.locator('.ew-toast', { hasText: /last attempt failed|letzte versuch ist gescheitert/i }).first().waitFor();
  await anchor.getByRole('note').filter({ hasText: /last attempt failed|letzte versuch ist gescheitert/i }).waitFor();
  await anchor.getByLabel(/^(address of the time-stamping authority|adresse des zeitstempeldienstes)/i).fill('');
  await anchor.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await anchor.getByRole('status').filter({ hasText: /no time-stamping authority|kein zeitstempeldienst/i }).waitFor();
  // OpenTimestamps: calendars without a node are refused; with a node set,
  // the checkpoints wait to be submitted, anchoring now shows that the node
  // does not answer (nothing listens at that port); then switched off
  const ots = page.locator('section[aria-labelledby="ew-keys-ots-h"]');
  await ots.getByRole('status').filter({ hasText: /opentimestamps is off|opentimestamps ist ausgeschaltet/i }).waitFor();
  // the public suggestions fill calendars and explorers (not saved yet)
  await ots.getByRole('button', { name: /^(use the public suggestions|öffentliche vorschläge einsetzen)$/i }).click();
  assert.match(await ots.getByLabel(/^(block explorers|block-explorer)/i).inputValue(), /blockstream\.info\/api\nhttps:\/\/mempool\.space\/api/);
  await ots.getByLabel(/^(block explorers|block-explorer)/i).fill('');
  await ots.getByLabel(/^(calendars|kalender)/i).fill('http://127.0.0.1:9');
  const logged = errors.length; // the refused save is an expected 400
  await ots.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /need a bitcoin node|brauchen einen bitcoin-knoten/i }).first().waitFor();
  errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 400/.test(e)));
  await ots.getByLabel(/^(own bitcoin node|eigener bitcoin-knoten)/i).fill('http://127.0.0.1:9');
  await ots.getByLabel(/^(user of the node|benutzer des knotens)/i).fill('ewiki');
  await ots.getByLabel(/^(password of the node|passwort des knotens)/i).fill('example-only');
  await ots.getByLabel(/^(chain|kette)$/i).selectOption('regtest');
  await ots.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /opentimestamps settings are saved|opentimestamps-einstellungen sind gespeichert/i }).first().waitFor();
  await ots.getByRole('status').filter({ hasText: /not submitted yet|noch nicht eingereicht/i }).waitFor();
  assert.equal(await ots.getByLabel(/^(password of the node|passwort des knotens)/i).inputValue(), '********');
  await a11y('OpenTimestamps of the key log');
  await ots.getByRole('button', { name: /^(anchor now|jetzt verankern)$/i }).click();
  await ots.getByRole('note').filter({ hasText: /bitcoin node/i }).waitFor();
  await ots.getByLabel(/^(calendars|kalender)/i).fill('');
  await ots.getByLabel(/^(own bitcoin node|eigener bitcoin-knoten)/i).fill('');
  await ots.getByLabel(/^(password of the node|passwort des knotens)/i).fill('');
  await ots.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await ots.getByRole('status').filter({ hasText: /opentimestamps is off|opentimestamps ist ausgeschaltet/i }).waitFor();
  // storage with object lock: http elsewhere is refused; with a storage
  // set, anchoring now shows that it does not answer; then switched off
  const s3 = page.locator('section[aria-labelledby="ew-keys-s3-h"]');
  await s3.getByRole('status').filter({ hasText: /no storage with object lock|kein speicher mit objektsperre/i }).waitFor();
  await s3.getByLabel(/^(address of the storage|adresse des speichers)/i).fill('http://s3.example.com');
  await s3.getByLabel(/^bucket$/i).fill('key-log');
  const before400 = errors.length; // the refused save is an expected 400
  await s3.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /needs an https address|braucht eine https-adresse/i }).first().waitFor();
  errors.splice(before400, errors.length - before400, ...errors.slice(before400).filter((e) => !/status of 400/.test(e)));
  await s3.getByLabel(/^(address of the storage|adresse des speichers)/i).fill('http://127.0.0.1:9');
  await s3.getByLabel(/^(access key|zugangsschlüssel)$/i).fill('example-access');
  await s3.getByLabel(/^(secret access key|geheimer zugangsschlüssel)/i).fill('example-only');
  await s3.getByLabel(/^(retention in days|aufbewahrung in tagen)/i).fill('1');
  await s3.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /storage settings are saved|einstellungen des speichers sind gespeichert/i }).first().waitFor();
  await s3.getByRole('status').filter({ hasText: /not yet|noch nicht/i }).waitFor();
  assert.equal(await s3.getByLabel(/^(secret access key|geheimer zugangsschlüssel)/i).inputValue(), '********');
  await a11y('storage with object lock of the key log');
  await s3.getByRole('button', { name: /^(anchor now|jetzt verankern)$/i }).click();
  await s3.getByRole('note').filter({ hasText: /s3/i }).waitFor();
  await s3.getByLabel(/^(address of the storage|adresse des speichers)/i).fill('');
  await s3.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await s3.getByRole('status').filter({ hasText: /no storage with object lock|kein speicher mit objektsperre/i }).waitFor();
});

test('SAML key pairs: prepare a new one, switch to it, the previous one stays; light and dark', async () => {
  await page.goto(`${BASE}/app/admin/shibboleth`);
  await idle();
  const box = page.locator('section', { has: page.getByRole('heading', { name: /^(key pairs of the service provider|schlüsselpaare des dienstanbieters)$/i }) }).first();
  await box.waitFor();
  await box.getByRole('button', { name: /^(prepare a new key pair|neues schlüsselpaar vorbereiten)$/i }).click();
  await page.locator('.ew-toast', { hasText: /prepared and published|vorbereitet und in den metadaten/i }).first().waitFor();
  await box.getByText(/^(prepared \(in the metadata\)|vorbereitet \(in den metadaten\))$/i).waitFor();
  assert.match(await box.innerText(), /RSA-3072/);
  await a11y('SAML key pairs');
  await box.getByRole('button', { name: /^(use the new key pair now|neues schlüsselpaar jetzt verwenden)$/i }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(confirm|bestätigen|ok)$/i }).click();
  await page.locator('.ew-toast', { hasText: /is used now|wird jetzt verwendet/i }).first().waitFor();
  await box.getByText(/^(previous \(still decrypts\)|bisheriges \(entschlüsselt noch\))$/i).waitFor();
  assert.equal(await box.getByRole('button', { name: /^(use the new key pair now|neues schlüsselpaar jetzt verwenden)$/i }).count(), 0);
  await a11yVariants('SAML key pairs', '/app/admin/shibboleth');
});

test('spaces: own navigation, offered as template, new category from it, personal space, archive', async () => {
  // spaces are top-level categories (decisions of the project owner, 02.12.2026)
  await page.goto(BASE + '/');
  await idle();
  const top = await call('POST', '/api/v1/categories', { titles: { en: `Space ${run}`, de: `Bereich ${run}` } });
  await call('POST', '/api/v1/categories', { parent_id: top.id, titles: { en: 'Inside', de: 'Innen' } });
  // appearance and content (every category): own navigation with a shortcut, offered as template
  await page.goto(`${BASE}/c/${top.id}/settings?tab=appearance`);
  await idle();
  await page.getByLabel(/^(own navigation|eigene navigation)/i).check();
  await page.getByRole('button', { name: /^(add shortcut|verknüpfung hinzufügen)$/i }).click();
  await page.getByLabel(/^(label of shortcut 1|bezeichnung der verknüpfung 1)$/i).fill('Search');
  await page.getByLabel(/^(address of shortcut 1|adresse der verknüpfung 1)$/i).fill('/app/search');
  await page.getByLabel(/^(offer as template|als vorlage anbieten)/i).check();
  await page.evaluate(() => document.querySelectorAll('.ew-toast').forEach((e) => e.remove()));
  await saveSettings();
  await page.getByRole('tab', { name: /^(appearance|darstellung)/i, selected: true }).waitFor();
  await a11y('appearance and content of a category');
  const st = await call('GET', `/api/v1/categories/${top.id}/settings`);
  assert.equal(st.effective.own_tree, true, 'own navigation saved');
  assert.equal(st.own.is_template, true, 'offered as template');
  await page.goto(`${BASE}/c/${top.id}`);
  await idle();
  const nav = page.locator('.ew-space-nav');
  await nav.waitFor();
  assert.ok(await nav.getByRole('link', { name: 'Search' }).count(), 'shortcut in the space navigation');
  assert.ok(await nav.getByRole('link', { name: /^(.*Inside|.*Innen)$/ }).count(), 'subcategory in the space navigation');
  // a new category from the template, below another category
  const parent = await call('POST', '/api/v1/categories', { titles: { en: `Projects ${run}` } });
  await page.goto(`${BASE}/c/${parent.id}`);
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') await edit.click();
  await idle();
  await page.getByRole('button', { name: /new subcategory|neue unterkategorie/i }).click();
  const dialog = page.locator('dialog[open]');
  await dialog.getByLabel(/^(from template|aus vorlage)/i).selectOption(String(top.id)); // (by its id: the label follows the language)
  await dialog.getByLabel(/^(title|titel)/i).first().fill(`From template ${run}`);
  await a11y('new category from a template');
  // (the address of the parent may already be readable: wait until it changes)
  const atParent = new URL(page.url()).pathname;
  await dialog.getByRole('button', { name: /^(create|erstellen)$/i }).click();
  await page.waitForURL((u) => u.pathname !== atParent);
  await idle();
  const made = (await call('GET', `/api/v1/categories?parent=${parent.id}`)).find((c) => c.titles.en === `From template ${run}`);
  assert.ok(made, 'the category from the template');
  assert.equal((await call('GET', `/api/v1/categories?parent=${made.id}`)).length, 1, 'with the subcategory of the template');
  assert.equal((await call('GET', `/api/v1/categories/${made.id}/settings`)).own.own_tree, true, 'with the settings of the template');
  // the personal space: user menu, in the category Personal
  const atMade = new URL(page.url()).pathname;
  await page.locator('.ew-user-btn').click();
  await page.getByRole('button', { name: /^(my personal space|mein persönlicher bereich)$/i }).click();
  await page.waitForURL((u) => u.pathname !== atMade);
  await idle();
  const own = await call('POST', '/api/v1/spaces/personal');
  const root = (await call('GET', '/api/v1/categories?parent=0')).find((c) => c.personal_root);
  assert.ok(root && own.parent_id === root.id, 'the personal space lies in the category Personal');
  await page.locator('main h1').waitFor();
  // archive and restore
  await page.goto(`${BASE}/c/${top.id}/settings`);
  await idle();
  await page.getByRole('button', { name: /^(archive|archivieren)$/i }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(archive|archivieren)$/i }).click();
  await page.getByRole('button', { name: /^(restore|wiederherstellen)$/i }).waitFor();
  await page.goto(`${BASE}/c/${top.id}`);
  await idle();
  await page.locator('.ew-archived').waitFor();
  await a11y('archived space');
  await call('POST', `/api/v1/categories/${top.id}/archive`, { archived: false });
  await call('PUT', `/api/v1/categories/${top.id}/template`, { offered: false });
});

test('webhooks: create with a signing key, signed test delivery, deliveries, send again, edit, delete', async () => {
  // a receiver of the test: internal addresses need webhooks.allow_private,
  // set on the server for the browser tests (ci.yml); the wiki refuses them otherwise
  const got = [];
  const server = http.createServer((req, res) => {
    let body = '';
    req.on('data', (c) => { body += c; });
    req.on('end', () => { got.push({ headers: req.headers, body }); res.writeHead(204).end(); });
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const target = `http://127.0.0.1:${server.address().port}/hook`;
  const toastOn = (re) => page.locator('.ew-toast', { hasText: re }).first().waitFor();
  const dialog = () => page.getByRole('dialog');
  const name = `Hook ${run}`;
  const delivered = async (n) => {
    const deadline = Date.now() + 20000;
    while (got.length < n && Date.now() < deadline) await page.waitForTimeout(100);
    assert.ok(got.length >= n, `delivery ${n} arrived`);
    return got[n - 1];
  };
  try {
    await page.goto(`${BASE}/app/admin/webhooks`);
    await idle();
    await a11y('webhooks');
    await page.getByRole('button', { name: /^(new webhook|neuer webhook)$/i }).click();
    await dialog().getByLabel(/^name/i).fill(name);
    await dialog().getByLabel(/^(address \(url\)|adresse \(url\))/i).fill(target);
    // a signing key is offered for the JSON format
    await dialog().getByLabel(/^format/i).selectOption('json');
    await dialog().getByLabel(/^(signing key|signaturschlüssel)/i).selectOption('generate');
    await dialog().getByRole('button', { name: /^(save|speichern)$/i }).click();
    await toastOn(/webhook saved|webhook gespeichert/i);
    // the key is shown once
    const shown = await page.getByRole('dialog').locator('code').innerText();
    const key = /([0-9a-f]{32,})\s*$/.exec(shown)?.[1];
    assert.ok(key, `signing key shown once: ${shown}`);
    await page.getByRole('dialog').getByRole('button', { name: /^(close|schließen)$/i }).first().click();
    await page.getByRole('rowheader', { name: new RegExp(`^${name}\\b`) }).waitFor();
    assert.equal((await page.content()).includes(key), false, 'the key is not shown again');

    // test delivery, signed with the key
    await page.getByRole('button', { name: new RegExp(`^(send test|test senden): ${name}$`, 'i') }).click();
    await toastOn(/sending a test message|testnachricht wird gesendet/i);
    const first = await delivered(1);
    const sig = createHmac('sha256', key).update(first.body).digest('hex');
    assert.equal(first.headers['x-ewiki-signature'], `sha256=${sig}`, 'signature of the body');
    assert.ok(first.headers['x-ewiki-delivery'], 'delivery id');

    // the deliveries, one sent again
    await page.waitForTimeout(500);
    await page.getByRole('button', { name: new RegExp(`^(deliveries|zustellungen): ${name}$`, 'i') }).click();
    const retry = dialog().getByRole('button', { name: /^(send again|erneut senden)/i }).first();
    await retry.waitFor();
    await a11y('webhook deliveries');
    await retry.click();
    await toastOn(/sending again|wird erneut gesendet/i);
    const again = await delivered(2);
    assert.equal(again.body, first.body, 'the same message again');

    // edit: no longer active
    await page.goto(`${BASE}/app/admin/webhooks`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^(edit|bearbeiten): ${name}$`, 'i') }).click();
    await dialog().getByRole('checkbox', { name: /^(active|aktiv)$/i }).uncheck();
    await dialog().getByRole('button', { name: /^(save|speichern)$/i }).click();
    await toastOn(/webhook saved|webhook gespeichert/i);
    const hooks = (await call('GET', '/api/v1/admin/webhooks')).webhooks;
    assert.equal(hooks.find((h) => h.name === name).enabled, false);

    // account events for webhooks with all events: switched on and off again
    const accounts = page.getByRole('checkbox', { name: /also send changes of accounts|änderungen an konten auch/i });
    const was = await accounts.isChecked();
    await accounts.setChecked(!was);
    await toastOn(/^(saved\.|gespeichert\.)$/i);
    await page.locator('.ew-toast').evaluateAll((els) => els.forEach((e) => e.remove()));
    await accounts.setChecked(was);
    await toastOn(/^(saved\.|gespeichert\.)$/i);

    // delete
    await page.getByRole('button', { name: new RegExp(`^(delete|löschen): ${name}$`, 'i') }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(delete|löschen)$/i }).click();
    await toastOn(/webhook deleted|webhook gelöscht/i);
    await page.getByRole('rowheader', { name: new RegExp(`^${name}\\b`) }).waitFor({ state: 'detached' });
  } finally {
    server.close();
  }
});

test('expert settings: a limit, the limit of an API key, secrets stored again; cache; trash restore and delete permanently', async () => {
  const toastOn = (re) => page.locator('.ew-toast', { hasText: re }).first().waitFor();
  const key = await call('POST', '/api/v1/me/api-keys', { name: `Limited ${run}`, permissions: 1, allow_admin: false, category_id: null,
    expires_at: new Date(Date.now() + 864e5).toISOString(), rate_per_second: null });
  try {
    await page.goto(`${BASE}/app/admin/limits`);
    await idle();
    // a limit: changed, then back to the default
    const days = page.getByLabel(/^(period of the text search|zeitraum der textsuche)/i);
    const before = Number(await days.inputValue());
    await days.fill(String(before + 1));
    await page.locator('form.ew-form').getByRole('button', { name: /^(save|speichern)$/i }).last().click();
    await toastOn(/limits saved|grenzwerte gespeichert/i);
    const value = async () => (await call('GET', '/api/v1/admin/limits')).limits.find((l) => l.key === 'core.audit.search_days').value;
    assert.equal(await value(), before + 1);
    await idle();
    await page.getByRole('button', { name: /^(set the default|vorgabe einsetzen): (period of the text search|zeitraum der textsuche)$/i }).click();
    // the toast of the first save may still be there: remove it, so that the next one belongs to this save
    await page.evaluate(() => document.querySelectorAll('.ew-toast').forEach((e) => e.remove()));
    // the message comes once the page shows the saved values (before, a change right after it went to the old form)
    await page.evaluate(() => {
      const old = document.querySelector('form.ew-form');
      new MutationObserver((_, obs) => {
        if (!document.querySelector('.ew-toast')) return;
        window.__e2eMessageOnOldForm = old.isConnected;
        obs.disconnect();
      }).observe(document.body, { childList: true, subtree: true });
    });
    await page.locator('form.ew-form').getByRole('button', { name: /^(save|speichern)$/i }).last().click();
    await toastOn(/limits saved|grenzwerte gespeichert/i);
    assert.equal(await page.evaluate(() => window.__e2eMessageOnOldForm), false, 'the message came before the page showed the saved values');
    assert.equal(await value(), before);

    // the own limit of an API key, set by the administration (on the page as
    // saved: saving the limits draws the page anew)
    await page.goto(`${BASE}/app/admin/limits`);
    await idle();
    await page.locator('.ew-toast').evaluateAll((els) => els.forEach((e) => e.remove()));
    const label = new RegExp(`Limited ${run}`);
    await page.getByRole('spinbutton', { name: label }).fill('3');
    await page.getByRole('button', { name: new RegExp(`^(save|speichern): .*Limited ${run}`, 'i') }).click();
    await toastOn(/^(limit saved\.|grenze gespeichert\.)$/i);
    assert.equal((await call('GET', '/api/v1/admin/api-keys')).find((k) => k.id === key.id).rate_per_second, 3);

    // secrets in the database stored again in the current mode
    await page.getByRole('button', { name: /^(store all values in the current mode|alle werte im aktuellen modus speichern)$/i }).click();
    await page.getByRole('status').filter({ hasText: /values stored again|werte neu gespeichert/i }).waitFor();
    await a11y('expert settings after saving');

    // cache
    await page.goto(`${BASE}/app/admin/cache`);
    await idle();
    await page.getByRole('button', { name: /^(clear cache|cache leeren)$/i }).click();
    await toastOn(/cache cleared|cache geleert/i);

    // trash: one page restored, one deleted for good
    const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Trash ${run}` } })).id;
    const back = (await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Back ${run}`, body: { format: 'markdown', source: 'x' } })).id;
    const gone = (await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Gone ${run}`, body: { format: 'markdown', source: 'x' } })).id;
    await call('DELETE', `/api/v1/elements/${back}`);
    await call('DELETE', `/api/v1/elements/${gone}`);
    await page.goto(`${BASE}/app/trash`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^(restore Back ${run}|Back ${run} wiederherstellen)$`, 'i') }).click();
    await toastOn(/^(restored\.|wiederhergestellt\.)$/i);
    assert.equal((await call('GET', `/api/v1/elements/${back}`)).title, `Back ${run}`);
    // under a legal hold nothing is deleted for good, also not by hand
    await call('PUT', `/api/v1/categories/${cat}/retention`, { legal_hold: true, legal_hold_note: 'Case 17' });
    const purge = async () => {
      const answer = page.waitForResponse((r) => new URL(r.url()).pathname === `/api/v1/trash/element/${gone}` && r.request().method() === 'DELETE');
      await page.getByRole('button', { name: new RegExp(`^(delete permanently|endgültig löschen): Gone ${run}$`, 'i') }).click();
      await page.getByRole('dialog').getByRole('button', { name: /^(delete permanently|endgültig löschen)/i }).click();
      return (await answer).status();
    };
    const logged = errors.length;
    assert.equal(await purge(), 409);
    await toastOn(/legal hold|rechtliche sperre/i);
    // refused on purpose: the browser logs the answer 409
    errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of 409/.test(e)));
    assert.equal((await call('GET', '/api/v1/trash')).some((x) => x.id === gone), true, 'still in the trash');
    await call('PUT', `/api/v1/categories/${cat}/retention`, { legal_hold: false, legal_hold_note: 'Case closed' });
    assert.equal(await purge(), 204);
    await toastOn(/deleted permanently|endgültig gelöscht/i);
    assert.equal(await page.evaluate(async (id) => (await __e2eFetch(`/api/v1/elements/${id}`)).status, gone), 404);
    assert.equal((await call('GET', '/api/v1/trash')).some((x) => x.id === gone), false, 'gone from the trash too');
  } finally {
    await call('DELETE', `/api/v1/me/api-keys/${key.id}`);
  }
});

test('mail outbox: a failed message sent again, details, test message, delete, run a job', async () => {
  const toastOn = (re) => page.locator('.ew-toast', { hasText: re }).first().waitFor();
  const smtp = await smtpFake();
  // a port nobody listens on: sending fails first
  const closed = await new Promise((r) => { const sv = net.createServer().listen(0, '127.0.0.1', () => { const port = sv.address().port; sv.close(() => r(port)); }); });
  const prevMail = await call('GET', '/api/v1/admin/settings');
  const smtpAt = (port) => call('PUT', '/api/v1/admin/settings', { mail: { ...prevMail.config.mail, enabled: true, transport: 'smtp', from: prevMail.config.mail.from || 'wiki@example.invalid',
    smtp: { ...prevMail.config.mail.smtp, host: '127.0.0.1', port, security: 'none', username: '', password: '' } } });
  const addr = `outbox${run}@example.invalid`;
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  // notifications without the quiet period (expert setting)
  await call('PUT', '/api/v1/admin/limits', { values: { 'core.watch.quiet_seconds': 0 } });
  try {
    await smtpAt(closed);
    // a notification goes through the outbox: a person with a confirmed address
    // watches a category, a page is created there
    const u = await call('POST', '/api/v1/admin/users', { username: `outbox${run}`, password: 'Outbox-Passw0rd-1!', display_name: `Outbox ${run}` });
    await call('POST', `/api/v1/admin/users/${u.id}/emails`, { email: addr, verified: true });
    const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Watched ${run}` } })).id;
    await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'user', subject_id: u.id, permissions: 1 });
    const g = await ctx2.newPage();
    await g.goto(BASE + '/app/login?local=1');
    await g.locator('input[name=username]').fill(`outbox${run}`);
    await g.locator('input[type=password]').fill('Outbox-Passw0rd-1!');
    await g.keyboard.press('Enter');
    await g.waitForURL((x) => !x.pathname.startsWith('/app/login'));
    assert.ok((await g.evaluate(async (id) => (await __e2eFetch('/api/v1/me/watches', { method: 'PUT', headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'ewiki' },
      body: JSON.stringify({ target_type: 'category', target_id: id, mode: 'link', frequency: 'instant' }) })).status, cat)) < 300);
    await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `News ${run}`, body: { format: 'markdown', source: 'x' } });
    // the watch job collects the change (every 30 s; here run by hand)
    await page.goto(`${BASE}/app/admin/mail`);
    await idle();
    let entry;
    for (const deadline = Date.now() + 20000; !entry && Date.now() < deadline; await page.waitForTimeout(500)) {
      await page.locator('.ew-toast').evaluateAll((els) => els.forEach((e) => e.remove()));
      await page.getByRole('button', { name: /^(run now|jetzt ausführen): watch$/i }).click();
      await toastOn(/watch (finished|ausgeführt)/i);
      entry = (await call('GET', '/api/v1/admin/mail/outbox?limit=100')).find((o) => JSON.stringify(o).includes(addr) || o.subject.includes(`Watched ${run}`) || o.subject.includes(`News ${run}`));
    }
    assert.ok(entry, 'message in the outbox');
    const subject = entry.subject;
    const esc = subject.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

    await page.goto(`${BASE}/app/admin/mail?q=${encodeURIComponent(addr)}`);
    await idle();
    await page.getByRole('button', { name: /^(send queued messages now|wartende nachrichten jetzt senden)$/i }).click();
    await toastOn(/finished|ausgeführt/i);
    // failed on the closed port: send again after the server is fixed
    await smtpAt(smtp.port);
    await page.goto(`${BASE}/app/admin/mail?q=${encodeURIComponent(addr)}`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^(send again|erneut senden): ${esc}$`, 'i') }).click();
    await toastOn(/sent again|erneut gesendet/i);
    await page.getByRole('button', { name: /^(send queued messages now|wartende nachrichten jetzt senden)$/i }).click();
    for (const deadline = Date.now() + 15000; !smtp.mails.some((m) => m.to.includes(addr)) && Date.now() < deadline;) await page.waitForTimeout(100);
    assert.ok(smtp.mails.some((m) => m.to.includes(addr)), 'the message arrived after sending it again');

    // details of the message
    await page.goto(`${BASE}/app/admin/mail?q=${encodeURIComponent(addr)}`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^${esc}$`) }).first().click();
    await page.getByRole('dialog', { name: subject }).waitFor();
    await a11y('outbox message', page);
    await page.getByRole('dialog').getByRole('button', { name: /^(close|schließen)$/i }).first().click();

    // a test message
    await page.getByLabel(/^(send a test message to|testnachricht senden an)/i).fill(`test${run}@example.invalid`);
    await page.getByRole('button', { name: /^(send test|test senden)$/i }).click();
    await toastOn(/test message sent|testnachricht an/i);
    assert.ok(smtp.mails.some((m) => m.to.includes(`test${run}@example.invalid`)), 'test message arrived');

    // delete the message from the outbox
    await page.getByRole('button', { name: new RegExp(`^(delete|löschen): ${esc}$`, 'i') }).first().click();
    await page.getByRole('dialog').getByRole('button', { name: /^(delete|löschen)$/i }).click();
    await page.getByRole('button', { name: new RegExp(`^(delete|löschen): ${esc}$`, 'i') }).first().waitFor({ state: 'detached' });

  } finally {
    await ctx2.close();
    await call('PUT', '/api/v1/admin/limits', { values: { 'core.watch.quiet_seconds': null } });
    await call('PUT', '/api/v1/admin/settings', { mail: prevMail.config.mail });
    smtp.close();
  }
});

test('limits of sending: add a limit for one source, change it, see it in the list, remove it', async () => {
  // changing the limits needs a fresh sign-in: an own session
  const fresh = await freshSession('limits of sending');
  const page = fresh.page;
  const toastOn = (re) => page.locator('.ew-toast', { hasText: re }).first().waitFor();
  const dialog = () => page.getByRole('dialog');
  try {
    const source = `limits${run}.example`;
    const whom = new RegExp(`^(source|quelle) ${source.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`, 'i');
    await page.goto(`${BASE}/app/admin/mail`);
    await page.waitForLoadState('networkidle');
    await page.getByRole('heading', { name: /^(limits of sending|versandgrenzen)$/i }).waitFor();
    await page.getByRole('button', { name: /^(add limit|grenze hinzufügen)$/i }).click();
    await dialog().getByLabel(/^(applies to|gilt für)/i).selectOption('source');
    await dialog().getByLabel(/^(address or source|adresse oder quelle)/i).fill(source);
    await dialog().getByLabel(/^(recipients at most|höchstens empfänger)/i).fill('250');
    await dialog().getByRole('button', { name: /^(save|speichern)$/i }).click();
    await toastOn(/settings saved|einstellungen gespeichert/i);
    const row = page.getByRole('row').filter({ has: page.getByRole('rowheader', { name: whom }) });
    await row.getByText(/^250 (recipients|empfänger) (per hour|je stunde)$/i).waitFor();
    await a11y('limits of sending', page);
    const made = (await call('GET', '/api/v1/admin/mail/limits')).find((l) => l.key === source);
    assert.equal(made?.scope, 'source', 'the limit is stored for the source');
    assert.equal(made.max, 250);
    // change it: another number, with a warning level
    await row.getByRole('button', { name: /^(edit|bearbeiten): /i }).click();
    await dialog().getByLabel(/^(recipients at most|höchstens empfänger)/i).fill('500');
    await dialog().getByLabel(/^(warn from|warnen ab)/i).fill('400');
    await a11y('limit of sending dialog', page);
    await dialog().getByRole('button', { name: /^(save|speichern)$/i }).click();
    await toastOn(/settings saved|einstellungen gespeichert/i);
    await row.getByText(/^500 (recipients|empfänger)/i).waitFor();
    const changed = (await call('GET', '/api/v1/admin/mail/limits')).find((l) => l.id === made.id);
    assert.equal(changed.max, 500);
    assert.equal(changed.warn_at, 400);
    // remove it
    await row.getByRole('button', { name: /^(delete|löschen): /i }).click();
    await dialog().getByRole('button', { name: /^(delete|löschen)$/i }).click();
    await toastOn(/limit is removed|grenze ist entfernt/i);
    await page.getByRole('rowheader', { name: whom }).waitFor({ state: 'detached' });
    assert.ok(!(await call('GET', '/api/v1/admin/mail/limits')).some((l) => l.id === made.id), 'the limit is gone');
  } finally {
    await fresh.close();
  }
});

test('property definitions: define, edit, only defined properties in a category, remove the definition', async () => {
  const toastOn = (re) => page.locator('.ew-toast', { hasText: re }).first().waitFor();
  const dialog = () => page.getByRole('dialog');
  const name = `Cost ${run}`;
  await page.goto(`${BASE}/app/admin/properties`);
  await idle();
  await page.getByRole('button', { name: /^(define a property|eigenschaft definieren)$/i }).click();
  await dialog().getByLabel(/^(key|schlüssel)/i).fill(`cost_${run}`);
  await dialog().locator('input[lang="en"]').first().fill(name);
  await dialog().getByRole('button', { name: /^(define|definieren)$/i }).click();
  await toastOn(/property saved|eigenschaft gespeichert/i);
  await page.getByRole('rowheader', { name: new RegExp(`^${name}`) }).waitFor();
  await a11y('property definitions');
  // edit: another name
  await page.getByRole('button', { name: new RegExp(`^(edit|bearbeiten): ${name}$`, 'i') }).click();
  await dialog().locator('input[lang="en"]').first().fill(`${name} total`);
  await dialog().getByRole('button', { name: /^(save|speichern)$/i }).click();
  await toastOn(/property saved|eigenschaft gespeichert/i);
  await page.getByRole('rowheader', { name: new RegExp(`^${name} total`) }).waitFor();

  // a category that only takes defined properties
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Props ${run}` } })).id;
  await page.goto(`${BASE}/c/${cat}/settings?tab=properties`);
  await idle();
  await page.locator('.ew-toast').evaluateAll((els) => els.forEach((e) => e.remove()));
  await page.getByLabel(/^(free properties|freie eigenschaften)/i).selectOption('deny');
  await toastOn(/^(saved\.|gespeichert\.)$/i);
  await a11y('properties of a category');

  // remove the definition (the values stay as free properties)
  await page.goto(`${BASE}/app/admin/properties`);
  await idle();
  await page.getByRole('button', { name: new RegExp(`^(delete|löschen): ${name} total$`, 'i') }).click();
  await dialog().getByRole('button', { name: /^(remove definition|definition entfernen)$/i }).click();
  await toastOn(/definition removed|definition entfernt/i);
  await page.getByRole('rowheader', { name: new RegExp(`^${name} total`) }).waitFor({ state: 'detached' });
});

test('switchable status: the block "status" with a property shows its value; an editor switches it in the view with the keyboard', async () => {
  const key = `phase${run}`.toLowerCase().replace(/[^a-z0-9_]/g, '').slice(0, 30);
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Switch ${run}` } })).id;
  const def = await call('POST', '/api/v1/x/core.properties/defs', { category_id: cat, key, type: 'status', labels: { en: 'Phase', de: 'Phase' },
    options: { choices: [{ value: 'open', labels: { en: 'Open', de: 'Offen' }, color: 'grey' }, { value: 'done', labels: { en: 'Done', de: 'Fertig' }, color: '#1b5e20' }] } });
  const body = `<p>Row one <span data-macro="status" data-params='{"property":"${key}","block":"row-1"}'></span></p>`;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Switch ${run}`, body: { format: 'html', source: body } });
  await call('PUT', `/api/v1/x/core.properties/elements/${el.id}/blocks/row-1`, { values: { [key]: 'open' } });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const btn = page.getByRole('button', { name: /^phase: (open|offen), (change|ändern)$/i });
  await btn.focus();
  await page.keyboard.press('Enter');
  const menu = page.getByRole('menu', { name: /^phase$/i });
  await menu.waitFor();
  await a11y('menu of a switchable status');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await page.getByRole('button', { name: /^phase: (done|fertig), (change|ändern)$/i }).waitFor();
  assert.ok(await page.getByRole('button', { name: /^phase: (done|fertig), (change|ändern)$/i }).evaluate((b) => b === document.activeElement), 'the focus returns to the status');
  assert.equal(await page.getByRole('button', { name: /^phase: (done|fertig)/i }).evaluate((b) => getComputedStyle(b).backgroundColor), 'rgb(27, 94, 32)');
  const stored = await call('GET', `/api/v1/x/core.properties/elements/${el.id}/blocks`);
  assert.equal(stored.values['row-1'][key], 'done');
  await a11y('switchable status');
  // a report with the rows of the places: the row of the block, named after its page
  const rep = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Report ${run}`,
    body: { format: 'markdown', source: `::properties{source="category:${cat}" view=table rows=blocks columns="${key}"}\n` } });
  await page.goto(`${BASE}/e/${rep.id}`);
  await idle();
  await page.getByRole('link', { name: new RegExp(`^Switch ${run} \\((place|Stelle) 1\\)$`) }).waitFor();
  await a11y('report with the rows of places');
  await call('DELETE', `/api/v1/elements/${rep.id}`);
  await call('DELETE', `/api/v1/elements/${el.id}`);
  await call('DELETE', `/api/v1/x/core.properties/defs/${def.id}`);
  await call('DELETE', `/api/v1/categories/${cat}`);
});

test('personal statuses: defined in the profile, placed on a page by their owner, seen by readers with their name', async () => {
  await page.goto(`${BASE}/app/profile`);
  await idle();
  const mine = page.getByRole('region', { name: /^(my statuses|meine status)$/i });
  await mine.getByRole('button', { name: /^(new status|neuer status)$/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByLabel(/^(key|schlüssel)/i).fill(`review${run}`.toLowerCase().replace(/[^a-z0-9_]/g, '').slice(0, 30));
  // the name of the status comes first; each choice has a name field of its own
  await dlg.getByLabel(/^name \((english|englisch)\)/i).first().fill('Review');
  // an own colour: the preview shows black or white text with its contrast
  await dlg.getByLabel(/^(colour|farbe)$/i).first().selectOption('custom');
  await dlg.getByLabel(/^(own colour of the choice|eigene farbe des werts)$/i).first().fill('#7a1fa2');
  await dlg.getByText(/^(contrast|kontrast) \d+\.\d:1$/i).first().waitFor();
  await a11y('dialog of a personal status');
  await dlg.getByRole('button', { name: /^(define|definieren)$/i }).click();
  await dlg.waitFor({ state: 'detached' });
  await mine.getByRole('button', { name: /^(change review|review ändern)$/i }).waitFor();
  const badge = mine.locator('.ew-status--free').first();
  assert.equal(await badge.evaluate((el) => getComputedStyle(el).backgroundColor), 'rgb(122, 31, 162)');
  assert.equal(await badge.evaluate((el) => getComputedStyle(el).color), 'rgb(255, 255, 255)');
  await a11y('personal statuses in the profile');
  // changed: the first choice gets another colour of the palette
  await mine.getByRole('button', { name: /^(change review|review ändern)$/i }).click();
  const edit = page.locator('dialog[open]');
  await edit.getByLabel(/^(colour|farbe)$/i).first().selectOption('blue');
  await edit.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await edit.waitFor({ state: 'detached' });
  assert.equal((await call('GET', '/api/v1/x/core.properties/me/defs')).defs.find((x) => x.labels.en === 'Review')?.options.choices[0].color, 'blue');
  // placed on a page (by its owner) and shown with its name
  const defs = (await call('GET', '/api/v1/x/core.properties/me/defs')).defs;
  const d = defs.find((x) => x.labels.en === 'Review');
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Statuses ${run}` } })).id;
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Status ${run}`, body: { format: 'markdown', source: 'x' } });
  await call('PUT', `/api/v1/x/core.properties/elements/${el.id}`, { values: { [d.key]: d.options.choices[0].value } });
  const shown = await call('GET', `/api/v1/x/core.properties/elements/${el.id}`);
  assert.equal(shown.items.find((i) => i.key === d.key)?.label, 'Review');
  // deleted again; its value stays on the page
  await mine.getByRole('button', { name: /^(delete review|review löschen)$/i }).click();
  await page.locator('dialog[open]').getByRole('button', { name: /^(confirm|bestätigen)$/i }).click();
  await mine.getByText(/^(no statuses of your own yet\.|noch keine eigenen status\.)$/i).waitFor();
  const after = await call('GET', `/api/v1/x/core.properties/elements/${el.id}`);
  assert.equal(after.items.find((i) => i.key === d.key)?.label, 'Review');
  await call('DELETE', `/api/v1/elements/${el.id}`);
  await call('DELETE', `/api/v1/categories/${cat}`);
});

test('start before end: forms and workflows offer no earlier day and refuse a wrong pair', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Dates ${run}` } })).id;
  const form = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.forms', title: `Trip ${run}`, body: {
    intro: 'Your trip.', submit_label: 'Send',
    fields: [{ id: 'from', type: 'date', label: 'First day' }, { id: 'to', type: 'date', label: 'Last day', after: 'from' }], targets: { store: true } } });
  await page.goto(`${BASE}/e/${form.id}`);
  await idle();
  await page.getByLabel(/^first day/i).fill('2026-12-10');
  // the picker of the later field starts at the earlier day
  assert.equal(await page.getByLabel(/^last day/i).getAttribute('min'), '2026-12-10');
  await page.getByLabel(/^last day/i).fill('2026-12-09');
  await page.getByRole('button', { name: /^send$/i }).click();
  await page.locator('.ewfm-field[data-field="to"] .ewfm-error', { hasText: /first day/i }).waitFor();
  assert.equal(await page.getByLabel(/^last day/i).getAttribute('aria-invalid'), 'true');
  await a11y('form with a date before its start');
  // the same in the start form of a workflow
  const wf = await call('POST', '/api/v1/elements', { category_id: cat, type: 'workflow.process', title: `Leave ${run}`, body: {
    description: 'E2E', fields: [{ id: 'from', label: 'First day', type: 'date' }, { id: 'to', label: 'Last day', type: 'date', after: 'from' }],
    steps: [{ id: 'done', name: 'Done', type: 'end', outcome: 'success' }] } });
  await page.goto(`${BASE}/e/${wf.id}`);
  await idle();
  await page.getByRole('button', { name: /start new case|neuen vorgang starten/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.getByLabel(/^first day/i).fill('2026-12-10');
  assert.equal(await dlg.getByLabel(/^last day/i).getAttribute('min'), '2026-12-10');
  await dlg.getByLabel(/^last day/i).fill('2026-12-01');
  await dlg.locator('button[type=submit]').click();
  await dlg.getByText(/last day (must not be before|darf nicht vor) first day/i).waitFor();
  assert.equal((await call('GET', `/api/v1/x/workflow.process/elements/${wf.id}/instances`)).instances.length, 0, 'no case started');
  await page.keyboard.press('Escape');
});

test('forms: a person sends a form with a file; submissions, file, CSV and Excel export, delete', async () => {
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Forms ${run}` } })).id;
  const form = await call('POST', '/api/v1/elements', { category_id: cat, type: 'content.forms', title: `Contact ${run}`, body: {
    intro: 'Write to us.', submit_label: 'Send', success_message: `Thanks ${run}!`,
    fields: [{ id: 'name', type: 'text', label: 'Your name', required: true }, { id: 'doc', type: 'file', label: 'Document', accept: ['.txt'], max_files: 1, max_size_mb: 1 }],
    targets: { store: true } } });
  const name = `sender${run}`;
  const pw = 'Sender-Passw0rd-1!';
  const u = await call('POST', '/api/v1/admin/users', { username: name, password: pw, display_name: `Sender ${run}` });
  await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'user', subject_id: u.id, permissions: 1 });
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`form sender: ${e.message}`));
  const dir = mkdtempSync(join(tmpdir(), 'ewform-'));
  try {
    writeFileSync(join(dir, 'note.txt'), `attached ${run}\n`);
    await p2.goto(BASE + '/app/login?local=1');
    await p2.locator('input[name=username]').fill(name);
    await p2.locator('input[type=password]').fill(pw);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((x) => !x.pathname.startsWith('/app/login'));
    await p2.goto(`${BASE}/e/${form.id}`);
    await p2.getByLabel(/^your name/i).waitFor();
    const opened = Date.now();
    await a11y('form for a person', p2);
    // required field missing: the form says so
    await p2.getByRole('button', { name: /^send$/i }).click();
    await p2.locator('[aria-invalid="true"]').first().waitFor();
    await p2.getByLabel(/^your name/i).fill(`Ann ${run}`);
    await p2.locator('input[type=file]').setInputFiles(join(dir, 'note.txt'));
    // the form refuses what is sent faster than a person can (2 s, against bots)
    await p2.waitForTimeout(Math.max(0, 2500 - (Date.now() - opened)));
    await p2.getByRole('button', { name: /^send$/i }).click();
    await p2.getByRole('status').filter({ hasText: `Thanks ${run}!` }).waitFor();

    // the submissions on the page of the form
    await page.goto(`${BASE}/e/${form.id}`);
    await idle();
    const subs = page.locator('table', { has: page.getByRole('columnheader', { name: 'Your name' }) });
    await subs.getByRole('cell', { name: `Ann ${run}` }).waitFor();
    await a11y('form submissions');
    for (const [link, check] of [[page.getByRole('link', { name: 'note.txt' }), (b) => b.includes(`attached ${run}`)],
      [page.getByRole('link', { name: /^(export csv|csv exportieren)$/i }), (b) => b.includes(`Ann ${run}`)],
      [page.getByRole('link', { name: /^(export excel|excel exportieren)$/i }), (b) => b.startsWith('PK')]]) {
      const dl = page.waitForEvent('download');
      await link.click();
      const file = await (await dl).path();
      assert.ok(check(readFileSync(file, 'latin1')), `download of ${await link.innerText()}`);
    }
    await subs.getByRole('button', { name: /^(delete submission|einsendung löschen)/i }).first().click();
    await page.getByRole('dialog').getByRole('button', { name: /^(confirm|bestätigen)$/i }).click();
    await page.getByText(/no submissions|keine einsendungen/i).waitFor();
  } finally {
    await ctx2.close();
    rmSync(dir, { recursive: true, force: true });
  }
});

test('carousel: create, edit, slides added, ordered, edited and removed, a feed fetched, delete', async () => {
  // a feed of the test on this machine (internal addresses need the switch of the carousel)
  const rss = http.createServer((req, res) => {
    res.writeHead(200, { 'Content-Type': 'application/rss+xml' }).end(`<?xml version="1.0"?><rss version="2.0"><channel><title>Feed ${run}</title><link>https://example.com/</link><description>x</description>
<item><title>Feed news ${run}</title><link>https://example.com/news</link><description>From the feed</description><pubDate>${new Date().toUTCString()}</pubDate></item></channel></rss>`);
  });
  await new Promise((r) => rss.listen(0, '127.0.0.1', r));
  const feed = `http://127.0.0.1:${rss.address().port}/feed.xml`;
  const toastOn = (re) => page.locator('.ew-toast', { hasText: re }).first().waitFor();
  const dialog = () => page.getByRole('dialog').last();
  const name = `Teaser ${run}`;
  try {
    // while config.yaml blocks internal addresses the switch of a carousel
    // cannot be switched on: greyed out, with the reason (the answer of the
    // settings is changed for this; the server refuses it too, see the Go tests)
    const blocked = async (route) => {
      const res = await route.fetch();
      const body = await res.json();
      body.config.feeds = { ...(body.config.feeds ?? {}), allow_private: false };
      await route.fulfill({ response: res, json: body });
    };
    await page.route('**/api/v1/admin/settings', blocked);
    await page.goto(`${BASE}/app/admin/carousels`);
    await idle();
    await page.getByRole('button', { name: /^(new carousel|neues karussell)$/i }).click();
    const sw = dialog().getByRole('checkbox', { name: /^(allow feeds on internal addresses|feeds auf internen adressen erlauben)$/i });
    assert.ok(await sw.isDisabled(), 'the switch is greyed out while config.yaml blocks');
    await dialog().getByRole('note').filter({ hasText: /blocked in config.yaml|in config.yaml gesperrt/i }).waitFor();
    await a11y('carousel settings: internal addresses blocked');
    await page.keyboard.press('Escape');
    await page.unroute('**/api/v1/admin/settings', blocked);
    await page.goto(`${BASE}/app/admin/carousels`);
    await idle();
    await page.getByRole('button', { name: /^(new carousel|neues karussell)$/i }).click();
    assert.ok(!(await sw.isDisabled()), 'usable once config.yaml allows it');
    await dialog().getByLabel(/^name/i).fill(name);
    await dialog().getByLabel(/^(external feeds|externe feeds)/i).fill(feed);
    await sw.check();
    await dialog().getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-type-admin').getByRole('rowheader', { name }).waitFor();
    await page.getByRole('button', { name: new RegExp(`^(edit|bearbeiten): ${name}$`, 'i') }).click();
    await dialog().getByLabel(/^name/i).fill(`${name} 2`);
    await dialog().getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-type-admin').getByRole('rowheader', { name: `${name} 2` }).waitFor();
    // a carousel is an element of the category Website: its settings on its own page as well
    {
      const car = (await call('GET', '/api/v1/x/core.carousel/carousels')).find((c) => c.name === `${name} 2`);
      assert.equal(car.category_id, 0, 'a new carousel lies in the category Website');
      assert.equal(car.allow_private, true, 'the switch of the carousel is saved');
      await page.goto(`${BASE}/e/${car.id}/edit`);
      await idle();
      const ed = page.locator('.ewcar-editor');
      await ed.getByLabel(/^(automatic rotation|automatischer wechsel)/i).waitFor();
      assert.equal(await ed.getByRole('checkbox', { name: /^(allow feeds on internal addresses|feeds auf internen adressen erlauben)$/i }).isChecked(), true);
      await a11y('carousel as an element in the editor');
      await page.goto(`${BASE}/app/admin/carousels`);
      await idle();
    }

    // slides
    await page.getByRole('button', { name: new RegExp(`^(slides|folien): ${name} 2$`, 'i') }).click();
    for (const title of [`Slide A ${run}`, `Slide B ${run}`]) {
      await page.getByRole('button', { name: /^(add slide|folie hinzufügen)$/i }).click();
      await dialog().getByLabel(/^(title|titel)/i).first().fill(title);
      await dialog().getByRole('button', { name: /^(save|speichern)$/i }).click();
      await page.locator('.ew-type-admin').getByRole('rowheader', { name: title }).waitFor();
    }
    await a11y('carousel slides');
    await page.getByRole('button', { name: new RegExp(`^(up|nach oben): Slide B ${run}$`, 'i') }).click();
    await page.waitForFunction((b) => document.querySelector('table tbody tr th')?.textContent === b, `Slide B ${run}`);
    await page.getByRole('button', { name: new RegExp(`^(edit|bearbeiten): Slide A ${run}$`, 'i') }).click();
    await dialog().getByLabel(/^(title|titel)/i).first().fill(`Slide A2 ${run}`);
    // the same slide in the other language of the wiki (German or English)
    const other = dialog().getByRole('group', { name: /^(in|auf) /i }).first();
    await other.getByLabel(/^(title|titel)/i).fill(`Folie A2 ${run}`);
    await other.getByLabel(/^(text)/i).fill('Zweite Sprache');
    await dialog().getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-type-admin').getByRole('rowheader', { name: `Slide A2 ${run}` }).waitFor();
    {
      const car = (await call('GET', '/api/v1/x/core.carousel/carousels')).find((c) => c.name === `${name} 2`);
      const site = await call('GET', '/api/v1/site');
      const lang = site.languages.find((l) => l !== site.default_language);
      const saved = (await call('GET', `/api/v1/x/core.carousel/carousels/${car.id}/slides`)).slides.find((x) => x.title === `Slide A2 ${run}`);
      assert.deepEqual({ title: saved.translations?.[lang]?.title, text: saved.translations?.[lang]?.text }, { title: `Folie A2 ${run}`, text: 'Zweite Sprache' }, `translation saved: ${JSON.stringify(saved)}`);
    }
    await page.getByRole('button', { name: new RegExp(`^(remove|entfernen): Slide A2 ${run}$`, 'i') }).click();
    await page.getByRole('dialog').last().getByRole('button', { name: /^(remove|entfernen)$/i }).click();
    await page.locator('.ew-type-admin').getByRole('rowheader', { name: `Slide A2 ${run}` }).waitFor({ state: 'detached' });

    // the feed, fetched now
    await page.getByRole('button', { name: /^(fetch feeds now|feeds jetzt abrufen)$/i }).click();
    await toastOn(/feeds fetched|feeds abgerufen/i);
    const slides = await call('GET', `/api/v1/x/core.carousel/carousels/${(await call('GET', '/api/v1/x/core.carousel/carousels')).find((c) => c.name === `${name} 2`).id}/slides`);
    assert.ok(slides.feeds.some((f) => f.feed === feed && !f.error && f.items >= 1), `feed fetched: ${JSON.stringify(slides.feeds)}`);

    // back and delete
    await page.getByRole('button', { name: /^(back to carousels|zurück zu den karussells)$/i }).click();
    await page.getByRole('button', { name: new RegExp(`^(delete|löschen): ${name} 2$`, 'i') }).click();
    await page.getByRole('dialog').last().getByRole('button', { name: /^(delete|löschen)$/i }).click();
    await page.locator('.ew-type-admin').getByRole('rowheader', { name: `${name} 2` }).waitFor({ state: 'detached' });
  } finally {
    rss.close();
  }
});

test('languages: add, export and import translations, remove', async () => {
  const toastOn = (re) => page.locator('.ew-toast', { hasText: re }).first().waitFor();
  const had = (await call('GET', '/api/v1/site')).languages ?? [];
  assert.equal(had.includes('it'), false, 'Italian not there yet');
  await page.goto(`${BASE}/app/admin/languages`);
  await idle();
  await page.getByLabel(/^(language code|sprachcode)/i).fill('it');
  // the page reloads itself shortly after adding or removing a language: wait for that reload
  let reloaded = page.waitForEvent('load');
  await page.getByRole('button', { name: /^(add language|sprache hinzufügen)$/i }).click();
  await toastOn(/language added|sprache hinzugefügt/i);
  await reloaded;
  await page.goto(`${BASE}/app/admin/languages?edit=it`);
  await idle();
  const exchange = page.locator('details', { has: page.getByText(/^(import and export|import und export)$/i) });
  await exchange.locator('summary').click();
  await exchange.getByLabel(/^format/i).first().selectOption('json');
  const dl = page.waitForEvent('download');
  await exchange.getByRole('link', { name: /^(export|exportieren)$/i }).click();
  const file = await (await dl).path();
  assert.ok(Object.keys(JSON.parse(readFileSync(file, 'utf8'))).length > 0 || readFileSync(file, 'utf8').length > 2, 'export has texts');
  // the same file back: nothing unknown
  const dir = mkdtempSync(join(tmpdir(), 'ewlang-'));
  try {
    writeFileSync(join(dir, 'it.json'), readFileSync(file));
    await exchange.locator('input[type=file]').setInputFiles(join(dir, 'it.json'));
    await exchange.getByRole('button', { name: /^(import|importieren)$/i }).click();
    await exchange.getByRole('status').filter({ hasText: /0 unknown keys skipped|0 unbekannte schlüssel übersprungen/i }).waitFor();
    await a11y('translations of a language');
  } finally { rmSync(dir, { recursive: true, force: true }); }
  // remove it again
  await page.goto(`${BASE}/app/admin/languages`);
  await idle();
  await page.getByRole('button', { name: /^(remove|entfernen) (italian|italienisch|italiano)$/i }).click();
  reloaded = page.waitForEvent('load');
  await page.getByRole('dialog').last().getByRole('button', { name: /^(remove|entfernen)$/i }).click();
  await reloaded;
  for (const deadline = Date.now() + 10000; (await call('GET', '/api/v1/site')).languages.includes('it') && Date.now() < deadline;) await page.waitForTimeout(200);
  assert.equal((await call('GET', '/api/v1/site')).languages.includes('it'), false, 'removed');
});

test('users, groups and roles: created in the administration, the permissions take effect', async () => {
  const name = `adm${run}`;
  const pw = 'Adm-Passw0rd-1!';
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`administered user: ${e.message}`));
  const toastOn = (re) => page.locator('.ew-toast', { hasText: re }).first().waitFor();
  const clearToasts = () => page.evaluate(() => document.querySelectorAll('.ew-toast').forEach((e) => e.remove()));
  const audit = () => p2.evaluate(async () => (await __e2eFetch('/api/v1/admin/audit/search')).status);
  const signIn = async (p = p2) => {
    await p.goto(BASE + '/app/login?local=1');
    await p.locator('input[name=username]').fill(name);
    await p.locator('input[type=password]').fill(pw);
    await p.keyboard.press('Enter');
    await p.waitForURL((u) => !u.pathname.startsWith('/app/login'));
  };
  const dialog = () => page.getByRole('dialog');
  const save = async () => { await clearToasts(); await dialog().getByRole('button', { name: /^(save|speichern)$/i }).click(); await toastOn(/^(saved\.|gespeichert\.)$/i); };
  try {
    // a role with one global permission
    await page.goto(`${BASE}/app/admin/roles`);
    await idle();
    await page.getByRole('button', { name: /^(new role|neue rolle)$/i }).click();
    await dialog().getByLabel(/^name/i).fill(`Auditors ${run}`);
    await dialog().getByRole('checkbox', { name: /^(view the audit log|protokoll ansehen)/i }).check();
    await save();
    await page.getByRole('rowheader', { name: `Auditors ${run}`, exact: true }).waitFor();
    await a11y('roles');
    // a group with that role
    await page.goto(`${BASE}/app/admin/groups`);
    await idle();
    await page.getByRole('button', { name: /^(new group|neue gruppe)$/i }).click();
    await dialog().getByLabel(/^name/i).fill(`Audit team ${run}`);
    await dialog().getByRole('checkbox', { name: `Auditors ${run}` }).check();
    await save();
    await page.getByRole('rowheader', { name: `Audit team ${run}`, exact: true }).waitFor();
    // both are changed: a description for the group and the role
    await page.getByRole('button', { name: new RegExp(`^(edit Audit team ${run}|Audit team ${run} bearbeiten)$`, 'i') }).click();
    await dialog().getByLabel(/^(description|beschreibung)/i).fill('Reads the log');
    await save();
    await page.getByRole('cell', { name: 'Reads the log' }).first().waitFor();
    await page.goto(`${BASE}/app/admin/roles`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^(edit Auditors ${run}|Auditors ${run} bearbeiten)$`, 'i') }).click();
    await dialog().getByLabel(/^(description|beschreibung)/i).fill('May read the log');
    await save();
    await page.getByRole('cell', { name: 'May read the log' }).first().waitFor();

    // a person, created in the administration
    await page.goto(`${BASE}/app/admin/users`);
    await idle();
    await page.getByRole('button', { name: /^(new user|neuer benutzer)$/i }).click();
    await dialog().getByLabel(/^(username|benutzername)/i).fill(name);
    await dialog().getByLabel(/^(display name|anzeigename)/i).fill(`Administered ${run}`);
    await dialog().getByLabel(/^(password|passwort)/i).fill(pw);
    await save();
    await signIn();
    assert.equal(await audit(), 403, 'no permission yet');

    // member of the group: the permission of its role applies
    await page.goto(`${BASE}/app/admin/groups`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^(members of|mitglieder von) Audit team ${run}$`, 'i') }).click();
    await dialog().getByLabel(/^(add to the group|zur gruppe hinzufügen)/i).selectOption({ label: `${name}@local` });
    await dialog().getByRole('button', { name: /^(add to the group|zur gruppe hinzufügen)$/i }).click();
    await dialog().getByRole('button', { name: new RegExp(`^(remove ${name}@local from the group|${name}@local aus der gruppe entfernen)$`, 'i') }).waitFor();
    await a11y('group members');
    assert.equal(await audit(), 200, 'the permission of the group role applies');
    const removed = page.waitForResponse((r) => r.request().method() === 'DELETE' && r.url().includes('/members/'));
    await dialog().getByRole('button', { name: new RegExp(`^(remove ${name}@local from the group|${name}@local aus der gruppe entfernen)$`, 'i') }).click();
    assert.ok((await removed).ok(), 'removed');
    assert.equal(await audit(), 403, 'removed from the group: the permission ends');
    await dialog().getByRole('button', { name: /^(close|schließen)$/i }).last().click();

    // edit the person: name, user name and the role directly
    await page.goto(`${BASE}/app/admin/users${'?q=' + name}`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^(edit ${name}@local|${name}@local bearbeiten)$`, 'i') }).click();
    await dialog().getByLabel(/^(display name|anzeigename)/i).fill(`Administered renamed ${run}`);
    await dialog().getByLabel(/^(user name|benutzername)/i).fill(`admalias${run}`);
    await dialog().getByRole('group', { name: /^(roles|rollen)$/i }).getByRole('checkbox', { name: `Auditors ${run}` }).check();
    await save();
    assert.equal(await audit(), 200, 'the role given directly applies');
    const me = await p2.evaluate(async () => (await (await __e2eFetch('/api/v1/auth/me')).json()).user);
    assert.equal(me.display_name, `Administered renamed ${run}`);

    // an upload quota of its own: the person sees it in the profile
    await page.getByRole('button', { name: new RegExp(`^(edit ${name}@local|${name}@local bearbeiten)$`, 'i') }).click();
    await dialog().getByText(/(of 5\.0 GB used \(limit of the site\)|von 5\.0 GB belegt \(grenze der website\))/i).waitFor();
    await dialog().getByLabel(/^(upload quota \(mb\)|upload-kontingent \(mb\))/i).fill('300');
    await save();
    assert.equal((await call('GET', `/api/v1/admin/users/${me.id}`)).upload_quota_mb, 300);
    await p2.goto(`${BASE}/app/profile`);
    const quota = p2.locator('section', { has: p2.getByRole('heading', { name: /^(storage for uploads|speicher für uploads)$/i }) });
    await quota.getByText(/(0 B of 300\.0 MB used \(limit of your account\)|0 B von 300\.0 MB belegt \(grenze ihres kontos\))/i).waitFor();
    await quota.getByRole('meter').waitFor();

    // business card of the person
    await page.getByRole('button', { name: new RegExp(`^(business card|visitenkarte): ${name}@local$`, 'i') }).click();
    await dialog().getByRole('button', { name: /^(save|speichern)$/i }).waitFor();
    await save();
    await dialog().getByRole('button', { name: /^(close|schließen)$/i }).first().click();

    // e-mail addresses and sessions of the person
    await page.getByRole('button', { name: new RegExp(`^(e-mail & sign-ins|e-mail & anmeldungen): ${name}@local$`, 'i') }).click();
    const id = dialog();
    const addMail = async (a) => {
      await id.getByLabel(/^(add an address|adresse hinzufügen)/i).fill(a);
      await clearToasts();
      await id.getByRole('button', { name: /^(add|hinzufügen)$/i }).click();
      await toastOn(/address added and confirmed|adresse hinzugefügt und bestätigt/i);
      // the list is drawn again: the next address goes into the new field
      await id.getByText(a).first().waitFor();
    };
    await addMail(`adm${run}@example.invalid`);
    await addMail(`adm${run}-2@example.invalid`);
    await id.getByRole('button', { name: new RegExp(`^(make primary|als primär festlegen): adm${run}-2@example.invalid$`, 'i') }).click();
    await toastOn(/primary address changed|primäre adresse geändert/i);
    await id.getByRole('button', { name: new RegExp(`^(remove|entfernen)`, 'i') }).first().click();
    await page.getByRole('dialog').filter({ hasText: `adm${run}@example.invalid` }).getByRole('button', { name: /^(remove|entfernen)$/i }).last().click();
    await toastOn(/address removed|adresse entfernt/i);
    await a11y('e-mail and sign-ins of a person');
    // a single session, then all
    await id.getByRole('button', { name: /^(sign out|abmelden):/i }).first().click();
    await page.getByRole('dialog').getByRole('button', { name: /^(sign out|abmelden)$/i }).last().click();
    await toastOn(/session ended|sitzung beendet/i);
    assert.equal(await p2.evaluate(async () => (await (await __e2eFetch('/api/v1/auth/me')).json()).user), null, 'the session was ended');
    await signIn();
    const ctx3 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
    const p3 = await ctx3.newPage();
    await signIn(p3); // two sessions
    await page.getByRole('dialog').getByRole('button', { name: /^(close|schließen)$/i }).first().click();
    await page.getByRole('button', { name: new RegExp(`^(e-mail & sign-ins|e-mail & anmeldungen): ${name}@local$`, 'i') }).click();
    await dialog().getByRole('button', { name: /^(end all sessions|alle sitzungen beenden)$/i }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(end all sessions|alle sitzungen beenden)$/i }).last().click();
    await toastOn(/sessions ended|sitzungen beendet/i);
    for (const p of [p2, p3]) assert.equal(await p.evaluate(async () => (await (await __e2eFetch('/api/v1/auth/me')).json()).user), null, 'all sessions ended');
    await ctx3.close();
    await dialog().getByRole('button', { name: /^(close|schließen)$/i }).first().click();

    // overview of the permissions of the person
    await page.goto(`${BASE}/app/admin/permissions`);
    await idle();
    await a11y('permission overview');

    // the defaults of all signed-in users: changed and set back
    await page.goto(`${BASE}/app/admin/roles`);
    await idle();
    await page.getByRole('button', { name: /^(edit|bearbeiten): (permissions of all signed-in users|rechte aller angemeldeten benutzer)$/i }).click();
    await save();

    // delete person, group and role
    await page.goto(`${BASE}/app/admin/users${'?q=' + name}`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^(delete ${name}@local|${name}@local löschen)$`, 'i') }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(delete|löschen)$/i }).click();
    await toastOn(/^(deleted\.|gelöscht\.)$/i);
    for (const [path, label] of [['groups', `Audit team ${run}`], ['roles', `Auditors ${run}`]]) {
      await page.goto(`${BASE}/app/admin/${path}`);
      await idle();
      await page.getByRole('button', { name: new RegExp(`^(delete ${label}|${label} löschen)$`, 'i') }).click();
      await page.getByRole('dialog').getByRole('button', { name: /^(delete|löschen)$/i }).click();
      await page.getByRole('rowheader', { name: label, exact: true }).waitFor({ state: 'detached' });
    }
  } finally {
    await ctx2.close();
  }
});

test('category administration: a permission for a person takes effect and ends, order, move, duplicate, history, rollback of texts and of the structure, insights', async () => {
  const name = `catu${run}`;
  const pw = 'Catu-Passw0rd-1!';
  const u = await call('POST', '/api/v1/admin/users', { username: name, password: pw, display_name: `Cat User ${run}` });
  const top = (await call('POST', '/api/v1/categories', { titles: { en: `Admin ${run}` } })).id;
  const one = (await call('POST', '/api/v1/categories', { titles: { en: `One ${run}` }, parent_id: top })).id;
  const two = (await call('POST', '/api/v1/categories', { titles: { en: `Two ${run}` }, parent_id: top })).id;
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`category user: ${e.message}`));
  const toastOn = (re) => page.locator('.ew-toast', { hasText: re }).first().waitFor();
  const sees = async (id) => p2.evaluate(async (id) => (await __e2eFetch(`/api/v1/categories/${id}`)).status, id);
  try {
    await p2.goto(BASE + '/app/login?local=1');
    await p2.locator('input[name=username]').fill(name);
    await p2.locator('input[type=password]').fill(pw);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    assert.notEqual(await sees(top), 200, 'no access before the rule');

    // a rule for the person, added in the interface: it waits in the table
    // until the settings are saved
    await page.goto(`${BASE}/c/${top}/settings?tab=permissions`);
    await idle();
    await page.getByRole('button', { name: /^(add permission|berechtigung hinzufügen)$/i }).click();
    let dlg = page.getByRole('dialog');
    await dlg.getByLabel(/^(applies to|gilt für)/i).selectOption('user');
    await pickPerson(dlg, `${name}@local`);
    await dlg.getByRole('button', { name: /^(add permission|berechtigung hinzufügen)$/i }).click();
    // the rule names the person, not only an id
    const subject = `Cat User ${run} (${name}@local)`;
    const personRow = page.getByRole('row', { name: new RegExp(subject.replace(/[()]/g, '\\$&')) });
    await personRow.getByRole('cell', { name: /^(new|neu)$/i }).waitFor();
    await page.getByRole('tab', { name: /(changed|geändert)\)$/i, selected: true }).waitFor();
    await a11y('category permissions with a change not saved yet');
    assert.notEqual(await sees(top), 200, 'nothing applies before saving');
    // Cancel drops the change (after asking)
    await page.locator('.ew-settings-actions').getByRole('button', { name: /^(cancel|abbrechen)$/i }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(discard changes|änderungen verwerfen)$/i }).click();
    // back on the category (its address may be a readable path)
    await page.waitForURL((x) => !x.pathname.endsWith('/settings'));
    assert.equal((await call('GET', `/api/v1/categories/${top}/acl`)).own.filter((r) => r.subject_type === 'user' && r.subject_id === u.id).length, 0, 'cancelled: no rule');
    await page.goto(`${BASE}/c/${top}/settings?tab=permissions`);
    await idle();
    await page.getByRole('button', { name: /^(add permission|berechtigung hinzufügen)$/i }).click();
    dlg = page.getByRole('dialog');
    await dlg.getByLabel(/^(applies to|gilt für)/i).selectOption('user');
    await pickPerson(dlg, `${name}@local`);
    await dlg.getByRole('button', { name: /^(add permission|berechtigung hinzufügen)$/i }).click();
    await saveSettings();
    await page.getByRole('rowheader', { name: new RegExp(subject.replace(/[()]/g, '\\$&')) }).waitFor();
    await a11y('category permissions');
    assert.equal(await sees(top), 200, 'the rule gives access');
    // an error in the dialog gets the focus (a screen reader reads it out)
    await page.getByRole('button', { name: /^(add permission|berechtigung hinzufügen)$/i }).click();
    dlg = page.getByRole('dialog');
    await dlg.getByLabel(/^(applies to|gilt für)/i).selectOption('user');
    await dlg.getByRole('button', { name: /^(add permission|berechtigung hinzufügen)$/i }).click();
    const err = dlg.getByRole('alert').filter({ hasText: /\S/ });
    await err.waitFor();
    assert.ok(await err.evaluate((el) => el === document.activeElement), 'the message has the focus');
    // guests: "view" and the single permissions for guests, the template Guest (the server allows nothing else), with a note
    await dlg.getByLabel(/^(applies to|gilt für)/i).selectOption('guest');
    const editBox = dlg.getByRole('checkbox', { name: /^(edit|bearbeiten)$/i });
    assert.equal(await editBox.isVisible(), false, 'no edit for guests');
    assert.equal(await dlg.getByLabel(/^(template|vorlage)/i).inputValue(), 'guest', 'the template Guest for guests');
    assert.ok(await dlg.getByRole('checkbox', { name: /^(view|ansehen)$/i }).isChecked());
    assert.ok(await dlg.getByRole('checkbox', { name: /^(read comments|kommentare lesen)$/i }).isChecked(), 'guests read comments by default');
    assert.equal(await dlg.getByRole('checkbox', { name: /^(delete own comments|eigene kommentare löschen)$/i }).isVisible(), false, 'nothing about own things for guests');
    await dlg.getByText(/guests get “view”|gäste bekommen „ansehen“/i).waitFor();
    await dlg.getByLabel(/^(applies to|gilt für)/i).selectOption('group');
    assert.equal(await editBox.isVisible(), true, 'all permissions again for a group');
    await editBox.check();
    await dlg.getByLabel(/^(applies to|gilt für)/i).selectOption('guest');
    await a11y('new rule for guests');
    await dlg.getByRole('button', { name: /^(add permission|berechtigung hinzufügen)$/i }).click();
    await saveSettings();
    const guestRule = (await call('GET', `/api/v1/categories/${top}/acl`)).own.find((r) => r.subject_type === 'guest');
    assert.deepEqual([guestRule.permissions, guestRule.actions ?? []], [1, ['core.comments.read']], 'guests: the template Guest');
    // removed in the table, kept again, removed and saved
    await page.getByRole('button', { name: /^(remove rule for|regel für) (guests|gäste)/i }).click();
    const guestRow = page.getByRole('row', { name: /^(guests|gäste)/i });
    await guestRow.getByRole('cell', { name: /^(to be removed|wird entfernt)$/i }).waitFor();
    await guestRow.getByRole('button', { name: /^(keep it: the rule|regel für)/i }).click();
    assert.equal(await guestRow.getByRole('cell', { name: /^(to be removed|wird entfernt)$/i }).count(), 0, 'kept again');
    await page.getByRole('button', { name: /^(remove rule for|regel für) (guests|gäste)/i }).click();
    await saveSettings();
    assert.equal((await call('GET', `/api/v1/categories/${top}/acl`)).own.filter((r) => r.subject_type === 'guest').length, 0, 'guest rule removed');
    // the rule changed: also edit (the one who changes it gives it from now on)
    await page.getByRole('button', { name: new RegExp(`^(edit permissions of|rechte von) .*${name}`, 'i') }).click();
    dlg = page.getByRole('dialog');
    await dlg.getByRole('checkbox', { name: /^(edit|bearbeiten)$/i }).check();
    await dlg.getByRole('button', { name: /^(apply|übernehmen)$/i }).click();
    await personRow.getByRole('cell', { name: /^(changed|geändert)$/i }).waitFor();
    await saveSettings();
    const changed = (await call('GET', `/api/v1/categories/${top}/acl`)).own.find((r) => r.subject_type === 'user' && r.subject_id === u.id);
    assert.equal(changed.permissions & 3, 3, 'view and edit');
    assert.equal(await sees(one), 200, 'the subcategory without rules uses those from above');
    // a subcategory takes the rules over and restricts them: its own rules replace those from above
    await page.goto(`${BASE}/c/${one}/settings?tab=permissions`);
    await idle();
    await page.getByRole('note').filter({ hasText: /no rules of its own|keine eigenen regeln/i }).waitFor();
    await page.getByRole('button', { name: /^(take over the rules from above|regeln von oben übernehmen)$/i }).click();
    await page.getByRole('note').filter({ hasText: /has rules of its own|hat eigene regeln/i }).waitFor();
    await a11y('category permissions with own rules');
    await page.getByRole('button', { name: new RegExp(`^(remove rule for|regel für) .*${name}`, 'i') }).click();
    await saveSettings();
    assert.equal(await sees(top), 200, 'still on the category above');
    assert.notEqual(await sees(one), 200, 'the own rules of the subcategory replace the rule from above');
    assert.equal(await sees(two), 200, 'the other subcategory still uses the rules from above');
    await page.goto(`${BASE}/c/${top}/settings?tab=permissions`);
    await idle();
    // remove it: the access ends with saving
    await page.getByRole('button', { name: new RegExp(`^(remove rule for|regel für) .*${name}`, 'i') }).click();
    await saveSettings();
    assert.notEqual(await sees(top), 200, 'access ends with the rule');
    // a subcategory taken over as it is: the plain taking over
    await page.goto(`${BASE}/c/${two}/settings?tab=permissions`);
    await idle();
    await page.getByRole('button', { name: /^(take over the rules from above|regeln von oben übernehmen)$/i }).click();
    await saveSettings();
    const topRules = (await call('GET', `/api/v1/categories/${top}/acl`)).own;
    assert.equal((await call('GET', `/api/v1/categories/${two}/acl`)).own.length, topRules.length, 'the rules from above are its own now');

    // the overview of a person's permissions: grant, change and remove a
    // rule there (saved at once, each its own action)
    await page.goto(`${BASE}/app/admin/permissions?subject_type=user&subject_id=${u.id}&user=${encodeURIComponent(name)}`);
    await idle();
    await page.getByRole('button', { name: new RegExp(`^(grant permissions in Admin ${run}|rechte vergeben in Admin ${run})$`, 'i') }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(grant permissions|rechte vergeben)$/i }).click();
    await toastOn(/permission added|berechtigung hinzugefügt/i);
    assert.equal(await sees(top), 200, 'granted in the overview');
    await page.getByRole('button', { name: new RegExp(`^(edit permissions in Admin ${run}|rechte in Admin ${run} bearbeiten)$`, 'i') }).click();
    await page.getByRole('dialog').getByRole('checkbox', { name: /^(edit|bearbeiten)$/i }).check();
    await page.getByRole('dialog').getByRole('button', { name: /^(save|speichern)$/i }).click();
    await toastOn(/^(saved|gespeichert)/i);
    await page.getByRole('button', { name: new RegExp(`^(remove permissions in Admin ${run}|rechte in Admin ${run} entfernen)$`, 'i') }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(remove|entfernen)$/i }).click();
    await toastOn(/permission removed|berechtigung entfernt/i);
    assert.notEqual(await sees(top), 200, 'removed in the overview');

    // insights of the category
    const insights = page.waitForResponse((r) => r.url().includes(`/api/v1/categories/${top}/insights`) && r.ok());
    await page.goto(`${BASE}/c/${top}/settings?tab=insights`);
    await insights;
    await idle();
    await a11y('category insights');

    // order of the subcategories (edit mode)
    await page.goto(`${BASE}/c/${top}`);
    await idle();
    const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
    if ((await edit.getAttribute('aria-pressed')) !== 'true') await edit.click();
    await page.getByRole('button', { name: new RegExp(`^(move Two ${run} up|Two ${run} nach oben)$`, 'i') }).click();
    await toastOn(/order changed|reihenfolge geändert/i);
    const order = (await call('GET', `/api/v1/categories?parent=${top}`)).map((x) => x.id);
    assert.deepEqual(order, [two, one], 'new order saved');

    // a point in time to go back to, then a change
    const before = await page.evaluate(() => { const d = new Date(Date.now() + 1000); const p = (n) => String(n).padStart(2, '0');
      return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`; });
    await page.waitForTimeout(1500); // the change below must be later than this point (seconds)
    await call('PUT', `/api/v1/categories/${one}`, { titles: { en: `One changed ${run}` } });

    // move Two into One, duplicate One to the top level
    await page.goto(`${BASE}/c/${two}`);
    await idle();
    await moreAction(/^(move|verschieben)$/i);
    dlg = page.getByRole('dialog');
    await pickCategory(dlg, /^(new parent category|neue übergeordnete kategorie)/i, `One changed ${run}`);
    await dlg.getByRole('button', { name: /^(move|verschieben)$/i }).click();
    await toastOn(/category moved|kategorie verschoben/i);
    assert.equal((await call('GET', `/api/v1/categories/${two}`)).category.parent_id, one);
    await page.goto(`${BASE}/c/${one}`);
    await idle();
    await moreAction(/^(duplicate|duplizieren)$/i);
    dlg = page.getByRole('dialog');
    await pickCategory(dlg, /^(target category|zielkategorie)/i, `Admin ${run}`);
    const duplicated = page.waitForResponse((r) => r.url().endsWith(`/api/v1/categories/${one}/duplicate`) && r.status() < 300);
    await dlg.getByRole('button', { name: /^(duplicate|duplizieren)$/i }).click();
    await toastOn(/category duplicated|kategorie dupliziert/i);
    const copy = (await (await duplicated).json()).id;
    assert.equal((await call('GET', `/api/v1/categories/${copy}`)).category.parent_id, top);

    // history and rollback to the point in time: the title of One is back
    await page.goto(`${BASE}/c/${top}/settings?tab=history`);
    await idle();
    await page.getByLabel(/^(point in time|zeitpunkt)/i).fill(before);
    await page.getByRole('button', { name: /^(reset to this point in time|auf diesen zeitpunkt zurücksetzen)$/i }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(reset to this point in time|auf diesen zeitpunkt zurücksetzen)$/i }).click();
    await toastOn(/rollback done|zurückgesetzt/i);
    assert.equal((await call('GET', `/api/v1/categories/${one}`)).category.titles.en, `One ${run}`, 'title as before');
    // without the structure, moved or new categories stay
    assert.equal((await call('GET', `/api/v1/categories/${two}`)).category.parent_id, one, 'moves stay');

    // with the structure: only together with all subcategories
    await page.goto(`${BASE}/c/${top}/settings?tab=history`);
    await idle();
    const structure = page.getByRole('checkbox', { name: /include moved and new categories|verschobene und neue kategorien einbeziehen/i });
    const recursive = page.getByRole('checkbox', { name: /include all subcategories|alle unterkategorien einbeziehen/i });
    await recursive.uncheck();
    assert.equal(await structure.isDisabled(), true, 'structure needs all subcategories');
    await recursive.check();
    await structure.check();
    await a11y('category history');
    await page.getByLabel(/^(point in time|zeitpunkt)/i).fill(before);
    await page.getByRole('button', { name: /^(reset to this point in time|auf diesen zeitpunkt zurücksetzen)$/i }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(reset to this point in time|auf diesen zeitpunkt zurücksetzen)$/i }).click();
    await toastOn(/1 newer categories moved to the trash|1 neuere kategorien in den papierkorb/i);
    assert.equal((await call('GET', `/api/v1/categories/${two}`)).category.parent_id, top, 'the move is undone');
    assert.deepEqual((await call('GET', `/api/v1/categories?parent=${top}`)).map((x) => x.id), [two, one], 'place and order as then');
    assert.equal((await page.evaluate(async (id) => (await __e2eFetch(`/api/v1/categories/${id}`)).status, copy)), 404, 'the later copy is in the trash');
  } finally {
    await ctx2.close();
  }
});


test('transfer management: a category rule and a page rule go to another person', async () => {
  const mk = async (n) => call('POST', '/api/v1/admin/users', { username: `${n}${run}`, password: 'Xfer-Passw0rd-1!', display_name: `${n} ${run}` });
  const from = await mk('xfrom');
  const to = await mk('xto');
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `Transfer ${run}` } })).id;
  const rule = await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'user', subject_id: from.id, permissions: 1 | 16 });
  const toastOn = (re) => page.locator('.ew-toast', { hasText: re }).first().waitFor();
  // the category: the rule that lets xfrom manage goes to xto
  await page.goto(`${BASE}/c/${cat}/settings?tab=permissions`);
  await idle();
  await page.getByRole('button', { name: new RegExp(`^(transfer management|verwaltungsrechte übertragen): .*xfrom${run}`, 'i') }).click();
  let dlg = page.getByRole('dialog');
  await dlg.getByLabel(/^(applies to|gilt für)/i).selectOption('user');
  await pickPerson(dlg, `xto${run}@local`);
  await a11y('transfer management');
  await dlg.getByRole('button', { name: /^(transfer management|verwaltungsrechte übertragen)$/i }).click();
  await toastOn(/management transferred|verwaltungsrechte übertragen/i);
  const moved = (await call('GET', `/api/v1/categories/${cat}/acl`)).own.find((r) => r.id === rule.id);
  assert.equal(moved.subject_id, to.id, 'the rule is now for xto');
  assert.equal(moved.permissions, 1 | 16, 'with the same permissions');

  // a page: the rule that lets xto give rights goes back to xfrom
  const el = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Handed ${run}`, body: { format: 'html', source: '<p>x</p>' } });
  const pr = await call('POST', `/api/v1/elements/${el.id}/acl`, { subject_type: 'user', subject_id: to.id, permissions: 1 | 32 });
  await page.goto(`${BASE}/e/${el.id}`);
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  await page.getByRole('button', { name: /^(rights|rechte)$/i }).click();
  await page.locator('dialog[open]').getByRole('button', { name: new RegExp(`^(transfer management|verwaltungsrechte übertragen): .*xto${run}`, 'i') }).click();
  dlg = page.locator('dialog[open]').last();
  await dlg.getByLabel(/^(applies to|gilt für)/i).selectOption('user');
  await pickPerson(dlg, `xfrom${run}@local`);
  await dlg.getByRole('button', { name: /^(transfer management|verwaltungsrechte übertragen)$/i }).click();
  await toastOn(/management transferred|verwaltungsrechte übertragen/i);
  const pageRule = (await call('GET', `/api/v1/elements/${el.id}/acl`)).rules.find((r) => r.id === pr.id);
  assert.equal(pageRule.subject_id, from.id, 'the page rule is now for xfrom');
  // the permissions open again with the new rule (loaded in the background):
  // wait for them, so no dialog opens after the ones closed below
  await page.locator('dialog[open]').getByRole('button', { name: new RegExp(`^(transfer management|verwaltungsrechte übertragen): .*xfrom${run}`, 'i') }).waitFor();
  // close the dialogs, then leave the edit mode as it was
  // (one Escape at a time: each waits until its dialog has closed, also on a slow machine)
  for (let i = 0; i < 5; i++) {
    const open = await page.locator('dialog[open]').count();
    if (!open) break;
    await page.keyboard.press('Escape');
    await page.waitForFunction((n) => document.querySelectorAll('dialog[open]').length < n, open, { timeout: 5000 }).catch(() => undefined);
  }
  await page.locator('dialog[open]').waitFor({ state: 'detached' });
  await idle();
  const off = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await off.getAttribute('aria-pressed')) === 'true') { await off.click(); await idle(); }
});

test('the category Website: administration page, its content and rules, protected', async () => {
  await page.goto(`${BASE}/app/admin/website`);
  await idle();
  await page.getByRole('note').filter({ hasText: /administrative level above every category|verwaltungsebene über allen kategorien/i }).waitFor();
  await a11y('administration: website');
  // a page in the Website (category 0)
  const el = await call('POST', '/api/v1/elements', { category_id: 0, type: 'core.html', title: `Footer ${run}`, body: { format: 'html', source: '<p>Imprint</p>' } });
  await page.getByRole('link', { name: /^(content of the website|inhalte der website)$/i }).click();
  // (the address may turn readable at once; the heading may be the title
  // of the welcome page on its start page)
  await idle();
  await page.locator('main h1').first().waitFor();
  assert.match(new URL(page.url()).pathname, /^\/(c\/0)?$/, 'the page of the Website is the root');
  assert.ok((await call('GET', '/api/v1/categories/0')).elements.some((x) => x.id === el.id), 'the page is in the Website');
  // edit mode: no subcategory, move, delete or copy for the Website
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  await page.getByRole('link', { name: /^(category settings|kategorie-einstellungen)$/i }).first().waitFor();
  for (const n of [/^(new subcategory|neue unterkategorie)$/i, /^(move|verschieben)$/i, /^(delete|löschen)$/i, /^(duplicate|duplizieren)$/i]) {
    assert.equal(await page.locator('main').getByRole('button', { name: n }).count(), 0, `no button ${n}`);
  }
  await page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]').click();
  await idle();
  // its settings: it stays hidden, no archive
  await page.goto(`${BASE}/c/0/settings`);
  await idle();
  assert.ok(await page.getByRole('checkbox', { name: /^(hidden category|unsichtbare kategorie)$/i }).isDisabled(), 'stays hidden');
  assert.equal(await page.getByRole('button', { name: /^(archive|archivieren)$/i }).count(), 0, 'no archive');
  await a11y('the category Website: settings');
  // its placement is the placement of the whole website (decision of the
  // project owner, 02.12.2026): the editor of the site level, without the
  // dashboard (rights of its managers: TestSiteCategory)
  await page.getByRole('tab', { name: /^(placement|platzierung)$/i }).click();
  await page.locator('.ew-help', { hasText: /blocks of the whole website|bausteine der ganzen website/i }).waitFor();
  await page.locator('.ew-placement').first().waitFor();
  assert.equal(await page.locator('main [role=alert]', { hasText: /\S/ }).count(), 0, 'the editor loads (no error)');
  await a11y('the category Website: placement');
  await page.goto(`${BASE}/app/admin/website`);
  await idle();
  assert.equal(await page.getByRole('link', { name: /^(placement of the website|platzierung der website)$/i }).getAttribute('href'), '/c/0/settings?tab=placement');
  // (the server refuses deleting, moving, copying and archiving too: TestSiteCategory)
  await call('DELETE', `/api/v1/elements/${el.id}`);
});
test('help texts: explanations hidden by default, shown with "?" or in the profile, notes to fill in always there', async () => {
  await page.goto(`${BASE}/app/profile`);
  await idle();
  const editorHelp = page.locator('.ew-help', { hasText: /^(both editors save markdown|beide editoren speichern markdown)/i });
  const rules = page.locator('.ew-help', { hasText: /^(at least 12 characters|mindestens 12 zeichen)/i });
  // off by default: the explanation is gone, also for screen readers; the
  // rules for the password stay
  await editorHelp.waitFor({ state: 'attached' });
  assert.equal(await editorHelp.isVisible(), false);
  const editorSel = page.getByLabel(/^(editor for pages|editor für seiten)$/i).first();
  const helpId = await editorHelp.getAttribute('id');
  assert.ok(!((await editorSel.getAttribute('aria-describedby')) ?? '').split(' ').includes(helpId), 'a hidden text does not describe its field');
  if (await rules.count()) assert.equal(await rules.first().isVisible(), true);
  const box = page.getByRole('checkbox', { name: /^(show help texts|hilfetexte anzeigen)$/i });
  assert.equal(await box.isChecked(), false);
  // the "?" button switches it on, for the person (it stays after loading)
  const toggle = page.getByRole('button', { name: /^(help texts|hilfetexte)$/i });
  assert.equal(await toggle.getAttribute('aria-pressed'), 'false');
  await toggle.click();
  await editorHelp.waitFor();
  assert.equal(await toggle.getAttribute('aria-pressed'), 'true');
  await page.waitForFunction((id) => (document.querySelector('[aria-describedby*="' + id + '"]') !== null), helpId);
  await a11y('help texts shown');
  await page.reload();
  await idle();
  await page.locator('.ew-help', { hasText: /^(both editors save markdown|beide editoren speichern markdown)/i }).waitFor();
  assert.equal(await page.getByRole('checkbox', { name: /^(show help texts|hilfetexte anzeigen)$/i }).isChecked(), true);
  // off again in the profile
  await page.getByRole('checkbox', { name: /^(show help texts|hilfetexte anzeigen)$/i }).uncheck();
  await page.locator('form.ew-form').first().getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-help', { hasText: /^(both editors save markdown|beide editoren speichern markdown)/i }).waitFor({ state: 'hidden' });
  assert.equal(await page.getByRole('button', { name: /^(help texts|hilfetexte)$/i }).getAttribute('aria-pressed'), 'false');
});

test('own profile: data, e-mail addresses, notifications, watches, feed keys, API keys, SSH keys, sessions, password', async () => {
  const name = `prof${run}`;
  const pw = 'Prof-Passw0rd-1!';
  const pw2 = 'Prof-Passw0rd-2!';
  await call('POST', '/api/v1/admin/users', { username: name, password: pw, display_name: `Profile ${run}` });
  const smtp = await smtpFake();
  const prevMail = await call('GET', '/api/v1/admin/settings');
  await call('PUT', '/api/v1/admin/settings', { mail: { ...prevMail.config.mail, enabled: true, transport: 'smtp', from: prevMail.config.mail.from || 'wiki@example.invalid',
    smtp: { ...prevMail.config.mail.smtp, host: '127.0.0.1', port: smtp.port, security: 'none', username: '', password: '' } } });
  const login = async (p, password) => {
    await p.goto(BASE + '/app/login?local=1');
    await p.locator('input[name=username]').fill(name);
    await p.locator('input[type=password]').fill(password);
    await p.keyboard.press('Enter');
    await p.waitForURL((u) => !u.pathname.startsWith('/app/login'));
  };
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const ctx3 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const p2 = await ctx2.newPage();
  const p3 = await ctx3.newPage();
  p2.on('pageerror', (e) => errors.push(`profile: ${e.message}`));
  const logged = errors.length;
  // one toast of its own; old toasts are cleared first where the text repeats
  const toastOn = (p, re) => p.locator('.ew-toast', { hasText: re }).first().waitFor();
  const clearToasts = (p) => p.evaluate(() => document.querySelectorAll('.ew-toast').forEach((e) => e.remove()));
  const confirm = (p, re) => p.getByRole('dialog').getByRole('button', { name: re }).click();
  try {
    await login(p2, pw);
    await login(p3, pw); // a second session, ended from the profile below
    // a watch to remove later (set where the category is shown), on a
    // category the person may see (a new wiki has none for everybody)
    const cat = await call('POST', '/api/v1/categories', { titles: { en: `Watched ${run}` } });
    await call('POST', `/api/v1/categories/${cat.id}/acl`, { subject_type: 'authenticated', permissions: 1 });
    await p2.evaluate(async (id) => (await __e2eFetch('/api/v1/me/watches', { method: 'PUT', headers: { 'X-Requested-With': 'ewiki', 'Content-Type': 'application/json' },
      body: JSON.stringify({ target_type: 'category', target_id: id, mode: 'link', frequency: 'weekly' }) })).status, cat.id);
    await p2.goto(BASE + '/app/profile');
    await p2.locator('#ew-ak-h').waitFor();
    await idle();

    // data and user name
    const data = p2.locator('section[aria-labelledby="ew-pr-h"]');
    await data.getByLabel(/^(display name|anzeigename)/i).fill(`Profile renamed ${run}`);
    await data.getByLabel(/^(user name|benutzername)/i).fill(`alias${run}`);
    await clearToasts(p2);
    await data.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await toastOn(p2, /^(saved\.|gespeichert\.)/i);
    const me = await p2.evaluate(async () => (await (await __e2eFetch('/api/v1/auth/me')).json()).user);
    assert.equal(me.display_name, `Profile renamed ${run}`);
    assert.equal(me.alias, `alias${run}`);

    // a further e-mail address: confirmation link, then primary, then the old one is removed
    const addr = `prof${run}@example.invalid`;
    const addr2 = `prof${run}-2@example.invalid`;
    const emails = p2.locator('section', { has: p2.getByRole('heading', { name: /^(e-mail addresses|e-mail-adressen)$/i }) });
    const addMail = async (a) => {
      await emails.getByLabel(/^(add an address|adresse hinzufügen)/i).fill(a);
      await emails.getByRole('button', { name: /^(add|hinzufügen)$/i }).click();
      await toastOn(p2, new RegExp(a.replace(/[.+]/g, '\\$&')));
    };
    const linkFor = async (a, after = 0) => {
      const deadline = Date.now() + 15000;
      let mail;
      while (!(mail = smtp.mails.slice(after).find((m) => m.to.includes(a))) && Date.now() < deadline) await p2.waitForTimeout(50);
      const link = /\/app\/verify-email\?token=[A-Za-z0-9_-]+/.exec(mail?.text ?? '')?.[0];
      assert.ok(link, `confirmation link in the e-mail: ${mail?.text}`);
      return link;
    };
    await addMail(addr);
    // send the confirmation again: a second mail with a fresh link
    const before = smtp.mails.length;
    await emails.getByRole('button', { name: new RegExp(`^(send confirmation again|bestätigung erneut senden): ${addr}$`, 'i') }).click();
    await toastOn(p2, new RegExp(addr.replace(/[.+]/g, '\\$&')));
    await p2.goto(BASE + await linkFor(addr, before));
    await p2.locator('.ew-notice--ok', { hasText: addr }).waitFor();
    await a11y('e-mail address confirmed', p2);
    await p2.goto(BASE + '/app/profile');
    await p2.locator('#ew-ak-h').waitFor();
    await addMail(addr2);
    await p2.goto(BASE + await linkFor(addr2));
    await p2.locator('.ew-notice--ok', { hasText: addr2 }).waitFor();
    await p2.goto(BASE + '/app/profile');
    await p2.locator('#ew-ak-h').waitFor();
    const row = (a) => emails.getByRole('row').filter({ hasText: a });
    await row(addr2).getByRole('button', { name: /^(make primary|als primär festlegen)/i }).click();
    await toastOn(p2, /primary address changed|primäre adresse geändert/i);
    await row(addr).getByRole('button', { name: /^(remove|entfernen)/i }).click();
    await confirm(p2, /^(remove|entfernen)$/i);
    await toastOn(p2, /address removed|adresse entfernt/i);
    await row(addr).waitFor({ state: 'detached' });

    // e-mail notifications
    const notify = p2.locator('section[aria-labelledby="ew-nt-h"]');
    const box = notify.getByRole('checkbox').first();
    const was = await box.isChecked();
    await box.setChecked(!was);
    await clearToasts(p2);
    await notify.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await toastOn(p2, /^(saved\.|gespeichert\.)/i);

    // stop watching
    const watches = p2.locator('section[aria-labelledby="ew-wt-h"]');
    await watches.getByRole('button', { name: /^(stop watching|nicht mehr beobachten):/i }).first().click();
    await toastOn(p2, /watch removed|beobachtung beendet/i);

    // the feed keys: the list, an action that fails says so (regression: the
    // feed buttons swallowed errors), delete one, delete all
    for (const name of [`Reader ${run}`, `Phone ${run}`]) {
      assert.equal(await p2.evaluate(async (name) => (await __e2eFetch('/api/v1/me/feed-keys', { method: 'POST', headers: { 'X-Requested-With': 'ewiki', 'Content-Type': 'application/json' },
        body: JSON.stringify({ name }) })).status, name), 201);
    }
    await p2.reload();
    await idle();
    const feeds = p2.locator('#ew-feeds');
    await feeds.getByText(`Reader ${run}`).waitFor();
    await p2.route('**/api/v1/me/feed-keys/*', (route) => route.fulfill({ status: 422, contentType: 'application/json',
      body: JSON.stringify({ error: { code: 'e2e', message: `E2E refused ${run}` } }) }), { times: 1 });
    await feeds.getByRole('button', { name: new RegExp(`^(delete|löschen): Reader ${run}$`, 'i') }).click();
    await confirm(p2, /^(delete|löschen)$/i);
    await toastOn(p2, new RegExp(`E2E refused ${run}`));
    await feeds.getByRole('button', { name: new RegExp(`^(delete|löschen): Reader ${run}$`, 'i') }).click();
    await confirm(p2, /^(delete|löschen)$/i);
    await toastOn(p2, /feed key deleted|feed-schlüssel gelöscht/i);
    await feeds.getByText(`Reader ${run}`).waitFor({ state: 'detached' });
    await feeds.getByText(`Phone ${run}`).waitFor();
    await feeds.getByRole('button', { name: /^(delete all feed keys|alle feed-schlüssel löschen)$/i }).click();
    await confirm(p2, /^(delete all feed keys|alle feed-schlüssel löschen)$/i);
    await toastOn(p2, /all feed keys deleted|alle feed-schlüssel gelöscht/i);
    await feeds.getByText(/no personal feed|keine persönlichen feed/i).waitFor();

    // API key: create, show once, change its limit, revoke
    await p2.getByRole('button', { name: /^(create api key|api-key erstellen)$/i }).click();
    let dlg = p2.getByRole('dialog');
    await dlg.getByLabel(/^name/i).fill(`Key ${run}`);
    await dlg.getByLabel(/^(requests per second|anfragen pro sekunde)/i).fill('5');
    await dlg.getByRole('button', { name: /^(create|erstellen)$/i }).click();
    dlg = p2.getByRole('dialog', { name: /api key created|api-key erstellt/i });
    const token = (await dlg.locator('pre').textContent()).trim();
    assert.ok(token.length > 20, 'the token is shown once');
    await a11y('API key created', p2);
    await dlg.getByRole('button', { name: /^(close|schließen)$/i }).last().click();
    await p2.getByRole('rowheader', { name: `Key ${run}`, exact: true }).waitFor();
    assert.equal((await p2.content()).includes(token), false, 'the token is not shown again');
    await p2.getByRole('button', { name: new RegExp(`^(edit the limit of|grenze von) .Key ${run}`, 'i') }).click();
    dlg = p2.getByRole('dialog');
    await dlg.getByLabel(/^(requests per second|anfragen pro sekunde)/i).fill('7');
    await dlg.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await p2.getByRole('row').filter({ has: p2.getByRole('rowheader', { name: `Key ${run}`, exact: true }) }).filter({ hasText: /(^|[^0-9])7\/s/ }).waitFor();
    await p2.getByRole('button', { name: new RegExp(`^(revoke Key ${run}|Key ${run} widerrufen)$`, 'i') }).click();
    await confirm(p2, /^(revoke|widerrufen)$/i);
    await toastOn(p2, /^(revoked|widerrufen)$/i);

    // SSH key: add and remove
    const { publicKey } = generateKeyPairSync('ed25519');
    const raw = Buffer.from(publicKey.export({ format: 'jwk' }).x, 'base64url');
    const str = (b) => { const l = Buffer.alloc(4); l.writeUInt32BE(b.length); return Buffer.concat([l, b]); };
    const sshKey = `ssh-ed25519 ${Buffer.concat([str(Buffer.from('ssh-ed25519')), str(raw)]).toString('base64')} e2e`;
    await p2.getByRole('button', { name: /^(add ssh key|ssh-schlüssel hinzufügen)$/i }).click();
    dlg = p2.getByRole('dialog');
    await dlg.getByLabel(/^name/i).fill(`Laptop ${run}`);
    await dlg.getByLabel(/^(public key|öffentlicher schlüssel)/i).fill(sshKey);
    await dlg.getByRole('button', { name: /^(add ssh key|ssh-schlüssel hinzufügen)$/i }).click();
    await toastOn(p2, /ssh key added|ssh-schlüssel hinzugefügt/i);
    await p2.getByRole('button', { name: new RegExp(`^(remove Laptop ${run}|Laptop ${run} entfernen)$`, 'i') }).click();
    await confirm(p2, /^(remove|entfernen)$/i);
    await p2.getByRole('rowheader', { name: `Laptop ${run}`, exact: true }).waitFor({ state: 'detached' });

    // end the other session: that browser is signed out
    const sessions = p2.locator('section', { has: p2.getByRole('heading', { name: /^(sessions|sitzungen)$/i }) });
    await sessions.getByRole('button', { name: /^(sign out|abmelden):/i }).first().click();
    await confirm(p2, /^(sign out|abmelden)$/i);
    await toastOn(p2, /session ended|sitzung beendet/i);
    assert.equal(await p3.evaluate(async () => (await (await __e2eFetch('/api/v1/auth/me')).json()).user), null, 'the ended session is signed out');
    assert.equal(await p3.evaluate(async () => (await __e2eFetch('/api/v1/me/sessions')).status), 401, 'the ended session gets no data');

    // password: wrong repetition refused in the form, then changed
    const pwf = p2.locator('section[aria-labelledby="ew-pw-h"]');
    await pwf.getByLabel(/^(current password|aktuelles passwort)/i).fill(pw);
    await pwf.getByLabel(/^(new password|neues passwort)$/i).fill(pw2);
    await pwf.getByLabel(/^(repeat new password|neues passwort wiederholen)/i).fill(pw2);
    await pwf.getByRole('button', { name: /^(change password|passwort ändern)$/i }).click();
    await toastOn(p2, /password changed|passwort geändert/i);
    await a11y('own profile', p2);
    await login(p3, pw2);
  } finally {
    await ctx2.close();
    await ctx3.close();
    await call('PUT', '/api/v1/admin/settings', { mail: prevMail.config.mail });
    smtp.close();
    // ended sessions answer 401 on purpose
    errors.splice(logged, errors.length - logged, ...errors.slice(logged).filter((e) => !/status of (401|422)/.test(e)));
  }
});

test('administration overview: tiles with links, update commands, narrow and wide, light and dark', async () => {
  // the start page of the administration is the overview
  await page.goto(`${BASE}/app/admin`);
  await idle();
  await page.waitForSelector('.ew-overview');
  assert.match((await page.locator('.ew-admin-panel h1').textContent()) ?? '', /^(overview|übersicht)$/i);
  assert.equal(await page.locator('.ew-admin nav.ew-adminnav a[aria-current="page"]').getAttribute('href'), '/app/admin/overview');
  for (const id of ['health', 'updates', 'security', 'plugins', 'users', 'license']) {
    assert.equal(await page.locator(`.ew-overview section[aria-labelledby="ew-ov-${id}"]`).count(), 1, `tile ${id}`);
  }
  // the update tile: filled after the check (or its failure), with the
  // commands to install an update; the wiki offers no button for the core
  const updates = page.locator('section[aria-labelledby="ew-ov-updates"]');
  await page.waitForFunction(() => document.querySelector('section[aria-labelledby="ew-ov-updates"] [aria-busy="false"]'));
  assert.ok(/docker compose|scripts\/update\.sh/.test((await updates.textContent()) ?? ''), 'update commands');
  assert.equal(await updates.locator('button').count(), 0, 'no update button for the core');
  // users: a deactivated account is counted
  const users = page.locator('section[aria-labelledby="ew-ov-users"] dd');
  const disabledBefore = Number(await users.nth(1).textContent());
  const u = await call('POST', '/api/v1/admin/users', { username: `ov${run}`, password: 'Ov-Passw0rd-123!' });
  await call('PUT', `/api/v1/admin/users/${u.id}`, { disabled: true });
  await page.reload();
  await idle();
  assert.equal(Number(await page.locator('section[aria-labelledby="ew-ov-users"] dd').nth(1).textContent()), disabledBefore + 1, 'deactivated accounts');
  await a11y('administration overview');
  // narrow: one column, nothing wider than the screen; wide: several columns
  const size = page.viewportSize();
  try {
    await page.setViewportSize({ width: 390, height: 800 });
    await idle();
    // what sticks out of its tile (named for the report)
    const overflow = await page.evaluate(() => [...document.querySelectorAll('.ew-overview > section')].flatMap((sec) => {
      const right = sec.getBoundingClientRect().right;
      return [...sec.querySelectorAll('*')].filter((el) => el.getBoundingClientRect().right > right + 1)
        .map((el) => `${sec.getAttribute('aria-labelledby')}: <${el.tagName.toLowerCase()} class="${el.className}"> ${(el.textContent ?? '').slice(0, 60)}`);
    }));
    assert.deepEqual(overflow, [], 'overview wider than a narrow screen');
    assert.ok(await page.evaluate(() => document.querySelector('.ew-overview').scrollWidth <= document.querySelector('.ew-overview').clientWidth + 1), 'overview scrolls sideways');
    await a11y('administration overview (narrow)');
    await page.setViewportSize({ width: 1400, height: 900 });
    await idle();
    const tops = await page.locator('.ew-overview > section').evaluateAll((els) => new Set(els.map((el) => Math.round(el.getBoundingClientRect().top))).size);
    assert.ok(tops < 6, 'tiles side by side on a wide screen');
  } finally {
    if (size) await page.setViewportSize(size);
  }
  // dark colour scheme
  const uiBefore = (await call('GET', '/api/v1/admin/settings')).config.ui;
  await call('PUT', '/api/v1/admin/settings', { ui: { ...uiBefore, template: 'theme.wiki' } });
  await call('PUT', '/api/v1/scheme', { scheme: 'dark' });
  try {
    await page.goto(`${BASE}/app/admin/overview`);
    await idle();
    await page.waitForFunction(() => document.querySelector('section[aria-labelledby="ew-ov-updates"] [aria-busy="false"]'));
    await a11y('administration overview (dark)');
  } finally {
    await call('PUT', '/api/v1/scheme', { scheme: '' });
    await call('PUT', '/api/v1/admin/settings', { ui: uiBefore });
  }
  // the heading of a tile leads to its page
  await page.goto(`${BASE}/app/admin`);
  await idle();
  await page.locator('#ew-ov-users a').click();
  await page.waitForURL(/\/admin\/users$/);
});

test('pop-up notification: shown once as a dialog, then in the bell', async () => {
  await page.goto(BASE + '/');
  await idle();
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Pop-ups ${run}` } });
  const wf = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'workflow.process', title: `Pop-up ${run}`, body: {
    fields: [{ id: 'name', label: 'Name', type: 'text', required: true }],
    steps: [{ id: 'tell', name: 'Tell', type: 'notify', next: 'done', notify: { to: 'starter', channel: 'inbox', popup: true, subject: 'Answer for {{field.name}}', body: 'Line one\nLine two' } },
      { id: 'done', name: 'Done', type: 'end', outcome: 'success' }],
  } });
  const popups = async (n) => {
    // the message step runs in the background (at most half a minute)
    for (let i = 0; i < 120; i++) {
      const res = await call('GET', '/api/v1/me/inbox/popups');
      if (res.items.length >= n) return res.items;
      await page.waitForTimeout(500);
    }
    throw new Error('no pop-up arrived');
  };
  try {
    for (const scheme of ['light', 'dark']) {
      await call('POST', `/api/v1/x/workflow.process/elements/${wf.id}/instances`, { data: { name: `${scheme} ${run}` } });
      await popups(1);
      await call('PUT', '/api/v1/scheme', { scheme });
      await page.goto(BASE + '/');
      const dlg = page.getByRole('dialog', { name: `Answer for ${scheme} ${run}` });
      await dlg.waitFor();
      await dlg.getByText('Line two').waitFor();
      // the focus is inside the dialog, on its first button
      assert.ok(await page.evaluate(() => !!document.activeElement?.closest('dialog')), 'focus in the pop-up');
      await a11y(`pop-up notification (${scheme})`);
      await page.keyboard.press('Escape');
      await dlg.waitFor({ state: 'detached' });
      // shown once: not again after a reload, but read in the bell
      await page.reload();
      await idle();
      assert.equal(await page.getByRole('dialog').count(), 0, 'the pop-up comes once');
      const inbox = await call('GET', '/api/v1/me/inbox?limit=5');
      const n = inbox.items.find((x) => x.title === `Answer for ${scheme} ${run}`);
      assert.ok(n && n.popup && n.read_at, 'the pop-up stays, read, in the bell');
    }
  } finally {
    await call('PUT', '/api/v1/scheme', { scheme: '' });
  }
});

test('all notifications: from the bell, older ones, only unread ones, who caused each, read and delete, light and dark', async () => {
  const me = (await call('GET', '/api/v1/auth/me')).user;
  // nobody is notified about their own actions: a second person shares with
  // this one (both in one group, so they may find each other)
  const pw = 'Notice-Passw0rd-1!';
  const name = `nt${run}`.toLowerCase().slice(0, 30);
  const g = await call('POST', '/api/v1/admin/groups', { name: `Notices ${run}` });
  const sender = await call('POST', '/api/v1/admin/users', { username: name, password: pw, display_name: `Notice Sender ${run}`, groups: [g.id] });
  await call('PUT', `/api/v1/admin/groups/${g.id}/members/${me.id}`);
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Notices ${run}` } });
  await call('POST', `/api/v1/categories/${cat.id}/acl`, { subject_type: 'authenticated', permissions: 1 });
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  const p2 = await ctx2.newPage();
  try {
    await p2.goto(BASE + '/app/login');
    await p2.getByLabel(/user ?name|benutzername/i).fill(name);
    await p2.getByLabel(/^(password|passwort)/i).fill(pw);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    // more than one page (30)
    const sent = await p2.evaluate(async ([cat, to, run]) => {
      let n = 0;
      for (let i = 0; i < 32; i++) {
        const res = await __e2eFetch('/api/v1/x/core.share/share', { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'ewiki' },
          body: JSON.stringify({ target_type: 'category', target_id: cat, users: [to], message: `Notice ${i} ${run}` }) });
        if (res.ok) n++;
      }
      return n;
    }, [cat.id, me.id, run]);
    assert.equal(sent, 32, 'shared 32 times');
  } finally {
    await ctx2.close();
  }
  const newest = (await call('GET', '/api/v1/me/inbox?limit=1')).items[0];
  assert.equal(newest.actor_id, sender.id, 'who caused it, with the id for the menu');
  try {
    for (const scheme of ['light', 'dark']) {
      await call('PUT', '/api/v1/scheme', { scheme });
      // the way in: the link at the bottom of the bell
      await page.goto(BASE + '/');
      await idle();
      await page.getByRole('button', { name: /^(notifications|benachrichtigungen)/i }).click();
      await page.locator('.ew-inbox').getByRole('link', { name: /^(show all notifications|alle benachrichtigungen anzeigen)$/i }).click();
      await page.waitForURL(/\/notifications$/);
      await page.getByRole('heading', { level: 1, name: /^(all notifications|alle benachrichtigungen)$/i }).waitFor();
      const items = page.locator('.ew-notif-list > li.ew-notif');
      await items.first().waitFor();
      assert.equal(await items.count(), 30, 'one page');
      assert.equal(await page.locator('.ew-inbox').isVisible(), false, 'the bell closed');
      // who caused it: the name with the menu on names
      await items.first().locator('.ew-person').waitFor();
      await a11y(`all notifications (${scheme})`);
      // older ones: the focus moves on to the first new one
      await page.getByRole('button', { name: /^(show older ones|ältere anzeigen)$/i }).click();
      await page.waitForFunction(() => document.querySelectorAll('.ew-notif-list > li.ew-notif').length > 30);
      assert.equal(await page.evaluate(() => document.activeElement?.closest('li')?.matches('.ew-notif-list > li:nth-child(31)')), true, 'focus on the first older one');
      const ids = await items.evaluateAll((els) => els.map((el) => el.dataset.id));
      assert.equal(new Set(ids).size, ids.length, 'no notification twice');
    }
    // mark one read: it stays, without the unread mark; only unread ones: it is gone
    const first = page.locator(`.ew-notif[data-id="${newest.id}"]`);
    if (!newest.read_at) {
      await first.getByRole('button', { name: new RegExp(`^(mark as read|als gelesen markieren): ${newest.title.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`, 'i') }).click();
      await page.locator(`.ew-notif[data-id="${newest.id}"]:not(.is-unread)`).waitFor();
    }
    await page.getByRole('link', { name: /^(unread|ungelesen)$/i }).click();
    await page.waitForURL(/unread=1/);
    // the filtered list replaces the whole one: the read entry goes away
    await page.getByRole('link', { name: /^(unread|ungelesen)$/i, exact: false }).and(page.locator('[aria-current="page"]')).waitFor();
    await page.locator(`.ew-notif[data-id="${newest.id}"]`).waitFor({ state: 'detached' });
    await page.locator('.ew-notif-list > li').first().waitFor();
    assert.equal(await page.locator('.ew-notif:not(.is-unread)').count(), 0, 'only unread ones');
    await a11y('all notifications, unread');
    // delete one: gone here and in the API
    await page.getByRole('link', { name: /^(all|alle)$/i }).click();
    await page.waitForURL(/\/notifications$/);
    await page.locator(`.ew-notif[data-id="${newest.id}"]`).getByRole('button', { name: /^(delete|löschen):/i }).click();
    await page.locator(`.ew-notif[data-id="${newest.id}"]`).waitFor({ state: 'detached' });
    assert.equal((await call('GET', '/api/v1/me/inbox?limit=5')).items.some((n) => n.id === newest.id), false, 'deleted');
    // mark all read
    await page.getByRole('button', { name: /^(mark all as read|alle als gelesen markieren)$/i }).click();
    await page.getByText(/^(everything is read\.|alles ist gelesen\.)$/i).waitFor();
    assert.equal((await call('GET', '/api/v1/me/inbox?limit=1')).unread, 0);
  } finally {
    await call('PUT', '/api/v1/scheme', { scheme: '' });
    await call('DELETE', `/api/v1/admin/groups/${g.id}/members/${me.id}`);
  }
});

test('people: the menu on names and the person page – mouse, keyboard, touch, e-mail rules, guests, narrow and wide, light and dark', async () => {
  const name = `pm${run}`.toLowerCase().slice(0, 30);
  const pw = 'Pers-Passw0rd-1!';
  const display = `Person Menu ${run}`;
  const g = await call('POST', '/api/v1/admin/groups', { name: `Menu ${run}` });
  const u = await call('POST', '/api/v1/admin/users', { username: name, password: pw, display_name: display, email: `${name}@example.com`, groups: [g.id] });
  await call('PUT', `/api/v1/admin/users/${u.id}/profile`, { job_title: 'Keeper of okapis', phone: '+43 1 234 567' });
  const cat = (await call('POST', '/api/v1/categories', { titles: { en: `People ${run}` } })).id;
  await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'guest', permissions: 1 });
  await call('POST', `/api/v1/categories/${cat}/acl`, { subject_type: 'authenticated', permissions: 15 });
  // the person on a phone (touch, 390 px)
  const ctx2 = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, bypassCSP: true });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`people: ${e.message}`));
  const guestCtx = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const size = page.viewportSize();
  const nameButton = (pg, scope) => pg.locator(scope).getByRole('button', { name: new RegExp(`^${display}`) });
  const menuOf = (pg) => pg.getByRole('menu', { name: new RegExp(display) });
  const focused = (pg) => pg.evaluate(() => document.activeElement?.textContent ?? '');
  try {
    await p2.goto(BASE + '/app/login?local=1');
    await p2.locator('input[name=username]').fill(name);
    await p2.locator('input[type=password]').fill(pw);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((x) => !x.pathname.startsWith('/app/login'));
    const res = await p2.request.post(`${BASE}/api/v1/elements`, { headers: { 'X-Requested-With': 'ewiki' },
      data: { category_id: cat, type: 'core.html', title: `Okapi notes ${run}`, body: { format: 'html', source: '<p>Okapis</p>' } } });
    assert.equal(res.status(), 201);
    const el = await res.json();

    // the administrator may find everybody: the name is a button with a menu
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    const who = nameButton(page, 'footer.ew-meta');
    assert.equal(await who.getAttribute('aria-haspopup'), 'menu');
    assert.equal(await who.getAttribute('aria-expanded'), 'false');
    await who.click();
    const menu = menuOf(page);
    await menu.waitFor();
    assert.equal(await who.getAttribute('aria-expanded'), 'true');
    const mail = menu.getByRole('menuitem', { name: /^(send e-mail|e-mail senden)$/i });
    assert.equal(await mail.getAttribute('href'), `mailto:${name}@example.com`);
    await a11y('menu on a name');
    // the check of accessibility scrolls the page to the top on a page longer
    // than the window, and a scrolling page closes the menu at the name (as
    // it should): open it again there
    if (!(await menu.isVisible())) {
      await who.click();
      await menu.waitFor();
    }
    // a box beside the name that scrolls (the page tree) leaves the menu open, the focus stays
    await page.evaluate(() => document.querySelector('#ewc-sidebar')?.dispatchEvent(new Event('scroll')));
    assert.equal(await menu.isVisible(), true, 'open after a scroll beside the name');
    // keyboard: the first entry has the focus, the arrows move, Escape closes, the focus returns
    assert.match(await focused(page), /^(open profile|profil öffnen)$/i);
    await page.keyboard.press('ArrowDown');
    assert.match(await focused(page), /^(send e-mail|e-mail senden)$/i);
    await page.keyboard.press('ArrowDown');
    assert.match(await focused(page), /^(open profile|profil öffnen)$/i, 'the arrows wrap around');
    await page.keyboard.press('End');
    assert.match(await focused(page), /^(send e-mail|e-mail senden)$/i);
    await page.keyboard.press('Escape');
    await menu.waitFor({ state: 'detached' });
    assert.equal(await page.evaluate(() => document.activeElement?.classList.contains('ew-person')), true, 'the focus is back on the name');
    assert.equal(await who.getAttribute('aria-expanded'), 'false');
    // the page scrolls: the name moves, the menu closes
    await page.keyboard.press('Enter');
    await menu.waitFor();
    // (the menu listens from the next tick on: the scroll repeats until it closes)
    await page.waitForFunction((m) => { document.dispatchEvent(new Event('scroll')); return !document.getElementById(m); }, await menu.getAttribute('id'));
    await who.focus();
    // Enter opens the menu, Enter on "Open profile" opens the person page
    await page.keyboard.press('Enter');
    await menu.waitFor();
    await page.keyboard.press('Enter');
    await page.waitForURL(new RegExp(`/app/people/${u.id}$`));
    await idle();
    await page.getByRole('heading', { level: 1, name: display }).waitFor();
    await page.getByText('Keeper of okapis').waitFor();
    assert.equal(await page.getByRole('link', { name: '+43 1 234 567' }).getAttribute('href'), 'tel:+431234567');
    await page.getByRole('link', { name: `${name}@example.com` }).waitFor();
    await a11y('person page');
    // the history names the author with the menu too
    await page.goto(`${BASE}/e/${el.id}/history`);
    await idle();
    await nameButton(page, 'main table').waitFor();

    // the person, on a phone: the own name opens the menu with a tap, inside the window
    await p2.goto(`${BASE}/e/${el.id}`);
    await p2.waitForLoadState('networkidle');
    const own = nameButton(p2, 'footer.ew-meta');
    await own.tap();
    const ownMenu = menuOf(p2);
    await ownMenu.waitFor();
    const box = await ownMenu.boundingBox();
    assert.ok(box && box.x >= 0 && box.x + box.width <= 390, `the menu fits the narrow window: ${JSON.stringify(box)}`);
    await a11y('menu on a name (narrow, touch)', p2);
    await p2.keyboard.press('Escape');
    await ownMenu.waitFor({ state: 'detached' });
    // the person hides the address in the profile
    await p2.goto(`${BASE}/app/profile`);
    await p2.waitForLoadState('networkidle');
    const card = p2.locator('form.ew-card-form');
    await card.getByRole('checkbox', { name: /^(hide my e-mail address|meine e-mail-adresse verbergen)$/i }).check();
    const saved = p2.waitForResponse((r) => r.url().endsWith('/api/v1/me/profile') && r.request().method() === 'PUT');
    await card.getByRole('button', { name: /^(save|speichern)$/i }).click();
    assert.equal((await saved).status(), 200);
    // nobody else gets the address any more: no "Send e-mail"
    await page.goto(`${BASE}/app/people/${u.id}`);
    await idle();
    await page.getByRole('heading', { level: 1, name: display }).waitFor();
    assert.equal(await page.locator('a[href^="mailto:"]').count(), 0);
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    await nameButton(page, 'footer.ew-meta').click();
    await menuOf(page).waitFor();
    assert.equal(await menuOf(page).getByRole('menuitem').count(), 1, 'only "Open profile"');
    await page.keyboard.press('Escape');

    // dark and wide
    const uiBefore = (await call('GET', '/api/v1/admin/settings')).config.ui;
    await call('PUT', '/api/v1/admin/settings', { ui: { ...uiBefore, template: 'theme.wiki' } });
    await call('PUT', '/api/v1/scheme', { scheme: 'dark' });
    try {
      await page.setViewportSize({ width: 1400, height: 900 });
      await page.goto(`${BASE}/e/${el.id}`);
      await idle();
      await nameButton(page, 'footer.ew-meta').click();
      await menuOf(page).waitFor();
      await a11y('menu on a name (dark)');
      await page.keyboard.press('Escape');
      await page.goto(`${BASE}/app/people/${u.id}`);
      await idle();
      await a11y('person page (dark)');
    } finally {
      await call('PUT', '/api/v1/scheme', { scheme: '' });
      await call('PUT', '/api/v1/admin/settings', { ui: uiBefore });
    }

    // a guest sees the name as text and no person
    const guest = await guestCtx.newPage();
    await guest.goto(`${BASE}/e/${el.id}`);
    await guest.waitForLoadState('networkidle');
    await guest.locator('footer.ew-meta').getByText(display).waitFor();
    assert.equal(await guest.locator('.ew-person').count(), 0);
    await guest.goto(`${BASE}/app/people/${u.id}`);
    await guest.getByRole('heading', { level: 1, name: /^(please log in|bitte anmelden)$/i }).waitFor();
    assert.equal(await guest.getByText('Keeper of okapis').count(), 0);

    // a block rendered by the server (blog posts): the author with the menu,
    // for guests as text
    const posts = await call('POST', '/api/v1/elements', { category_id: cat, type: 'core.html', title: `Posts ${run}`,
      body: { format: 'markdown', source: `::blog{source="category:${cat}" author=yes}\n` } });
    await page.goto(`${BASE}/e/${posts.id}`);
    await idle();
    const author = nameButton(page, '.ewb-meta');
    await author.first().waitFor();
    await author.first().click();
    await menuOf(page).waitFor();
    await page.keyboard.press('Escape');
    await a11y('blog block with the menu on the author');
    await guest.goto(`${BASE}/e/${posts.id}`);
    await guest.waitForLoadState('networkidle');
    await guest.locator('.ewb-meta').getByText(display).first().waitFor();
    assert.equal(await guest.locator('.ewb-meta .ew-person').count(), 0);

    // the settings offer who sees addresses
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    assert.equal(await page.getByLabel(/^(who sees e-mail addresses of people|wer e-mail-adressen von personen sieht)/i).inputValue(), 'users');
    assert.equal(await page.getByRole('checkbox', { name: /^(people may hide their own address|personen dürfen ihre eigene adresse verbergen)/i }).isChecked(), true);
  } finally {
    if (size) await page.setViewportSize(size);
    await ctx2.close();
    await guestCtx.close();
  }
});

test('mentions: the name with the menu for who may find the person, @na**** for guests, the setting, light and dark', async () => {
  const name = `mn${run}`.toLowerCase().slice(0, 30);
  const display = `Mentioned Person ${run}`;
  await call('POST', '/api/v1/admin/users', { username: name, password: 'Ment-Passw0rd-1!', display_name: display });
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Mentions ${run}` } });
  await call('POST', `/api/v1/categories/${cat.id}/acl`, { subject_type: 'guest', permissions: 1 });
  const el = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'core.html', title: `Mentions ${run}`,
    body: { format: 'markdown', source: `Please ask @${name} about it.` } });
  const guest = await browser.newPage({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  try {
    for (const scheme of ['light', 'dark']) {
      await call('PUT', '/api/v1/scheme', { scheme });
      // the administrator may find everybody: the display name with the menu, never the handle
      await page.goto(`${BASE}/e/${el.id}`);
      await idle();
      const who = page.locator('.ew-content, main').first().getByRole('button', { name: new RegExp(`^${display}$`) });
      assert.equal(await who.getAttribute('aria-haspopup'), 'menu');
      assert.equal(await page.locator('main').getByText(`@${name}`).count(), 0, 'no handle');
      await who.click();
      await page.getByRole('menu', { name: new RegExp(display) }).waitFor();
      await a11y(`mention with the menu on names (${scheme})`);
      await page.keyboard.press('Escape');
    }
    // a guest may find nobody: two characters and stars, no name, no menu
    await guest.goto(`${BASE}/e/${el.id}`);
    await guest.getByText(`@${name.slice(0, 2)}****`).waitFor();
    assert.equal(await guest.getByText(display).count(), 0);
    // the setting: the display name for others too, still without the menu
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    const sel = page.getByLabel(/^(mentions for others|erwähnungen für andere)/i);
    assert.equal(await sel.inputValue(), 'masked');
    await sel.selectOption('name');
    // the settings page reloads itself after saving: wait for it, or it
    // interrupts the next navigation
    const reloaded = page.waitForEvent('load');
    await page.getByRole('button', { name: /^(save|speichern)$/i }).first().click();
    await page.locator('.ew-toasts', { hasText: /saved|gespeichert/i }).last().waitFor();
    await reloaded;
    await guest.reload();
    await guest.getByText(display).waitFor();
    assert.equal(await guest.locator('.ew-person').count(), 0, 'no menu for guests');
  } finally {
    await guest.close();
    await call('PUT', '/api/v1/admin/settings', { people: { mention_display: 'masked' } });
    await call('PUT', '/api/v1/scheme', { scheme: '' });
  }
});

test('Nextcloud Talk: the administration page with the test, link the Talk account with a code, what notifications carry, end the link', async () => {
  const secret = `e2e-secret-of-the-bot-${run}-0123456789abcdef`;
  // Nextcloud for the test: status.php and the bot's messages (the Go test runs against a real Nextcloud)
  const nc = http.createServer((req, res) => {
    res.setHeader('Content-Type', 'application/json');
    if (req.url === '/status.php') { res.end(JSON.stringify({ installed: true, maintenance: false, versionstring: '32.0.0' })); return; }
    req.resume();
    res.statusCode = 201;
    res.end('{"ocs":{"meta":{"status":"ok","statuscode":201},"data":[]}}');
  });
  await new Promise((r) => nc.listen(0, '127.0.0.1', r));
  const cloud = `http://127.0.0.1:${nc.address().port}`;
  const before = (await call('GET', '/api/v1/admin/settings')).config.plugin_settings?.['chat.nextcloud'] ?? {};
  await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'chat.nextcloud': { url: cloud, bot_secret: secret, insecure_http: true } } });
  try {
    await page.goto(`${BASE}/app/admin/talk`);
    const cmd = page.locator('pre.ew-code code').first();
    await cmd.waitFor();
    assert.match(await cmd.innerText(), /occ talk:bot:install .*\/api\/v1\/x\/chat\.nextcloud\/webhook"$/);
    await page.getByText(/linked accounts: \d+|verbundene konten: \d+/i).waitFor();
    await page.getByRole('button', { name: /^(test the connection|verbindung testen)$/i }).click();
    await page.getByText(/nextcloud 32\.0\.0 (answers|antwortet)/i).first().waitFor();
    await a11y('Nextcloud Talk administration');
    // the profile: a code to send to the bot
    await page.goto(`${BASE}/app/profile`);
    const sec = page.locator('section#ew-talk');
    await sec.getByRole('button', { name: /^(link talk account|talk-konto verbinden)$/i }).click();
    const code = sec.locator('pre.ew-code code');
    await code.waitFor();
    const command = await code.innerText();
    assert.match(command, /^\/wiki link [A-HJ-NP-Z2-9]{5}-[A-HJ-NP-Z2-9]{5}$/);
    await a11y('profile with a code for Nextcloud Talk');
    // the bot's webhook as Nextcloud Talk sends it (signed with the secret)
    const body = JSON.stringify({ type: 'Create', actor: { type: 'Person', id: `users/e2e${run}`, name: 'E2E' },
      object: { type: 'Note', id: '1', name: 'message', content: JSON.stringify({ message: command, parameters: {} }), mediaType: 'text/markdown' },
      target: { type: 'Collection', id: `room${run}`, name: 'Note to self' } });
    const random = createHmac('sha256', 'random').update(`${run}${Date.now()}`).digest('hex');
    // from Talk, not from the interface (globalThis.fetch: not counted)
    const res = await globalThis.fetch(`${BASE}/api/v1/x/chat.nextcloud/webhook`, { method: 'POST', body, headers: {
      'Content-Type': 'application/json', 'X-Nextcloud-Talk-Backend': cloud, 'X-Nextcloud-Talk-Random': random,
      'X-Nextcloud-Talk-Signature': createHmac('sha256', secret).update(random + body).digest('hex') } });
    assert.equal(res.status, 200);
    await sec.getByRole('button', { name: /^(check the link|verbindung prüfen)$/i }).click();
    await sec.getByText(/note to self/i).waitFor();
    // with the text of the notification: saved at once
    await sec.getByLabel(/^(with the text of the notification|mit dem text der benachrichtigung)/i).check();
    await page.getByText(/^(saved|gespeichert)\.$/i).first().waitFor();
    assert.equal((await call('GET', '/api/v1/x/chat.nextcloud/me')).full_text, true);
    await a11y('profile with a linked Talk account');
    // end the link (asks first)
    await sec.getByRole('button', { name: /^(end the link|verbindung beenden)$/i }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(end the link|verbindung beenden)$/i }).click();
    await sec.getByRole('button', { name: /^(link talk account|talk-konto verbinden)$/i }).waitFor();
    assert.equal((await call('GET', '/api/v1/x/chat.nextcloud/me')).linked, false);
  } finally {
    await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'chat.nextcloud': before } });
    nc.close();
  }
});

test('Microsoft Teams: the administration page with the messaging endpoint and the test, link the account with a code, what notifications carry, end the link, call and chat in the menu on names', async () => {
  const appID = '11111111-2222-3333-4444-555555555555', tenant = 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee', appSecret = `secret-${run}`;
  // the Bot Framework for the test: OpenID metadata, a key endorsed for Teams, the token
  // endpoint of Entra and the Bot Connector (the Go test checks every rule of the tokens)
  const { publicKey, privateKey } = generateKeyPairSync('rsa', { modulusLength: 2048 });
  const sent = [];
  const bf = http.createServer((req, res) => {
    let body = '';
    req.on('data', (c) => { body += c; });
    req.on('end', () => {
      res.setHeader('Content-Type', 'application/json');
      const base = `http://127.0.0.1:${bf.address().port}`;
      if (req.url === '/metadata') { res.end(JSON.stringify({ issuer: 'https://api.botframework.com', jwks_uri: `${base}/keys` })); return; }
      if (req.url === '/keys') { res.end(JSON.stringify({ keys: [{ ...publicKey.export({ format: 'jwk' }), kid: 'teams', alg: 'RS256', use: 'sig', endorsements: ['msteams'] }] })); return; }
      if (req.url === '/token') {
        const f = new URLSearchParams(body);
        if (f.get('client_id') !== appID || f.get('client_secret') !== appSecret) { res.statusCode = 401; res.end('{}'); return; }
        res.end(JSON.stringify({ access_token: 'bot-token', expires_in: 3600 })); return;
      }
      sent.push(req.url);
      res.statusCode = 201;
      res.end('{"id":"1"}');
    });
  });
  await new Promise((r) => bf.listen(0, '127.0.0.1', r));
  const bfBase = `http://127.0.0.1:${bf.address().port}`;
  const service = `${bfBase}/teams/`;
  const b64 = (v) => Buffer.from(typeof v === 'string' ? v : JSON.stringify(v)).toString('base64url');
  const botToken = () => {
    const now = Math.floor(Date.now() / 1000);
    const data = `${b64({ alg: 'RS256', typ: 'JWT', kid: 'teams' })}.${b64({ iss: 'https://api.botframework.com', aud: appID, nbf: now - 60, exp: now + 3600, serviceurl: service })}`;
    return `${data}.${cryptoSign('sha256', Buffer.from(data), privateKey).toString('base64url')}`;
  };
  const before = (await call('GET', '/api/v1/admin/settings')).config.plugin_settings?.['chat.teams'] ?? {};
  const person = await call('POST', '/api/v1/admin/users', { username: `teamsmate${run}`, display_name: `Teams Mate ${run}`, email: `teamsmate${run}@example.com`, password: `Passw0rd!${run}Passw0rd` });
  await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'chat.teams': {
    app_id: appID, app_password: appSecret, tenant_id: tenant, openid_metadata: `${bfBase}/metadata`, token_url: `${bfBase}/token`,
    service_urls: service, insecure_http: true } } });
  try {
    await page.goto(`${BASE}/app/admin/teams`);
    const endpoint = page.locator('pre.ew-code code').first();
    await endpoint.waitFor();
    assert.match(await endpoint.innerText(), /\/api\/v1\/x\/chat\.teams\/messages$/);
    await page.getByRole('button', { name: /^(test the app registration|app-registrierung testen)$/i }).click();
    await page.getByText(/(the bot got a token|der bot hat ein token)/i).first().waitFor();
    await a11y('Microsoft Teams administration');
    await page.goto(`${BASE}/app/profile`);
    const sec = page.locator('section#ew-teams');
    await sec.getByRole('button', { name: /^(link teams account|teams-konto verbinden)$/i }).click();
    const code = sec.locator('pre.ew-code code');
    await code.waitFor();
    const command = await code.innerText();
    assert.match(command, /^link [A-HJ-NP-Z2-9]{5}-[A-HJ-NP-Z2-9]{5}$/);
    await a11y('profile with a code for Microsoft Teams');
    // the code from the personal chat with the bot, as Teams sends it (globalThis.fetch: not counted)
    const res = await globalThis.fetch(`${BASE}/api/v1/x/chat.teams/messages`, { method: 'POST', headers: {
      'Content-Type': 'application/json', Authorization: `Bearer ${botToken()}` }, body: JSON.stringify({
      type: 'message', id: `act-${run}`, channelId: 'msteams', serviceUrl: service, text: command,
      from: { id: '29:e2e', aadObjectId: '99999999-8888-7777-6666-555555555555', name: 'E2E' },
      conversation: { id: `a:personal-${run}`, conversationType: 'personal', tenantId: tenant } }) });
    assert.ok(res.status < 300, `the activity was taken (${res.status})`);
    await sec.getByRole('button', { name: /^(check the link|verbindung prüfen)$/i }).click();
    // with the text of the notification: saved at once
    await sec.getByLabel(/^(with the text of the notification|mit dem text der benachrichtigung)/i).check();
    await page.getByText(/^(saved|gespeichert)\.$/i).first().waitFor();
    assert.equal((await call('GET', '/api/v1/x/chat.teams/me')).full_text, true);
    await a11y('profile with a linked Teams account');
    // end the link (asks first)
    await sec.getByRole('button', { name: /^(end the link|verbindung beenden)$/i }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(end the link|verbindung beenden)$/i }).click();
    await sec.getByRole('button', { name: /^(link teams account|teams-konto verbinden)$/i }).waitFor();
    assert.equal((await call('GET', '/api/v1/x/chat.teams/me')).linked, false);
    // the person page offers a call and a chat in Teams (the address is visible to the administrator)
    await page.goto(`${BASE}/app/people/${person.id}`);
    await page.getByRole('button', { name: /^(call in microsoft teams|in microsoft teams anrufen)$/i }).waitFor();
    await page.getByRole('button', { name: /^(chat in microsoft teams|in microsoft teams chatten)$/i }).waitFor();
  } finally {
    await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'chat.teams': before } });
    bf.close();
  }
});

test('BigBlueButton: a video call from the person page, the caller joins as moderator, the invited person gets the link', async () => {
  // BigBlueButton for the test: answers create and getMeetings (the checksums are checked by the Go test)
  const made = [];
  const bbb = http.createServer((req, res) => {
    const u = new URL(req.url, 'http://x');
    res.setHeader('Content-Type', 'text/xml');
    if (u.pathname.endsWith('/create')) made.push(Object.fromEntries(u.searchParams));
    if (u.pathname.endsWith('/join')) { res.setHeader('Content-Type', 'text/html'); res.end('<!doctype html><title>Meeting</title><main><h1>Meeting</h1></main>'); return; }
    res.end('<response><returncode>SUCCESS</returncode><createTime>1765400000000</createTime><version>2.0</version><bbbVersion>3.0.9</bbbVersion></response>');
  });
  await new Promise((r) => bbb.listen(0, '127.0.0.1', r));
  const api = `http://127.0.0.1:${bbb.address().port}/bigbluebutton/api`;
  const before = (await call('GET', '/api/v1/admin/settings')).config.plugin_settings?.['call.bigbluebutton'] ?? {};
  const person = await call('POST', '/api/v1/admin/users', { username: `callee${run}`, display_name: `Callee ${run}`, password: `Passw0rd!${run}Passw0rd` });
  try {
    await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'call.bigbluebutton': { url: api, shared_secret: `secret-${run}`, insecure_http: true } } });
    await page.goto(`${BASE}/app/admin/bigbluebutton`);
    await page.getByRole('button', { name: /^(test the connection|verbindung testen)$/i }).click();
    await page.getByText(/bigbluebutton 3\.0\.9 (answers|antwortet)/i).waitFor();
    await a11y('BigBlueButton administration');
    await page.goto(`${BASE}/app/people/${person.id}`);
    const start = page.getByRole('button', { name: /^(video call|videoanruf) \(bigbluebutton\)$/i });
    await start.waitFor();
    const [tab] = await Promise.all([page.waitForEvent('popup'), start.click()]);
    await tab.waitForURL(/\/bigbluebutton\/api\/join\?/);
    const join = new URL(tab.url());
    assert.equal(join.searchParams.get('role'), 'MODERATOR');
    assert.equal(await tab.evaluate(() => window.opener), null, 'the tab of the call has no link to the wiki');
    await tab.close();
    assert.equal(made.length, 1);
    assert.equal(made[0].guestPolicy, 'ALWAYS_ACCEPT_AUTH');
    await page.getByText(new RegExp(`(the call has started in a new tab|der anruf hat in einem neuen tab begonnen).*Callee ${run}`, 'i')).first().waitFor();
    // the profile lists the call with the link of the invitation (opens in a new tab)
    await page.goto(`${BASE}/app/profile`);
    const calls = page.locator('section#ew-bbb-calls');
    const joinLink = calls.locator("a").first();
    await joinLink.waitFor();
    assert.match(await joinLink.getAttribute("href"), /^\/api\/v1\/x\/call\.bigbluebutton\/calls\/\d+\/join\?redirect=1$/);
    assert.equal(await joinLink.getAttribute("target"), "_blank");
    await a11y('profile with the video calls one is invited to');
    // the link joins the call again (a new tab without a link to the wiki)
    const [again] = await Promise.all([page.waitForEvent('popup'), joinLink.click()]);
    await again.waitForURL(/\/bigbluebutton\/api\/join\?/);
    assert.equal(await again.evaluate(() => window.opener), null, 'the tab of the call has no link to the wiki');
    await again.close();
  } finally {
    await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'call.bigbluebutton': before } });
    bbb.close();
  }
});

test('Nextcloud Files: connect in the profile, take a file into the media library, save a medium, end the connection', async () => {
  // Nextcloud for the test: Login Flow v2, WebDAV of one person, removal of the app password
  const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAgAAAAGCAIAAABxZ0isAAAAXUlEQVR4nAXBMQEAMAgEsVfCjIiKYK6SV3IzIiqCGUVNJBHiiCssEE+skJJITnITJyQv2UQqojjFLVxQvGILyYQ55hobzDNrpCaa09zGDc1rtpGGGM5wBw8Mb9jhA/3OQpEMoO8GAAAAAElFTkSuQmCC', 'base64');
  const files = new Map([['/Photos/', null], [`/Photos/cloud-${run}.png`, png]]);
  let granted = false;
  let appPassword = '';
  const nc = http.createServer((req, res) => {
    const u = new URL(req.url, 'http://x');
    const base = `http://127.0.0.1:${nc.address().port}`;
    const auth = Buffer.from((req.headers.authorization ?? '').replace(/^Basic /, ''), 'base64').toString();
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      const body = Buffer.concat(chunks);
      if (u.pathname === '/status.php') { res.end('{"installed":true,"maintenance":false,"versionstring":"32.0.1"}'); return; }
      if (u.pathname === '/index.php/login/v2' && req.method === 'POST') {
        res.end(JSON.stringify({ login: `${base}/login/v2/flow/e2e`, poll: { token: `poll-${run}`, endpoint: `${base}/login/v2/poll` } }));
        return;
      }
      if (u.pathname === '/login/v2/flow/e2e') { res.setHeader('Content-Type', 'text/html'); res.end('<!doctype html><title>Nextcloud</title><main><h1>Connect to your account</h1></main>'); return; }
      if (u.pathname === '/login/v2/poll' && granted && new URLSearchParams(body.toString()).get('token') === `poll-${run}`) {
        appPassword = `app-password-${run}`;
        res.end(JSON.stringify({ server: base, loginName: 'alice', appPassword }));
        return;
      }
      if (u.pathname === '/ocs/v2.php/core/apppassword' && req.method === 'DELETE') { if (auth === `alice:${appPassword}`) appPassword = ''; res.end('{}'); return; }
      const dav = '/remote.php/dav/files/alice';
      if (u.pathname.startsWith(dav)) {
        if (!appPassword || auth !== `alice:${appPassword}`) { res.statusCode = 401; res.end(); return; }
        const p = decodeURIComponent(u.pathname.slice(dav.length)) || '/';
        if (req.method === 'PROPFIND') {
          const dir = p.endsWith('/') ? p : `${p}/`;
          const items = [...files.entries()].filter(([k]) => k.startsWith(dir) && k !== dir && !k.slice(dir.length).replace(/\/$/, '').includes('/'));
          const entry = (href, folder, size) => `<d:response><d:href>${encodeURI(dav + href)}</d:href><d:propstat><d:prop><d:resourcetype>${folder ? '<d:collection/>' : ''}</d:resourcetype>${folder ? '' : `<d:getcontentlength>${size}</d:getcontentlength><d:getcontenttype>image/png</d:getcontenttype>`}</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`;
          res.statusCode = 207;
          res.end(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">${entry(dir, true, 0)}${items.map(([k, v]) => entry(k, !v, v?.length ?? 0)).join('')}</d:multistatus>`);
          return;
        }
        if (req.method === 'GET' && files.get(p)) { res.end(files.get(p)); return; }
        if (req.method === 'PUT') {
          if (files.has(p)) { res.statusCode = 412; res.end(); return; }
          files.set(p, body);
          res.statusCode = 201;
          res.end();
          return;
        }
      }
      res.statusCode = 404;
      res.end();
    });
  });
  await new Promise((r) => nc.listen(0, '127.0.0.1', r));
  const before = (await call('GET', '/api/v1/admin/settings')).config.plugin_settings?.['storage.nextcloud'] ?? {};
  try {
    await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'storage.nextcloud': { url: `http://127.0.0.1:${nc.address().port}`, insecure_http: true } } });
    await page.goto(`${BASE}/app/admin/nextcloud-files`);
    await page.getByRole('button', { name: /^(test the connection|verbindung testen)$/i }).click();
    await page.getByText(/nextcloud 32\.0\.1 (answers|antwortet)/i).first().waitFor();
    await a11y('Nextcloud Files administration');

    // connect: the sign-in opens in a new tab without a link back to the wiki
    await page.goto(`${BASE}/app/profile`);
    const sec = page.locator('section#ew-nextcloud-files');
    const [tab] = await Promise.all([page.waitForEvent('popup'), sec.getByRole('button', { name: /^(connect nextcloud|nextcloud verbinden)$/i }).click()]);
    await tab.waitForURL(/\/login\/v2\/flow\/e2e$/);
    assert.equal(await tab.evaluate(() => window.opener), null, 'the sign-in tab has no link to the wiki');
    await tab.close();
    const finish = sec.getByRole('button', { name: /^(i have signed in|ich habe mich angemeldet)$/i });
    await finish.click();
    await page.locator('.ew-toast', { hasText: /not finished yet|noch nicht abgeschlossen/i }).first().waitFor();
    await a11y('profile while connecting Nextcloud');
    granted = true;
    await finish.click();
    await sec.getByText(/(connected as|verbunden als) alice/i).waitFor();
    await a11y('profile with Nextcloud connected');

    // take a file of Nextcloud into the media library
    await page.goto(`${BASE}/app/media`);
    await idle();
    await page.locator('.ew-media-toolbar').getByRole('button', { name: /^(Upload|Hochladen)$/ }).click();
    const dlg = page.getByRole('dialog', { name: /^(upload|hochladen)/i });
    await dlg.getByRole('button', { name: /^Nextcloud$/ }).click();
    const pick = page.getByRole('dialog', { name: /(choose a file in nextcloud|datei in nextcloud wählen)/i });
    await pick.getByRole('button', { name: /^(folder|ordner) Photos$/i }).click();
    await a11y('choosing a file in Nextcloud');
    await pick.getByRole('button', { name: new RegExp(`cloud-${run}\\.png`) }).click();
    await pick.waitFor({ state: 'detached' });
    await dlg.getByText(new RegExp(`cloud-${run}\\.png`)).first().waitFor();
    const cat = dlg.locator('select').first();
    const values = await cat.locator('option').evaluateAll((os) => os.map((o) => o.value).filter((v) => v && v !== '0'));
    await cat.selectOption(values[0]);
    await dlg.getByLabel(/^(Alternative text|Alternativtext)/).fill('Test pattern from Nextcloud');
    await dlg.locator('form').getByRole('button', { name: /^(Upload|Hochladen)$/ }).click();
    const tile = page.getByRole('button', { name: new RegExp(`^cloud-${run}`) });
    await tile.waitFor();

    // save it to another folder of Nextcloud
    await tile.click();
    const details = page.getByRole('dialog', { name: `cloud-${run}` });
    await details.getByRole('button', { name: /^(save to nextcloud|in nextcloud speichern)$/i }).click();
    const where = page.getByRole('dialog', { name: /(save to which folder|in welchem ordner)/i });
    await where.getByText(/(folder|ordner): \//i).waitFor();
    await where.getByRole('button', { name: /^(save in this folder|in diesem ordner speichern)$/i }).click();
    await page.locator('.ew-toast', { hasText: new RegExp(`/cloud-${run}\\.png`) }).first().waitFor();
    assert.ok(files.get(`/cloud-${run}.png`)?.equals(png), 'the medium arrived in Nextcloud');
    await page.keyboard.press('Escape');

    // end the connection: asks first, removes the app password in Nextcloud
    await page.goto(`${BASE}/app/profile`);
    await sec.getByRole('button', { name: /^(end the connection|verbindung beenden)$/i }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(end the connection|verbindung beenden)$/i }).click();
    await sec.getByRole('button', { name: /^(connect nextcloud|nextcloud verbinden)$/i }).waitFor();
    assert.equal(appPassword, '', 'the app password was removed in Nextcloud');
  } finally {
    await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'storage.nextcloud': before } });
    nc.close();
  }
});

test('OneDrive and SharePoint: connect at Microsoft and back, take a file from OneDrive, save a medium in a SharePoint library, end the connection', async () => {
  // Microsoft Entra and Graph for the test: authorization code with PKCE, OneDrive with a photo, one followed site with a library
  const tenant = '11111111-2222-3333-4444-555555555555';
  const client = '66666666-7777-8888-9999-000000000000';
  const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAgAAAAGCAIAAABxZ0isAAAAXUlEQVR4nAXBMQEAMAgEsVfCjIiKYK6SV3IzIiqCGUVNJBHiiCssEE+skJJITnITJyQv2UQqojjFLVxQvGILyYQ55hobzDNrpCaa09zGDc1rtpGGGM5wBw8Mb9jhA/3OQpEMoO8GAAAAAElFTkSuQmCC', 'base64');
  const saved = new Map();
  let challenge = '';
  let code = '';
  let access = '';
  const ms = http.createServer((req, res) => {
    const u = new URL(req.url, 'http://x');
    const base = `http://127.0.0.1:${ms.address().port}`;
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      const body = Buffer.concat(chunks);
      const json = (status, v) => { res.statusCode = status; res.setHeader('Content-Type', 'application/json'); res.end(JSON.stringify(v)); };
      if (u.pathname === `/${tenant}/oauth2/v2.0/authorize`) {
        // the person signs in and allows the access: back to the wiki with a code
        challenge = u.searchParams.get('code_challenge') ?? '';
        code = `code-${run}-${Date.now()}`;
        res.statusCode = 302;
        res.setHeader('Location', `${u.searchParams.get('redirect_uri')}?code=${code}&state=${encodeURIComponent(u.searchParams.get('state') ?? '')}`);
        res.end();
        return;
      }
      if (u.pathname === `/${tenant}/oauth2/v2.0/token`) {
        const f = new URLSearchParams(body.toString());
        if (f.get('client_id') !== client || f.get('client_secret') !== `secret-${run}`) { json(401, { error: 'invalid_client' }); return; }
        if (f.get('grant_type') === 'client_credentials') { json(200, { token_type: 'Bearer', access_token: 'app', expires_in: 3600 }); return; }
        const verifier = f.get('code_verifier') ?? '';
        if (f.get('grant_type') === 'authorization_code' && (f.get('code') !== code || createHash('sha256').update(verifier).digest('base64url') !== challenge)) { json(400, { error: 'invalid_grant' }); return; }
        access = `at-${run}-${Date.now()}`;
        json(200, { token_type: 'Bearer', access_token: access, refresh_token: `rt-${run}`, expires_in: 3600 });
        return;
      }
      if (u.pathname.startsWith('/download/')) { res.end(png); return; }
      if (!u.pathname.startsWith('/v1.0/') || req.headers.authorization !== `Bearer ${access}`) { json(401, { error: { code: 'InvalidAuthenticationToken' } }); return; }
      const p = decodeURIComponent(u.pathname.slice('/v1.0'.length));
      const value = (v) => json(200, { value: v });
      if (p === '/me') { json(200, { id: 'aaaaaaaa-0000-0000-0000-000000000001', userPrincipalName: 'rea@example.com', displayName: 'Rea' }); return; }
      if (p === '/me/drive') { json(200, { id: 'b!own' }); return; }
      if (p === '/me/followedSites') { value([{ id: 'example.sharepoint.com,1,2', displayName: 'Team site' }]); return; }
      if (p === '/sites/example.sharepoint.com,1,2/drives') { value([{ id: 'b!lib', name: 'Documents' }]); return; }
      if (p === '/drives/b!own/root/children') { value([{ id: 'F1', name: 'Photos', folder: { childCount: 1 } }]); return; }
      if (p === '/drives/b!own/items/F1/children') { value([{ id: 'P1', name: `ms-${run}.png`, size: png.length, file: { mimeType: 'image/png' } }]); return; }
      if (p === '/drives/b!own/items/P1') { json(200, { id: 'P1', name: `ms-${run}.png`, file: { mimeType: 'image/png' }, '@microsoft.graph.downloadUrl': `${base}/download/P1` }); return; }
      if (p === '/drives/b!lib/root/children') { value([]); return; }
      const put = p.match(/^\/drives\/b!lib\/root:\/(.+):\/content$/);
      if (put && req.method === 'PUT' && u.searchParams.get('@microsoft.graph.conflictBehavior') === 'fail') {
        if (saved.has(put[1])) { json(409, { error: { code: 'nameAlreadyExists' } }); return; }
        saved.set(put[1], body);
        json(201, { id: 'NEW', name: put[1] });
        return;
      }
      json(404, { error: { code: 'itemNotFound' } });
    });
  });
  await new Promise((r) => ms.listen(0, '127.0.0.1', r));
  const msBase = `http://127.0.0.1:${ms.address().port}`;
  const before = (await call('GET', '/api/v1/admin/settings')).config.plugin_settings?.['storage.m365'] ?? {};
  try {
    await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'storage.m365': {
      tenant_id: tenant, client_id: client, client_secret: `secret-${run}`, login_url: msBase, graph_url: `${msBase}/v1.0`, insecure_http: true } } });
    await page.goto(`${BASE}/app/admin/m365-files`);
    await page.getByText(/\/api\/v1\/x\/storage\.m365\/callback$/).first().waitFor();
    await page.getByRole('button', { name: /^(test the connection|verbindung testen)$/i }).click();
    await page.locator('.ew-toast', { hasText: /accepts the app registration|nimmt die app-registrierung an/i }).first().waitFor();
    await a11y('OneDrive and SharePoint administration');

    // connect: to Microsoft and back to the profile
    await page.goto(`${BASE}/app/profile`);
    const sec = page.locator('section#ew-m365-files');
    await sec.getByRole('button', { name: /^(connect onedrive and sharepoint|onedrive und sharepoint verbinden)$/i }).click();
    await page.waitForURL(/\/app\/profile/);
    await sec.getByText(/(onedrive and sharepoint are connected|onedrive und sharepoint sind verbunden)/i).waitFor();
    await sec.getByText(/(connected as|verbunden als) rea@example\.com/i).waitFor();
    assert.ok(!page.url().includes('storage.m365='), 'the result is taken out of the address');
    await a11y('profile with OneDrive and SharePoint connected');

    // take a file of OneDrive into the media library
    await page.goto(`${BASE}/app/media`);
    await idle();
    await page.locator('.ew-media-toolbar').getByRole('button', { name: /^(Upload|Hochladen)$/ }).click();
    const dlg = page.getByRole('dialog', { name: /^(upload|hochladen)/i });
    await dlg.getByRole('button', { name: /^(onedrive or sharepoint|onedrive oder sharepoint)$/i }).click();
    const pick = page.getByRole('dialog', { name: /(choose a file in onedrive|datei in onedrive)/i });
    await pick.getByRole('button', { name: /^(open onedrive|onedrive öffnen)$/i }).click();
    await pick.getByRole('button', { name: /^(open photos|photos öffnen)$/i }).click();
    await a11y('choosing a file in OneDrive');
    await pick.getByRole('button', { name: new RegExp(`ms-${run}\\.png`) }).click();
    await pick.waitFor({ state: 'detached' });
    const cat = dlg.locator('select').first();
    const values = await cat.locator('option').evaluateAll((os) => os.map((o) => o.value).filter((v) => v && v !== '0'));
    await cat.selectOption(values[0]);
    await dlg.getByLabel(/^(Alternative text|Alternativtext)/).fill('Test pattern from OneDrive');
    await dlg.locator('form').getByRole('button', { name: /^(Upload|Hochladen)$/ }).click();
    const tile = page.getByRole('button', { name: new RegExp(`^ms-${run}`) });
    await tile.waitFor();

    // save it in the library of the site
    await tile.click();
    const details = page.getByRole('dialog', { name: `ms-${run}` });
    await details.getByRole('button', { name: /^(save to onedrive or sharepoint|in onedrive oder sharepoint speichern)$/i }).click();
    const where = page.getByRole('dialog', { name: /(save to which folder|in welchem ordner)/i });
    assert.equal(await where.getByRole('button', { name: /^(save in this folder|in diesem ordner speichern)$/i }).isDisabled(), true, 'not at the start');
    await where.getByRole('button', { name: /^(site|website) team site$/i }).click();
    await where.getByRole('button', { name: /^(open documents|documents öffnen)$/i }).click();
    await where.getByRole('button', { name: /^(save in this folder|in diesem ordner speichern)$/i }).click();
    await page.locator('.ew-toast', { hasText: new RegExp(`ms-${run}\\.png`) }).first().waitFor();
    assert.ok(saved.get(`ms-${run}.png`)?.equals(png), 'the medium arrived in SharePoint');
    await page.keyboard.press('Escape');

    // end the connection (asks first)
    await page.goto(`${BASE}/app/profile`);
    await sec.getByRole('button', { name: /^(end the connection|verbindung beenden)$/i }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(end the connection|verbindung beenden)$/i }).click();
    await sec.getByRole('button', { name: /^(connect onedrive and sharepoint|onedrive und sharepoint verbinden)$/i }).waitFor();
  } finally {
    await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'storage.m365': before } });
    ms.close();
  }
});

test('CrowdSec: state, lift a block, allow an address (real Local API)', async (t) => {
  const url = process.env.EWIKI_TEST_CROWDSEC_URL;
  const cscli = process.env.EWIKI_TEST_CROWDSEC_CSCLI;
  if (!url || !cscli) {
    t.skip('CrowdSec is not running (tests/crowdsec/start.sh)');
    return;
  }
  const [bin, ...args] = cscli.split(/\s+/);
  const csc = (...a) => execFileSync(bin, [...args, ...a], { stdio: 'pipe' });
  await page.goto(`${BASE}/`);
  await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'security.crowdsec': { url, password: process.env.EWIKI_TEST_CROWDSEC_PASSWORD } } });
  csc('decisions', 'add', '-i', '203.0.113.70', '-d', '1h', '-R', 'e2e test');
  // changes need a fresh sign-in: an own session (axe needs bypassCSP)
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  const p2 = await ctx2.newPage();
  p2.on('pageerror', (e) => errors.push(`crowdsec page: ${e.message}`));
  try {
    await p2.goto(BASE + '/app/login');
    await p2.getByLabel(/user ?name|benutzername/i).fill(USER);
    await p2.getByLabel(/^(password|passwort)/i).fill(PASSWORD);
    await p2.keyboard.press('Enter');
    await p2.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    await p2.goto(`${BASE}/app/admin/crowdsec`);
    await p2.getByText(/^(connected as machine ewiki|verbunden als maschine ewiki)/i).waitFor();
    await a11y('CrowdSec page', p2);
    // lift the block (with a confirmation)
    await p2.getByRole('button', { name: /^(lift block|sperre aufheben): 203\.0\.113\.70$/i }).click();
    await p2.getByRole('dialog').getByRole('button', { name: /^(lift block|sperre aufheben)$/i }).click();
    await p2.getByText(/^(the block of 203\.0\.113\.70 is lifted|die sperre von 203\.0\.113\.70 ist aufgehoben)\.$/i).first().waitFor();
    await p2.waitForFunction(() => !document.querySelector('section[aria-labelledby="ew-cs-blocked"] code') || ![...document.querySelectorAll('section[aria-labelledby="ew-cs-blocked"] code')].some((c) => c.textContent === '203.0.113.70'));
    // allow an address: CrowdSec applies it within seconds
    await p2.getByLabel(/^(ip address or network|ip-adresse oder netz)/i).fill('192.0.2.0/24');
    await p2.getByLabel(/^(note|notiz)/i).fill('office e2e');
    await p2.getByRole('button', { name: /^(allow an address|adresse erlauben)$/i }).click();
    await p2.locator('section[aria-labelledby="ew-cs-allowed"] code', { hasText: '192.0.2.0/24' }).waitFor();
    const applied = async () => {
      for (let i = 0; i < 60; i++) {
        await p2.getByRole('button', { name: /^(refresh|aktualisieren)$/i }).click();
        await p2.locator('section[aria-labelledby="ew-cs-allowed"]').waitFor();
        if (await p2.getByText(/^(crowdsec applies this list|crowdsec wendet diese liste an)\.$/i).count()) return;
        await p2.waitForTimeout(500);
      }
      assert.fail('CrowdSec did not apply the allowed addresses');
    };
    await applied();
    assert.match(csc('allowlists', 'inspect', 'ewiki', '-o', 'raw').toString(), /192\.0\.2\.0\/24/);
    await a11y('CrowdSec page with an allowed address', p2);
    // and remove it again
    await p2.getByRole('button', { name: /^(remove|entfernen): 192\.0\.2\.0\/24$/i }).click();
    await p2.getByText(/^(no addresses are allowed|es sind keine adressen erlaubt)\.$/i).waitFor();
    await applied();
  } finally {
    await ctx2.close();
    await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'security.crowdsec': {} } });
  }
});

test('new category: the first rules on the tab permissions', async () => {
  const team = await call('POST', '/api/v1/admin/groups', { name: `Rule team ${run}` });
  await page.goto(`${BASE}/`);
  await idle();
  const edit = page.locator('.ew-pos--header-tools button.ew-switch-btn[aria-pressed]');
  if ((await edit.getAttribute('aria-pressed')) !== 'true') { await edit.click(); await idle(); }
  await page.getByRole('button', { name: /^(new space|neuer bereich)$/i }).click();
  const dlg = page.locator('dialog[open]');
  await dlg.locator('input[lang="en"]').first().fill(`Rules ${run}`);
  // the tab permissions: reading by all signed-in people is filled in
  await dlg.getByRole('tab', { name: /^(permissions|rechte)$/i }).click();
  const rules = dlg.getByRole('table', { name: /^(first rules|erste regeln)$/i });
  await rules.getByRole('rowheader', { name: /^(all logged-in users|alle angemeldeten benutzer)$/i }).waitFor();
  await a11y('new category: first rules');
  // instead: the group of the administrators may edit
  await dlg.getByRole('button', { name: /^(remove rule for|regel für .* entfernen)/i }).click();
  await rules.getByText(/^(no rules: only you see the new category|keine regeln: nur sie sehen die neue kategorie)\.$/i).waitFor();
  await dlg.getByRole('button', { name: /^(add permission|berechtigung hinzufügen)$/i }).click();
  const add = page.locator('dialog[open]').last();
  await add.getByLabel(/^(applies to|gilt für)/i).selectOption('group');
  await add.getByLabel(/^(group|gruppe)$/i).selectOption(String(team.id));
  await add.getByRole('checkbox', { name: /^(edit|bearbeiten)$/i }).check();
  await add.locator('button[type=submit]').click();
  await rules.getByRole('rowheader', { name: /^(group|gruppe): /i }).waitFor();
  // created from the first tab's title, with exactly these rules
  await dlg.locator('button[type=submit]').click();
  await page.waitForFunction((t) => document.querySelector('main h1')?.textContent?.includes(t), `Rules ${run}`);
  const id = (await call('GET', '/api/v1/categories?parent=0')).find((c) => c.titles.en === `Rules ${run}`).id;
  const acl = await call('GET', `/api/v1/categories/${id}/acl`);
  assert.ok(!acl.own.some((r) => r.subject_type === 'authenticated'), 'the removed rule was not given');
  assert.ok(acl.own.some((r) => r.subject_type === 'group' && r.subject_id === team.id && (r.permissions & 3) === 3), 'the group may view and edit');
  await call('DELETE', `/api/v1/categories/${id}`);
  await call('DELETE', `/api/v1/admin/groups/${team.id}`);
});

test('new page: the first rules and the additional permissions in the editor', async () => {
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `First rules ${run}` }, rules: [{ subject_type: 'authenticated', permissions: 1 }] });
  await page.goto(`${BASE}/c/${cat.id}/new`);
  await idle();
  await page.getByLabel(/^(title|titel)/i).fill(`Guarded page ${run}`);
  await page.locator('.ewe-prose').click();
  await page.keyboard.type('only for some');
  // the permissions of the new page: only signed-in people may read, not more
  const rights = page.locator('details.ew-editor-rights');
  await rights.locator('summary').click();
  await rights.getByRole('tab', { name: /^(permissions|rechte)$/i }).click();
  await rights.getByRole('button', { name: /^(add permission|berechtigung hinzufügen)$/i }).click();
  const add = page.locator('dialog[open]').last();
  await add.getByLabel(/^(applies to|gilt für)/i).selectOption('authenticated');
  await add.locator('button[type=submit]').click();
  await rights.getByRole('rowheader', { name: /^(all logged-in users|alle angemeldeten benutzer)$/i }).waitFor();
  // a page has no additional permissions
  await rights.getByRole('tab', { name: /^(additional permissions|zusätzliche rechte)$/i }).click();
  await rights.getByText(/^(no additional permissions available|keine zusätzlichen rechte vorhanden)\.$/i).waitFor();
  await a11y('new page: permissions in the editor');
  await opens('e', () => page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click(), page);
  await idle();
  // the new page: its address (/e/ID or its readable path) names it
  const el = await page.evaluate(async () => {
    const m = /^\/e\/(\d+)/.exec(location.pathname);
    if (m) return { id: Number(m[1]) };
    return (await __e2eFetch(`/api/v1/resolve?path=${encodeURIComponent(location.pathname)}`)).json();
  });
  assert.ok(el?.id, `the new page: ${JSON.stringify(el)}`);
  const acl = await call('GET', `/api/v1/elements/${el.id}/acl`);
  assert.equal(acl.rules.length, 1);
  assert.equal(acl.rules[0].subject_type, 'authenticated');
  assert.equal(acl.rules[0].permissions, 1);
  await call('DELETE', `/api/v1/categories/${cat.id}`);
});

// the last test: it resets the site (everything else is gone afterwards)
test('retention per category: keep longer, legal hold with a reason, the preview names the held category', async () => {
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Contracts ${run}` } });
  try {
    await page.goto(`${BASE}/c/${cat.id}/settings?tab=retention`);
    await idle();
    const tab = page.getByRole('tab', { name: /^(retention|aufbewahrung)$/i });
    assert.equal(await tab.getAttribute('aria-selected'), 'true');
    await page.getByLabel(/^(all versions up to|alle versionen bis)/i).fill('400');
    await page.getByRole('checkbox', { name: /^(legal hold for this category|rechtliche sperre für diese kategorie)/i }).check();
    await page.getByRole('tab', { name: /^(retention|aufbewahrung) \((changed|geändert)\)$/i }).waitFor();
    await a11y('retention of a category');
    // a hold without a reason is refused; the message is shown, nothing is lost
    await page.locator('.ew-settings-actions').getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-settings-actions [role=alert]').getByText(/(give a reason|grund an)/i).waitFor();
    await page.getByLabel(/^(reason|grund)/i).fill('Case 2026-17');
    await saveSettings();
    const v = await call('GET', `/api/v1/categories/${cat.id}/retention`);
    assert.deepEqual([v.own, v.legal_hold, v.legal_hold_note, v.effective.all_days], [{ all_days: 400 }, true, 'Case 2026-17', 400]);
    // the preview of the next run names the held category; nothing is changed
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    await page.getByRole('button', { name: /^(preview of the next run|vorschau des nächsten laufs)$/i }).click();
    const out = page.locator('.ew-retention-preview');
    await out.getByRole('heading', { name: /^(what the next run would remove|was der nächste lauf entfernen würde)$/i }).waitFor();
    await out.getByRole('note').getByRole('link', { name: `Contracts ${run}` }).waitFor();
    await a11y('preview of the retention run');
  } finally {
    await call('PUT', `/api/v1/categories/${cat.id}/retention`, { inherit: true, legal_hold: false, legal_hold_note: 'Test done' }).catch(() => {});
    await call('DELETE', `/api/v1/categories/${cat.id}`).catch(() => {});
  }
});

test('demo: create, remove, create again, reset the site, create and remove again', async () => {
  const site = await call('GET', '/api/v1/admin/demo');
  const createDemo = async (visitor = false) => {
    await page.goto(`${BASE}/app/admin/demo`);
    await idle();
    if (visitor) await page.getByRole('checkbox', { name: /^(create a visitor account|besucher-konto anlegen)/i }).check();
    await page.getByRole('button', { name: /^(Create demo|Demo anlegen)$/ }).click();
    await page.waitForURL(/\/demo$/, { timeout: 90000 });
    await idle();
    await page.locator('main .ewl-iconbox a[href^="/c/"]').first().waitFor();
  };
  const removeDemo = async () => {
    await page.goto(`${BASE}/app/admin/demo`);
    await idle();
    await page.getByRole('button', { name: /^(Remove demo|Demo entfernen)$/ }).click();
    await page.getByRole('dialog').getByRole('button', { name: /^(Remove demo|Demo entfernen)$/ }).click();
    await page.getByRole('button', { name: /^(Create demo|Demo anlegen)$/ }).waitFor();
    assert.equal(await page.evaluate(async () => (await __e2eFetch('/api/v1/resolve?path=/demo')).status), 404);
  };
  await createDemo();
  await removeDemo();
  // creating takes a while: the status on the page says so at once; after
  // the wait time a note with OK only (it is created anyway), no question
  // whether to keep waiting or to cancel; the note closes itself at the end
  await call('PUT', '/api/v1/admin/limits', { values: { 'core.ui.wait_notice_s': 1 } });
  try {
    await page.goto(`${BASE}/app/admin/demo`);
    await idle();
    await page.getByRole('checkbox', { name: /^(create a visitor account|besucher-konto anlegen)/i }).check();
    await page.getByRole('button', { name: /^(Create demo|Demo anlegen)$/ }).click();
    await page.locator('main [role=status]', { hasText: /^(the demo is being created|die demo wird angelegt) …$/i }).waitFor();
    const note = page.getByRole('alertdialog', { name: /^(this takes a while|das dauert etwas)$/i });
    await note.waitFor();
    assert.equal(await note.getByRole('button', { name: /^(cancel|abbrechen|keep waiting|weiter warten)$/i }).count(), 0, 'nothing to decide');
    await a11y('the note while the demo is created');
    await note.getByRole('button', { name: /^ok$/i }).click();
    await note.waitFor({ state: 'detached' });
    await page.waitForURL(/\/demo$/, { timeout: 90000 });
    await idle();
    await page.locator('main .ewl-iconbox a[href^="/c/"]').first().waitFor();
  } finally {
    await call('PUT', '/api/v1/admin/limits', { values: { 'core.ui.wait_notice_s': null } });
  }
  // the visitor account: shown in the administration, built anew by hand,
  // every day at a time
  await page.goto(`${BASE}/app/admin/demo`);
  await idle();
  await page.getByRole('note').filter({ hasText: /visitor account|besucher-konto/i }).waitFor();
  await page.getByRole('checkbox', { name: /^(build the demo anew every day|die demo jeden tag neu aufbauen)/i }).check();
  await page.getByLabel(/^(time|uhrzeit)/i).fill('04:30');
  await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
  await page.locator('.ew-toast', { hasText: /^(saved|gespeichert)/i }).first().waitFor();
  assert.equal((await call('GET', '/api/v1/admin/demo')).rebuild_at, '04:30');
  await a11y('demo with a visitor account');
  await page.getByRole('button', { name: /^(build the demo anew|demo neu aufbauen)$/i }).click();
  await page.getByRole('dialog').getByRole('button', { name: /^(build the demo anew|demo neu aufbauen)$/i }).click();
  await page.locator('.ew-toast', { hasText: /built anew|neu aufgebaut/i }).first().waitFor({ timeout: 90000 });
  // the daily rebuild may run now too (its time has passed): the status
  // says busy until it is done, then the visitor account is there again
  let st = await call('GET', '/api/v1/admin/demo');
  for (let i = 0; st.busy && i < 60; i++) {
    await page.waitForTimeout(1000);
    st = await call('GET', '/api/v1/admin/demo');
  }
  assert.equal(st.busy, false, 'the rebuild ends');
  assert.equal(st.visitor, true, 'the visitor account stays');
  await call('PUT', '/api/v1/admin/demo/settings', { rebuild_at: '' });
  // a visitor: the sign-in page shows the access and fills it in
  const vctx = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  try {
    const vp = await vctx.newPage();
    await vp.goto(`${BASE}/app/login`);
    const note = vp.getByRole('note').filter({ hasText: /try the demo|demo ausprobieren/i });
    await note.waitFor();
    await a11y('sign-in page with the demo access', vp);
    await note.getByRole('button', { name: /^(fill in the demo access|demo-zugang eintragen)$/i }).click();
    await vp.keyboard.press('Enter');
    await vp.waitForURL((u) => !u.pathname.startsWith('/app/login'));
    await vp.goto(`${BASE}/app/profile`);
    await vp.getByRole('note').filter({ hasText: /shared account of the demo|gemeinsame konto der demo/i }).waitFor();
    await a11y('profile of the demo visitor', vp);
  } finally {
    await vctx.close();
  }
  // reset the whole site (with the demo in it)
  await page.goto(`${BASE}/app/admin/demo`);
  await idle();
  await page.getByLabel(/^(to confirm, type the name of the site|zur bestätigung den namen der site eingeben)/i).fill(site.site_name);
  const pw = page.getByLabel(/^(your password|ihr passwort)$/i);
  if (await pw.count()) await pw.fill(PASSWORD);
  await page.getByRole('button', { name: /^(reset site|site zurücksetzen)$/i }).click();
  await page.getByRole('dialog').getByRole('button', { name: /^(reset site|site zurücksetzen)$/i }).click();
  await page.waitForURL(/\/login/, { timeout: 90000 });
  // signed out: sign in again, like an administrator after the reset
  await page.getByLabel(/user ?name|benutzername/i).fill(USER);
  await page.getByLabel(/^(password|passwort)/i).fill(PASSWORD);
  await page.keyboard.press('Enter');
  await page.waitForURL((u) => !u.pathname.startsWith('/app/login'));
  await createDemo();
  await a11y('demo after a reset');
  await removeDemo();
});

test('retention: thinning limits in the settings, checked order, apply now', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config.retention;
  try {
    await page.goto(`${BASE}/app/admin/settings`);
    await idle();
    const all = page.getByLabel(/^(keep all versions up to|alle versionen behalten bis)/i);
    const daily = page.getByLabel(/^(one version per day up to|eine version je tag bis)/i);
    const weekly = page.getByLabel(/^(one version per week up to|eine version je woche bis)/i);
    assert.equal(await all.inputValue(), String(before.revisions_all_days));
    // limits that shrink are refused in the form, nothing is saved
    await all.fill('100');
    await daily.fill('50');
    const form = page.locator('form', { has: all });
    await form.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await form.locator('.ew-form-alert', { hasText: /limits must grow|grenzen müssen steigen/i }).waitFor();
    assert.equal((await call('GET', '/api/v1/admin/settings')).config.retention.revisions_all_days, before.revisions_all_days);
    await all.fill('20');
    await daily.fill('60');
    await weekly.fill('200');
    const reloaded = page.waitForEvent('load'); // the page reloads after saving
    await form.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.locator('.ew-toasts', { hasText: /settings .*saved|einstellungen .*gespeichert/i }).waitFor();
    const r = (await call('GET', '/api/v1/admin/settings')).config.retention;
    assert.deepEqual([r.revisions_all_days, r.revisions_daily_days, r.revisions_weekly_days], [20, 60, 200]);
    await reloaded;
    await idle();
    assert.equal(await all.inputValue(), '20');
    await a11y('settings with the retention limits');
    // apply at once: the result names the media versions too
    await page.getByRole('button', { name: /^(apply retention now|aufbewahrung jetzt anwenden)$/i }).click();
    await page.locator('.ew-toasts', { hasText: /media versions|medienversionen/i }).waitFor();
  } finally {
    await call('PUT', '/api/v1/admin/settings', { retention: before });
  }
});

test('task list: quick entry, done with one click, board without dragging, only mine', async () => {
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Tasks ${run}` } });
  const list = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'core.tasks', title: `To do ${run}`, body: { category_id: cat.id, view: 'list' } });
  const me = (await call('GET', '/api/v1/auth/me')).user.id;
  await call('POST', `/api/v1/x/core.tasks/elements/${list.id}/tasks`, { title: `Order chairs ${run}`, due: '2040-02-01', assignees: [me] });
  await call('POST', `/api/v1/x/core.tasks/elements/${list.id}/tasks`, { title: `Call the caterer ${run}`, due: '2040-01-10' });
  await page.goto(BASE + `/e/${list.id}`);
  await idle();
  const table = page.locator('.ewt-table');
  await table.waitFor();
  // by due date
  assert.deepEqual(await table.locator('tbody th a').allTextContents(), [`Call the caterer ${run}`, `Order chairs ${run}`]);
  // quick entry
  const quick = page.getByRole('form', { name: /^(new task|neue aufgabe)$/i });
  await quick.getByLabel(/^(title of the task|titel der aufgabe)/i).fill(`Print the agenda ${run}`);
  await quick.getByLabel(/^(due|fällig)/i).fill('2040-01-20');
  await quick.getByRole('button', { name: /^(add task|aufgabe anlegen)$/i }).click();
  await table.locator('tbody th a', { hasText: `Print the agenda ${run}` }).waitFor();
  assert.deepEqual(await table.locator('tbody th a').allTextContents(), [`Call the caterer ${run}`, `Print the agenda ${run}`, `Order chairs ${run}`]);
  await a11y('task list');
  // done with one click: it leaves the list of open tasks
  await page.getByRole('checkbox', { name: new RegExp(`(mark “Call the caterer ${run}” as done|„Call the caterer ${run}“ als erledigt markieren)`, 'i') }).check();
  await table.locator('tbody th a', { hasText: `Call the caterer ${run}` }).waitFor({ state: 'detached' });
  // only mine
  await page.getByRole('checkbox', { name: /^(only my tasks|nur meine aufgaben)$/i }).check();
  await page.waitForFunction(() => document.querySelectorAll('.ewt-table tbody tr').length === 1);
  assert.deepEqual(await table.locator('tbody th a').allTextContents(), [`Order chairs ${run}`]);
  await page.getByRole('checkbox', { name: /^(only my tasks|nur meine aufgaben)$/i }).uncheck();
  // the board: a column per status; moving with a menu, no dragging
  await page.getByRole('button', { name: /^(board by status|tafel nach status)$/i }).click();
  const board = page.locator('.ewt-board');
  await board.waitFor();
  assert.equal(await page.getByRole('button', { name: /^(board by status|tafel nach status)$/i }).getAttribute('aria-pressed'), 'true');
  const column = (status) => board.locator(`.ewt-column[data-status="${status}"]`);
  await column('done').getByRole('link', { name: `Call the caterer ${run}` }).waitFor();
  await column('open').getByRole('combobox', { name: new RegExp(`Print the agenda ${run}`) }).selectOption('in_progress');
  await column('in_progress').getByRole('link', { name: `Print the agenda ${run}` }).waitFor();
  await a11y('task board');
  const tasks = await call('GET', `/api/v1/x/core.tasks/elements/${list.id}/tasks?status=in_progress&lang=en`);
  assert.deepEqual(tasks.rows.map((x) => x.title), [`Print the agenda ${run}`]);
  // a person who may only read the list completes the task assigned to her
  // (permission "complete tasks assigned to oneself")
  const name = `doer${run}`;
  const u = await call('POST', '/api/v1/admin/users', { username: name, password: 'Doer-Passw0rd-1!', display_name: `Doer ${run}` });
  await call('POST', `/api/v1/categories/${cat.id}/acl`, { subject_type: 'user', subject_id: u.id, permissions: 1 });
  await call('PUT', `/api/v1/elements/${list.id}/rights`, { rules: [{ subject_type: 'user', subject_id: u.id, actions: ['core.tasks.complete_assigned'] }] });
  await call('POST', `/api/v1/x/core.tasks/elements/${list.id}/tasks`, { title: `Water the plants ${run}`, due: '2040-01-05', assignees: [u.id] });
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 }, bypassCSP: true });
  try {
    const p2 = await ctx.newPage();
    p2.on('pageerror', (e) => errors.push(`tasks of an assignee: ${e.message}`));
    await p2.goto(BASE + '/app/login?local=1');
    await p2.locator('input[name=username]').fill(name);
    await p2.locator('input[type=password]').fill('Doer-Passw0rd-1!');
    await p2.keyboard.press('Enter');
    await p2.waitForURL((x) => !x.pathname.startsWith('/app/login'));
    await p2.goto(BASE + `/e/${list.id}`);
    const t2 = p2.locator('.ewt-table');
    await t2.waitFor();
    const mine = p2.getByRole('checkbox', { name: new RegExp(`(mark “Water the plants ${run}” as done|„Water the plants ${run}“ als erledigt markieren)`, 'i') });
    assert.equal(await mine.isEnabled(), true);
    // a task of somebody else stays closed to her
    assert.equal(await p2.getByRole('checkbox', { name: new RegExp(`Order chairs ${run}`) }).isEnabled(), false);
    await a11y('task list of an assignee', p2);
    await mine.check();
    await t2.locator('tbody th a', { hasText: `Water the plants ${run}` }).waitFor({ state: 'detached' });
  } finally {
    await ctx.close();
  }
});

test('CAMPUSonline: the administration page with the test, the element Courses with its list and the details of a course', async () => {
  // CAMPUSonline for the test, after the OpenAPI description of the Course API (the Go test checks paging, caching and the rules)
  const api = '/co/co-tm-core/course/api';
  const i18n = (de, en) => ({ value: { DE: de, EN: en } });
  const co = http.createServer((req, res) => {
    res.setHeader('Content-Type', 'application/json');
    const u = new URL(req.url, 'http://x');
    if (req.method === 'POST' && u.pathname === '/token') { req.resume(); res.end(JSON.stringify({ access_token: 'tok-e2e', token_type: 'Bearer', expires_in: 300 })); return; }
    if (req.headers.authorization !== 'Bearer tok-e2e') { res.statusCode = 401; res.end('{}'); return; }
    if (u.pathname === `${api}/course-types`) { res.end(JSON.stringify({ items: [{ key: 'VO', name: i18n('Vorlesung', 'Lecture'), shortName: i18n('VO', 'VO'), active: true, continuousAssessment: false }] })); return; }
    if (u.pathname === `${api}/courses`) {
      res.end(JSON.stringify({ limit: 100, items: [
        { uid: 'C1', title: i18n('Einführung', 'Introduction'), semesterKey: '2026W', courseTypeKey: 'VO', courseClassificationKey: 'X', organisationUid: 'ORG1', semesterHours: 2, credits: 3, formattedCourseCode: '621.100', mainLanguageOfInstruction: 'DE' },
        { uid: 'C2', title: i18n('Algorithmen', 'Algorithms'), semesterKey: '2026W', courseTypeKey: 'VO', courseClassificationKey: 'X', organisationUid: 'ORG1', semesterHours: 3, formattedCourseCode: '621.101' }] }));
      return;
    }
    if (u.pathname === `${api}/courses/C1/description`) { res.end(JSON.stringify({ uid: 'C1', content: i18n('<p>Grundlagen</p>', '<p>The basics</p>') })); return; }
    if (u.pathname === `${api}/lectureships`) { res.end(JSON.stringify({ items: [{ uid: 'L1', functionKey: 'V', personUid: 'P1', courseUid: 'C1', sort: 1, personClaims: { uid: 'P1', givenName: 'Anna', surname: 'Adam', titlePrefix: 'Dr.' } }] })); return; }
    res.statusCode = 404;
    res.end('{}');
  });
  await new Promise((r) => co.listen(0, '127.0.0.1', r));
  const base = `http://127.0.0.1:${co.address().port}`;
  const before = (await call('GET', '/api/v1/admin/settings')).config.plugin_settings?.['uni.campusonline'] ?? {};
  await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'uni.campusonline': { course_api: base + api, token_url: `${base}/token`, client_id: 'wiki', client_secret: `secret-${run}`, insecure_http: true } } });
  try {
    await page.goto(`${BASE}/app/admin/campusonline`);
    await page.getByText(/^(the connection is set up|die verbindung ist eingerichtet)\.$/i).waitFor();
    await page.getByRole('button', { name: /^(test connection|verbindung testen)$/i }).click();
    await page.getByText(/1 (types of course|typen von lehrveranstaltungen)/i).first().waitFor();
    await a11y('CAMPUSonline administration');
    const cat = await call('POST', '/api/v1/categories', { titles: { en: `Teaching ${run}` } });
    const el = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'uni.campusonline.courses', title: `Courses ${run}`, body: { organisation_uids: ['ORG1'], semester_key: '2026W' } });
    await page.goto(`${BASE}/e/${el.id}`);
    await idle();
    const table = page.locator('.ewco-table');
    await table.waitFor();
    assert.equal(await table.locator('tbody tr').count(), 2);
    await page.getByRole('status').filter({ hasText: /2 (courses in|lehrveranstaltungen im) 2026W/i }).waitFor();
    await a11y('courses of CAMPUSonline');
    await table.getByRole('button', { name: /(details of|details zu) (introduction|einführung)/i }).click();
    const dlg = page.getByRole('dialog');
    await dlg.getByText(/^(the basics|grundlagen)$/i).waitFor();
    await dlg.getByRole('listitem').filter({ hasText: 'Dr. Anna Adam' }).waitFor();
    await a11y('details of a course of CAMPUSonline');
    await dlg.getByRole('button', { name: /close|schließen/i }).first().click();
  } finally {
    await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'uni.campusonline': before } });
    co.close();
  }
});

test('search engines: robots.txt and the sitemap as guests get them, an own closed path from the administration page', async () => {
  const before = (await call('GET', '/api/v1/admin/settings')).config.plugin_settings?.['site.seo'] ?? {};
  // something guests may read: else robots.txt closes the whole wiki
  const open = await call('POST', '/api/v1/categories', { titles: { en: `Open ${run}` } });
  await call('POST', `/api/v1/categories/${open.id}/acl`, { subject_type: 'guest', permissions: 1 });
  const pg = await call('POST', '/api/v1/elements', { category_id: open.id, type: 'core.html', lang: 'en', title: `For everybody ${run}`, body: { format: 'html', source: '<p>Hello</p>' } });
  try {
    await page.goto(`${BASE}/app/admin/seo`);
    await page.getByTestId('seo-sitemap').waitFor();
    const robots = page.getByTestId('seo-robots');
    await robots.waitFor();
    assert.match(await robots.innerText(), /^User-agent: \*/);
    await a11y('search engine administration');
    const box = page.getByRole('textbox', { name: /^(further closed addresses|weitere gesperrte adressen)/i });
    await box.fill(`/closed-${run}/\nAllow: /`);
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.getByText(/^(settings saved|einstellungen .*gespeichert)/i).first().waitFor();
    await page.getByRole('button', { name: /^(update the view|ansicht aktualisieren)$/i }).click();
    await robots.filter({ hasText: `Disallow: /closed-${run}/` }).waitFor();
    // what a search engine gets: the same file, without the line that is no path
    const res = await page.request.get(`${BASE}/robots.txt`);
    assert.equal(res.status(), 200);
    const text = await res.text();
    assert.ok(text.includes(`Disallow: /closed-${run}/\n`), text);
    assert.ok(!/^Allow:/m.test(text), text);
    assert.ok(text.includes(`\nSitemap: ${BASE}/sitemap.xml\n`), text);
    assert.ok(!text.includes('/api/'), text);
    // close the API to search engines in the plugin
    await page.getByRole('checkbox', { name: /^(close the api to search engines|api für suchmaschinen sperren)$/i }).check();
    await page.getByRole('button', { name: /^(save|speichern)$/i }).click();
    await page.getByText(/^(settings saved|einstellungen .*gespeichert)/i).first().waitFor();
    // the setting reaches every process of the wiki a moment after saving
    let closed = '';
    for (let i = 0; i < 50 && !closed.includes('Disallow: /api/\n'); i++) {
      if (i) await new Promise((r) => setTimeout(r, 100));
      closed = await (await page.request.get(`${BASE}/robots.txt`)).text();
    }
    assert.ok(closed.includes('Disallow: /api/\n'), closed);
    const map = await page.request.get(`${BASE}/sitemap.xml`);
    assert.equal(map.status(), 200);
    const xml = await map.text();
    const { urls } = await call('GET', `/api/v1/elements/${pg.id}`);
    assert.ok(xml.includes(`<loc>${BASE}${urls.en}</loc>`), xml);
  } finally {
    await call('PUT', '/api/v1/admin/settings', { plugin_settings: { 'site.seo': before } });
  }
});

test('search engines: a page and a category not to be indexed, with an own title and description', async () => {
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Seen ${run}` } });
  await call('POST', `/api/v1/categories/${cat.id}/acl`, { subject_type: 'guest', permissions: 1 });
  const el = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'core.html', lang: 'en', title: `Hours ${run}`, body: { format: 'html', source: '<p>Monday to Friday</p>' } });
  // the part "Search engines" of the editor
  await page.goto(`${BASE}/e/${el.id}/edit`);
  await idle();
  await page.locator('details.ew-seo-page > summary').click();
  await page.getByLabel(/^(search engine title|suchmaschinen-titel)/i).fill(`When we are open ${run}`);
  await page.getByLabel(/^(search engine description|suchmaschinen-beschreibung)/i).fill('Our hours.');
  await page.getByRole('checkbox', { name: /^(do not show this page in search engines|diese seite nicht in suchmaschinen zeigen)$/i }).check();
  await a11y('search engine settings in the editor');
  await page.getByRole('button', { name: /^(publish|veröffentlichen)$/i }).click();
  await page.waitForURL((u) => !u.pathname.endsWith('/edit'));
  await idle();
  // stored for the language being edited (the language of the interface)
  const meta = await call('GET', `/api/v1/x/site.seo/elements/${el.id}/meta`);
  const lang = Object.keys(meta.titles)[0];
  assert.deepEqual(meta, { noindex: true, titles: { [lang]: `When we are open ${run}` }, descriptions: { [lang]: 'Our hours.' } });
  // what a guest (and a search engine) gets
  const guest = await browser.newContext();
  try {
    const res = await guest.request.get(`${BASE}/e/${el.id}`, { headers: { 'Accept-Language': lang } });
    assert.equal(res.headers()['x-robots-tag'], 'noindex');
    const html = await res.text();
    assert.ok(html.includes(`<title>When we are open ${run} – `), html.slice(0, 2000));
    assert.ok(html.includes('<meta name="robots" content="noindex">'));
  } finally {
    await guest.close();
  }
  // the tab "Search engines" of the category settings, saved with the settings
  await page.goto(`${BASE}/c/${cat.id}/settings?tab=seo`);
  await page.getByRole('tab', { name: /^(search engines|suchmaschinen)$/i, selected: true }).waitFor();
  await page.getByRole('checkbox', { name: /^(do not show this category in search engines|diese kategorie nicht in suchmaschinen zeigen)$/i }).check();
  await page.getByRole('tab', { name: /^(search engines|suchmaschinen) \((changed|geändert)\)$/i }).waitFor();
  await a11y('search engine settings of a category');
  await saveSettings();
  assert.equal((await call('GET', `/api/v1/x/site.seo/categories/${cat.id}/meta`)).noindex, true);
});

test('search engines: an own redirect added and removed on the administration page', async () => {
  const cat = await call('POST', '/api/v1/categories', { titles: { en: `Moved ${run}` } });
  await call('POST', `/api/v1/categories/${cat.id}/acl`, { subject_type: 'guest', permissions: 1 });
  const el = await call('POST', '/api/v1/elements', { category_id: cat.id, type: 'core.html', lang: 'en', title: `New home ${run}`, body: { format: 'html', source: '<p>Here now</p>' } });
  await page.goto(`${BASE}/app/admin/seo`);
  const add = page.getByRole('form', { name: /^(add redirect|weiterleitung anlegen)$/i });
  await add.getByLabel(/^(old address|alte adresse)/i).fill(`/old-${run}.html`);
  await add.getByLabel(/^(target|ziel)/i).fill(`/e/${el.id}`);
  await add.getByRole('button', { name: /^(add redirect|weiterleitung anlegen)$/i }).click();
  const table = page.getByTestId('seo-redirects');
  await table.getByRole('rowheader', { name: `/old-${run}.html` }).waitFor();
  await a11y('own redirects');
  const res = await page.request.get(`${BASE}/old-${run}.html`, { maxRedirects: 0 });
  assert.equal(res.status(), 301);
  const { url } = await call('GET', `/api/v1/elements/${el.id}?lang=en`);
  assert.equal(res.headers().location, url);
  await table.getByRole('button', { name: new RegExp(`(remove the redirect from|weiterleitung von) /old-${run}\\.html`, 'i') }).click();
  await page.getByRole('dialog').getByRole('button', { name: /^(delete|löschen)$/i }).click();
  await table.getByRole('rowheader', { name: `/old-${run}.html` }).waitFor({ state: 'detached' });
  assert.equal((await page.request.get(`${BASE}/old-${run}.html`, { maxRedirects: 0 })).status(), 404);
  // an import: a line with an error adds nothing and is named; then all lines
  const imp = page.getByRole('form', { name: /^(import redirects|weiterleitungen einlesen)$/i });
  const csv = imp.getByLabel(/^(redirects as csv|weiterleitungen als csv)/i);
  await csv.fill(`/imp-${run}.html,/e/${el.id}\n/bad-${run},https://evil.example.com/\n`);
  await imp.getByRole('button', { name: /^(import redirects|weiterleitungen einlesen)$/i }).click();
  await imp.getByText(/^(line 2|zeile 2):/i).waitFor();
  await csv.fill(`/imp-${run}.html,/e/${el.id},302\n`);
  await imp.getByRole('button', { name: /^(import redirects|weiterleitungen einlesen)$/i }).click();
  await table.getByRole('rowheader', { name: `/imp-${run}.html` }).waitFor();
  assert.equal((await page.request.get(`${BASE}/imp-${run}.html`, { maxRedirects: 0 })).status(), 302);
});

test('category picker: a search on the server finds a deep category with the way to it, and the list follows the choice', async () => {
  const top = await call('POST', '/api/v1/categories', { titles: { en: `Picker ${run}` } });
  const two = await call('POST', '/api/v1/categories', { titles: { en: `Picker two ${run}` }, parent_id: top.id });
  const three = await call('POST', '/api/v1/categories', { titles: { en: `Picker three ${run}` }, parent_id: two.id });
  const deep = await call('POST', '/api/v1/categories', { titles: { en: `Needle deep ${run}` }, parent_id: three.id });
  try {
    await page.goto(`${BASE}/app/admin/elements`);
    await page.getByRole('tab', { name: /^(all elements|alle elemente)$/i }).click();
    await page.getByRole('button', { name: /^(in category|in kategorie)/i }).click();
    const tree = page.locator('dialog[open].ew-cattree-dialog');
    const asked = page.waitForResponse((r) => r.url().includes('/api/v1/categories/picker?q=needle') && r.status() === 200);
    await tree.getByRole('searchbox').fill(`needle deep ${run}`);
    await asked;
    // the match shows the way to it, so equal titles can be told apart
    const match = tree.getByRole('treeitem', { name: new RegExp(`^Needle deep ${run}`) });
    await match.waitFor();
    assert.match(await match.textContent(), new RegExp(`Picker ${run} › Picker two ${run} › Picker three ${run}`), 'the way to the match');
    await tree.getByRole('status').filter({ hasText: /1 category found|1 kategorie gefunden/i }).waitFor();
    await a11y('category picker with a search');
    // Enter chooses; the list follows the category found
    const listed = page.waitForResponse((r) => r.url().includes('/api/v1/elements?') && r.url().includes(`category=${deep.id}`));
    await match.focus();
    await page.keyboard.press('Enter');
    assert.equal((await listed).status(), 200, 'the list follows the category found');
    await page.getByRole('button', { name: new RegExp(`(in category|in kategorie).*Needle deep ${run}`, 'i') }).waitFor();
  } finally {
    await call('DELETE', `/api/v1/categories/${top.id}`);
  }
});

test('no JavaScript errors occurred', () => {
  assert.deepEqual(errors, []);
});
