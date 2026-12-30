// DOM-level checks for the replay screen against the fake DOM from the graph
// tests: what it asks the API for, that it stays empty without a session, and
// that scrubbing and playback move the clock and the event list.
import test from 'node:test';
import assert from 'node:assert/strict';
import { installDom, settle, byClass, one } from './graph/fake-dom.mjs';

const dom = installDom();
const { doc } = dom;
const draws = [];
const fills = [];
const ctx = new Proxy({}, { get: (_, k) => (k === 'arc' ? (...a) => draws.push(a) : () => {}), set: (_, k, v) => { if (k === 'fillStyle') fills.push(v); return true; } });
const realCreate = doc.createElement.bind(doc);
doc.createElement = tag => {
  const e = realCreate(tag);
  if (tag === 'canvas') e.getContext = () => ctx;
  return e;
};
globalThis.getComputedStyle = () => ({ getPropertyValue: () => '' });
const listeners = {};
globalThis.addEventListener = (type, fn) => { listeners[type] = fn; };
globalThis.removeEventListener = () => {};
const frames = [];
globalThis.requestAnimationFrame = fn => { frames.push(fn); return frames.length; };
globalThis.cancelAnimationFrame = () => {};
const { initReplay } = await import('./replay-ui.js');
const motion = { matches: false };
globalThis.matchMedia = () => motion;

const NOW = Date.now();
const iso = ms => new Date(NOW - ms).toISOString();
const ok = data => ({ ok: true, status: 200, data });

function answer(path) {
  if (path.startsWith('/v1/places')) return ok([]);
  if (path.startsWith('/v1/replay/positions')) {
    const until = new URL(path, 'http://x').searchParams.get('until');
    const end = Date.parse(until);
    const samples = [];
    for (let i = 0; i <= 60; i++) {
      samples.push({ u: 'crew-01', t: end - 600_000 + i * 10_000, x: 300 + i, y: 64, z: -450 });
      samples.push({ u: 'crew-02', t: end - 600_000 + i * 10_000, x: 400, y: 64, z: -400 - i });
    }
    return ok({ samples });
  }
  return ok({ events: [
    { id: 1, unit: 'crew-01', at: iso(500_000), kind: 'task_started', severity: 'info' },
    { id: 2, unit: 'crew-02', at: iso(300_000), kind: 'died', severity: 'warn', pos: { x: 400, y: 64, z: -430 }, payload: { text: 'died', day_phase: 'night' } },
  ] });
}

function page({ operator = { id: 'owner' }, reply = answer, extra = {} } = {}) {
  const calls = [];
  const live = { operator };
  const host = {
    statuses: new Map(),
    order: () => ['crew-01', 'crew-02'],
    operator: () => live.operator,
    api: async (method, path) => { calls.push(path); return reply(path); },
    ...extra,
  };
  const ui = initReplay(host);
  const stage = doc.createElement('div');
  doc.body.append(stage);
  return { ui, calls, stage, live, mount: async () => { ui.mount(stage); await settle(); await settle(); } };
}

test.afterEach(() => { doc.body.children.length = 0; frames.length = 0; draws.length = 0; fills.length = 0; });

test('signed out: shows the sign-in note and asks the API for nothing', async () => {
  const p = page({ operator: null });
  await p.mount();
  assert.equal(p.calls.length, 0);
  assert.match(one(p.stage, 'rp-state').textContent, /Sign in/);
  p.ui.unmount();
});

test('reads positions and events over the chosen window, oldest first', async () => {
  const p = page();
  await p.mount();
  const pos = p.calls.find(c => c.startsWith('/v1/replay/positions'));
  const evs = p.calls.find(c => c.startsWith('/v1/events'));
  const span = u => { const q = new URL(u, 'http://x').searchParams; return Date.parse(q.get('until')) - Date.parse(q.get('since')); };
  assert.equal(span(pos), 600_000);
  assert.equal(span(evs), 600_000);
  assert.equal(new URL(evs, 'http://x').searchParams.get('sort'), 'asc');
  p.ui.unmount();
});

