import { h } from './kit/dom.js';
// The inventory history panel on the unit detail page: the net change over a
// window, then each recorded change. It reads an operator-only route, so a
// signed-out read says to sign in rather than showing an empty history.
import { stateView } from './kit/states.js';
import { DAY_CHOICES, netRows, entryRows, summary } from './invhistory.js';
import { ageText } from './detail.js';

const POLL_MS = 30_000;


async function read(unit, days) {
  try {
    const res = await fetch(`/v1/units/${encodeURIComponent(unit)}/inventory/changes?days=${days}`, { cache: 'no-store' });
    if (res.status === 401) return { signedOut: true };
    return res.ok ? { report: await res.json() } : { failed: true };
  } catch {
    return { failed: true };
  }
}

export function createInventoryHistoryPanel() {
  const body = h('div', { className: 'ih-body' });
  const root = h('details', { className: 'dt-hist', open: true }, h('summary', {}, 'Inventory changes'), body);
  let unit = '';
  let days = 7;
  let seq = 0;
  let timer = 0;

  function paintError(view) {
    body.replaceChildren(view);
  }

  function paint(report) {
    const picker = h('div', { className: 'ih-days', role: 'group', 'aria-label': 'Window' },
      ...DAY_CHOICES.map(d => {
        const b = h('button', { type: 'button', className: 'ih-day' + (d === days ? ' on' : ''), textContent: d === 1 ? '24 h' : `${d} d` });
        b.setAttribute('aria-pressed', String(d === days));
        b.addEventListener('click', () => { days = d; load(); });
        return b;
      }));
    const kids = [picker, h('p', { className: 'ih-sum', textContent: summary(report, days) })];
    const net = netRows(report);
    if (net.length) {
      kids.push(h('h4', { className: 'dt-sub', textContent: 'Net over the window' }),
        h('ul', { className: 'ih-net' }, ...net.map(n => h('li', {},
          h('span', { className: `ih-delta ${n.cls}`, textContent: n.text }), ` ${n.item}`))));
    }
    const entries = entryRows(report);
    if (entries.length) {
      kids.push(h('h4', { className: 'dt-sub', textContent: 'Changes, newest first' }),
        h('ul', { className: 'ih-log' }, ...entries.map(e => {
          const li = h('li', {}, h('time', { dateTime: e.at, textContent: ageText(e.at), title: new Date(e.at).toLocaleString() }), ` ${e.changes.join(', ')}`);
          return li;
        })));
    }
    body.replaceChildren(...kids);
  }

  async function load() {
    const my = ++seq;
    const r = await read(unit, days);
    if (my !== seq) return;
    if (r.signedOut) paintError(stateView('signedOut', { what: 'see what this unit gained and lost' }));
    else if (r.failed) paintError(stateView('error', { message: 'Could not read the inventory history.', retry: load }));
    else paint(r.report);
  }

  return {
    el: root,
    start(id) {
      this.stop();
      unit = id;
      body.replaceChildren(stateView('loading'));
      load();
      timer = setInterval(() => { if (document.visibilityState === 'visible') load(); }, POLL_MS);
    },
    stop() { seq++; clearInterval(timer); timer = 0; root.remove(); },
  };
}
