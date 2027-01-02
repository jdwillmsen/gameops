import test from 'node:test';
import assert from 'node:assert/strict';
import { installDom, settle } from './graph/fake-dom.mjs';

const { doc } = installDom();
doc.visibilityState = 'visible';
globalThis.setInterval = () => 0;
globalThis.clearInterval = () => {};
const { createServicePanel } = await import('./service-ui.js');

const shown = async (unit, transitions) => {
  const panel = createServicePanel({
    operator: () => null, worlds: () => [], world: () => '',
    api: async (method, path) => path.startsWith('/v1/units?')
      ? { ok: true, data: [{ id: 'crew-01', state: 'ready', world: 'alpha', ...(unit ? { unit } : {}) }] }
      : { ok: true, data: { transitions } },
  });
  panel.start('crew-01');
  await settle();
  return panel.el.textContent;
};

test('versions come from what the unit says now, though no state change carries them', async () => {
  const text = await shown({ crew_version: '1.80.0', kit_rev: 'k7' }, [{ at: '2027-01-01T10:00:00Z', to: 'ready' }]);
  assert.match(text, /1\.80\.0/);
  assert.match(text, /k7/);
});

test('with nothing said now, the versions of the last change that had them are shown', async () => {
  assert.match(await shown(null, [{ at: '2027-01-01T10:00:00Z', to: 'ready', unit: { crew_version: '1.79.0' } }]), /1\.79\.0/);
});

test('the world name is drawn again when the world list arrives', async () => {
  let worlds = [];
  const panel = createServicePanel({
    operator: () => null, worlds: () => worlds, world: () => '',
    api: async (method, path) => path.startsWith('/v1/units?')
      ? { ok: true, data: [{ id: 'crew-01', state: 'ready', world: 'alpha' }] }
      : { ok: true, data: { transitions: [] } },
  });
  panel.start('crew-01');
  await settle();
  assert.match(panel.el.textContent, /Unknown world/);
  worlds = [{ id: 'alpha', name: 'Alpha' }];
  await panel.refresh();
  assert.match(panel.el.textContent, /Alpha/);
  assert.doesNotMatch(panel.el.textContent, /Unknown world/);
  const { readFileSync } = await import('node:fs');
  assert.match(readFileSync(new URL('./console.js', import.meta.url), 'utf8'), /detail\.onWorlds\(/);
});
