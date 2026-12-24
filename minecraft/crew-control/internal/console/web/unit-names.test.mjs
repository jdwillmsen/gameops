import test from 'node:test';
import assert from 'node:assert/strict';
import { createUnitNames } from './unit-names.js';

test('names retired units only, and keeps them when a later read fails', async () => {
  let ok = true;
  const paths = [];
  const names = createUnitNames(async (method, path) => {
    paths.push(path);
    return { ok, data: ok ? [{ id: 'crew-01', name: 'Agate', state: 'ready' }, { id: 'crew-03', name: 'Opal', state: 'retired' }] : { error: 'lifecycle not ready' } };
  });
  await Promise.all([names.load(), names.load()]);
  assert.deepEqual(paths, ['/v1/units?include_retired=true']);
  assert.equal(names.of('crew-03'), 'Opal');
  assert.equal(names.of('crew-01'), '');
  ok = false;
  await names.load();
  assert.equal(names.of('crew-03'), 'Opal');
});
