// Sign text, banner patterns and head art: the block entity frames of the
// camera stream, drawn over the plain shapes the mesher makes. Three.js and
// the entity sheet are handed in, so node can run the decoding and composing.
//
// Sign text is what a player typed. It reaches the screen only through
// fillText on a canvas.

const SIGN = 1, BANNER = 2, HEAD = 3, BED = 4;
const HEADS = ['skeleton_skull', 'wither_skeleton_skull', 'zombie_head', 'player_head', 'creeper_head', 'dragon_head', 'piglin_head'];
const HEAD_ENTITY = {
  skeleton_skull: 'skeleton', wither_skeleton_skull: 'wither_skeleton', zombie_head: 'zombie', player_head: 'player',
  creeper_head: 'creeper', dragon_head: 'ender_dragon', piglin_head: 'piglin',
};
// The dragon's head is twice a mob's.
const HEAD_SCALE = { dragon_head: .5 };
// The game's dyes, in the order banner data numbers them: black is 0.
export const BANNER_DYES = [
  0x1d1d21, 0xb02e26, 0x5e7c16, 0x835432, 0x3c44aa, 0x8932b8, 0x169c9c, 0x9d9d97,
  0x474f52, 0xf38baa, 0x80c71f, 0xfed83d, 0x3ab3da, 0xc74ebd, 0xf9801d, 0xf9fffe,
];
export const BANNER_PATTERNS = {
  bo: 'border', bri: 'bricks', mc: 'circle', cre: 'creeper', cr: 'cross', cbo: 'curly_border', lud: 'diagonal_left',
  rd: 'diagonal_right', ld: 'diagonal_up_left', rud: 'diagonal_up_right', flo: 'flower', gra: 'gradient', gru: 'gradient_up',
  hh: 'half_horizontal', hhb: 'half_horizontal_bottom', vh: 'half_vertical', vhr: 'half_vertical_right', moj: 'mojang',
  mr: 'rhombus', sku: 'skull', ss: 'small_stripes', bl: 'square_bottom_left', br: 'square_bottom_right',
  tl: 'square_top_left', tr: 'square_top_right', sc: 'straight_cross', bs: 'stripe_bottom', cs: 'stripe_center',
  dls: 'stripe_downleft', drs: 'stripe_downright', ls: 'stripe_left', ms: 'stripe_middle', rs: 'stripe_right',
  ts: 'stripe_top', bt: 'triangle_bottom', tt: 'triangle_top', bts: 'triangles_bottom', tts: 'triangles_top',
  glb: 'globe', pig: 'piglin', flw: 'flow', gus: 'guster',
};

// Frame 24: [24][cx i32][cy i32][cz i32][n u16]{cell u16, kind u8, ...}; the
// layout is documented beside the encoder in blockentity.go.
export function decodeBlockEntities(u8) {
  const dv = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
  const key = dv.getInt32(1, true) + ',' + dv.getInt32(5, true) + ',' + dv.getInt32(9, true);
  let p = 15;
  const text = n => { const s = new TextDecoder().decode(u8.subarray(p, p + n)); p += n; return s; };
  const entries = new Map();
  for (let n = dv.getUint16(13, true); n > 0; n--) {
    const cell = dv.getUint16(p, true), kind = u8[p + 2];
    const start = p += 3;
    let e;
    if (kind === SIGN) {
      const side = () => {
        const glow = (u8[p] & 1) !== 0, rgb = (u8[p + 1] << 16) | (u8[p + 2] << 8) | u8[p + 3], len = dv.getUint16(p + 4, true);
        p += 6;
        return { glow, rgb, text: text(len) };
      };
      e = { kind, front: side(), back: side() };
    } else if (kind === BANNER) {
      e = { kind, base: u8[p], ominous: (u8[p + 1] & 1) !== 0, patterns: [] };
      let count = u8[p + 2];
      for (p += 3; count > 0; count--) {
        const colour = u8[p], len = u8[p + 1];
        p += 2;
        e.patterns.push({ colour, code: text(len) });
      }
    } else if (kind === HEAD) {
      e = { kind, type: u8[p], turn: u8[p + 1] };
      p += 2;
    } else if (kind === BED) {
      e = { kind, colour: u8[p++] & 15 };
    } else break; // its length is unknown, so nothing after it can be read
    // What the record says, to tell a changed one from one sent again.
    e.sig = u8.subarray(start - 1, p).join();
    entries.set(cell, e);
  }
  return { key, entries };
}

