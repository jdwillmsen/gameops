import { h } from '/static/kit/dom.js';
import { initOps } from '/static/ops.js';
import { initSquads } from '/static/squad.js';
import { closePanel as closeOpenPanel } from '/static/panels.js';
import { ringFrame } from '/static/frame-ring.js';
import { initAlerts } from '/static/alerts-ui.js';
import { initOverview } from '/static/overview-ui.js';
import { initDashboard } from '/static/dash-ui.js';
import { initHeat } from '/static/heat-ui.js';
import { initReplay } from '/static/replay-ui.js';
import { initDetail } from '/static/detail-ui.js';
import { initContainers } from '/static/containers-ui.js';
import { initJobGraph } from '/static/graph/jobs-ui.js';
import { initExplorer } from '/static/explorer-ui.js';
import { initLedgerGraph } from '/static/graph/ledger-ui.js';
import { initTimeline } from '/static/timeline-ui.js';
import { createUnitNames } from '/static/unit-names.js';
import { initDirector } from '/static/director-ui.js';
import { openStream } from '/static/kit/stream.js';
import { createKeys } from '/static/kit/keys.js';
import { confirmDialog } from '/static/kit/confirm.js';
import { appearanceOperator } from '/static/kit/theme.js';
import { initOffboard } from '/static/offboard-ui.js';
import { step } from '/static/fleet.js';
import { createLife, needsWorld, positionsGate, unitVisible, withWorld } from '/static/world.js';
import { initWorlds } from '/static/world-ui.js';
import { waitForLife } from '/static/wall-tile.js';
import { MODES, parse, format, tileSrc, badge, nextMode, gotoBody, playerBody, RETURN_HOME, taskBody, startPoint, splitWork, describeItem, isTyping, canCancel, GATHER_ITEMS, FARM_CROPS, BLUEPRINTS, ROTATIONS, PARALLEL_DEMO, stockBody, seenAgo, stepCount, jobCancellable, jobTitle, placeBody, renameBody, knownState } from '/static/state.js';

const statuses = new Map();
let order = [];
let state = parse(location.search, []);
let focusFrame = null;
// Whether the units of the world on screen have arrived yet; an empty world
// sends none, so their count cannot say.
let seeded = false;

const $ = id => document.getElementById(id);
const stage = $('stage');


function sync() {
  history.replaceState(null, '', '?' + format(state) + overview.query() + explorer.query());
}

function renderBar() {
  const units = $('units');
  // Past nine units the roster is the picker; the bar keeps a stepper.
  if (order.length > 9) {
    const cur = statuses.get(state.unit);
    const prev = h('button', { type: 'button', textContent: '<', title: 'Previous unit (k)' });
    const next = h('button', { type: 'button', textContent: '>', title: 'Next unit (j)' });
    prev.addEventListener('click', () => pickUnit(step(order, state.unit, -1)));
    next.addEventListener('click', () => pickUnit(step(order, state.unit, 1)));
    units.replaceChildren(prev, h('span', { className: 'cur-unit', textContent: cur ? `${order.indexOf(cur.id) + 1}. ${cur.name || cur.id}` : '' }), next);
  } else units.replaceChildren(...order.map((id, i) => {
    const s = statuses.get(id);
    const b = h('button', { type: 'button', title: i < 10 ? `Key ${(i + 1) % 10}` : 'Keys [ and ]' }, s.name || id, h('span', { className: 'badge ' + (s.stopped ? '' : !s.online ? 'offline' : s.dead ? 'dead' : ''), textContent: badge(s) }));
    b.setAttribute('aria-pressed', String(state.unit === id && state.view === 'focus'));
    b.addEventListener('click', () => pickUnit(id));
    return b;
  }));
  $('modes').replaceChildren(...MODES.map(m => {
    const b = h('button', { type: 'button', textContent: m[0].toUpperCase() + m.slice(1) });
    b.setAttribute('aria-pressed', String(state.mode === m));
    b.addEventListener('click', () => setMode(m));
    return b;
  }));
  $('wall-toggle').setAttribute('aria-pressed', String(state.view === 'wall'));
  $('fleet-toggle').setAttribute('aria-pressed', String(state.view === 'fleet'));
  $('dash-toggle').setAttribute('aria-pressed', String(state.view === 'dash'));
  $('detail-toggle').setAttribute('aria-pressed', String(state.view === 'detail'));
  $('jobgraph-toggle').setAttribute('aria-pressed', String(state.view === 'jobs'));
  $('explorer-toggle').setAttribute('aria-pressed', String(state.view === 'events'));
  $('ledger-toggle').setAttribute('aria-pressed', String(state.view === 'ledger'));
  $('timeline-toggle').setAttribute('aria-pressed', String(state.view === 'timeline'));
  $('heat-toggle').setAttribute('aria-pressed', String(state.view === 'heat'));
  $('replay-toggle').setAttribute('aria-pressed', String(state.view === 'replay'));
}

