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

test('a wall banner gives back its texture, and a reset redraws plain heads', t => {
  // A frame stops building after a few milliseconds, which a loaded machine
  // can spend on the first of the two.
  t.mock.method(performance, 'now', () => 0);
  let live = 0;
  class Thing { constructor() { this.position = this.scale = { set() {} }; this.rotation = { copy() {} }; } add() {} remove() {} }
  class Counted { constructor() { live++; } dispose() { live--; } }
  const THREE = {
    Group: Thing, Mesh: Thing, SRGBColorSpace: '', NearestFilter: 0, DoubleSide: 0,
    CanvasTexture: Counted, PlaneGeometry: Counted, MeshLambertMaterial: Counted, MeshBasicMaterial: Counted,
  };
  globalThis.ImageData = class {};
  globalThis.document = {
    createElement: () => ({ getContext: () => ({ drawImage() {}, putImageData() {}, getImageData: (x, y, w, h) => ({ data: new Uint8ClampedArray(w * h * 4) }) }) }),
  };
  const told = [];
  const sheet = {
    key: 'a', size: { w: 64, h: 64 }, tex: {},
    doc: {
      banners: { base: [0, 0, 64, 64] },
      models: { 'minecraft:zombie': { d: [{ bones: [{ n: 'head', pv: [0, 24, 0], c: [{ o: [-4, 24, -4], sz: [8, 8, 8] }] }] }] } },
    },
  };
  const names = { 1: 'wall_banner@2', 2: 'zombie_head@1' };
  const b = m.createBlockEntities({
    THREE, scene: new Thing(), boneGeometry: () => null, packEuler: () => ({}),
    sheet: () => sheet, blockName: (key, cell) => names[cell], art: (key, cells) => told.push(cells),
  });
  b.set('0,0,0', new Map([[1, { kind: 2, sig: 'b', base: 0, patterns: [] }], [2, { kind: 3, sig: 'h', type: 2, turn: 0 }]]));
  b.frame({ x: 0, y: 0, z: 0 }, 0);
  assert.equal(b.drawn.size, 2);
  assert.deepEqual(told.at(-1), [2]);
  b.clear();
  // The head's material is the one object the module makes outside the banner.
  assert.equal(live, 0);
  assert.deepEqual(told.at(-1), []);
});

test('beds hand the mesher their colours', () => {
  const entries = new Map([[1, { kind: 4, colour: 11 }], [2, { kind: 1 }]]);
  assert.deepEqual(m.bedCells(entries), [[1, 11]]);
});
