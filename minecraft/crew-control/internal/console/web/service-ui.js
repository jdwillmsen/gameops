import { h, keepFocus } from './kit/dom.js';
// The unit detail page's Service section: where the unit is in its lifecycle
// and what it last said it runs. The read is public; the drain controls under
// it are for operators.
import { lifeChip } from './world-ui.js';
import { initOffboard } from './offboard-ui.js';
import { worldName, reasonWord, factText, sessionsOf } from './world.js';

const EVERY = 5000;
const SESSIONS = 5;
const clock = iso => {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? '' : d.toLocaleString([], { hour12: false });
};

// host: { api(method, path, body), operator(), worlds(), world() }
export function createServicePanel(host) {
  const body = h('dl', { class: 'dt-service' });
  const msg = h('p', { class: 'dt-service-msg', role: 'status' });
  let unit = '';
  let timer = 0;
  let drawn = '';
  // Bumped when the session changes, so a read started under the last one
  // cannot paint what that session was allowed to see.
  let gen = 0;
  const drain = initOffboard({
    api: host.api,
    unit: () => (host.operator() ? unit : ''),
    visible: () => !!unit && document.visibilityState === 'visible',
    say: text => { msg.textContent = text; },
  });
  drain.stop();
  drain.root.id = 'dt-drain';
  drain.root.querySelector('h3').textContent = 'Drain';
  const root = h('section', { class: 'dt-section', 'aria-label': 'Service' }, h('h3', { text: 'Service' }), body, msg, drain.root);

  const row = (term, ...value) => [h('dt', { text: term }), h('dd', {}, ...value)];

  async function refresh() {
    const id = unit;
    if (!id) return;
    const my = gen;
    const [list, history] = await Promise.all([
      host.api('GET', '/v1/units?include_retired=true'),
      host.api('GET', `/v1/units/${encodeURIComponent(id)}/lifecycle?limit=50`),
    ]);
    if (id !== unit || my !== gen) return;
    if (host.operator()) drain.refresh();
    else drain.clear();
    if (!list.ok || !Array.isArray(list.data)) {
      if (!drawn) body.replaceChildren(...row('Lifecycle', 'not available yet'));
      return;
    }
    const rec = list.data.find(u => u.id === id);
    const transitions = (history.ok && history.data && history.data.transitions) || [];
    // What the unit says now; history only has it from its last state change.
    const facts = rec?.unit || transitions.find(t => t.unit)?.unit || {};
    const sessions = sessionsOf(transitions).slice(0, SESSIONS);
    // The world list often arrives after the first paint, and the name is
    // taken from it, so a later list is a change even when the unit is not.
    const sig = JSON.stringify([rec, facts, sessions, host.worlds()]);
    if (sig === drawn) return;
    drawn = sig;
    if (!rec) {
      body.replaceChildren(...row('Lifecycle', 'nothing recorded'));
      return;
    }
    const reason = reasonWord(rec.reason_code);
    keepFocus(body, () => body.replaceChildren(
      ...row('World', worldName(host.worlds(), rec.world)),
      ...row('Lifecycle', lifeChip(rec.state), reason ? ` (${reason})` : '', rec.since ? ` since ${clock(rec.since)}` : ''),
      ...row('Crew version', factText(facts.crew_version)),
      ...row('Build', factText(facts.build)),
      ...row('Server', factText(facts.server_version), facts.protocol ? `, protocol ${facts.protocol}` : ''),
      ...row('Kit revision', factText(facts.kit_rev)),
      ...row('Sessions', sessions.length ? h('ul', {}, ...sessions.map(s => h('li', { text: `${s.id}, from ${clock(s.at)}` }))) : 'none recorded'),
    ));
  }

  return {
    el: root,
    refresh,
    // Signed-in content must leave now: the next /v1/units answer may be slow,
    // and a read already in flight still carries the last session.
    clear() {
      gen++;
      drawn = '';
      msg.textContent = '';
      drain.clear();
      body.replaceChildren(...row('Lifecycle', 'Loading...'));
    },
    start(id) {
      clearInterval(timer);
      gen++;
      unit = id;
      drawn = '';
      msg.textContent = '';
      drain.clear();
      body.replaceChildren(...row('Lifecycle', 'Loading...'));
      refresh();
      timer = setInterval(() => { if (document.visibilityState === 'visible') refresh(); }, EVERY);
    },
    stop() {
      clearInterval(timer);
      gen++;
      unit = '';
    },
  };
}
