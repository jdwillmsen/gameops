'use strict';

// What a placed chest, barrel or shulker box holds, for the map's admins,
// shown in the player panel's place. Asked for one container at a time when
// it is opened; everyone else is offered nothing here, and the server is
// what refuses them.
(() => {
  const app = window.mcmap;
  if (!app || !app.playerDetails || !app.playerDetails.present || !app.label) return;

  const HALF = 27;
  const ROW = 9;
  // Where the panel and the player list are both sheets from the bottom.
  const STACKED = '(max-width: 720px), (max-height: 480px)';
  // How often a failed asking who this is is made again: at most once each
  // time the page announces its view, which a refresh and a change of
  // dimension both do.
  const RETRIES = 5;

  let admin = false;
  // Which asking who this is was the latest, so that an answer overtaken by
  // a logout does not stand.
  let turn = 0;
  // What is left of RETRIES while the last asking has failed, else 0.
  let retries = 0;
  let ask = null;
  let shown = null;

  const text = (v) => (typeof v === 'string' ? v : '');
  const fmt = (n) => Math.round(n).toLocaleString('en-US');

  // Nobody is offered anything until they can be told apart, so a failure
  // that says nothing of who this is, unlike a refusal, is worth another go.
  async function identify(left) {
    const mine = ++turn;
    admin = false;
    retries = 0;
    try {
      const res = await fetch('api/me', { cache: 'no-store' });
      if (res.status >= 400 && res.status < 500) return;
      if (!res.ok) throw new Error(String(res.status));
      const me = await res.json();
      if (mine === turn) admin = me.admin === true;
    } catch {
      if (mine === turn) retries = left;
    }
  }

  function forget() {
    turn += 1;
    admin = false;
    retries = 0;
    if (ask) ask.abort();
    ask = null;
    if (shown) shown.shut();
    shown = null;
  }

  const REFUSED = 'Only the map’s admins may look inside a container.';
  const FAILED = {
    401: 'Your session has ended. Log in again to look inside.',
    403: REFUSED,
    404: 'There is no chest, barrel or shulker box there in the last snapshot. It may have been broken since.',
    422: 'This container’s record cannot be read.',
    503: 'Containers cannot be read just now.',
  };

  // Rows are numbered as the reader counts them, from one.
  const rows = (from) => `rows ${from / ROW + 1} to ${(from + HALF) / ROW}`;

  function contents({ grids, ago, el }, data) {
    const at = data.asOf ? Date.parse(data.asOf) : NaN;
    const size = data.slots === 2 * HALF ? 2 * HALF : HALF;
    const unopened = (Array.isArray(data.unopened) ? data.unopened : []).filter((from) => (from === 0 || from === HALF) && from < size);
    const items = (Array.isArray(data.items) ? data.items : []).filter((item) => item && typeof item === 'object');
    const out = [el('p', 'note', `${Number.isFinite(at) ? `As of the snapshot ${ago(at)}` : 'As of a snapshot of unknown age'}. What has been put in or taken out since is not shown.`)];
    if (unopened.length * HALF >= size) {
      out.push(el('p', 'note unopened', 'Not yet opened. The game has not decided what is in it, which is not the same as its being empty.'));
      return out;
    }
    const opened = [0, HALF].filter((from) => from < size && !unopened.includes(from));
    const half = (from) => el('p', 'note unopened', `Not yet opened: ${rows(from)} are a half of this chest that nobody has opened. The game has not decided what is in them, so they are not shown as empty.`);
    const count = `${fmt(items.length)} of ${fmt(opened.length * HALF)} slots filled`;
    out.push(el('p', 'note', unopened.length === 0 ? (items.length === 0 ? 'Empty.' : `${count}.`)
      : items.length === 0 ? 'The half that has been opened is empty.' : `${count} in the half that has been opened.`));
    if (unopened.includes(0)) out.push(half(0));
    out.push(grids(items, [[opened[0], opened[opened.length - 1] + HALF, '']], 'Contents'));
    if (unopened.includes(HALF)) out.push(half(HALF));
    return out;
  }

  async function fetchIt(where, state, sheet) {
    if (ask) ask.abort();
    const mine = new AbortController();
    ask = mine;
    state.data = null;
    state.failed = '';
    sheet.update();
    try {
      // A POST, so that where the container is stays out of access logs.
      const res = await fetch('api/admin/container', {
        method: 'POST',
        cache: 'no-store',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ dimension: where.dimension, x: where.x, y: where.y, z: where.z }),
        signal: mine.signal,
      });
      if (ask !== mine) return;
      if (res.ok) state.data = await res.json();
      else {
        if (res.status === 401 || res.status === 403) admin = false;
        state.failed = FAILED[res.status] || 'The contents could not be fetched.';
        state.again = res.status === 503;
      }
    } catch {
      if (ask !== mine) return;
      state.failed = 'The map could not be reached.';
      state.again = true;
    }
    if (ask === mine) sheet.update();
  }

  // where: { dimension, x, y, z, label }. Says whether anything was opened.
  function open(where) {
    if (!admin || !where || !text(where.dimension) || ![where.x, where.y, where.z].every(Number.isInteger)) return false;
    const state = { data: null, failed: '', again: false };
    let sheet = null;
    const draw = (tools) => {
      const { el, button } = tools;
      if (state.data) return contents(tools, state.data);
      if (!state.failed) return [el('p', 'note', 'Reading the container…')];
      const retry = state.again ? button('Try again', () => fetchIt(where, state, sheet)) : null;
      if (retry) retry.dataset.pos = 'again';
      return [el('p', 'note', state.failed), retry];
    };
    sheet = app.playerDetails.present({
      // A name given at an anvil is a player's own text, and like every
      // other here it is only ever set as text.
      get title() { return (state.data && text(state.data.name)) || text(where.label) || 'Container'; },
      sub: `X ${fmt(where.x)}, Y ${fmt(where.y)}, Z ${fmt(where.z)} · ${app.label(where.dimension)}`,
      draw,
    });
    shown = sheet;
    // The list comes after the panel in the page, and would cover it.
    if (app.roster && matchMedia(STACKED).matches) app.roster.shut();
    fetchIt(where, state, sheet);
    return true;
  }

  app.containers = { allowed: () => admin, open };

  // A logout, or a session that ran out, closes what was open with it.
  document.addEventListener('mcmap:view', () => {
    if (document.body.classList.contains('locked')) forget();
    else if (retries > 0) identify(retries - 1);
  });
  document.addEventListener('mcmap:login', () => identify(RETRIES));
  identify(RETRIES);
})();