test('scrubbing moves the clock, the map and the event list', async () => {
  const p = page();
  await p.mount();
  const scrub = one(p.stage, 'rp-scrub');
  assert.equal(scrub.max, 600_000);
  assert.equal(byClass(p.stage, 'rp-events')[0].children.length, 1);
  assert.match(byClass(p.stage, 'rp-events')[0].children[0].textContent, /No events yet/);
  draws.length = 0;
  scrub.value = '400000';
  scrub.dispatch('input');
  assert.equal(draws.length, 2);
  const items = byClass(p.stage, 'rp-events')[0].children;
  assert.equal(items.length, 2);
  assert.match(items[0].textContent, /crew-02 died at 400, -430/);
  assert.match(one(p.stage, 'rp-clock').textContent, /400s of 600s/);
  p.ui.unmount();
});

test('the map is tinted by the phase a nearby event recorded, and named beside the clock', async () => {
  const p = page();
  await p.mount();
  const scrub = one(p.stage, 'rp-scrub');
  const tint = () => fills.filter(f => /^rgba\(40,52,170/.test(f)).length;
  scrub.value = '300000';
  scrub.dispatch('input');
  assert.equal(tint(), 1);
  assert.match(one(p.stage, 'rp-clock').textContent, /300s of 600s\) · night/);
  fills.length = 0;
  scrub.value = '50000';
  scrub.dispatch('input');
  assert.equal(tint(), 0, 'no tint where no event vouches for a phase');
  assert.doesNotMatch(one(p.stage, 'rp-clock').textContent, /night/);
  p.ui.unmount();
});

test('picking a unit limits the event list to it', async () => {
  const p = page();
  await p.mount();
  one(p.stage, 'rp-scrub').value = '550000';
  one(p.stage, 'rp-scrub').dispatch('input');
  const unit = byClass(p.stage, 'rp-bar')[0].children.find(c => c.tag === 'select' && c.name === 'unit');
  unit.value = 'crew-01';
  unit.dispatch('change');
  const items = byClass(p.stage, 'rp-events')[0].children;
  assert.equal(items.length, 1);
  assert.match(items[0].textContent, /task_started/);
  p.ui.unmount();
});

test('play advances by the chosen speed and stops at the end', async () => {
  const p = page();
  await p.mount();
  const play = one(p.stage, 'rp-play');
  const x16 = byClass(p.stage, 'rp-transport')[0].children.find(c => c.dataset.speed === '16');
  x16.click();
  assert.equal(x16.attrs['aria-pressed'], 'true');
  play.click();
  assert.equal(frames.length, 1);
  const start = performance.now();
  frames.shift()(start + 1000);
  assert.match(one(p.stage, 'rp-clock').textContent, /(15|16|17)s of 600s/);
  frames.shift()(start + 1e6);
  assert.match(one(p.stage, 'rp-clock').textContent, /600s of 600s/);
  assert.equal(frames.length, 0);
  assert.equal(play.textContent, 'Play');
  p.ui.unmount();
});

// The scrubber holds the painted offset unrounded, so it shows whether a paint
// used a sample time. The fixture samples every ten seconds.
function playFrames(p, { speed, frameCount, reduceFrom = 0 }) {
  const scrub = one(p.stage, 'rp-scrub');
  byClass(p.stage, 'rp-transport')[0].children.find(c => c.dataset.speed === String(speed)).click();
  motion.matches = reduceFrom === 0;
  let now = performance.now();
  one(p.stage, 'rp-play').click();
  const painted = [];
  for (let i = 0; i < frameCount && frames.length; i++) {
    if (i === reduceFrom) motion.matches = true;
    frames.shift()(now += 16);
    painted.push(Number(scrub.value));
  }
  return painted;
}

test('reduced-motion playback keeps its clock over many short frames, ends and stops', async t => {
  t.after(() => { motion.matches = false; });
  const p = page();
  await p.mount();
  const painted = playFrames(p, { speed: 16, frameCount: 5000 });
  assert.deepEqual(painted.filter(v => v % 10_000 !== 0), [], 'only sample times are painted');
  assert.ok(painted.every((v, i) => !i || v >= painted[i - 1]));
  assert.equal(new Set(painted).size, 61);
  assert.equal(painted.at(-1), 600_000);
  assert.equal(frames.length, 0);
  assert.equal(one(p.stage, 'rp-play').textContent, 'Play');
  p.ui.unmount();
});

