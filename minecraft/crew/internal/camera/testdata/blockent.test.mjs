// Run by TestBlockEntityPage with `node --test`, against a frame the hub's own
// encoder made.
import { test } from 'node:test';
import assert from 'node:assert/strict';

const m = await import(process.env.BLOCKENT_JS);
const frame = Uint8Array.from(Buffer.from(process.env.FRAME, 'base64'));

test('the page reads what the hub encodes', () => {
  const { key, entries } = m.decodeBlockEntities(frame);
  assert.equal(key, '-1,4,2');
  const [sign, banner, head] = [entries.get(1), entries.get(2), entries.get(300)];
  assert.equal(sign.front.text, '<b>not bold</b>\n界');
  assert.deepEqual([sign.front.rgb, sign.front.glow, sign.back.text], [0x0000ff, true, '']);
  assert.deepEqual([banner.base, banner.ominous, banner.patterns], [15, false, [{ colour: 1, code: 'cre' }]]);
  assert.deepEqual([head.type, head.turn], [3, 64]);
  assert.notEqual(sign.sig, banner.sig);
});

test('a sign shows four bounded lines', () => {
  assert.deepEqual(m.signLines('a\nb\nc\nd\ne'), ['a', 'b', 'c', 'd']);
  assert.equal([...m.signLines('界'.repeat(100))[0]].length, 32);
});

test('patterns are dyed and laid over the cloth', () => {
  const cloth = Uint8ClampedArray.from([255, 255, 255, 255, 255, 255, 255, 255]);
  const mark = Uint8ClampedArray.from([255, 255, 255, 255, 255, 255, 255, 0]);
  const out = m.composeBanner([{ px: cloth, dye: 0xff0000 }, { px: mark, dye: 0x0000ff }], 2);
  assert.deepEqual([...out], [0, 0, 255, 255, 255, 0, 0, 255]);
});

test('faces and heads follow block state', () => {
  assert.equal(m.facePlacement('standing_sign@8').turn, Math.PI);
  assert.equal(m.facePlacement('oak_wall_sign@2').back, undefined);
  assert.equal(m.facePlacement('stone'), null);
  assert.equal(m.headOf('skull@1', 2), 'zombie_head');
  assert.equal(m.headOf('piglin_head@1', 255), 'piglin_head');
  assert.equal(m.headOf('piston_head', 0), null);
});
