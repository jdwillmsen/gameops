// Applies the saved appearance before the first paint. A classic script, not a
// module, because modules run after the page has already been drawn.
(() => {
  const KEY = 'crew.appearance';
  const CHOICES = {
    theme: ['system', 'dark', 'light', 'contrast'],
    accent: ['blue', 'green', 'amber', 'violet', 'pink'],
    size: ['default', 'small', 'large'],
    motion: ['system', 'reduce'],
    patterns: ['off', 'on'],
  };
  const DEFAULTS = Object.fromEntries(Object.entries(CHOICES).map(([k, v]) => [k, v[0]]));

  // Anything stored that is not one of the choices is ignored.
  const clean = raw => Object.fromEntries(Object.entries(CHOICES)
    .map(([k, v]) => [k, raw && v.includes(raw[k]) ? raw[k] : DEFAULTS[k]]));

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
    if (theme === 'system') {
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
  }

  globalThis.crewTheme = { CHOICES, read, write, resolve, apply };

  if (typeof document === 'undefined' || typeof matchMedia !== 'function') return;
  const matches = q => matchMedia(q).matches;
  const paint = () => apply(document.documentElement, read(globalThis.localStorage), matches);
  paint();
  // Canvas views redraw on resize, which is also how they pick up new colours.
  const repaint = () => { paint(); dispatchEvent(new Event('resize')); };
  for (const q of ['(prefers-contrast: more)', '(prefers-color-scheme: light)']) matchMedia(q).addEventListener('change', repaint);
  addEventListener('storage', ev => { if (ev.key === KEY) repaint(); });
})();
