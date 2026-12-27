import test from 'node:test';
import assert from 'node:assert/strict';
import { explain, CODES } from './signin-messages.js';

test('every server error code has a message and a next step', () => {
  for (const code of CODES) {
    const m = explain({ refused: true, status: 400, code }, 'login');
    assert.ok(m.text && m.next, code);
  }
});

test('a refused login points at recovery, never at a generic status', () => {
  const m = explain({ refused: true, status: 401, code: 'login_refused' }, 'login');
  assert.match(m.next, /invite/);
});

test('an unknown code falls back to the status, then to a generic message', () => {
  assert.match(explain({ refused: true, status: 404 }, 'login').text, /not turned on/);
  assert.match(explain({ refused: true, status: 429 }, 'login').next, /minute/);
  assert.equal(explain({ refused: true, status: 418, code: 'x' }, 'login').text, 'Sign-in failed.');
});

test('a browser rejection is explained by its name and the kind of ceremony', () => {
  const dom = name => ({ name });
  assert.match(explain(dom('NotAllowedError'), 'login').next, /no passkey for this console/);
  assert.match(explain(dom('NotAllowedError'), 'register').text, /not created/);
  assert.match(explain(dom('InvalidStateError'), 'register').text, /already has a passkey/);
  assert.match(explain(dom('SecurityError'), 'login').text, /address/);
  assert.equal(explain(dom('WeirdError'), 'login').text, 'Sign-in failed.');
});

test('an unreachable server is a connection problem', () => {
  assert.match(explain({ network: true }, 'login').next, /connection/);
});

const HELP = /"Lost passkey" in docs\/runbooks\/crew-console-passkeys\.md/;
const cancelled = { name: 'NotAllowedError' };
const used = { refused: true, status: 403, code: 'invite_used' };

test('the owner is told where a new code comes from', () => {
  assert.match(explain(cancelled, 'login', 'owner').next, HELP);
  assert.match(explain(cancelled, 'login', ' Owner ').next, HELP);
  assert.match(explain(used, 'register', 'owner').next, HELP);
  assert.equal(explain(cancelled, 'login', 'owner').text, 'No passkey was used.');
});

test('everyone else reads what they read before', () => {
  for (const operator of ['alex', 'owner2', '', undefined]) {
    assert.match(explain(cancelled, 'login', operator).next, /ask the owner/, operator);
    assert.equal(explain(used, 'register', operator).next, 'Ask the owner for a new invite.', operator);
  }
});

test('only those two failures differ for the owner', () => {
  for (const [err, kind] of [
    [{ refused: true, status: 403, code: 'invite_refused' }, 'register'],
    [{ refused: true, status: 401, code: 'login_refused' }, 'login'],
    [{ refused: true, status: 429, code: 'slow_down' }, 'register'],
    [{ network: true }, 'login'],
    [{ name: 'SecurityError' }, 'login'],
    [cancelled, 'register'],
    [cancelled, 'remove'],
  ]) assert.deepEqual(explain(err, kind, 'owner'), explain(err, kind), `${kind} ${err.code ?? err.name}`);
});
