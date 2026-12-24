'use strict';

// What the structures' script does, checked by doing it: the script is run
// in a page of the kind dom.cjs makes, beside the panel's own script, with
// a map that only remembers what was put on it and a server that answers
// as these tests tell it to. Run by `go test ./web/` where there is a node
// to run it with, or by hand: `node web/testdata/structures.test.cjs`.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { page } = require('./dom.cjs');

const same = (got, want) => assert.equal(JSON.stringify(got), JSON.stringify(want));
const tick = () => new Promise((done) => setTimeout(done, 0));
const tests = [];
const test = (name, fn) => tests.push([name, fn]);

// Every kind a server with all of them lists, as it lists them.
const CATALOG = [
  { kind: 'fortress', dimensions: ['nether'] },
  { kind: 'monument', dimensions: ['overworld'] },
  { kind: 'village', dimensions: ['overworld'], quiet: true },
  { kind: 'stronghold', dimensions: ['overworld'], asked: true },
  { kind: 'ruined_portal', dimensions: ['overworld', 'nether'], quiet: true },
  { kind: 'bastion', dimensions: ['nether'], quiet: true },
  { kind: 'end_city', dimensions: ['end'], asked: true, quiet: true },
  { kind: 'end_gateway', dimensions: ['end'] },
];
const box = (x, z) => ({ minX: x, minY: 60, minZ: z, maxX: x + 10, maxY: 70, maxZ: z + 10 });
const WORLD = {
  overworld: {
    recorded: [{ kind: 'monument', ...box(0, 0), areas: 4 }, { kind: 'village', ...box(100, 0), village: { counted: false } }, { kind: 'village', ...box(200, 0), village: { counted: false } },
      { kind: 'stronghold', ...box(300, 0), evidence: 9 }, { kind: 'ruined_portal', ...box(400, 0), evidence: 1 }, { kind: 'ruined_portal', ...box(500, 0), evidence: 1 }],
    predicted: [{ kind: 'monument', x: 1000, z: 0, candidate: true }, { kind: 'ruined_portal', x: 1100, z: 0, generated: true, vacant: true }, { kind: 'village', x: 1200, z: 0, generated: true, vacant: true },
      { kind: 'village', x: 1300, z: 0, candidate: true }],
    kinds: { monument: { state: 'verified', agree: 4, disagree: 0 } },
  },
  nether: {
    recorded: [{ kind: 'fortress', ...box(0, 0), areas: 9 }, { kind: 'bastion', ...box(100, 0), evidence: 5 }, { kind: 'ruined_portal', ...box(200, 0), evidence: 1 }],
    predicted: [{ kind: 'fortress', x: 1000, z: 0 }],
    kinds: {},
  },
  end: {
    recorded: [{ kind: 'end_city', ...box(0, 0), evidence: 30 }, { kind: 'end_gateway', ...box(100, 0), evidence: 1 }],
    predicted: [{ kind: 'end_city', x: 1000, z: 0, candidate: true }],
    kinds: {},
  },
};

