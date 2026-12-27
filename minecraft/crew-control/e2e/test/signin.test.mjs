// The whole sign-in flow in a real browser: enrol with an invite, reload,
// sign out, sign back in. The browser's virtual authenticator stands in for
// a passkey; the invite is a made-up file the harness script wrote.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createServer } from 'node:https';
import { request } from 'node:http';
import path from 'node:path';
import { chromium } from 'playwright-core';

const upstream = process.env.E2E_UPSTREAM;
const tlsPort = Number(process.env.E2E_TLS_PORT);
const work = process.env.E2E_WORK;
assert.ok(upstream && tlsPort && work, 'run through local.sh');
const [upHost, upPort] = upstream.split(':');
const ORIGIN = 'https://crew.test';
const OWNER_HELP = /"Lost passkey" in docs\/runbooks\/crew-console-passkeys\.md/;
const invite = readFileSync(path.join(work, 'invites', 'owner'), 'utf8').trim();

let proxy, browser, session, passkey;
const signedInCookies = () => {
  assert.ok(session, 'the sign-in test runs first');
  return session;
};

before(async () => {
  // Passkeys need an https origin with no port, so a name that is only
  // known to this browser is pointed at a TLS front for the plain server.
  proxy = createServer({ key: readFileSync(path.join(work, 'key.pem')), cert: readFileSync(path.join(work, 'cert.pem')) }, (req, res) => {
    const up = request({ host: upHost, port: upPort, method: req.method, path: req.url, headers: { ...req.headers, host: 'crew.test' } }, r => {
      res.writeHead(r.statusCode, r.headers);
      r.pipe(res);
    });
    up.on('error', () => { res.writeHead(502).end(); });
    // A page that leaves takes its streams with it, or the server's viewer limit fills.
    res.on('close', () => up.destroy());
    req.pipe(up);
  });
  await new Promise(resolve => proxy.listen(tlsPort, '127.0.0.1', resolve));
  browser = await chromium.launch({
    args: [`--host-resolver-rules=MAP crew.test:443 127.0.0.1:${tlsPort}`, '--ignore-certificate-errors'],
  });
});

after(async () => {
  await browser?.close();
  proxy?.closeAllConnections();
  await new Promise(resolve => (proxy ? proxy.close(resolve) : resolve()));
});

async function newSession(options) {
  const context = await browser.newContext({ ignoreHTTPSErrors: true, ...options });
  const page = await context.newPage();
  const cdp = await context.newCDPSession(page);
  await cdp.send('WebAuthn.enable');
  const { authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', {
    options: {
      protocol: 'ctap2', transport: 'internal', hasResidentKey: true,
      hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true,
    },
  });
  return { context, page, cdp, authenticatorId };
}

// Waits for the console, and says what the page complained of if it never comes.
async function reachConsole(page) {
  try {
    await page.waitForURL(`${ORIGIN}/`, { timeout: 10_000 });
  } catch (err) {
    const msg = await page.textContent('#msg').catch(() => '');
    throw new Error(`sign-in did not reach the console; page said: ${JSON.stringify(msg)}`, { cause: err });
  }
}

async function who(page) {
  await page.waitForSelector('#session .who');
  return (await page.locator('#session .who').textContent()).trim();
}

