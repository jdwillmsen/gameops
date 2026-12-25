// Runs the real mesher worker in a vm and checks which faces it emits. Run by
// TestMesherFaces with `node --test`; it needs nothing but node.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const src = fs.readFileSync(process.env.MESHER_JS, 'utf8');

const face = { uv: [0, 0, 1, 1] };
const model = k => ({ model: k, up: face, down: face, side: face, north: face, south: face, east: face, west: face, tint: '' });

// names: material list; ids are 1-based positions. kinds maps a block name to
// the table's model kind. The returned object also defines further materials
// later, as the server does when a new block shows up.
function worker(names, kinds, extra = {}) {
  const out = [];
  const sandbox = {
    postMessage: m => out.push(m), setTimeout, performance,
    onmessage: null,
  };
  sandbox.self = sandbox;
  vm.createContext(sandbox);
  vm.runInContext(src, sandbox);
  const entry = n => {
    const base = n.split('@')[0];
    return { name: n, alpha: 1, nonCube: !!kinds[base]?.nonCube, rgb: [1, 1, 1] };
  };
  const blocks = {};
  for (const n of names) { const base = n.split('@')[0]; if (kinds[base]) blocks['minecraft:' + base] = model(kinds[base].model); }
  const send = m => sandbox.onmessage({ data: m });
  send({ t: 'mats', replace: true, mats: names.map((n, i) => [i + 1, entry(n)]) });
  Object.assign(blocks, extra.blocks);
  if (!extra.noAtlas) send({ t: 'atlas', atlas: { table: { blocks }, tiles: extra.tiles || {}, tints: extra.tints || {}, waterAlpha: extra.waterAlpha } });
  return {
    art(key, cells) { send({ t: 'art', key, cells }); },
    beds(key, cells) { send({ t: 'beds', key, cells }); },
    biomeTable(table) { send({ t: 'biomes', table }); },
    biome(cx, cz, id) { send({ t: 'biome', cx, cz, ids: new Uint16Array(256).fill(id) }); },
    define(id, name) { send({ t: 'mats', replace: false, mats: [[id, entry(name)]] }); },
    set(key, fill) {
      const cells = new Uint16Array(4096);
      fill(cells, (x, y, z, id) => { cells[(y << 8) | (z << 4) | x] = id; });
      send({ t: 'set', key, cells });
    },
    // How many times the sub-chunk has been meshed so far.
    meshed(key) { return out.filter(m => m.t === 'mesh' && m.key === key).length; },
    async meshes() {
      await new Promise(r => setTimeout(r, 120));
      const last = new Map();
      for (const m of out) if (m.t === 'mesh') last.set(m.key, m.parts);
      return last;
    },
  };
}

const quads = parts => parts.reduce((n, p) => n + p.i.length / 6, 0);
const kinds = {
  stone: { model: 'cube' },
  grass_path: { model: 'cube' },
  chest: { model: 'cube' },
  brown_mushroom_block: { model: 'cube' },
  oak_leaves: { model: 'cube' },
  oak_stairs: { model: 'stairs', nonCube: true },
  stone_slab: { model: 'slab' },
  // The table calls fire a cube; the server marks it as not one.
  fire: { model: 'cube', nonCube: true },
  soul_fire: { model: 'cube', nonCube: true },
  campfire: { model: 'cube', nonCube: true },
  hopper: { model: 'cube', nonCube: true },
  cauldron: { model: 'cube', nonCube: true },
  scaffolding: { model: 'cube', nonCube: true },
  composter: { model: 'cube' },
  anvil: { model: 'cube' },
};

// A solid layer of one block at height y of a chunk.
const layer = (id, y) => (cells, put) => { for (let z = 0; z < 16; z++) for (let x = 0; x < 16; x++) put(x, y, z, id); };

test('a whole-cube block the old name list hid is drawn', async () => {
  const w = worker(['brown_mushroom_block'], kinds);
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  const m = await w.meshes();
  assert.equal(quads(m.get('0,0,0')), 6);
});

test('a path block is drawn below the block edge', async () => {
  const w = worker(['grass_path'], kinds);
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  const parts = (await w.meshes()).get('0,0,0');
  const maxY = Math.max(...parts.map(p => p.box[4]));
  assert.ok(Math.abs(maxY - (5 + 15 / 16)) < 1e-6, `top at ${maxY}`);
});

test('a chest is drawn inset from the block edge', async () => {
  const w = worker(['chest'], kinds);
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  const parts = (await w.meshes()).get('0,0,0');
  const [x0, y0, z0, x1, y1, z1] = [0, 1, 2, 3, 4, 5].map(k => Math.min(...parts.map(p => p.box[k])));
  const maxes = [3, 4, 5].map(k => Math.max(...parts.map(p => p.box[k])));
  assert.deepEqual([x0 - 5, y0 - 5, z0 - 5].map(v => Math.round(v * 16)), [1, 0, 1]);
  assert.deepEqual([maxes[0] - 5, maxes[1] - 5, maxes[2] - 5].map(v => Math.round(v * 16)), [15, 14, 16]);
});

test('a top slab is drawn in the top half', async () => {
  const w = worker(['stone_slab@0,8,0,16,16,16'], kinds);
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  const parts = (await w.meshes()).get('0,0,0');
  assert.equal(Math.min(...parts.map(p => p.box[1])), 5.5);
  assert.equal(Math.max(...parts.map(p => p.box[4])), 6);
});

test('a stair variant carries its own boxes', async () => {
  const w = worker(['oak_stairs@0,0,0,16,8,16;8,8,0,16,16,16'], kinds);
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  const parts = (await w.meshes()).get('0,0,0');
  // Two boxes: the second sits on the +x half only.
  assert.equal(Math.max(...parts.map(p => p.box[3])), 6);
  assert.ok(quads(parts) >= 10);
});

test('faces toward an unsent all-air sub-chunk in a loaded column are drawn', async () => {
  const w = worker(['stone'], kinds);
  w.set('0,0,0', layer(1, 15));
  const m = await w.meshes();
  // Top (256) + four sides (16 each); the bottom touches the unknown floor.
  const tops = m.get('0,0,0').flatMap(p => [...Array(p.p.length / 12).keys()].map(q => p.p[q * 12 + 1])).filter(y => y === 16).length;
  assert.equal(tops, 256, 'top faces at y=16');
});

