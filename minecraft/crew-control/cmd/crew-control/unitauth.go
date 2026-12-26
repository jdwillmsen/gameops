package main

import (
	"maps"
	"slices"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/internal/unitauth"
)

// unitAuthFor reads which tokens the unit routes accept: the shared one, those
// derived from the keys in keysDir, both during the change from one to the
// other, or none. Nothing it logs holds a token or a key.
func unitAuthFor(shared, keysDir string, units roster.View, log *logging.Logger) *unitauth.Auth {
	var keys map[string]unitauth.Keys
	if keysDir != "" {
		var err error
		if keys, err = unitauth.LoadKeys(keysDir); err != nil {
			log.Error("unit_keys_unreadable", logging.Fields{"error": err.Error()})
		}
		log.Info("unit_keys_loaded", logging.Fields{"worlds": slices.Sorted(maps.Keys(keys))})
	}
	auth := unitauth.New(unitauth.Config{
		Shared: shared,
		Keys:   keys,
		Declared: func(id string) (string, string, bool) {
			u, ok := units.Get(id)
			return u.World, u.Squad, ok
		},
		SquadInWorld: func(squad, world string) bool {
			found := false
			for _, u := range units.Units() {
				if u.Squad != squad {
					continue
				}
				if u.World != world {
					return false
				}
				found = true
			}
			return found
		},
		OnUse: func(unit string, kind unitauth.Kind) {
			log.Info("unit_token_kind", logging.Fields{"unit": unit, "kind": string(kind)})
		},
	})
	if !auth.Enabled() {
		log.Warn("work_token_unset", logging.Fields{"effect": "unit work routes are not registered"})
	}
	return auth
}
