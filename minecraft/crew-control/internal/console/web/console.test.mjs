import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const consoleJs = readFileSync(new URL('./console.js', import.meta.url), 'utf8');

test('a change of operator drops the lifecycle read under the last session', () => {
  const set = consoleJs.match(/function setOperator\(op\) \{[\s\S]*?\n\}/)[0];
  assert.match(set, /if \(changed\)[\s\S]*life\.clear\(\)/);
});

test('a failed lifecycle answer still lets the wall open its cameras', () => {
  const load = consoleJs.match(/async function loadLife\(\) \{[\s\S]*?\n\}/)[0];
  assert.ok(load.indexOf('ops.onLife()') < load.indexOf('if (!read) return'), load);
});
