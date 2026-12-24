'use strict';

// What a container holds, run: the panel and the script that fills it are
// given a page of the kind dom.cjs makes and a server that answers as each
// test says. Every name, number and place is made up. Run by `go test
// ./web/` where there is a node, or by hand:
// `node web/testdata/containers.test.cjs`.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { page } = require('./dom.cjs');

const tick = () => new Promise((done) => setTimeout(done, 0));
const tests = [];
const test = (name, fn) => tests.push([name, fn]);

const WHERE = { dimension: 'overworld', x: 12, y: 64, z: -34, label: 'Chest' };
const CHEST = {
  asOf: new Date(Date.now() - 600_000).toISOString(), kind: 'chest', slots: 27,
  items: [
    { slot: 0, name: 'diamond_sword', count: 1, customName: '<img src=x>', damage: 100, maxDamage: 1561, enchantments: [{ id: 9, name: 'Sharpness', level: 5 }] },
    { slot: 5, name: 'purple_shulker_box', count: 1, contents: [{ slot: 3, name: 'emerald', count: 12 }] },
  ],
};
const large = (more) => ({ kind: 'chest', slots: 54, items: [], ...more });

async function load({ admin = true, answer = CHEST, status = 200, me = 200 } = {}) {
  const p = page(new Map(), { files: [] });
  const { win, doc } = p;
  const made = new Map();
  for (const id of ['player', 'player-title', 'player-sub', 'player-body', 'player-said', 'player-close']) {
    made.set(id, doc.createElement(id === 'player' ? 'dialog' : id === 'player-close' ? 'button' : 'div'));
  }
  const dialog = made.get('player');
  dialog.show = () => { dialog.open = true; };
  dialog.close = () => { dialog.open = false; dialog.dispatchEvent({ type: 'close' }); };
  doc.body.append(dialog);
  dialog.append(made.get('player-title'), made.get('player-body'), made.get('player-close'));
  const byId = doc.getElementById;
  doc.getElementById = (id) => made.get(id) || byId(id);
  const asked = [];
  // me: the status api/me answers with, or 0 for no answer at all.
  const state = { admin, status, answer, me, meAsked: 0 };
  win.fetch = async (url, options = {}) => {
    if (url === 'api/me') {
      state.meAsked += 1;
      if (state.held) return new Promise((answer, fail) => state.held.push({ answer, fail }));
      if (state.me === 0) throw new TypeError('Failed to fetch');
      return { ok: state.me === 200, status: state.me, json: async () => ({ gamertag: 'Sam', ...(state.admin ? { admin: true } : {}) }) };
    }
    asked.push({ url, ...options });
    return { ok: state.status === 200, status: state.status, json: async () => state.answer };
  };
  win.AbortController = AbortController;
  const ticking = new Map();
  let id = 0;
  win.setInterval = (fn) => { ticking.set(++id, fn); return id; };
  win.clearInterval = (n) => { ticking.delete(n); };
  const narrow = { matches: false };
  win.matchMedia = () => narrow;
  win.mcmap = {
    icons: { keyOf: (sort, o) => `${sort}/${o.kind || o.colour}`, picture: () => doc.createElement('canvas'), paint() {} },
    names: { tidy: (id) => String(id).split('_').map((w) => w[0].toUpperCase() + w.slice(1)).join(' ') },
    label: (d) => ({ overworld: 'Overworld', nether: 'Nether' }[d] || d),
  };
  for (const file of ['grid.js', 'playerdetails.js', 'containers.js']) vm.runInContext(fs.readFileSync(path.join(__dirname, '..', file), 'utf8'), win, { filename: file });
  await tick();
  const app = win.mcmap;
  const body = made.get('player-body');
  const open = async (where = WHERE) => { const did = app.containers.open(where); await tick(); await tick(); return did; };
  const refresh = async () => { doc.dispatchEvent({ type: 'mcmap:view' }); await tick(); };
  const groups = () => body.querySelectorAll('div').filter((d) => d.getAttribute('role') === 'group');
  return { win, doc, app, dialog, made, body, asked, state, open, refresh, groups, words: () => body.textContent, ticking, narrow };
}

test('an admin is shown the container, asked for by a POST that keeps the place out of the address', async () => {
  const t = await load();
  assert.equal(await t.open(), true);
  assert.equal(t.dialog.open, true);
  assert.equal(t.asked.length, 1);
  assert.equal(t.asked[0].url, 'api/admin/container');
  assert.equal(t.asked[0].method, 'POST');
  assert.deepEqual(JSON.parse(t.asked[0].body), { dimension: 'overworld', x: 12, y: 64, z: -34 });
  assert.equal(t.made.get('player-title').textContent, 'Chest');
  assert.ok(t.words().includes('As of the snapshot 10 min ago') && t.words().includes('2 of 27 slots filled'));
  const [grid] = t.groups();
  assert.equal(grid.children.length, 27);
  assert.ok(grid.children[0].getAttribute('aria-label').startsWith('<img src=x> (Diamond Sword)'));
  assert.ok(grid.children[0].getAttribute('aria-label').includes('Sharpness V · 1,461 of 1,561 uses left'));
  assert.equal(t.body.querySelectorAll('img').length, 0, 'a name is text and never markup');
});

