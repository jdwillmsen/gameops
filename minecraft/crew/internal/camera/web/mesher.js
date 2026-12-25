// Sub-chunk mesher, run as a Web Worker so the page's frame loop never waits
// on it. Builds per-sub-chunk geometry with only the faces next to a
// non-opaque neighbour, the same technique prismarine-viewer's mesher uses; no
// code is copied. Colours arrive already converted to the renderer's working
// space, so this file needs no three.js.
'use strict';

const blocks = new Map(); // "cx,cy,cz" -> Uint16Array(4096)
// "cx,cz" -> the cy of every sub-chunk loaded in that column. All-air
// sub-chunks are never sent, so a missing one in a loaded column is air; only
// a column with nothing loaded is unknown.
const columns = new Map();
const dirty = new Set();
const infoCache = new Map();
const colorCache = new Map();
let mats = [];            // index = id - 1
// Ids a cell used before the server defined them. A material that arrives for
// one of these is the only kind that changes what is already meshed.
const missing = new Set();
let atlas = null;         // { table, tiles: {"u0,v0,u1,v1": layer}, tints: {kind: [r, g, b]} }
let epoch = 0;
let seq = 0;              // last message seq received from the page
let at = { x: 0, y: 70, z: 0 };
let scheduled = false;
// Sub-chunks whose light changed because of a neighbour's blocks. They are
// meshed again only once the queue is empty, so a replay that lands a column
// top-down meshes each chunk with the light it will keep instead of once per
// arrival.
const lightDirty = new Set();
// Sub-chunk -> the cells of the heads the page draws from the pack's art.
const artCells = new Map();
const bedColours = new Map(); // sub-chunk key -> Map(cell -> colour)
let biomeTable = null;    // Map id -> { grass, foliage, water: [r, g, b], alpha }
const biomeCols = new Map(); // "cx,cz" -> Uint16Array(256), indexed x * 16 + z
const tintCache = new Map(); // "cx,cz" -> blended colours, or null when unknown

const FACES = [ // name, dir, corners (ccw seen from outside, bottom-left first), shade
  { n: 'east',  d: [1, 0, 0],  c: [[1,0,1],[1,0,0],[1,1,0],[1,1,1]], s: .6 },
  { n: 'west',  d: [-1, 0, 0], c: [[0,0,0],[0,0,1],[0,1,1],[0,1,0]], s: .6 },
  { n: 'up',    d: [0, 1, 0],  c: [[0,1,1],[1,1,1],[1,1,0],[0,1,0]], s: 1 },
  { n: 'down',  d: [0, -1, 0], c: [[0,0,0],[1,0,0],[1,0,1],[0,0,1]], s: .5 },
  { n: 'south', d: [0, 0, 1],  c: [[0,0,1],[1,0,1],[1,1,1],[0,1,1]], s: .8 },
  { n: 'north', d: [0, 0, -1], c: [[1,0,0],[0,0,0],[0,1,0],[1,1,0]], s: .8 },
];
// Which block axis runs along a face's texture s (left to right) and t
// (bottom to top), and whether it grows that way, so a box that covers only
// part of a block shows the matching part of the texture.
for (const f of FACES) {
  const [c0, c1, , c3] = f.c;
  f.axis = f.d.findIndex(v => v !== 0);
  f.ax = [0, 1, 2].find(k => c0[k] !== c1[k]); f.sx = c1[f.ax] > c0[f.ax];
  f.ay = [0, 1, 2].find(k => c0[k] !== c3[k]); f.sy = c3[f.ay] > c0[f.ay];
}

// Stand-in shapes for blocks the engine builds itself: boxes as
// [x0,y0,z0,x1,y1,z1] in block units. Block state is not on the wire, so
// slabs are always the bottom half and stairs always rise towards +z.
const BOXES = {
  slab: [[0, 0, 0, 1, .5, 1]],
  stairs: [[0, 0, 0, 1, .5, 1], [0, .5, .5, 1, 1, 1]],
  torch: [[.4375, 0, .4375, .5625, .625, .5625]],
  layer: [[0, 0, 0, 1, .0625, 1]],
  fence: [[.375, 0, .375, .625, 1, .625], [0, .75, .4375, 1, .9375, .5625], [0, .375, .4375, 1, .5625, .5625]],
  wall: [[.25, 0, .25, .75, 1, .75], [0, 0, .3125, 1, .8125, .6875]],
  pane: [[.4375, 0, 0, .5625, 1, 1]],
  door: [[0, 0, 0, 1, 1, .1875]],
};
const FULL = [[0, 0, 0, 1, 1, 1]];
const WHITE = [1, 1, 1];

// Names the page draws blended. The wire only marks water and ice as
// translucent; glass blocks arrive as opaque, but drawing them that way would
// hide everything behind them.
const BLENDED = /^(water|flowing_water|ice|frosted_ice|glass|tinted_glass|glass_pane|[a-z_]+_stained_glass|[a-z_]+_stained_glass_pane)$/;
// Leaves are alpha-tested, so a hole in one shows what is behind it. Faces
// between two leaf blocks are therefore kept, or the holes open onto the sky.
const LEAVES = /_leaves$/;
// Blocks the table calls cubes but the game draws smaller: a path or farmland
// top below the edge, a chest inset from every side, a bed knee-high, redstone
// dust a decal. Boxes are in sixteenths so they read like the game's models.
const inset = (x0, y0, z0, x1, y1, z1) => [[x0 / 16, y0 / 16, z0 / 16, x1 / 16, y1 / 16, z1 / 16]];
// Four walls, side to side on x, over a floor: the hollow shape of a hopper's
// bowl, a cauldron or a composter.
const open = (wall, y0, y1) => [
  ...inset(0, y0, 0, wall, y1, 16), ...inset(16 - wall, y0, 0, 16, y1, 16),
  ...inset(wall, y0, 0, 16 - wall, y1, wall), ...inset(wall, y0, 16 - wall, 16 - wall, y1, 16),
];
// Block state is not on the wire, so an anvil faces one way and a hopper's
// spout always points down.
const ANVIL = [...inset(2, 0, 2, 14, 4, 14), ...inset(4, 4, 3, 12, 5, 13), ...inset(6, 5, 4, 10, 10, 12), ...inset(3, 10, 0, 13, 16, 16)];
const SHAPED = {
  grass_path: inset(0, 0, 0, 16, 15, 16), dirt_path: inset(0, 0, 0, 16, 15, 16), farmland: inset(0, 0, 0, 16, 15, 16),
  soul_sand: inset(0, 0, 0, 16, 14, 16),
  chest: inset(1, 0, 1, 15, 14, 15), trapped_chest: inset(1, 0, 1, 15, 14, 15), ender_chest: inset(1, 0, 1, 15, 14, 15),
  bed: inset(0, 0, 0, 16, 9, 16),
  enchanting_table: inset(0, 0, 0, 16, 12, 16),
  stonecutter_block: inset(0, 0, 0, 16, 9, 16),
  daylight_detector: inset(0, 0, 0, 16, 6, 16), daylight_detector_inverted: inset(0, 0, 0, 16, 6, 16),
  sculk_sensor: inset(0, 0, 0, 16, 8, 16), calibrated_sculk_sensor: inset(0, 0, 0, 16, 8, 16),
  cactus: inset(1, 0, 1, 15, 16, 15), decorated_pot: inset(1, 0, 1, 15, 16, 15),
  redstone_wire: inset(0, 0, 0, 16, 1, 16),
  anvil: ANVIL, chipped_anvil: ANVIL, damaged_anvil: ANVIL,
  hopper: [...open(2, 11, 16), ...inset(2, 10, 2, 14, 11, 14), ...inset(4, 4, 4, 12, 10, 12), ...inset(6, 0, 6, 10, 4, 10)],
  cauldron: [...open(2, 3, 16), ...inset(2, 3, 2, 14, 4, 14),
    ...inset(0, 0, 0, 4, 3, 4), ...inset(12, 0, 0, 16, 3, 4), ...inset(0, 0, 12, 4, 3, 16), ...inset(12, 0, 12, 16, 3, 16)],
  composter: [...open(2, 0, 16), ...inset(2, 0, 2, 14, 2, 14)],
  lectern: [...inset(0, 0, 0, 16, 2, 16), ...inset(4, 2, 4, 12, 12, 12), ...inset(0, 12, 0, 16, 16, 16)],
  cake: inset(1, 0, 1, 15, 8, 15),
  // Its textures are cut out, so the whole block reads as the open frame.
  scaffolding: inset(0, 0, 0, 16, 16, 16),
};
// Blocks drawn from their own list of quads, not from whole boxes. Corners run
// bottom-left, bottom-right, top-right, top-left of the texture.
const RAIL = /^(golden_|detector_|activator_)?rail$/;
// By facing_direction, a sixteenth off the wall the ladder hangs on.
const LADDER = {
  2: [[0, 0, 15], [16, 0, 15], [16, 16, 15], [0, 16, 15]], 3: [[16, 0, 1], [0, 0, 1], [0, 16, 1], [16, 16, 1]],
  4: [[15, 0, 16], [15, 0, 0], [15, 16, 0], [15, 16, 16]], 5: [[1, 0, 0], [1, 0, 16], [1, 16, 16], [1, 16, 0]],
};
// By rail_direction: quarter turns clockwise from the texture as drawn (straight
// runs north-south, the curve joins south and east), and for a slope the axis
// and end that are raised.
const RAIL_TURNS = [0, 1, 1, 1, 0, 0, 0, 1, 2, 3];
const RAIL_RISE = { 2: [0, 1], 3: [0, 0], 4: [2, 0], 5: [2, 1] };
const WHOLE_ST = [[0, 0], [1, 0], [1, 1], [0, 1]];
function flatPlane(base, state, blk) {
  const plane = (face, q) => [{ face, p: q, st: WHOLE_ST, both: true }];
  if (base === 'ladder') return plane(blk.side, (LADDER[parseInt(state, 10)] || LADDER[2]).map(v => v.map(n => n / 16)));
  const d = parseInt(state, 10) || 0, rise = RAIL_RISE[d];
  const q = [[0, 1], [1, 1], [1, 0], [0, 0]].map(([x, z]) => {
    for (let k = 0; k < RAIL_TURNS[d]; k++) [x, z] = [1 - z, x];
    const p = [x, 1 / 16, z];
    if (rise && p[rise[0]] === rise[1]) p[1] += 1;
    return p;
  });
  // The pack files the curve, and a powered rail's lit picture, under up.
  const up = base === 'rail' ? d >= 6 : String(state).endsWith('p');
  return plane(up ? blk.up : blk.down, q);
}

