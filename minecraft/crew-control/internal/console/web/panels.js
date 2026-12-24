// The Jobs and Squads panels sit beside the view rather than over it, so
// Escape is theirs only after every layer drawn on top has had it.

// panels: [{ el, ... }], the one Escape should close first at the end.
// target is where the key was pressed; with insideOnly, only the panel that
// holds it answers.
export function panelToClose(panels, target, insideOnly = false) {
  const open = panels.filter(p => !p.el.hidden);
  return open.find(p => p.el.contains(target)) || (insideOnly ? null : open[open.length - 1] || null);
}
