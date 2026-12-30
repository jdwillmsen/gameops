package config

import (
	"maps"
	"strings"
	"testing"
)

func TestSharedChestsAreOffByDefault(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SharedChests || cfg.Protect != nil {
		t.Errorf("shared %v, protect %v", cfg.SharedChests, cfg.Protect)
	}
}

func TestSharedChestsReadWhatTheUnitKeeps(t *testing.T) {
	setRequired(t)
	t.Setenv("CONTROL_URL", "http://control.invalid")
	t.Setenv("CONTROL_TOKEN", "t")
	t.Setenv("CREW_SHARED_CHESTS", "true")
	t.Setenv("CREW_PROTECT", " coal=16, bread=8 ")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.SharedChests || !maps.Equal(cfg.Protect, map[string]int{"coal": 16, "bread": 8}) {
		t.Errorf("shared %v, protect %v", cfg.SharedChests, cfg.Protect)
	}
}

// Each of these would leave the operator thinking stock is protected when it
// is not.
func TestSharedChestsRefuseWhatWouldProtectNothing(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"CREW_SHARED_CHESTS": {"CREW_SHARED_CHESTS": "true"},
		"CREW_PROTECT":       {"CREW_PROTECT": "coal=16"},
	} {
		setRequired(t)
		for k, v := range env {
			t.Setenv(k, v)
		}
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%v: err = %v", env, err)
		}
		t.Setenv(name, "")
	}
	for _, bad := range []string{"coal", "coal=0", "coal=many", "Coal=1", "coal=1,coal=2", "coal=99999"} {
		setRequired(t)
		t.Setenv("CONTROL_URL", "http://control.invalid")
		t.Setenv("CONTROL_TOKEN", "t")
		t.Setenv("CREW_SHARED_CHESTS", "true")
		t.Setenv("CREW_PROTECT", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CREW_PROTECT") {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
}