test('sign-in, reload, restart and sign-out', async () => {
  const { context, page, cdp, authenticatorId } = await newSession();
  try {
    await page.goto(`${ORIGIN}/`);
    assert.equal(await who(page), 'View only', 'a stranger sees the console as view-only');

    await page.goto(`${ORIGIN}/signin`);
    await page.click('#login');
    await page.waitForFunction(() => document.getElementById('msg').textContent !== '');
    assert.match(await page.textContent('#msg'), /No passkey was used/, 'no passkey yet says so');
    assert.match(await page.textContent('#next'), /invite/, 'and names the way forward');
    assert.doesNotMatch(await page.textContent('#next'), OWNER_HELP, 'nobody was chosen');

    await page.click('#enrol summary');
    for (const [operator, told] of [['owner', true], ['alex', false]]) {
      await page.fill('#operator', operator);
      await page.click('#login');
      await page.waitForFunction(() => document.getElementById('msg').textContent !== '' && !document.getElementById('login').disabled);
      assert.equal(OWNER_HELP.test(await page.textContent('#next')), told, `cancelled sign-in as ${operator}`);
    }

    // A fragment-only change would not reload the page's script.
    await page.goto('about:blank');
    await page.goto(`${ORIGIN}/signin#operator=owner&invite=wrong-${'x'.repeat(8)}`);
    await page.waitForFunction(() => location.hash === '');
    await page.click('#register');
    await page.waitForFunction(() => document.getElementById('msg').textContent !== '');
    assert.match(await page.textContent('#msg'), /invite is not valid/);
    assert.doesNotMatch(await page.textContent('#next'), OWNER_HELP, 'a wrong code says no more than before');
    assert.equal((await cdp.send('WebAuthn.getCredentials', { authenticatorId })).credentials.length, 0);

    // Whitespace around a pasted code is not part of the code.
    await page.goto('about:blank');
    await page.goto(`${ORIGIN}/signin#operator=owner&invite=${encodeURIComponent(` ${invite}\n`)}`);
    await page.click('#register');
    await reachConsole(page);
    assert.equal(await who(page), 'Owner', 'enrolling signs the operator in');
    assert.equal((await cdp.send('WebAuthn.getCredentials', { authenticatorId })).credentials.length, 1);

    await page.reload();
    assert.equal(await who(page), 'Owner', 'a reload keeps the session');

    // A browser restart keeps persistent cookies and drops session ones.
    const cookie = (await context.cookies()).find(c => c.name === '__Host-crew_session');
    assert.ok(cookie, 'a session cookie was set');
    assert.ok(cookie.expires > Date.now() / 1000 + 6 * 24 * 3600, 'the cookie outlives the browser session');
    assert.equal(cookie.secure && cookie.httpOnly, true);

    await page.goto(`${ORIGIN}/signin`);
    await page.waitForSelector('#who:not([hidden])');
    assert.match(await page.textContent('#who'), /Signed in as Owner/);
    assert.equal(await page.isHidden('#login'), true, 'a signed-in viewer is not asked to sign in');

    await page.click('#signout');
    await page.waitForSelector('#login:not([hidden])');
    const me = await page.evaluate(async () => (await fetch('/auth/me')).status);
    assert.equal(me, 401, 'sign-out ends the session');

    // The copied cookie is dead on the server, not just forgotten by the browser.
    const other = await browser.newContext({ ignoreHTTPSErrors: true });
    await other.addCookies([{ name: cookie.name, value: cookie.value, url: ORIGIN }]);
    const copy = await other.newPage();
    await copy.goto(`${ORIGIN}/healthz`);
    const replay = await copy.evaluate(async () => (await fetch('/auth/me')).status);
    assert.equal(replay, 401, 'a copied session cookie stops working after sign-out');
    await other.close();

    await page.click('#login');
    await reachConsole(page);
    assert.equal(await who(page), 'Owner', 'the saved passkey signs in again');
    session = await context.cookies();
    [passkey] = (await cdp.send('WebAuthn.getCredentials', { authenticatorId })).credentials;
  } finally {
    await context.close();
  }
});

// The route answers 503 for good if the server is started without handing it
// the lifecycle, which no package test can see.
test('a signed-in operator reads unit names from the lifecycle', async () => {
  const { context, page } = await newSession();
  try {
    await context.addCookies(signedInCookies());
    await page.goto(`${ORIGIN}/healthz`);
    const got = await page.evaluate(async () => {
      const r = await fetch('/v1/explorer/unit-names');
      return { status: r.status, body: await r.json() };
    });
    assert.deepEqual(got, { status: 200, body: [{ id: 'crew-01', name: 'Agate', retired: false }] });
  } finally {
    await context.close();
  }
});

