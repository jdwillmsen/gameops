import { signinParams } from '/static/state.js';
import { inviteLink, readInviteForm } from '/static/enrol.js';
import { resultIn, sentenceFor, xboxOffered } from '/static/signin-xbox.js';
import { explain } from '/static/signin-messages.js';
import { appearanceOperator } from '/static/kit/theme.js';
import { confirmRemoval, renderList } from '/static/passkeys.js';

// The invite is a credential: it leaves the address bar and history before
// anything else runs.
const prefill = signinParams(location.hash);
const xboxResult = resultIn(location.search);
history.replaceState(null, '', location.pathname);

const $ = id => document.getElementById(id);
const say = (text, next = '') => { $('msg').textContent = text; $('next').textContent = next; };

const enc = bytes => {
  let s = '';
  for (const b of new Uint8Array(bytes)) s += String.fromCharCode(b);
  return btoa(s).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '');
};
const dec = s => {
  const p = s.replaceAll('-', '+').replaceAll('_', '/');
  return Uint8Array.from(atob(p + '='.repeat((4 - (p.length % 4)) % 4)), c => c.charCodeAt(0)).buffer;
};

async function post(path, body) {
  let res;
  try {
    res = await fetch(path, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Crew-Request': '1' },
      body: JSON.stringify(body ?? {}),
    });
  } catch (err) {
    err.network = true;
    throw err;
  }
  let data = null;
  try { data = await res.json(); } catch { /* an error page has no body worth showing */ }
  if (!res.ok) throw Object.assign(new Error(`refused ${res.status}`), { refused: true, status: res.status, code: data && data.error });
  return data;
}

// Tags a failure with the step it came from, so the server log can say
// which step of the ceremony the browser gave up at.
async function staged(stage, call) {
  try {
    return await call();
  } catch (err) {
    err.stage = stage;
    throw err;
  }
}

// The server can see a refusal it sent, but not a browser that refused the
// passkey prompt or a request that never arrived. Only a stage and an error
// name leave the page, never a message, id or response.
function report(kind, err) {
  const error = err.refused ? 'refused' : err.network ? 'network' : err instanceof DOMException ? err.name : 'other';
  post('/auth/report', { kind, stage: err.stage || 'finish', error }).catch(() => {});
}

function creationOptions(pk) {
  return {
    ...pk,
    challenge: dec(pk.challenge),
    user: { ...pk.user, id: dec(pk.user.id) },
    excludeCredentials: (pk.excludeCredentials || []).map(c => ({ ...c, id: dec(c.id) })),
  };
}

function requestOptions(pk) {
  return {
    ...pk,
    challenge: dec(pk.challenge),
    allowCredentials: (pk.allowCredentials || []).map(c => ({ ...c, id: dec(c.id) })),
  };
}

// A signed-out answer that arrives after this is out of date.
let signedIn = false;

async function guarded(button, kind, work) {
  if (button.disabled) return;
  button.disabled = true;
  say('');
  // Read now: the field can be edited while the passkey prompt is open.
  const operator = $('operator').value;
  try {
    await work();
    signedIn = true;
    await takeAppearance();
    location.assign('/');
  } catch (err) {
    const m = explain(err, kind, operator);
    say(m.text, m.next);
    report(kind, err);
    button.disabled = false;
  }
}

// The console paints before it knows who is signed in, so the account's theme
// is put in this browser first. Sign-in does not wait long for it.
function takeAppearance() {
  const take = async () => {
    const res = await fetch('/auth/me');
    if (res.ok) await appearanceOperator((await res.json()).operator.id);
  };
  return Promise.race([take().catch(() => {}), new Promise(done => setTimeout(done, 2000))]);
}

async function register({ operator, invite }) {
  const { publicKey } = await staged('begin', () => post('/auth/register/options', { invite, operator }));
  const cred = await staged('credential', () => navigator.credentials.create({ publicKey: creationOptions(publicKey) }));
  const r = cred.response;
  await staged('finish', () => post('/auth/register/finish', {
    id: cred.id,
    rawId: enc(cred.rawId),
    type: cred.type,
    response: { attestationObject: enc(r.attestationObject), clientDataJSON: enc(r.clientDataJSON) },
  }));
}

function assertionOf(cred) {
  const r = cred.response;
  return {
    id: cred.id,
    rawId: enc(cred.rawId),
    type: cred.type,
    response: {
      authenticatorData: enc(r.authenticatorData),
      clientDataJSON: enc(r.clientDataJSON),
      signature: enc(r.signature),
      userHandle: r.userHandle ? enc(r.userHandle) : '',
    },
  };
}

async function login() {
  const { publicKey } = await staged('begin', () => post('/auth/login/options'));
  const cred = await staged('credential', () => navigator.credentials.get({ publicKey: requestOptions(publicKey) }));
  await staged('finish', () => post('/auth/login/finish', assertionOf(cred)));
}

if (!window.PublicKeyCredential) {
  say('This browser does not support passkeys.');
  $('login').disabled = true;
  $('register').disabled = true;
} else {
  $('login').addEventListener('click', () => guarded($('login'), 'login', login));
}
$('invite-form').addEventListener('submit', event => {
  event.preventDefault();
  const form = readInviteForm($('operator').value, $('invite').value);
  if (form.error) {
    say(form.error);
    return;
  }
  guarded($('register'), 'register', () => register(form));
});
// Shipped disabled so a submit before this handler exists cannot fall back to a GET that puts the invite in the URL.
if (window.PublicKeyCredential) $('register').disabled = false;
if (prefill.invite || prefill.operator) {
  $('operator').value = prefill.operator;
  $('invite').value = prefill.invite;
  $('enrol').open = true;
  $('intro').textContent = prefill.operator ? `Create a passkey for ${prefill.operator}.` : 'Enter your invite to create a passkey.';
}

