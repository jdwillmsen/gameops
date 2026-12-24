// Keeps a signed-in operator's appearance on the server as well as in the
// browser. No DOM: what it needs is passed in.
//
// The server's copy wins when the two differ, so that the choice follows the
// operator between browsers. The exception is a change made in this browser
// that never reached the server: that one is sent, not overwritten.
import './theme-boot.js';

// Unsent choices by operator id. The settings are kept with the id because the
// browser's own copy is shared by everyone who signs in here.
const UNSENT = 'crew.appearance.unsent';

// A 404 or a reply that is not JSON means the route is not there to answer,
// which is nothing the operator did or can fix.
const unavailable = res => res.status === 404 || (res.status !== 0 && res.json === false);

// request(method, settings) answers {ok, status, json, data}; adopt(settings)
// puts a choice into effect; report(state) says where the choice is.
export function createThemeSync({ storage, request, adopt, report }) {
  const { read } = globalThis.crewTheme;
  let operator = null;
  // Until the page first says who is signed in, a change may yet be theirs.
  let known = false;
  let early = null;
  let edits = 0;
  let queue = Promise.resolve();
  // Stands in for storage that refuses writes.
  let memory = {};

  const unsent = () => {
    try { return { ...JSON.parse(storage.getItem(UNSENT)) }; } catch { return { ...memory }; }
  };
  const keep = (id, settings) => {
    const all = unsent();
    if (settings) all[id] = settings;
    else delete all[id];
    memory = all;
    try {
      if (Object.keys(all).length) storage.setItem(UNSENT, JSON.stringify(all));
      else storage.removeItem(UNSENT);
    } catch { /* private mode: an unsent change is remembered for this page only */ }
  };

  const failed = (verb, status, retry) => {
    if (status === 401) report({ kind: 'error', text: `Could not ${verb}: you are signed out.` });
    else report({ kind: 'error', text: `Could not ${verb}. ${status ? `Failed (${status}).` : 'The server did not answer.'}`, retry });
  };

  async function load() {
    const who = operator, at = edits;
    const res = await request('GET');
    if (operator !== who) return;
    // A change made while this was in flight is newer, and saves itself.
    if (edits !== at) return;
    if (unavailable(res)) {
      report({ kind: 'local' });
      return;
    }
    if (!res.ok) {
      failed('load your saved appearance', res.status, load);
      return;
    }
    const saved = res.data?.appearance;
    if (!saved) {
      report({ kind: 'local' });
      return;
    }
    adopt(saved);
    report({ kind: 'saved' });
  }

  // Saves go one at a time, each sending what is unsent when its turn comes,
  // so that an older choice cannot land after a newer one. quiet is for a
  // save the operator did not just ask for.
  function save(quiet = false) {
    const who = operator;
    report({ kind: 'saving' });
    queue = queue.then(async () => {
      if (operator !== who) return;
      const at = edits;
      const sent = unsent()[who];
      if (!sent) return;
      const res = await request('POST', sent);
      const stored = res.ok && !unavailable(res);
      // The server has it, whoever is signed in by now.
      if (stored && JSON.stringify(unsent()[who]) === JSON.stringify(sent)) keep(who, null);
      // A newer change has its own save queued, which will say how it went.
      if (operator !== who || edits !== at) return;
      if (stored) report({ kind: 'saved' });
      else if (unavailable(res)) report({ kind: quiet ? 'local' : 'browserOnly' });
      else failed('save to your account', res.status, () => save());
    });
    return queue;
  }

  return {
    // Called whenever the page learns who is signed in; null is nobody, and
    // then the server is not asked anything.
    setOperator(id) {
      const first = !known;
      known = true;
      const mine = first ? early : null;
      early = null;
      if ((id || null) === operator) return Promise.resolve();
      operator = id || null;
      if (!operator) {
        report({ kind: 'local' });
        return Promise.resolve();
      }
      if (mine) keep(operator, mine);
      const waiting = unsent()[operator];
      if (!waiting) return load();
      // Another operator may have used this browser since.
      adopt(waiting);
      return save(true);
    },
    // Called after a change has been written to the browser.
    changed() {
      edits++;
      if (operator) {
        keep(operator, read(storage));
        return save();
      }
      if (!known) early = read(storage);
      return Promise.resolve();
    },
  };
}