test('the appearance choice follows the signed-in operator', async () => {
  const { context, page } = await newSession();
  const calls = [], errors = [];
  page.on('request', r => { if (r.url().endsWith('/v1/appearance')) calls.push(r.method()); });
  page.on('pageerror', e => errors.push(String(e)));
  const theme = () => page.getAttribute('html', 'data-theme');
  const contrast = () => page.getAttribute('html', 'data-contrast');
  const note = () => page.textContent('.appearance .ap-note');
  const noteSays = text => page.waitForFunction(t => document.querySelector('.appearance .ap-note')?.textContent.startsWith(t), text);
  const choose = value => page.selectOption('.appearance select[aria-label="Theme"]', value);
  const stored = () => page.evaluate(async () => (await (await fetch('/v1/appearance')).json()).appearance);
  const shot = name => (process.env.E2E_SHOTS ? page.screenshot({ path: path.join(process.env.E2E_SHOTS, `${name}.png`) }) : null);
  try {
    await page.goto(`${ORIGIN}/`);
    assert.equal(await who(page), 'View only');
    await page.click('#appearance-toggle');
    await choose('light');
    assert.equal(await theme(), 'light');
    assert.equal(await note(), 'Saved in this browser.');
    await page.keyboard.press('Escape');
    assert.deepEqual(calls, [], 'a signed-out visitor asks nothing of the server');

    // The same test run's operator, signed in on a fresh browser profile.
    await context.addCookies(signedInCookies());
    await page.evaluate(() => localStorage.clear());
    await page.reload();
    assert.equal(await who(page), 'Owner');
    await page.click('#appearance-toggle');
    await choose('light');
    await noteSays('Saved to your account');
    assert.equal((await stored()).theme, 'light');
    await shot('saved');

    // Nothing in this browser: the server's copy is applied.
    await page.evaluate(() => localStorage.clear());
    await page.reload();
    await page.waitForFunction(() => document.documentElement.getAttribute('data-theme') === 'light');

    // Browser and server differ: the server wins.
    await page.evaluate(() => localStorage.setItem('crew.appearance', '{"theme":"contrast"}'));
    await page.reload();
    await page.waitForFunction(() => !document.documentElement.hasAttribute('data-contrast'));
    assert.equal(await theme(), 'light');

    // A failed save is said, and the choice stays.
    await page.route('**/v1/appearance', r => (r.request().method() === 'POST' ? r.fulfill({ status: 503, body: '{}' }) : r.continue()));
    await page.click('#appearance-toggle');
    await choose('contrast');
    await noteSays('Could not save to your account. Failed (503).');
    assert.equal(await contrast(), 'more');
    await shot('failed');
    await page.keyboard.press('Escape');
    assert.equal(await page.textContent('#appearance-toggle'), 'Appearance (not saved)');

    // A route that is not there is not the operator's problem until they change something.
    await page.unroute('**/v1/appearance');
    await page.route('**/v1/appearance', r => r.fulfill({ status: 404, contentType: 'text/html', body: 'not found' }));
    await page.reload();
    assert.equal(await who(page), 'Owner');
    await page.click('#appearance-toggle');
    await noteSays('Saved in this browser.');
    assert.equal(await page.textContent('#appearance-toggle'), 'Appearance');
    await choose('contrast');
    await choose('light');
    await choose('contrast');
    await noteSays('Saved in this browser only.');
    assert.equal(await page.textContent('#appearance-toggle'), 'Appearance');
    await shot('unavailable');

    // The unsent choice is sent by the next page, not overwritten by the old one.
    await page.unroute('**/v1/appearance');
    await page.reload();
    await page.waitForFunction(() => localStorage.getItem('crew.appearance.unsent') === null);
    assert.equal((await stored()).theme, 'contrast');
    assert.equal(await contrast(), 'more');
    // A custom theme is saved with its colours, and an unreadable one is not.
    await page.click('#appearance-toggle');
    await choose('custom');
    await noteSays('Saved to your account');
    const pick = (label, value) => page.locator(`.appearance input[aria-label="${label} colour"]`).evaluate((el, v) => { el.value = v; el.dispatchEvent(new Event('change', { bubbles: true })); }, value);
    await pick('Background', '#101820');
    await noteSays('Saved to your account');
    await page.waitForFunction(() => document.documentElement.style.getPropertyValue('--bg') === '#101820');
    assert.equal((await stored()).colors.bg, '#101820');
    await shot('custom');
    await pick('Text', '#303030');
    assert.match(await page.textContent('.appearance .ap-bad'), /^Not saved yet: .* needs 4\.5:1\. /);
    assert.notEqual((await stored()).colors.text, '#303030');
    await shot('refused');
    // The refused pick stays, so the rest of a light theme can follow it.
    await pick('Background', '#faf7f0');
    await pick('Panels', '#ffffff');
    await pick('Text', '#1a1a1a');
    // The set already reads with the refused text colour, so the page turns light
    // and saves once before the last pick is in.
    for (let i = 0; i < 50 && (await stored()).colors.text !== '#1a1a1a'; i++) await page.waitForTimeout(100);
    assert.equal(await theme(), 'light');
    assert.deepEqual((await stored()).colors, { bg: '#faf7f0', surface: '#ffffff', text: '#1a1a1a' });
    await page.evaluate(() => localStorage.clear());
    await page.reload();
    await page.waitForFunction(() => document.documentElement.style.getPropertyValue('--bg') === '#faf7f0');
    assert.deepEqual(errors, []);
  } finally {
    await context.close();
  }
});