function renderStage() {
  worlds.paint();
  overview.unmount();
  dash.unmount();
  detail.unmount();
  jobGraph.unmount();
  explorer.unmount();
  ledgerGraph.unmount();
  timeline.unmount();
  heat.unmount();
  replay.unmount();
  // Frames are removed, not hidden, so a camera websocket closes as soon as
  // its tile leaves the screen.
  stage.replaceChildren();
  focusFrame = null;
  stage.className = state.view;
  if (state.view === 'jobs') {
    // The jobs view does not need a roster: it comes from the session and
    // the jobs stream, so it renders without a unit.
    jobGraph.mount(stage);
    return;
  }
  if (state.view === 'events') {
    // Like jobs, it needs no unit: it reads the history, or the public feed.
    explorer.mount(stage);
    return;
  }
  if (state.view === 'ledger') {
    ledgerGraph.mount(stage);
    return;
  }
  if (state.view === 'timeline') {
    timeline.mount(stage);
    return;
  }
  if (state.view === 'heat') {
    heat.mount(stage);
    return;
  }
  if (state.view === 'replay') {
    replay.mount(stage);
    return;
  }
  if (!state.unit) return;
  if (state.view === 'focus') {
    const frame = focusFrame = h('iframe', { src: tileSrc(state.unit, state.mode), title: state.unit });
    // A message posted before the page has registered its listener is lost,
    // so the mode is re-sent once it has loaded. The same-origin window also
    // gets the console's keys, which a focused tile would otherwise swallow.
    frame.addEventListener('load', () => {
      if (focusFrame !== frame) return;
      frame.contentWindow.postMessage({ type: 'crew-camera', mode: state.mode }, location.origin);
      frame.contentWindow.addEventListener('keydown', onKey);
      ringFrame(frame.contentWindow, frame, document.activeElement === frame);
    });
    stage.append(frame);
    return;
  }
  if (state.view === 'fleet') {
    overview.mount(stage);
    return;
  }
  if (state.view === 'dash') {
    dash.mount(stage);
    return;
  }
  if (state.view === 'detail') {
    // The operator question is answered by the page itself: signed-out
    // visitors see its sign-in state, not a console error.
    detail.mount(stage, state.unit);
    return;
  }
  ops.renderWall(stage);
}

// Set while the director moves the camera, so that is not read as the viewer
// taking over.
let directing = false;

function apply() {
  if (!directing) director.manual();
  if (state.view !== 'jobs' && state.view !== 'timeline') state.job = '';
  sync();
  renderBar();
  renderStage();
  renderPanel();
  ops.onState();
}

function pickUnit(id) {
  if (!statuses.has(id)) return;
  // Rebuilding the frame would re-attach a viewer and replay the whole world.
  if (state.unit === id && state.view === 'focus') return;
  state.unit = id;
  state.view = 'focus';
  apply();
}

function openDetail(id) {
  if (!id || !statuses.has(id)) return;
  state.unit = id;
  state.view = 'detail';
  apply();
}

function setMode(mode) {
  state.mode = mode;
  sync();
  renderBar();
  if (focusFrame && focusFrame.contentWindow) {
    focusFrame.contentWindow.postMessage({ type: 'crew-camera', mode }, location.origin);
  }
}

function toggleWall() {
  state.view = state.view === 'wall' ? 'focus' : 'wall';
  apply();
}

function toggleFleet() {
  state.view = state.view === 'fleet' ? 'focus' : 'fleet';
  apply();
}

function toggleDash() {
  state.view = state.view === 'dash' ? 'focus' : 'dash';
  apply();
}

function toggleDetail() {
  state.view = state.view === 'detail' ? 'focus' : 'detail';
  apply();
}

function setView(view) {
  state.view = view;
  apply();
}

function toggleExplorer() {
  state.view = state.view === 'events' ? (state.unit ? 'focus' : 'fleet') : 'events';
  apply();
}

function toggleLedger() {
  state.view = state.view === 'ledger' ? (state.unit ? 'focus' : 'fleet') : 'ledger';
  apply();
}

function toggleTimeline() {
  state.view = state.view === 'timeline' ? (state.unit ? 'focus' : 'fleet') : 'timeline';
  apply();
}

function toggleHeat() {
  state.view = state.view === 'heat' ? (state.unit ? 'focus' : 'fleet') : 'heat';
  apply();
}

function toggleReplay() {
  state.view = state.view === 'replay' ? (state.unit ? 'focus' : 'fleet') : 'replay';
  apply();
}

function toggleJobs() {
  state.view = state.view === 'jobs' ? (state.unit ? 'focus' : 'fleet') : 'jobs';
  apply();
}

$('wall-toggle').addEventListener('click', toggleWall);
$('fleet-toggle').addEventListener('click', toggleFleet);
$('dash-toggle').addEventListener('click', toggleDash);
$('detail-toggle').addEventListener('click', toggleDetail);
$('jobgraph-toggle').addEventListener('click', toggleJobs);
$('explorer-toggle').addEventListener('click', toggleExplorer);
$('ledger-toggle').addEventListener('click', toggleLedger);
$('timeline-toggle').addEventListener('click', toggleTimeline);
$('heat-toggle').addEventListener('click', toggleHeat);
$('replay-toggle').addEventListener('click', toggleReplay);

// The graph views keep Esc for their own layers, but only when the ops shell
// has no overlay open; ops still answers the overlay first.
const viewEscapes = createKeys();
for (const [view, ui] of [['jobs', () => jobGraph], ['ledger', () => ledgerGraph], ['timeline', () => timeline]]) {
  viewEscapes.escape(ev => state.view === view && !document.getElementById('overlay') && ui().key(ev));
}

