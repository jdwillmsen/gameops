// The passkey list on the operator page: what each entry says, and what a
// person is shown before one is removed. No key material reaches the page.
import { h } from './kit/dom.js';
import { openDialog } from './kit/dialog.js';

export const short = name => name.slice(0, 6);

export const when = (iso, locale) => new Date(iso).toLocaleString(locale, { dateStyle: 'medium', timeStyle: 'short' });

export const titleOf = p => `${p.operatorName} \u00b7 ${short(p.name)}`;

export function inviterText(p, all, self) {
  const by = p.invitedBy;
  if (!by) return 'Nobody on record: made from the invites Secret, or before invites were recorded.';
  const known = all.find(o => o.name === by.name);
  if (known) return `${titleOf(known)}${by.name === self ? ' (the one you signed in with)' : ''}`;
  return `A passkey since removed, ${by.operator ? `${by.operator} \u00b7 ` : ''}${short(by.name)}`;
}

export const lastUsedText = (p, locale) => (p.lastUsed ? when(p.lastUsed, locale)
  : 'Never recorded. It has not been used to sign in since it was made.');

// Why the Remove button cannot be used, or '' when it can.
export function held(p, blocked) {
  if (blocked === 'reauth_required') return 'Sign out and in again to remove passkeys.';
  if (blocked === 'history_unreadable') return 'The record of who invited whom is damaged, so nothing can be removed here. See the runbook.';
  if (p.leavesNone) return 'Removing this would leave no passkey that can sign in.';
  return '';
}

function facts(p, all, self) {
  return h('dl', {},
    h('dt', { text: 'Created' }), h('dd', { text: when(p.created) }),
    h('dt', { text: 'Last used' }), h('dd', { text: lastUsedText(p) }),
    h('dt', { text: 'Invited by' }), h('dd', { text: inviterText(p, all, self) }),
    h('dt', { text: 'Name' }), h('dd', { class: 'passkey-name', text: p.name }));
}

export function renderList(passkeys, blocked, onRemove) {
  const self = passkeys.find(p => p.current)?.name;
  return passkeys.map(p => {
    const why = held(p, blocked);
    const extra = (p.removes || []).length - 1;
    return h('li', { class: 'passkey' },
      h('h3', { text: titleOf(p) }),
      p.current && h('p', { class: 'passkey-current', text: 'You are signed in with this one.' }),
      facts(p, passkeys, self),
      h('button', {
        type: 'button', disabled: !!why, 'data-passkey': p.name,
        text: extra > 0 ? `Remove, with ${extra} enrolled from it\u2026` : 'Remove\u2026',
        'aria-label': `Remove ${titleOf(p)}`, on: { click: () => onRemove(p.name) },
      }),
      why && h('p', { class: 'passkey-why', text: why }));
  });
}

// Resolves true only for the confirm button.
export function confirmRemoval(target, passkeys, check) {
  const going = passkeys.filter(p => target.removes.includes(p.name));
  const label = going.length === 1 ? 'Remove this passkey?' : `Remove ${going.length} passkeys?`;
  return new Promise(resolve => {
    let answer = false;
    const cancel = h('button', { type: 'button', text: 'Cancel', on: { click: () => dialog.close() } });
    const ok = h('button', {
      type: 'button', class: 'danger', id: 'remove-confirm',
      text: going.length === 1 ? 'Remove it' : `Remove all ${going.length}`,
      on: { click: () => { answer = true; dialog.close(); } },
    });
    const dialog = openDialog({
      label, class: 'confirm remove',
      content: [
        h('h2', { text: label }),
        h('p', { text: going.length === 1 ? 'This passkey will be removed:' : `${titleOf(target)} and every passkey enrolled from it, directly or through others:` }),
        h('ul', {}, going.map(p => h('li', {},
          h('strong', { text: titleOf(p) }),
          h('span', { text: `Created ${when(p.created)}` }),
          p.current && h('span', { class: 'passkey-current', text: 'You are signed in with this one.' })))),
        h('p', { text: 'Their sessions end now and their unused invites stop working. This cannot be undone.' }),
        going.some(p => p.current) && h('p', { class: 'passkey-warn', text: 'This includes your own. You will be signed out, and will need another passkey or a new invite to get back in.' }),
        check === 'passkey' && h('p', { text: 'You will be asked for your passkey first.' }),
        h('div', { class: 'confirm-actions' }, cancel, ok),
      ],
      focus: cancel,
      onClose: () => resolve(answer),
    });
    dialog.el.addEventListener('keydown', ev => ev.stopPropagation());
  });
}