test('the first console page after signing in is already in the saved theme', async () => {
  const saver = await newSession();
  const { context, page, cdp, authenticatorId } = await newSession({ colorScheme: 'dark' });
  const theme = () => page.getAttribute('html', 'data-theme');
  try {
    await saver.context.addCookies(signedInCookies());
    await saver.page.goto(`${ORIGIN}/healthz`);
    assert.equal(await saver.page.evaluate(async () => (await fetch('/v1/appearance', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Crew-Request': '1' }, body: JSON.stringify({ theme: 'light', accent: 'blue', size: 'default', motion: 'system', patterns: 'off' }),
    })).status), 200);

    // The console's own request for the choice never answers, so what it shows
    // is what it painted with.
    await context.route('**/v1/appearance', r => (r.request().frame().url() === `${ORIGIN}/` ? null : r.continue()));
    await cdp.send('WebAuthn.addCredential', { authenticatorId, credential: passkey });
    await Promise.all([page.waitForResponse(`${ORIGIN}/auth/me`), page.goto(`${ORIGIN}/signin`)]);
    // A choice made while signed out is this browser's, not the account's.
    await page.click('#appearance-toggle');
    await page.selectOption('.appearance select[aria-label="Theme"]', 'contrast');
    await page.keyboard.press('Escape');
    await page.click('#login');
    await reachConsole(page);
    assert.equal(await theme(), 'light');
    assert.equal(await page.getAttribute('html', 'data-contrast'), null);
  } finally {
    // The server counts each use, so the next test needs the counter as it is now.
    passkey = (await cdp.send('WebAuthn.getCredentials', { authenticatorId })).credentials[0] ?? passkey;
    await saver.context.close();
    await context.close();
  }
});

test('a signed-in operator sends a unit to a player, home and to build', async () => {
  const { context, page } = await newSession();
  const errors = [];
  page.on('pageerror', e => errors.push(String(e)));
  const says = text => page.waitForFunction(t => document.getElementById('panel-msg').textContent === t, text);
  const queued = text => page.waitForFunction(t => document.getElementById('open-items').textContent.includes(t), text);
  try {
    await context.addCookies(signedInCookies());
    await page.goto(`${ORIGIN}/?unit=crew-01&view=focus`);
    await page.waitForSelector('#player-form');
    await page.click('#player-form [type=submit]');
    await says('player name is required');

    await page.focus('#player-form input');
    await page.keyboard.type('Alex');
    await page.keyboard.press('Enter');
    await says('Come queued.');
    await page.click('#player-form [type=button]');
    await says('Follow queued.');
    await page.click('#return-home');
    await says('Return home queued.');
    for (const task of ['come to Alex', 'follow Alex', 'return home']) await queued(task);

    assert.equal(await page.isVisible('#queue-form [aria-label="Build at x"]'), false);
    await page.selectOption('#template', 'build');
    assert.equal(await page.isVisible('#queue-form [aria-label="Quantity"]'), false);
    for (const [axis, v] of [['x', '0'], ['y', '64'], ['z', '0']]) await page.fill(`#queue-form [aria-label="Build at ${axis}"]`, v);
    await page.click('#queue-form [type=submit]');
    await says('Queued.');
    await queued('build starter_hut');
    assert.deepEqual(errors, []);
  } finally {
    await context.close();
  }
});

