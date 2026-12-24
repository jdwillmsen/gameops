// WCAG AA over the console's colour tokens, and the tokens a custom theme
// writes. No DOM, so node can test it and the built-in themes are held to the
// same pairs.

const full = hex => (hex.length === 4 ? `#${[...hex.slice(1)].map(c => c + c).join('')}` : hex);
const channels = hex => {
  const n = parseInt(full(hex).slice(1), 16);
  return [n >> 16, (n >> 8) & 255, n & 255];
};

export function luminance(hex) {
  const [r, g, b] = channels(hex).map(v => (v / 255 <= 0.03928 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

export function ratio(a, b) {
  const [x, y] = [luminance(a), luminance(b)].sort((p, q) => q - p);
  return (x + 0.05) / (y + 0.05);
}

const SURFACES = ['bg', 'surface', 'panel', 'raised'];
const TEXT_ON = ['control', 'control-hover', 'hover', 'current', 'accent-bg', 'selected-bg', 'danger-bg', 'bad-bg', 'tint-green', 'tint-teal', 'tint-brown'];

// Every [foreground, background, least ratio] a theme has to meet.
export const PAIRS = [
  ...SURFACES.flatMap(bg => [...['text', 'muted', 'link', 'ok', 'warn', 'crit', 'info'].map(fg => [fg, bg, 4.5]), ['focus', bg, 3]]),
  ...TEXT_ON.map(bg => ['text', bg, 4.5]),
  ['on-status', 'crit', 4.5],
];

const HEX = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i;

// The pairs a set of token values fails, worst first. A token that is not a
// hex colour cannot be judged and is left out.
export function problems(tokens) {
  return PAIRS.filter(([fg, bg]) => HEX.test(tokens[fg] || '') && HEX.test(tokens[bg] || ''))
    .map(([fg, bg, min]) => ({ fg, bg, min, got: ratio(tokens[fg], tokens[bg]) }))
    .filter(p => p.got < p.min)
    .sort((a, b) => a.got / a.min - b.got / b.min);
}

const NAMES = { fg: { text: 'text', muted: 'dimmed text', link: 'links', ok: 'the OK colour', warn: 'the warning colour', crit: 'the critical colour', info: 'the information colour', focus: 'the focus ring', 'on-status': 'text on a status badge' }, bg: { bg: 'the background', surface: 'the panel', panel: 'the panel', raised: 'the panel' } };

export function problemText(p) {
  return `${NAMES.fg[p.fg] || p.fg} on ${NAMES.bg[p.bg] || 'a highlighted row or button'} is ${p.got.toFixed(1)}:1 and needs ${p.min}:1`;
}
