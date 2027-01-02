import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { installDom } from './graph/fake-dom.mjs';

const { doc } = installDom();
const { wallTile, paintService, dropGoneTiles } = await import('./wall-tile.js');

const unit = (extra = {}) => ({ id: 'crew-01', online: true, ...extra });
const tileFor = (live = true) => {
  const tile = wallTile('crew-01', live, () => {});
  doc.body.replaceChildren(tile);
  return tile;
};
const camera = tile => tile.querySelector('iframe');

test('a tile asks for no camera until the lifecycle has answered', () => {
  const tile = tileFor();
  assert.equal(camera(tile), null);
  paintService(tile, unit(), { life: null, known: false });
  assert.equal(camera(tile), null);
  paintService(tile, unit(), { life: { state: 'ready' }, known: true, quality: 'low' });
  assert.match(camera(tile).src, /^\/units\/crew-01\/camera\?/);
});

test('a stopped or failed unit gets its state and never a camera', () => {
  for (const [s, life] of [[unit({ stopped: true }), null], [unit(), { state: 'failed', reason_code: 'heartbeat_lost' }]]) {
    const tile = tileFor();
    paintService(tile, s, { life, known: !!life });
    assert.equal(camera(tile), null);
    assert.ok(tile.querySelector('.out'));
  }
});

test('a camera is closed when its unit leaves service and reopened when it returns', () => {
  const tile = tileFor();
  paintService(tile, unit(), { life: { state: 'working' }, known: true });
  paintService(tile, unit(), { life: { state: 'draining' }, known: true });
  assert.equal(camera(tile), null);
  paintService(tile, unit(), { life: { state: 'ready' }, known: true });
  assert.ok(camera(tile));
  assert.equal(tile.querySelector('.out'), null);
});

test('a card has no camera', () => {
  const tile = tileFor(false);
  paintService(tile, unit(), { life: null, known: true });
  assert.equal(camera(tile), null);
});

test('a unit with no lifecycle record still gets its camera once the read is over', () => {
  const tile = tileFor();
  paintService(tile, unit(), { life: null, known: true });
  assert.ok(camera(tile));
});

test('a tile whose unit is gone is removed, label included', () => {
  const tile = tileFor();
  tile.querySelector('.label').textContent = 'Agate in Secret';
  dropGoneTiles(doc.body, () => false);
  assert.equal(doc.body.querySelector('.tile'), null);
  assert.equal(doc.body.textContent.includes('Agate in Secret'), false);
  assert.match(readFileSync(new URL('./ops.js', import.meta.url), 'utf8'), /dropGoneTiles\(/);
});
