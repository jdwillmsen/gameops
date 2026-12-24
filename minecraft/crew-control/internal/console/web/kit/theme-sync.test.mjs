import test from 'node:test';
import assert from 'node:assert/strict';
import './theme-boot.js';
import { createThemeSync } from './theme-sync.js';

const { read, write } = globalThis.crewTheme;
const choice = theme => ({ theme, accent: 'blue', size: 'default', motion: 'system', patterns: 'off' });

function setup({ local, server = null, fail = 0 } = {}) {
  const kept = {};
  const storage = { getItem: k => kept[k] ?? null, setItem: (k, v) => { kept[k] = v; }, removeItem: k => { delete kept[k]; } };
  if (local) write(storage, choice(local));
  const calls = [];
  const world = { server: server && choice(server), fail, hold: null };
  const states = [];
  const request = async (method, body) => {
    calls.push(method);
    if (world.hold) await world.hold;
    if (world.gap) return { ok: world.gap === 200, status: world.gap, json: false };
    if (world.fail) return { ok: false, status: world.fail, json: true };
    if (method === 'POST') world.server = body;
    return { ok: true, status: 200, json: true, data: { appearance: world.server } };
  };
  const page = () => createThemeSync({ storage, request, adopt: v => write(storage, v), report: s => states.push(s) });
  const pick = (sync, theme) => { write(storage, choice(theme)); return sync.changed(); };
  return { storage, calls, world, states, page, pick, local: () => read(storage).theme, last: () => states.at(-1) };
}

test('signed out, nothing is asked of the server', async () => {
  const t = setup({ local: 'light' });
  const sync = t.page();
  await sync.setOperator(null);
  await t.pick(sync, 'dark');
  assert.deepEqual(t.calls, []);
  assert.equal(t.local(), 'dark');
});

test('the server copy wins when the two differ', async () => {
  const t = setup({ local: 'light', server: 'contrast' });
  await t.page().setOperator('ann');
  assert.equal(t.local(), 'contrast');
  assert.equal(t.last().kind, 'saved');
});

test('with nothing saved, the browser copy stays and is not sent', async () => {
  const t = setup({ local: 'light' });
  await t.page().setOperator('ann');
  assert.equal(t.local(), 'light');
  assert.deepEqual(t.calls, ['GET']);
});

test('the same operator seen again is not loaded again', async () => {
  const t = setup({ server: 'light' });
  const sync = t.page();
  await sync.setOperator('ann');
  await sync.setOperator('ann');
  assert.deepEqual(t.calls, ['GET']);
});

test('a failed save says so, keeps the choice, and is sent on the next page', async () => {
  const t = setup({ server: 'dark' });
  const sync = t.page();
  await sync.setOperator('ann');
  t.world.fail = 503;
  await t.pick(sync, 'light');
  assert.equal(t.local(), 'light');
  assert.equal(t.last().text, 'Could not save to your account. Failed (503).');

  t.world.fail = 0;
  await t.page().setOperator('ann');
  assert.equal(t.local(), 'light', 'the older server copy must not come back');
  assert.equal(t.world.server.theme, 'light');
});

test('try again sends the choice', async () => {
  const t = setup({ fail: 0 });
  const sync = t.page();
  await sync.setOperator('ann');
  t.world.fail = 503;
  await t.pick(sync, 'light');
  t.world.fail = 0;
  await t.last().retry();
  assert.equal(t.world.server.theme, 'light');
  assert.equal(t.last().kind, 'saved');
});

test("one operator's unsent change is not sent as another's", async () => {
  const t = setup({ server: 'dark' });
  const sync = t.page();
  await sync.setOperator('ann');
  t.world.fail = 503;
  await t.pick(sync, 'light');
  t.world.fail = 0;
  t.world.server = choice('contrast');
  await t.page().setOperator('bob');
  assert.equal(t.local(), 'contrast');
});