test('a phone selects units and opens bulk assign', async () => {
  const { context, page } = await newSession({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  const errors = [];
  page.on('pageerror', e => errors.push(String(e)));
  const stageHeight = async () => (await page.locator('#stage').boundingBox()).height;
  const sideways = () => page.evaluate(() => document.documentElement.scrollWidth > 390);
  try {
    await context.addCookies(signedInCookies());
    await page.goto(`${ORIGIN}/?unit=crew-01&view=focus`);
    assert.equal(await who(page), 'Owner');
    assert.equal(await page.isVisible('#side'), false, 'the camera has the screen until the roster is asked for');
    await page.tap('#t-roster');
    await page.tap('#roster input[aria-label="Select Agate"]');
    for (const button of ['#roster-assign', '#roster-recall', '#roster-sel']) {
      const box = await page.locator(button).boundingBox();
      assert.ok(box && box.y + box.height <= 844, `${button} is off the screen`);
    }
    assert.equal(await sideways(), false, 'the page scrolls sideways');
    await shoot(page, 'phone-roster');
    await page.tap('#roster-assign');
    await page.waitForSelector('[role="dialog"]');
    assert.equal(await sideways(), false, 'the page scrolls sideways');
    await shoot(page, 'phone-assign');
    await page.keyboard.press('Escape');
    await page.tap('#roster td.num');
    assert.equal(await page.isVisible('#side'), false, 'choosing a unit shows it');
    assert.deepEqual(errors, []);
  } finally {
    await context.close();
  }
});

test('a phone roster gets out of the way', async () => {
  const { context, page } = await newSession({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  const errors = [];
  page.on('pageerror', e => errors.push(String(e)));
  const focused = () => page.evaluate(() => document.activeElement?.id);
  const camera = () => page.goto(`${ORIGIN}/?unit=crew-01&view=focus`).then(() => who(page));
  const openRoster = async () => {
    await camera();
    await page.tap('#t-roster');
    await page.waitForSelector('#roster tbody tr', { state: 'visible' });
  };
  try {
    await context.addCookies(signedInCookies());
    const views = ['wall', 'fleet', 'dash', 'detail', 'heat', 'jobgraph', 'explorer', 'ledger', 'timeline', 'replay'];
    for (const button of [...views.map(v => `#${v}-toggle`), '#alerts-toggle', '#squad-toggle', '#jobs-toggle', '#appearance-toggle', '#t-radar']) {
      await openRoster();
      await page.tap(button);
      assert.equal(await page.isVisible('#side'), false, `${button} leaves the roster over what it opens`);
    }
    // Keys and the palette ask without touching a button.
    for (const key of ['b', 'h', 'S', 'A', 'J']) {
      await openRoster();
      await page.keyboard.press(key);
      assert.equal(await page.isVisible('#side'), false, `${key} leaves the roster over what it opens`);
    }

    await openRoster();
    await page.keyboard.press('Escape');
    assert.equal(await page.isVisible('#side'), false, 'Escape closes it');
    assert.equal(await focused(), 't-roster');
    await openRoster();
    await page.locator('#roster input[type=checkbox]').focus();
    await page.keyboard.press('Escape');
    assert.equal(await page.isVisible('#side'), false, 'Escape closes it from inside');
    assert.equal(await focused(), 't-roster');
    await openRoster();
    await page.tap('#roster td.num');
    assert.equal(await focused(), 't-roster', 'choosing a unit keeps focus on the page');

    const covering = () => page.evaluate(() => document.body.classList.contains('roster-over'));
    for (const [what, ask] of [['#fleet-toggle', 'tap'], ['#explorer-toggle', 'tap'], ['o', 'key'], ['x', 'key']]) {
      await openRoster();
      if (ask === 'tap') await page.tap(what);
      else await page.keyboard.press(what);
      assert.equal(await covering(), false, `${what} leaves the page laid out for an open roster`);
      if (what === 'x' || what === '#explorer-toggle') assert.equal(await page.isVisible('#statusbar'), true, `${what} loses the status bar`);
    }
    await openRoster();
    await page.tap('#fleet-toggle');
    const filter = page.locator('#stage input[type=search]');
    await filter.fill('zz');
    await filter.blur();
    await page.keyboard.press('Escape');
    assert.equal(await filter.inputValue(), '', 'Escape no longer clears the fleet filter');

    const savedDock = () => page.evaluate(() => JSON.parse(localStorage.getItem('crew-console-prefs') || '{}').dock ?? true);
    for (const [what, ask] of [['Events', () => page.tap('#t-events')], ['e', () => page.keyboard.press('e')]]) {
      await openRoster();
      await ask();
      assert.equal(await page.isVisible('#side'), false, `${what} leaves the roster over the feed`);
      assert.equal(await page.isVisible('#dock'), true, `${what} does not show the feed`);
      assert.equal(await savedDock(), true, `${what} saves a hidden feed`);
    }

    await page.goto(`${ORIGIN}/?view=fleet`);
    await who(page);
    assert.equal(await page.isDisabled('#t-roster'), true, 'the fleet view has no roster to open');
    await page.keyboard.press('r');
    await page.tap('#wall-toggle');
    assert.equal(await page.isVisible('#side'), false, 'nothing was left open behind the fleet view');
    assert.equal(await page.isDisabled('#t-roster'), false);
    assert.deepEqual(errors, []);
  } finally {
    await context.close();
  }
});

test('the invite is single-use', async () => {
  const { context, page } = await newSession();
  try {
    await page.goto(`${ORIGIN}/signin#operator=owner&invite=${encodeURIComponent(invite)}`);
    await page.click('#register');
    await page.waitForFunction(() => document.getElementById('msg').textContent !== '');
    assert.match(await page.textContent('#msg'), /invite was already used/);
    assert.match(await page.textContent('#next'), OWNER_HELP);
  } finally {
    await context.close();
  }
});

test('a signed-in operator invites another device', async () => {
  const first = await newSession();
  await first.context.addCookies(signedInCookies());
  await first.page.goto(`${ORIGIN}/signin`);
  await first.page.waitForSelector('#invite-make:not([hidden])');
  assert.equal(await first.page.isVisible('#invite-help'), false);
  await first.page.click('#invite-create');
  await first.page.waitForSelector('#invite-made:not([hidden])');
  // Never printed: the link is a credential until it is used.
  const link = await first.page.inputValue('#invite-link');
  assert.ok(link.startsWith(`${ORIGIN}/signin#operator=owner&invite=`), 'the link names the operator');

  const second = await newSession();
  await second.page.goto(link);
  assert.equal(await second.page.isVisible('#invite-help'), true);
  await second.page.click('#register');
  await reachConsole(second.page);
  assert.equal(await who(second.page), 'Owner');
  await first.context.close();
  await second.context.close();
});

const shoot = async (page, name) => {
  if (process.env.E2E_SHOTS) await page.screenshot({ path: path.join(process.env.E2E_SHOTS, `${name}.png`), fullPage: true });
};

// Opens an invite link made on `from` in a new device and enrols it.
async function inviteDevice(from) {
  await from.goto(`${ORIGIN}/signin`);
  await from.click('#invite-create');
  await from.waitForSelector('#invite-made:not([hidden])');
  const link = await from.inputValue('#invite-link');
  const device = await newSession();
  await device.page.goto(link);
  await device.page.click('#register');
  await reachConsole(device.page);
  return device;
}

const passkeys = page => page.evaluate(async () => (await (await fetch('/auth/passkeys')).json()).passkeys);
const names = async page => (await passkeys(page)).map(p => p.name);
const mine = async page => (await passkeys(page)).find(p => p.current).name;

test('a passkey is removed with everything enrolled from it, at phone and desktop width', async () => {
  assert.ok(passkey, 'the sign-in test runs first');
  const owner = await newSession();
  const devices = [owner];
  const errors = [];
  owner.page.on('pageerror', e => errors.push(String(e)));
  const listed = async () => {
    await owner.page.goto(`${ORIGIN}/signin`);
    await owner.page.waitForSelector('.passkey');
    return owner.page.locator('.passkey');
  };
  try {
    await owner.cdp.send('WebAuthn.addCredential', { authenticatorId: owner.authenticatorId, credential: passkey });
    await owner.page.goto(`${ORIGIN}/signin`);
    await owner.page.click('#login');
    await reachConsole(owner.page);

    // Earlier tests leave passkeys of their own behind.
    const before = (await names(owner.page)).length;
    const second = await inviteDevice(owner.page);
    devices.push(second);
    const middle = await mine(second.page);
    const third = await inviteDevice(second.page);
    devices.push(third);

    const lastUsed = async name => (await passkeys(owner.page)).find(p => p.name === name).lastUsed;
    assert.ok(!await lastUsed(middle), 'enrolling is not a use');
    await second.context.clearCookies();
    await second.page.goto(`${ORIGIN}/signin`);
    await second.page.click('#login');
    await reachConsole(second.page);
    assert.ok(await lastUsed(middle), 'a sign-in records when the passkey was used');

    const remove = () => owner.page.locator(`button[data-passkey="${middle}"]`).click();
    assert.equal(await (await listed()).count(), before + 2);
    for (const [width, height, name] of [[390, 844, 'phone'], [1280, 900, 'desktop']]) {
      await owner.page.setViewportSize({ width, height });
      assert.equal(await owner.page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, `${name} scrolls sideways`);
      const top = await owner.page.locator('#card').boundingBox();
      assert.ok(top.y >= 0, `${name} cuts off the top of the page`);
      await shoot(owner.page, `${name}-list`);
      await remove();
      await owner.page.waitForSelector('.palette.remove');
      assert.equal(await owner.page.locator('.palette.remove li').count(), 2, 'the whole chain is shown');
      await shoot(owner.page, `${name}-confirm`);
      await owner.page.keyboard.press('Escape');
      await owner.page.waitForSelector('.palette.remove', { state: 'detached' });
    }
    assert.equal(await (await listed()).count(), before + 2, 'cancelling removes nothing');

    // The cookie is not enough: with the passkey refused, nothing goes.
    await owner.cdp.send('WebAuthn.setUserVerified', { authenticatorId: owner.authenticatorId, isUserVerified: false });
    await remove();
    await owner.page.click('#remove-confirm');
    await owner.page.waitForFunction(() => document.getElementById('passkey-msg').textContent !== '');
    assert.match(await owner.page.textContent('#passkey-msg'), /^Nothing was removed/);
    assert.equal(await owner.page.locator('.passkey').count(), before + 2);

    await owner.cdp.send('WebAuthn.setUserVerified', { authenticatorId: owner.authenticatorId, isUserVerified: true });
    await remove();
    await owner.page.click('#remove-confirm');
    await owner.page.waitForFunction(() => document.getElementById('passkey-msg').textContent === 'Removed 2 passkeys.');
    assert.equal(await owner.page.locator('.passkey').count(), before);
    await shoot(owner.page, 'desktop-removed');
    for (const d of [second, third]) {
      assert.equal(await d.page.evaluate(async () => (await fetch('/auth/me')).status), 401, 'its session ended');
      // The authenticator still holds the passkey; only the server has forgotten it.
      assert.equal((await d.cdp.send('WebAuthn.getCredentials', { authenticatorId: d.authenticatorId })).credentials.length, 1);
      await d.page.goto(`${ORIGIN}/signin`);
      await d.page.click('#login');
      await d.page.waitForFunction(() => document.getElementById('msg').textContent !== '');
      await shoot(d.page, `removed-signin-refused-${d === second ? 'second' : 'third'}`);
      assert.equal(await d.page.evaluate(async () => (await fetch('/auth/me')).status), 401, 'a removed passkey cannot sign in');
    }
    assert.deepEqual(errors, []);
  } finally {
    for (const d of devices) await d.context.close();
  }
});