test('a chunk whose neighbouring column is unknown keeps that edge hidden', async () => {
  const w = worker(['stone'], kinds);
  w.set('0,0,0', (c, put) => put(15, 5, 5, 1));
  const m = await w.meshes();
  // The +x neighbour column is not loaded: its face stays hidden, the others show.
  assert.equal(quads(m.get('0,0,0')), 5);
});

test('a neighbouring column that arrives later reveals the edge', async () => {
  const w = worker(['stone'], kinds);
  w.set('0,0,0', (c, put) => put(15, 5, 5, 1));
  await w.meshes();
  w.set('1,0,0', (c, put) => put(0, 0, 0, 1));
  const m = await w.meshes();
  assert.equal(quads(m.get('0,0,0')), 6);
});

test('a neighbouring column whose lower sub-chunk arrives later reveals the edge', async () => {
  const w = worker(['stone'], kinds);
  w.set('1,6,0', (c, put) => put(0, 0, 0, 1));
  w.set('0,5,0', (c, put) => put(15, 5, 5, 1));
  await w.meshes();
  w.set('1,3,0', (c, put) => put(0, 0, 0, 1));
  const m = await w.meshes();
  assert.equal(quads(m.get('0,5,0')), 6);
});

test('leaf blocks keep the faces between them', async () => {
  const w = worker(['oak_leaves'], kinds);
  w.set('0,0,0', (c, put) => { put(5, 5, 5, 1); put(6, 5, 5, 1); });
  const m = await w.meshes();
  assert.equal(quads(m.get('0,0,0')), 12);
});

test('stone blocks still cull the face between them', async () => {
  const w = worker(['stone'], kinds);
  w.set('0,0,0', (c, put) => { put(5, 5, 5, 1); put(6, 5, 5, 1); });
  const m = await w.meshes();
  assert.equal(quads(m.get('0,0,0')), 10);
});

// Ids above 255 must reach the mesher whole: 300 & 255 is 44, which here is a
// block that draws nothing.
test('a cell holding an id above 255 is that material, not its low byte', async () => {
  const names = Array.from({ length: 300 }, (_, i) => 'filler_' + i);
  names[43] = 'torch';
  names[299] = 'stone';
  const w = worker(names, { ...kinds, torch: { model: 'none', nonCube: true } });
  w.set('0,0,0', (c, put) => put(5, 5, 5, 300));
  const m = await w.meshes();
  assert.equal(quads(m.get('0,0,0')), 6);
});

test('a material for an id no cell uses does not re-mesh anything', async () => {
  const w = worker(['stone'], kinds);
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  await w.meshes();
  const before = w.meshed('0,0,0');
  w.define(2, 'oak_leaves');
  await w.meshes();
  assert.equal(w.meshed('0,0,0'), before);
});

test('a material that arrives after a cell already used its id re-meshes that sub-chunk', async () => {
  const w = worker(['stone'], { ...kinds, torch: { model: 'none', nonCube: true } });
  w.set('0,0,0', (c, put) => put(5, 5, 5, 2));
  assert.equal(quads((await w.meshes()).get('0,0,0')), 6, 'an undefined id is drawn as a placeholder');
  w.define(2, 'torch');
  assert.equal(quads((await w.meshes()).get('0,0,0')), 0);
});

// The mean sky and block light (0..255) over the four corners of the face of
// cell (x, y, z) that looks along the given axis direction.
function lightOf(parts, x, y, z, dir = 'up') {
  const sel = { up: [1, y + 1], down: [1, y], east: [0, x + 1], west: [0, x], south: [2, z + 1], north: [2, z] }[dir];
  for (const p of parts) for (let q = 0; q < p.p.length / 12; q++) {
    const v = [0, 1, 2, 3].map(k => [p.p[(q * 4 + k) * 3], p.p[(q * 4 + k) * 3 + 1], p.p[(q * 4 + k) * 3 + 2]]);
    const inCell = v.every(c => c[0] >= x && c[0] <= x + 1 && c[1] >= y && c[1] <= y + 1 && c[2] >= z && c[2] <= z + 1 && c[sel[0]] === sel[1]);
    if (!inCell) continue;
    let sky = 0, blk = 0;
    for (let k = 0; k < 4; k++) { sky += p.l[(q * 4 + k) * 2]; blk += p.l[(q * 4 + k) * 2 + 1]; }
    return { sky: sky / 4, blk: blk / 4 };
  }
  throw new Error(`no ${dir} face at ${x},${y},${z}`);
}

const lightKinds = { ...kinds, torch: { model: 'torch', nonCube: true } };

test('a floor open to the sky takes full sky light and no block light', async () => {
  const w = worker(['stone'], kinds);
  w.set('0,0,0', layer(1, 0));
  const parts = (await w.meshes()).get('0,0,0');
  assert.deepEqual(lightOf(parts, 8, 0, 8), { sky: 255, blk: 0 });
});

test('sky light fades one level per block under a roof', async () => {
  const w = worker(['stone'], kinds);
  w.set('0,0,0', (c, put) => {
    for (let z = 0; z < 16; z++) for (let x = 0; x < 16; x++) { put(x, 0, z, 1); if (x >= 8) put(x, 3, z, 1); }
  });
  const parts = (await w.meshes()).get('0,0,0');
  const at = x => lightOf(parts, x, 0, 8).sky;
  assert.equal(at(2), 255);
  assert.ok(at(9) < at(2) && at(9) > at(13) && at(13) > 0, `${at(2)} ${at(9)} ${at(13)}`);
});

test('a torch lights the floor around it, less with distance, in a dark room', async () => {
  const w = worker(['stone', 'torch'], lightKinds);
  w.set('0,0,0', (c, put) => {
    for (let z = 0; z < 16; z++) for (let x = 0; x < 16; x++) { put(x, 0, z, 1); put(x, 4, z, 1); }
    put(8, 1, 8, 2);
  });
  const parts = (await w.meshes()).get('0,0,0');
  const near = lightOf(parts, 8, 0, 8), mid = lightOf(parts, 11, 0, 8), far = lightOf(parts, 14, 0, 8);
  assert.equal(near.sky, 0);
  assert.ok(near.blk > mid.blk && mid.blk > far.blk && far.blk > 0, `${near.blk} ${mid.blk} ${far.blk}`);
  assert.ok(near.blk >= 13 * 17);
});