function onKey(ev) {
  if ((ev.ctrlKey || ev.metaKey) && ev.key.toLowerCase() === 'k') { ops.key(ev); return; }
  // The roster a phone has open is over everything a dialog is not.
  if (ev.key === 'Escape' && !ev.ctrlKey && !ev.metaKey && !ev.altKey && !document.getElementById('overlay') && ops.dismiss()) return;
  if (ev.key === 'Escape' && !ev.ctrlKey && !ev.metaKey && !ev.altKey && closePanel(ev, true)) return;
  if (isTyping(ev.target)) return;
  if (ev.ctrlKey || ev.metaKey || ev.altKey) return;
  if (overview.key(ev) || dash.key(ev) || replay.key(ev)) return;
  // The keys for the jobs, squad and alert panels.
  if (['J', 'S', 'A'].includes(ev.key)) ops.putAway();
  // 1-9 and 0 reach the first ten units; [ and ] step through all of them.
  if (/^[0-9]$/.test(ev.key)) pickUnit(order[(Number(ev.key) + 9) % 10]);
  else if (ev.key === '[' || ev.key === ']') {
    const at = order.indexOf(state.unit);
    pickUnit(order[(at + (ev.key === ']' ? 1 : order.length - 1)) % order.length]);
  }
  else if (ev.key === 'c') setMode(nextMode(state.mode));
  else if (ev.key === 'w') toggleWall();
  else if (ev.key === 'o') toggleFleet();
  else if (ev.key === 'b') toggleDash();
  else if (ev.key === 'd') toggleDetail();
  else if (ev.key === 'g') toggleJobs();
  else if (ev.key === 'x') toggleExplorer();
  else if (ev.key === 'l') toggleLedger();
  else if (ev.key === 't') toggleTimeline();
  else if (ev.key === 'h') toggleHeat();
  else if (ev.key === 'y') toggleReplay();
  // Shift+J, because plain j and k step through units.
  else if (ev.key === 'J' && operator) {
    if (jobsOpen) closePanel(ev, false, 'jobs');
    else setJobsOpen(true);
  }
  else if (ev.key === 'S') {
    if (squadOpen) closePanel(ev, false, 'squads');
    else setSquadOpen(true);
  }
  else if (ev.key === 'A') alertsUI.toggle();
  else if (ev.key === 'D') director.toggle();
  else if (ev.key === 'Escape' && viewEscapes.handle(ev)) return;
  else if (ev.key === 'Escape' && closePanel(ev)) return;
  else ops.key(ev);
}
addEventListener('keydown', onKey);

function keepVisibleUnits() {
  if (worlds.status() !== 'ready') return;
  const list = worlds.list();
  for (const [id, s] of statuses) if (!unitVisible(s, list)) statuses.delete(id);
  order = order.filter(id => statuses.has(id));
}

function onUnits(list) {
  const first = !seeded;
  seeded = true;
  order = list.map(s => s.id);
  statuses.clear();
  for (const s of list) statuses.set(s.id, s);
  keepVisibleUnits();
  overview.onUnits();
  dash.onUnits(list);
  if (first) {
    state = parse(location.search, order);
    apply();
    loadLife();
    return;
  }
  if (!statuses.has(state.unit)) state = { ...parse('', order), mode: state.mode, view: state.view, job: state.job, world: state.world };
  renderBar();
  renderPanel();
  ops.onUnits();
  squads.onUnits();
}

let source = null;

function connect() {
  source = openStream(() => withWorld('/v1/units/stream', state.world), {
    units(ev) {
      $('link').textContent = '';
      onUnits(JSON.parse(ev.data));
    },
    events(ev) {
      const list = JSON.parse(ev.data) || [];
      director.onEvents(list, false);
      ops.onEvents(list, false);
      overview.onEvents(list, false);
      explorer.onEvents(list, false);
      dash.onEvents(list);
    },
    log(ev) {
      const e = JSON.parse(ev.data);
      director.onEvents([e], true);
      ops.onEvents([e], true);
      overview.onEvents([e], true);
      explorer.onEvents([e], true);
      dash.onEvents([e]);
    },
    positions(ev) {
      const list = JSON.parse(ev.data) || [];
      ops.onPositions(list);
      overview.onPositions(list);
    },
    work(ev) {
      const w = JSON.parse(ev.data);
      work.set(w.unit, w.items || []);
      if (w.unit === state.unit) renderWork();
    },
    jobs(ev) {
      jobs = JSON.parse(ev.data).jobs || [];
      renderJobs();
      jobGraph.onJobs();
      timeline.onJobs();
    },
  }, {
    min: 2000,
    max: 30000,
    onError() {
      $('link').textContent = 'status offline';
      if (operator) checkSession();
    },
  });
}

// A stream is signed in or not for its whole life, so a change of session
// needs a new one.
function reconnect() {
  if (source) source.close();
  connect();
}

// ---- worlds and lifecycle ----

const life = createLife((method, path) => api(method, path));

// The server does the filtering, so a change of world drops everything held
// and reads it again.
function setWorld(world) {
  if ((state.world || '') === world) return;
  state.world = world || undefined;
  statuses.clear();
  order = [];
  seeded = false;
  state.unit = '';
  state.job = '';
  jobs = [];
  work.clear();
  places = [];
  life.clear();
  armLifeWait();
  ops.onWorld();
  overview.onWorld();
  explorer.onWorld();
  dash.onWorld();
  sync();
  renderJobs();
  renderStage();
  renderPanel();
  reconnect();
  if (jobsOpen) loadPlaces(true);
}

let lifeWaited = false;
let stopLifeWait = () => {};

function armLifeWait() {
  stopLifeWait();
  lifeWaited = false;
  stopLifeWait = waitForLife(() => life.settled() || lifeWaited, () => {
    lifeWaited = true;
    ops.onLife();
  });
}

async function loadLife() {
  const read = await life.load(state.world || '');
  // Even a failed answer lets the wall stop waiting to open its cameras.
  ops.onLife();
  if (!read) return;
  overview.onLife();
  timeline.onLife();
}

