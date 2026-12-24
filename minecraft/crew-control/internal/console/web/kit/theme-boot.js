// Applies the saved appearance before the first paint. A classic script, not a
// module, because modules run after the page has already been drawn.
(() => {
  const KEY = 'crew.appearance';
  const CHOICES = {
    theme: ['system', 'dark', 'light', 'contrast', 'custom'],
    accent: ['blue', 'green', 'amber', 'violet', 'pink'],
    size: ['default', 'small', 'large'],
    motion: ['system', 'reduce'],
    patterns: ['off', 'on'],
  };
  const DEFAULTS = Object.fromEntries(Object.entries(CHOICES).map(([k, v]) => [k, v[0]]));

  const HEX = /^#[0-9a-f]{6}$/;
  const COLOURS = ['bg', 'surface', 'text'];
  const colours = raw => (raw && COLOURS.every(k => HEX.test(raw[k])) ? Object.fromEntries(COLOURS.map(k => [k, raw[k]])) : null);

  // Anything stored that is not one of the choices is ignored.
  const clean = raw => {
    const out = Object.fromEntries(Object.entries(CHOICES)
      .map(([k, v]) => [k, raw && v.includes(raw[k]) ? raw[k] : DEFAULTS[k]]));
    const own = colours(raw?.colors);
    // Kept under every theme, so that picking another does not lose them.
    if (own) out.colors = own;
    else if (out.theme === 'custom') out.theme = DEFAULTS.theme;
    return out;
  };

  const channels = hex => [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16));
  const mix = (a, b, share) => {
    const to = channels(b);
    return `#${channels(a).map((v, i) => Math.round(v + (to[i] - v) * share).toString(16).padStart(2, '0')).join('')}`;
  };
  // A custom theme sits on whichever built-in theme its background is nearer,
  // which supplies every colour it does not name.
  const isDark = hex => channels(hex).reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0) < 128;

  // The tokens a custom theme overrides; none for any other theme.
  function tokens(settings) {
    const s = clean(settings);
    if (s.theme !== 'custom') return {};
    const { bg, surface, text } = s.colors;
    const raisedBy = share => mix(surface, text, share);
    return {
      bg, surface, text,
      panel: surface, raised: surface, control: surface,
      'control-hover': raisedBy(0.1), hover: raisedBy(0.06), current: raisedBy(0.14),
    };
  }
  const TOKENS = ['bg', 'surface', 'text', 'panel', 'raised', 'control', 'control-hover', 'hover', 'current'];

  function read(storage) {
    try { return clean(JSON.parse(storage.getItem(KEY))); } catch { return clean(null); }
  }

  function write(storage, settings) {
    try { storage.setItem(KEY, JSON.stringify(clean(settings))); } catch { /* private mode: the choice lasts for this page */ }
  }

  // What the page should wear, given the choice and what the OS asks for.
  function resolve(settings, matches) {
    const s = clean(settings);
    let theme = s.theme;
    if (theme === 'custom') {
      theme = isDark(s.colors.bg) ? 'dark' : 'light';
    } else if (theme === 'system') {
      theme = matches('(prefers-contrast: more)') ? 'contrast' : matches('(prefers-color-scheme: light)') ? 'light' : 'dark';
    }
    return {
      'data-theme': theme === 'light' ? 'light' : 'dark',
      'data-contrast': theme === 'contrast' ? 'more' : '',
      'data-accent': s.accent === 'blue' ? '' : s.accent,
      'data-size': s.size === 'default' ? '' : s.size,
      'data-motion': s.motion === 'reduce' ? 'reduce' : '',
      'data-texture': s.patterns === 'on' ? 'on' : '',
    };
  }

  function apply(root, settings, matches) {
    for (const [name, value] of Object.entries(resolve(settings, matches))) {
      if (value) root.setAttribute(name, value);
      else root.removeAttribute(name);
    }
    const own = tokens(settings);
    for (const name of TOKENS) {
      if (own[name]) root.style?.setProperty(`--${name}`, own[name]);
      else root.style?.removeProperty(`--${name}`);
    }
  }

  globalThis.crewTheme = { CHOICES, TOKENS, read, write, resolve, tokens, apply };

  if (typeof document === 'undefined' || typeof matchMedia !== 'function') return;
  const matches = q => matchMedia(q).matches;
  const paint = () => apply(document.documentElement, read(globalThis.localStorage), matches);
  paint();
  // Canvas views redraw on resize, which is also how they pick up new colours.
  const repaint = () => { paint(); dispatchEvent(new Event('resize')); };
  for (const q of ['(prefers-contrast: more)', '(prefers-color-scheme: light)']) matchMedia(q).addEventListener('change', repaint);
  addEventListener('storage', ev => { if (ev.key === KEY) repaint(); });
})();