// Lanterns, chains and rods are thinner than a block and use only a corner of
// their texture, so each part names the pixels it takes, as [left, top, right,
// bottom] on the 16-pixel tile. Models stand upright; TURN lays them over.
const LANTERN = /^(.*_)?lantern$/;
const CHAIN = /^(.*_)?chain$/;
const ROD = /^(end_rod|.*lightning_rod)$/;
const stOf = ([l, t, r, b]) => [[l, b], [r, b], [r, t], [l, t]].map(([u, v]) => [u / 16, 1 - v / 16]);
function part(face, box, side, up, down) {
  return FACES.map(f => {
    const uv = f.n === 'up' ? up : f.n === 'down' ? down : side;
    return uv && { face, st: stOf(uv), p: f.c.map(q => [0, 1, 2].map(k => (box[k] + q[k] * (box[k + 3] - box[k])) / 16)) };
  }).filter(Boolean);
}
// Two planes crossed on the diagonals of the cell's middle, three pixels wide.
function links(y0, y1, a, uvA, b, uvB) {
  const lo = (8 - 1.5 * Math.SQRT1_2) / 16, hi = 1 - lo;
  const at = (face, uv, x0, z0, x1, z1) => ({ face, st: stOf(uv), both: true,
    p: [[x0, y0 / 16, z0], [x1, y0 / 16, z1], [x1, y1 / 16, z1], [x0, y1 / 16, z0]] });
  return [at(a, uvA, lo, lo, hi, hi), at(b, uvB, hi, lo, lo, hi)];
}
// Proper rotations only, so a quad's front stays its front.
const TURN = {
  up: p => p, down: ([x, y, z]) => [x, 1 - y, 1 - z],
  north: ([x, y, z]) => [x, z, 1 - y], south: ([x, y, z]) => [x, 1 - z, y],
  west: ([x, y, z]) => [1 - y, x, z], east: ([x, y, z]) => [y, 1 - x, z],
};
// Which way each facing_direction points. An end rod's horizontal values name
// the opposite side from every other block's.
const POINTS = ['down', 'up', 'north', 'south', 'west', 'east'];
const END_ROD_POINTS = ['down', 'up', 'south', 'north', 'east', 'west'];
const turned = (quads, way) => quads.map(q => ({ ...q, p: q.p.map(TURN[way]) }));
function thinModel(base, state, blk) {
  const f = blk.side;
  if (LANTERN.test(base)) {
    const y = state === '1' ? 1 : 0;
    return [
      ...part(f, [5, y, 5, 11, y + 7, 11], [0, 2, 6, 9], [0, 9, 6, 15], [0, 9, 6, 15]),
      ...part(f, [6, y + 7, 6, 10, y + 9, 10], [1, 0, 5, 2], [1, 10, 5, 14]),
      // A standing lantern shows its handle; a hanging one the chain above it.
      ...(y ? [...links(10, 13, f, [11, 6, 14, 9], f, [11, 1, 14, 4]), ...links(13, 16, f, [11, 10, 14, 13], f, [11, 6, 14, 9])]
        : links(9, 11, f, [11, 1, 14, 3], f, [11, 10, 14, 12])),
    ];
  }
  if (CHAIN.test(base)) {
    const way = state === 'x' ? 'east' : state === 'z' ? 'south' : 'up';
    return turned(links(0, 16, blk.side, [0, 0, 3, 16], blk.up, [0, 0, 3, 16]), way);
  }
  const d = state === undefined ? 1 : parseInt(state, 10);
  if (base === 'end_rod') return turned([
    ...part(f, [6, 0, 6, 10, 1, 10], [2, 6, 6, 7], [2, 2, 6, 6], [2, 2, 6, 6]),
    ...part(f, [7, 1, 7, 9, 16, 9], [0, 0, 2, 15], [2, 0, 4, 2]),
  ], END_ROD_POINTS[d] || 'up');
  return turned([
    ...part(f, [7, 0, 7, 9, 12, 9], [0, 4, 2, 16], null, [0, 4, 2, 6]),
    ...part(f, [6, 12, 6, 10, 16, 10], [0, 0, 4, 4], [0, 0, 4, 4], [0, 0, 4, 4]),
  ], POINTS[d] || 'up');
}
// A quarter turn about the upright axis, clockwise from above.
const yawed = (quads, turns) => quads.map(q => ({ ...q, p: q.p.map(([x, y, z]) => {
  for (let k = 0; k < turns; k++) [x, z] = [1 - z, x];
  return [x, y, z];
}) }));
// Tips a lever's handle about its foot; positive leans it south.
function tipped(quads, angle) {
  const c = Math.cos(angle), s = Math.sin(angle), y0 = 1 / 16, z0 = .5;
  return quads.map(q => ({ ...q, p: q.p.map(([x, y, z]) => [x, y0 + c * (y - y0) - s * (z - z0), z0 + s * (y - y0) + c * (z - z0)]) }));
}

// Fittings: a lever, a bell, a grindstone and a brewing stand. Lever, bell and
// grindstone are modelled facing north, then turned.
const FITTING = /^(lever|bell|grindstone|brewing_stand)$/;
// By lever_direction: how the floor model is laid over, then turned.
const LEVERS = {
  up_north_south: ['up', 0], up_east_west: ['up', 3], down_north_south: ['down', 2], down_east_west: ['down', 1],
  north: ['north', 0], east: ['north', 1], south: ['north', 2], west: ['north', 3],
};
// Quarter turns from north by the direction state: south, west, north, east.
const DIRECTION_TURNS = [2, 3, 0, 1];
function lever(state, blk) {
  const [way, open] = (state || 'up_north_south,0').split(',');
  const [lay, turns] = LEVERS[way] || LEVERS.up_north_south;
  const quads = [
    // The pack files the stone of the base as the lever's particle, under east.
    ...part(blk.east, [5, 0, 4, 11, 3, 12], [0, 13, 8, 16], [5, 4, 11, 12], [5, 4, 11, 12]),
    // Off leans towards the top of a wall lever and on towards the bottom.
    ...tipped(part(blk.north, [7, 1, 7, 9, 11, 9], [7, 6, 9, 16], [7, 6, 9, 8]), open === '1' ? -Math.PI / 4 : Math.PI / 4),
  ];
  return yawed(turned(quads, lay), turns);
}
function bell(state, blk) {
  const [at, dir] = (state || 'standing,0').split(',');
  const body = [
    ...part(blk.north, [5, 6, 5, 11, 13, 11], [1, 0, 7, 7], [1, 1, 7, 7]),
    ...part(blk.north, [4, 4, 4, 12, 6, 12], [0, 7, 8, 9]).filter(q => q.p.some(v => v[1] !== q.p[0][1])),
    ...part(blk.up, [4, 4, 4, 12, 6, 12], null, [0, 0, 8, 8]),
    ...part(blk.down, [4, 4, 4, 12, 6, 12], null, null, [0, 0, 8, 8]),
  ];
  const bar = box => part(blk.east, box, [0, 7, 12, 9], [0, 7, 12, 9], [0, 7, 12, 9]);
  const frame = at === 'hanging' ? bar([7, 13, 7, 9, 16, 9])
    : at === 'multiple' ? bar([7, 13, 0, 9, 15, 16])
      : at === 'side' ? bar([7, 13, 3, 9, 15, 16])
        : [...bar([2, 13, 7, 14, 15, 9]),
          ...part(blk.west, [0, 0, 6, 2, 16, 10], [0, 0, 4, 16], [0, 0, 2, 4], [0, 0, 2, 4]),
          ...part(blk.west, [14, 0, 6, 16, 16, 10], [0, 0, 4, 16], [0, 0, 2, 4], [0, 0, 2, 4])];
  return yawed([...body, ...frame], DIRECTION_TURNS[dir] || 0);
}
function grindstone(state, blk) {
  const [at, dir] = (state || 'standing,0').split(',');
  const { up: rim, down: leg, north: pivot, east: face } = blk;
  const quads = [
    ...part(rim, [4, 4, 2, 12, 16, 14], null, [0, 0, 8, 12], [0, 0, 8, 12]),
    ...part(rim, [4, 4, 2, 12, 16, 14], [0, 0, 8, 12]).filter(q => q.p.every(v => v[2] === q.p[0][2])),
    ...part(face, [4, 4, 2, 12, 16, 14], [0, 0, 12, 12]).filter(q => q.p.every(v => v[0] === q.p[0][0])),
  ];
  for (const x of [2, 12]) quads.push(
    ...part(leg, [x, 0, 6, x + 2, 7, 10], [0, 0, 4, 7], null, [0, 0, 2, 4]),
    ...part(pivot, [x, 7, 5, x + 2, 13, 11], [0, 0, 6, 6], [6, 0, 8, 6], [6, 0, 8, 6]));
  const laid = at === 'hanging' ? turned(quads, 'down') : at === 'side' ? turned(quads, 'north') : quads;
  return yawed(laid, DIRECTION_TURNS[dir] || 0);
}
function brewingStand(state, blk) {
  const quads = [
    ...[[9, 5], [2, 1], [2, 9]].flatMap(([x, z]) => part(blk.down, [x, 0, z, x + 6, 2, z + 6], [x, 14, x + 6, 16], [x, z, x + 6, z + 6], [x, z, x + 6, z + 6])),
    ...part(blk.side, [7, 0, 7, 9, 14, 9], [7, 2, 9, 16], [7, 2, 9, 4]),
  ];
  // An arm a slot: the left half of the texture holds a bottle, the right an
  // empty hook, each read outwards from the rod.
  const d = 4 * Math.SQRT2;
  [[16, 8], [8 - d, 8 - d], [8 - d, 8 + d]].forEach(([x, z], i) => quads.push({
    face: blk.side, both: true, st: stOf(state?.[i] === '1' ? [8, 0, 0, 16] : [8, 0, 16, 16]),
    p: [[.5, 0, .5], [x / 16, 0, z / 16], [x / 16, 1, z / 16], [.5, 1, .5]],
  }));
  return quads;
}
const FITTINGS = { lever, bell, grindstone, brewing_stand: brewingStand };