// A page with the panel, the structures' script and what that script asks
// of the rest of the page. answer(dimension) is what the server says.
async function load({ storage = new Map(), catalog = CATALOG, world = WORLD, dimension = 'overworld', answer, markers, heights = false } = {}) {
  const p = page(storage);
  const { win, doc } = p;
  // The sheet a structure opens, as the page has it, where a test opens one.
  if (markers) {
    const made = new Map();
    for (const id of ['structure', 'structure-picture', 'structure-title', 'structure-standing', 'structure-body', 'structure-go', 'structure-copy', 'structure-link', 'structure-said', 'structure-close']) {
      made.set(id, doc.createElement(id === 'structure' ? 'dialog' : 'div'));
    }
    const dialog = made.get('structure');
    dialog.showModal = () => { dialog.open = true; };
    dialog.close = () => { dialog.open = false; };
    const byId = doc.getElementById;
    doc.getElementById = (id) => made.get(id) || byId(id);
    win.mcmap.markers = markers;
    win.AbortController = AbortController;
  }
  const state = { dimension, asked: [], map: new Set() };
  const layer = () => {
    const group = { layers: [] };
    group.addTo = (to) => { if (to === win.mcmap.map) state.map.add(group); else to.layers.push(group); return group; };
    group.clearLayers = () => { group.layers = []; };
    group.removeLayer = (layer) => { group.layers = group.layers.filter((one) => one !== layer); };
    group.eachLayer = (fn) => group.layers.forEach(fn);
    return group;
  };
  const drawn = (what) => {
    const thing = { ...what };
    thing.bindTooltip = (label) => { thing.label = label; return thing; };
    thing.on = () => thing;
    thing.addTo = (group) => { group.layers.push(thing); return thing; };
    thing.getLatLng = () => thing.at;
    thing.getElement = () => null;
    return thing;
  };
  win.L = {
    layerGroup: layer,
    marker: (at, options) => drawn({ at, icon: options.icon }),
    rectangle: (bounds) => drawn({ bounds, getBounds: () => bounds }),
    divIcon: (options) => options,
    latLngBounds: () => ({ extend() {}, isValid: () => false }),
  };
  Object.assign(win.mcmap, {
    map: { hasLayer: (group) => state.map.has(group), removeLayer: (group) => state.map.delete(group), getCenter: () => ({ lat: 0, lng: 0 }), fitBounds() {} },
    icons: { picture: () => doc.createElement('span'), keyOf: (group, of) => `${group}/${of.kind}`, paint() {} },
    names: {
      structure: (kind) => kind.split('_').map((word) => word[0].toUpperCase() + word.slice(1)).join(' '),
      plural: (name) => `${name}s`, tidy: (id) => id, entity: (id) => id, container: (id) => id, kindOf: (id) => id,
    },
    dimension: () => state.dimension,
    label: (id) => id,
    go: () => true,
  });
  win.setInterval = () => 0;
  win.fetch = async (address) => {
    state.asked.push(address);
    const at = /dimension=([a-z]+)/.exec(address)[1];
    // What the save holds in one structure is not what these tests ask.
    if (address.startsWith('api/structures/detail')) return { ok: false, status: 404 };
    const given = answer ? answer(at, address) : undefined;
    if (given && given.status) return { ok: false, status: given.status };
    const body = given || { surveyed: true, prediction: 'verified', recorded: [], predicted: [], kinds: {}, ...world[at], ...(catalog ? { catalog } : {}) };
    return { ok: true, status: 200, json: async () => JSON.parse(JSON.stringify(body)) };
  };
  // The height bands, with what the panel is told of them kept.
  const banded = { items: [], note: '' };
  if (heights) {
    const register = win.mcmap.layers.register;
    win.mcmap.layers.register = (spec) => {
      const row = register(spec);
      if (spec.group === 'heights' && spec.id === 'bands') {
        for (const [name, keep] of [['setItems', (list) => { banded.items = list; }], ['setNote', (text) => { banded.note = text; }]]) {
          const was = row[name];
          row[name] = (...args) => { keep(...args); return was.apply(row, args); };
        }
      }
      return row;
    };
    vm.runInContext(fs.readFileSync(path.join(__dirname, '..', 'heights.js'), 'utf8'), win, { filename: 'heights.js' });
    win.mcmap.layers.register = register;
  }
  vm.runInContext(fs.readFileSync(path.join(__dirname, '..', 'structures.js'), 'utf8'), win, { filename: 'structures.js' });
  const settle = async () => { for (let i = 0; i < 6; i++) await tick(); await new Promise((done) => setTimeout(done, 10)); };
  await settle();
  const tree = () => doc.getElementById('layers-body').querySelector('.tree');
  const nameOf = (li) => {
    const row = li.children.find((child) => child.classList.contains('row'));
    const name = row ? row.children.find((child) => child.classList.contains('name')) : null;
    return name ? name.textContent : '';
  };
  const section = () => tree().children.find((li) => nameOf(li) === 'Structures');
  const lines = () => {
    const out = {};
    const kids = section().children.find((child) => child.classList.contains('kids'));
    for (const li of kids.children.filter((child) => child.classList.contains('node'))) {
      const row = li.children.find((child) => child.classList.contains('row'));
      const part = (name) => row.children.find((child) => child.classList.contains(name));
      out[nameOf(li)] = { count: part('count') ? part('count').textContent : '', on: part('check').getAttribute('aria-checked'), row, li };
    }
    return out;
  };
  const kinds = () => Object.keys(lines()).filter((name) => !['Known', 'Predicted', 'Possible'].includes(name));
  const press = async (name) => { lines()[name].row.children.find((child) => child.classList.contains('check')).click(); await settle(); };
  // What is on the map, by what each mark's tooltip says it is.
  const onMap = () => [...state.map].flatMap((group) => group.layers).filter((thing) => thing.label).map((thing) => thing.label.children[0].textContent).sort();
  const classes = () => [...state.map].flatMap((group) => group.layers).filter((thing) => thing.icon).map((thing) => `${thing.label.children[0].textContent} | ${thing.icon.className}`).sort();
  const go = async (to) => { state.dimension = to; doc.dispatchEvent({ type: 'mcmap:view' }); await settle(); };
  const noteOf = (name) => {
    const li = lines()[name].li;
    const find = (node) => (node.classList && node.classList.contains('note') ? node : (node.children || []).map(find).find(Boolean));
    const note = find(li);
    return note ? note.textContent : '';
  };
  // Every note of the sheet that is open, as it reads.
  const sheetNotes = () => {
    const out = [];
    const walk = (node) => { if (node.classList && node.classList.contains('note')) out.push(node.textContent); (node.children || []).forEach(walk); };
    walk(doc.getElementById('structure-body'));
    return out;
  };
  return { ...p, state, lines, kinds, press, onMap, classes, go, noteOf, sheetNotes, settle, structures: win.mcmap.structures, storage, banded };
}

