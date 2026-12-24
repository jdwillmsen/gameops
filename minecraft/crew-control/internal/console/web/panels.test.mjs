import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { panelToClose } from './panels.js';

const panel = (hidden, ...held) => ({ el: { hidden, contains: n => held.includes(n) } });

test('the panel holding the key answers first', () => {
  const jobs = panel(false, 'in-jobs');
  const squads = panel(false, 'in-squads');
  assert.equal(panelToClose([jobs, squads], 'in-jobs'), jobs);
  assert.equal(panelToClose([jobs, squads], 'in-jobs', true), jobs);
});

test('a key pressed elsewhere closes the last open panel, unless only the holder may answer', () => {
  const jobs = panel(false);
  const squads = panel(false);
  assert.equal(panelToClose([jobs, squads], 'stage'), squads);
  assert.equal(panelToClose([jobs, panel(true)], 'stage'), jobs);
  assert.equal(panelToClose([jobs, squads], 'stage', true), null);
});

test('closed panels answer nothing', () => {
  assert.equal(panelToClose([panel(true, 'x'), panel(true)], 'x'), null);
});

test('the console gives Escape to a panel', () => {
  const src = readFileSync(new URL('./console.js', import.meta.url), 'utf8');
  assert.match(src, /ev\.key === 'Escape' && closePanel\(ev, true\)/);
  assert.match(src, /ev\.key === 'Escape' && closePanel\(ev\)/);
});