setInterval(() => { if (document.visibilityState === 'visible') loadLife(); }, 5000);
setInterval(() => { if (document.visibilityState === 'visible') worlds.load(); }, 60000);

// ---- operator session and command panel ----

const work = new Map();
let operator = null;
let authAvailable = true;
let panel = null;
let panelUnit = '';
let jobs = [];
let places = [];
let jobsOpen = false;
let squadOpen = false;
let jobsUI = null;
let tab = 'jobs';
const expanded = new Set();

async function api(method, path, body, extra = {}) {
  const init = { method, headers: {}, ...extra };
  if (method === 'POST') {
    init.headers = { 'Content-Type': 'application/json', 'X-Crew-Request': '1' };
    init.body = JSON.stringify(body ?? {});
  }
  let res;
  try {
    res = await fetch(path, init);
  } catch {
    return { ok: false, status: 0, data: { error: 'could not reach the server' } };
  }
  let data = null;
  try { data = await res.json(); } catch { /* an error page has no JSON */ }
  return { ok: res.ok, status: res.status, data };
}

function setOperator(op) {
  const changed = (operator && operator.id) !== (op && op.id);
  operator = op;
  // Before any view reads under the new session.
  if (changed) worlds.stale();
  appearanceOperator(op ? op.id : null);
  if (!op) {
    work.clear();
    // The next sign-in builds a fresh panel instead of reusing one whose
    // lists and message belong to the previous session.
    if (panel) panel.drain.stop();
    panel = null;
    panelUnit = '';
    $('panel').replaceChildren();
    jobs = [];
    places = [];
    jobsUI = null;
    jobsOpen = false;
    state.job = '';
  }
  // What was read under one session may name units the next one may not see.
  if (changed) {
    life.clear();
    armLifeWait();
  }
  renderSession();
  renderPanel();
  ops.onOperator();
  overview.onOperator();
  detail.onOperator(op);
  heat.onOperator();
  replay.onOperator();
  jobGraph.onOperator();
  alertsUI.onSession();
  explorer.onOperator();
  ledgerGraph.onOperator();
  timeline.onOperator();
  renderJobs();
  if (changed) {
    reconnect();
    worlds.load();
    loadLife();
  }
}

function renderSession() {
  const box = $('session');
  if (operator) {
    const out = h('button', { type: 'button', textContent: 'Sign out' });
    const fail = h('span', { className: 'session-error', role: 'alert' });
    out.addEventListener('click', async () => {
      fail.textContent = '';
      const r = await api('POST', '/auth/logout');
      // A refused sign-out leaves the session alive, so the panel must stay.
      if (!r.ok) {
        fail.textContent = 'Sign out failed.';
        return;
      }
      setOperator(null);
    });
    box.replaceChildren(h('span', { className: 'who', textContent: operator.name || operator.id }),
      h('a', { href: '/signin', textContent: 'Passkeys', title: 'Invite a device or person, or remove a passkey' }), out, fail);
  } else if (authAvailable) {
    box.replaceChildren(
      h('span', { className: 'who view-only', textContent: 'View only', title: 'Commands need a signed-in operator' }),
      h('a', { href: '/signin', textContent: 'Sign in' }));
  } else {
    box.replaceChildren();
  }
}

// Only a definite answer changes the session: an unreachable server says
// nothing about whether the cookie is still good.
async function checkSession() {
  const r = await api('GET', '/auth/me');
  authAvailable = r.status !== 404;
  if (r.ok && r.data && r.data.operator) setOperator(r.data.operator);
  else if (r.status === 401) setOperator(null);
  else {
    renderSession();
    renderPanel();
  }
}

// For a feed that dropped: unlike checkSession it leaves a session that is
// still good alone, because setOperator would reload the feed and, while the
// server refuses it, loop.
async function signOutIfOver() {
  const r = await api('GET', '/auth/me');
  if (r.status === 401) setOperator(null);
}

// A session can lapse or be revoked while the page sits open, and the stream
// just stops sending work without saying why.
document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'visible' && operator) checkSession();
});
setInterval(() => { if (operator) checkSession(); }, 5 * 60 * 1000);

function numberField(label, value) {
  const input = h('input', { type: 'number', step: '1', value: value ?? '' });
  input.setAttribute('aria-label', label);
  return input;
}

function pointFields(title) {
  const x = numberField(title + ' x'), y = numberField(title + ' y'), z = numberField(title + ' z');
  const row = h('div', { className: 'point' }, h('span', { textContent: title }), x, y, z);
  return {
    row,
    read: () => ({ x: x.value, y: y.value, z: z.value }),
    set(p) { x.value = p.x; y.value = p.y; z.value = p.z; },
  };
}

