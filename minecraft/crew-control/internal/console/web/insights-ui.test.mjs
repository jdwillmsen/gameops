import test from 'node:test';
import assert from 'node:assert/strict';
import { installDom, settle, all, byClass } from './graph/fake-dom.mjs';

const dom = installDom();
const { doc } = dom;
const ticks = [];
globalThis.setInterval = fn => ticks.push(fn);
globalThis.clearInterval = () => {};
doc.visibilityState = 'visible';

let insights = [];
let explanation = {};
let asked = 0;
let hold = null;
const paths = [];
globalThis.fetch = async path => {
  paths.push(path);
  const why = path.includes('/explain');
  if (why) asked++;
  if (why && hold) await hold;
  const body = why ? explanation : path.includes('insights') ? { insights } : null;
  return { ok: body !== null, json: async () => body };
};

const { createInsightStrip } = await import('./insights-ui.js');
const { renderWhy } = await import('./why.js');

const insight = (since, over = {}) => ({ id: 1, unit: 'crew-01', rule: 'R1', severity: 'warn', state: 'firing', first_seen: since, detail: 'x', ...over });
const answer = sentence => ({ total: 1, findings: [{ rule: 'r', sentence, chain: [], count: 1 }], unexplained: { count: 0 } });
const text = root => byClass(root, 'why-text').map(n => n.textContent);
const tick = async () => { ticks.at(-1)(); await settle(); await settle(); };
const ask = root => all(root, n => n.tag === 'button' && n.textContent === 'Why')[0].click();

async function boot() {
  insights = [insight('2026-01-01T00:00:00Z')];
  const strip = createInsightStrip();
  doc.body.replaceChildren(strip.el);
  strip.start();
  await settle();
  await settle();
  return strip.el;
}

test('an open explanation stays open across a refresh of the same insight', async () => {
  const root = await boot();
  explanation = answer('first');
  ask(root);
  await settle();
  await tick();
  assert.deepEqual(text(root), ['first (once)']);
});

test('an id the server reuses after a restart does not show the old explanation', async () => {
  const root = await boot();
  explanation = answer('first');
  ask(root);
  await settle();
  insights = [insight('2026-02-02T00:00:00Z', { unit: 'crew-02' })];
  await tick();
  assert.deepEqual(text(root), []);
});

test('an insight that leaves the list is forgotten', async () => {
  const root = await boot();
  explanation = answer('first');
  ask(root);
  await settle();
  insights = [];
  await tick();
  insights = [insight('2026-01-01T00:00:00Z')];
  await tick();
  assert.deepEqual(text(root), []);
});

test('closing before the answer arrives keeps it closed', async () => {
  const root = await boot();
  let release;
  hold = new Promise(r => { release = r; });
  explanation = answer('late');
  ask(root);
  ask(root);
  hold = null;
  release();
  await settle();
  await settle();
  await tick();
  assert.deepEqual(text(root), []);
});

test('the explanation is one list, and says when newer events were left out', () => {
  const box = renderWhy({ total: 3, truncated: true, findings: [{ rule: 'r', sentence: 's', chain: [], count: 2 }], unexplained: { count: 1, sentence: 'u', failures: [] } });
  assert.equal(all(box, n => n.tag === 'ul').length, 1);
  assert.equal(all(box, n => n.tag === 'li').length, 2);
  assert.match(box.textContent, /older history is left out/);
  assert.doesNotMatch(renderWhy(answer('s')).textContent, /older history/);
});

test('the strip reads capacity and insights for the picked world', async () => {
  let world = 'beta';
  paths.length = 0;
  const strip = createInsightStrip(() => world);
  strip.start();
  await settle();
  await settle();
  assert.deepEqual(paths.slice(0, 2), ['/v1/capacity?window=1h&world=beta', '/v1/insights?world=beta']);
  world = '';
  paths.length = 0;
  await tick();
  assert.deepEqual(paths.slice(0, 2), ['/v1/capacity?window=1h', '/v1/insights']);
  strip.stop();
});
