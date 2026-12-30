import { PICK, outOfService, lifeWord, reasonWord } from './world.js';
import { lifeChip } from './world-ui.js';
import { h } from '/static/kit/dom.js';
// The ops-console shell around the camera: roster, wall, event feed, radar,
// palette, toasts and status bar. console.js owns the stream, the session and
// the focused camera; this file owns everything that scales with the fleet.
import { MODES, wallSrc, badge, nextMode } from '/static/state.js';
import {
  alertsOf, worst, stateWords, counts, taskLine, effectChips, worldChips, underAttack, sortUnits, step, nextAlerted, gridFor, pageOf, ALL, budgetLabel, budgetsFor,
  mergeEvents, filterEvents, isToast, ago, project, nearest, rankItems, KEYS,
} from '/static/fleet.js';
import { themeColor } from '/static/kit/theme.js';
import { createFeedView, perFrame, timeText } from '/static/feedview.js';
import { statusRole } from '/static/squad.js';
import { openBulk } from '/static/bulk-ui.js';
import { createGovernor, nextShedStep } from '/static/governor.js';
import { WALL_QUALITY_CHOICES, wallQualityLabel } from '/static/quality.js';
import { openDialog } from '/static/kit/dialog.js';
import { confirmDialog } from '/static/kit/confirm.js';
import { createToasts } from '/static/kit/toast.js';
import { sortCell, markSort } from '/static/kit/table.js';

const $ = id => document.getElementById(id);


const roleSuffix = s => (statusRole(s) ? ` (${statusRole(s)})` : '');
const roleChip = s => (statusRole(s) ? [' ', h('span', { className: 'role ' + s.role, textContent: statusRole(s) })] : []);

const PREFS = 'crew-console-prefs';
function loadPrefs() {
  const d = { side: true, dock: true, budget: 6, quality: 'auto', sort: 'unit', desc: false, level: 'all' };
  try {
    const p = { ...d, ...JSON.parse(localStorage.getItem(PREFS) || '{}') };
    // A pref saved by an older build must not pin a level the camera does not
    // know; Auto is the safe answer.
    if (!WALL_QUALITY_CHOICES.includes(p.quality)) p.quality = d.quality;
    return p;
  } catch { return d; }
}