function buildPanel() {
  const msg = h('p', { id: 'panel-msg', role: 'status' });
  const say = text => { msg.textContent = text; };

  const act = async (button, run) => {
    button.disabled = true;
    say('');
    try { await run(); } finally { button.disabled = false; }
  };

  // Every command answers the same way, so one place reports it.
  const send = async (path, body, done) => {
    const r = await api('POST', path, body);
    if (r.status === 401) {
      say('You were signed out.');
      setOperator(null);
      return;
    }
    if (!r.ok) {
      say((r.data && r.data.error) || `Failed (${r.status}).`);
      return;
    }
    say(done(r.data || {}));
  };

  const unitPath = suffix => `/v1/work/${encodeURIComponent(state.unit)}${suffix}`;

  const stop = h('button', { type: 'button', id: 'stop', className: 'danger', textContent: 'Stop' });
  stop.addEventListener('click', () => act(stop, () => send(unitPath('/stop'), {}, d =>
    d.cancelled ? `Stopped, cancelled ${d.cancelled} open.` : 'Stop sent.')));

  const go = pointFields('Go to');
  const goForm = h('form', { id: 'goto-form', noValidate: true }, go.row, h('button', { type: 'submit', textContent: 'Go' }));
  const here = h('button', { type: 'button', textContent: 'Here', title: 'Fill in the unit\'s current position' });
  here.addEventListener('click', () => prefill());
  goForm.append(here);
  goForm.addEventListener('submit', ev => {
    ev.preventDefault();
    const b = gotoBody(go.read());
    if (b.error) { say(b.error); return; }
    act(goForm.querySelector('[type=submit]'), () => send(unitPath('/goto'), b.body, () => 'Go to queued.'));
  });

  const player = h('input', { type: 'text', autocomplete: 'off', spellcheck: false, 'aria-label': 'Player name' });
  const come = h('button', { type: 'submit', textContent: 'Come', title: 'Walk to this player, who must be in the unit\'s view' });
  const follow = h('button', { type: 'button', textContent: 'Follow', title: 'Keep beside this player for two minutes' });
  const home = h('button', { type: 'button', id: 'return-home', textContent: 'Return home', title: 'Walk to the unit\'s own home' });
  const toPlayer = (button, template, done) => {
    const b = playerBody(template, player.value);
    if (b.error) { say(b.error); return; }
    act(button, () => send(unitPath('/tasks'), b.body, () => done));
  };
  const playerForm = h('form', { id: 'player-form', noValidate: true },
    h('div', { className: 'point' }, h('span', { textContent: 'Player' }), player, come, follow));
  playerForm.addEventListener('submit', ev => { ev.preventDefault(); toPlayer(come, 'come', 'Come queued.'); });
  follow.addEventListener('click', () => toPlayer(follow, 'follow', 'Follow queued.'));
  home.addEventListener('click', () => act(home, () => send(unitPath('/tasks'), RETURN_HOME, () => 'Return home queued.')));

  const kind = h('select', { id: 'template' },
    ...[['gather:cobblestone', 'Gather cobblestone'], ['gather:oak_log', 'Chop oak_log'], ['haul:cobblestone', 'Haul cobblestone'], ['haul:oak_log', 'Haul oak_log'], ['farm', 'Farm a plot'], ['farm:till', 'Till and plant a plot'], ['build', 'Build a blueprint']]
      .map(([value, textContent]) => h('option', { value, textContent })));
  kind.setAttribute('aria-label', 'Template');
  const qty = h('input', { type: 'number', step: '1', min: '1', max: '256', value: '8' });
  qty.setAttribute('aria-label', 'Quantity');
  const from = pointFields('From chest');
  const chest = pointFields('Chest');
  const plotMin = pointFields('Plot from');
  const plotMax = pointFields('Plot to');
  const crop = h('select', {}, h('option', { value: '', textContent: 'leave bare' }), ...FARM_CROPS.map(c => h('option', { value: c, textContent: `sow ${c}` })));
  const blueprint = h('select', {}, ...BLUEPRINTS.map(([value, textContent]) => h('option', { value, textContent })));
  const rotation = h('select', {}, ...ROTATIONS.map(r => h('option', { value: r, textContent: `${r} degrees` })));
  const corner = pointFields('Build at');
  const buildRows = [h('label', {}, 'Blueprint ', blueprint), corner.row, h('label', {}, 'Rotation ', rotation)];
  const buildNote = h('p', { textContent: 'Needs a builder unit. Build at is the lowest corner. The chest holds its materials; leave it blank for a unit in creative mode.' });
  const qtyRow = h('label', {}, 'Qty ', qty);
  const cropRow = h('label', {}, 'Empty farmland ', crop);
  const syncKind = () => {
    const hauling = kind.value.startsWith('haul');
    const farming = kind.value.startsWith('farm');
    const building = kind.value === 'build';
    from.row.hidden = !hauling;
    qtyRow.hidden = farming || building;
    for (const row of [plotMin.row, plotMax.row, cropRow]) row.hidden = !farming;
    for (const row of [...buildRows, buildNote]) row.hidden = !building;
    chest.row.firstChild.textContent = hauling ? 'To chest' : 'Chest';
    const tilling = kind.value === 'farm:till';
    cropRow.firstChild.textContent = tilling ? 'Crop ' : 'Empty farmland ';
    crop.options[0].textContent = tilling ? 'choose a crop' : 'leave bare';
  };
  kind.addEventListener('change', syncKind);
  syncKind();
  const queue = h('form', { id: 'queue-form', noValidate: true }, kind, qtyRow, from.row, plotMin.row, plotMax.row, cropRow, ...buildRows, chest.row, buildNote,
    h('button', { type: 'submit', textContent: 'Queue' }));
  queue.addEventListener('submit', ev => {
    ev.preventDefault();
    const [template, item] = kind.value.split(':');
    const b = taskBody({ template, item, qty: qty.value, chest: chest.read(), from: from.read(), crop: crop.value, till: item === 'till', min: plotMin.read(), max: plotMax.read(), blueprint: blueprint.value, at: corner.read(), rotation: rotation.value });
    if (b.error) { say(b.error); return; }
    act(queue.querySelector('[type=submit]'), () => send(unitPath('/tasks'), b.body, () => 'Queued.'));
  });

  const openList = h('ul', { id: 'open-items' });
  const historyList = h('ul', { id: 'history-items' });

  const cancel = (button, id) => act(button, () => send(unitPath(`/items/${encodeURIComponent(id)}/cancel`), {}, () => 'Cancelled.'));

  const title = h('h2', { id: 'panel-title' });
  const drain = initOffboard({
    api,
    unit: () => panelUnit,
    visible: () => !$('panel').hidden && document.visibilityState === 'visible',
    say,
  });

  return {
    root: [
      title,
      stop, goForm, playerForm, home, queue, msg, drain.root,
      h('h3', { textContent: 'Queue' }), openList,
      h('h3', { textContent: 'History' }), historyList,
    ],
    title,
    go, openList, historyList, cancel, drain,
  };
}

