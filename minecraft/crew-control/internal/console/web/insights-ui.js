import { withWorld } from './world.js';
import { h } from './kit/dom.js';
// The insight strip on the fleet overview (capacity tiles and the live
// insight rows) and the Why panel on the unit detail page. Both read public
// routes that carry no coordinates, so they work signed out; evidence ids
// appear only when the server sends them to a signed-in session.
import { stateView } from './kit/states.js';
import { capacityTiles, templateRows, insightRows } from './insights.js';
import { renderWhy } from './why.js';

const POLL_MS = 15_000;
const WINDOW = '1h';


async function getJSON(path) {
  try {
    const res = await fetch(path, { cache: 'no-store' });
    return res.ok ? await res.json() : null;
  } catch {
    return null;
  }
}

const clock = iso => {
  const t = Date.parse(iso);
  return Number.isNaN(t) ? '' : new Date(t).toLocaleTimeString(undefined, { hour12: false });
};

async function explain(unit) {
  return getJSON(`/v1/units/${encodeURIComponent(unit)}/explain`);
}

function poller(fn) {
  let timer = 0;
  const tick = () => { if (document.visibilityState === 'visible') fn(); };
  return {
    start() { this.stop(); fn(); timer = setInterval(tick, POLL_MS); },
    stop() { clearInterval(timer); timer = 0; },
  };
}

export function createInsightStrip(world = () => '') {
  const root = h('section', { className: 'ins', role: 'region', 'aria-label': 'Insights and capacity' });
  const tiles = h('div', { className: 'ins-tiles' });
  const table = h('details', { className: 'ins-table' }, h('summary', { textContent: 'Capacity by task type' }));
  const rows = h('ul', { className: 'ins-rows' });
  root.append(tiles, table, rows);
  // Open Why panels. Ids restart with the server, so the key carries when the
  // insight was first seen.
  const open = new Map();
  const keyOf = i => `${i.id} ${i.since} ${i.unit}`;
  let seq = 0;

  function paintCapacity(report) {
    tiles.replaceChildren(...capacityTiles(report).map(t => h('div', { className: 'ins-tile', title: t.note },
      h('span', { className: 'ins-tile-label', textContent: t.label }),
      h('span', { className: 'ins-tile-value', textContent: t.value }),
      h('span', { className: 'ins-tile-note', textContent: t.note }))));
    const head = h('tr', {}, ...['Task type', 'Per min', 'Mean s', 'Busy units', 'Failed s'].map(col => h('th', { textContent: col })));
    const body = templateRows(report).map(r => h('tr', { className: r.unsteady ? 'unsteady' : '' },
      h('td', { textContent: r.template }), h('td', { textContent: r.lambda }), h('td', { textContent: r.mean }),
      h('td', { textContent: r.l }), h('td', { textContent: String(r.failedTime) })));
    const t = h('table', {}, h('thead', {}, head), h('tbody', {}, ...body));
    table.replaceChildren(table.firstElementChild || h('summary', { textContent: 'Capacity by task type' }), t);
  }

  function paintInsights(list) {
    const items = insightRows(list);
    const shown = new Set(items.map(keyOf));
    for (const key of open.keys()) if (!shown.has(key)) open.delete(key);
    if (!items.length) {
      rows.replaceChildren(h('li', { className: 'ins-none', textContent: 'No insights: nothing the rules flag right now.' }));
      return;
    }
    rows.replaceChildren(...items.map(i => {
      const key = keyOf(i);
      const why = h('div', { className: 'ins-why', hidden: !open.has(key) });
      if (open.has(key)) why.replaceChildren(open.get(key));
      const btn = h('button', { type: 'button', className: 'ins-ask', textContent: 'Why', hidden: !i.unit });
      btn.addEventListener('click', async () => {
        if (open.has(key)) { why.hidden = true; open.delete(key); return; }
        const loading = stateView('loading');
        open.set(key, loading);
        why.hidden = false;
        why.replaceChildren(loading);
        const r = await explain(i.unit);
        // Closed or pruned while the answer was on its way.
        if (open.get(key) !== loading) return;
        const node = r ? renderWhy(r) : stateView('error', { message: 'Could not read the explanation.' });
        open.set(key, node);
        // A refresh may have drawn the row again since.
        if (loading.parentNode) loading.replaceWith(node);
      });
      return h('li', { className: `ins-row ins-${i.severity} ins-${i.state}` },
        h('span', { className: 'ins-badge', textContent: i.rule, title: i.ruleName }),
        h('strong', { textContent: i.who }),
        h('span', { className: 'ins-detail', textContent: ` ${i.detail}` }),
        h('span', { className: 'ins-since', textContent: ` ${i.state === 'firing' ? 'since' : 'resolved, first seen'} ${clock(i.since)}` }),
        h('span', { className: 'ins-badge ins-rule', textContent: 'Rule-derived' }), btn, why);
    }));
  }

  const p = poller(async () => {
    const my = ++seq;
    const [cap, ins] = await Promise.all([getJSON(withWorld(`/v1/capacity?window=${WINDOW}`, world())), getJSON(withWorld('/v1/insights', world()))]);
    if (my !== seq) return;
    if (cap) paintCapacity(cap);
    if (ins) paintInsights(ins.insights);
  });

  return { el: root, start: () => p.start(), stop: () => { seq++; p.stop(); } };
}

export function createWhyPanel() {
  const body = h('div', { className: 'why-body' });
  const root = h('details', { className: 'dt-why', open: true },
    h('summary', {}, 'Why did this unit fail? ', h('span', { className: 'ins-badge ins-rule', textContent: 'Rule-derived' })), body);
  let unit = '';
  let seq = 0;
  const p = poller(async () => {
    const my = ++seq;
    const r = await explain(unit);
    if (my !== seq) return;
    body.replaceChildren(r ? renderWhy(r) : stateView('error', { message: 'Could not read the explanation.' }));
  });
  return {
    el: root,
    start(id) { unit = id; body.replaceChildren(stateView('loading')); p.start(); },
    stop() { seq++; p.stop(); root.remove(); },
  };
}