// A crop is four planes in a #, sunk as far as the block under it is short:
// farmland by a sixteenth, soul sand by two. Wheat and nether wart have a
// picture per stage; the root crops share four over their eight growth values.
const CROP = /^(wheat|carrots|potatoes|beetroot|nether_wart)$/;
const ROOT_STAGE = [0, 0, 1, 1, 2, 2, 2, 3];
function crop(base, state, blk) {
  const n = parseInt(state, 10) || 0;
  const stage = base === 'wheat' || base === 'nether_wart' ? n : ROOT_STAGE[n] || 0;
  const face = blk.stages?.[stage] || blk.down;
  const lo = base === 'nether_wart' ? -2 / 16 : -1 / 16, hi = lo + 1;
  return [.25, .75].flatMap(a => [
    [[a, lo, 0], [a, lo, 1], [a, hi, 1], [a, hi, 0]],
    [[0, lo, a], [1, lo, a], [1, hi, a], [0, hi, a]],
  ]).map(p => ({ face, p, st: WHOLE_ST, both: true }));
}
// The other growing plants. Stems and pitcher plants stand on farmland like the
// crops above, so they are sunk the same sixteenth.
const PLANT = /^(melon_stem|pumpkin_stem|torchflower_crop|pitcher_crop|sweet_berry_bush|cocoa|chorus_flower)$/;
// Two planes on the cell's diagonals, showing the top h sixteenths of the picture.
function crossed(face, h = 16, lo = -1 / 16, col) {
  const st = [[0, 1 - h / 16], [1, 1 - h / 16], [1, 1], [0, 1]], y = lo + h / 16;
  return [[0, 0, 1, 1], [1, 0, 0, 1]].map(([x0, z0, x1, z1]) =>
    ({ face, col, st, both: true, p: [[x0, lo, z0], [x1, lo, z1], [x1, y, z1], [x0, y, z0]] }));
}
// The pack's stem is grey; the game colours it from green to yellow as it ages.
const stemColor = age => [age * 32, 255 - age * 8, age * 4].map(v => lin(v / 255));
// By facing_direction, the quarter turns from west to the side the fruit is on.
const FRUIT_TURNS = { 2: 1, 3: 3, 4: 0, 5: 2 };
// A stem grows two sixteenths a stage. With a fruit beside it, it stands half
// height and a second picture reaches across to the fruit.
function stem(state, blk) {
  const [growth, facing] = String(state || '0,0').split(',').map(Number);
  const [standing = blk.side, bent = standing] = blk.stages || [];
  const turns = FRUIT_TURNS[facing];
  if (turns === undefined) return crossed(standing, 2 * (growth + 1), -1 / 16, stemColor(growth));
  const col = stemColor(7);
  const arm = { face: bent, col, st: WHOLE_ST, both: true, p: [[0, -1 / 16, .5], [1, -1 / 16, .5], [1, 15 / 16, .5], [0, 15 / 16, .5]] };
  return [...crossed(standing, 8, -1 / 16, col), ...yawed([arm], turns)];
}
// The pod is a box from the ground; leaves grow out of it, and from the fourth
// stage up into the block above.
function pitcher(state, blk) {
  const [growth, upper] = String(state || '0,0').split(',').map(Number);
  // An atlas from before the stages has only the pack's first of each.
  const leaves = blk.stages?.[growth - 1] || blk.south;
  if (upper) return growth >= 3 ? crossed(blk.stages?.[growth + 1] || blk.east) : [];
  const rim = [3, 3, 13, 13];
  const box = [3, -1, 3, 13, 5, 13];
  const pod = [...part(blk.north, box, [3, 10, 13, 16]), ...part(blk.up, box, null, rim), ...part(blk.down, box, null, null, rim)];
  return growth ? [...pod, ...crossed(leaves)] : pod;
}
// A cocoa pod hangs by its stalk on the log its direction names, counted from
// south. It is modelled on a log to the south.
function cocoa(state, blk) {
  const [age, dir] = String(state || '0,0').split(',').map(Number);
  const face = blk.stages?.[age] || blk.side, w = 4 + 2 * age, h = 5 + 2 * age, rim = Math.min(w, 7);
  const stalk = { face, st: stOf([12, 0, 16, 4]), both: true, p: [[.5, .75, .75], [.5, .75, 1], [.5, 1, 1], [.5, 1, .75]] };
  const pod = part(face, [8 - w / 2, 12 - h, 15 - w, 8 + w / 2, 12, 15], [15 - w, 4, 15, 4 + h], [0, 0, rim, rim], [0, 0, rim, rim]);
  return yawed([...pod, stalk], dir);
}
// Which of the berry bush's four pictures, which the pack files one to a face.
const BERRY_FACES = ['down', 'up', 'north', 'east'];
function plant(base, state, blk) {
  if (base === 'cocoa') return cocoa(state, blk);
  if (base === 'pitcher_crop') return pitcher(state, blk);
  if (base.endsWith('_stem')) return stem(state, blk);
  const n = parseInt(state, 10) || 0;
  if (base === 'sweet_berry_bush') return crossed(blk[BERRY_FACES[Math.min(n, 3)]], 16, 0);
  // Two pictures over the growth values the server steps through.
  if (base === 'torchflower_crop') return crossed(blk.stages?.[n < 4 ? 0 : 1] || blk.side);
  // A chorus flower only changes once it is spent, at five.
  return part(blk.stages?.[n >= 5 ? 1 : 0] || blk.side, [0, 0, 0, 16, 16, 16], [0, 0, 16, 16], [0, 0, 16, 16], [0, 0, 16, 16]);
}

// A lily pad lies on the water. The pack's picture is grey; the colour is the
// one the game gives it.
const LILY = [32, 128, 48];
function lilyPad(blk) {
  const y = 1 / 64;
  return [{ face: blk.up, col: LILY.map(v => lin(v / 255)), p: [[0, y, 1], [1, y, 1], [1, y, 0], [0, y, 0]], st: WHOLE_ST, both: true }];
}

