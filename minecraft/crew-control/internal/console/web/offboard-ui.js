import { h, keepFocus } from './kit/dom.js';
import { confirmDialog } from './kit/confirm.js';
import { CONFIRM, describe } from './offboard.js';

const EVERY = 5000;

// The drain section of the operator's panel. It polls while the panel shows a
// unit, since no stream carries why a drain is waiting.
export function initOffboard({ api, unit, visible, say }) {
  const lines = h('div', { class: 'drain-lines' });
  const buttons = h('div', { class: 'drain-actions' });
  const root = h('section', { id: 'drain', hidden: true }, h('h3', { text: 'Service' }), lines, buttons);
  let drawn = '';

  const act = async (id, action, confirm = CONFIRM[action]) => {
    if (confirm && !await confirmDialog(confirm)) return;
    const r = await api('POST', `/v1/units/${encodeURIComponent(id)}/${action}`, {});
    say(r.ok ? '' : (r.data && r.data.error) || `Failed (${r.status}).`);
    refresh();
  };

  async function refresh() {
    const id = unit();
    if (!id || !visible()) return;
    const r = await api('GET', `/v1/units/${encodeURIComponent(id)}/drain`);
    if (id !== unit()) return;
    // A server without these routes, or one still starting, offers nothing.
    const shown = describe(r.ok ? r.data : null);
    const key = JSON.stringify([id, shown]);
    if (key === drawn) return;
    drawn = key;
    root.hidden = !shown.lines.length && !shown.actions.length;
    lines.replaceChildren(...shown.lines.map(text => h('p', { text })));
    keepFocus(buttons, () => buttons.replaceChildren(...shown.actions.map(([action, label, confirm]) =>
      h('button', { type: 'button', text: label, 'data-focus-key': `drain-${action}`, class: action === 'undrain' || action === 'retry' || action === 'unpark' ? '' : 'danger', on: { click: () => act(id, action, confirm) } }))));
  }

  const timer = setInterval(refresh, EVERY);
  return {
    root,
    refresh,
    clear() { drawn = ''; root.hidden = true; },
    stop() { clearInterval(timer); },
  };
}