test('a shulker box in it opens in place, and shuts again', async () => {
  const t = await load();
  await t.open();
  t.groups()[0].children[5].click();
  assert.ok(t.words().includes('Contents › Purple Shulker Box'));
  assert.ok(t.groups()[0].children[3].getAttribute('aria-label').startsWith('Emerald × 12'));
  t.body.querySelectorAll('button').find((b) => b.textContent === 'Back').click();
  assert.equal(t.groups()[0].children.length, 27);
  assert.ok(t.words().includes('2 of 27 slots filled'));
});

test('a snapshot of no known age says so', async () => {
  for (const asOf of [undefined, '', 'not a time']) {
    const t = await load({ answer: { ...CHEST, asOf } });
    await t.open();
    assert.ok(t.words().includes('As of a snapshot of unknown age.'), t.words());
    assert.ok(!t.words().includes('NaN'));
  }
});

test('a large chest is six rows, the slots numbered as the game numbers them', async () => {
  const t = await load({ answer: large({ items: [{ slot: 0, name: 'apple', count: 1 }, { slot: 53, name: 'bone', count: 1 }] }) });
  await t.open();
  const [grid] = t.groups();
  assert.equal(grid.children.length, 54);
  assert.ok(grid.children[0].getAttribute('aria-label').startsWith('Apple'));
  assert.ok(grid.children[53].getAttribute('aria-label').startsWith('Bone'));
  assert.ok(t.words().includes('2 of 54 slots filled'));
});

test('a half nobody has opened is said to be that, and is not drawn as empty', async () => {
  for (const [unopened, rows] of [[[0], 'rows 1 to 3'], [[27], 'rows 4 to 6']]) {
    const t = await load({ answer: large({ unopened }) });
    await t.open();
    assert.ok(t.words().includes(`Not yet opened: ${rows}`), t.words());
    assert.ok(t.words().includes('The half that has been opened is empty.'));
    assert.ok(!/(^|\.)Empty\./.test(t.words()));
    assert.equal(t.groups()[0].children.length, 27, 'only the opened half has slots');
  }
});

test('a container nobody has opened has no slots and does not say it is empty', async () => {
  for (const answer of [{ kind: 'barrel', slots: 27, unopened: [0], items: [] }, large({ unopened: [0, 27] })]) {
    const t = await load({ answer });
    await t.open();
    assert.ok(t.words().includes('Not yet opened.'));
    assert.equal(t.groups().length, 0);
    assert.ok(!t.words().includes('Empty.'));
  }
});

test('an empty one says it is empty', async () => {
  const t = await load({ answer: { kind: 'chest', slots: 27, items: [] } });
  await t.open();
  assert.ok(t.words().includes('Empty.'));
  assert.equal(t.groups()[0].children.length, 27);
});

test('anyone else is offered nothing and nothing is asked for', async () => {
  const t = await load({ admin: false });
  assert.equal(t.app.containers.allowed(), false);
  assert.equal(await t.open(), false);
  assert.equal(t.asked.length, 0);
  assert.equal(t.dialog.open, undefined);
});

test('an admin whose first asking failed is offered the panel once a later one is answered', async () => {
  for (const me of [0, 500, 503]) {
    const t = await load({ me });
    assert.equal(await t.open(), false);
    t.state.me = 200;
    await t.refresh();
    assert.equal(t.app.containers.allowed(), true);
    assert.equal(await t.open(), true);
    assert.ok(t.words().includes('slots filled'));
    await t.refresh();
    assert.equal(t.state.meAsked, 2, 'an answer is not asked for again');
  }
});

test('anyone else is asked about until there is an answer, and still offered nothing', async () => {
  const t = await load({ admin: false, me: 503 });
  t.state.me = 200;
  for (let i = 0; i < 3; i += 1) await t.refresh();
  assert.equal(t.state.meAsked, 2);
  assert.equal(await t.open(), false);
  assert.equal(t.asked.length, 0);
});

test('a viewer who is logged out or refused is not asked about again', async () => {
  for (const me of [401, 403]) {
    const t = await load({ me });
    for (let i = 0; i < 3; i += 1) await t.refresh();
    assert.equal(t.state.meAsked, 1);
    assert.equal(t.app.containers.allowed(), false);
  }
});