// By the cardinal direction state, quarter turns from facing south.
const CARDINAL = { south: 0, west: 1, north: 2, east: 3 };
const flush = (q, axis, v) => q.p.every(p => p[axis] === v / 16);
// A chest is modelled facing south, its latch standing on the front.
function chest(state, blk) {
  const box = [1, 0, 1, 15, 14, 15], rim = [1, 1, 15, 15];
  const sides = part(blk.east, box, [1, 2, 15, 16])
    .map(q => flush(q, 2, 15) ? { ...q, face: blk.south } : q);
  return yawed([
    ...sides, ...part(blk.up, box, null, rim), ...part(blk.down, box, null, null, rim),
    ...part(blk.south, [7, 9, 15, 9, 13, 16], [7, 3, 9, 7], [7, 3, 9, 4], [7, 6, 9, 7]),
  ], CARDINAL[state] || 0);
}
// Two logs each way, the upper pair crossing the lower, around an ash bed. The
// pack files the flame under up, the unlit log under down and the lit under side.
function campfire(state, blk) {
  const [facing, lit] = String(state || 'south,1').split(',');
  const bark = [0, 0, 16, 4], end = [0, 4, 4, 8], ash = [0, 8, 16, 14];
  const log = (face, box, along) => part(face, box, bark, bark, bark).map(q => {
    if (flush(q, along, box[along]) || flush(q, along, box[along + 3])) return { ...q, st: stOf(end) };
    // Turned a quarter where the bark would otherwise run across the log.
    const up = flush(q, 1, box[1]) || flush(q, 1, box[4]);
    return up && along === 2 ? { ...q, st: [...q.st.slice(1), q.st[0]] } : q;
  });
  const top = lit === '1' ? blk.side : blk.down;
  const quads = [
    ...log(blk.down, [1, 0, 0, 5, 4, 16], 2), ...log(blk.down, [11, 0, 0, 15, 4, 16], 2),
    ...log(top, [0, 3, 1, 16, 7, 5], 0), ...log(top, [0, 3, 11, 16, 7, 15], 0),
    ...part(blk.down, [5, 0, 0, 11, 1, 16], ash, ash, ash),
  ];
  if (lit === '1') quads.push(...crossed(blk.up, 16, 1 / 16));
  return yawed(quads, CARDINAL[facing] || 0);
}
// Where one to four candles stand in their block: x, z and height in pixels.
const CANDLES = [
  [[7, 7, 6]], [[5, 7, 5], [9, 6, 6]], [[7, 9, 3], [5, 6, 5], [9, 6, 6]], [[5, 9, 3], [9, 8, 5], [5, 5, 5], [8, 5, 6]],
];
function candle(state, blk) {
  const [extra, lit] = String(state || '0,0').split(',').map(Number);
  const face = blk.stages?.[lit] || blk.side;
  return (CANDLES[extra] || CANDLES[0]).flatMap(([x, z, h]) => [
    ...part(face, [x, 0, z, x + 2, h, z + 2], [0, 8, 2, 8 + h], [0, 6, 2, 8], [0, 14, 2, 16]),
    { face, st: stOf([0, 5, 1, 6]), both: true,
      p: [[x + .5, h, z + 1], [x + 1.5, h, z + 1], [x + 1.5, h + 1, z + 1], [x + .5, h + 1, z + 1]].map(p => p.map(v => v / 16)) },
  ]);
}
// A bud or cluster grows out of the face it names.
function amethyst(state, blk) {
  return turned(crossed(blk.side, 16, 0), TURN[state] ? state : 'up');
}
const THICKNESS = ['tip', 'frustum', 'middle', 'base', 'merge'];
function dripstone(state, blk) {
  const [thickness, hanging] = String(state || 'tip,0').split(',');
  // An atlas from before the stages has one picture for them all.
  const stage = Math.max(0, THICKNESS.indexOf(thickness)) * 2 + (hanging === '1' ? 0 : 1);
  return crossed(blk.stages?.[stage] || blk.north, 16, 0);
}
function conduit(state, blk) {
  // The atlas keeps the left square of the pack's 24x12 box unwrap, which holds
  // one whole face.
  const uv = [0, 8, 8, 16];
  return part(blk.side, [5, 5, 5, 11, 11, 11], uv, uv, uv);
}
// The pack files the stem under north, the leaf from above under east and its
// edges under up.
function dripleaf(state, blk) {
  if (state !== '1') return crossed(blk.north, 16, 0);
  const leaf = [0, 11, 0, 16, 15, 16], all = [0, 0, 16, 16];
  return [...crossed(blk.north, 11, 0), ...part(blk.up, leaf, [0, 0, 16, 4]), ...part(blk.east, leaf, null, all, all)];
}
// A leafy crown on a stem. The pack files the stem under east.
function azalea(state, blk) {
  const box = [0, 8, 0, 16, 16, 16];
  return [...part(blk.side, box, [0, 0, 16, 8]).map(q => ({ ...q, both: true })),
    ...part(blk.up, box, null, [0, 0, 16, 16]), ...crossed(blk.east, 16, 0)];
}
const AZALEA = /^(flowering_)?azalea$/;
const MODELLED = {
  chest, trapped_chest: chest, ender_chest: chest, campfire, soul_campfire: campfire, pointed_dripstone: dripstone,
  big_dripleaf: dripleaf, conduit, amethyst_cluster: amethyst, small_amethyst_bud: amethyst,
  medium_amethyst_bud: amethyst, large_amethyst_bud: amethyst,
};
// The bed colours in the order its block entity numbers them.
const BED_DYES = ['white', 'orange', 'magenta', 'light_blue', 'yellow', 'lime', 'pink', 'gray', 'light_gray', 'cyan',
  'purple', 'blue', 'brown', 'green', 'red', 'black'];
// A mattress on the two legs at its own end, the head half with a pillow.
// Modelled with the head to the south, which direction 0 names.
function bed(state, colour) {
  const [dir, isHead] = String(state || '0,0').split(',').map(Number);
  const wool = name => atlas.table.blocks['minecraft:' + name + '_wool'];
  const cloth = wool(BED_DYES[colour] || 'red') || wool('red'), white = wool('white');
  const planks = atlas.table.blocks['minecraft:bed'];
  const solid = (face, box) => part(face, box, [0, 0, 16, 6], [0, 0, 16, 16], [0, 0, 16, 16]);
  const z = isHead ? 13 : 0;
  const quads = [...solid(planks.side, [0, 0, z, 3, 3, z + 3]), ...solid(planks.side, [13, 0, z, 16, 3, z + 3])];
  if (isHead && white && cloth) quads.push(...solid(cloth.side, [0, 3, 0, 16, 9, 9]), ...solid(white.side, [0, 3, 9, 16, 9, 16]));
  else quads.push(...solid((cloth || planks).side, [0, 3, 0, 16, 9, 16]));
  return yawed(quads, dir & 3);
}

// Signs, banners and heads, as plain shapes. What is written on a sign, a
// banner's patterns and a head's art are drawn over them by blockent.js, from
// block entity data.
const SIGN = /^(.*_)?(standing|wall|hanging)_sign$/;
const BANNER = /^(standing|wall)_banner$/;
const HEAD = /^(skull|(skeleton|wither_skeleton)_skull|(zombie|player|creeper|dragon|piglin)_head)$/;
// Turns about the upright axis by any angle, clockwise from above.
function spun(quads, angle) {
  const c = Math.cos(angle), s = Math.sin(angle);
  return quads.map(q => ({ ...q, p: q.p.map(([x, y, z]) => [.5 + c * (x - .5) - s * (z - .5), y, .5 + s * (x - .5) + c * (z - .5)]) }));
}
// ground_sign_direction counts sixteenths of a turn from facing south;
// facing_direction names the side faced.
const groundTurn = d => (parseInt(d, 10) || 0) * Math.PI / 8;
const WALL_TURN = { 2: Math.PI, 3: 0, 4: Math.PI / 2, 5: -Math.PI / 2 };
const slab = (face, box) => {
  const [x0, y0, z0, x1, y1, z1] = box, w = Math.min(16, x1 - x0), h = Math.min(16, y1 - y0), d = Math.min(16, z1 - z0);
  return part(face, box, [0, 0, Math.max(w, d), h], [0, 0, w, d], [0, 0, w, d]);
};
// Each is modelled facing south, its back to the north.
function sign(base, state, blk) {
  const s = String(state ?? ''), f = blk.side;
  if (base.endsWith('hanging_sign')) {
    const [hanging, attached, facing, ground] = s.split(',');
    const quads = [...slab(f, [1, 0, 7, 15, 10, 9]), ...slab(f, [3, 10, 7.5, 4, 16, 8.5]), ...slab(f, [12, 10, 7.5, 13, 16, 8.5])];
    if (hanging !== '1') quads.push(...slab(f, [0, 14, 6, 16, 16, 10]));
    return spun(quads, attached === '1' ? groundTurn(ground) : WALL_TURN[facing] || 0);
  }
  if (base.endsWith('wall_sign')) return spun(slab(f, [0, 4, 0, 16, 12, 1.5]), WALL_TURN[s] || 0);
  return spun([...slab(f, [7, 0, 7, 9, 9, 9]), ...slab(f, [0, 9, 7, 16, 17, 9])], groundTurn(s));
}
function banner(base, state, blk, cloth) {
  const pole = blk.side, sheet = cloth || blk.side;
  if (base === 'wall_banner') return spun([...slab(pole, [1, 14, 0, 15, 16, 2]), ...slab(sheet, [1, -14, 2, 15, 16, 3])], WALL_TURN[state] || 0);
  return spun([...slab(pole, [7, 0, 7, 9, 28, 9]), ...slab(pole, [1, 28, 7, 15, 30, 9]), ...slab(sheet, [1, 3, 9, 15, 30, 10])], groundTurn(state));
}
function head(state, blk) {
  const turn = WALL_TURN[state];
  return turn === undefined ? slab(blk.side, [4, 0, 4, 12, 8, 12]) : spun(slab(blk.side, [4, 4, 0, 12, 12, 8]), turn);
}