test('a dimension is listed with the kinds the server says it can hold, and its own counts', async () => {
  const p = await load();
  same(p.kinds(), ['Monuments', 'Villages', 'Strongholds', 'Ruined Portals']);
  same(['Monuments', 'Villages', 'Strongholds', 'Ruined Portals'].map((name) => p.lines()[name].count), ['1', '2', '1', '2']);
  assert.ok(p.state.asked[0].includes('dimension=overworld') && p.state.asked[0].includes('kinds=all'), p.state.asked[0]);
  await p.go('nether');
  same(p.kinds(), ['Fortresss', 'Ruined Portals', 'Bastions']);
  assert.equal(p.lines()['Ruined Portals'].count, '1', 'the portals of the Nether, not the overworld\'s');
  await p.go('end');
  same(p.kinds(), ['End Citys', 'End Gateways']);
});

test('a kind keeps its choice from one dimension to the next, and is drawn or not by it', async () => {
  const p = await load();
  await p.press('Ruined Portals');
  assert.ok(!p.onMap().some((label) => label.startsWith('Ruined Portal')), 'hidden in the overworld');
  await p.go('nether');
  assert.equal(p.lines()['Ruined Portals'].on, 'false');
  assert.ok(!p.onMap().some((label) => label.startsWith('Ruined Portal')), 'and so in the Nether');
  assert.ok(p.onMap().some((label) => label.startsWith('Bastion')));
  await p.go('overworld');
  assert.equal(p.lines()['Ruined Portals'].on, 'false');
  assert.equal(p.lines().Villages.on, 'true');
});

test('a kind that is off until asked for is off from the first answer, and asked for by its row alone', async () => {
  const p = await load({ dimension: 'end' });
  assert.equal(p.lines()['End Citys'].on, 'false');
  assert.ok(!p.onMap().some((label) => label.startsWith('End City')), `drawn before it was asked for: ${p.onMap()}`);
  assert.ok(p.onMap().some((label) => label.startsWith('End Gateway')));
  same(p.structures.asked(), []);
  await p.press('End Citys');
  assert.ok(p.onMap().some((label) => label.startsWith('End City · found by its blocks')));
  same(p.structures.asked(), ['end_city']);
  // What a link or a view says of it shows nothing the viewer has not asked for.
  const q = await load({ dimension: 'end' });
  q.settings.set('layers', { ...q.settings.get('layers'), 'structures#kinds': { only: 'end_city', hidden: [] } });
  q.layers.adopt([]);
  await q.settle();
  assert.ok(!q.onMap().some((label) => label.startsWith('End City')), `shown by a view's "only": ${q.onMap()}`);
  same(q.structures.asked(), []);
});

test('a kind the server does not list has no line and is not drawn, whatever else is sent', async () => {
  const withheld = CATALOG.filter((k) => k.kind !== 'ruined_portal');
  const p = await load({ catalog: withheld });
  same(p.kinds(), ['Monuments', 'Villages', 'Strongholds']);
  assert.ok(!p.onMap().some((label) => label.startsWith('Ruined Portal')), `drawn though it is not listed: ${p.onMap()}`);
  await p.go('nether');
  same(p.kinds(), ['Fortresss', 'Bastions']);
});

test('a server from before it listed its kinds is shown the seven there were then, in every dimension', async () => {
  const old = {
    overworld: { recorded: WORLD.overworld.recorded.filter((s) => s.kind !== 'ruined_portal'), predicted: [], kinds: {} },
    // A kind of a later server, sent with no word of which kinds there
    // are: it has no line to be put away by, as it never had.
    nether: { recorded: [WORLD.nether.recorded[0], WORLD.nether.recorded[1]], predicted: [], kinds: {} },
  };
  const p = await load({ catalog: null, world: old });
  same(p.kinds(), ['Monuments', 'Villages', 'Strongholds']);
  assert.equal(p.lines().Strongholds.on, 'false');
  await p.go('nether');
  // Its fortress, and the stronghold's line, which such a server's page always had.
  same(p.kinds(), ['Fortresss', 'Strongholds']);
});