// host: { statuses, order(), state(), focus(id), detail(id), setMode(m), setView(v),
//         operator(), api(method, path, body) }
export function initOps(host) {
  const prefs = loadPrefs();
  const save = () => { try { localStorage.setItem(PREFS, JSON.stringify(prefs)); } catch { /* private mode */ } };

  let feed = [];
  let unread = 0;
  let positions = [];
  let wallPage = 0;
  // The budget and quality the frame-rate governor stepped down to; never
  // saved, so the viewer's own choice comes back on the next load.
  let eased = 0;
  let easedQuality = '';
  const budget = () => eased || prefs.budget;
  // Auto starts at high and the governor walks it down. A pinned level is the
  // viewer's choice and is never eased away from.
  const wallQuality = () => (prefs.quality === 'auto' ? easedQuality || 'high' : prefs.quality);
  let pin = '';
  let kiosk = false;
  const picked = new Set();
  // A phone has no room for the roster beside the camera, so there it starts
  // shut whatever was saved, and opening it is not saved either.
  const phone = matchMedia('(max-width: 720px)');
  let phoneSide = false;
  const sideOpen = () => (phone.matches ? phoneSide : prefs.side);
  // These views have no roster, so there is nothing for a phone to open.
  const noSide = () => phone.matches && ['view-fleet', 'view-events'].some(c => document.body.classList.contains(c));
  let shownView = '';
  const feedFilter = { unit: false };

  const list = () => host.order().map(id => host.statuses.get(id)).filter(Boolean);

  // ---- layout toggles ----

  function applyLayout() {
    document.body.classList.toggle('kiosk', kiosk);
    $('side').hidden = !sideOpen();
    document.body.classList.toggle('roster-over', phone.matches && phoneSide);
    $('t-roster').disabled = noSide();
    $('dock').hidden = !prefs.dock;
    $('radar-box').hidden = !host.operator();
    for (const [id, on] of [['t-roster', sideOpen()], ['t-events', prefs.dock]]) {
      $(id).setAttribute('aria-pressed', String(on));
    }
    $('t-radar').hidden = !host.operator();
    if (prefs.dock) { unread = 0; renderDockHead(); }
  }

  function toggle(key) {
    if (key === 'side' && noSide()) return;
    // The open roster has the feed's row, so asking for the feed shows it
    // rather than flipping what is saved behind it.
    if (key === 'dock' && phone.matches && phoneSide) {
      if (!prefs.dock) { prefs.dock = true; save(); }
      putAway();
      renderFeed();
      return;
    }
    if (key === 'side' && phone.matches) phoneSide = !phoneSide;
    else {
      prefs[key] = !prefs[key];
      save();
    }
    applyLayout();
    if (key === 'side') renderRoster();
    if (key === 'dock') renderFeed();
    if (host.state().view === 'wall') layoutWall();
  }

  phone.addEventListener('change', () => { applyLayout(); renderRoster(); });
  $('t-roster').addEventListener('click', () => toggle('side'));
  $('t-events').addEventListener('click', () => toggle('dock'));
  // A phone's open roster covers whatever else is asked for.
  function putAway() {
    if (!phone.matches || !phoneSide) return;
    // Not a toggle, which refuses in the views that have no roster, and this
    // runs after one of those is already showing.
    phoneSide = false;
    applyLayout();
    if (host.state().view === 'wall') layoutWall();
  }

  // Closed from inside the roster, focus would otherwise fall to the page.
  function dismiss() {
    if (!phone.matches || !phoneSide) return false;
    putAway();
    $('t-roster').focus();
    return true;
  }

  // The palette and help open over everything, and Events puts the roster away itself.
  const KEEPS_ROSTER = ['t-roster', 't-events', 't-palette', 't-help'];
  $('bar').addEventListener('click', ev => {
    const button = ev.target.closest('button');
    if (button && !KEEPS_ROSTER.includes(button.id)) putAway();
  });

  $('t-radar').addEventListener('click', () => { $('radar-box').classList.toggle('collapsed'); drawRadar(); });
  $('t-palette').addEventListener('click', () => openPalette(''));
  $('t-help').addEventListener('click', openHelp);

  // ---- roster ----

  function bar(value, max, kind) {
    const known = typeof value === 'number';
    const pct = known ? Math.max(0, Math.min(100, (value / max) * 100)) : 0;
    const b = h('span', { className: `meter ${kind}` + (known && value <= 6 ? ' low' : '') });
    b.title = known ? `${Math.round(value)} / ${max}` : 'unknown';
    b.append(h('i'));
    b.firstChild.style.width = pct + '%';
    return b;
  }

  // On a phone the roster covers the screen, so choosing a unit puts it away.
  function choose(id, open) {
    const closed = dismiss();
    open(id);
    if (closed) $('t-roster').focus();
  }

  function renderRoster() {
    const box = $('roster');
    // The fleet overview replaces the roster, which would otherwise rebuild unseen every tick.
    if ($('side').hidden || document.body.classList.contains('view-fleet')) return;
    const rows = sortUnits(list(), prefs.sort, prefs.desc);
    const cols = [['unit', '#'], ['name', 'Unit'], ['health', 'HP'], ['hunger', 'Food'], ['task', 'Task'], ['alerts', '!']];
    const op = host.operator();
    const resort = key => {
      prefs.desc = prefs.sort === key ? !prefs.desc : false;
      prefs.sort = key;
      save();
      renderRoster();
    };
    const head = h('tr', {}, ...(op ? [h('th')] : []), ...cols.map(([key, label]) => {
      const th = sortCell({ key, label, onSort: resort, arrows: ['^', 'v'] });
      th.dataset.sort = key;
      markSort(th, prefs.sort === key, prefs.desc ? 'desc' : 'asc');
      return th;
    }));
    const idx = new Map(host.order().map((id, i) => [id, i + 1]));
    const body = rows.map(s => {
      const al = alertsOf(s);
      const tr = h('tr', { className: [worst(al), !s.online ? 'offline' : '', s.id === host.state().unit ? 'cur' : ''].join(' ') });
      tr.dataset.unit = s.id;
      if (op) {
        const cb = h('input', { type: 'checkbox', checked: picked.has(s.id) });
        cb.setAttribute('aria-label', `Select ${s.name || s.id}`);
        cb.addEventListener('click', ev => ev.stopPropagation());
        cb.addEventListener('change', () => { if (cb.checked) picked.add(s.id); else picked.delete(s.id); renderRoster(); });
        tr.append(h('td', {}, cb));
      }
      const nameCell = h('td', { className: 'nm', textContent: s.name || s.id });
      if (op && host.detail) {
        // A row click focuses the camera, so the second destination gets its
        // own explicit affordance rather than a hidden double-click.
        const b = h('button', { type: 'button', className: 'dt-open', textContent: 'detail', title: `Open detail for ${s.name || s.id}` });
        b.addEventListener('click', ev => { ev.stopPropagation(); choose(s.id, host.detail); });
        nameCell.append(' ', b);
      }
      tr.append(
        h('td', { className: 'num', textContent: String(idx.get(s.id)) }),
        nameCell,
        h('td', {}, bar(s.health, 20, 'hp')),
        h('td', {}, bar(s.hunger, 20, 'food')),
        h('td', { className: 'task', textContent: taskLine(s) }),
        h('td', { className: 'al', textContent: al.length ? al.map(a => a.text).join(', ') : '' }),
      );
      tr.addEventListener('click', () => choose(s.id, host.focus));
      tr.tabIndex = 0;
      tr.addEventListener('keydown', ev => {
        if (ev.target !== tr || ev.key !== 'Enter') return;
        ev.stopPropagation();
        choose(s.id, host.focus);
      });
      return tr;
    });
    const had = box.contains(document.activeElement) ? document.activeElement : null;
    const hadHead = had && had.closest('th[data-sort]');
    const keep = had && (hadHead ? `th[data-sort="${hadHead.dataset.sort}"] button` : had.dataset.unit ? `tr[data-unit="${had.dataset.unit}"]` : '');
    box.replaceChildren(h('thead', {}, head), h('tbody', {}, ...body));
    // Rebuilding drops keyboard focus; put it back on the equivalent header or row.
    if (keep) box.querySelector(keep)?.focus();
    const sel = $('roster-sel');
    sel.hidden = !op || picked.size === 0;
    sel.textContent = `Stop ${picked.size} selected`;
    for (const id of ['roster-recall', 'roster-assign']) $(id).hidden = sel.hidden;
  }

  $('roster-sel').addEventListener('click', () => stopUnits([...picked]));
  $('roster-recall').addEventListener('click', () => bulk('recall'));
  $('roster-assign').addEventListener('click', () => bulk('assign'));

  // ---- wall ----

  function renderWall(stage) {
    stage.replaceChildren();
    stage.className = 'wall';
    const order = host.order();
    const pg = pageOf(order, budget(), wallPage);
    wallPage = pg.page;

    const bar = h('div', { className: 'wallbar' }, h('span', { className: 'lbl', textContent: 'Live feeds' }));
    for (const b of budgetsFor(order.length)) {
      const btn = h('button', { type: 'button', textContent: budgetLabel(b), title: b === 0 ? 'Status cards only, no cameras' : `${b} cameras at a time` });
      btn.setAttribute('aria-pressed', String(budget() === b));
      btn.addEventListener('click', () => { prefs.budget = b; eased = 0; easedQuality = ''; wallPage = 0; save(); host.setView('wall'); });
      bar.append(btn);
    }
    bar.append(h('span', { className: 'lbl', textContent: 'Quality' }));
    for (const q of WALL_QUALITY_CHOICES) {
      const btn = h('button', { type: 'button', textContent: wallQualityLabel(q), title: q === 'auto' ? `Follow the frame rate; now ${wallQuality()}` : `${wallQualityLabel(q)} quality on every live feed` });
      btn.setAttribute('aria-pressed', String(prefs.quality === q));
      btn.addEventListener('click', () => { prefs.quality = q; eased = 0; easedQuality = ''; wallPage = 0; save(); host.setView('wall'); });
      bar.append(btn);
    }
    const shed = [];
    if (eased) shed.push(`${eased} live`);
    if (easedQuality) shed.push(`${easedQuality} quality`);
    if (shed.length) bar.append(h('span', { className: 'pg', textContent: `Reduced to ${shed.join(' and ')}: low frame rate`, title: 'The page could not keep up, pick a budget or quality to try again' }));
    if (pg.pages > 1) {
      const prev = h('button', { type: 'button', textContent: '<', title: 'Previous page (,)' });
      const next = h('button', { type: 'button', textContent: '>', title: 'Next page (.)' });
      prev.addEventListener('click', () => wallStep(-1));
      next.addEventListener('click', () => wallStep(1));
      bar.append(prev, h('span', { className: 'pg', textContent: `${pg.page + 1} / ${pg.pages}` }), next);
    }
    const grid = h('div', { className: 'wallgrid' });
    for (const id of pg.ids) {
      const tile = h('div', { className: 'tile' + (pg.live ? '' : ' card') });
      tile.dataset.unit = id;
      if (pg.live) tile.append(h('iframe', { src: wallSrc(id, wallQuality()), title: id, tabIndex: -1 }));
      const cover = h('button', { type: 'button', className: 'cover', title: 'Focus this unit' });
      cover.setAttribute('aria-label', `Focus ${id}`);
      cover.addEventListener('click', () => host.focus(id));
      tile.append(cover, h('div', { className: 'label' }), h('div', { className: 'fx' }), h('div', { className: 'info' }));
      grid.append(tile);
    }
    stage.append(bar, grid);
    layoutWall();
    refreshTiles();
  }

  function wallStep(d) {
    const pg = pageOf(host.order(), budget(), wallPage);
    if (pg.pages < 2) return;
    wallPage = (pg.page + d + pg.pages) % pg.pages;
    host.setView('wall');
  }

  function layoutWall() {
    const grid = document.querySelector('.wallgrid');
    if (!grid) return;
    const n = grid.children.length;
    const card = grid.firstChild && grid.firstChild.classList.contains('card');
    const r = grid.getBoundingClientRect();
    const g = gridFor(n, r.width, r.height, card ? 2.2 : 16 / 9);
    grid.style.gridTemplateColumns = `repeat(${g.cols}, minmax(0, 1fr))`;
    grid.style.gridTemplateRows = `repeat(${g.rows}, minmax(0, 1fr))`;
  }
  new ResizeObserver(() => layoutWall()).observe($('stage'));

  // A unit that takes no work has no camera worth opening: its tile says where
  // it is in its lifecycle instead, and the frame is dropped so its socket
  // closes.
  function paintService(tile, s) {
    const life = host.life(s.id);
    const out = outOfService(life?.state) ? life.state : '';
    if ((tile.dataset.life || '') === out) return;
    tile.dataset.life = out;
    tile.querySelector('.out')?.remove();
    const frame = tile.querySelector('iframe');
    if (out) {
      frame?.remove();
      tile.querySelector('.cover').after(h('div', { className: 'out' }, lifeChip(out), h('span', { textContent: reasonWord(life.reason_code) })));
    } else if (!frame && !tile.classList.contains('card')) {
      tile.prepend(h('iframe', { src: wallSrc(s.id, wallQuality()), title: s.id, tabIndex: -1 }));
    }
  }

  function refreshTiles() {
    for (const tile of document.querySelectorAll('.tile')) {
      const s = host.statuses.get(tile.dataset.unit);
      if (!s) continue;
      paintService(tile, s);
      const al = alertsOf(s);
      tile.classList.toggle('offline', !s.online);
      tile.classList.toggle('attacked', underAttack(s));
      tile.classList.toggle('crit', worst(al) === 'crit');
      tile.classList.toggle('warn', worst(al) === 'warn');
      // The badge already says a stopped unit is stopped.
      const service = tile.dataset.life && !s.stopped ? lifeWord(tile.dataset.life) : '';
      tile.querySelector('.label').textContent = [`${s.name || s.id}${roleSuffix(s)}  ${badge(s)}`, service, stateWords(al, underAttack(s))].filter(Boolean).join('  ');
      tile.querySelector('.fx').replaceChildren(...[...worldChips(s), ...effectChips(s)].map(c => h('span', { className: 'fxchip' + (c.harmful ? ' bad' : ''), textContent: c.label })));
      const info = tile.querySelector('.info');
      if (tile.classList.contains('card')) {
        info.replaceChildren(
          h('div', { className: 'big', textContent: s.name || s.id }, ...roleChip(s)),
          h('div', {}, bar(s.health, 20, 'hp'), bar(s.hunger, 20, 'food')),
          h('div', { className: 'task', textContent: taskLine(s) }),
          h('div', { className: 'al', textContent: al.map(a => a.text).join(', ') }),
        );
      }
    }
  }

  // ---- picture-in-picture ----

  function renderPip() {
    const box = $('pip');
    const show = pin && host.statuses.has(pin) && host.state().view === 'focus' && pin !== host.state().unit;
    if (!show) {
      if (!box.hidden) { box.hidden = true; box.replaceChildren(); delete box.dataset.unit; }
      return;
    }
    box.hidden = false;
    const s = host.statuses.get(pin);
    if (box.dataset.unit !== pin) {
      box.dataset.unit = pin;
      const swap = h('button', { type: 'button', className: 'cover', title: 'Swap with the main view' });
      swap.addEventListener('click', () => { const was = host.state().unit; host.focus(pin); pin = was; renderPip(); });
      const close = h('button', { type: 'button', className: 'x', textContent: 'x', title: 'Unpin (p)' });
      close.addEventListener('click', () => { pin = ''; renderPip(); });
      // The pinned tile is the one the viewer is watching closely, so it never
      // shares the wall's economy.
      box.replaceChildren(h('iframe', { src: wallSrc(pin, 'high'), title: 'pinned ' + pin, tabIndex: -1 }), swap, h('div', { className: 'label' }), close);
    }
    box.querySelector('.label').textContent = [`pin ${s.name || s.id}${roleSuffix(s)}  ${badge(s)}`, stateWords(alertsOf(s), underAttack(s))].filter(Boolean).join('  ');
    box.classList.toggle('crit', worst(alertsOf(s)) === 'crit');
  }

  function togglePin() {
    const cur = host.state().unit;
    pin = pin === cur ? '' : cur;
    if (pin === host.state().unit) {
      // The pinned unit is the main view; the pip shows once focus moves on.
      toast({ level: 'info', name: host.statuses.get(cur)?.name || cur, text: 'pinned: stays in view when you switch units', unit: cur });
    }
    renderPip();
  }

  // ---- event feed and toasts ----

  function renderDockHead() {
    const u = $('dock-unread');
    u.hidden = unread === 0 || prefs.dock === false;
    u.textContent = String(unread);
  }

  function renderFeed() {
    if ($('dock').hidden) return;
    const box = $('feed');
    const rows = filterEvents(feed, { unit: feedFilter.unit ? host.state().unit : '', level: prefs.level }).slice(-120);
    const atEnd = box.scrollHeight - box.scrollTop - box.clientHeight < 24;
    if (!feedView.render(rows, () => h('li', { className: 'empty', textContent: 'no events yet' }))) return;
    if (atEnd) box.scrollTop = box.scrollHeight;
  }
  const feedView = createFeedView($('feed'), e => {
    const li = h('li', { className: `ev ${e.level}` },
      h('time', { textContent: timeText(e.at) }),
      // A button so the keyboard can do what a click on the row does.
      h('b', {}, h('button', { type: 'button', className: 'link', textContent: e.name || e.unit, title: `Focus ${e.name || e.unit}` })),
      h('span', { textContent: e.text }));
    li.addEventListener('click', () => host.focus(e.unit));
    return li;
  });
  // Events arrive in bursts; one render per frame is all anyone can see.
  const renderFeedSoon = perFrame(() => renderFeed());

  function onEvents(incoming, live) {
    const r = mergeEvents(live ? feed : [], incoming);
    feed = r.feed;
    if (live) {
      for (const e of r.added) {
        if (isToast(e)) toast(e);
        if (!prefs.dock) unread++;
      }
    }
    renderDockHead();
    renderFeedSoon();
  }

  const toasts = createToasts($('toasts'));
  function toast(e) {
    toasts.show({ level: e.level, title: e.name || e.unit, text: e.text, onClick: () => { if (e.unit) host.focus(e.unit); } });
  }

  $('feed-level').addEventListener('change', ev => { prefs.level = ev.target.value; save(); renderFeed(); });
  $('feed-unit').addEventListener('change', ev => { feedFilter.unit = ev.target.checked; renderFeed(); });
  $('feed-level').value = prefs.level;

  // ---- radar (signed-in only: positions are never sent to anyone else) ----

  let radarPts = [];
  const canvas = $('radar');

  function drawRadar() {
    const box = $('radar-box');
    if (box.hidden || box.classList.contains('collapsed')) return;
    const ctx = canvas.getContext('2d');
    const w = canvas.width, h = canvas.height;
    ctx.clearRect(0, 0, w, h);
    ctx.fillStyle = themeColor('--map-bg', '#0b100c');
    ctx.fillRect(0, 0, w, h);
    ctx.strokeStyle = themeColor('--line', '#1d2a1f');
    ctx.lineWidth = 1;
    for (let r = 40; r < w / 2; r += 40) { ctx.beginPath(); ctx.arc(w / 2, h / 2, r, 0, Math.PI * 2); ctx.stroke(); }
    ctx.beginPath(); ctx.moveTo(w / 2, 0); ctx.lineTo(w / 2, h); ctx.moveTo(0, h / 2); ctx.lineTo(w, h / 2); ctx.stroke();
    const dim = positions.find(p => p.id === host.state().unit && p.known)?.dim ?? 0;
    radarPts = project(positions.filter(p => p.dim === dim), w, h, 22);
    $('radar-empty').textContent = host.mixed() ? PICK : 'no positions yet';
    $('radar-empty').hidden = radarPts.length > 0;
    ctx.font = '10px ui-monospace, monospace';
    for (const p of radarPts) {
      const s = host.statuses.get(p.id);
      if (!s) continue;
      const lvl = worst(alertsOf(s));
      const cur = p.id === host.state().unit;
      ctx.fillStyle = lvl === 'crit' ? themeColor('--crit', '#ff5d5d') : lvl === 'warn' ? themeColor('--warn', '#f0b040') : s.task ? themeColor('--info', '#5fd0ff') : themeColor('--ok', '#8fe08f');
      ctx.beginPath(); ctx.arc(p.x, p.y, cur ? 6 : 4, 0, Math.PI * 2); ctx.fill();
      if (cur) { ctx.strokeStyle = themeColor('--text', '#fff'); ctx.lineWidth = 1.5; ctx.stroke(); }
      // Bedrock yaw 0 faces +z, 90 faces -x.
      const a = (p.yaw * Math.PI) / 180;
      ctx.strokeStyle = ctx.fillStyle; ctx.lineWidth = 1.5;
      ctx.beginPath(); ctx.moveTo(p.x, p.y); ctx.lineTo(p.x - Math.sin(a) * 10, p.y + Math.cos(a) * 10); ctx.stroke();
      ctx.fillStyle = themeColor('--text', '#c8d4c8');
      ctx.fillText(`${s.name || s.id}${{ crit: ' !!', warn: ' !' }[lvl] || ''}`, p.x + 8, p.y - 6);
    }
  }

  canvas.addEventListener('click', ev => {
    const r = canvas.getBoundingClientRect();
    const id = nearest(radarPts, ((ev.clientX - r.left) / r.width) * canvas.width, ((ev.clientY - r.top) / r.height) * canvas.height);
    if (id) host.focus(id);
  });

  function onPositions(list) {
    positions = list;
    drawRadar();
  }

  // ---- status bar ----

  function renderStatus() {
    const c = counts(list());
    const sel = host.statuses.get(host.state().unit);
    const bits = [
      `${c.online}/${c.total} online`,
      `${c.working} working`,
      `${c.idle} idle`,
    ];
    if (c.dead) bits.push(`${c.dead} dead`);
    if (c.offline) bits.push(`${c.offline} offline`);
    if (c.stopped) bits.push(`${c.stopped} stopped`);
    const sb = $('sb-fleet');
    sb.replaceChildren(...bits.map(t => h('span', { textContent: t })));
    const a = $('sb-alerts');
    a.textContent = c.alerts ? `${c.alerts} alert${c.alerts === 1 ? '' : 's'}` : 'all clear';
    a.className = c.alerts ? 'bad' : 'good';
    $('sb-unit').textContent = sel ? `${sel.name || sel.id} / ${host.state().view === 'wall' ? 'wall' : host.state().mode}` : '';
    const newest = Math.max(0, ...list().map(s => (s.seen ? Date.parse(s.seen) : 0)));
    $('sb-seen').textContent = newest ? `data ${ago(Date.now() - newest)} old` : '';
    $('sb-clock').textContent = new Date().toLocaleTimeString([], { hour12: false });
    document.title = (c.alerts ? `(${c.alerts}) ` : '') + 'Crew control';
  }
  setInterval(renderStatus, 1000);

  // ---- command palette and help ----

  // The open overlay as { close }: kit dialogs that close on Escape,
  // click-outside or closeOverlay().
  let overlay = null;
  function closeOverlay() {
    if (!overlay) return false;
    const o = overlay;
    overlay = null;
    o.close();
    return true;
  }

  function paletteItems() {
    const items = [];
    const st = host.state();
    const ord = host.order();
    ord.forEach((id, i) => {
      const s = host.statuses.get(id);
      items.push({ label: `Focus ${s.name || id}`, keywords: `${id} unit ${i + 1}`, hint: badge(s), run: () => host.focus(id) });
    });
    items.push({ label: 'Show wall', keywords: 'view grid', hint: 'w', run: () => host.setView('wall') });
    items.push({ label: 'Show fleet overview', keywords: 'view table units list', hint: 'o', run: () => host.setView('fleet') });
    items.push({ label: 'Show dashboard', keywords: 'view panels charts metrics', hint: 'b', run: () => host.setView('dash') });
    items.push({ label: 'Show job graph', keywords: 'view dag steps jobs', hint: 'g', run: () => host.setView('jobs') });
    items.push({ label: 'Show event explorer', keywords: 'view events filter search history log', hint: 'x', run: () => host.setView('events') });
    items.push({ label: 'Show replay', keywords: 'view history scrub positions past map', hint: 'y', run: () => host.setView('replay') });
    items.push({ label: 'Show timeline', keywords: 'view history swim lanes tasks jobs', hint: 't', run: () => host.setView('timeline') });
    items.push({ label: 'Auto-director: toggle', keywords: 'follow camera interesting', hint: 'Shift-D', run: () => host.director() });
    items.push({ label: 'Show focus view', keywords: 'view single', run: () => host.setView('focus') });
    for (const m of MODES) items.push({ label: `Camera: ${m}`, keywords: 'mode view', hint: m === st.mode ? 'current' : '', run: () => host.setMode(m) });
    items.push({ label: 'Next camera mode', hint: 'c', run: () => host.setMode(nextMode(st.mode)) });
    items.push({ label: 'Next unit', hint: 'j', run: () => host.focus(step(ord, st.unit, 1)) });
    items.push({ label: 'Previous unit', hint: 'k', run: () => host.focus(step(ord, st.unit, -1)) });
    items.push({ label: 'Jump to next alert', keywords: 'problem', hint: 'a', run: jumpAlert });
    for (const b of budgetsFor(ord.length)) {
      items.push({ label: b === 0 ? 'Wall: status cards only' : b >= ALL ? 'Wall: all feeds live' : `Wall: ${b} live feeds`, keywords: 'budget cameras', run: () => { prefs.budget = b; eased = 0; easedQuality = ''; wallPage = 0; save(); host.setView('wall'); } });
    }
    for (const q of WALL_QUALITY_CHOICES) {
      items.push({ label: `Wall quality: ${wallQualityLabel(q)}`, keywords: 'quality resolution cameras', hint: prefs.quality === q ? 'current' : '', run: () => { prefs.quality = q; eased = 0; easedQuality = ''; wallPage = 0; save(); host.setView('wall'); } });
    }
    items.push({ label: 'Toggle roster', hint: 'r', run: () => toggle('side') });
    items.push({ label: 'Toggle event feed', hint: 'e', run: () => toggle('dock') });
    if (host.operator()) items.push({ label: 'Toggle radar', hint: 'm', run: () => $('t-radar').click() });
    items.push({ label: pin === st.unit ? 'Unpin picture-in-picture' : 'Pin this unit (picture-in-picture)', hint: 'p', run: togglePin });
    items.push({ label: 'Kiosk mode (hide chrome)', hint: 'f', run: () => { kiosk = true; applyLayout(); } });
    items.push({ label: 'Keyboard help', hint: '?', run: openHelp });
    if (host.operator()) {
      const cur = host.statuses.get(st.unit);
      if (cur) items.push({ label: `Stop ${cur.name || cur.id}`, keywords: 'halt cancel operator', hint: 'operator', run: () => stopUnits([st.unit]) });
      if (picked.size) items.push({ label: `Stop ${picked.size} selected units`, keywords: 'halt bulk operator', hint: 'operator', run: () => stopUnits([...picked]) });
      if (picked.size) {
        items.push({ label: `Recall ${picked.size} selected units`, keywords: 'bulk walk goto operator', hint: 'operator', run: () => bulk('recall') });
        items.push({ label: `Assign a task to ${picked.size} selected units`, keywords: 'bulk gather haul operator', hint: 'operator', run: () => bulk('assign') });
      }
      items.push({ label: 'Stop all units', keywords: 'halt everything emergency operator', hint: 'operator', run: () => stopUnits(ord) });
      items.push({ label: 'Select all in roster', keywords: 'operator', run: () => { ord.forEach(id => picked.add(id)); renderRoster(); } });
      items.push({ label: 'Clear roster selection', keywords: 'operator', run: () => { picked.clear(); renderRoster(); } });
    }
    return items;
  }

  function openPalette(seed) {
    closeOverlay();
    const input = h('input', { type: 'text', placeholder: 'Type a command or a unit name', value: seed, autocomplete: 'off', spellcheck: false });
    input.setAttribute('aria-label', 'Command palette');
    const ul = h('ul', { role: 'listbox' });
    const items = paletteItems();
    let shown = [];
    let at = 0;
    const draw = () => {
      shown = rankItems(items, input.value);
      at = Math.min(at, Math.max(0, shown.length - 1));
      ul.replaceChildren(...(shown.length ? shown.map((it, i) => {
        const li = h('li', { className: i === at ? 'on' : '' }, h('span', { textContent: it.label }), h('em', { textContent: it.hint || '' }));
        li.setAttribute('role', 'option');
        li.addEventListener('mousedown', ev => { ev.preventDefault(); run(it); });
        return li;
      }) : [h('li', { className: 'empty', textContent: 'no match' })]));
    };
    const run = it => { closeOverlay(); it.run(); };
    input.addEventListener('input', () => { at = 0; draw(); });
    input.addEventListener('keydown', ev => {
      if (ev.key === 'ArrowDown' || (ev.ctrlKey && ev.key === 'n')) { ev.preventDefault(); at = Math.min(at + 1, shown.length - 1); draw(); }
      else if (ev.key === 'ArrowUp' || (ev.ctrlKey && ev.key === 'p')) { ev.preventDefault(); at = Math.max(at - 1, 0); draw(); }
      else if (ev.key === 'Enter' && shown[at]) { ev.preventDefault(); run(shown[at]); }
    });
    const dialog = openDialog({
      label: 'Command palette',
      content: [input, ul],
      focus: input,
      onClose: () => { if (overlay === dialog) overlay = null; },
    });
    overlay = dialog;
    draw();
  }

  function openHelp() {
    closeOverlay();
    const dl = h('dl', {});
    for (const [k, d] of KEYS) dl.append(h('dt', {}, h('kbd', { textContent: k })), h('dd', { textContent: d }));
    const dialog = openDialog({
      label: 'Keyboard', class: 'help',
      content: [h('h2', { textContent: 'Keyboard' }), dl],
      onClose: () => { if (overlay === dialog) overlay = null; },
    });
    overlay = dialog;
  }

  function jumpAlert() {
    const id = nextAlerted(list(), host.state().unit);
    if (id) host.focus(id);
    else toast({ level: 'ok', name: 'Fleet', text: 'no unit has an alert' });
  }

  // ---- operator actions ----

  function bulk(action) {
    if (!host.operator() || !picked.size) return;
    closeOverlay();
    overlay = openBulk({
      api: host.api,
      name: id => host.statuses.get(id)?.name || id,
      expired: () => {
        toast({ level: 'warn', name: 'Fleet', text: 'you were signed out' });
        host.expired();
      },
      done: r => {
        toast({ level: r.failed ? 'crit' : 'ok', name: action === 'recall' ? 'Recall' : 'Assign', text: r.text });
        picked.clear();
        renderRoster();
      },
    }, action, [...picked], closeOverlay);
  }

  async function stopUnits(ids) {
    if (!host.operator() || !ids.length) return;
    const names = ids.map(id => host.statuses.get(id)?.name || id);
    const what = ids.length > 3 ? `${ids.length} units` : names.join(', ');
    if (!await confirmDialog({ label: 'Stop units', message: `Stop ${what}? Their queued work is cancelled.`, confirmLabel: 'Stop' })) return;
    const results = await Promise.all(ids.map(id => host.api('POST', `/v1/work/${encodeURIComponent(id)}/stop`, {})));
    if (results.some(r => r.status === 401)) {
      toast({ level: 'warn', name: 'Fleet', text: 'you were signed out' });
      host.expired();
      return;
    }
    const bad = results.filter(r => !r.ok).length;
    toast(bad
      ? { level: 'crit', name: 'Stop', text: `${bad} of ${ids.length} failed` }
      : { level: 'ok', name: 'Stop', text: `sent to ${what}` });
    picked.clear();
    renderRoster();
  }

  // ---- keys ----

  // Returns true when the key was ours.
  function key(ev) {
    if ((ev.ctrlKey || ev.metaKey) && ev.key.toLowerCase() === 'k') {
      ev.preventDefault();
      openPalette('');
      return true;
    }
    if (ev.ctrlKey || ev.metaKey || ev.altKey) return false;
    if (ev.key === 'Escape') {
      if (closeOverlay()) return true;
      if (kiosk) { kiosk = false; applyLayout(); return true; }
      return false;
    }
    const st = host.state();
    const ord = host.order();
    switch (ev.key) {
      case ':': case '/': ev.preventDefault(); openPalette(''); return true;
      case '?': openHelp(); return true;
      case 'j': host.focus(step(ord, st.unit, 1)); return true;
      case 'k': host.focus(step(ord, st.unit, -1)); return true;
      case 'a': jumpAlert(); return true;
      case 'r': toggle('side'); return true;
      case 'e': toggle('dock'); return true;
      case 'm': if (host.operator()) $('t-radar').click(); return true;
      case 'p': togglePin(); return true;
      case 'f': kiosk = !kiosk; applyLayout(); return true;
      case ',': wallStep(-1); return true;
      case '.': wallStep(1); return true;
      default: return false;
    }
  }

  // ---- hooks for console.js ----

  // Another world's units, events and positions are another picture.
  function onWorld() {
    positions = [];
    feed = [];
    unread = 0;
    wallPage = 0;
    drawRadar();
  }

  function onUnits() {
    renderRoster();
    refreshTiles();
    renderStatus();
    renderPip();
    drawRadar();
    if (!host.operator()) picked.clear();
  }

  const governor = createGovernor();
  function watchFrames(t) {
    requestAnimationFrame(watchFrames);
    const order = host.order();
    const pg = host.state().view === 'wall' && document.visibilityState === 'visible' ? pageOf(order, budget(), wallPage) : null;
    // Only live tiles cost enough to shed, and only the focused wall counts.
    if (!pg || !pg.live || !governor.frame(t)) { if (!pg || !pg.live) governor.reset(); return; }
    const step = nextShedStep({ auto: prefs.quality === 'auto', quality: wallQuality(), budget: budget(), budgets: budgetsFor(order.length), all: ALL });
    if (step.quality) easedQuality = step.quality;
    else if (step.budget) eased = step.budget;
    else return;
    wallPage = 0;
    governor.reset();
    host.setView('wall');
  }
  requestAnimationFrame(watchFrames);

  applyLayout();
  renderFeed();

  return {
    key,
    renderWall,
    putAway,
    dismiss,
    onUnits,
    onWorld,
    onLife: refreshTiles,
    onEvents,
    onPositions,
    // Called after the focused unit, mode or view changed.
    onState() {
      // Another view was asked for, by key or palette as much as by button.
      const { view } = host.state();
      if (shownView !== view) putAway();
      shownView = view;
      renderRoster(); renderPip(); renderStatus(); renderFeed(); drawRadar(); applyLayout();
    },
    onOperator() {
      if (!host.operator()) { positions = []; picked.clear(); }
      applyLayout();
      renderRoster();
      drawRadar();
    },
  };
}
