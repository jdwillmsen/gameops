import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import './theme-boot.js';

const { read, write, resolve, apply } = globalThis.crewTheme;
const os = (...on) => q => on.includes(q);
const store = (init = {}) => ({ getItem: k => init[k] ?? null, setItem: (k, v) => { init[k] = v; } });

test('a saved choice comes back, and junk falls back to the defaults', () => {
  const s = store();
  write(s, { theme: 'light', accent: 'green', size: 'large', motion: 'reduce', patterns: 'on' });
  assert.deepEqual(read(s), { theme: 'light', accent: 'green', size: 'large', motion: 'reduce', patterns: 'on' });
  const junk = read(store({ 'crew.appearance': '{"theme":"neon","accent":7}' }));
  assert.equal(junk.theme, 'system');
  assert.equal(junk.accent, 'blue');
  assert.equal(read(store({ 'crew.appearance': 'not json' })).theme, 'system');
  assert.equal(read({ getItem: () => { throw new Error('blocked'); } }).theme, 'system');
});

test('system follows the OS, and a choice overrides it', () => {
  assert.equal(resolve({ theme: 'system' }, os())['data-theme'], 'dark');
  assert.equal(resolve({ theme: 'system' }, os('(prefers-color-scheme: light)'))['data-theme'], 'light');
  assert.equal(resolve({ theme: 'system' }, os('(prefers-contrast: more)'))['data-contrast'], 'more');
  assert.equal(resolve({ theme: 'dark' }, os('(prefers-color-scheme: light)'))['data-theme'], 'dark');
});

test('apply sets the chosen attributes and removes the default ones', () => {
  const attrs = { 'data-accent': 'pink' };
  const root = { setAttribute: (k, v) => { attrs[k] = v; }, removeAttribute: k => { delete attrs[k]; } };
  apply(root, { theme: 'contrast', patterns: 'on' }, os());
  assert.deepEqual(attrs, { 'data-theme': 'dark', 'data-contrast': 'more', 'data-texture': 'on' });
});

// ---- contrast of the built-in themes ----

const css = readFileSync(new URL('../console.css', import.meta.url), 'utf8');
const block = selector => {
  const at = css.indexOf(`\n${selector} {`);
  assert.ok(at >= 0, selector);
  return Object.fromEntries([...css.slice(at, css.indexOf('\n}', at)).matchAll(/--([\w-]+):\s*(#[0-9a-f]+)/gi)].map(m => [m[1], m[2]]));
};
const full = hex => (hex.length === 4 ? `#${[...hex.slice(1)].map(c => c + c).join('')}` : hex);
const lum = hex => {
  const n = parseInt(full(hex).slice(1), 16);
  const [r, g, b] = [n >> 16, (n >> 8) & 255, n & 255].map(v => (v / 255 <= 0.03928 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
const ratio = (a, b) => { const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p); return (x + 0.05) / (y + 0.05); };

const dark = block(':root');
const themes = {
  dark,
  light: { ...dark, ...block(':root[data-theme="light"]') },
  contrast: { ...dark, ...block(':root[data-contrast="more"][data-theme]') },
};

test('every built-in theme reads at WCAG AA', () => {
  const low = [];
  const need = (theme, fg, bg, min) => {
    const t = themes[theme];
    const got = ratio(t[fg], t[bg]);
    if (got < min) low.push(`${theme}: --${fg} on --${bg} is ${got.toFixed(2)}`);
  };
  for (const theme of Object.keys(themes)) {
    for (const bg of ['bg', 'surface', 'panel', 'raised']) {
      for (const fg of ['text', 'muted', 'link', 'ok', 'warn', 'crit', 'info']) need(theme, fg, bg, 4.5);
      need(theme, 'focus', bg, 3);
    }
    for (const bg of ['control', 'control-hover', 'hover', 'current', 'accent-bg', 'selected-bg', 'danger-bg', 'bad-bg', 'tint-green', 'tint-teal', 'tint-brown']) need(theme, 'text', bg, 4.5);
    need(theme, 'on-status', 'crit', 4.5);
  }
  assert.deepEqual(low, []);
});

test('every accent keeps button text readable', () => {
  for (const accent of ['green', 'amber', 'violet', 'pink']) {
    const darkAccent = block(`:root[data-accent="${accent}"]`);
    const lightAccent = block(`:root[data-theme="light"][data-accent="${accent}"]`);
    assert.ok(ratio(themes.dark.text, darkAccent['accent-bg']) >= 4.5, `dark ${accent}`);
    assert.ok(ratio(themes.light.text, lightAccent['accent-bg']) >= 4.5, `light ${accent}`);
  }
});
