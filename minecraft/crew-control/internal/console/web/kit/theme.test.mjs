import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import './theme-boot.js';
import { PAIRS, problems, problemText, ratio } from './contrast.js';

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
const dark = block(':root');
const themes = {
  dark,
  light: { ...dark, ...block(':root[data-theme="light"]') },
  contrast: { ...dark, ...block(':root[data-contrast="more"][data-theme]') },
};

test('every built-in theme reads at WCAG AA', () => {
  const low = Object.entries(themes).flatMap(([theme, tokens]) => {
    assert.deepEqual(PAIRS.filter(([fg, bg]) => !tokens[fg] || !tokens[bg]), [], theme);
    return problems(tokens).map(p => `${theme}: ${problemText(p)}`);
  });
  assert.deepEqual(low, []);
});

const sheet = name => readFileSync(new URL(name, import.meta.url), 'utf8');
const painted = (file, selector, property) => {
  const found = sheet(file).match(new RegExp(`\n${selector.replace('.', '\\.')} \\{[^}]*?[;{ ]${property}: var\\(--([\\w-]+)\\)`));
  assert.ok(found, `${selector} ${property}`);
  return found[1];
};

const chartTokens = selector => {
  const text = sheet('../charts/charts.css');
  const at = text.indexOf(`\n${selector} {`);
  assert.ok(at >= 0, selector);
  return Object.fromEntries([...text.slice(at, text.indexOf('\n}', at)).matchAll(/--([\w-]+):\s*(#[0-9a-f]+)/gi)].map(m => [m[1], m[2]]));
};

test('an item count reads on its slot in every built-in theme', () => {
  const ink = painted('../detail.css', '.dt-count', 'color');
  for (const [theme, tokens] of Object.entries(themes)) {
    assert.ok(ratio(tokens[ink], tokens.raised) >= 4.5, `${theme}: ${tokens[ink]} on ${tokens.raised}`);
  }
});

test('chart labels read on the chart surface in every built-in theme', () => {
  const ink = painted('../charts/charts.css', '.cc-tick', 'fill');
  const light = chartTokens('.cc-root');
  const charts = { light, dark: chartTokens('[data-theme="dark"] .cc-root,\n.cc-root[data-theme="dark"]') };
  // High contrast is painted as dark, with the chart's dark tokens.
  for (const [theme, tokens] of [['light', charts.light], ['dark', charts.dark], ['contrast', charts.dark]]) {
    const got = ratio(tokens[ink], tokens['cc-surface']);
    assert.ok(got >= 4.5, `${theme}: ${tokens[ink]} on ${tokens['cc-surface']} is ${got.toFixed(2)}`);
  }
});

test('every accent keeps button text readable', () => {
  for (const accent of ['green', 'amber', 'violet', 'pink']) {
    const darkAccent = block(`:root[data-accent="${accent}"]`);
    const lightAccent = block(`:root[data-theme="light"][data-accent="${accent}"]`);
    assert.ok(ratio(themes.dark.text, darkAccent['accent-bg']) >= 4.5, `dark ${accent}`);
    assert.ok(ratio(themes.light.text, lightAccent['accent-bg']) >= 4.5, `light ${accent}`);
  }
});

// ---- custom theme ----

const own = colors => ({ theme: 'custom', colors });
const night = { bg: '#101418', surface: '#1a2028', text: '#e6e6e6' };

test('a custom theme is kept, and one with unusable colours falls back', () => {
  const s = store();
  write(s, own(night));
  assert.deepEqual(read(s).colors, night);
  assert.equal(read(s).theme, 'custom');
  for (const colors of [undefined, { ...night, text: 'red' }, { bg: night.bg }]) {
    assert.equal(read(store({ 'crew.appearance': JSON.stringify(own(colors)) })).theme, 'system');
  }
  write(s, { theme: 'dark', colors: night });
  assert.deepEqual(read(s).colors, night, 'another theme keeps them for later');
});

test('a custom theme sits on the built-in theme nearest its background', () => {
  assert.equal(resolve(own(night), os())['data-theme'], 'dark');
  assert.equal(resolve(own({ bg: '#faf7f0', surface: '#ffffff', text: '#1a1a1a' }), os())['data-theme'], 'light');
});

test('custom colours are written as tokens and taken away again', () => {
  const style = {};
  const root = { setAttribute() {}, removeAttribute() {}, style: { setProperty: (k, v) => { style[k] = v; }, removeProperty: k => { delete style[k]; } } };
  apply(root, own(night), os());
  assert.equal(style['--bg'], night.bg);
  assert.equal(style['--text'], night.text);
  apply(root, { theme: 'dark', colors: night }, os());
  assert.deepEqual(style, {});
});

test('a readable custom theme passes and an unreadable one says which pair fails', () => {
  const { tokens } = globalThis.crewTheme;
  assert.deepEqual(problems({ ...dark, ...tokens(own(night)) }), []);
  const bad = problems({ ...dark, ...tokens(own({ ...night, text: '#333333' })) });
  assert.ok(bad.length);
  assert.match(problemText(bad[0]), /^text on .* needs 4\.5:1$/);
});