test('a change made while loading is not overwritten by the answer', async () => {
  const t = setup({ server: 'contrast' });
  let release;
  t.world.hold = new Promise(r => { release = r; });
  const sync = t.page();
  const loading = sync.setOperator('ann');
  const saving = t.pick(sync, 'light');
  t.world.hold = null;
  release();
  await Promise.all([loading, saving]);
  assert.equal(t.local(), 'light');
  assert.equal(t.world.server.theme, 'light');
});

test('quick changes end with the last one on the server', async () => {
  const t = setup();
  const sync = t.page();
  await sync.setOperator('ann');
  const a = t.pick(sync, 'light');
  const b = t.pick(sync, 'contrast');
  await Promise.all([a, b]);
  assert.equal(t.world.server.theme, 'contrast');
  assert.equal(t.last().kind, 'saved');
});

test('a change made before the page knows the operator is sent, not lost', async () => {
  const t = setup({ server: 'dark' });
  const sync = t.page();
  await t.pick(sync, 'light');
  await sync.setOperator('ann');
  assert.equal(t.world.server.theme, 'light');
  assert.deepEqual(t.calls, ['POST']);
});

test('a lapsed session is said plainly, with nothing to retry', async () => {
  const t = setup();
  const sync = t.page();
  await sync.setOperator('ann');
  t.world.fail = 401;
  await t.pick(sync, 'light');
  assert.deepEqual(t.last(), { kind: 'error', text: 'Could not save to your account: you are signed out.' });
});

test("Ann's unsent theme is Ann's, whatever Bob did with the browser in between", async () => {
  const t = setup();
  const ann = t.page();
  await ann.setOperator('ann');
  t.world.fail = 503;
  await t.pick(ann, 'light');
  t.world.fail = 0;

  const bob = t.page();
  await bob.setOperator('bob');
  await t.pick(bob, 'contrast');

  t.world.server = choice('dark');
  await t.page().setOperator('ann');
  assert.equal(t.world.server.theme, 'light');
  assert.equal(t.local(), 'light');
});

test('two operators can each have an unsent theme', async () => {
  const t = setup();
  t.world.fail = 503;
  for (const [who, theme] of [['ann', 'light'], ['bob', 'contrast']]) {
    const sync = t.page();
    await sync.setOperator(who);
    await t.pick(sync, theme);
  }
  t.world.fail = 0;
  await t.page().setOperator('ann');
  assert.equal(t.world.server.theme, 'light');
  await t.page().setOperator('bob');
  assert.equal(t.world.server.theme, 'contrast');
});

test("a change left unsent does not overwrite the next operator's saved theme on the same page", async () => {
  const t = setup();
  const sync = t.page();
  await sync.setOperator('ann');
  t.world.fail = 503;
  await t.pick(sync, 'light');
  t.world.fail = 0;
  await sync.setOperator(null);
  await t.pick(sync, 'dark');
  t.world.server = choice('contrast');
  t.calls.length = 0;
  await sync.setOperator('bob');
  assert.deepEqual(t.calls, ['GET']);
  assert.equal(t.local(), 'contrast');
});

test('a change made once nobody is known to be signed in is not sent to whoever signs in next', async () => {
  const t = setup({ server: 'contrast' });
  const sync = t.page();
  await sync.setOperator(null);
  await t.pick(sync, 'light');
  await sync.setOperator('bob');
  assert.deepEqual(t.calls, ['GET']);
  assert.equal(t.local(), 'contrast');
});

for (const gap of [404, 200, 502]) {
  test(`with no route (${gap}, not JSON) a page load warns of nothing, and a change says where it is kept`, async () => {
    const t = setup({ local: 'light' });
    t.world.gap = gap;
    const sync = t.page();
    await sync.setOperator('ann');
    assert.deepEqual(t.last(), { kind: 'local' });
    assert.equal(t.local(), 'light');
    await t.pick(sync, 'contrast');
    assert.deepEqual(t.last(), { kind: 'browserOnly' });

    // The next load tries again without a warning, and sends once the route is there.
    await t.page().setOperator('ann');
    assert.deepEqual(t.last(), { kind: 'local' });
    t.world.gap = 0;
    await t.page().setOperator('ann');
    assert.equal(t.world.server.theme, 'contrast');
    assert.equal(t.last().kind, 'saved');
  });
}