test('a roof that lands later darkens the sub-chunk below it', async () => {
  const w = worker(['stone'], kinds);
  w.set('0,0,0', layer(1, 0));
  assert.equal(lightOf((await w.meshes()).get('0,0,0'), 8, 0, 8).sky, 255);
  w.set('0,1,0', layer(1, 0));
  const m = await w.meshes();
  assert.equal(lightOf(m.get('0,0,0'), 8, 0, 8).sky, 0);
});

test('a sub-chunk that stays open is meshed once, not again for every neighbour above it', async () => {
  const w = worker(['stone'], kinds);
  w.set('0,0,0', layer(1, 0));
  await w.meshes();
  w.set('0,1,0', (c, put) => put(3, 3, 3, 1));
  await w.meshes();
  assert.ok(w.meshed('0,0,0') <= 2, `meshed ${w.meshed('0,0,0')} times`);
});

const grassBlock = {
  'minecraft:grass_block': { model: 'cube', tint: 'grass', up: { uv: [0, 0, 1, 1], tinted: true }, down: face, side: face, north: face, south: face, east: face, west: face },
  'minecraft:water': { model: 'liquid', tint: 'water', up: { uv: [0, 0, 1, 1], tinted: true }, down: face, side: face, north: face, south: face, east: face, west: face },
};
const biomeEntries = [{ id: 1, grass: [1, 0, 0], foliage: [0, 1, 0], water: [0, 0, 1], alpha: .5 }];

function topColour(parts) {
  const p = parts.find(q => q.k === 0 || q.k === 1);
  for (let q = 0; q < p.p.length / 12; q++) if (p.p[q * 12 + 1] === 6) return [...p.c.slice(q * 16, q * 16 + 4)];
  throw new Error('no top face');
}

test('grass takes its biome colour once the biome and its table are known', async () => {
  const w = worker(['grass_block'], kinds, { blocks: grassBlock, tints: { grass: [.1, .8, .1] } });
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  const plain = topColour((await w.meshes()).get('0,0,0'));
  assert.deepEqual(plain.map(v => +v.toFixed(2)), [.1, .8, .1, 1]);
  w.biomeTable(biomeEntries);
  w.biome(0, 0, 1);
  const tinted = topColour((await w.meshes()).get('0,0,0'));
  assert.deepEqual(tinted, [1, 0, 0, 1]);
});

test('a biome border blends over the blocks near it', async () => {
  const w = worker(['grass_block'], kinds, { blocks: grassBlock, tints: { grass: [.1, .8, .1] } });
  w.biomeTable([...biomeEntries, { id: 2, grass: [0, 0, 1], foliage: [0, 1, 0], water: [0, 0, 1], alpha: .5 }]);
  w.biome(0, 0, 1);
  w.biome(1, 0, 2);
  w.set('0,0,0', (c, put) => { put(15, 5, 5, 1); put(0, 5, 5, 1); });
  const parts = (await w.meshes()).get('0,0,0');
  const colourAt = x => {
    const p = parts.find(q => q.k === 0);
    for (let q = 0; q < p.p.length / 12; q++) if (p.p[q * 12] >= x && p.p[q * 12] <= x + 1 && p.p[q * 12 + 1] === 6) return [...p.c.slice(q * 16, q * 16 + 3)];
  };
  const edge = colourAt(15), inside = colourAt(0);
  assert.ok(edge[2] > 0 && edge[0] > 0, `edge ${edge}`);
  assert.deepEqual(inside.map(v => +v.toFixed(2)), [1, 0, 0]);
});

test('water takes its biome opacity', async () => {
  const w = worker(['water'], kinds, { blocks: grassBlock, waterAlpha: .65 });
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  assert.equal(+topColourAny(await w.meshes()).toFixed(2), .65);
  w.biomeTable(biomeEntries);
  w.biome(0, 0, 1);
  assert.equal(topColourAny(await w.meshes()), .5);
});

function topColourAny(m) {
  const p = m.get('0,0,0').find(q => q.k === 1);
  return p.c[3];
}

test('fire is drawn as crossed full-bright flame planes, not a cube or nothing', async () => {
  for (const name of ['fire', 'soul_fire']) {
    const w = worker([name], kinds);
    w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
    const parts = (await w.meshes()).get('0,0,0');
    assert.equal(quads(parts), 4, `${name}: two planes, both sides`);
    for (const p of parts) {
      assert.ok(p.l.every(v => v === 255), `${name} is full bright`);
      for (let i = 0; i < p.p.length; i += 3) {
        assert.ok(p.p[i] >= 5 && p.p[i] <= 6 && p.p[i + 1] >= 5 && p.p[i + 1] <= 6 && p.p[i + 2] >= 5 && p.p[i + 2] <= 6);
      }
    }
  }
});

test('a campfire is logs and flames, and an unlit one has no flames', async () => {
  const counts = [];
  for (const state of ['campfire@south,1', 'campfire@south,0']) {
    const w = worker([state], kinds);
    w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
    counts.push(quads((await w.meshes()).get('0,0,0')));
  }
  assert.ok(counts[1] > 6 && counts[0] > counts[1], `${counts}`);
});

for (const name of ['hopper', 'cauldron', 'composter', 'anvil', 'scaffolding']) {
  test(`${name} is drawn in its own shape inside its cell`, async () => {
    const w = worker([name], kinds);
    w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
    const parts = (await w.meshes()).get('0,0,0');
    const n = quads(parts);
    assert.ok(name === 'scaffolding' ? n === 6 : n > 6, `${n} quads`);
    for (const p of parts) for (let a = 0; a < 3; a++) {
      assert.ok(p.box[a] >= 5 && p.box[a + 3] <= 6, `leaves the cell: ${p.box}`);
    }
  });
}

