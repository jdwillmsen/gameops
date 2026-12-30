import { h } from './kit/dom.js';
// The bar's World selector and the lifecycle shape and word every view shows.
// world.js holds the logic.
import { selectorShown, lifeWord, lifeShape } from './world.js';

const SVG = 'http://www.w3.org/2000/svg';

export function lifeMark(state) {
  const svg = document.createElementNS(SVG, 'svg');
  for (const [k, v] of Object.entries({ class: 'life-shape', width: 12, height: 12, viewBox: '0 0 12 12', 'aria-hidden': 'true' })) svg.setAttribute(k, v);
  const p = document.createElementNS(SVG, 'path');
  p.setAttribute('d', lifeShape(state));
  svg.append(p);
  return svg;
}

export const lifeChip = state => h('span', { class: 'life', 'data-life': state || 'none' }, state ? lifeMark(state) : null, h('span', { text: lifeWord(state) }));

// host: { api(method, path), world(), pick(world), changed() }
export function initWorlds(host) {
  const box = document.getElementById('world-pick');
  const select = document.getElementById('world');
  let worlds = [];
  let drawn = '';

  select.addEventListener('change', () => host.pick(select.value));

  function paint() {
    box.hidden = !selectorShown(worlds);
    const sig = JSON.stringify(worlds.map(w => [w.id, w.name]));
    if (sig !== drawn) {
      drawn = sig;
      select.replaceChildren(h('option', { value: '', text: 'all' }), ...worlds.map(w => h('option', { value: w.id, text: w.name })));
    }
    select.value = host.world();
  }

  return {
    list: () => worlds,
    paint,
    // Read again after a sign-in or out: it changes which worlds there are.
    async load() {
      const r = await host.api('GET', '/v1/worlds');
      if (!r.ok || !Array.isArray(r.data)) return;
      const next = r.data.map(w => ({ id: w.id, name: w.name }));
      const changed = JSON.stringify(next) !== JSON.stringify(worlds);
      worlds = next;
      paint();
      // An address naming a world that is not there, or not visible, shows all.
      if (host.world() && !worlds.some(w => w.id === host.world())) host.pick('');
      else if (changed) host.changed();
    },
  };
}
