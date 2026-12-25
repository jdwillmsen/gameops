// Pins the equipment frames and the item rules. Run by TestEquipModule with `node --test`.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';

const eq = await import(pathToFileURL(process.env.EQUIP_JS));
const bytes = (...a) => Uint8Array.from(a.flat());
const str = s => [s.length, ...Buffer.from(s)];

test('an equipment frame gives both hands per entity', () => {
  // Same bytes as the Go layout test: id 0 holds a glinting sword, id 300 a shield.
  const f = bytes(21, 2, 0, 1, str('iron_sword'), 0, str(''), 0xac, 0x02, 0, str(''), 0, str('shield'));
  const got = eq.decodeEquipment(f);
  assert.deepEqual(got.get(0), [{ glint: true, name: 'iron_sword' }, { glint: false, name: '' }]);
  assert.deepEqual(got.get(300), [{ glint: false, name: '' }, { glint: false, name: 'shield' }]);
});

test('an armour detail frame reads trims only where flagged', () => {
  const f = bytes(22, 1, 8, 3, str('coast'), str('quartz'), 0, 0, 1);
  const got = eq.decodeArmourExtra(f).get(8);
  assert.deepEqual(got[0], { glint: true, pattern: 'coast', material: 'quartz' });
  assert.deepEqual(got[1], { glint: false, pattern: '', material: '' });
  assert.equal(got[3].glint, true);
});

test('tools are held blade first and other items upright', () => {
  for (const n of ['netherite_sword', 'wooden_pickaxe', 'bow', 'stick', 'fishing_rod']) assert.ok(eq.isHandheld(n), n);
  for (const n of ['bread', 'torch', 'totem_of_undying', 'stone', 'shield']) assert.ok(!eq.isHandheld(n), n);
  assert.ok(eq.holdPose('iron_sword').size > eq.holdPose('bread').size);
});

test('trim greys map to the eight palette steps', () => {
  assert.equal(eq.trimLevel(255), 0);
  assert.equal(eq.trimLevel(224), 0);
  assert.equal(eq.trimLevel(192), 1);
  assert.equal(eq.trimLevel(96), 4);
  assert.equal(eq.trimLevel(0), 7);
  const pal = Array.from({ length: 8 }, (_, i) => [i * 10, i * 10 + 1, i * 10 + 2]);
  const px = Uint8ClampedArray.from([192, 192, 192, 255, 9, 9, 9, 0, 96, 96, 96, 255]);
  eq.recolorTrim(px, pal);
  assert.deepEqual([...px], [10, 11, 12, 255, 9, 9, 9, 0, 40, 41, 42, 255]);
});

test('a trim in the armour own material uses the darker palette', () => {
  assert.equal(eq.trimPaletteName('netherite_helmet', 'netherite'), 'netherite_darker');
  assert.equal(eq.trimPaletteName('golden_boots', 'gold'), 'gold_darker');
  assert.equal(eq.trimPaletteName('iron_helmet', 'quartz'), 'quartz');
  assert.equal(eq.trimPaletteName('chainmail_helmet', 'iron'), 'iron');
  assert.equal(eq.trimKey('coast', true), 'coast_leggings');
});

test('items filed under another texture name are found by it', () => {
  const sheet = new Set(['bow_standby', 'iron_sword', 'bow']);
  const has = n => sheet.has(n);
  assert.equal(eq.iconName('crossbow', has), 'crossbow');
  assert.equal(eq.iconName('iron_sword', has), 'iron_sword');
  assert.equal(eq.iconName('bow', has), 'bow');
  sheet.delete('bow');
  assert.equal(eq.iconName('bow', has), 'bow_standby');
});

// How a mob's data turns into the pictures it is painted with.
const traits = t => ({ variant: 0, mark: 0, tier: 0, bits: 0, ...t });

const wolf = {
  base: [0, 0],
  picks: [
    { by: 'variant', at: [[0, 0], [64, 0]] },
    { by: 'variant', when: 'tamed', at: [[0, 32], [64, 32]] },
    { by: 'variant', when: 'angry', at: [[0, 64], [64, 64]] },
  ],
};

test('the default needs no painting', () => {
  assert.equal(eq.lookParts(wolf, traits()), null);
});

test('the variant picks the picture, and anger wins over taming', () => {
  assert.deepEqual(eq.lookParts(wolf, traits({ variant: 1 })), [[64, 0]]);
  assert.deepEqual(eq.lookParts(wolf, traits({ variant: 1, bits: 1 })), [[64, 32]]);
  assert.deepEqual(eq.lookParts(wolf, traits({ variant: 1, bits: 3 })), [[64, 64]]);
});

const villager = {
  base: [0, 0],
  picks: [
    { by: 'mark', over: true, at: [[64, 0], [128, 0]] },
    { by: 'variant', over: true, at: [[0, 64], [64, 64]] },
    { by: 'tier', over: true, hide: [0], at: [[0, 128], [64, 128]] },
  ],
};

test('clothes are painted over the skin, without a badge for the unemployed', () => {
  assert.deepEqual(eq.lookParts(villager, traits()), [[0, 0], [64, 0], [0, 64]]);
  assert.deepEqual(eq.lookParts(villager, traits({ variant: 1, mark: 1, tier: 1 })), [[0, 0], [128, 0], [64, 64], [64, 128]]);
});

test('a number with no picture leaves the skin as it is', () => {
  assert.equal(eq.lookParts(wolf, traits({ variant: 9 })), null);
  assert.equal(eq.lookParts({ base: [0, 0], picks: [{ by: 'variant', at: [null] }] }, traits()), null);
});

test('worn armour is humanoid sized on a thin wearer', () => {
  // An armour stand's head bone holds only its post.
  assert.deepEqual(eq.wornBox({ n: 'head', pv: [0, 24, 0] }), { o: [-4, 24, -4], sz: [8, 8, 8] });
  assert.deepEqual(eq.wornBox({ n: 'rightArm', pv: [-5, 22, 0] }), { o: [-8, 12, -2], sz: [4, 12, 4] });
  assert.deepEqual(eq.wornBox({ n: 'leftLeg', pv: [1.9, 12, 0] }).sz, [4, 12, 4]);
  assert.equal(eq.wornBox({ n: 'baseplate', pv: [0, 0, 0] }), null);
});

test('worn armour follows a wider wearer and a baby', () => {
  const piglinHead = { n: 'head', pv: [0, 24, 0], c: [{ o: [-5, 24, -4], sz: [10, 8, 8] }] };
  assert.deepEqual(eq.wornBox(piglinHead), { o: [-5, 24, -4], sz: [10, 8, 8] });
  const babyLeg = { n: 'rightLeg', pv: [-1.5, 4, 0], c: [{ o: [-3, 0, -1.5], sz: [3, 4, 3] }] };
  assert.deepEqual(eq.wornBox(babyLeg, true), { o: [-3, 0, -1.5], sz: [3, 4, 3] });
});

test('a dropped cube takes its top, sides and bottom from their own rects', () => {
  const uv = eq.cubeUVs([[0, 0, .1, .1], [.2, .2, .3, .3], [.4, .4, .5, .5]]);
  assert.equal(uv.length, 48);
  const face = i => uv.slice(i * 8, i * 8 + 2);
  assert.deepEqual([0, 1, 2, 3, 4, 5].map(face), [[.2, .2], [.2, .2], [0, 0], [.4, .4], [.2, .2], [.2, .2]]);
});
