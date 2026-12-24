import test from 'node:test';
import assert from 'node:assert/strict';
import { ringFrame } from './frame-ring.js';

function rig(focused) {
  const win = new EventTarget();
  let on = false;
  ringFrame(win, { classList: { toggle: (_, v) => { on = v; } } }, focused);
  const send = (type, key) => win.dispatchEvent(Object.assign(new Event(type), { key }));
  return { send, ringed: () => on };
}

test('keyboard focus is ringed and leaving drops it', () => {
  const r = rig();
  r.send('focus');
  assert.ok(r.ringed());
  r.send('blur');
  assert.ok(!r.ringed());
});

test('a pointer press is not ringed until the keyboard is used', () => {
  const r = rig();
  r.send('pointerdown');
  r.send('focus');
  assert.ok(!r.ringed());
  r.send('keydown', 'Tab');
  assert.ok(r.ringed());
  r.send('blur');
  r.send('focus');
  assert.ok(r.ringed());
});

test('a frame that already holds the keyboard when it loads is ringed', () => {
  assert.ok(rig(true).ringed());
});
