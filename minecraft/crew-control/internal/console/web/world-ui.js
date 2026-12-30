import { h } from './kit/dom.js';
// The bar's World selector and the lifecycle shape and word every view shows.
// world.js holds the logic.
import { stateView } from './kit/states.js';
import { PICK, selectorShown, lifeWord, lifeShape } from './world.js';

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

// What a view that draws coordinates shows while it may not read them.
export function gateView(gate, retry) {
  if (gate === 'wait') return stateView('loading');
  if (gate === 'failed') return stateView('error', { message: 'Could not load the list of worlds.', retry });
  return stateView('empty', { message: PICK });
}

// host: { api(method, path), world(), pick(world), changed() }
export function initWorlds(host) {
  const box = document.getElementById('world-pick');
  const select = document.getElementById('world');
  let worlds = [];
  let drawn = '';
  let status = 'loading';
  let asked = 0;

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
    status: () => status,
    // A sign-in or out changes which worlds there are, so the list held is no
    // longer one to decide by.
    stale() {
      status = 'loading';
    },
    async load() {
      const my = ++asked;
      const r = await host.api('GET', '/v1/worlds');
      if (my !== asked) return;
      if (!r.ok || !Array.isArray(r.data)) {
        // A list already read stays good through a failed refresh.
        if (status !== 'ready') {
          status = 'failed';
          host.changed();
        }
        return;
      }
      const next = r.data.map(w => ({ id: w.id, name: w.name }));
      const changed = status !== 'ready' || JSON.stringify(next) !== JSON.stringify(worlds);
      status = 'ready';
      worlds = next;
      paint();
      // An address naming a world that is not there, or not visible, shows all.
      if (host.world() && !worlds.some(w => w.id === host.world())) host.pick('');
      else if (changed) host.changed();
    },
  };
}