// The shade of the block face a quad looks most like.
function shadeOf([a, b, , d]) {
  const u = [0, 1, 2].map(k => b[k] - a[k]), v = [0, 1, 2].map(k => d[k] - a[k]);
  const n = [u[1] * v[2] - u[2] * v[1], u[2] * v[0] - u[0] * v[2], u[0] * v[1] - u[1] * v[0]];
  const axis = [0, 1, 2].reduce((m, k) => Math.abs(n[k]) > Math.abs(n[m]) ? k : m, 0);
  return SHADE[FACES.find(f => f.axis === axis && Math.sign(f.d[axis]) === Math.sign(n[axis])).n];
}
const FIRE = /^(soul_)?fire$/;
const WATER = /^(water|flowing_water)$/;
const WATER_TOP = [[0, 0, 0, 1, 14 / 16, 1]];
// The page converts to linear light but the game multiplies shade and
// occlusion on the encoded colour, so these factors are raised to the same
// power before they are baked into vertex colours.
const lin = v => Math.pow(v, 2.2);
const AO_LEVEL = [1, .85, .7, .55].map(lin);
const SHADE = Object.fromEntries(FACES.map(f => [f.n, lin(f.s)]));

// Block light the game gives off, by name without the namespace. Block state
// is not on the wire, so a block that is only sometimes lit (campfire, redstone
// lamp) counts as lit when the server names the lit form and as dark otherwise.
const EMIT = {
  torch: 14, soul_torch: 10, redstone_torch: 7, lantern: 15, soul_lantern: 10, glowstone: 15, sea_lantern: 15,
  lava: 15, flowing_lava: 15, fire: 15, soul_fire: 10, campfire: 15, soul_campfire: 10, shroomlight: 15,
  lit_pumpkin: 15, lit_redstone_lamp: 15, beacon: 15, end_rod: 14, ochre_froglight: 15, verdant_froglight: 15,
  pearlescent_froglight: 15, magma: 3, crying_obsidian: 10, enchanting_table: 7, ender_chest: 7, portal: 11,
  lit_furnace: 13, lit_blast_furnace: 13, lit_smoker: 13, conduit: 15, sculk_catalyst: 6, glow_lichen: 7,
  amethyst_cluster: 5, large_amethyst_bud: 4, medium_amethyst_bud: 2, small_amethyst_bud: 1, sea_pickle: 6,
  light_block: 15, lit_deepslate_redstone_ore: 9, lit_redstone_ore: 9, end_gateway: 15, brewing_stand: 1,
  brown_mushroom: 1, dragon_egg: 1, cave_vines_head_with_berries: 14, cave_vines_body_with_berries: 14,
  candle: 3, copper_torch: 14,
};
const CANDLE = /_candle$/;
// Candles and campfires say in their state whether they burn.
const unlit = (base, state) => /(^|_)(candle|campfire)$/.test(base) && String(state).endsWith(',0');
const ICE = /^(ice|frosted_ice)$/;
const LAVA = /^(flowing_)?lava$/;
function boxVolume(boxes) {
  let v = 0;
  for (const b of boxes) v += (b[3] - b[0]) * (b[4] - b[1]) * (b[5] - b[2]);
  return v;
}

function jitter(x, y, z) {
  let h = (x * 73856093) ^ (y * 19349663) ^ (z * 83492791);
  h = (h ^ (h >>> 13)) * 1274126177; h ^= h >>> 16;
  return 0.9 + ((h & 255) / 255) * 0.2;
}
function rgb(id) {
  let c = colorCache.get(id);
  if (!c) {
    const m = mats[id - 1];
    if (!m) missing.add(id);
    c = m ? m.rgb : [1, 0, 1];
    colorCache.set(id, c);
  }
  return c;
}

// The atlas arrives after the first frames, so everything that depends on it
// is looked up lazily and dropped when it changes. Without it every block is
// a flat colour and the shapes the page cannot draw are skipped.
function parseBoxes(text) {
  if (!text) return null;
  const boxes = text.split(';').map(b => b.split(',').map(v => Number(v) / 16));
  return boxes.every(b => b.length === 6 && b.every(Number.isFinite)) ? boxes : null;
}

function info(id) {
  let r = infoCache.get(id);
  if (r) return r;
  const m = mats[id - 1];
  if (!m) missing.add(id);
  // A shaped block carries its boxes after an @ in the name; the table knows
  // it by the part before.
  const [base, boxText] = m ? m.name.split('@') : ['', ''];
  const custom = parseBoxes(boxText);
  // The pack still files the iron chain under its old name.
  const blk = (m && atlas && (atlas.table.blocks['minecraft:' + base] || (base === 'iron_chain' && atlas.table.blocks['minecraft:chain']))) || null;
  let shape = 'cube';
  if (blk) {
    const k = blk.model;
    // A name the flat list marks as non-cube stays hidden when the table
    // would draw it as a cube, which is how it hid before textures existed.
    shape = k === 'liquid' ? 'cube' : k === 'none' || (k === 'cube' && m.nonCube) ? 'skip' : k;
    // The table has no model for fire and calls it a cube, which the flat-list
    // rule above hides; the flames are drawn as crossed planes instead.
    if (FIRE.test(base)) shape = 'cross';
  } else if (m && m.nonCube) shape = 'skip';
  let boxes = null, quads = null;
  if (blk && (base === 'ladder' || RAIL.test(base))) quads = flatPlane(base, boxText, blk);
  else if (blk && base !== 'sea_lantern' && (LANTERN.test(base) || CHAIN.test(base) || ROD.test(base))) quads = thinModel(base, boxText, blk);
  else if (blk && FITTING.test(base)) quads = FITTINGS[base](boxText, blk);
  else if (blk && CROP.test(base)) quads = crop(base, boxText, blk);
  else if (blk && PLANT.test(base)) quads = plant(base, boxText, blk);
  else if (blk && base === 'waterlily') quads = lilyPad(blk);
  else if (blk && (base === 'candle' || CANDLE.test(base))) quads = candle(boxText, blk);
  else if (blk && AZALEA.test(base)) quads = azalea(boxText, blk);
  // A state suffix is not a box list, so hasOwn keeps plain names out too.
  else if (blk && Object.hasOwn(MODELLED, base)) quads = MODELLED[base](boxText, blk);
  else if (blk && base === 'bed') quads = bed(boxText, 14);
  else if (blk && SIGN.test(base)) quads = sign(base, boxText, blk);
  else if (blk && BANNER.test(base)) quads = banner(base, boxText, blk, atlas.table.blocks['minecraft:white_wool']?.side);
  else if (blk && HEAD.test(base)) quads = head(boxText, blk);
  if (quads) { shape = 'quads'; for (const q of quads) q.shade = q.both ? 1 : shadeOf(q.p); }
  // The table has no model for buttons or the newer bars and the flat list
  // hides them; with the pack's texture their boxes can be drawn.
  const bars = base.endsWith('_bars');
  if (custom && (shape !== 'skip' || blk)) { shape = 'boxes'; boxes = custom; }
  // Some of these the flat list marks as non-cube, which hid them while there
  // was no shape to draw them in.
  else if (!quads && (shape === 'cube' || blk?.model === 'cube') && Object.hasOwn(SHAPED, base)) { shape = 'boxes'; boxes = SHAPED[base]; }
  const trans = !!m && (m.alpha < 1 || BLENDED.test(base));
  const leaves = LEAVES.test(base);
  const opaque = shape === 'cube' && !trans && !leaves;
  const water = !!m && WATER.test(base);
  r = {
    m, blk, shape, boxes, quads, bed: blk && base === 'bed' ? boxText ?? '' : null, head: HEAD.test(base), trans, pane: bars || base.endsWith('_pane'), leaves, opaque, water, fire: !!blk && FIRE.test(base),
    tint: blk && atlas.tints[blk.tint] || null,
    tintKind: blk && blk.tint || '',
    // Water is clear but for its biome colour; the pack's texture alone is too
    // opaque to read as water.
    alpha: water ? atlas?.waterAlpha ?? .65 : m && m.alpha < 1 ? m.alpha : 1,
    // How much light a cell takes away passing through it: 15 shuts it out.
    // Partial blocks count as solid from half a block of volume, so a roof of
    // slabs is a roof and a fence is not.
    dampen: shape === 'skip' ? 0 : opaque && !LAVA.test(base) ? 15
      : leaves || water || ICE.test(base) || LAVA.test(base) ? 1
      // Scaffolding fills its cell but light passes through it.
      : (shape === 'slab' || shape === 'stairs' || shape === 'boxes') && base !== 'scaffolding' && boxVolume(boxes || BOXES[shape]) >= .5 ? 15 : 0,
    emit: unlit(base, boxText) ? 0 : EMIT[base] ?? (CANDLE.test(base) ? 3 : base.endsWith('copper_lantern') ? 15 : 0),
  };
  infoCache.set(id, r);
  return r;
}

