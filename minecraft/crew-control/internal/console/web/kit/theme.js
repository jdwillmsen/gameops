// The Appearance dialog, and the token reader for code that paints outside CSS.
import './theme-boot.js';
import { h } from './dom.js';
import { openDialog } from './dialog.js';

export const themeColor = (name, fallback) => (typeof getComputedStyle === 'function' && document.documentElement
  ? getComputedStyle(document.documentElement).getPropertyValue(name).trim() : '') || fallback;

export const isLight = () => typeof document !== 'undefined' && document.documentElement?.getAttribute('data-theme') === 'light';

const LABELS = {
  theme: ['Theme', { system: 'Follow the system', dark: 'Dark', light: 'Light', contrast: 'High contrast' }],
  accent: ['Accent colour', { blue: 'Blue', green: 'Green', amber: 'Amber', violet: 'Violet', pink: 'Pink' }],
  size: ['Size', { default: 'Default', small: 'Compact', large: 'Large' }],
  motion: ['Motion', { system: 'Follow the system', reduce: 'Reduced' }],
  patterns: ['Chart patterns', { off: 'Colour only', on: 'Add patterns (colour-blind safe)' }],
};

export function openAppearance(storage = globalThis.localStorage) {
  const { CHOICES, read, write, apply } = globalThis.crewTheme;
  let settings = read(storage);
  const rows = Object.entries(LABELS).map(([key, [label, names]]) => {
    const select = h('select', {
      'aria-label': label,
      on: {
        change: ev => {
          settings = { ...settings, [key]: ev.target.value };
          write(storage, settings);
          apply(document.documentElement, settings, q => matchMedia(q).matches);
          dispatchEvent(new Event('resize'));
        },
      },
    }, ...CHOICES[key].map(v => h('option', { value: v, text: names[v] })));
    select.value = settings[key];
    return h('label', { class: 'ap-row' }, h('span', { text: label }), select);
  });
  let dialog = null;
  dialog = openDialog({
    label: 'Appearance',
    class: 'appearance',
    content: [h('h2', { text: 'Appearance' }), ...rows, h('p', { class: 'ap-note', text: 'Saved in this browser.' }),
      h('button', { type: 'button', text: 'Close', on: { click: () => dialog.close() } })],
  });
  return dialog;
}

if (typeof document !== 'undefined') document.getElementById?.('appearance-toggle')?.addEventListener('click', () => openAppearance());