test('the kinds a dimension has are known before the first survey has found any', async () => {
  const p = await load({ dimension: 'end', answer: () => ({ surveyed: false, recorded: [], predicted: [], kinds: {}, catalog: CATALOG }) });
  // Only the kind that is listed so that it can be asked for; none of the overworld's.
  same(p.kinds(), ['End Citys']);
});

test('a site with nothing found at it is said to be that, and is not counted as predicted', async () => {
  const p = await load();
  const drawn = p.classes();
  assert.ok(drawn.includes('Ruined Portal · a site with nothing found at it now | structure predicted vacant'), drawn.join('\n'));
  assert.ok(drawn.includes('Village · a site with nothing found at it now | structure predicted vacant'), drawn.join('\n'));
  assert.ok(drawn.includes('Monument · possible here | structure predicted candidate'));
  assert.ok(!drawn.some((line) => /Ruined Portal · predicted from the seed/.test(line)));
  assert.match(p.noteOf('Ruined Portals'), /1 site with nothing found/);
  assert.match(p.noteOf('Villages'), /1 possible, 1 site with nothing found/);
  assert.doesNotMatch(p.noteOf('Villages'), /predicted/);
  // A server from before it said so means the same by a finished site of such a kind.
  const world = { ...WORLD, overworld: { ...WORLD.overworld, predicted: [{ kind: 'village', x: 1200, z: 0, generated: true }, { kind: 'monument', x: 900, z: 0, generated: true }] } };
  const q = await load({ world });
  same(q.classes().filter((line) => line.includes('predicted')), ['Monument · predicted from the seed | structure predicted doubted', 'Village · a site with nothing found at it now | structure predicted vacant']);
});

test('a fortress\'s line says what it counts', async () => {
  const p = await load({ dimension: 'nether' });
  assert.match(p.noteOf('Fortresss'), /Parts within 96 blocks of each other are counted as one fortress/);
});

test('what a sheet counts of the markers is said to be of the day they are drawn for, and of the last snapshot only now', async () => {
  const counted = () => ({ beds: new Map([['Red Bed', 1]]), containers: new Map(), mobs: [] });
  const monument = { kind: 'monument', recorded: true, x: 5, z: 5, dimension: 'overworld' };
  const counts = (p) => p.sheetNotes().find((note) => note.startsWith('Counted from the layers loaded now'));

  const now = await load({ markers: { day: () => '', within: counted } });
  now.structures.show(monument);
  await now.settle();
  assert.match(counts(now), /beds, containers and named mobs as of the last snapshot,/);

  const then = await load({ markers: { day: () => '2026-10-12', within: counted } });
  then.structures.show(monument);
  await then.settle();
  assert.match(counts(then), /beds, containers and named mobs as kept on 2026-10-12,/);
  assert.doesNotMatch(counts(then), /last snapshot/, 'a day\'s markers are not the last snapshot\'s');

  // A markers' script from before it drew a day's has only today's.
  const old = await load({ markers: { within: counted } });
  old.structures.show(monument);
  await old.settle();
  assert.match(counts(old), /as of the last snapshot,/);
});

test('a sheet lists the containers inside to be opened only where it is given them', async () => {
  const opened = [];
  const monument = { kind: 'monument', recorded: true, x: 5, z: 5, dimension: 'overworld' };
  const within = (openable) => () => ({ beds: new Map(), containers: new Map([['Chest', 2]]), mobs: [], openable });
  const look = (p) => p.doc.getElementById('structure-body');

  const nobody = await load({ markers: { day: () => '', within: within([]) } });
  nobody.structures.show(monument);
  await nobody.settle();
  assert.doesNotMatch(look(nobody).textContent, /Look inside/);

  const chest = { name: '<b>Loot</b>', what: 'X 1, Y 2, Z 3', open: () => opened.push('one') };
  const admin = await load({ markers: { day: () => '', within: within([chest, ...Array(40).fill(chest)]) } });
  admin.structures.show(monument);
  await admin.settle();
  assert.match(look(admin).textContent, /Look inside/);
  assert.match(look(admin).textContent, /and 11 more/);
  const buttons = look(admin).querySelectorAll('button').filter((b) => b.textContent === '<b>Loot</b> (X 1, Y 2, Z 3)');
  assert.equal(buttons.length, 30);
  buttons[0].click();
  assert.deepEqual(opened, ['one']);
});