test('an open-topped block has no lid', async () => {
  const w = worker(['composter'], kinds);
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  const parts = (await w.meshes()).get('0,0,0');
  // Upward quads at the top edge must leave the middle of the cell open.
  for (const p of parts) for (let q = 0; q < p.p.length; q += 12) {
    const v = [0, 1, 2, 3].map(k => [p.p[q + 3 * k], p.p[q + 3 * k + 1], p.p[q + 3 * k + 2]]);
    if (!v.every(c => c[1] === 6)) continue;
    const xs = v.map(c => c[0]), zs = v.map(c => c[2]);
    assert.ok(!(Math.min(...xs) < 5.5 && Math.max(...xs) > 5.5 && Math.min(...zs) < 5.5 && Math.max(...zs) > 5.5), 'a face covers the opening');
  }
});

// Until the atlas arrives every block is a flat colour, and the shapes that
// need no texture still apply: dust drawn as a cube would be a solid block.
for (const [name, height] of [['redstone_wire', 1], ['chest', 14], ['bed', 9], ['farmland', 15], ['grass_path', 15], ['soul_sand', 14], ['cactus', 16]]) {
  test(`${name} keeps its shape with no atlas`, async () => {
    const w = worker([name], kinds, { noAtlas: true });
    w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
    const parts = (await w.meshes()).get('0,0,0');
    const top = Math.max(...parts.map(p => p.box[4])), west = Math.min(...parts.map(p => p.box[0]));
    assert.ok(Math.abs(top - (5 + height / 16)) < 1e-6, `top at ${top}`);
    if (name === 'cactus') assert.ok(Math.abs(west - (5 + 1 / 16)) < 1e-6, `west face at ${west}`);
  });
}

// Distinct tiles per face, so a test can tell which picture a plane took.
const railBlock = { model: 'cube', up: { uv: [1, 0, 0, 0] }, down: { uv: [2, 0, 0, 0] }, side: { uv: [2, 0, 0, 0] }, tint: '' };
const railKinds = Object.fromEntries(['rail', 'golden_rail', 'ladder'].map(n => [n, { model: 'cube', nonCube: true }]));
const flatWorker = name => {
  const base = name.split('@')[0];
  return worker([name, 'stone'], { ...railKinds, stone: { model: 'cube' } }, { blocks: { ['minecraft:' + base]: railBlock }, tiles: { '1,0,0,0': 1, '2,0,0,0': 2 } });
};
// The front quad's four corners, relative to the cell, and its texture layer.
async function plane(name) {
  const w = flatWorker(name);
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  const [p, ...rest] = (await w.meshes()).get('0,0,0');
  assert.equal(rest.length, 0);
  assert.equal(quads([p]), 2, 'one plane, seen from both sides');
  return { at: [0, 1, 2, 3].map(k => [p.p[3 * k] - 5, p.p[3 * k + 1] - 5, p.p[3 * k + 2] - 5]), uv: [0, 1, 2, 3].map(k => [p.u[3 * k], p.u[3 * k + 1]]), layer: p.u[2] };
}

test('a flat rail lies a sixteenth above the floor, running north-south', async () => {
  const r = await plane('rail@0');
  assert.deepEqual(r.at, [[0, 1 / 16, 1], [1, 1 / 16, 1], [1, 1 / 16, 0], [0, 1 / 16, 0]]);
  assert.equal(r.layer, 2);
});

test('an east-west rail is the same picture turned a quarter', async () => {
  assert.deepEqual((await plane('rail@1')).at, [[0, 1 / 16, 0], [0, 1 / 16, 1], [1, 1 / 16, 1], [1, 1 / 16, 0]]);
});

test('a curved rail takes the turned picture, and joins south and west when turned once', async () => {
  const r = await plane('rail@7');
  assert.equal(r.layer, 1);
  // The picture's bottom edge (south as drawn) is now on the west side.
  assert.deepEqual(r.at.slice(0, 2).map(v => v[0]), [0, 0]);
});

// Mirrored, every curve would join the wrong two sides while its corners stayed put.
test('a curve keeps the picture the right way round: west to the left, north at the top', async () => {
  const r = await plane('rail@6');
  assert.deepEqual(r.uv, r.at.map(([x, , z]) => [x, z]));
});

for (const [dir, axis, end] of [[2, 0, 1], [3, 0, 0], [4, 2, 0], [5, 2, 1]]) {
  test(`rail_direction ${dir} climbs one block towards its high end`, async () => {
    for (const v of (await plane(`rail@${dir}`)).at) assert.equal(v[1], v[axis] === end ? 17 / 16 : 1 / 16, String(v));
  });
}

test('a powered rail takes the lit picture and an unpowered one does not', async () => {
  assert.equal((await plane('golden_rail@1p')).layer, 1);
  assert.equal((await plane('golden_rail@1')).layer, 2);
});

for (const [facing, axis, at] of [[2, 2, 15], [3, 2, 1], [4, 0, 15], [5, 0, 1]]) {
  test(`a ladder with facing_direction ${facing} hangs on its wall`, async () => {
    const l = await plane(`ladder@${facing}`);
    for (const v of l.at) assert.equal(v[axis], at / 16, String(v));
    assert.deepEqual(l.at.map(v => v[1]), [0, 0, 1, 1]);
  });
}

test('a ladder with no state in its name is still drawn', async () => {
  for (const v of (await plane('ladder')).at) assert.equal(v[2], 15 / 16);
});

// The box around everything drawn for one block, relative to its cell.
async function extent(name) {
  const base = name.split('@')[0], table = base === 'iron_chain' ? 'chain' : base;
  const w = worker([name], { [base]: { model: 'cube', nonCube: true } }, { blocks: { ['minecraft:' + table]: railBlock } });
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  const parts = (await w.meshes()).get('0,0,0');
  return Array.from(parts[0].box, v => Math.round((v - 5) * 160) / 10);
}

test('a standing lantern sits on the floor and a hanging one reaches the ceiling', async () => {
  assert.deepEqual(await extent('lantern@0'), [5, 0, 5, 11, 11, 11]);
  assert.deepEqual(await extent('soul_lantern@1'), [5, 1, 5, 11, 16, 11]);
});

test('a chain runs along its axis, under the name the server or the pack gives it', async () => {
  const thin = 6.9, far = 9.1;
  assert.deepEqual(await extent('chain@y'), [thin, 0, thin, far, 16, far]);
  assert.deepEqual(await extent('iron_chain@x'), [0, thin, thin, 16, far, far]);
  assert.deepEqual(await extent('iron_chain@z'), [thin, thin, 0, far, far, 16]);
});

