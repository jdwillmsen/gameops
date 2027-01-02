// What the drain controls say and offer for a unit's drain status.

const WHEN = { draining: 'Draining: finishing its task', offboarding: 'Returning its items', failed: 'Drain stuck' };

export const HELD = ['return_incomplete', 'drain_timeout'];

export const CONFIRM = {
  drain: { label: 'Drain this unit?', message: 'It stops taking work, returns everything it carries to the return chest and leaves the world. Undrain works only until the return starts.', confirmLabel: 'Drain' },
  'offboard/abandon-return': { label: 'Abandon the return?', message: 'The unit leaves the world keeping what it could not return. This is recorded against you and cannot be undone.', confirmLabel: 'Abandon' },
};

// What is in a crafting grid does not survive the unit leaving, unlike the rest.
const GRID_LOST = 'The unit leaves the world keeping what it could not return, but what is in a crafting grid is destroyed. This is recorded against you and cannot be undone.';

const UNCHECKED = 'Its crafting grids could not be checked: this build does not report them. Anything left in one is destroyed when it leaves.';
const NO_TABLE = 'Put a crafting table beside the return chest. If the drain is stuck, then press Retry.';

// describe returns the lines to show and the actions to offer.
export function describe(s) {
  if (!s) return { lines: [], actions: [] };
  if (!s.draining) {
    if (s.can_drain && s.grid_unchecked) return { lines: [UNCHECKED], actions: [['drain', 'Drain', { ...CONFIRM.drain, message: `${CONFIRM.drain.message} ${UNCHECKED}` }]] };
    if (s.can_drain) return { lines: [], actions: [['drain', 'Drain']] };
    return { lines: ['This build cannot be drained.'], actions: [] };
  }
  const lines = [];
  const actions = [];
  if (s.ready_to_remove) {
    lines.push('Ready to remove', `It has left the world. Set ${s.unit} to replicas 0 in the world's values, or take it out of the declaration.`);
    if (!s.abandoned_by) actions.push(['unpark', 'Bring back']);
  } else if (s.offboarding && (s.returned || s.abandoned_by)) {
    lines.push(s.state === 'failed' ? WHEN.failed : 'Leaving the world');
  } else {
    lines.push(WHEN[s.state] || 'Draining');
  }
  if (s.waiting && !s.ready_to_remove) lines.push(`Waiting on: ${s.waiting}`);
  // A retry starts the count again, and a count of none is left out of the status.
  if (s.last_return) lines.push(`Last return${s.tries ? ` (${s.tries})` : ''}: ${s.last_return}`);
  if (/no table is near/.test(s.last_return || '')) lines.push(NO_TABLE);
  if (s.grid_unchecked && !s.ready_to_remove) lines.push(UNCHECKED);
  if (s.carried) lines.push(`Still carrying: ${s.carried}`);
  if (s.abandoned_by) lines.push(`Return abandoned by ${s.abandoned_by}; the unit kept ${s.left || 'what was left'}.`);
  if (s.state === 'failed') {
    actions.push(['retry', 'Retry']);
    if (HELD.includes(s.reason_code) && !s.abandoned_by) {
      const grid = /crafting/.test(`${s.carried || ''} ${s.last_return || ''}`);
      actions.push(['offboard/abandon-return', 'Abandon return', grid ? { ...CONFIRM['offboard/abandon-return'], message: GRID_LOST } : undefined]);
    }
  }
  if (!s.offboarding) actions.push(['undrain', 'Undrain']);
  return { lines, actions };
}
