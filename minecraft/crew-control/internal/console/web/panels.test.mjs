import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { closePanel, panelToClose } from './panels.js';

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

test('closing a panel returns focus only when focus was inside it', () => {
  const focus = { count: 0, focus() { this.count++; } };
  let closed = 0;
  const jobs = { el: { hidden: false, contains: target => target === 'inside' }, toggle: focus, close: () => closed++ };
  assert.equal(closePanel({ target: 'inside' }, [jobs], 'inside'), true);
  assert.equal(closed, 1);
  assert.equal(focus.count, 1);
  assert.equal(closePanel({ target: 'outside' }, [jobs], 'outside'), true);
  assert.equal(focus.count, 1);
});

test('a prevented Escape is left for native field popups', () => {
  let closed = 0;
  const jobs = { el: { hidden: false, contains: () => true }, toggle: { focus() {} }, close: () => closed++ };
  assert.equal(closePanel({ target: 'inside', defaultPrevented: true }, [jobs], 'inside', true), false);
  assert.equal(closed, 0);
});

test('Escape that cancels an IME composition leaves the panel open', () => {
  let closed = 0;
  const jobs = { el: { hidden: false, contains: () => true }, toggle: { focus() {} }, close: () => closed++ };
  assert.equal(closePanel({ target: 'inside', isComposing: true }, [jobs], 'inside', true), false);
  assert.equal(closePanel({ target: 'inside', keyCode: 229 }, [jobs], 'inside', true), false);
  assert.equal(closed, 0);
});

test('the console gives Escape to a panel', () => {
  const src = readFileSync(new URL('./console.js', import.meta.url), 'utf8');
  assert.ok(src.indexOf("ev.key === 'Escape' && !ev.ctrlKey && !ev.metaKey && !ev.altKey && closePanel(ev, true)") < src.indexOf('if (isTyping(ev.target)) return;'));
  assert.match(src, /ev\.key === 'Escape' && closePanel\(ev\)/);
  assert.match(src, /if \(jobsOpen\) closePanel\(ev, false, 'jobs'\)/);
  assert.match(src, /if \(squadOpen\) closePanel\(ev, false, 'squads'\)/);
});

test('the Jobs and Squads shortcuts each close their own panel when both are open', () => {
  const src = readFileSync(new URL('./console.js', import.meta.url), 'utf8');
  const wrapper = src.match(/^function closePanel\([\s\S]*?^}/m)[0];
  const closed = [];
  const nodes = { jobs: { hidden: false, contains: () => false }, squad: { hidden: false, contains: () => false } };
  const close = new Function('document', '$', 'closeOpenPanel', 'setJobsOpen', 'setSquadOpen', `${wrapper}; return closePanel;`)(
    { getElementById: () => null, activeElement: 'stage' }, id => nodes[id], closePanel,
    () => closed.push('jobs'), () => closed.push('squads'));
  close({ target: 'stage' }, false, 'jobs');
  close({ target: 'stage' }, false, 'squads');
  assert.deepEqual(closed, ['jobs', 'squads']);
});