async function prefill() {
  const unit = state.unit;
  const r = await api('GET', `/units/${encodeURIComponent(unit)}/v1/state`);
  if (!r.ok || unit !== state.unit || !panel) return;
  const p = startPoint(r.data);
  if (p) panel.go.set(p);
}

function renderPanel() {
  const aside = $('panel');
  const show = !!operator && state.view === 'focus' && !!state.unit && statuses.has(state.unit);
  aside.hidden = !show;
  if (!show) return;
  if (!panel) {
    panel = buildPanel();
    aside.replaceChildren(...panel.root);
  }
  panel.title.textContent = (statuses.get(state.unit).name || state.unit);
  if (panelUnit !== state.unit) {
    panelUnit = state.unit;
    prefill();
    panel.drain.clear();
    panel.drain.refresh();
  }
  renderWork();
}

function itemRow(it, withCancel) {
  const bits = [describeItem(it), it.state];
  if (it.state === 'running' && it.progress) bits.push(`${it.progress}`);
  if (it.reason) bits.push(it.reason);
  const li = h('li', { className: 'item ' + it.state }, h('span', { textContent: bits.join(' - ') }));
  if (withCancel && canCancel(it)) {
    const b = h('button', { type: 'button', textContent: 'Cancel' });
    b.addEventListener('click', () => panel.cancel(b, it.id));
    li.append(b);
  }
  return li;
}

function renderWork() {
  if (!panel || $('panel').hidden) return;
  const { open, history } = splitWork(work.get(state.unit) || []);
  panel.openList.replaceChildren(...(open.length ? open.map(i => itemRow(i, true)) : [h('li', { className: 'empty', textContent: 'nothing queued' })]));
  panel.historyList.replaceChildren(...(history.length ? history.map(i => itemRow(i, false)) : [h('li', { className: 'empty', textContent: 'no history' })]));
}

const worlds = initWorlds({
  api: (method, path) => api(method, path),
  world: () => state.world || '',
  pick: setWorld,
  // The list arrived or changed: views that depend on it are drawn again.
  changed: () => {
    keepVisibleUnits();
    ops.onUnits();
    if (['heat', 'replay', 'ledger', 'fleet'].includes(state.view)) renderStage();
    if (state.view === 'detail') detail.onWorlds();
  },
});

// What a view needs to ask the server for the right world.
const scope = {
  world: () => state.world || '',
  worlds: () => worlds.list(),
  mixed: () => needsWorld(worlds.list(), state.world),
  life: id => life.of(id),
  retired: () => life.retired(),
  lifeKnown: () => life.settled() || lifeWaited,
  gate: () => positionsGate(worlds.status(), worlds.list(), state.world),
  reloadWorlds: () => worlds.load(),
};

const ops = initOps({
  ...scope,
  statuses,
  order: () => order,
  state: () => state,
  operator: () => operator,
  api,
  focus: pickUnit,
  detail: openDetail,
  setMode,
  setView,
  director: () => director.toggle(),
  expired: () => setOperator(null),
});

const director = initDirector({
  statuses,
  order: () => order,
  state: () => state,
  follow(id) {
    directing = true;
    try { pickUnit(id); } finally { directing = false; }
  },
});

const squads = initSquads({ statuses, focus: pickUnit });

const alertsUI = initAlerts({ operator: () => operator, focus: pickUnit, api, setOperator: next => setOperator(next) });

const overview = initOverview({
  ...scope,
  statuses,
  order: () => order,
  state: () => state,
  operator: () => operator,
  focus: pickUnit,
  detail: openDetail,
  sync,
});

const dash = initDashboard();

const detail = initDetail({
  ...scope,
  statuses,
  state: () => state,
  operator: () => operator,
  api,
});

const unitNames = createUnitNames(api);

const explorer = initExplorer({
  ...scope,
  names: unitNames,
  statuses,
  order: () => order,
  state: () => state,
  operator: () => operator,
  api,
  sync,
  signOutIfOver,
  pickWorld: setWorld,
});

const timeline = initTimeline({
  ...scope,
  names: unitNames,
  order: () => order,
  jobs: () => jobs,
  operator: () => operator,
  state: () => state,
  sync,
  api,
  setOperator: next => setOperator(next),
});

const heat = initHeat({
  ...scope,
  statuses,
  order: () => order,
  operator: () => operator,
  api,
});

const replay = initReplay({
  ...scope,
  names: unitNames,
  statuses,
  order: () => order,
  operator: () => operator,
  api,
});

const jobGraph = initJobGraph({
  jobs: () => jobs,
  operator: () => operator,
  state: () => state,
  sync,
  api,
  // A sign-out mid-view has to flip the view's own state, not redo the
  // session logic here.
  setOperator: next => setOperator(next),
});

