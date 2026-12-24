import test from 'node:test';
import assert from 'node:assert/strict';
import { held, inviterText, lastUsedText } from './passkeys.js';
import { explain } from './signin-messages.js';

const owner = { name: 'aaaaaaaaaa', operatorName: 'Owner' };

test('an inviter is named, whether it is still held, removed or unknown', () => {
  const by = name => ({ invitedBy: { name, operator: 'josh' } });
  assert.equal(inviterText(by(owner.name), [owner]), 'Owner \u00b7 aaaaaa');
  assert.match(inviterText(by(owner.name), [owner], owner.name), /signed in with/);
  assert.match(inviterText(by('bbbbbbbbbb'), [owner]), /since removed, josh \u00b7 bbbbbb/);
  assert.match(inviterText({ invitedBy: null }, [owner]), /Nobody on record/);
});

test('a use that was never recorded is said to be so', () => {
  assert.match(lastUsedText({ lastUsed: null }), /^Never recorded/);
  assert.match(lastUsedText({ lastUsed: '2026-12-01T10:00:00Z' }, 'en-GB'), /2026/);
});

test('a passkey that cannot be removed says why', () => {
  assert.equal(held({ leavesNone: false }, ''), '');
  assert.match(held({ leavesNone: true }, ''), /no passkey/);
  assert.match(held({}, 'reauth_required'), /in again/);
  assert.match(held({}, 'history_unreadable'), /runbook/);
});

test('a refused removal says that nothing was removed', () => {
  for (const code of ['reauth_required', 'passkey_refused', 'ceremony_expired', 'slow_down', 'internal', 'list_changed', 'last_passkey', 'history_unreadable']) {
    assert.match(explain({ refused: true, status: 400, code }, 'remove').text, /^Nothing was removed/, code);
  }
  assert.match(explain({ name: 'NotAllowedError' }, 'remove').text, /^Nothing was removed/);
});
