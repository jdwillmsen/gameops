import test from 'node:test';
import assert from 'node:assert/strict';
import { describe } from './offboard.js';

const actions = s => describe(s).actions.map(a => a[0]);
const draining = over => ({ unit: 'miner-1', draining: true, state: 'draining', ...over });

test('a unit in service offers a drain only if its build takes one', () => {
  assert.deepEqual(actions({ draining: false, can_drain: true }), ['drain']);
  assert.deepEqual(actions({ draining: false }), []);
});

test('a drain can be undone only before the return starts', () => {
  assert.deepEqual(actions(draining()), ['undrain']);
  assert.deepEqual(actions(draining({ state: 'offboarding', offboarding: true })), []);
});

test('a stuck drain says why and offers a way out', () => {
  const s = draining({ state: 'failed', offboarding: true, reason_code: 'return_incomplete', tries: 2, last_return: 'return incomplete: chest is full', waiting: 'x' });
  assert.ok(describe(s).lines.includes('Last return (2): return incomplete: chest is full'));
  assert.ok(describe(s).lines.includes('Waiting on: x'));
  assert.deepEqual(actions(s), ['retry', 'offboard/abandon-return']);
});

test('a retried return shows what the last one said without a count', () => {
  const s = draining({ state: 'offboarding', offboarding: true, last_return: 'return incomplete: no path' });
  assert.ok(describe(s).lines.includes('Last return: return incomplete: no path'));
});

test('abandoning says a crafting grid is destroyed when one is known to hold something', () => {
  const stuck = over => draining({ state: 'failed', offboarding: true, reason_code: 'return_incomplete', ...over });
  const confirm = s => describe(s).actions.find(a => a[0] === 'offboard/abandon-return')[2];
  assert.match(confirm(stuck({ carried: 'items in a crafting grid' })).message, /destroyed/);
  assert.match(confirm(stuck({ last_return: 'items are left in a crafting table\'s grid' })).message, /destroyed/);
  assert.equal(confirm(stuck({ carried: '5 cobblestone' })), undefined);
});

test('a parked unit reads ready to remove with the change to make', () => {
  const { lines, actions: a } = describe(draining({ state: 'offboarding', offboarding: true, returned: true, ready_to_remove: true }));
  assert.equal(lines[0], 'Ready to remove');
  assert.match(lines[1], /miner-1 to replicas 0/);
  assert.deepEqual(a, [['unpark', 'Bring back']]);
});

test('a parked unit whose return was given up on is not brought back', () => {
  const { actions: a } = describe(draining({ state: 'offboarding', offboarding: true, abandoned_by: 'op', ready_to_remove: true }));
  assert.deepEqual(a, []);
});

test('a unit that does not report its grids can be drained, with a warning first', () => {
  const s = { unit: 'crew-01', can_drain: true, grid_unchecked: true };
  const { lines, actions: a } = describe(s);
  assert.match(lines.join(' '), /crafting grids could not be checked/);
  assert.equal(a[0][0], 'drain');
  assert.match(a[0][2].message, /crafting grids could not be checked/);
  assert.match(describe(draining({ state: 'offboarding', offboarding: true, grid_unchecked: true })).lines.join(' '), /could not be checked/);
  assert.equal(describe({ unit: 'crew-01', can_drain: true }).lines.length, 0);
});

test('a return with no table near says what to do', () => {
  const why = "return incomplete: items are left in a crafting table's grid and no table is near to take them back";
  const s = draining({ state: 'failed', reason_code: 'return_incomplete', offboarding: true, tries: 2, last_return: why });
  assert.match(describe(s).lines.join(' '), /Put a crafting table beside the return chest/);
});