const ledgerGraph = initLedgerGraph({
  ...scope,
  operator: () => operator,
  api,
  setOperator: next => setOperator(next),
});

const containers = initContainers({ pickUnit: id => pickUnit(id) });

function setSquadOpen(open) {
  squadOpen = open;
  squads.setOpen(open);
}

$('squad-toggle').addEventListener('click', () => setSquadOpen(!squadOpen));

// An open overlay keeps Escape for itself.
function closePanel(ev, insideOnly, id) {
  if (document.getElementById('overlay')) return false;
  return closeOpenPanel(ev, [
    { id: 'jobs', el: $('jobs'), toggle: $('jobs-toggle'), close: () => setJobsOpen(false) },
    { id: 'squads', el: $('squad'), toggle: $('squad-toggle'), close: () => setSquadOpen(false) },
  ], document.activeElement, insideOnly, id);
}

// ---- jobs and places ----

function setJobsOpen(open) {
  jobsOpen = open;
  renderJobs();
  if (open) loadPlaces(true);
}

// A refresh rebuilds every row, so a timer-driven one waits while an operator
// is typing in the list; a refresh the operator asked for always runs.
async function loadPlaces(force = false) {
  if (!force && $('place-list') && $('place-list').contains(document.activeElement)) return;
  const r = await api('GET', withWorld('/v1/places', state.world));
  if (r.status === 401) { setOperator(null); return; }
  if (!r.ok) return;
  if (!force && $('place-list') && $('place-list').contains(document.activeElement)) return;
  places = r.data || [];
  renderPlaces();
  renderStockForm();
}

function buildJobs() {
  const msg = h('p', { id: 'jobs-msg', role: 'status' });
  const say = t => { msg.textContent = t; };
  // One path for every jobs/places write, so a refusal is worded the same way.
  const post = async (button, path, body, done) => {
    button.disabled = true;
    say('');
    try {
      const r = await api('POST', path, body);
      if (r.status === 401) { say('You were signed out.'); setOperator(null); return; }
      if (!r.ok) { say((r.data && r.data.error) || `Failed (${r.status}).`); return; }
      say(done);
      await loadPlaces(true);
    } finally { button.disabled = false; }
  };

  const tabs = h('nav', { id: 'jobs-tabs' });
  for (const [id, label] of [['jobs', 'Jobs'], ['places', 'Places'], ['containers', 'Chests']]) {
    const b = h('button', { type: 'button', textContent: label, id: `tab-${id}` });
    b.addEventListener('click', () => { tab = id; say(''); renderJobs(); loadPlaces(true); });
    tabs.append(b);
  }

  const demo = h('button', { type: 'button', id: 'start-demo', textContent: 'Parallel demo' });
  demo.addEventListener('click', () => post(demo, '/v1/jobs', PARALLEL_DEMO, 'Started.'));

  const placeSel = h('select', { id: 'stock-place' });
  placeSel.setAttribute('aria-label', 'Chest');
  const rows = h('div', { id: 'stock-rows' });
  const addRow = () => {
    const item = h('select', {}, ...GATHER_ITEMS.map(v => h('option', { value: v, textContent: v })));
    item.setAttribute('aria-label', 'Item');
    const qty = h('input', { type: 'number', step: '1', min: '1', max: '256', value: '32' });
    qty.setAttribute('aria-label', 'Quantity');
    const gone = h('button', { type: 'button', textContent: 'x', title: 'Remove' });
    const row = h('div', { className: 'stock-row' }, item, qty, gone);
    gone.addEventListener('click', () => row.remove());
    rows.append(row);
  };
  addRow();
  const more = h('button', { type: 'button', textContent: '+ item' });
  more.addEventListener('click', addRow);
  const goal = h('form', { id: 'stock-form', noValidate: true }, h('h3', { textContent: 'Stock goal' }), placeSel, rows, more,
    h('button', { type: 'submit', textContent: 'Start stock goal' }));
  goal.addEventListener('submit', ev => {
    ev.preventDefault();
    const r = stockBody(placeSel.value, [...rows.children].map(row => ({ item: row.children[0].value, qty: row.children[1].value })));
    if (r.error) { say(r.error); return; }
    post(goal.querySelector('[type=submit]'), '/v1/jobs', r.body, 'Started.');
  });

  const list = h('ul', { id: 'job-list' });
  const jobsView = h('section', { id: 'jobs-view' }, demo, goal, h('h3', { textContent: 'Jobs' }), list);

  const placeList = h('ul', { id: 'place-list' });
  const id = h('input', { id: 'new-id', placeholder: 'id' });
  id.setAttribute('aria-label', 'Place id');
  const name = h('input', { id: 'new-name', placeholder: 'name' });
  name.setAttribute('aria-label', 'Place name');
  const kind = h('select', { id: 'new-kind' }, h('option', { value: 'chest', textContent: 'chest' }), h('option', { value: 'area', textContent: 'area' }));
  kind.setAttribute('aria-label', 'Kind');
  const min = pointFields('Position');
  const max = pointFields('To');
  const syncKind = () => {
    max.row.hidden = kind.value !== 'area';
    min.row.firstChild.textContent = kind.value === 'area' ? 'From' : 'Position';
  };
  kind.addEventListener('change', syncKind);
  syncKind();
  const create = h('form', { id: 'place-form', noValidate: true }, h('h3', { textContent: 'New place' }), id, name, kind, min.row, max.row,
    h('button', { type: 'submit', textContent: 'Save place' }));
  create.addEventListener('submit', ev => {
    ev.preventDefault();
    const r = placeBody({ id: id.value, name: name.value, kind: kind.value, min: min.read(), max: max.read() });
    if (r.error) { say(r.error); return; }
    post(create.querySelector('[type=submit]'), '/v1/places', r.body, 'Saved.');
  });
  const placesView = h('section', { id: 'places-view' }, placeList, create);

  const root = h('div', { id: 'jobs-root' }, h('h2', { textContent: 'Jobs' }), tabs, msg, jobsView, placesView, containers.root);
  return { root, tabs, jobsView, placesView, containersView: containers.root, list, placeList, placeSel, rows, post, say };
}

