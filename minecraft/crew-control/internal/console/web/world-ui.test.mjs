import test from 'node:test';
import assert from 'node:assert/strict';
import { installDom } from './graph/fake-dom.mjs';

const { doc } = installDom();
const box = doc.createElement('label');
const select = doc.createElement('select');
doc.getElementById = id => ({ 'world-pick': box, world: select })[id];
const { initWorlds } = await import('./world-ui.js');

test('the list is loading until read, failed if it cannot be, and stale after a session change', async () => {
  let answer = { ok: false, status: 503 };
  let changes = 0;
  const worlds = initWorlds({ api: async () => answer, world: () => '', pick() {}, changed: () => changes++ });
  assert.equal(worlds.status(), 'loading');
  await worlds.load();
  assert.equal(worlds.status(), 'failed');
  answer = { ok: true, data: [{ id: 'a', name: 'A' }] };
  await worlds.load();
  assert.equal(worlds.status(), 'ready');
  assert.equal(changes, 2);
  // A failed re-read keeps what is known.
  answer = { ok: false, status: 503 };
  await worlds.load();
  assert.equal(worlds.status(), 'ready');
  // Signed in or out, the old list may be missing a world.
  worlds.stale();
  assert.equal(worlds.status(), 'loading');
  await worlds.load();
  assert.equal(worlds.status(), 'failed');
});

test('an answer overtaken by a newer read is dropped', async () => {
  const waiting = [];
  const worlds = initWorlds({ api: () => new Promise(r => waiting.push(r)), world: () => '', pick() {}, changed() {} });
  const old = worlds.load();
  const fresh = worlds.load();
  waiting[1]({ ok: true, data: [{ id: 'a', name: 'A' }, { id: 'b', name: 'B' }] });
  await fresh;
  waiting[0]({ ok: true, data: [{ id: 'a', name: 'A' }] });
  await old;
  assert.equal(worlds.list().length, 2);
});