// Blended colours for the 16x16 blocks of a column, or null when the column's
// biomes, or the table that says what they tint, have not arrived. Each block
// averages the biomes within two blocks, as the game does, so a border fades
// instead of stepping.
function columnTints(cx, cz) {
  const key = cx + ',' + cz;
  let t = tintCache.get(key);
  if (t !== undefined) return t;
  t = null;
  if (biomeTable && biomeCols.has(key)) {
    const grid = new Int32Array(48 * 48).fill(-1);
    for (let dx = -1; dx <= 1; dx++) for (let dz = -1; dz <= 1; dz++) {
      const col = biomeCols.get((cx + dx) + ',' + (cz + dz));
      if (!col) continue;
      for (let x = 0; x < 16; x++) for (let z = 0; z < 16; z++) grid[((dx + 1) * 16 + x) * 48 + (dz + 1) * 16 + z] = col[x * 16 + z];
    }
    t = { grass: new Float32Array(768), foliage: new Float32Array(768), water: new Float32Array(768), alpha: new Float32Array(256) };
    const fallback = { grass: atlas?.tints.grass || WHITE, foliage: atlas?.tints.foliage || WHITE, water: atlas?.tints.water || WHITE, alpha: atlas?.waterAlpha ?? .65 };
    for (let x = 0; x < 16; x++) for (let z = 0; z < 16; z++) {
      const sum = { grass: [0, 0, 0], foliage: [0, 0, 0], water: [0, 0, 0] };
      let a = 0, n = 0;
      for (let dx = -2; dx <= 2; dx++) for (let dz = -2; dz <= 2; dz++) {
        const e = biomeTable.get(grid[(16 + x + dx) * 48 + 16 + z + dz]);
        if (!e) continue;
        n++; a += e.alpha;
        for (const k of ['grass', 'foliage', 'water']) for (let c = 0; c < 3; c++) sum[k][c] += e[k][c];
      }
      const o = x * 16 + z;
      for (const k of ['grass', 'foliage', 'water']) for (let c = 0; c < 3; c++) t[k][o * 3 + c] = n ? sum[k][c] / n : fallback[k][c];
      t.alpha[o] = n ? a / n : fallback.alpha;
    }
  }
  tintCache.set(key, t);
  return t;
}

const TINT = [1, 1, 1];
function faceColor(inf, face, wx, wz) {
  if (face.tinted && inf.tint) {
    const t = biomeTable && columnTints(wx >> 4, wz >> 4);
    const arr = t && t[inf.tintKind];
    if (!arr) return inf.tint;
    const o = ((wx & 15) * 16 + (wz & 15)) * 3;
    TINT[0] = arr[o]; TINT[1] = arr[o + 1]; TINT[2] = arr[o + 2];
    return TINT;
  }
  // The pack's per-texture overlay colour is not applied: it is a legacy
  // multiplier that turns grass sides orange.
  return WHITE;
}

// Light levels per vertex for lt: sky then block, 0..255 for levels 0..15.
// One quad. uvw is null for flat colour, else (s, t, layer) per corner. ao
// holds the four corners' brightness; the diagonal joins the brighter pair, so
// a lone dark corner stays in one triangle instead of smearing across the face.
function quad(g, pos, col, a, mul, uvw, ao, backface, lt) {
  const base = g.p.length / 3;
  for (let k = 0; k < 4; k++) {
    const m = mul * (ao ? ao[k] : 1);
    g.p.push(pos[k][0], pos[k][1], pos[k][2]);
    g.c.push(col[0] * m, col[1] * m, col[2] * m, a);
    g.l.push(lt[2 * k], lt[2 * k + 1]);
    if (uvw) g.u.push(uvw[k][0], uvw[k][1], uvw[k][2]);
  }
  if (backface) g.i.push(base, base + 2, base + 1, base, base + 3, base + 2);
  else if (ao && ao[0] + ao[2] < ao[1] + ao[3]) g.i.push(base + 1, base + 2, base + 3, base + 1, base + 3, base);
  else g.i.push(base, base + 1, base + 2, base, base + 2, base + 3);
}

// Texture coordinates for a face rectangle given (s,t) in 0..1 across it, t
// up. Each tile is its own array layer, so there is no neighbour to bleed
// into and no inset is needed.
function faceUVW(face, st) {
  const layer = atlas.tiles[face.uv.join(',')] ?? 0;
  return st.map(([s, t]) => [s, 1 - t, layer]);
}

// Light. The game computes it on the server and the client; crew is sent only
// blocks, so the worker works it out from them. Sky light falls straight down
// from the top of each column and both kinds then spread one level per block
// through whatever does not shut them out. The region is the sub-chunk plus a
// margin of LP blocks, so light from further away than that, which is most
// of a torch's reach, is not seen, and light from beyond a chunk that has
// not loaded is not either.
const LP = 8, LW = 16 + 2 * LP, LH = 16 + 2 * LP, LN = LW * LW * LH;
const STRIDE = [1, LW * LW, LW];
const lightOp = new Uint8Array(LN), lightSky = new Uint8Array(LN), lightBlk = new Uint8Array(LN);
const buckets = Array.from({ length: 16 }, () => []);
const FULL_SKY = new Uint8Array(256).fill(15);
const skyCache = new Map(); // "cx,cz" -> Map(cy -> light entering the top of that sub-chunk)
const LI = (x, y, z) => ((y + LP) * LW + (z + LP)) * LW + (x + LP);

// Opacity and emission by material id, filled on demand (255 is unknown) and
// dropped with infoCache.
const opLut = new Uint8Array(65536).fill(255), emitLut = new Uint8Array(65536).fill(255);
function forgetInfo(id) {
  if (id === undefined) { infoCache.clear(); opLut.fill(255); emitLut.fill(255); return; }
  infoCache.delete(id); opLut[id] = 255; emitLut[id] = 255;
}
function opacityOf(id) {
  let v = opLut[id];
  if (v === 255) opLut[id] = v = info(id).dampen;
  return v;
}
function emitOf(id) {
  let v = emitLut[id];
  if (v === 255) emitLut[id] = v = info(id).emit;
  return v;
}

// Light leaving the bottom of a sub-chunk's cells, given what entered the top.
function exitOf(cells, entry) {
  const out = new Uint8Array(256);
  for (let z = 0; z < 16; z++) for (let x = 0; x < 16; x++) {
    let v = entry[z * 16 + x];
    for (let y = 15; y >= 0 && v > 0; y--) {
      const id = cells[((y << 4 | z) << 4) | x];
      if (!id) continue;
      const o = opacityOf(id);
      v = o >= 15 ? 0 : Math.max(0, v - o);
    }
    out[z * 16 + x] = v;
  }
  return out;
}

// Sky light entering the top of a sub-chunk: full where nothing is loaded
// above it, else what the sub-chunk above lets through.
function skyEntry(cx, cy, cz) {
  const ck = cx + ',' + cz;
  let col = skyCache.get(ck);
  if (!col) skyCache.set(ck, col = new Map());
  let e = col.get(cy);
  if (e) return e;
  const ys = columns.get(ck);
  let top = -Infinity;
  if (ys) for (const y of ys) if (y > top) top = y;
  if (top <= cy) e = FULL_SKY;
  else {
    const above = skyEntry(cx, cy + 1, cz), cells = blocks.get(cx + ',' + (cy + 1) + ',' + cz);
    e = cells ? exitOf(cells, above) : above;
  }
  col.set(cy, e);
  return e;
}

// Runs fn, which changes the blocks of a sub-chunk, and queues for a later
// mesh the sub-chunks around it whose sky light the change altered.
function withSkyCheck(key, fn) {
  const [cx, cy, cz] = key.split(',').map(Number);
  const before = skyEntry(cx, cy - 1, cz);
  fn();
  skyCache.delete(cx + ',' + cz);
  const after = skyEntry(cx, cy - 1, cz);
  if (before === after) return;
  for (let i = 0; i < 256; i++) if (before[i] !== after[i]) {
    for (let dx = -1; dx <= 1; dx++) for (let dz = -1; dz <= 1; dz++) {
      const ys = columns.get((cx + dx) + ',' + (cz + dz));
      if (ys) for (const y of ys) if (y < cy || (y === cy && (dx || dz))) lightDirty.add((cx + dx) + ',' + y + ',' + (cz + dz));
    }
    return;
  }
}

function spread(light) {
  for (let l = 15; l > 1; l--) {
    const q = buckets[l];
    for (let i = 0; i < q.length; i++) {
      const c = q[i];
      if (light[c] !== l) continue;
      const x = c % LW, z = (c / LW | 0) % LW, y = (c / (LW * LW)) | 0;
      for (let k = 0; k < 6; k++) {
        let n;
        switch (k) {
          case 0: if (x === 0) continue; n = c - 1; break;
          case 1: if (x === LW - 1) continue; n = c + 1; break;
          case 2: if (z === 0) continue; n = c - LW; break;
          case 3: if (z === LW - 1) continue; n = c + LW; break;
          case 4: if (y === 0) continue; n = c - LW * LW; break;
          default: if (y === LH - 1) continue; n = c + LW * LW;
        }
        const o = lightOp[n];
        if (o >= 15) continue;
        const nl = l - (o > 1 ? o : 1);
        if (nl > light[n]) { light[n] = nl; if (nl > 1) buckets[nl].push(n); }
      }
    }
    q.length = 0;
  }
}

