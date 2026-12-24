// Keeps a signed-in operator's appearance on the server as well as in the
// browser. No DOM: what it needs is passed in.
//
// The server's copy wins when the two differ, so that the choice follows the
// operator between browsers. The exception is a change made in this browser
// that never reached the server: that one is sent, not overwritten.
import './theme-boot.js';

const UNSENT = 'crew.appearance.unsent';

// request(method, settings) answers {ok, status, data}; adopt(settings) puts
// the server's choice into effect; report(state) says where the choice is.
export function createThemeSync({ storage, request, adopt, report }) {
  const { read } = globalThis.crewTheme;
  let operator = null;
  let edits = 0;
  // The last change on this page is one the server does not have.
  let unsent = false;
  let queue = Promise.resolve();

  const mark = id => {
    try {
      if (id) storage.setItem(UNSENT, id);
      else storage.removeItem(UNSENT);
    } catch { /* private mode: an unsent change is remembered for this page only */ }
  };
  const marked = () => {
    try { return storage.getItem(UNSENT); } catch { return null; }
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

  // Saves go one at a time, each sending what is current when its turn comes,
  // so that an older choice cannot land after a newer one.
  function save() {
    const who = operator;
    unsent = true;
    mark(who);
    report({ kind: 'saving' });
    queue = queue.then(async () => {
      if (operator !== who) return;
      const at = edits;
      const res = await request('POST', read(storage));
      // A newer change has its own save queued, which will say how it went.
      if (operator !== who || edits !== at) return;
      if (!res.ok) {
        failed('save to your account', res.status, save);
        return;
      }
      unsent = false;
      mark(null);
      report({ kind: 'saved' });
    });
    return queue;
  }

  return {
    // Called whenever the page learns who is signed in; null is nobody, and
    // then the server is not asked anything.
    setOperator(id) {
      if ((id || null) === operator) return Promise.resolve();
      operator = id || null;
      if (!operator) {
        report({ kind: 'local' });
        return Promise.resolve();
      }
      return unsent || marked() === operator ? save() : load();
    },
    // Called after a change has been written to the browser.
    changed() {
      edits++;
      if (operator) return save();
      unsent = true;
      return Promise.resolve();
    },
  };
}