test('reduced motion switched on during playback snaps what is painted without stalling', async t => {
  t.after(() => { motion.matches = false; });
  const p = page();
  await p.mount();
  const painted = playFrames(p, { speed: 1, frameCount: 1500, reduceFrom: 100 });
  assert.ok(painted[99] % 10_000 !== 0, 'positions interpolate before the setting is on');
  assert.deepEqual(painted.slice(100).filter(v => v % 10_000 !== 0), []);
  assert.equal(painted.at(-1), 20_000);
  p.ui.unmount();
});

test('pausing reduced-motion playback keeps the painted sample, and resuming keeps the clock', async t => {
  t.after(() => { motion.matches = false; });
  const p = page();
  await p.mount();
  playFrames(p, { speed: 1, frameCount: 900 });
  const scrub = one(p.stage, 'rp-scrub');
  const play = one(p.stage, 'rp-play');
  play.click();
  assert.equal(Number(scrub.value), 10_000);
  frames.length = 0;
  let now = performance.now();
  play.click();
  // 14.4 s had played before the pause, so under 6 s more reaches the next sample.
  for (let i = 0; i < 400; i++) frames.shift()(now += 16);
  assert.equal(Number(scrub.value), 20_000);
  p.ui.unmount();
});

// Samples every 30 s over [from, to] seconds, and one event after the last.
const sparse = (from, to) => path => {
  const q = new URL(path, 'http://x').searchParams;
  const start = Date.parse(q.get('until')) - 600_000;
  if (path.startsWith('/v1/replay/positions')) {
    const samples = [];
    for (let s = from; s <= to; s += 30) samples.push({ u: 'crew-01', t: start + s * 1000, x: 300 + s, y: 64, z: -450 });
    return ok({ samples });
  }
  if (path.startsWith('/v1/events')) return ok({ events: [{ id: 1, unit: 'crew-01', at: new Date(start + 595_000).toISOString(), kind: 'died', severity: 'warn' }] });
  return answer(path);
};

test('reduced-motion playback that has ended shows the end, past the last sample', async t => {
  t.after(() => { motion.matches = false; });
  const p = page({ reply: sparse(0, 570) });
  await p.mount();
  const painted = playFrames(p, { speed: 16, frameCount: 5000 });
  assert.equal(frames.length, 0);
  assert.equal(painted.at(-1), 600_000);
  assert.match(one(p.stage, 'rp-clock').textContent, /600s of 600s/);
  assert.match(byClass(p.stage, 'rp-events')[0].textContent, /died/);
  p.ui.unmount();
});

test('arrows during reduced-motion playback step from the clock, not the painted sample', async t => {
  t.after(() => { motion.matches = false; });
  const p = page({ reply: sparse(0, 570) });
  await p.mount();
  const scrub = one(p.stage, 'rp-scrub');
  // 1600 frames is 25.6 s of clock, painted as the sample at 0 s.
  playFrames(p, { speed: 1, frameCount: 1600 });
  p.ui.key({ key: 'ArrowRight', target: {} });
  assert.ok(Math.abs(Number(scrub.value) - 30_600) < 200, scrub.value);
  p.ui.key({ key: 'ArrowLeft', target: {} });
  motion.matches = false;
  // With the setting off, a repaint shows the clock itself.
  listeners.resize();
  assert.ok(Math.abs(Number(scrub.value) - 25_600) < 200, scrub.value);
  p.ui.unmount();
});

test('reduced-motion playback before the first sample never paints ahead of the clock', async t => {
  t.after(() => { motion.matches = false; });
  const p = page({ reply: sparse(90, 570) });
  await p.mount();
  const painted = playFrames(p, { speed: 1, frameCount: 100 });
  assert.ok(painted.every(v => v <= 1700), String(Math.max(...painted)));
  p.ui.unmount();
});

