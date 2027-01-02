// Worlds and lifecycle states as the console words them. Pure, so node tests
// run it; world-ui.js holds the DOM.
import { WORLD_RE } from './world-compare.js';

export const PICK = 'Pick a world to see positions.';

export const validWorld = w => WORLD_RE.test(w || '');
export const selectorShown = worlds => worlds.length > 1;
export const needsWorld = (worlds, world) => selectorShown(worlds) && !world;
// Whether a view that draws coordinates may read them yet. Until the world
// list is known, a read with no world could mix two of them.
export function positionsGate(status, worlds, world) {
  if (world) return '';
  if (status === 'loading') return 'wait';
  if (status === 'failed') return 'failed';
  return needsWorld(worlds, world) ? 'pick' : '';
}

export const withWorld = (path, world) => (world ? `${path}${path.includes('?') ? '&' : '?'}world=${encodeURIComponent(world)}` : path);
export const worldName = (worlds, id) => worlds.find(w => w.id === id)?.name || 'Unknown world';
// The server already leaves out worlds this session may not see; a unit still
// held from the last session is judged the same way once that list is known.
export const unitVisible = (unit, worlds) => !unit?.world || !worlds.length || worlds.some(w => w.id === unit.world);

// Each state has a word and a shape of its own, so neither colour nor hue is
// ever the only difference. Paths are drawn in a 12 by 12 box.
const RING = 'M6 2a4 4 0 1 1 0 8a4 4 0 1 1 0-8z';
const LIFE = {
  requested: ['Requested', `M6 2 L10 6 L6 10 L2 6 Z`],
  provisioning: ['Provisioning', 'M3 3 H9 V9 H3 Z'],
  joining: ['Joining', 'M2 6 H9 M6 3 L9 6 L6 9'],
  kitting: ['Kitting', 'M6 2 V10 M2 6 H10'],
  ready: ['Ready', 'M2 6.5 L5 9.5 L10 3'],
  working: ['Working', 'M3.5 2.5 L9.5 6 L3.5 9.5 Z'],
  draining: ['Draining', 'M6 2 V9 M3 6 L6 9 L9 6'],
  offboarding: ['Offboarding', 'M10 6 H3 M6 3 L3 6 L6 9'],
  retired: ['Retired', `${RING} M3 9 L9 3`],
  failed: ['Failed', 'M3 3 L9 9 M9 3 L3 9'],
  stopped: ['Stopped', 'M4.5 3 V9 M7.5 3 V9'],
};
export const LIFE_STATES = Object.keys(LIFE);
const known = s => Object.hasOwn(LIFE, s);
export const lifeWord = s => (known(s) ? LIFE[s][0] : s ? 'Unknown' : '-');
export const lifeShape = s => (known(s) ? LIFE[s][1] : RING);
export const outOfService = s => known(s) && s !== 'ready' && s !== 'working';

const REASONS = ['declared', 'pod_unreachable', 'join_failed', 'spawn_timeout', 'kit_visit_timeout', 'heartbeat_lost', 'session_lost', 'retired', 'retry', 'token_rejected', 'world_mismatch', 'declaration_mismatch', 'auth_failed', 'protocol_mismatch', 'missing_tool', 'kit_no_path', 'kit_chest_timeout', 'kit_chunk_not_loaded', 'operator_drain', 'operator_undrain', 'operator_unpark', 'return_abandoned', 'declared_retire', 'drain_timeout', 'return_incomplete', 'release_incomplete'];
export const reasonWord = code => (REASONS.includes(code) ? code.replaceAll('_', ' ') : code ? 'other reason' : '');

// Versions and revisions are what a unit says of itself, so only the shape of
// one is shown.
export const factText = v => (/^[\w.+-]{1,64}$/.test(v ?? '') ? String(v) : 'unknown');

// transitions are newest first, as the lifecycle route serves them.
export function sessionsOf(transitions) {
  const seen = new Map();
  // The last write is the oldest change of a session, which is when it began;
  // the order stays that of the first sighting.
  for (const t of transitions) if (t.session_id) seen.set(t.session_id, t.at);
  return [...seen].map(([id, at]) => ({ id: factText(id), at }));
}

// The lifecycle records of the units in view. A failed read keeps what is
// known: the server answers 503 until it has read its history.
export function createLife(api) {
  const units = new Map();
  let asked = 0;
  let read = false;
  let settled = false;
  // The newest answer taken, and the last request whose answer no longer counts.
  let applied = 0;
  let stale = 0;
  return {
    of: id => units.get(id) || null,
    // Null until a read has succeeded, so that not knowing is not shown as none.
    retired: () => (read ? [...units.values()].filter(u => u.state === 'retired') : null),
    // Whether a read has been answered, with the units or not.
    settled: () => settled,
    clear() { units.clear(); read = settled = false; stale = asked; },
    async load(world) {
      const my = ++asked;
      const r = await api('GET', withWorld('/v1/units?include_retired=true', world));
      // A server slower than the refresh still gets its answers taken, in order.
      if (my <= stale || my < applied) return false;
      applied = my;
      settled = true;
      if (!r.ok || !Array.isArray(r.data)) return false;
      units.clear();
      read = true;
      for (const u of r.data) units.set(u.id, u);
      return true;
    },
  };
}