// Fills lightOp, lightSky and lightBlk for the region around sub-chunk
// (cx, cy, cz). nb and gap are mesh()'s view of the 3x3x3 chunks around it.
function computeLight(cx, cy, cz, nb, gap) {
  lightSky.fill(0); lightBlk.fill(0);
  for (let l = 2; l < 16; l++) buckets[l].length = 0;
  for (let y = -LP; y < 16 + LP; y++) {
    const yn = ((y >> 4) + 1) * 9, yl = (y & 15) << 4;
    for (let z = -LP; z < 16 + LP; z++) {
      const zn = yn + ((z >> 4) + 1) * 3, zl = (yl | (z & 15)) << 4;
      let i = LI(-LP, y, z);
      for (let x = -LP; x < 16 + LP; x++, i++) {
        const n = zn + (x >> 4) + 1, c = nb[n];
        if (!c) { lightOp[i] = gap[n] === -1 ? 15 : 0; continue; }
        const id = c[zl | (x & 15)];
        if (!id) { lightOp[i] = 0; continue; }
        lightOp[i] = opacityOf(id);
        const e = emitOf(id);
        if (e) { lightBlk[i] = e; if (e > 1) buckets[e].push(i); }
      }
    }
  }
  spread(lightBlk);
  const entries = [];
  for (let dz = -1; dz <= 1; dz++) for (let dx = -1; dx <= 1; dx++) entries.push(skyEntry(cx + dx, cy + 1, cz + dz));
  for (let z = -LP; z < 16 + LP; z++) for (let x = -LP; x < 16 + LP; x++) {
    const col = ((z >> 4) + 1) * 3 + (x >> 4) + 1;
    let v = entries[col][(z & 15) * 16 + (x & 15)];
    // The upper half of the sub-chunk above is not in the region, but what
    // sits there still shades it.
    const above = nb[18 + col];
    for (let y = 15; y >= 8 && v > 0; y--) {
      if (!above) { if (gap[18 + col] === -1) v = 0; continue; }
      const id = above[(((y << 4) | (z & 15)) << 4) | (x & 15)];
      if (id) { const o = opacityOf(id); v = o >= 15 ? 0 : v > o ? v - o : 0; }
    }
    let i = LI(x, 15 + LP, z);
    for (let y = 15 + LP; y >= -LP && v > 0; y--, i -= LW * LW) {
      const o = lightOp[i];
      if (o) v = o >= 15 ? 0 : v > o ? v - o : 0;
      if (v > 0) { lightSky[i] = v; if (v > 1) buckets[v].push(i); }
    }
  }
  spread(lightSky);
}

// Light at the four corners of a face of cell (x, y, z): the cell the face
// looks into and its three neighbours around each corner, averaged, which
// is the game's smooth lighting. Solid neighbours do not count.
const LT = new Array(8);
function faceLight(x, y, z, f) {
  let a = LI(x + f.d[0], y + f.d[1], z + f.d[2]);
  if (lightOp[a] >= 15) { const own = LI(x, y, z); if (lightOp[own] < 15) a = own; }
  const t1 = (f.axis + 1) % 3, t2 = (f.axis + 2) % 3;
  for (let k = 0; k < 4; k++) {
    const q = f.c[k];
    const o1 = q[t1] ? STRIDE[t1] : -STRIDE[t1], o2 = q[t2] ? STRIDE[t2] : -STRIDE[t2];
    let sk = lightSky[a], bl = lightBlk[a], n = 1;
    for (const i of [a + o1, a + o2, a + o1 + o2]) if (lightOp[i] < 15) { sk += lightSky[i]; bl += lightBlk[i]; n++; }
    LT[2 * k] = Math.round(sk / n * 17); LT[2 * k + 1] = Math.round(bl / n * 17);
  }
  return LT;
}
const CELL_LT = new Array(8);
const FULL_LT = new Array(8).fill(255);
function cellLight(x, y, z) {
  const i = LI(x, y, z);
  for (let k = 0; k < 4; k++) { CELL_LT[2 * k] = lightSky[i] * 17; CELL_LT[2 * k + 1] = lightBlk[i] * 17; }
  return CELL_LT;
}

function isAir(cx, cy, cz) {
  const col = columns.get(cx + ',' + cz);
  if (!col) return false;
  for (const y of col) if (y < cy) return true;
  return false;
}

// Records a sub-chunk in its column. Returns the column's lowest height before,
// Infinity when it had nothing.
function track(key) {
  const [cx, cy, cz] = key.split(',').map(Number);
  const ck = cx + ',' + cz;
  let col = columns.get(ck);
  if (!col) columns.set(ck, col = new Set());
  let min = Infinity;
  for (const y of col) if (y < min) min = y;
  col.add(cy);
  return min;
}

// A column that just became known changes what its neighbours' edge faces look
// into at every height; one whose floor dropped, only from the new floor up to
// the old one.
function markColumnRing(key, lo, hi) {
  const [cx, , cz] = key.split(',').map(Number);
  for (let dx = -1; dx <= 1; dx++) for (let dz = -1; dz <= 1; dz++) {
    const col = columns.get((cx + dx) + ',' + (cz + dz));
    if (col) for (const y of col) if (y >= lo && y <= hi) dirty.add((cx + dx) + ',' + y + ',' + (cz + dz));
  }
}