test('a resize repaints the scrubber and the label with the map', async t => {
  t.after(() => { motion.matches = false; });
  const p = page();
  await p.mount();
  playFrames(p, { speed: 1, frameCount: 900 });
  one(p.stage, 'rp-play').click();
  assert.equal(Number(one(p.stage, 'rp-scrub').value), 10_000);
  motion.matches = false;
  draws.length = 0;
  listeners.resize();
  assert.equal(draws.length, 2);
  assert.ok(Number(one(p.stage, 'rp-scrub').value) > 14_000);
  assert.match(one(p.stage, 'rp-clock').textContent, /14s of 600s/);
  p.ui.unmount();
});

test('dragging during reduced-motion playback leaves the position where it was put', async t => {
  t.after(() => { motion.matches = false; });
  const p = page();
  await p.mount();
  playFrames(p, { speed: 1, frameCount: 100 });
  const scrub = one(p.stage, 'rp-scrub');
  scrub.value = '437000';
  scrub.dispatch('input');
  assert.equal(Number(scrub.value), 437_000);
  let now = performance.now();
  frames.shift()(now += 16);
  assert.equal(Number(scrub.value), 437_000, 'the next frame does not fall back to the sample before');
  assert.match(one(p.stage, 'rp-clock').textContent, /437s of 600s/);
  for (let i = 0; i < 300; i++) frames.shift()(now += 16);
  assert.equal(Number(scrub.value), 440_000, 'playback carries on to the next sample');
  scrub.value = '599000';
  scrub.dispatch('input');
  for (let i = 0; i < 300 && frames.length; i++) frames.shift()(now += 16);
  assert.equal(Number(scrub.value), 600_000);
  one(p.stage, 'rp-play').click();
  frames.shift()(now += 16);
  assert.equal(Number(scrub.value), 0, 'Replay starts over, not from where the drag was');
  p.ui.unmount();
});

test('a resize that changes no time redraws the map and leaves the text alone', async () => {
  const p = page();
  await p.mount();
  const scrub = one(p.stage, 'rp-scrub');
  scrub.value = '400000';
  scrub.dispatch('input');
  const rows = () => byClass(p.stage, 'rp-events').flatMap(list => [...list.children]);
  const before = rows();
  draws.length = 0;
  listeners.resize();
  assert.equal(draws.length, 2);
  assert.ok(before.length && rows().every((row, i) => row === before[i]), 'selected text lives in these nodes');
  p.ui.unmount();
});

test('unmounting drops the positions it held', async () => {
  const p = page();
  await p.mount();
  p.ui.unmount();
  assert.equal(p.ui.key({ key: ' ', target: {} }), false);
});

test('the positions the map draws are also listed as text', async () => {
  const p = page();
  await p.mount();
  const scrub = one(p.stage, 'rp-scrub');
  scrub.value = '400000';
  scrub.dispatch('input');
  const where = byClass(p.stage, 'rp-events')[1];
  assert.equal(where.getAttribute('aria-label'), 'Unit positions at this moment');
  assert.match(where.textContent, /crew-\d+: x -?\d+, z -?\d+/);
  p.ui.unmount();
});

test('with several worlds and none picked, replay says so and asks for no positions', async () => {
  const p = page({ extra: { gate: () => 'pick', world: () => '' } });
  await p.mount();
  assert.equal(p.calls.length, 0);
  assert.equal(one(p.stage, 'rp-state').textContent, 'Pick a world to see positions.');
  p.ui.unmount();
});

test('a picked world goes to the server on every read', async () => {
  const p = page({ extra: { gate: () => '', world: () => 'beta' } });
  await p.mount();
  assert.ok(p.calls.length >= 3);
  assert.deepEqual(p.calls.filter(c => !c.includes('world=beta')), []);
  p.ui.unmount();
});

for (const gate of ['wait', 'failed']) {
  test(`with the world list at "${gate}", replay asks for no positions or places`, async () => {
    const p = page({ extra: { gate: () => gate, world: () => '', reloadWorlds() {} } });
    await p.mount();
    assert.deepEqual(p.calls, []);
    p.ui.unmount();
  });
}