function jobRow(job) {
  const { done, total } = stepCount(job);
  const open = expanded.has(job.id);
  const head = [jobTitle(job), job.state, `${done}/${total}`];
  if (job.reason) head.push(job.reason);
  const toggle = h('button', { type: 'button', className: 'link', textContent: head.join(' - ') });
  toggle.setAttribute('aria-expanded', String(open));
  toggle.addEventListener('click', () => {
    if (expanded.has(job.id)) expanded.delete(job.id); else expanded.add(job.id);
    renderJobs();
  });
  const li = h('li', { className: 'job ' + knownState(job.state) }, toggle);
  if (jobCancellable(job)) {
    const b = h('button', { type: 'button', textContent: 'Cancel' });
    b.addEventListener('click', () => jobsUI.post(b, `/v1/jobs/${encodeURIComponent(job.id)}/cancel`, {}, 'Cancelled.'));
    li.append(b);
  }
  const graph = h('button', { type: 'button', textContent: 'Graph', title: 'Open in the job graph (g)' });
  graph.addEventListener('click', () => {
    state.view = 'jobs';
    state.job = job.id;
    apply();
  });
  li.append(graph);
  if (open) {
    li.append(h('ul', { className: 'steps' }, ...(job.steps || []).map(s =>
      h('li', { className: 'step ' + knownState(s.state), textContent: [s.key, s.unit, s.state, s.reason].filter(Boolean).join(' - ') }))));
  }
  return li;
}

function renderJobs() {
  const aside = $('jobs');
  const show = !!operator && jobsOpen;
  aside.hidden = !show;
  $('jobs-toggle').hidden = !operator;
  $('jobs-toggle').setAttribute('aria-pressed', String(show));
  if (!show) return;
  if (!jobsUI) {
    jobsUI = buildJobs();
    aside.replaceChildren(jobsUI.root);
    renderStockForm();
  }
  jobsUI.jobsView.hidden = tab !== 'jobs';
  jobsUI.placesView.hidden = tab !== 'places';
  jobsUI.containersView.hidden = tab !== 'containers';
  for (const b of jobsUI.tabs.children) b.setAttribute('aria-pressed', String(b.id === `tab-${tab}`));
  jobsUI.list.replaceChildren(...(jobs.length ? jobs.map(jobRow) : [h('li', { className: 'empty', textContent: 'no jobs' })]));
}

function renderStockForm() {
  if (!jobsUI) return;
  const sel = jobsUI.placeSel;
  const keep = sel.value;
  sel.replaceChildren(...places.filter(p => p.kind === 'chest').map(p => h('option', { value: p.id, textContent: p.name || p.id })));
  if ([...sel.options].some(o => o.value === keep)) sel.value = keep;
}

function placeRow(p) {
  const head = h('div', { className: 'place-head' }, h('strong', { textContent: p.name || p.id }),
    h('span', { className: 'badge', textContent: `${p.kind}${p.seeded ? ' - config' : ''}` }));
  const li = h('li', { className: 'place' }, head);
  if (p.stock && p.stock.length) {
    li.append(h('ul', { className: 'stock' }, ...p.stock.map(s =>
      h('li', { textContent: `${s.item} x${s.count} - ${seenAgo(s.seen_at)}` }))));
  } else {
    li.append(h('div', { className: 'empty', textContent: 'no stock seen' }));
  }
  if (!p.seeded) {
    const name = h('input', { value: p.name || '' });
    name.setAttribute('aria-label', `Rename ${p.id}`);
    const save = h('button', { type: 'button', textContent: 'Rename' });
    save.addEventListener('click', () => {
      if (!name.value.trim()) { jobsUI.say('name is required'); return; }
      jobsUI.post(save, '/v1/places', renameBody(p, name.value), 'Renamed.');
    });
    const del = h('button', { type: 'button', className: 'danger', textContent: 'Delete' });
    del.addEventListener('click', async () => {
      if (!await confirmDialog({ label: 'Delete place', message: `Delete ${p.name || p.id}?`, confirmLabel: 'Delete' })) return;
      jobsUI.post(del, '/v1/places/delete', { id: p.id }, 'Deleted.');
    });
    li.append(h('div', { className: 'point' }, name, save, del));
  }
  return li;
}

function renderPlaces() {
  if (!jobsUI) return;
  containers.paint(places);
  jobsUI.placeList.replaceChildren(...(places.length ? places.map(placeRow) : [h('li', { className: 'empty', textContent: 'no places' })]));
}

setInterval(() => { if (operator && jobsOpen && (tab === 'places' || tab === 'containers') && document.visibilityState === 'visible') loadPlaces(); }, 10000);

$('jobs-toggle').addEventListener('click', () => setJobsOpen(!jobsOpen));

// The stream does not wait for the session check; the check reconnects it if
// it finds an operator.
armLifeWait();
connect();
worlds.load();
checkSession();