// Returns the non-empty buffers as { k, p, c, l, u, i, box }. k: 0 textured,
// 1 textured translucent, 2 flat, 3 flat translucent. c is rgba, l is (sky,
// block) light per vertex as bytes, u is (s, t, layer) per vertex. box is the tight [minx, miny, minz, maxx, maxy,
// maxz] of the vertices, for the page's culling.
function mesh(key) {
  const [cx, cy, cz] = key.split(',').map(Number);
  const b = blocks.get(key);
  if (!b) return [];
  // The 3x3x3 chunks around this one, so a neighbour lookup is an array read
  // rather than a string-keyed map lookup per face and per occlusion probe.
  const nb = [], gap = [];
  for (let dy = -1; dy <= 1; dy++) for (let dz = -1; dz <= 1; dz++) for (let dx = -1; dx <= 1; dx++) {
    const c = blocks.get((cx + dx) + ',' + (cy + dy) + ',' + (cz + dz));
    nb.push(c);
    // A sub-chunk that was never sent inside a column that has others is all
    // air; hiding the faces that look into it would cut holes in cliffs and
    // at the top of every full sub-chunk. Below the column's lowest sub-chunk
    // is the world floor, which stays hidden.
    gap.push(c || isAir(cx + dx, cy + dy, cz + dz) ? 0 : -1);
  }
  // Local coordinates run -1..16 for the ring of cells just outside the chunk.
  const at = (x, y, z) => {
    const n = ((y >> 4) + 1) * 9 + ((z >> 4) + 1) * 3 + (x >> 4) + 1;
    const c = nb[n];
    return c ? c[(((y & 15) << 4) | (z & 15)) << 4 | (x & 15)] : gap[n];
  };
  const solid = (x, y, z) => { const n = at(x, y, z); return n > 0 && info(n).opaque; };
  computeLight(cx, cy, cz, nb, gap);
  const buf = [0, 1, 2, 3].map(() => ({ p: [], c: [], l: [], u: [], i: [] }));
  const cell = [0, 0, 0];
  for (let y = 0; y < 16; y++) for (let z = 0; z < 16; z++) for (let x = 0; x < 16; x++) {
    const id = b[((y << 4 | z) << 4) | x];
    if (!id) continue;
    const inf = info(id);
    if (inf.shape === 'skip') continue;
    if (inf.head && artCells.get(key)?.has((y << 4 | z) << 4 | x)) continue;
    const wx = cx * 16 + x, wy = cy * 16 + y, wz = cz * 16 + z;
    const textured = !!inf.blk;
    const g = buf[(textured ? 0 : 2) + (inf.trans ? 1 : 0)];
    const flat = rgb(id), j = jitter(wx, wy, wz);

    if (inf.shape === 'cross') {
      // The pack names a double plant's lower half under down; side holds an
      // unrelated flower texture for it.
      // Flames glow whatever light the cell has; fire_0 is the pack's first frame.
      const face = inf.fire ? inf.blk.side : inf.blk.down, col = faceColor(inf, face, wx, wz), lt = inf.fire ? FULL_LT : cellLight(x, y, z);
      const uv = faceUVW(face, [[0, 0], [1, 0], [1, 1], [0, 1]]);
      for (const q of [[[0,0,0],[1,0,1],[1,1,1],[0,1,0]], [[1,0,0],[0,0,1],[0,1,1],[1,1,0]]])
        for (const backface of [false, true])
          quad(g, q.map(v => [wx + v[0], wy + v[1], wz + v[2]]), col, 1, 1, uv, null, backface, lt);
      continue;
    }
    if (inf.shape === 'quads') {
      const lt = cellLight(x, y, z);
      // A bed's colour is its own, not its block's.
      const colour = inf.bed === null ? undefined : bedColours.get(key)?.get((y << 4 | z) << 4 | x);
      let shapes = inf.quads;
      if (colour !== undefined) {
        shapes = bed(inf.bed, colour);
        for (const q of shapes) q.shade = shadeOf(q.p);
      }
      for (const q of shapes) {
        const pos = q.p.map(v => [wx + v[0], wy + v[1], wz + v[2]]), uv = faceUVW(q.face, q.st);
        quad(g, pos, q.col || WHITE, 1, q.shade, uv, null, false, lt);
        if (q.both) quad(g, pos, q.col || WHITE, 1, q.shade, uv, null, true, lt);
      }
      continue;
    }
    let boxes = inf.shape === 'cube' ? FULL : inf.boxes || BOXES[inf.shape] || FULL;
    // The surface of a water block with nothing on top sits below the block's
    // edge, as in the game; with water or a solid above it fills the block.
    if (inf.water) {
      const above = at(x, y + 1, z);
      if (above !== id && !(above > 0 && info(above).opaque) && above !== -1) boxes = WATER_TOP;
    }
    // Occlusion is only defined for whole-block faces of opaque cubes.
    const lit = inf.shape === 'cube' && (inf.opaque || inf.leaves);
    for (const box of boxes) {
      for (const f of FACES) {
        const flush = f.d[f.axis] > 0 ? box[f.axis + 3] === 1 : box[f.axis] === 0;
        if (flush) {
          const n = at(x + f.d[0], y + f.d[1], z + f.d[2]);
          if (n === -1) continue;                        // unloaded: hide until it arrives
          if (n === id && inf.shape === 'cube' && !inf.leaves) continue;
          if (n !== 0 && info(n).opaque) continue;       // opaque neighbour
          if (inf.pane && n !== 0 && info(n).pane) continue; // no seam inside a run of panes
        }
        const pos = [], st = [];
        for (const q of f.c) {
          const p = [0, 1, 2].map(k => box[k] + q[k] * (box[k + 3] - box[k]));
          pos.push([wx + p[0], wy + p[1], wz + p[2]]);
          st.push([f.sx ? p[f.ax] : 1 - p[f.ax], f.sy ? p[f.ay] : 1 - p[f.ay]]);
        }
        let ao = null;
        if (lit) {
          // Classic corner rule: two solid sides shut the corner completely,
          // otherwise each solid side or corner cell darkens it a step.
          ao = f.c.map(q => {
            const t1 = (f.axis + 1) % 3, t2 = (f.axis + 2) % 3;
            const s1 = q[t1] ? 1 : -1, s2 = q[t2] ? 1 : -1;
            cell[0] = x; cell[1] = y; cell[2] = z; cell[f.axis] += f.d[f.axis];
            const ax = cell[0], ay = cell[1], az = cell[2];
            const side = (u, v) => {
              cell[0] = ax; cell[1] = ay; cell[2] = az; cell[t1] += u; cell[t2] += v;
              return solid(cell[0], cell[1], cell[2]) ? 1 : 0;
            };
            const a = side(s1, 0), c = side(0, s2);
            return AO_LEVEL[a && c ? 3 : a + c + side(s1, s2)];
          });
        }
        const lt = faceLight(x, y, z, f);
        if (textured) {
          const face = inf.blk[f.n];
          let alpha = inf.alpha;
          if (inf.water && biomeTable) { const t = columnTints(wx >> 4, wz >> 4); if (t) alpha = t.alpha[(wx & 15) * 16 + (wz & 15)]; }
          quad(g, pos, faceColor(inf, face, wx, wz), alpha, SHADE[f.n], faceUVW(face, st), ao, false, lt);
        } else quad(g, pos, flat, inf.trans ? Math.min(inf.alpha, .6) : 1, SHADE[f.n] * j, null, ao, false, lt);
      }
    }
  }
  const out = [];
  buf.forEach((g, k) => {
    if (!g.i.length) return;
    const box = [Infinity, Infinity, Infinity, -Infinity, -Infinity, -Infinity];
    for (let n = 0; n < g.p.length; n += 3) for (let a = 0; a < 3; a++) {
      const v = g.p[n + a];
      if (v < box[a]) box[a] = v;
      if (v > box[a + 3]) box[a + 3] = v;
    }
    out.push({ k, p: new Float32Array(g.p), c: new Float32Array(g.c), l: new Uint8Array(g.l), u: new Float32Array(g.u), i: new Uint32Array(g.i), box });
  });
  return out;
}

function markDirty(key, neighbours) {
  dirty.add(key);
  if (!neighbours) return;
  const [cx, cy, cz] = key.split(',').map(Number);
  // The whole 3x3x3 ring mesh() reads: an occlusion probe at a chunk corner
  // reaches the edge and corner neighbours as well as the face ones.
  for (let dx = -1; dx <= 1; dx++) for (let dy = -1; dy <= 1; dy++) for (let dz = -1; dz <= 1; dz++) {
    if (!dx && !dy && !dz) continue;
    const k = (cx + dx) + ',' + (cy + dy) + ',' + (cz + dz);
    if (blocks.has(k)) dirty.add(k);
  }
}

function schedule() {
  if (scheduled) return;
  scheduled = true;
  setTimeout(run, 0);
}

// Nearest-first, in slices short enough that new messages are read between
// them, so a burst of chunks cannot starve edits or the camera position.
function run() {
  scheduled = false;
  if (!dirty.size && lightDirty.size) {
    for (const k of lightDirty) dirty.add(k);
    lightDirty.clear();
  }
  if (dirty.size) {
    const ordered = [...dirty].map(k => {
      const [a, b, c] = k.split(',').map(Number);
      return [k, (a * 16 + 8 - at.x) ** 2 + (b * 16 + 8 - at.y) ** 2 + (c * 16 + 8 - at.z) ** 2];
    }).sort((p, q) => p[1] - q[1]);
    const until = performance.now() + 15;
    for (const [k] of ordered) {
      if (performance.now() > until) break;
      dirty.delete(k);
      const parts = mesh(k);
      const transfer = [];
      for (const q of parts) transfer.push(q.p.buffer, q.c.buffer, q.l.buffer, q.u.buffer, q.i.buffer);
      postMessage({ t: 'mesh', epoch, key: k, parts }, transfer);
    }
  }
  postMessage({ t: 'status', epoch, seq, queued: dirty.size });
  if (dirty.size) schedule();
}

onmessage = ev => {
  const m = ev.data;
  if (m.seq !== undefined) seq = m.seq;
  switch (m.t) {
    case 'mats': {
      // A replacing message is a new connection's table; otherwise the
      // entries are new ids, and only a cell that already named one needs
      // meshing again, so a stream that keeps discovering blocks does not
      // re-mesh the world each time.
      let stale = m.replace;
      if (m.replace) { mats = []; missing.clear(); colorCache.clear(); forgetInfo(); }
      for (const [id, entry] of m.mats) {
        mats[id - 1] = entry;
        colorCache.delete(id); forgetInfo(id);
        if (missing.delete(id)) stale = true;
      }
      if (stale) for (const k of blocks.keys()) dirty.add(k);
      break;
    }
    case 'atlas':
      atlas = m.atlas; forgetInfo(); skyCache.clear(); tintCache.clear();
      for (const k of blocks.keys()) dirty.add(k);
      break;
    case 'set': {
      let floor;
      const cy = Number(m.key.split(',')[1]);
      withSkyCheck(m.key, () => { blocks.set(m.key, m.cells); floor = track(m.key); });
      if (floor === Infinity) markColumnRing(m.key, -Infinity, Infinity);
      else if (cy < floor) markColumnRing(m.key, cy, floor);
      markDirty(m.key, true);
      break;
    }
    case 'edit': {
      const b = blocks.get(m.key);
      if (b) { withSkyCheck(m.key, () => { b[m.i] = m.v; }); markDirty(m.key, true); }
      break;
    }
    case 'biomes':
      biomeTable = new Map(m.table.map(e => [e.id, e]));
      tintCache.clear();
      for (const k of blocks.keys()) dirty.add(k);
      break;
    case 'biome': {
      biomeCols.set(m.cx + ',' + m.cz, m.ids);
      for (let dx = -1; dx <= 1; dx++) for (let dz = -1; dz <= 1; dz++) {
        const ck = (m.cx + dx) + ',' + (m.cz + dz);
        tintCache.delete(ck);
        // Only a mesh that was tinted from other biomes needs redoing.
        if (!biomeTable) continue;
        const ys = columns.get(ck);
        if (ys) for (const y of ys) dirty.add((m.cx + dx) + ',' + y + ',' + (m.cz + dz));
      }
      break;
    }
    case 'clear':
      artCells.clear(); bedColours.clear();
      blocks.clear(); columns.clear(); dirty.clear(); lightDirty.clear(); missing.clear(); skyCache.clear();
      biomeCols.clear(); tintCache.clear(); epoch = m.epoch;
      break;
    case 'art':
      if (m.cells.length) artCells.set(m.key, new Set(m.cells));
      else artCells.delete(m.key);
      if (blocks.has(m.key)) dirty.add(m.key);
      break;
    case 'beds':
      if (!m.cells.length && !bedColours.has(m.key)) return;
      if (m.cells.length) bedColours.set(m.key, new Map(m.cells));
      else bedColours.delete(m.key);
      if (blocks.has(m.key)) dirty.add(m.key);
      break;
    case 'at':
      at = m.at;
      return;
  }
  schedule();
};
