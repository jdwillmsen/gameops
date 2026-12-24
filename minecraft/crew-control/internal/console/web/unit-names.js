// The names of retired units. The status stream carries only declared ones,
// while history, the timeline and replay reach further back.
export function createUnitNames(api) {
  const names = new Map();
  let pending = null;
  return {
    of: id => names.get(id) || '',
    // A failed read keeps what is known; the next view to load asks again.
    load() {
      pending ||= api('GET', '/v1/units?include_retired=true').then(r => {
        if (!r.ok || !Array.isArray(r.data)) return;
        for (const u of r.data) if (u.state === 'retired' && u.name) names.set(u.id, u.name);
      }).finally(() => { pending = null; });
      return pending;
    },
  };
}
