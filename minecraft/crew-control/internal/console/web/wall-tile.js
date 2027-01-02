// A wall tile and its camera. A unit that takes no work has no camera worth
// opening: its tile says where it is in its lifecycle instead.
import { h } from './kit/dom.js';
import { lifeChip } from './world-ui.js';
import { outOfService, reasonWord } from './world.js';
import { wallSrc } from './state.js';

// Built without a camera, which paintService adds once it may be asked for.
export function wallTile(id, live, focus) {
  const tile = h('div', { class: 'tile' + (live ? '' : ' card') });
  tile.dataset.unit = id;
  const cover = h('button', { type: 'button', class: 'cover', title: 'Focus this unit', 'aria-label': `Focus ${id}`, on: { click: () => focus(id) } });
  tile.append(cover, h('div', { class: 'label' }), h('div', { class: 'fx' }), h('div', { class: 'info' }));
  return tile;
}

// A hung lifecycle read must not leave the wall blank: after this the cameras
// open as they did before the wait, and a late answer still closes the ones
// that cannot reply.
export const LIFE_WAIT_MS = 3000;

export function waitForLife(known, open) {
  if (known()) return () => {};
  const t = setTimeout(() => { if (!known()) open(); }, LIFE_WAIT_MS);
  return () => clearTimeout(t);
}

// known says the lifecycle has answered, even with an error. Until then no
// camera is opened for a unit that may turn out to have none to answer with.
export function paintService(tile, s, { life, known, quality }) {
  const out = s.stopped ? 'stopped' : outOfService(life?.state) ? life.state : '';
  if (!out && !known) return;
  if ((tile.dataset.life || '') !== out) {
    tile.dataset.life = out;
    tile.querySelector('.out')?.remove();
    if (out) tile.insertBefore(h('div', { class: 'out' }, lifeChip(out), h('span', { text: reasonWord(life?.reason_code) })), tile.querySelector('.label'));
  }
  const frame = tile.querySelector('iframe');
  // Removed, not hidden, so the camera's socket closes.
  if (out) frame?.remove();
  else if (!frame && !tile.classList.contains('card')) tile.insertBefore(h('iframe', { src: wallSrc(s.id, quality), title: s.id, tabIndex: -1 }), tile.firstChild);
}

// A unit no longer in view must not keep a tile: refresh would skip it and
// leave the last session's label on the wall.
export function dropGoneTiles(root, keep) {
  for (const tile of root.querySelectorAll('.tile')) {
    if (!keep(tile.dataset.unit)) tile.remove();
  }
}
