import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { installDom, all } from '../graph/fake-dom.mjs';

const css = readFileSync(new URL('../console.css', import.meta.url), 'utf8');
const block = selector => {
  const at = css.indexOf(`\n${selector} {`);
  return Object.fromEntries([...css.slice(at, css.indexOf('\n}', at)).matchAll(/(--[\w-]+):\s*(#[0-9a-f]+)/gi)].map(m => [m[1], m[2]]));
};
const DARK = block(':root');
const LIGHT = { ...DARK, ...block(':root[data-theme="light"]') };

const { doc } = installDom();
const root = doc.createElement('html');
root.style = { setProperty(k, v) { this[k] = v; }, removeProperty(k) { delete this[k]; } };
doc.documentElement = root;
doc.getElementById = () => null;
// What the stylesheet and the inline tokens would compute to.
globalThis.getComputedStyle = el => ({ getPropertyValue: name => el.style[name] ?? (el.getAttribute('data-theme') === 'light' ? LIGHT : DARK)[name] ?? '' });
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.dispatchEvent = () => {};
globalThis.addEventListener = () => {};
const kept = {};
const storage = { getItem: k => kept[k] ?? null, setItem: (k, v) => { kept[k] = v; }, removeItem: k => { delete kept[k]; } };
globalThis.localStorage = storage;

await import('./theme-boot.js');
const { openAppearance } = await import('./theme.js');

const night = { bg: '#101418', surface: '#1a2028', text: '#e6e6e6' };
const day = { bg: '#faf7f0', surface: '#ffffff', text: '#1a1a1a' };
const LABEL = { bg: 'Background colour', surface: 'Panels colour', text: 'Text colour' };

function open(colors, theme = 'custom') {
  storage.setItem('crew.appearance', JSON.stringify({ theme, colors }));
  const { card, close } = openAppearance(storage);
  const field = label => all(card, n => n.getAttribute('aria-label') === label)[0];
  const change = (el, value) => { el.value = value; el.dispatch('change'); };
  return {
    card, close,
    field,
    pick: key => value => change(field(LABEL[key]), value),
    theme: value => change(field('Theme'), value),
    reset: () => all(card, n => n.textContent === 'Start from the current theme' && n.tag === 'button')[0].click(),
    message: () => all(card, n => n.className === 'ap-bad')[0].textContent,
    note: () => all(card, n => n.className === 'ap-note')[0].textContent,
    saved: () => globalThis.crewTheme.read(storage).colors,
  };
}

for (const [name, from, to, base] of [['dark to light', night, day, 'light'], ['light to dark', day, night, 'dark']]) {
  test(`a saved custom theme can be turned from ${name}`, () => {
    const d = open(from);
    d.pick('bg')(to.bg);
    assert.match(d.message(), /^Not saved yet: .* needs 4\.5:1\. /);
    assert.equal(d.field(LABEL.bg).value, to.bg, 'the refused pick stays in the picker');
    assert.deepEqual(d.saved(), from);
    assert.equal(root.style['--bg'], from.bg, 'the page keeps the saved colours');
    d.pick('surface')(to.surface);
    d.pick('text')(to.text);
    assert.equal(d.message(), '');
    assert.deepEqual(d.saved(), to);
    assert.equal(root.style['--bg'], to.bg);
    assert.equal(root.getAttribute('data-theme') ?? 'dark', base);
    d.close();
  });
}

test('starting from the current theme replaces the colours with that theme\'s', () => {
  const d = open(night, 'light');
  d.theme('custom');
  assert.deepEqual(d.saved(), night, 'picking Custom brings the saved colours back');
  d.pick('text')('#111111');
  d.reset();
  assert.equal(d.message(), '');
  assert.deepEqual(d.saved(), { bg: LIGHT['--bg'], surface: LIGHT['--surface'], text: LIGHT['--text'] });
  assert.equal(root.getAttribute('data-theme'), 'light');
  assert.equal(d.field(LABEL.text).value, d.saved().text);
  d.close();
});

test('a refused colour is not also reported as saved', () => {
  const d = open(night);
  assert.equal(d.note(), 'Saved in this browser.');
  d.pick('text')('#222222');
  assert.match(d.message(), /^Not saved yet: /);
  assert.equal(d.note(), '');
  d.pick('text')(night.text);
  assert.equal(d.message(), '');
  assert.equal(d.note(), 'Saved in this browser.');
  d.close();
});
