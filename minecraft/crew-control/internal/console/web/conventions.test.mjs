import test from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = dirname(fileURLToPath(import.meta.url));

function files(dir, ext, skip = () => false) {
  return readdirSync(join(root, dir)).filter(f => f.endsWith(ext) && !skip(f)).map(f => join(dir, f));
}
const read = f => readFileSync(join(root, f), 'utf8');

// SVG builders are separate helpers and not covered here; this is the HTML builder.
test('no view defines its own element builder; they use kit/dom.js', () => {
  const views = [...files('.', '.js'), ...files('graph', '.js', f => f.endsWith('fake-dom.mjs'))];
  const own = /\bfunction el\(|\b(?:const|let) el\s*=/;
  assert.deepEqual(views.filter(f => own.test(read(f))), []);
});

// Themes restate the tokens, so a colour written anywhere else would not follow
// them. Charts keep their own validated tokens in charts.css.
test('view stylesheets take every colour from a token', () => {
  const sheets = [...files('.', '.css'), 'graph/graph.css', 'graph/ledger.css', ...files('kit', '.css')];
  const literals = f => read(f)
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/--[\w-]+\s*:[^;{}]*/g, '')
    .match(/[:,( ]#(?:[0-9a-f]{8}|[0-9a-f]{6}|[0-9a-f]{3,4})(?![\w-])[^{}\n]*[;}]|(?:rgba?|hsla?)\(/gi) || [];
  assert.deepEqual(sheets.flatMap(f => literals(f).map(l => `${f} ${l}`)), []);
});

// confirmDialog returns a Promise, which is always truthy: a call site that
// forgets the await would act on every answer, Cancel included.
test('every confirmDialog call site awaits the answer', () => {
  const calls = [...files('.', '.js')].flatMap(f => read(f).split('\n').filter(l => /confirmDialog\(/.test(l) && !/import /.test(l)).map(l => [f, l]));
  assert.ok(calls.length >= 2);
  assert.deepEqual(calls.filter(([, l]) => !/await confirmDialog\(/.test(l)), []);
});

// The four states have one wording and one set of roles, built by kit/states.js;
// a view that hands kit/table.js its messages is left out.
test('no view words its own loading or sign-in state', () => {
  const views = [...files('.', '.js', f => f.startsWith('signin')), ...files('graph', '.js', f => f.endsWith('fake-dom.mjs') || f === 'demo.js')];
  const own = /'(?:loading|Reading)[^']*(?:…|\.\.\.)'|`(?:loading|Reading)[^`]*(?:…|\.\.\.)`|'Sign in (?:as|to) (?:see|replay)[^']*'\s*\}/;
  assert.deepEqual(views.filter(f => own.test(read(f)) && !read(f).includes('kit/table.js')), []);
});

// The theme is set once on the page; a view that pins its own would ignore it.
test('no view pins its own theme', () => {
  const views = [...files('.', '.js'), ...files('graph', '.js', f => f === 'demo.js' || f.endsWith('fake-dom.mjs'))];
  assert.deepEqual(views.filter(f => /setAttribute\('data-theme'/.test(read(f))), []);
});

test('the sign-in script imports no name it does not use', () => {
  const source = read('signin.js');
  const body = source.replace(/^import\b[^;]*;/gm, '');
  const names = [...source.matchAll(/^import\s*\{([^}]*)\}/gm)].flatMap(m => m[1].split(',').map(n => n.trim()).filter(Boolean));
  assert.deepEqual(names.filter(n => !body.includes(n)), []);
});
