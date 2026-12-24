import test from 'node:test';
import assert from 'node:assert/strict';
import { METRICS, queryPath, toChart, problem } from './history.js';

test('a unit filter is sent only for metrics kept per unit', () => {
  assert.equal(queryPath('deaths', '24h', 'crew-01'), '/v1/metrics/query?metric=deaths&range=24h&unit=crew-01');
  assert.equal(queryPath('failures', '1h', 'crew-01'), '/v1/metrics/query?metric=failures&range=1h');
});

test('series share a time axis, and a missing point is a gap', () => {
  const chart = toChart({ series: [
    { labels: { unit: 'crew-02' }, points: [[2000, 3]] },
    { labels: { unit: 'crew-01' }, points: [[1000, 1], [2000, 2]] },
  ] });
  assert.deepEqual(chart.x, [1000, 2000]);
  assert.deepEqual(chart.series.map(s => [s.name, s.values]), [['crew-01', [1, 2]], ['crew-02', [null, 3]]]);
});

test('an answer with no series draws nothing', () => {
  assert.deepEqual(toChart({ series: [] }), { x: [], series: [] });
  assert.equal(toChart({ series: [{ labels: {}, points: [[1, 2]] }] }).series[0].name, 'all');
});

test('each refusal says what to do', () => {
  assert.equal(problem(401).kind, 'signedOut');
  assert.match(problem(503).message, /not available/);
  assert.match(problem(500).message, /Failed \(500\)/);
  assert.match(problem(0).message, /did not answer/);
});

test('every metric has a label and a way to fold extra series', () => {
  for (const m of Object.values(METRICS)) assert.ok(m.label && ['sum', 'mean'].includes(m.combine));
});
