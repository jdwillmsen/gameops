import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { positionsGate, PICK, selectorShown, needsWorld, withWorld, worldName, validWorld, LIFE_STATES, lifeWord, lifeShape, outOfService, reasonWord, factText, sessionsOf, createLife, unitVisible } from './world.js';

const two = [{ id: 'alpha', name: 'Alpha' }, { id: 'beta', name: 'Beta' }];

test('the selector exists only once there are two worlds', () => {
  assert.equal(selectorShown([]), false);
  assert.equal(selectorShown(two.slice(0, 1)), false);
  assert.equal(selectorShown(two), true);
});

test('positions need one world when there are several', () => {
  assert.equal(needsWorld(two, ''), true);
  assert.equal(needsWorld(two, 'beta'), false);
  assert.equal(needsWorld(two.slice(0, 1), ''), false);
  assert.equal(PICK, 'Pick a world to see positions.');
});

test('world= is added to a path only when a world is picked', () => {
  assert.equal(withWorld('/v1/places', ''), '/v1/places');
  assert.equal(withWorld('/v1/places', 'beta'), '/v1/places?world=beta');
  assert.equal(withWorld('/v1/events?a=1', 'beta'), '/v1/events?a=1&world=beta');
  assert.equal(validWorld('beta'), true);
  assert.equal(validWorld('../x'), false);
});

test('world and lifecycle names come from closed lists', () => {
  assert.equal(worldName(two, 'beta'), 'Beta');
  assert.equal(worldName(two, '<b>'), 'Unknown world');
  assert.equal(lifeWord('kitting'), 'Kitting');
  assert.equal(lifeWord('<script>'), 'Unknown');
  assert.equal(lifeWord(''), '-');
  assert.equal(reasonWord('heartbeat_lost'), 'heartbeat lost');
  assert.equal(reasonWord('drop table'), 'other reason');
  assert.equal(reasonWord(''), '');
  assert.equal(factText('1.26.60'), '1.26.60');
  assert.equal(factText('a b<'), 'unknown');
  assert.equal(factText(undefined), 'unknown');
});

test('every state has its own word and its own shape', () => {
  assert.equal(new Set(LIFE_STATES.map(lifeWord)).size, LIFE_STATES.length);
  assert.equal(new Set(LIFE_STATES.map(lifeShape)).size, LIFE_STATES.length);
});

test('only a known state that takes no work is out of service', () => {
  assert.deepEqual(LIFE_STATES.filter(s => !outOfService(s)), ['ready', 'working']);
  assert.equal(outOfService(''), false);
  assert.equal(outOfService('nonsense'), false);
});

test('sessions are listed once each, newest first', () => {
  const t = [{ at: '3', session_id: 'b' }, { at: '2', session_id: 'b' }, { at: '1', session_id: 'a' }, { at: '0' }];
  assert.deepEqual(sessionsOf(t), [{ id: 'b', at: '2' }, { id: 'a', at: '1' }]);
});

test('createLife keeps what is known when a read fails', async () => {
  let answer = { ok: true, data: [{ id: 'crew-01', state: 'ready', world: 'alpha' }] };
  const asked = [];
  const life = createLife(async (m, p) => { asked.push(p); return answer; });
  await life.load('');
  answer = { ok: false, status: 503 };
  await life.load('alpha');
  assert.equal(life.of('crew-01').state, 'ready');
  assert.deepEqual(asked, ['/v1/units?include_retired=true', '/v1/units?include_retired=true&world=alpha']);
});

test('a unit whose world is not in the list this session was given is hidden', () => {
  assert.equal(unitVisible({ world: 'secret' }, [{ id: 'alpha', name: 'Alpha' }]), false);
  assert.equal(unitVisible({ world: 'alpha' }, [{ id: 'alpha', name: 'Alpha' }]), true);
  assert.equal(unitVisible({ id: 'crew-01' }, [{ id: 'alpha', name: 'Alpha' }]), true);
  assert.match(readFileSync(new URL('./console.js', import.meta.url), 'utf8'), /unitVisible\(/);
});

test('positions are read only once the world list is known', () => {
  assert.equal(positionsGate('loading', [], ''), 'wait');
  assert.equal(positionsGate('failed', [], ''), 'failed');
  assert.equal(positionsGate('ready', two, ''), 'pick');
  assert.equal(positionsGate('ready', two.slice(0, 1), ''), '');
  // A named world is narrowed by the server whatever the list says.
  assert.equal(positionsGate('loading', [], 'beta'), '');
});

test('every reason the server writes has words', () => {
  const go = ['state.go', 'drain.go'].map(f => readFileSync(new URL(`../../lifecycle/${f}`, import.meta.url), 'utf8')).join('');
  const codes = [...go.matchAll(/^\s*Reason\w+\s*=\s*"([a-z_]+)"/gm)].map(m => m[1]);
  assert.ok(codes.length > 10);
  assert.deepEqual(codes.filter(c => reasonWord(c) === 'other reason'), []);
});

test('createLife lists the retired units, and nothing until it has read them', async () => {
  let answer = { ok: false, status: 503 };
  const life = createLife(async () => answer);
  await life.load('');
  assert.equal(life.retired(), null);
  answer = { ok: true, data: [{ id: 'crew-01', state: 'ready' }, { id: 'crew-02', state: 'retired' }] };
  await life.load('');
  assert.deepEqual(life.retired().map(u => u.id), ['crew-02']);
  life.clear();
  assert.equal(life.retired(), null);
});

test('createLife is settled by any answer, and unsettled again by a clear', async () => {
  const pending = [];
  const life = createLife(() => new Promise(r => pending.push(r)));
  const slow = life.load('');
  const next = life.load('');
  assert.equal(life.settled(), false);
  // The older of two reads in flight still counts when it answers first.
  pending[0]({ ok: false, status: 503 });
  await slow;
  assert.equal(life.settled(), true);
  pending[1]({ ok: true, data: [] });
  await next;
  life.clear();
  assert.equal(life.settled(), false);
  const before = life.load('');
  life.clear();
  pending[2]({ ok: true, data: [{ id: 'crew-01' }] });
  assert.equal(await before, false);
  assert.equal(life.of('crew-01'), null);
  assert.equal(life.settled(), false);
});

test('an older lifecycle answer does not replace a newer one that already landed', async () => {
  const pending = [];
  const life = createLife(() => new Promise(r => pending.push(r)));
  const first = life.load('');
  const second = life.load('');
  pending[1]({ ok: true, data: [{ id: 'crew-02', state: 'ready' }] });
  await second;
  pending[0]({ ok: true, data: [{ id: 'crew-01', state: 'failed' }] });
  assert.equal(await first, false);
  assert.equal(life.of('crew-02').state, 'ready');
  assert.equal(life.of('crew-01'), null);
});
