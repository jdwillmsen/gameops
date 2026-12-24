package arena

import "context"

func (d *Director) unitTotals() (map[string]UnitDamage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), damageReadTimeout)
	defer cancel()
	return d.Units.Totals(ctx, d.Warriors)
}

// countDeathsFromUnits replaces the director's count, which both misses quick
// repeat deaths and infers ones that never happened, with the units' own. It
// does so only if every unit was on one connection for the whole run: a
// restarted unit counts from zero again, and may have climbed past where it
// started, so the numbers alone cannot show it.
func (d *Director) countDeathsFromUnits(result *Result) {
	after, err := d.unitTotals()
	if err != nil {
		d.logf("arena: the units' death counts are unreadable: %v", err)
	}
	total := 0
	for _, name := range d.Warriors {
		was, hadBefore := d.deathsBefore[name]
		now, hasNow := after[name]
		if !hadBefore || !hasNow || was.SessionID == "" || now.SessionID != was.SessionID || now.Deaths < was.Deaths {
			result.DeathsSource = "director"
			d.logf("arena: %s's unit was not on one connection for the whole run; keeping the director's death count", name)
			return
		}
		total += int(now.Deaths - was.Deaths)
	}
	result.WarriorDeaths, result.DeathsSource = total, "units"
}