// --- the height bands -------------------------------------------------------------

const boxAt = (x, z, minY, maxY, s) => ({ minX: x, minY, minZ: z, maxX: x + 10, maxY, maxZ: z + 10, ...(s === undefined ? {} : { s }) });
const HEIGHT_WORLD = {
  overworld: {
    recorded: [
      { kind: 'monument', ...boxAt(0, 0, 60, 70, 70) },
      { kind: 'village', ...boxAt(100, 0, 100, 110, 70), village: { counted: false } },
      { kind: 'village', ...boxAt(200, 0, 5, 20, 70), village: { counted: false } },
      // A structure the world gives no height for.
      { kind: 'ruined_portal', minX: 300, minZ: 0, maxX: 310, maxZ: 10, evidence: 1 },
    ],
    predicted: [{ kind: 'monument', x: 1000, z: 0 }, { kind: 'village', x: 1100, z: 0, candidate: true }],
    kinds: {},
  },
};
const hide = async (p, ...ids) => {
  p.settings.set('layers', { ...p.settings.get('layers'), 'heights#bands': { only: null, hidden: ids } });
  p.layers.adopt([]);
  await p.settle();
};
const recordedOnMap = (p) => p.onMap().filter((label) => label.includes('recorded by the world') || label.includes('found by its blocks')).map((label) => label.split(' · ')[0]);

test('a recorded structure is on the map by the bands its box reaches, and a prediction, which has no height, always is', async () => {
  const p = await load({ world: HEIGHT_WORLD, heights: true });
  same(recordedOnMap(p).sort(), ['Monument', 'Ruined Portal', 'Village', 'Village']);
  await hide(p, 'sky');
  same(recordedOnMap(p).sort(), ['Monument', 'Ruined Portal', 'Village'], 'the village at 100 to 110 is in the sky');
  // The monument's box is in the surface and the shallow underground: it stays while either is shown.
  await hide(p, 'sky', 'surface');
  same(recordedOnMap(p).sort(), ['Monument', 'Ruined Portal', 'Village']);
  await hide(p, 'sky', 'surface', 'shallow');
  same(recordedOnMap(p).sort(), ['Ruined Portal', 'Village'], 'the village at 5 to 20 is deep');
  await hide(p, 'sky', 'surface', 'shallow', 'deep', 'deepslate');
  same(recordedOnMap(p), ['Ruined Portal'], 'the one with no height is never hidden');
  assert.ok(p.onMap().some((label) => label.includes('predicted from the seed')), 'nor is a prediction');
  assert.ok(p.onMap().some((label) => label.includes('possible here')));
  await hide(p);
  assert.equal(recordedOnMap(p).length, 4);
});

test('the bands count a structure in each band it reaches, and the ones with no height apart', async () => {
  const p = await load({ world: HEIGHT_WORLD, heights: true });
  await new Promise((done) => setTimeout(done, 30));
  const counts = Object.fromEntries(p.banded.items.map((item) => [item.id, item.count]));
  same(counts, { sky: 1, surface: 1, shallow: 1, deep: 1, deepslate: 0 });
  assert.match(p.banded.note, /^3 with no known height, always shown$/, 'the portal and the two predicted');
});

test('the nether\'s structures are sorted by fixed heights, with no surface sent', async () => {
  const world = { nether: { recorded: [{ kind: 'fortress', ...boxAt(0, 0, 40, 100) }, { kind: 'bastion', ...boxAt(100, 0, 10, 20), evidence: 5 }], predicted: [], kinds: {} } };
  const p = await load({ world, heights: true, dimension: 'nether' });
  await new Promise((done) => setTimeout(done, 30));
  const counts = Object.fromEntries(p.banded.items.map((item) => [item.id, item.count]));
  same(counts, { upper: 1, middle: 1, lava: 1 });
  await hide(p, 'lava');
  same(recordedOnMap(p), ['Fortress']);
});

(async () => {
  let failed = 0;
  for (const [name, fn] of tests) {
    try {
      await fn();
      console.log(`ok   ${name}`);
    } catch (err) {
      failed += 1;
      console.log(`FAIL ${name}\n     ${String(err && err.stack ? err.stack : err).split('\n').slice(0, 8).join('\n     ')}`);
    }
  }
  console.log(`${tests.length - failed} of ${tests.length} passed`);
  process.exit(failed ? 1 : 0);
})();