// The wide end is the base plate of an end rod and the head of a lightning rod.
for (const [name, want] of [
  ['end_rod@1', [6, 0, 6, 10, 16, 10]], ['end_rod@2', [6, 6, 0, 10, 10, 16]],
  ['lightning_rod@1', [6, 0, 6, 10, 16, 10]], ['waxed_copper_lightning_rod@5', [0, 6, 6, 16, 10, 10]],
]) {
  test(`${name} fills the line it points along`, async () => assert.deepEqual(await extent(name), want));
}

test('an end rod and a lightning rod read facing_direction differently', async () => {
  // Value 2 puts the end rod's base on the north side and the lightning rod's
  // head there.
  const wideAt = async name => {
    const w = worker([name], { [name.split('@')[0]]: { model: 'cube', nonCube: true } }, { blocks: { ['minecraft:' + name.split('@')[0]]: railBlock } });
    w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
    const [p] = (await w.meshes()).get('0,0,0');
    const zs = [];
    for (let i = 0; i < p.p.length; i += 3) if (Math.abs(p.p[i] - 5 - 6 / 16) < 1e-4) zs.push(p.p[i + 2] - 5);
    return zs.reduce((a, b) => a + b, 0) / zs.length;
  };
  assert.ok(await wideAt('end_rod@2') < .5);
  assert.ok(await wideAt('lightning_rod@2') < .5);
  assert.ok(await wideAt('end_rod@3') > .5);
});

test('bars the table has no model for are drawn from their boxes', async () => {
  const w = worker(['copper_bars@7,0,7,9,16,9'], { copper_bars: { model: 'cube', nonCube: true } });
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  assert.equal(quads((await w.meshes()).get('0,0,0')), 6);
});

test('two panes in a run draw no face where they meet', async () => {
  const names = ['glass_pane@7,0,7,9,16,9;9,0,7,16,16,9', 'glass_pane@7,0,7,9,16,9;0,0,7,7,16,9'];
  const w = worker(names, { glass_pane: { model: 'pane', nonCube: true } });
  w.set('0,0,0', (c, put) => { put(5, 5, 5, 1); put(6, 5, 5, 2); });
  const [p] = (await w.meshes()).get('0,0,0');
  for (let q = 0; q < p.p.length; q += 12) assert.ok(![0, 3, 6, 9].every(k => p.p[q + k] === 6), 'a face on the shared plane');
});

// Every face of the block points at one tile, so only the geometry is read.
async function corners(name) {
  const base = name.split('@')[0];
  const blk = { ...railBlock, north: railBlock.up, south: railBlock.up, east: railBlock.down, west: railBlock.down };
  const w = worker([name], { [base]: { model: 'cube' } }, { blocks: { ['minecraft:' + base]: blk } });
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  const out = [];
  for (const p of (await w.meshes()).get('0,0,0')) for (let i = 0; i < p.p.length; i += 3) out.push([p.p[i] - 5, p.p[i + 1] - 5, p.p[i + 2] - 5]);
  return out;
}
const mean = (pts, k) => pts.reduce((n, v) => n + v[k], 0) / pts.length;
// The corners further than the base plate reaches from the mount: the handle.
const handle = (pts, k, from) => pts.filter(v => Math.abs(v[k] - from) > 4 / 16);

test('a wall lever points up when off and down when on', async () => {
  // Facing north it is mounted on the south side of its cell.
  const off = handle(await corners('lever@north,0'), 2, 1), on = handle(await corners('lever@north,1'), 2, 1);
  assert.ok(off.length && on.length);
  assert.ok(mean(off, 1) > .5, `off at ${mean(off, 1)}`);
  assert.ok(mean(on, 1) < .5, `on at ${mean(on, 1)}`);
});

test('a lever stands off the side it is mounted on', async () => {
  for (const [way, axis, mount] of [['up_north_south,0', 1, 0], ['down_north_south,0', 1, 1], ['east,0', 0, 0], ['west,0', 0, 1]]) {
    const pts = await corners('lever@' + way);
    assert.ok(Math.abs(mean(pts, axis) - mount) < .45, `${way}: ${mean(pts, axis)}`);
    for (const v of pts) assert.ok(v.every(c => c > -1e-4 && c < 1 + 1e-4), `${way} leaves its cell: ${v}`);
  }
});

test('a standing bell has its posts across the way it faces', async () => {
  const spread = async (name, k) => { const pts = await corners(name); return Math.max(...pts.map(v => v[k])) - Math.min(...pts.map(v => v[k])); };
  assert.equal(await spread('bell@standing,0', 0), 1);
  assert.equal(await spread('bell@standing,1', 2), 1);
  assert.equal(await spread('bell@hanging,0', 0), .5);
});

test('a grindstone hung from a ceiling is the standing one upside down', async () => {
  const floor = await corners('grindstone@standing,2'), ceiling = await corners('grindstone@hanging,2');
  assert.equal(Math.max(...floor.map(v => v[1])), 1);
  assert.equal(Math.min(...floor.map(v => v[1])), 0);
  assert.ok(Math.abs(mean(floor, 1) + mean(ceiling, 1) - 1) < 1e-4);
});

test('a button is drawn although the table has no model for it', async () => {
  const w = worker(['stone_button@5,0,6,11,2,10'], { stone_button: { model: 'cube', nonCube: true } });
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  assert.equal(quads((await w.meshes()).get('0,0,0')), 6);
});

// The quads of one block with each face's tile told apart: layer 1 is the
// lever's handle, layer 2 the stone of its base.
async function faces(name) {
  const base = name.split('@')[0];
  const blk = { ...railBlock, north: railBlock.up, south: railBlock.up, east: railBlock.down, west: railBlock.down, side: railBlock.up };
  const w = worker([name], { [base]: { model: 'cube' } }, { blocks: { ['minecraft:' + base]: blk }, tiles: { '1,0,0,0': 1, '2,0,0,0': 2 } });
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  const out = [];
  for (const p of (await w.meshes()).get('0,0,0')) for (let q = 0; q < p.p.length / 3; q += 4) {
    const at = [0, 1, 2, 3].map(k => [0, 1, 2].map(a => p.p[3 * (q + k) + a] - 5));
    const uv = [0, 1, 2, 3].map(k => [p.u[3 * (q + k)] * 16, p.u[3 * (q + k) + 1] * 16]);
    out.push({ at, uv, layer: p.u[3 * q + 2] });
  }
  return out;
}
const points = quadList => quadList.flatMap(q => q.at);
const cropOf = q => [Math.min(...q.uv.map(v => v[0])), Math.min(...q.uv.map(v => v[1])), Math.max(...q.uv.map(v => v[0])), Math.max(...q.uv.map(v => v[1]))].map(Math.round);
const touches = (pts, axis, end) => pts.some(v => Math.abs(v[axis] - end) < 1e-4);

