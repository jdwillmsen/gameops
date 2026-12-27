// What the sign-in page tells a person for each way a sign-in can fail, and
// what to do next. Kept apart from the page so every code has a test.

const BY_CODE = {
  invite_refused: ['That invite is not valid or was already used.', 'Ask the owner for a new invite.'],
  invite_used: ['That invite was already used.', 'Ask the owner for a new invite.'],
  passkey_limit: ['This operator already has the maximum number of passkeys.', 'Sign in with one you already have, or ask the owner to remove one.'],
  slow_down: ['Too many attempts.', 'Wait a minute and try again.'],
  login_refused: ['That passkey was not recognised.', 'Try another passkey, or ask the owner for an invite to create one on this device.'],
  ceremony_expired: ['That took too long.', 'Try again.'],
  passkey_refused: ['The server did not accept that passkey.', 'Try again; if it keeps happening, ask the owner.'],
  bad_body: ['The sign-in request was malformed.', 'Reload the page and try again.'],
  bad_request: ['The sign-in request was refused.', 'Reload the page and try again.'],
  json_required: ['The sign-in request was refused.', 'Reload the page and try again.'],
  reauth_required: ['You signed in too long ago to make an invite.', 'Sign out, sign in with your passkey, and make it within ten minutes.'],
  passkey_required: ['Invites need a passkey sign-in.', 'Sign out, then sign in with your passkey.'],
  invite_forbidden: ['You cannot make an invite for that operator.', 'They can already sign in; ask the owner about recovery.'],
  signed_out: ['You are signed out.', 'Sign in and try again.'],
  unknown_passkey: ['That passkey has already been removed.', 'Check the list.'],
  list_changed: ['Nothing was removed: the list changed while you were looking.', 'Check what would go now, then remove it again.'],
  last_passkey: ['Nothing was removed: that would leave no passkey that can sign in.', 'Add another passkey first.'],
  history_unreadable: ['Nothing was removed: the record of who invited whom is damaged.', 'Follow the runbook.'],
  internal: ['The server hit an error.', 'Try again in a moment; if it keeps happening, tell the owner.'],
};

const BY_STATUS = {
  404: ['Sign-in is not turned on for this console.', 'Ask the owner.'],
  429: BY_CODE.slow_down,
  502: ['The console could not be reached.', 'Try again in a moment.'],
  503: ['The console could not be reached.', 'Try again in a moment.'],
  504: ['The console could not be reached.', 'Try again in a moment.'],
};

// A WebAuthn call rejects with a DOMException whose name is all the page
// can trust; its text is the browser's and differs by vendor.
const BY_DOM = {
  login: {
    NotAllowedError: ['No passkey was used.', 'The prompt was cancelled, timed out, or this device has no passkey for this console. Try again, or ask the owner for an invite to create one.'],
    SecurityError: ['This browser would not use a passkey for this address.', 'Open the console at its usual address and try again.'],
    NotSupportedError: ['This browser or device cannot use passkeys.', 'Try another browser or device.'],
    AbortError: ['The passkey prompt was interrupted.', 'Try again.'],
  },
  remove: {
    NotAllowedError: ['Nothing was removed: the passkey prompt was cancelled or timed out.', 'Use the passkey you signed in with.'],
    SecurityError: ['Nothing was removed: this browser would not use a passkey for this address.', 'Open the console at its usual address.'],
    AbortError: ['Nothing was removed: the passkey prompt was interrupted.', 'Try again.'],
  },
  register: {
    NotAllowedError: ['The passkey was not created.', 'The prompt was cancelled or timed out. Try again.'],
    InvalidStateError: ['This device already has a passkey for this console.', 'Sign in with it instead.'],
    SecurityError: ['This browser would not create a passkey for this address.', 'Open the invite link at the console\'s usual address.'],
    NotSupportedError: ['This browser or device cannot create this kind of passkey.', 'Try another browser or device.'],
    AbortError: ['The passkey prompt was interrupted.', 'Try again.'],
  },
};

// A removal shares these codes with sign-in but not what to do about them.
const BY_REMOVE = {
  reauth_required: ['Nothing was removed: you signed in too long ago.', 'Sign out, sign in again, and remove it within ten minutes.'],
  passkey_refused: ['Nothing was removed: the server did not accept that passkey.', 'Use the passkey you signed in with.'],
  ceremony_expired: ['Nothing was removed: that took too long.', 'Try again.'],
  slow_down: ['Nothing was removed: too many attempts.', 'Wait a minute and try again.'],
  internal: ['Nothing was removed: the server hit an error.', 'Try again in a moment.'],
};

const FALLBACK = ['Sign-in failed.', 'Try again; if it keeps happening, tell the owner.'];

// The owner is who "ask the owner" sends everyone else to, so those two dead
// ends name where a new code comes from instead. It follows only what was typed
// into the page, never what the server knows about operators.
const NEW_CODE = 'see "Lost passkey" in docs/runbooks/crew-console-passkeys.md.';

function forOwner(err, kind) {
  if (kind === 'login' && err?.name === 'NotAllowedError') {
    return ['No passkey was used.', `The prompt was cancelled, timed out, or this device has no passkey for this console. Try again, or get a new code: ${NEW_CODE}`];
  }
  if (err?.refused && err.code === 'invite_used') return [BY_CODE.invite_used[0], `For a new code, ${NEW_CODE}`];
  return null;
}

// err is whatever the page caught: a refusal carries `status` and `code`, a
// request that never answered `network`, a browser rejection a `name`.
export function explain(err, kind, operator = '') {
  let pair = operator.trim().toLowerCase() === 'owner' ? forOwner(err, kind) : null;
  if (pair) return { text: pair[0], next: pair[1] };
  if (err && err.network) pair = ['The console could not be reached.', 'Check your connection and try again.'];
  else if (err && err.refused) pair = (kind === 'remove' && BY_REMOVE[err.code]) || BY_CODE[err.code] || BY_STATUS[err.status] || FALLBACK;
  else if (err && err.name) pair = (BY_DOM[kind] || {})[err.name] || FALLBACK;
  else pair = FALLBACK;
  return { text: pair[0], next: pair[1] };
}

export const CODES = Object.keys(BY_CODE);
