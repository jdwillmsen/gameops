// The Appearance dialog, and the token reader for code that paints outside CSS.
import './theme-boot.js';
import { h } from './dom.js';
import { openDialog } from './dialog.js';
import { createThemeSync } from './theme-sync.js';
import { PAIRS, problems, problemText } from './contrast.js';

export const themeColor = (name, fallback) => (typeof getComputedStyle === 'function' && document.documentElement
  ? getComputedStyle(document.documentElement).getPropertyValue(name).trim() : '') || fallback;

// An input of type color takes six digits only.
const hex6 = c => (/^#[0-9a-f]{3}$/i.test(c) ? `#${[...c.slice(1)].map(d => d + d).join('')}` : c).toLowerCase();

export const isLight = () => typeof document !== 'undefined' && document.documentElement?.getAttribute('data-theme') === 'light';

const LABELS = {
  theme: ['Theme', { system: 'Follow the system', dark: 'Dark', light: 'Light', contrast: 'High contrast', custom: 'Custom colours' }],
  accent: ['Accent colour', { blue: 'Blue', green: 'Green', amber: 'Amber', violet: 'Violet', pink: 'Pink' }],
  size: ['Size', { default: 'Default', small: 'Compact', large: 'Large' }],
  motion: ['Motion', { system: 'Follow the system', reduce: 'Reduced' }],
  patterns: ['Chart patterns', { off: 'Colour only', on: 'Add patterns (colour-blind safe)' }],
};

const NOTES = {
  local: 'Saved in this browser.',
  saving: 'Saving\u2026',
  saved: 'Saved to your account and in this browser.',
  browserOnly: 'Saved in this browser only. Saving to your account is not available yet.',
};

let state = { kind: 'local' };
// Set while the dialog is open: redraws it from the current choice and state.
let redraw = null;

function paint(settings) {
  globalThis.crewTheme.apply(document.documentElement, settings, q => matchMedia(q).matches);
  dispatchEvent(new Event('resize'));
}

async function request(method, settings) {
  const init = method === 'POST'
    ? { method, headers: { 'Content-Type': 'application/json', 'X-Crew-Request': '1' }, body: JSON.stringify(settings) }
    : { cache: 'no-store' };
  try {
    const res = await fetch('/v1/appearance', init);
    let data = null, json = true;
    try { data = await res.json(); } catch { json = false; }
    return { ok: res.ok, status: res.status, json, data };
  } catch {
    return { ok: false, status: 0 };
  }
}

function report(next) {
  state = next;
  const button = document.getElementById('appearance-toggle');
  // Seen with the dialog shut, since a change sent at load has none open.
  if (button) button.textContent = next.kind === 'error' ? 'Appearance (not saved)' : 'Appearance';
  redraw?.();
}

let sync = null;
function themeSync() {
  sync ??= createThemeSync({
    storage: globalThis.localStorage,
    request,
    report,
    adopt: saved => {
      const { read, write } = globalThis.crewTheme;
      const before = JSON.stringify(read(localStorage));
      write(localStorage, saved);
      const after = read(localStorage);
      // An unchanged choice is already on screen; repainting would flicker canvases.
      if (JSON.stringify(after) !== before) paint(after);
    },
  });
  return sync;
}

// The page says who is signed in, or null, whenever it finds out.
export const appearanceOperator = id => themeSync().setOperator(id);

const COLOURS = { bg: 'Background', surface: 'Panels', text: 'Text' };

// Judged on the page itself, where the tokens a custom theme does not name
// have their real values.
function unreadable(settings) {
  paint(settings);
  const names = new Set(PAIRS.flatMap(([fg, bg]) => [fg, bg]));
  return problems(Object.fromEntries([...names].map(n => [n, themeColor(`--${n}`, '')])));
}

export function openAppearance(storage = globalThis.localStorage) {
  const { CHOICES, read, write } = globalThis.crewTheme;
  const settings = read(storage);
  const selects = {};
  const inputs = {};
  let refused = '';
  // Picked colours that cannot all be read yet: shown in the pickers, never
  // saved. A theme cannot turn from dark to light in one pick.
  let draft = null;
  let draftNote = '';
  // What "start from the current theme" takes its colours from.
  let builtin = settings.theme === 'custom' ? 'system' : settings.theme;

  // Saves a choice, unless it is a custom one that could not be read.
  const choose = next => {
    const bad = next.theme === 'custom' ? unreadable(next) : [];
    if (bad.length) {
      refused = `Not saved: ${problemText(bad[0])}.`;
      if (next.colors === draft) {
        refused = '';
        draftNote = `Not saved yet: ${problemText(bad[0])}. It saves once all the colours can be read.`;
      }
      paint(read(storage));
    } else {
      if (next.colors === draft) draft = null;
      refused = '';
      write(storage, next);
      paint(next);
      themeSync().changed();
    }
    redraw?.();
  };
  // Where a first custom theme starts: the colours on screen now.
  const current = () => Object.fromEntries(Object.keys(COLOURS).map(k => [k, hex6(themeColor(`--${k}`, '#000000'))]));
  const pick = colors => {
    draft = colors;
    choose({ ...read(storage), theme: 'custom', colors });
  };
  const startOver = () => {
    paint({ ...read(storage), theme: builtin });
    pick(current());
  };
  const rows = Object.entries(LABELS).map(([key, [label, names]]) => {
    const select = h('select', {
      'aria-label': label,
      on: {
        change: ev => {
          const next = { ...read(storage), [key]: ev.target.value };
          if (key === 'theme') {
            draft = null;
            if (ev.target.value !== 'custom') builtin = ev.target.value;
          }
          if (next.theme === 'custom') next.colors ||= current();
          choose(next);
        },
      },
    }, ...CHOICES[key].map(v => h('option', { value: v, text: names[v] })));
    select.value = settings[key];
    selects[key] = select;
    return h('label', { class: 'ap-row' }, h('span', { text: label }), select);
  });
  const colourRows = Object.entries(COLOURS).map(([key, label]) => {
    inputs[key] = h('input', {
      type: 'color',
      'aria-label': `${label} colour`,
      on: { change: ev => pick({ ...(draft || read(storage).colors || current()), [key]: ev.target.value }) },
    });
    return h('label', { class: 'ap-row' }, h('span', { text: label }), inputs[key]);
  });
  const reset = h('button', { type: 'button', text: 'Start from the current theme', on: { click: startOver } });
  const problem = h('p', { class: 'ap-bad', role: 'alert' });
  const note = h('p', { class: 'ap-note', role: 'status' });
  const again = h('button', { type: 'button', text: 'Try again', on: { click: () => state.retry?.() } });
  redraw = () => {
    const now = read(storage);
    for (const [key, select] of Object.entries(selects)) select.value = now[key];
    const custom = now.theme === 'custom';
    for (const row of colourRows) row.hidden = !custom;
    reset.hidden = !custom;
    if (custom) for (const [key, input] of Object.entries(inputs)) input.value = (draft || now.colors)[key];
    problem.textContent = refused || (draft ? draftNote : '');
    // "Saved" is about the choice before the refused one, so it is left out beside the refusal.
    note.textContent = state.kind === 'error' ? `${state.text} Your choice is kept in this browser.` : problem.textContent ? '' : NOTES[state.kind];
    again.hidden = !state.retry;
  };
  redraw();
  let dialog = null;
  dialog = openDialog({
    label: 'Appearance',
    onClose: () => { redraw = null; },
    class: 'appearance',
    content: [h('h2', { text: 'Appearance' }), rows[0], ...colourRows, reset, ...rows.slice(1), problem, note, again,
      h('button', { type: 'button', text: 'Close', on: { click: () => dialog.close() } })],
  });
  return dialog;
}

if (typeof document !== 'undefined') document.getElementById?.('appearance-toggle')?.addEventListener('click', () => openAppearance());