// [axis, sign] the handle of an unpowered lever leans to.
for (const [way, axis, sign] of [
  ['up_north_south', 2, 1], ['up_east_west', 0, 1], ['down_north_south', 2, 1], ['down_east_west', 0, 1],
  ['north', 1, 1], ['east', 1, 1], ['south', 1, 1], ['west', 1, 1],
]) {
  test(`an unpowered ${way} lever leans one way and a powered one the other`, async () => {
    const lean = async open => mean(points((await faces(`lever@${way},${open}`)).filter(q => q.layer === 1)), axis) - .5;
    assert.ok(sign * await lean(0) > .1, `off ${await lean(0)}`);
    assert.ok(sign * await lean(1) < -.1, `on ${await lean(1)}`);
  });
}

test('a lever takes the stick from its own tile and its base from the stone', async () => {
  const all = await faces('lever@up_north_south,0');
  const crops = layer => [...new Set(all.filter(q => q.layer === layer).map(q => cropOf(q).join(',')))].sort();
  assert.deepEqual(crops(1), ['7,6,9,16', '7,6,9,8']);
  assert.deepEqual(crops(2), ['0,13,8,16', '5,4,11,12']);
});

// The face of the cell a side-mounted piece reaches to, by direction.
for (const [d, axis, end] of [[0, 2, 0], [1, 0, 1], [2, 2, 1], [3, 0, 0]]) {
  test(`a bell on a wall reaches its support for direction ${d}`, async () => {
    const pts = points(await faces(`bell@side,${d}`));
    assert.ok(touches(pts, axis, end), 'does not reach the wall');
    assert.ok(!touches(pts, axis, 1 - end), 'reaches the far side');
  });
  // The wheel fills the depth, so the support is the side the legs touch: they
  // stand wider apart than the wheel.
  test(`a grindstone on a wall has its legs on its support for direction ${d}`, async () => {
    const pts = points(await faces(`grindstone@side,${d}`));
    const widest = at => Math.min(...pts.filter(v => Math.abs(v[axis] - at) < 1e-4).map(v => v[2 - axis]));
    assert.equal(widest(end), .125);
    assert.equal(widest(1 - end), .25);
  });
  test(`a bell between two walls spans its axis for direction ${d}`, async () => {
    const pts = points(await faces(`bell@multiple,${d}`));
    assert.ok(touches(pts, axis, 0) && touches(pts, axis, 1));
    assert.ok(!touches(pts, 2 - axis, 0) && !touches(pts, 2 - axis, 1));
  });
  test(`a standing bell and grindstone turn with direction ${d}`, async () => {
    const width = async (name, k) => { const v = points(await faces(`${name}@standing,${d}`)).map(p => p[k]); return Math.max(...v) - Math.min(...v); };
    // The bell's posts are a block apart across the way it faces; the
    // grindstone's wheel is deeper than its two legs are wide.
    assert.equal(await width('bell', 2 - axis), 1);
    assert.ok(await width('grindstone', axis) <= .75 && await width('grindstone', 2 - axis) <= .75);
    assert.ok(Math.abs(await width('grindstone', 2 - axis) - .75) < 1e-4);
  });
}

test('each brewing slot shows a bottle on its own arm and a hook when empty', async () => {
  // Where each arm ends, east then north-west then south-west.
  const ends = [[16, 8], [8 - 4 * Math.SQRT2, 8 - 4 * Math.SQRT2], [8 - 4 * Math.SQRT2, 8 + 4 * Math.SQRT2]];
  for (const slots of ['100', '010', '001']) {
    const all = await faces(`brewing_stand@${slots}`);
    ends.forEach(([x, z], i) => {
      const arm = all.find(q => q.at.some(v => Math.abs(v[0] - x / 16) < 1e-4 && Math.abs(v[2] - z / 16) < 1e-4));
      assert.deepEqual(cropOf(arm), slots[i] === '1' ? [0, 0, 8, 16] : [8, 0, 16, 16], `${slots} arm ${i}`);
    });
  }
});

// A crop table with a tile per stage, so the layer says which was taken.
async function cropMesh(name, stages) {
  const base = name.split('@')[0];
  const blk = { ...railBlock, stages: stages.map(n => ({ uv: [n, 9, 0, 0] })) };
  const tiles = Object.fromEntries(stages.map(n => [n + ',9,0,0', 10 + n]));
  const w = worker([name], { [base]: { model: 'cross' } }, { blocks: { ['minecraft:' + base]: blk }, tiles });
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  return (await w.meshes()).get('0,0,0')[0];
}

test('a crop is four planes in a # sunk into its farmland, showing its stage', async () => {
  const p = await cropMesh('wheat@6', [0, 1, 2, 3, 4, 5, 6, 7]);
  assert.equal(quads([p]), 8, 'four planes, each from both sides');
  assert.equal(p.u[2], 16);
  assert.ok(Math.abs(p.box[1] - (5 - 1 / 16)) < 1e-6 && Math.abs(p.box[4] - (6 - 1 / 16)) < 1e-6, String(p.box));
  for (let q = 0; q < p.p.length; q += 12) {
    const flat = k => [0, 3, 6, 9].every(i => p.p[q + i + k] === p.p[q + k]);
    const k = flat(0) ? 0 : 2;
    assert.ok([5.25, 5.75].includes(p.p[q + k]), `plane at ${p.p[q + k]}`);
  }
});

