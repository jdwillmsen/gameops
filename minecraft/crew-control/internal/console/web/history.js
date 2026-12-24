// The metric history panel's decisions, with no DOM: what to ask for, what the
// answer draws, and what to say when there is nothing to draw.

export const METRICS = {
  throughput: { label: 'Tasks done per minute', perUnit: true, combine: 'sum', format: v => v.toFixed(2) },
  success_rate: { label: 'Success rate', perUnit: true, combine: 'mean', format: v => `${Math.round(v * 100)}%` },
  failures: { label: 'Failures by reason', perUnit: false, combine: 'sum', format: v => v.toFixed(1) },
  idle_time: { label: 'Share of time idle', perUnit: true, combine: 'mean', format: v => `${Math.round(v * 100)}%` },
  items_gathered: { label: 'Items gathered', perUnit: true, combine: 'sum', format: v => String(Math.round(v)) },
  deaths: { label: 'Deaths', perUnit: true, combine: 'sum', format: v => v.toFixed(1) },
  units_online: { label: 'Units online', perUnit: false, combine: 'sum', format: v => String(Math.round(v)) },
};

export const RANGES = { '1h': 'Last hour', '6h': 'Last 6 hours', '24h': 'Last 24 hours', '168h': 'Last 7 days' };

export function queryPath(metric, range, unit) {
  const q = new URLSearchParams({ metric, range });
  if (unit && METRICS[metric].perUnit) q.set('unit', unit);
  return `/v1/metrics/query?${q}`;
}

// The series of one answer on a shared time axis; a series with no point at a
// time has a gap there, not a zero.
export function toChart(result) {
  const series = result?.series || [];
  const x = [...new Set(series.flatMap(s => s.points.map(p => p[0])))].sort((a, b) => a - b);
  return {
    x,
    series: series.map(s => {
      const name = s.labels.unit || s.labels.reason || 'all';
      const at = new Map(s.points);
      return { key: name, name, values: x.map(t => at.get(t) ?? null) };
    }).sort((a, b) => a.name.localeCompare(b.name)),
  };
}

// status is 0 when the server did not answer.
export function problem(status) {
  if (status === 401) return { kind: 'signedOut', what: 'see metric history' };
  if (status === 503) return { kind: 'error', message: 'Metric history is not available from this server.' };
  return { kind: 'error', message: status ? `Could not read the history. Failed (${status}).` : 'Could not read the history. The server did not answer.' };
}
