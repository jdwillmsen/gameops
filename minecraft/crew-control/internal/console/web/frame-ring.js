// An iframe never matches :focus while its own document holds the keyboard, so
// the ring is driven from that document. A pointer press is not ringed, as
// :focus-visible would not ring it.

// win is the frame's window, el what carries the ring; focused says the frame
// already holds the keyboard.
export function ringFrame(win, el, focused = false) {
  let pointer = false;
  const ring = on => el.classList.toggle('kb-focus', on);
  win.addEventListener('pointerdown', () => { pointer = true; ring(false); }, true);
  win.addEventListener('keydown', ev => { if (ev.key === 'Tab') ring(true); });
  win.addEventListener('focus', () => ring(!pointer));
  win.addEventListener('blur', () => { pointer = false; ring(false); });
  if (focused) ring(true);
}