test('a crop stands the right way up on the block it grows in', async () => {
  for (const [name, sunk] of [['wheat@7', 1 / 16], ['carrots@7', 1 / 16], ['nether_wart@3', 2 / 16]]) {
    const p = await cropMesh(name, [0, 1, 2, 3, 4, 5, 6, 7]);
    assert.ok(Math.abs(p.box[1] - (5 - sunk)) < 1e-6, `${name} ${p.box}`);
    for (let v = 0; v < p.p.length / 3; v++) {
      // The picture's first row is its top.
      const top = p.p[3 * v + 1] - p.box[1] > .5;
      assert.equal(p.u[3 * v + 1], top ? 0 : 1, `${name} vertex ${v}`);
    }
  }
});

test('the root crops spread four pictures over eight growth values', async () => {
  const seen = [];
  for (let g = 0; g < 8; g++) seen.push((await cropMesh(`carrots@${g}`, [0, 1, 2, 3])).u[2] - 10);
  assert.deepEqual(seen, [0, 0, 1, 1, 2, 2, 2, 3]);
});
// The quads of a growing plant, every face and stage on a tile of its own:
// stages from layer 10, the faces up, down, north, side from 1.
async function plantMesh(name, stages = 2) {
  const base = name.split('@')[0];
  const face = n => ({ uv: [n, 9, 0, 0] });
  const blk = { ...railBlock, up: face(1), down: face(2), north: face(3), side: face(4), east: face(5), south: face(6),
    stages: Array.from({ length: stages }, (_, n) => face(10 + n)) };
  const tiles = Object.fromEntries([1, 2, 3, 4, 5, 6, ...Array.from({ length: stages }, (_, n) => 10 + n)].map(n => [n + ',9,0,0', n]));
  const w = worker([name], { [base]: { model: 'cube', nonCube: true } }, { blocks: { ['minecraft:' + base]: blk }, tiles });
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  const meshes = (await w.meshes()).get('0,0,0') || [];
  const out = [];
  for (const p of meshes) for (let q = 0; q < p.p.length / 3; q += 4) {
    const at = [0, 1, 2, 3].map(k => [0, 1, 2].map(a => p.p[3 * (q + k) + a] - 5));
    const uv = [0, 1, 2, 3].map(k => [p.u[3 * (q + k)] * 16, p.u[3 * (q + k) + 1] * 16]);
    out.push({ at, uv, layer: p.u[3 * q + 2], col: [...p.c.slice(3 * q, 3 * q + 3)] });
  }
  return out;
}
const layers = list => [...new Set(list.map(q => q.layer))].sort((a, b) => a - b);
const pixels = (list, axis) => { const v = points(list).map(p => p[axis]); return [Math.min(...v), Math.max(...v)].map(n => Math.round(n * 16)); };

test('a stem grows taller and turns from green to yellow', async () => {
  for (const kind of ['melon_stem', 'pumpkin_stem']) {
    let last;
    for (let g = 0; g < 8; g++) {
      const q = await plantMesh(`${kind}@${g},0`);
      assert.deepEqual(layers(q), [10], 'the standing picture');
      assert.deepEqual(pixels(q, 1), [-1, 2 * g + 1], `${kind} ${g}`);
      // As much of the picture as it is tall, from the top.
      assert.equal(Math.round(Math.max(...q[0].uv.map(v => v[1])) - Math.min(...q[0].uv.map(v => v[1]))), 2 * g + 2);
      const redness = q[0].col[0] / q[0].col[1];
      assert.ok(g === 0 || redness > last, `${kind} ${g} ${q[0].col}`);
      last = redness;
    }
  }
});

test('a stem with a fruit reaches to the side the fruit is on', async () => {
  for (const [facing, axis, end] of [[2, 2, 0], [3, 2, 1], [4, 0, 0], [5, 0, 1]]) {
    const q = await plantMesh(`melon_stem@7,${facing}`);
    assert.deepEqual(layers(q), [10, 11], 'the stalk and the bent picture');
    const arm = q.filter(f => f.layer === 11);
    // The bent picture's left edge is the end that meets the fruit.
    const tips = arm.flatMap(f => f.at.filter((_, i) => f.uv[i][0] < 1));
    assert.ok(tips.every(v => Math.abs(v[axis] - end) < 1e-4), `${facing}: ${JSON.stringify(tips)}`);
    assert.deepEqual(pixels(q.filter(f => f.layer === 10), 1), [-1, 7]);
  }
});

test('a torchflower crop opens its second picture halfway', async () => {
  for (let g = 0; g < 8; g++) assert.deepEqual(layers(await plantMesh(`torchflower_crop@${g}`)), [g < 4 ? 10 : 11], `${g}`);
});

test('a sweet berry bush shows the picture for its age', async () => {
  for (const [g, layer] of [[0, 2], [1, 1], [2, 3], [3, 5], [7, 5]]) {
    assert.deepEqual(layers(await plantMesh(`sweet_berry_bush@${g}`)), [layer], `${g}`);
  }
});

test('a pitcher plant sprouts from its pod and then grows into the cell above', async () => {
  // Four lower pictures then two upper ones.
  const pod = [1, 2, 3];
  assert.deepEqual(layers(await plantMesh('pitcher_crop@0,0', 6)), pod);
  for (let g = 1; g <= 4; g++) assert.deepEqual(layers(await plantMesh(`pitcher_crop@${g},0`, 6)), [...pod, 9 + g], `${g}`);
  assert.equal((await plantMesh('pitcher_crop@2,1', 6)).length, 0);
  for (const g of [3, 4]) assert.deepEqual(layers(await plantMesh(`pitcher_crop@${g},1`, 6)), [11 + g], `upper ${g}`);
});

test('an atlas from before the stages still draws a grown pitcher plant and a stem', async () => {
  assert.deepEqual(layers(await plantMesh('pitcher_crop@4,0', 0)), [1, 2, 3, 6]);
  assert.deepEqual(layers(await plantMesh('pitcher_crop@4,1', 0)), [5]);
  assert.deepEqual(layers(await plantMesh('melon_stem@7,4', 0)), [4]);
  assert.deepEqual(layers(await plantMesh('melon_stem@7,4', 1)), [10]);
});

