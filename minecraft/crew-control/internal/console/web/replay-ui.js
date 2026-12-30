import { h } from './kit/dom.js';
// The replay view: scrub a past window of unit positions on the lab map, with
// the events of that window listed beside it. Where units stood is
// operator-only, so signed out this paints a sign-in state and never asks for
// a position. replay.js holds the logic; this file paints.
import { themeColor, isLight } from './kit/theme.js';
import { stateView } from './kit/states.js';
import { withWorld } from './world.js';
import { gateView } from './world-ui.js';
import {
  SPEEDS, WINDOWS, windowOf, buildTracks, phaseMarks, phaseAt, frameAt, trailOf, advance, boundsOf, fit, eventsUpTo, withMs, positionsQuery, eventsQuery,
  fetchAll, summary, clock, recordedTimes, snapTime, MAX_POSITION_PAGES, MAX_EVENT_PAGES, TRAIL_MS,
} from './replay.js';


const DOT = 5;
// Laid over the map's own background, so a dark theme stays dark and night
// only deepens it. Dawn and dusk are told apart by hue, and the clock names
// the phase for anyone who cannot see the difference.
const PHASE_TINT = {
  dawn: 'rgba(255,176,96,0.14)',
  day: 'rgba(140,200,255,0.10)',
  dusk: 'rgba(214,104,150,0.16)',
  night: 'rgba(40,52,170,0.28)',
};

function action(text, run) {
  const b = h('button', { type: 'button', textContent: text });
  b.addEventListener('click', run);
  return b;
}

