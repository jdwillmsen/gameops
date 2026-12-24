// The dashboard's metric history panel: stored history from the server, where
// the other panels show only what this page has watched.
import { h } from './kit/dom.js';
import { stateView } from './kit/states.js';
import { LineChart } from './charts/line.js';
import { createRegistry } from './charts/series.js';
import { METRICS, RANGES, queryPath, toChart, problem } from './history.js';

const select = (label, options, onChange) => {
  const s = h('select', { className: 'db-sel', 'aria-label': label, on: { change: onChange } },
    ...Object.entries(options).map(([value, text]) => h('option', { value, text })));
  return s;
};

export function createHistoryPanel(host, { height }) {
  let unit = '';
  let seq = 0;
  let chart = null;
  let shown = '';
  const metric = select('Metric', Object.fromEntries(Object.entries(METRICS).map(([k, m]) => [k, m.label])), () => load());
  const range = select('History range', RANGES, () => load());
  range.value = '24h';
  const status = h('div', { role: 'status' });
  const chartHost = h('div', { className: 'db-chart' });
  const root = h('figure', { className: 'cc-root cc-panel db-table' },
    h('header', { className: 'cc-head' }, h('div', { className: 'cc-titles' }, h('h3', { className: 'cc-title', text: 'Metric history' })), metric, range),
    status, chartHost);
  host.append(root);

  const say = (node, hasChart) => {
    status.replaceChildren(...(node ? [node] : []));
    chartHost.hidden = !hasChart;
  };

  async function load() {
    const my = ++seq;
    const m = METRICS[metric.value];
    const path = queryPath(metric.value, range.value, unit);
    // A refresh of what is already drawn must not blink to "Loading".
    if (shown !== path) say(stateView('loading'), false);
    let res, body = null;
    try {
      res = await fetch(path, { cache: 'no-store' });
      if (res.ok) body = await res.json();
    } catch { res = null; }
    if (my !== seq) return;
    if (!body) {
      shown = '';
      const p = problem(res && !res.ok ? res.status : 0);
      say(stateView(p.kind, p.kind === 'error' ? { ...p, retry: load } : p), false);
      return;
    }
    shown = path;
    const data = toChart(body);
    if (data.x.length < 2) {
      say(h('p', { className: 'db-empty', text: `${m.label}: no history in this range yet.` }), false);
      return;
    }
    say(null, true);
    // The formats and the way extra series fold are fixed when a chart is made.
    if (chart?.metric !== metric.value) {
      chart?.lines.destroy();
      chart = { metric: metric.value, lines: new LineChart(chartHost, { title: m.label, subtitle: 'stored history', height: Math.max(120, height - 64), brush: false, registry: createRegistry(), otherCombine: m.combine, valueFormat: m.format, yFormat: m.format }) };
    }
    chart.lines.update(data);
  }

  return {
    update(model) {
      unit = model.unit;
      load();
    },
    destroy() {
      seq++;
      chart?.lines.destroy();
      root.remove();
    },
  };
}