// The mesher draws a bed, and needs only its colour.
export function bedCells(entries) {
  return [...entries].filter(([, e]) => e.kind === BED).map(([cell, e]) => [cell, e.colour]);
}

// A sign shows four lines.
export function signLines(text) {
  return text.split('\n').slice(0, 4).map(l => [...l].slice(0, 32).join(''));
}

// Lays each layer's white picture, dyed, over the ones before it. All are RGBA
// of one size.
export function composeBanner(layers, size) {
  const out = new Uint8ClampedArray(size * 4);
  for (const { px, dye } of layers) {
    const r = dye === undefined ? 255 : dye >> 16, g = dye === undefined ? 255 : (dye >> 8) & 255, b = dye === undefined ? 255 : dye & 255;
    for (let i = 0; i < size * 4; i += 4) {
      const a = px[i + 3] / 255;
      if (!a) continue;
      out[i] = px[i] * r / 255 * a + out[i] * (1 - a);
      out[i + 1] = px[i + 1] * g / 255 * a + out[i + 1] * (1 - a);
      out[i + 2] = px[i + 2] * b / 255 * a + out[i + 2] * (1 - a);
      out[i + 3] = px[i + 3] + out[i + 3] * (1 - a);
    }
  }
  return out;
}

// ground_sign_direction counts sixteenths of a turn from facing south;
// facing_direction names the side faced. Both as the mesher reads them.
const groundTurn = d => (parseInt(d, 10) || 0) * Math.PI / 8;
const WALL_TURN = { 2: Math.PI, 3: 0, 4: Math.PI / 2, 5: -Math.PI / 2 };

// Where a sign's writing or a banner's cloth is, in sixteenths, in the block
// facing south: its height, size, and the depth of each side that can be seen.
export function facePlacement(name) {
  const [base, state = ''] = name.split('@');
  if (base.endsWith('hanging_sign')) {
    const [, attached, facing, ground] = state.split(',');
    return { turn: attached === '1' ? groundTurn(ground) : WALL_TURN[facing] || 0, y: 5, w: 13, h: 8, front: 9.1, back: 6.9 };
  }
  if (base.endsWith('wall_sign')) return { turn: WALL_TURN[state] || 0, y: 8, w: 15, h: 7.5, front: 1.6 };
  if (base.endsWith('standing_sign')) return { turn: groundTurn(state), y: 13, w: 15, h: 7.5, front: 9.1, back: 6.9 };
  if (base === 'wall_banner') return { turn: WALL_TURN[state] || 0, y: .5, w: 14, h: 29, front: 3.05 };
  if (base === 'standing_banner') return { turn: groundTurn(state), y: 16.5, w: 14, h: 27, front: 10.05, back: 8.95 };
  return null;
}

// Which head a block is: its own name, or the data of the older single block.
export function headOf(name, type) {
  const base = name.split('@')[0];
  if (base === 'skull') return HEADS[type] ?? null;
  return Object.hasOwn(HEAD_ENTITY, base) ? base : null;
}

// How far each kind is worth drawing, in blocks, and how many at once.
const RANGE = { [SIGN]: 32, [BANNER]: 64, [HEAD]: 64 };
const LIMIT = { [SIGN]: 96, [BANNER]: 64, [HEAD]: 128 };
const RECHECK_MS = 200;
const BUILD_MS = 3; // a frame's share for new canvases and geometry