test('a cocoa pod swells with age and hangs on the log it faces', async () => {
  const wide = [];
  for (let age = 0; age < 3; age++) {
    const q = await plantMesh(`cocoa@${age},0`, 3);
    assert.deepEqual(layers(q), [10 + age]);
    wide.push(pixels(q, 0)[1] - pixels(q, 0)[0]);
  }
  assert.deepEqual(wide, [4, 6, 8]);
  for (const [dir, axis, end] of [[0, 2, 16], [1, 0, 0], [2, 2, 0], [3, 0, 16]]) {
    const span = pixels(await plantMesh(`cocoa@1,${dir}`, 3), axis);
    assert.ok(span.includes(end) && !span.includes(16 - end), `${dir}: ${span}`);
  }
});

test('a chorus flower is a whole block that changes once spent', async () => {
  for (const [age, layer] of [[0, 10], [4, 10], [5, 11]]) {
    const q = await plantMesh(`chorus_flower@${age}`);
    assert.deepEqual(layers(q), [layer], `${age}`);
    assert.deepEqual([pixels(q, 0), pixels(q, 1), pixels(q, 2)], [[0, 16], [0, 16], [0, 16]]);
  }
});

test('a lily pad lies flat on the water, tinted green', async () => {
  const w = worker(['waterlily'], { waterlily: { model: 'cross', nonCube: true } });
  w.set('0,0,0', (c, put) => put(5, 5, 5, 1));
  const [p] = (await w.meshes()).get('0,0,0');
  assert.equal(quads([p]), 2);
  assert.ok(p.box[4] - 5 < .05 && p.box[3] - p.box[0] === 1);
  assert.ok(p.c[1] > p.c[0] * 3, `colour ${[...p.c.slice(0, 3)]}`);
});

test('a wall sign hangs on the wall behind the way it faces', async () => {
  for (const [facing, axis, at] of [[3, 2, 0], [2, 2, 1], [5, 0, 0], [4, 0, 1]]) {
    const pts = await corners(`wall_sign@${facing}`);
    assert.ok(Math.abs(mean(pts, axis) - (at ? 1 - .75 / 16 : .75 / 16)) < 1e-4, `${facing}: ${mean(pts, axis)}`);
  }
});

test('a standing sign turns in sixteenths and keeps its board above its post', async () => {
  const wide = async (d, k) => { const pts = await corners(`standing_sign@${d}`); return Math.max(...pts.map(v => v[k])) - Math.min(...pts.map(v => v[k])); };
  assert.ok(Math.abs(await wide(0, 0) - 1) < 1e-4);
  assert.ok(Math.abs(await wide(4, 2) - 1) < 1e-4);
  assert.ok((await wide(2, 0)) < .85, 'a diagonal board spans less of each axis');
});

test('a head sits on the floor or against its wall', async () => {
  assert.ok(Math.max(...(await corners('zombie_head@1')).map(v => v[1])) === .5);
  assert.ok(Math.min(...(await corners('zombie_head@3')).map(v => v[2])) < 1e-4);
});

test('a head the page draws from the pack leaves out its plain shape', async () => {
  const w = worker(['skeleton_skull@1'], { skeleton_skull: { model: 'cube', nonCube: true } });
  w.set('0,0,0', (c, put) => { put(5, 5, 5, 1); put(8, 5, 5, 1); });
  const before = quads((await w.meshes()).get('0,0,0'));
  w.art('0,0,0', [(5 << 8) | (5 << 4) | 5]);
  assert.equal(quads((await w.meshes()).get('0,0,0')), before / 2);
  w.art('0,0,0', []);
  assert.equal(quads((await w.meshes()).get('0,0,0')), before);
});

test('state-shaped blocks are models, not cubes', async () => {
  const names = ['bed@0,1', 'chest@south', 'campfire@south,1', 'red_candle@3,0', 'amethyst_cluster@down',
    'pointed_dripstone@tip,1', 'conduit', 'big_dripleaf@1', 'azalea'];
  const models = Object.fromEntries(names.map(n => [n.split('@')[0], { model: 'cube' }]));
  const wool = Object.fromEntries(['white', 'red', 'blue'].map((c, i) => ['minecraft:' + c + '_wool', { ...model('cube'), side: { uv: [i + 1, 0, 1, 1] } }]));
  for (const [i, name] of names.entries()) {
    const w = worker(names, models, { blocks: wool });
    w.set('0,0,0', (_, put) => put(4, 4, 4, i + 1));
    const [part] = (await w.meshes()).get('0,0,0');
    const size = [0, 1, 2].map(a => Math.round((part.box[a + 3] - part.box[a]) * 16));
    // Crossed planes fill the cell too, so a cube is told by both.
    assert.ok(quads([part]) !== 6 || size.some(v => v !== 16), name);
    assert.ok(part.p.every(Number.isFinite), name);
  }
});

test('a bed takes the colour its block entity names', async () => {
  const wool = c => ({ ...model('cube'), side: { uv: [c, 0, 1, 1] } });
  const w = worker(['bed@0,0'], { bed: { model: 'cube' } }, {
    blocks: { 'minecraft:red_wool': wool(1), 'minecraft:blue_wool': wool(2), 'minecraft:white_wool': wool(3) },
    tiles: { '1,0,1,1': 1, '2,0,1,1': 2, '3,0,1,1': 3 },
  });
  const layers = async () => new Set((await w.meshes()).get('0,0,0')[0].u.filter((_, i) => i % 3 === 2));
  w.set('0,0,0', (_, put) => put(4, 4, 4, 1));
  assert.ok((await layers()).has(1));
  w.beds('0,0,0', [[(4 << 4 | 4) << 4 | 4, 11]]);
  const now = await layers();
  assert.ok(now.has(2) && !now.has(1));
});

test('an unlit candle or campfire gives no light', async () => {
  const brightest = async name => {
    const base = name.split('@')[0];
    const w = worker(['stone', name], { stone: { model: 'cube' }, [base]: { model: 'cube' } });
    w.set('0,0,0', (_, put) => {
      for (let x = 0; x < 16; x++) for (let z = 0; z < 16; z++) { put(x, 0, z, 1); put(x, 8, z, 1); }
      put(8, 1, 8, 2);
    });
    let max = 0;
    for (const p of (await w.meshes()).get('0,0,0')) for (let i = 1; i < p.l.length; i += 2) max = Math.max(max, p.l[i]);
    return max;
  };
  for (const name of ['campfire@south', 'red_candle@0']) {
    assert.ok(await brightest(name + ',1') > 0, name);
    assert.equal(await brightest(name + ',0'), 0, name);
  }
});