// host: { statuses, order(), operator(), api(method, path, body, extra) }
export function initReplay(host) {
  const root = h('section', { className: 'rp' });
  root.setAttribute('aria-label', 'Replay');
  let mounted = false;
  let token = 0;
  let raf = 0;
  let lastFrame = 0;
  let sel = { window: '10m', unit: '' };
  let data = null;
  let steps = [];
  let places = [];
  let ui = null;
  let proj = null;
  let playing = false;
  let speed = 1;
  let time = 0;
  // Set while the position came from playback rather than the scrubber or keys.
  let played = false;
  // Where the scrubber was last put. Snapping must not paint behind it, or the
  // thumb jumps out from under the hand. Never later than the clock.
  let sought = 0;
  // What the last paint showed, which is also what a click on the map refers to.
  let onScreen = 0;
  let colors = new Map();

  const nameOf = id => (host.statuses.get(id) || {}).name || host.names?.of(id) || id;

  // Reduced motion snaps only what is shown: writing the sample back into the
  // clock would discard each frame's progress and playback would never move.
  // The end is shown as it is, or whatever follows the last sample stays hidden.
  const shownTime = () => (played && time < data.until && matchMedia('(prefers-reduced-motion: reduce)').matches ? Math.max(snapTime(steps, time), sought) : time);

  function showState(...kids) {
    stop();
    root.replaceChildren(h('div', { className: 'rp-state' }, ...kids));
    ui = null;
  }

  function paintAuth() {
    showState(stateView('signedOut', { what: 'replay' }));
  }

  async function load() {
    if (!mounted) return;
    if (!host.operator()) { paintAuth(); return; }
    // Coordinates of two worlds must never share a map, so nothing is asked.
    const gate = host.gate?.();
    if (gate) { token++; data = null; places = []; showState(gateView(gate, host.reloadWorlds)); return; }
    const world = host.world?.() || '';
    const my = ++token;
    const until = ui && ui.end.value ? new Date(ui.end.value).getTime() : Date.now();
    const since = until - windowOf(sel.window).ms;
    const current = () => mounted && my === token;
    if (!ui) showState(stateView('loading'));
    else ui.sum.textContent = 'Loading...';
    const [pos, evs, pl] = await Promise.all([
      fetchAll(host.api, cursor => withWorld(positionsQuery({ since, until, cursor, limit: 5000 }), world), 'samples', MAX_POSITION_PAGES, current),
      fetchAll(host.api, cursor => withWorld(eventsQuery({ since, until, cursor }), world), 'events', MAX_EVENT_PAGES, current),
      places.length ? Promise.resolve(null) : host.api('GET', withWorld('/v1/places', world), undefined, { cache: 'no-store' }),
      host.names?.load(),
    ]);
    if (!current() || pos.aborted || evs.aborted) return;
    if (pl && pl.ok && Array.isArray(pl.data)) places = pl.data;
    if (pos.status === 401 || evs.status === 401) { paintAuth(); return; }
    if (pos.error) {
      showState(stateView('error', { message: `Could not read the replay. ${pos.error}`, retry: () => load() }));
      return;
    }
    const tracks = buildTracks(pos.rows);
    steps = recordedTimes(tracks);
    const events = evs.rows.map(withMs);
    // An events failure leaves the map usable; the list says why it is empty.
    data = { tracks, events, marks: phaseMarks(events), since, until, truncated: pos.truncated || evs.truncated, eventsError: evs.error || '' };
    time = since;
    played = false;
    sought = 0;
    colors = new Map([...tracks.keys()].sort().map((id, i) => [id, i]));
    playing = false;
    build();
    paint();
  }

  function select(label, name, options, value, onChange) {
    const s = h('select', { name, 'aria-label': label });
    for (const [v, text] of options) s.append(h('option', { value: v, textContent: text }));
    s.value = value;
    s.addEventListener('change', onChange);
    return s;
  }

  function setUnit(id) {
    sel = { ...sel, unit: id };
    if (ui) ui.unitSel.value = id;
    paint();
  }

  // Controls and canvas are built once per load and updated in place, so a
  // frame never drops keyboard focus from the scrubber.
  function build() {
    const prevEnd = ui ? ui.end.value : '';
    const windowSel = select('Window', 'window', WINDOWS.map(w => [w.id, w.label]), sel.window, () => { sel = { ...sel, window: windowSel.value }; load(); });
    if (sel.unit && !data.tracks.has(sel.unit)) sel = { ...sel, unit: '' };
    const unitSel = select('Unit', 'unit', [['', 'Whole fleet'], ...[...data.tracks.keys()].sort().map(id => [id, nameOf(id)])], sel.unit, () => setUnit(unitSel.value));
    const end = h('input', { type: 'datetime-local', name: 'end', value: prevEnd, title: 'End of the window; empty means now' });
    end.setAttribute('aria-label', 'Window end');
    end.addEventListener('change', () => load());
    const reload = action('Reload', () => load());
    const canvas = h('canvas', { className: 'rp-map', width: 960, height: 640, tabIndex: 0 });
    canvas.setAttribute('role', 'img');
    canvas.addEventListener('click', onPick);
    const play = action('Play', () => toggle());
    play.className = 'rp-play';
    const speeds = SPEEDS.map(s => {
      const b = action(`${s}x`, () => { speed = s; paintControls(); });
      b.dataset.speed = String(s);
      return b;
    });
    const scrub = h('input', { type: 'range', className: 'rp-scrub', min: 0, max: data.until - data.since, step: 100, value: 0 });
    scrub.setAttribute('aria-label', 'Replay position');
    scrub.addEventListener('input', () => { time = sought = data.since + Number(scrub.value); played = playing; paint(); });
    ui = {
      windowSel, unitSel, end, play, speeds, scrub,
      title: h('h2', { textContent: 'Replay' }), sum: h('p', { className: 'rp-sum' }),
      clock: h('output', { className: 'rp-clock' }),
      canvas, warn: h('p', { className: 'rp-warn', role: 'status' }),
      events: h('ol', { className: 'rp-events', 'aria-label': 'Events at this moment' }),
      evHead: h('h3', { textContent: 'Events' }),
      // The map's dots as a list, for anyone who cannot read the canvas.
      where: h('ul', { className: 'rp-events', 'aria-label': 'Unit positions at this moment' }),
      whereHead: h('h3', { textContent: 'Positions' }),
    };
    ui.bar = h('div', { className: 'rp-bar' }, windowSel, end, reload, unitSel);
    ui.transport = h('div', { className: 'rp-transport', role: 'group', 'aria-label': 'Playback' }, play, ...speeds, ui.clock);
    const side = h('aside', { className: 'rp-side' }, ui.evHead, ui.events, ui.whereHead, ui.where);
    root.replaceChildren(ui.title, ui.sum, ui.bar, ui.warn,
      h('div', { className: 'rp-body' }, h('div', { className: 'rp-stage' }, canvas, ui.transport, scrub), side));
  }

  function paintControls() {
    ui.play.textContent = playing ? 'Pause' : 'Play';
    ui.play.setAttribute('aria-pressed', String(playing));
    for (const b of ui.speeds) b.setAttribute('aria-pressed', String(Number(b.dataset.speed) === speed));
  }

  function paint() {
    if (!ui || !data) return;
    ui.sum.textContent = summary(data.tracks, data.events, data.since, data.until);
    const notes = [];
    if (data.truncated) notes.push('This range is larger than the view reads; the end of it is missing. Pick a shorter window.');
    if (data.eventsError) notes.push(`Events could not be read: ${data.eventsError}`);
    ui.warn.textContent = notes.join(' ');
    const at = onScreen = shownTime();
    // The name beside the tint keeps the phase readable without the colour.
    const phase = phaseAt(data.marks, at);
    ui.clock.textContent = `${clock(at)} (${((at - data.since) / 1000).toFixed(0)}s of ${((data.until - data.since) / 1000).toFixed(0)}s)${phase ? ` · ${phase}` : ''}`;
    ui.scrub.value = String(at - data.since);
    ui.scrub.setAttribute('aria-valuetext', clock(at));
    paintControls();
    const shown = eventsUpTo(data.events, at, 14, sel.unit);
    ui.events.replaceChildren(...(shown.length
      ? shown.map(e => h('li', { className: `sev-${e.severity}` },
        h('time', { textContent: clock(e.ms) }), ' ', h('b', { textContent: nameOf(e.unit) }), ` ${e.kind}`,
        e.pos ? ` at ${Math.round(e.pos.x)}, ${Math.round(e.pos.z)}` : ''))
      : [h('li', { className: 'rp-none', textContent: data.eventsError ? 'Unavailable.' : 'No events yet at this moment.' })]));
    ui.where.replaceChildren(...frameAt(data.tracks, at).filter(p => !sel.unit || p.unit === sel.unit)
      .map(p => h('li', { textContent: `${nameOf(p.unit)}: x ${Math.round(p.x)}, z ${Math.round(p.z)}` })));
    ui.canvas.setAttribute('aria-label', `Replay map at ${clock(at)}${phase ? `, ${phase}` : ''}. ${summary(data.tracks, data.events, data.since, data.until)}`);
    draw();
  }

  function draw() {
    const { canvas } = ui;
    const ctx = canvas.getContext('2d');
    const w = canvas.width, h = canvas.height;
    const cs = getComputedStyle(root);
    const b = boundsOf(data.tracks, places.map(p => p.box).filter(Boolean));
    proj = fit(b, w, h);
    ctx.fillStyle = cs.getPropertyValue('--rp-bg').trim() || themeColor('--map-bg', '#0b100c');
    ctx.fillRect(0, 0, w, h);
    const at = onScreen;
    const phase = phaseAt(data.marks, at);
    if (phase) {
      ctx.fillStyle = PHASE_TINT[phase];
      ctx.fillRect(0, 0, w, h);
    }
    ctx.strokeStyle = themeColor('--line', 'rgba(200,212,200,0.18)');
    ctx.lineWidth = 1;
    ctx.font = '11px ui-monospace, monospace';
    ctx.fillStyle = themeColor('--muted', 'rgba(200,212,200,0.7)');
    for (let x = Math.ceil(b.minX / 64) * 64; x <= b.maxX; x += 64) {
      ctx.beginPath(); ctx.moveTo(proj.x(x), 0); ctx.lineTo(proj.x(x), h); ctx.stroke();
      ctx.fillText(`x ${x}`, proj.x(x) + 3, 12);
    }
    for (let z = Math.ceil(b.minZ / 64) * 64; z <= b.maxZ; z += 64) {
      ctx.beginPath(); ctx.moveTo(0, proj.y(z)); ctx.lineTo(w, proj.y(z)); ctx.stroke();
      ctx.fillText(`z ${z}`, 3, proj.y(z) - 3);
    }
    ctx.strokeStyle = themeColor('--muted', 'rgba(240,240,240,0.4)');
    for (const p of places) {
      if (!p.box) continue;
      const x = proj.x(p.box.min.x), y = proj.y(p.box.min.z);
      ctx.strokeRect(x, y, (p.box.max.x - p.box.min.x + 1) * proj.scale, (p.box.max.z - p.box.min.z + 1) * proj.scale);
      ctx.fillText(p.name || p.id, x + 3, y + 12);
    }
    const hues = Math.max(1, colors.size);
    const color = id => `hsl(${Math.round(((colors.get(id) || 0) / hues) * 360)} 70% ${isLight() ? 32 : 62}%)`;
    for (const f of frameAt(data.tracks, at)) {
      const picked = sel.unit === f.unit;
      const dim = sel.unit && !picked;
      ctx.globalAlpha = dim ? 0.35 : 1;
      if (picked || !sel.unit) {
        const trail = trailOf(data.tracks.get(f.unit), at, picked ? TRAIL_MS * 3 : TRAIL_MS);
        ctx.strokeStyle = color(f.unit);
        ctx.lineWidth = picked ? 2 : 1;
        ctx.beginPath();
        trail.forEach((p, i) => (i ? ctx.lineTo(proj.x(p.x), proj.y(p.z)) : ctx.moveTo(proj.x(p.x), proj.y(p.z))));
        ctx.stroke();
      }
      ctx.fillStyle = color(f.unit);
      ctx.beginPath();
      ctx.arc(proj.x(f.x), proj.y(f.z), picked ? DOT + 2 : DOT, 0, Math.PI * 2);
      ctx.fill();
      ctx.fillStyle = themeColor('--text', 'rgba(230,238,230,0.95)');
      ctx.fillText(nameOf(f.unit), proj.x(f.x) + DOT + 3, proj.y(f.z) + 4);
    }
    ctx.globalAlpha = 1;
    ctx.lineWidth = 1;
  }

  function onPick(ev) {
    if (!proj || !data) return;
    const r = ui.canvas.getBoundingClientRect();
    const px = ((ev.clientX - r.left) / r.width) * ui.canvas.width;
    const py = ((ev.clientY - r.top) / r.height) * ui.canvas.height;
    let best = null, bestD = (DOT + 6) ** 2;
    for (const f of frameAt(data.tracks, onScreen)) {
      const d = (proj.x(f.x) - px) ** 2 + (proj.y(f.z) - py) ** 2;
      if (d < bestD) { best = f.unit; bestD = d; }
    }
    setUnit(best === sel.unit ? '' : (best || ''));
  }

  function tick(now) {
    if (!playing) return;
    const step = advance(time, now - lastFrame, speed, data.until);
    lastFrame = now;
    time = step.time;
    played = true;
    if (step.ended) playing = false;
    paint();
    if (playing) raf = requestAnimationFrame(tick);
  }

  function toggle() {
    if (!data) return;
    if (playing) { stop(); paint(); return; }
    // Play from the end restarts, as a media player does.
    if (time >= data.until) { time = data.since; sought = 0; }
    playing = true;
    lastFrame = performance.now();
    raf = requestAnimationFrame(tick);
    paintControls();
  }

  function stop() {
    playing = false;
    cancelAnimationFrame(raf);
  }

  // A full paint replaces the text and drops the operator's selection, so it is
  // kept for a change of shown time, as when the motion setting has changed.
  const onResize = () => {
    if (!ui || !data) return;
    if (shownTime() === onScreen) draw();
    else paint();
  };

  return {
    mount(into) {
      mounted = true;
      data = null;
      steps = [];
      into.append(root);
      showState(stateView('loading'));
      load();
      addEventListener('resize', onResize);
    },
    unmount() {
      if (!mounted) return;
      mounted = false;
      stop();
      removeEventListener('resize', onResize);
      root.remove();
      // Positions must not outlive the session or the view.
      data = null;
      places = [];
      ui = null;
      token++;
    },
    onOperator() {
      if (!mounted) return;
      token++;
      if (!host.operator()) { data = null; places = []; paintAuth(); } else { ui = null; load(); }
    },
    // Space plays and pauses; the arrows step five seconds. Returns true when
    // the key was used.
    key(ev) {
      if (!mounted || !data || !ui) return false;
      // A focused control already answers these keys itself.
      if (ev.target && /^(BUTTON|INPUT|SELECT|TEXTAREA|A)$/.test(ev.target.tagName)) return false;
      if (ev.key === ' ') { toggle(); return true; }
      if (ev.key === 'ArrowLeft' || ev.key === 'ArrowRight') {
        time = Math.min(data.until, Math.max(data.since, time + (ev.key === 'ArrowRight' ? 5000 : -5000)));
        played = playing;
        sought = time;
        paint();
        return true;
      }
      return false;
    },
  };
}
