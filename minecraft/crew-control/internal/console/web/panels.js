// The Jobs and Squads panels sit beside the view rather than over it, so
// Escape is theirs only after every layer drawn on top has had it.

// panels: [{ el, ... }], the one Escape should close first at the end.
// target is where the key was pressed; with insideOnly, only the panel that
// holds it answers.
export function panelToClose(panels, target, insideOnly = false, id = '') {
  const open = panels.filter(p => !p.el.hidden);
  const eligible = id ? open.filter(p => p.id === id) : open;
  return eligible.find(p => p.el.contains(target)) || (insideOnly ? null : eligible[eligible.length - 1] || null);
}

export function closePanel(ev, panels, active, insideOnly = false, id = '') {
  // Escape that cancels an IME composition belongs to the field; some engines
  // report it only as keyCode 229.
  if (ev.defaultPrevented || ev.isComposing || ev.keyCode === 229) return false;
  const panel = panelToClose(panels, ev.target, insideOnly, id);
  if (!panel) return false;
  const held = panel.el.contains(active);
  panel.close();
  if (held) panel.toggle.focus();
  return true;
}