// A refused Xbox sign-in comes back here with a word; the address was
// cleaned above so a reload does not show the sentence again.
if (xboxResult !== null) say(sentenceFor(xboxResult));
xboxOffered(async path => (await fetch(path, { cache: 'no-store' })).json()).then(on => { $('login-xbox').hidden = !on || !$('signout').hidden; });

// The page says who the viewer is before asking them to sign in, so someone
// already signed in is not sent round the ceremony again.
async function showSession() {
  let res;
  try { res = await fetch('/auth/me'); } catch { return; }
  if (!res.ok) {
    // Said, so that a theme picked while signed out is not later saved over the account's.
    if (!signedIn) appearanceOperator(null);
    return;
  }
  const { operator: op } = await res.json();
  appearanceOperator(op.id);
  $('who').textContent = `Signed in as ${op.name || op.id}.`;
  $('who').hidden = false;
  $('intro').textContent = 'You can command the units from the console.';
  $('login').hidden = true;
  $('login-xbox').hidden = true;
  $('enrol').hidden = true;
  $('invite-help').hidden = true;
  $('signout').hidden = false;
  offerInvites(op.id);
  await showPasskeys();
}

async function readPasskeys() {
  const res = await fetch('/auth/passkeys', { cache: 'no-store' });
  let data = null;
  try { data = await res.json(); } catch { /* an error page has no body worth showing */ }
  if (!res.ok) throw Object.assign(new Error(`refused ${res.status}`), { refused: true, status: res.status, code: data && data.error });
  return data;
}

const tell = text => { $('passkey-msg').textContent = text; };

async function showPasskeys() {
  let data;
  try {
    data = await readPasskeys();
  } catch {
    $('passkeys').hidden = false;
    tell('The passkeys could not be listed. Reload to try again.');
    return null;
  }
  $('passkeys').hidden = false;
  $('passkey-list').replaceChildren(...renderList(data.passkeys, data.blocked, removePasskey));
  return data;
}

let removing = false;

// The list is read again first, so what is confirmed is what is there now.
async function removePasskey(name) {
  if (removing) return;
  removing = true;
  tell('');
  try {
    const data = await showPasskeys();
    if (!data) return;
    const target = data.passkeys.find(p => p.name === name);
    if (!target) {
      tell('That passkey has already been removed.');
      return;
    }
    if (data.blocked || target.leavesNone) return;
    if (!await confirmRemoval(target, data.passkeys, data.check)) return;
    await remove(target, data.check);
  } finally {
    removing = false;
  }
}

async function remove(target, check) {
  let sent = false;
  try {
    const { publicKey } = await post('/auth/passkeys/remove/options', { passkey: target.name, expect: target.removes });
    let proof = {};
    if (check === 'passkey') {
      const cred = await navigator.credentials.get({ publicKey: requestOptions(publicKey) });
      proof = assertionOf(cred);
    }
    sent = true;
    const done = await post('/auth/passkeys/remove', proof);
    if (done.signedOut) {
      location.reload();
      return;
    }
    await showPasskeys();
    tell(done.removed.length === 1 ? 'Removed 1 passkey.' : `Removed ${done.removed.length} passkeys.`);
    offerInvites(me);
  } catch (err) {
    const m = explain(err, 'remove');
    await showPasskeys();
    // A lost answer to the last request says nothing about what it did.
    tell(sent && err.network ? `${m.text} Check the list to see whether it was removed.` : `${m.text} ${m.next}`);
  }
}

let me = '';

async function offerInvites(id) {
  me = id;
  let data;
  try {
    const res = await fetch('/auth/invites', { cache: 'no-store' });
    if (!res.ok) return;
    data = await res.json();
  } catch { return; }
  $('invite-for').replaceChildren(...data.operators.map(o => new Option(o.id === me ? 'Another device of mine' : o.name || o.id, o.id)));
  $('invite-make').hidden = false;
  if (data.blocked) {
    const m = explain({ refused: true, code: data.blocked }, 'invite');
    $('invite-msg').textContent = `${m.text} ${m.next}`;
    $('invite-create').disabled = true;
  }
}

$('invite-new').addEventListener('submit', async event => {
  event.preventDefault();
  $('invite-create').disabled = true;
  $('invite-msg').textContent = '';
  $('invite-made').hidden = true;
  try {
    const made = await post('/auth/invites', { operator: $('invite-for').value });
    $('invite-link').value = inviteLink(location.origin, made.operator, made.invite);
    $('invite-made').hidden = false;
  } catch (err) {
    const m = explain(err, 'invite');
    $('invite-msg').textContent = `${m.text} ${m.next}`;
  }
  $('invite-create').disabled = false;
});
$('invite-copy').addEventListener('click', async () => {
  try {
    await navigator.clipboard.writeText($('invite-link').value);
    $('invite-msg').textContent = 'Copied.';
  } catch {
    $('invite-link').select();
    $('invite-msg').textContent = 'Copy the selected link by hand.';
  }
});
$('signout').addEventListener('click', async () => {
  $('signout').disabled = true;
  try {
    const res = await fetch('/auth/logout', { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Crew-Request': '1' }, body: '{}' });
    if (!res.ok) throw new Error('refused');
    location.reload();
  } catch {
    say('Sign out failed.', 'Try again; the session stays open until it works.');
    $('signout').disabled = false;
  }
});
showSession();