// deps: THREE, scene, boneGeometry, packEuler, sheet() -> {doc, tex, key,
// size} or null, blockName(key, cell), and art(key, cells), told which heads
// of a sub-chunk are drawn here so the mesher leaves its plain shape out.
export function createBlockEntities(deps) {
  const { THREE, scene, boneGeometry, packEuler, blockName, art } = deps;
  const held = new Map(); // sub-chunk key -> Map(cell -> record)
  const drawn = new Map(); // "key|cell" -> {sig, key, cell, kind, object, release}
  const shared = new Map(); // texture key -> {tex, mats, uses}
  const geos = new Map(); // bone -> geometry
  let pixels = null, headMat = null, sheetKey = null, checkedAt = -Infinity;

  function texture(key, paint, nearest) {
    let s = shared.get(key);
    if (!s) {
      const tex = new THREE.CanvasTexture(paint());
      tex.colorSpace = THREE.SRGBColorSpace;
      if (nearest) { tex.magFilter = tex.minFilter = THREE.NearestFilter; tex.generateMipmaps = false; }
      shared.set(key, s = { tex, mat: null, uses: 0 });
    }
    return s;
  }
  function use(key, s, lit) {
    s.mat ??= new THREE[lit ? 'MeshLambertMaterial' : 'MeshBasicMaterial']({ map: s.tex, alphaTest: .1, transparent: true });
    s.uses++;
    return () => {
      if (--s.uses > 0) return;
      s.tex.dispose(); s.mat.dispose(); shared.delete(key);
    };
  }

  function canvas(w, h) {
    const c = document.createElement('canvas');
    c.width = w; c.height = h;
    return c;
  }

  function paintSign({ text, rgb, glow }) {
    const c = canvas(256, 128), g = c.getContext('2d');
    g.font = 'bold 26px monospace';
    g.textAlign = 'center';
    g.textBaseline = 'middle';
    const lines = signLines(text), ink = '#' + rgb.toString(16).padStart(6, '0');
    lines.forEach((line, i) => {
      const y = 64 + (i - (lines.length - 1) / 2) * 30;
      // Glowing text has a dark outline, as in the game.
      if (glow) { g.strokeStyle = '#000a'; g.lineWidth = 4; g.strokeText(line, 128, y, 248); }
      g.fillStyle = ink;
      g.fillText(line, 128, y, 248);
    });
    return c;
  }

  // The front of the cloth is 20x40 at (1, 1) of a 64-wide banner picture.
  function paintBanner(e, rects) {
    const scale = Math.max(1, Math.round((rects.base[2] - rects.base[0]) / 64)), w = 20 * scale, h = 40 * scale;
    const region = (r, dye) => ({ px: pixels.getImageData(r[0] + scale, r[1] + scale, w, h).data, dye });
    const layers = [region(rects.base, BANNER_DYES[e.base])];
    if (e.ominous && rects.pattern_illager) layers.push(region(rects.pattern_illager));
    else for (const p of e.patterns) {
      const r = rects[BANNER_PATTERNS[p.code]];
      if (r) layers.push(region(r, BANNER_DYES[p.colour]));
    }
    const c = canvas(w, h);
    c.getContext('2d').putImageData(new ImageData(composeBanner(layers, w * h), w, h), 0, 0);
    return c;
  }

  // Both seen sides of a flat face, as planes about the block's upright axis.
  function faces(at, front, back) {
    const group = new THREE.Group();
    const releases = [];
    for (const [side, z, spin] of [[front, at.front, 0], [back, at.back, Math.PI]]) {
      if (!side || z === undefined) continue;
      const geo = new THREE.PlaneGeometry(at.w / 16, at.h / 16);
      const mesh = new THREE.Mesh(geo, side.s.mat);
      mesh.position.set(0, at.y / 16, (z - 8) / 16);
      mesh.rotation.y = spin;
      group.add(mesh);
      releases.push(() => geo.dispose(), side.release);
    }
    group.rotation.y = -at.turn;
    return { object: group, release: () => releases.forEach(r => r()) };
  }

  function buildSign(e, at) {
    const side = s => {
      if (!s.text.trim()) return null;
      const key = `sign|${s.rgb}|${s.glow}|${s.text}`, t = texture(key, () => paintSign(s));
      return { s: t, release: use(key, t, !s.glow) };
    };
    const front = side(e.front), back = at.back === undefined ? null : side(e.back);
    return front || back ? faces(at, front, back) : null;
  }

  function buildBanner(e, at, sheet) {
    const rects = sheet.doc.banners;
    // A sheet without the pictures leaves the plain cloth showing.
    if (!rects?.base) return null;
    if (!pixels) {
      const c = canvas(sheet.size.w, sheet.size.h);
      pixels = c.getContext('2d', { willReadFrequently: true });
      pixels.drawImage(sheet.tex.image, 0, 0);
    }
    const key = `banner|${e.base}|${e.ominous}|${e.patterns.map(p => p.code + p.colour).join()}`;
    const t = texture(key, () => paintBanner(e, rects), true);
    // The back of a banner shows the same cloth; a wall banner has none, and a
    // use taken for it would never be given back.
    const side = () => ({ s: t, release: use(key, t, true) });
    return faces(at, side(), at.back === undefined ? null : side());
  }

  // A head is the head bones of the mob it came from.
  function buildHead(e, name, sheet) {
    const head = headOf(name, e.type);
    const bones = head && sheet.doc.models['minecraft:' + HEAD_ENTITY[head]]?.d[0].bones;
    const top = bones?.find(b => b.n.toLowerCase() === 'head');
    if (!top) return null;
    const groups = new Map();
    const under = b => {
      for (let at = b, hops = 0; at && hops <= bones.length; at = bones.find(x => x.n === at.p), hops++) if (at === top) return true;
      return false;
    };
    let main = null, volume = -1;
    for (const b of bones) {
      if (!under(b)) continue;
      const g = new THREE.Group();
      if (b.r && b !== top) g.rotation.copy(packEuler(b.r));
      let geo = geos.get(b);
      if (geo === undefined) geos.set(b, geo = boneGeometry(b, sheet.size));
      headMat ??= new THREE.MeshLambertMaterial({ map: sheet.tex, alphaTest: .5, side: THREE.DoubleSide });
      if (geo) g.add(new THREE.Mesh(geo, headMat));
      groups.set(b.n, { b, g });
      for (const c of b.c ?? []) {
        const v = c.sz[0] * c.sz[1] * c.sz[2];
        if (v > volume) { main = c; volume = v; }
      }
    }
    if (!main) return null;
    const model = new THREE.Group();
    for (const { b, g } of groups.values()) {
      const parent = b === top ? null : groups.get(b.p);
      const from = parent ? parent.b.pv : [main.o[0] + main.sz[0] / 2, main.o[1], main.o[2] + main.sz[2] / 2];
      g.position.set(b.pv[0] - from[0], b.pv[1] - from[1], b.pv[2] - from[2]);
      (parent?.g ?? model).add(g);
    }
    const k = (HEAD_SCALE[head] ?? 1) / 16;
    // The pack's models face north; mirrored in z they face south.
    model.scale.set(k, k, -k);
    const [, facing] = name.split('@'), wall = WALL_TURN[facing];
    const object = new THREE.Group();
    object.add(model);
    if (wall === undefined) object.rotation.y = -e.turn * Math.PI / 128;
    else {
      object.rotation.y = -wall;
      // Against the wall behind it, half way up.
      model.position.set(0, 4 / 16, -(8 - main.sz[2] / 2) / 16 * (HEAD_SCALE[head] ?? 1));
    }
    return { object, release: () => {} };
  }

  function remove(id) {
    const d = drawn.get(id);
    if (!d) return false;
    drawn.delete(id);
    if (d.object) scene.remove(d.object);
    d.release?.();
    return true;
  }

  // Which heads of a sub-chunk have art right now.
  function tell(key) {
    const cells = [];
    for (const d of drawn.values()) if (d.key === key && d.kind === HEAD && d.object) cells.push(d.cell);
    art(key, cells);
  }

  function reset() {
    const keys = new Set([...drawn.values()].filter(d => d.kind === HEAD).map(d => d.key));
    for (const id of [...drawn.keys()]) remove(id);
    // The mesher draws the plain head again until the art is rebuilt.
    for (const key of keys) art(key, []);
    for (const g of geos.values()) g?.dispose();
    geos.clear();
    headMat?.dispose();
    headMat = null; pixels = null;
  }

  return {
    drawn,
    set(key, entries) {
      if (entries.size) held.set(key, entries);
      else held.delete(key);
      checkedAt = -Infinity;
    },
    clear() { held.clear(); reset(); },
    // Keeps what is near enough to the eye built and drops the rest. A change
    // to a block or its data is picked up here, a few times a second.
    frame(eye, now) {
      if (now - checkedAt < RECHECK_MS) return;
      checkedAt = now;
      const sheet = deps.sheet();
      if (sheet?.key !== sheetKey) { reset(); sheetKey = sheet?.key; }
      const near = { [SIGN]: [], [BANNER]: [], [HEAD]: [] };
      for (const [key, entries] of held) {
        const [cx, cy, cz] = key.split(',').map(Number);
        for (const [cell, e] of entries) {
          // The mesher draws beds itself.
          if (e.kind === BED) continue;
          const x = cx * 16 + (cell & 15), y = cy * 16 + (cell >> 8), z = cz * 16 + ((cell >> 4) & 15);
          const d = (x + .5 - eye.x) ** 2 + (y + .5 - eye.y) ** 2 + (z + .5 - eye.z) ** 2;
          if (d <= RANGE[e.kind] ** 2) near[e.kind].push({ key, cell, e, x, y, z, d });
        }
      }
      const want = new Map();
      for (const kind of [SIGN, BANNER, HEAD]) {
        near[kind].sort((a, b) => a.d - b.d);
        for (const c of near[kind].slice(0, LIMIT[kind])) {
          const name = blockName(c.key, c.cell);
          if (name) want.set(c.key + '|' + c.cell, { ...c, name, sig: name + '|' + c.e.sig });
        }
      }
      const changed = new Set();
      for (const [id, d] of drawn) {
        if (want.get(id)?.sig === d.sig) continue;
        if (d.kind === HEAD) changed.add(d.key);
        remove(id);
      }
      const until = performance.now() + BUILD_MS;
      for (const [id, c] of want) {
        if (drawn.has(id)) continue;
        // Heads come from the sheet, and so do banners.
        if (c.e.kind !== SIGN && !sheet) continue;
        if (performance.now() > until) { checkedAt = -Infinity; break; }
        const { kind } = c.e;
        const at = kind !== HEAD && facePlacement(c.name);
        let built = null;
        try {
          if (kind === HEAD) built = buildHead(c.e, c.name, sheet);
          else if (at && kind === SIGN && c.name.includes('sign')) built = buildSign(c.e, at);
          else if (at && kind === BANNER && c.name.includes('banner')) built = buildBanner(c.e, at, sheet);
        } catch (err) {
          console.warn('block entity not drawn', err);
        }
        if (built) {
          built.object.position.set(c.x + .5, c.y, c.z + .5);
          scene.add(built.object);
          if (kind === HEAD) changed.add(c.key);
        }
        // Kept even when nothing was built, so it is not tried every time.
        drawn.set(id, { sig: c.sig, key: c.key, cell: c.cell, kind, object: built?.object, release: built?.release });
      }
      for (const key of changed) tell(key);
    },
  };
}