test('the asking stops after a few failures, and a login starts it afresh', async () => {
  const t = await load({ me: 503 });
  for (let i = 0; i < 20; i += 1) await t.refresh();
  assert.equal(t.state.meAsked, 6);
  t.doc.dispatchEvent({ type: 'mcmap:login' });
  await tick();
  assert.equal(t.state.meAsked, 7);
  t.state.me = 200;
  await t.refresh();
  assert.equal(t.app.containers.allowed(), true);
});

test('refreshes while an asking is under way do not add to it', async () => {
  const t = await load({ me: 503 });
  for (let i = 0; i < 4; i += 1) t.doc.dispatchEvent({ type: 'mcmap:view' });
  await tick();
  assert.equal(t.state.meAsked, 2);
});

test('a logout ends the asking', async () => {
  const t = await load({ me: 503 });
  t.doc.body.classList.add('locked');
  await t.refresh();
  t.doc.body.classList.remove('locked');
  t.state.me = 200;
  await t.refresh();
  assert.equal(t.state.meAsked, 1);
  assert.equal(t.app.containers.allowed(), false);
});

test('an answer overtaken by a logout or a newer asking changes nothing', async () => {
  const yes = { ok: true, status: 200, json: async () => ({ admin: true }) };
  const no = { ok: true, status: 200, json: async () => ({}) };
  const late = [(first) => first.answer(yes), (first) => first.fail(new TypeError('Failed to fetch'))];
  for (const settle of late) {
    const t = await load({ admin: false, me: 401 });
    t.state.held = [];
    t.doc.dispatchEvent({ type: 'mcmap:login' });
    t.doc.body.classList.add('locked');
    await t.refresh();
    t.doc.body.classList.remove('locked');
    settle(t.state.held[0]);
    await tick();
    await t.refresh();
    assert.equal(t.app.containers.allowed(), false);
    assert.equal(t.state.held.length, 1, 'a logout is not undone by a late failure');

    t.state.held = [];
    t.doc.dispatchEvent({ type: 'mcmap:login' });
    t.doc.dispatchEvent({ type: 'mcmap:login' });
    t.state.held[1].answer(no);
    await tick();
    settle(t.state.held[0]);
    await tick();
    await t.refresh();
    assert.equal(t.app.containers.allowed(), false);
    assert.equal(t.state.held.length, 2);
  }
});

test('a refusal is said, and no more is offered after it', async () => {
  const t = await load({ status: 403 });
  await t.open();
  assert.ok(t.words().includes('Only the map’s admins'));
  assert.equal(t.app.containers.allowed(), false);
});

test('a container that cannot be read just now can be asked for again', async () => {
  const t = await load({ status: 503 });
  await t.open();
  t.state.status = 200;
  t.body.querySelectorAll('button').find((b) => b.textContent === 'Try again').click();
  await tick();
  await tick();
  assert.equal(t.asked.length, 2);
  assert.ok(t.words().includes('slots filled'));
});

test('the age it gives goes on counting while the panel is open, and stops when it shuts', async () => {
  const t = await load();
  await t.open();
  const real = Date.now;
  t.win.Date.now = () => real() + 3_600_000;
  for (const fn of [...t.ticking.values()]) fn();
  t.win.Date.now = real;
  assert.ok(t.words().includes('snapshot 1 h 10 min ago'), t.words());
  t.dialog.close();
  assert.equal(t.ticking.size, 0);
});

test('on a narrow screen the player list gives way to it', async () => {
  for (const narrow of [true, false]) {
    const t = await load();
    let shuts = 0;
    t.app.roster = { shut: () => { shuts += 1; } };
    t.narrow.matches = narrow;
    await t.open();
    assert.equal(shuts, narrow ? 1 : 0);
  }
});

test('a session that ran out is said to be that', async () => {
  const t = await load({ status: 401 });
  await t.open();
  assert.ok(t.words().includes('Log in again'));
});

test('a logout takes what was shown with it', async () => {
  const t = await load();
  await t.open();
  t.doc.body.classList.add('locked');
  t.doc.dispatchEvent({ type: 'mcmap:view' });
  assert.equal(t.dialog.open, false);
  assert.equal(t.app.containers.allowed(), false);
});

test('a player\'s details opened after take the panel over', async () => {
  const t = await load();
  await t.open();
  t.app.playerDetails.open({ id: '-9', name: 'Alex' });
  await tick();
  assert.equal(t.made.get('player-title').textContent, 'Alex');
  assert.ok(!t.words().includes('slots filled'));
});

(async () => {
  let failed = 0;
  for (const [name, fn] of tests) {
    try {
      await fn();
      console.log(`ok ${name}`);
    } catch (e) {
      failed += 1;
      console.log(`not ok ${name}\n${e.stack}`);
    }
  }
  process.exit(failed === 0 ? 0 : 1);
})();
