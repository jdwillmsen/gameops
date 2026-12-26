package config

import (
	"strings"
	"testing"
)

func setRequired(t *testing.T) {
	t.Helper()
	t.Setenv("MC_HOST", "example.invalid")
	t.Setenv("MC_USERNAME", "crew")
}

func TestLoadAppliesDefaults(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Port != 19132 || cfg.ViewDistance != 8 || cfg.AuthCacheDir != "/data/auth" ||
		cfg.ReconnectMinMs != 5000 || cfg.ReconnectMaxMs != 300000 {
		t.Errorf("defaults = %+v", cfg)
	}
}

func TestLoadRequiresHostAndUsername(t *testing.T) {
	for _, name := range []string{"MC_HOST", "MC_USERNAME"} {
		t.Run(name, func(t *testing.T) {
			setRequired(t)
			t.Setenv(name, "  ")
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("err = %v, want one naming %s", err, name)
			}
		})
	}
}

// The status API serves positions. Exposing it on every interface must be a
// choice someone writes down, not what an unset variable does.
func TestStatusAddrDefaultsToLoopback(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.StatusAddr != "127.0.0.1:8080" {
		t.Errorf("StatusAddr = %q, want 127.0.0.1:8080", cfg.StatusAddr)
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	cases := map[string]string{
		"MC_VIEW_DISTANCE": "256",
		"MC_PORT":          "70000",
		"STATUS_ADDR":      "8080",
		"IDLE_RADIUS":      "0",
		"IDLE_WANDER":      "maybe",
		"DEFEND":           "sometimes",
		"EAT":              "yes please",
		"KIT_CHEST":        "1,2",
		"KIT_FOOD":         "0",
		"HOME_POS":         "1,2",
		"NIGHT_SHELTER":    "dusk",
		"CREW_ROLE":        "wizard",
		"CREW_SQUAD":       "9lives",
		"RETREAT_HEALTH":   "0",
		"EMERGENCY_HEALTH": "21",
		"REST_BELOW":       "-1",
		"TASK_MIN_HEALTH":  "half",
		"TASK_MIN_FOOD":    "21",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			setRequired(t)
			t.Setenv(name, value)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("%s=%s: err = %v, want one naming %s", name, value, err, name)
			}
		})
	}
}

func TestLoadParsesTheVitalsThresholds(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := [5]int{cfg.RetreatHealth, cfg.EmergencyHealth, cfg.RestBelow, cfg.TaskMinHealth, cfg.TaskMinFood}; got != [5]int{6, 4, 10, 12, 16} {
		t.Errorf("defaults = %v, want [6 4 10 12 16]", got)
	}
	for name, value := range map[string]string{"RETREAT_HEALTH": "8", "EMERGENCY_HEALTH": "0", "REST_BELOW": "0", "TASK_MIN_HEALTH": "0", "TASK_MIN_FOOD": "0"} {
		t.Setenv(name, value)
	}
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := [5]int{cfg.RetreatHealth, cfg.EmergencyHealth, cfg.RestBelow, cfg.TaskMinHealth, cfg.TaskMinFood}; got != [5]int{8, 0, 0, 0, 0} {
		t.Errorf("overrides = %v, want [8 0 0 0 0]", got)
	}
}

func TestTaskMinFoodStopsShortOfAFullUnit(t *testing.T) {
	for value, ok := range map[string]bool{"18": true, "19": true, "20": false, "21": false} {
		t.Run(value, func(t *testing.T) {
			setRequired(t)
			t.Setenv("TASK_MIN_FOOD", value)
			_, err := Load()
			if (err == nil) != ok {
				t.Errorf("TASK_MIN_FOOD=%s: err = %v, want ok=%v", value, err, ok)
			}
		})
	}
}

// The reflex's rest, top-up meal and golden apple are defaults for workers; a
// warrior has its own rules, so they start off for one.
func TestWarriorsStartWithTheWorkerVitalsOff(t *testing.T) {
	for _, tc := range []struct {
		role string
		want [5]int
	}{
		{"", [5]int{6, 4, 10, 12, 16}},
		{"vanguard", [5]int{6, 0, 0, 0, 0}},
		{"striker", [5]int{6, 0, 0, 0, 0}},
		{"ranger", [5]int{6, 0, 0, 0, 0}},
	} {
		t.Run("role="+tc.role, func(t *testing.T) {
			setRequired(t)
			t.Setenv("CREW_ROLE", tc.role)
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if got := [5]int{cfg.RetreatHealth, cfg.EmergencyHealth, cfg.RestBelow, cfg.TaskMinHealth, cfg.TaskMinFood}; got != tc.want {
				t.Errorf("vitals = %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("a variable turns one back on for a warrior", func(t *testing.T) {
		setRequired(t)
		t.Setenv("CREW_ROLE", "vanguard")
		t.Setenv("REST_BELOW", "8")
		t.Setenv("EMERGENCY_HEALTH", "3")
		cfg, err := Load()
		if err != nil || cfg.RestBelow != 8 || cfg.EmergencyHealth != 3 || cfg.TaskMinHealth != 0 {
			t.Errorf("cfg = %d/%d/%d, err %v", cfg.RestBelow, cfg.EmergencyHealth, cfg.TaskMinHealth, err)
		}
	})
}

func TestLoadParsesTheWarriorRole(t *testing.T) {
	for _, role := range []string{"", "vanguard", "striker", "ranger"} {
		t.Run("role="+role, func(t *testing.T) {
			setRequired(t)
			t.Setenv("CREW_ROLE", role)
			cfg, err := Load()
			if err != nil {
				t.Fatalf("CREW_ROLE=%q: %v", role, err)
			}
			if string(cfg.Role) != role {
				t.Errorf("Role = %q, want %q", cfg.Role, role)
			}
			if cfg.Role.IsWarrior() != (role != "") || cfg.Role.IsBuilder() {
				t.Errorf("Role %q: IsWarrior=%v IsBuilder=%v", role, cfg.Role.IsWarrior(), cfg.Role.IsBuilder())
			}
		})
	}
}

// A builder role is a different kind of unit, not a fifth warrior: it never
// takes the warrior path or a squad, whatever CREW_SQUAD says.
func TestLoadParsesTheBuilderRoles(t *testing.T) {
	for _, role := range []string{"mender", "builder"} {
		t.Run(role, func(t *testing.T) {
			setRequired(t)
			t.Setenv("CREW_ROLE", role)
			t.Setenv("CREW_LAB", "true")
			cfg, err := Load()
			if err != nil {
				t.Fatalf("CREW_ROLE=%q: %v", role, err)
			}
			if string(cfg.Role) != role || !cfg.Role.IsBuilder() || cfg.Role.IsWarrior() {
				t.Errorf("Role %q: IsBuilder=%v IsWarrior=%v", cfg.Role, cfg.Role.IsBuilder(), cfg.Role.IsWarrior())
			}
			if cfg.Squad != "" {
				t.Errorf("Squad = %q, want none for a builder", cfg.Squad)
			}
			if !cfg.Lab {
				t.Error("Lab = false, want true")
			}
		})
	}
}

func TestLoadRefusesABuilderOffTheLab(t *testing.T) {
	for _, lab := range []string{"", "false", "yes"} {
		t.Run("lab="+lab, func(t *testing.T) {
			setRequired(t)
			t.Setenv("CREW_ROLE", "mender")
			t.Setenv("CREW_LAB", lab)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), "CREW_LAB") {
				t.Fatalf("err = %v, want one naming CREW_LAB", err)
			}
		})
	}
}

func TestLoadLetsAWarriorRunOffTheLab(t *testing.T) {
	setRequired(t)
	t.Setenv("CREW_ROLE", "ranger")
	if cfg, err := Load(); err != nil || cfg.Lab {
		t.Fatalf("Load = Lab %v, %v; want a warrior unaffected by CREW_LAB", cfg.Lab, err)
	}
}

func TestLoadNamesAllFiveRolesWhenRefusing(t *testing.T) {
	setRequired(t)
	t.Setenv("CREW_ROLE", "wizard")
	_, err := Load()
	if err == nil {
		t.Fatal("want an error")
	}
	for _, r := range []string{"vanguard", "striker", "ranger", "mender", "builder"} {
		if !strings.Contains(err.Error(), r) {
			t.Errorf("err = %q, want it to name %s", err, r)
		}
	}
}

// A warrior joins a squad without being told which one: the default is the
// design's first squad, so three warriors with no CREW_SQUAD still meet.
func TestLoadDefaultsAWarriorsSquadToAlpha(t *testing.T) {
	setRequired(t)
	t.Setenv("CREW_ROLE", "vanguard")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Squad != "alpha" {
		t.Fatalf("Squad = %q, want the default alpha", cfg.Squad)
	}
	t.Setenv("CREW_SQUAD", "bravo_2")
	if cfg, err = Load(); err != nil || cfg.Squad != "bravo_2" {
		t.Fatalf("CREW_SQUAD=bravo_2: %q, %v; want it carried through", cfg.Squad, err)
	}
	// Without a role there is no squad to join, but a fleet-wide setting is
	// still read, and still refused when it is not an id the routes take.
	t.Setenv("CREW_ROLE", "")
	t.Setenv("CREW_SQUAD", "bravo_2")
	if cfg, err = Load(); err != nil || cfg.Role != "" || cfg.Squad != "bravo_2" {
		t.Fatalf("no role: %q %q, %v; want the squad kept but unused", cfg.Role, cfg.Squad, err)
	}
	for _, bad := range []string{"Alpha", "9lives", "a b", strings.Repeat("x", 40)} {
		t.Setenv("CREW_SQUAD", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CREW_SQUAD") {
			t.Errorf("CREW_SQUAD=%q: err = %v, want one naming CREW_SQUAD", bad, err)
		}
	}
}

func TestLoadRejectsZeroViewDistance(t *testing.T) {
	setRequired(t)
	t.Setenv("MC_VIEW_DISTANCE", "0")
	if _, err := Load(); err == nil {
		t.Fatal("MC_VIEW_DISTANCE=0 was accepted")
	}
}

func TestLoadRejectsInvertedBackoff(t *testing.T) {
	setRequired(t)
	t.Setenv("RECONNECT_MIN_MS", "9000")
	t.Setenv("RECONNECT_MAX_MS", "1000")
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "RECONNECT_MIN_MS") {
		t.Fatalf("err = %v, want one naming RECONNECT_MIN_MS", err)
	}
}

// The camera streams the unit's surroundings and look, so it must be an
// explicit choice rather than what an unset variable does.
func TestCameraIsOffByDefault(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.CameraEnabled {
		t.Error("CameraEnabled is true with CAMERA_ENABLED unset")
	}
	if cfg.CameraMaxViewers != 4 {
		t.Errorf("CameraMaxViewers = %d, want 4", cfg.CameraMaxViewers)
	}
}

func TestCameraCanBeEnabled(t *testing.T) {
	setRequired(t)
	t.Setenv("CAMERA_ENABLED", "true")
	t.Setenv("CAMERA_MAX_VIEWERS", "2")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.CameraEnabled || cfg.CameraMaxViewers != 2 {
		t.Errorf("camera = %v/%d, want true/2", cfg.CameraEnabled, cfg.CameraMaxViewers)
	}
}

func TestLoadRejectsBadCameraSettings(t *testing.T) {
	cases := map[string]string{
		"CAMERA_ENABLED":     "yes please",
		"CAMERA_MAX_VIEWERS": "0",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			setRequired(t)
			t.Setenv(name, value)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("%s=%s: err = %v, want one naming %s", name, value, err, name)
			}
		})
	}
}

func TestCameraAtlasDirDefaultsToTheDataVolume(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || cfg.CameraAtlasDir != "/data/atlas" {
		t.Fatalf("dir = %q, %v; want /data/atlas", cfg.CameraAtlasDir, err)
	}
	t.Setenv("CAMERA_ATLAS_DIR", "/var/cache/atlas")
	if cfg, _ = Load(); cfg.CameraAtlasDir != "/var/cache/atlas" {
		t.Errorf("dir = %q", cfg.CameraAtlasDir)
	}
}

// Offline skips authentication, which a real server would reject; it must be
// something a lab author writes down.
func TestOfflineIsOffByDefaultAndCanBeEnabled(t *testing.T) {
	setRequired(t)
	t.Setenv("MC_OFFLINE", "")
	cfg, err := Load()
	if err != nil || cfg.Offline {
		t.Fatalf("default Offline = %v, %v; want false", cfg.Offline, err)
	}
	t.Setenv("MC_OFFLINE", "true")
	if cfg, err = Load(); err != nil || !cfg.Offline {
		t.Fatalf("MC_OFFLINE=true: Offline = %v, %v", cfg.Offline, err)
	}
	t.Setenv("MC_OFFLINE", "maybe")
	if _, err = Load(); err == nil || !strings.Contains(err.Error(), "MC_OFFLINE") {
		t.Fatalf("err = %v, want one naming MC_OFFLINE", err)
	}
}

func TestTasksTokenAndTimeoutConfig(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TasksToken != "" || cfg.TaskTimeoutS != 900 {
		t.Errorf("defaults = %q, %d; want the endpoints off and 900", cfg.TasksToken, cfg.TaskTimeoutS)
	}

	t.Setenv("TASKS_TOKEN", " tok ")
	t.Setenv("TASK_TIMEOUT_S", "30")
	cfg, err = Load()
	if err != nil || cfg.TasksToken != "tok" || cfg.TaskTimeoutS != 30 {
		t.Errorf("set = %q, %d, %v", cfg.TasksToken, cfg.TaskTimeoutS, err)
	}

	for _, v := range []string{"29", "3601", "x"} {
		t.Setenv("TASK_TIMEOUT_S", v)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "TASK_TIMEOUT_S") {
			t.Errorf("TASK_TIMEOUT_S=%s: err = %v", v, err)
		}
	}
}

func TestUnitIDDefaultsToTheUsername(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.UnitID != "crew" {
		t.Errorf("UnitID = %q, want the username", cfg.UnitID)
	}
	t.Setenv("CREW_ID", "crew-02")
	if cfg, err = Load(); err != nil || cfg.UnitID != "crew-02" {
		t.Errorf("UnitID = %q, err %v, want crew-02", cfg.UnitID, err)
	}
}

func TestUnitIDMustBeCrewNN(t *testing.T) {
	for id, ok := range map[string]bool{"crew-1": false, "agate": false, "crew-01": true, "crew-123": true} {
		t.Run(id, func(t *testing.T) {
			setRequired(t)
			t.Setenv("CREW_ID", id)
			_, err := Load()
			if ok && err != nil {
				t.Errorf("rejected %q: %v", id, err)
			}
			if !ok && (err == nil || !strings.Contains(err.Error(), "CREW_ID")) {
				t.Errorf("err = %v, want one naming CREW_ID", err)
			}
		})
	}
}

func TestUsernameIsAtMost16Characters(t *testing.T) {
	setRequired(t)
	t.Setenv("MC_USERNAME", strings.Repeat("a", 17))
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "MC_USERNAME") {
		t.Errorf("err = %v, want one naming MC_USERNAME", err)
	}
	t.Setenv("MC_USERNAME", strings.Repeat("a", 16))
	if _, err := Load(); err != nil {
		t.Errorf("16 characters rejected: %v", err)
	}
}

func TestIdleLifeIsOnByDefaultAndConfigurable(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || !cfg.IdleWander || cfg.IdleRadius != 8 || !cfg.Defend {
		t.Fatalf("defaults = %+v, err %v", cfg, err)
	}
	t.Setenv("IDLE_WANDER", "false")
	t.Setenv("IDLE_RADIUS", "12")
	t.Setenv("DEFEND", "false")
	cfg, err = Load()
	if err != nil || cfg.IdleWander || cfg.IdleRadius != 12 || cfg.Defend {
		t.Fatalf("config = %+v, err %v", cfg, err)
	}
}

func TestEatIsOnByDefaultAndConfigurable(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || !cfg.Eat {
		t.Fatalf("defaults = %+v, err %v", cfg, err)
	}
	t.Setenv("EAT", "false")
	if cfg, err = Load(); err != nil || cfg.Eat {
		t.Fatalf("config = %+v, err %v", cfg, err)
	}
}

func TestKitChestIsOffUnlessAPositionIsGiven(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || cfg.KitChest != nil || cfg.KitFood != 8 {
		t.Fatalf("defaults = %+v, err %v", cfg, err)
	}
	t.Setenv("KIT_CHEST", " 12, 100 ,-30 ")
	t.Setenv("KIT_FOOD", "16")
	cfg, err = Load()
	if err != nil || cfg.KitChest == nil || *cfg.KitChest != [3]int32{12, 100, -30} || cfg.KitFood != 16 {
		t.Fatalf("config = %+v, err %v", cfg, err)
	}
}

func TestFoodChestIsOffUnlessAPositionIsGiven(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || cfg.FoodChest != nil {
		t.Fatalf("default = %v, err %v", cfg.FoodChest, err)
	}
	t.Setenv("FOOD_CHEST", "303, 64, -400")
	cfg, err = Load()
	if err != nil || cfg.FoodChest == nil || *cfg.FoodChest != [3]int32{303, 64, -400} {
		t.Fatalf("chest = %v, err %v", cfg.FoodChest, err)
	}
	t.Setenv("FOOD_CHEST", "1,2")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "FOOD_CHEST") {
		t.Fatalf("err = %v, want one naming FOOD_CHEST", err)
	}
}

func TestWorkPlanIsOptional(t *testing.T) {
	setRequired(t)
	if cfg, err := Load(); err != nil || cfg.WorkPlan != "" {
		t.Fatalf("default = %q, err %v", cfg.WorkPlan, err)
	}
	t.Setenv("JOIN_DELAY_S", "45")
	t.Setenv("WORK_PLAN", " [] ")
	if cfg, err := Load(); err != nil || cfg.WorkPlan != "[]" || cfg.JoinDelayS != 45 {
		t.Fatalf("set = %q, delay %d, err %v", cfg.WorkPlan, cfg.JoinDelayS, err)
	}
}

func TestKitChestRejectsWhatIsNotAPosition(t *testing.T) {
	for _, v := range []string{"1,2", "1,2,3,4", "a,b,c", "1,2,99999999999", "~1,2,3"} {
		setRequired(t)
		t.Setenv("KIT_CHEST", v)
		_, err := Load()
		if err == nil || !strings.Contains(err.Error(), "KIT_CHEST") {
			t.Errorf("KIT_CHEST=%q: err = %v", v, err)
		} else if strings.Contains(err.Error(), v) && len(v) > 8 {
			t.Errorf("error echoes the position: %v", err)
		}
	}
}

func TestControlConfigIsBothOrNeither(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || cfg.ControlURL != nil || cfg.ControlToken != "" {
		t.Fatalf("unset = %+v, %v; want control off", cfg, err)
	}

	t.Setenv("CONTROL_URL", "http://crew-control:8080/")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CONTROL_TOKEN") {
		t.Fatalf("url only: err = %v, want one naming CONTROL_TOKEN", err)
	}

	t.Setenv("CONTROL_URL", "")
	t.Setenv("CONTROL_TOKEN", "tok")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CONTROL_URL") {
		t.Fatalf("token only: err = %v, want one naming CONTROL_URL", err)
	}

	t.Setenv("CONTROL_URL", "http://crew-control:8080/")
	cfg, err = Load()
	if err != nil || cfg.ControlURL == nil || cfg.ControlURL.Host != "crew-control:8080" || cfg.ControlToken != "tok" {
		t.Fatalf("both = %+v, %v", cfg, err)
	}

	for _, bad := range []string{"crew-control:8080", "ftp://x", "http://"} {
		t.Setenv("CONTROL_URL", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CONTROL_URL") {
			t.Errorf("CONTROL_URL=%q: err = %v, want a CONTROL_URL error", bad, err)
		}
	}
}

func TestControlUnitTokenIsPreferred(t *testing.T) {
	setRequired(t)
	t.Setenv("CONTROL_URL", "http://crew-control:8080/")
	for _, tc := range []struct{ shared, own, want string }{
		{"shared", "", "shared"},
		{"shared", "own", "own"},
		{"", "own", "own"},
	} {
		t.Setenv("CONTROL_TOKEN", tc.shared)
		t.Setenv("CONTROL_UNIT_TOKEN", tc.own)
		cfg, err := Load()
		if err != nil || cfg.ControlToken != tc.want {
			t.Errorf("shared %q, own %q: err = %v, wrong token chosen", tc.shared, tc.own, err)
		}
	}
}

func TestTacticsControlDirDefaultsToOff(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || cfg.TacticsControlDir != "" {
		t.Fatalf("unset: %q, %v; want empty so no unit fetches a profile", cfg.TacticsControlDir, err)
	}
	t.Setenv("TACTICS_CONTROL_DIR", " /var/lib/crew-tactics ")
	cfg, err = Load()
	if err != nil || cfg.TacticsControlDir != "/var/lib/crew-tactics" {
		t.Fatalf("set: %q, %v", cfg.TacticsControlDir, err)
	}
}

// Crew and the agent read the same MC_HOST and MC_PORT; the cases mirror the
// agent's so a change to one rule shows up as a failure in the other.
func TestAddressFollowsTheSameRuleAsTheAgent(t *testing.T) {
	for host, want := range map[string]string{
		"mc.example.internal":          "mc.example.internal:25565",
		"::1":                          "[::1]:25565",
		"http://192.168.1.87":          "http://192.168.1.87:25565",
		"https://mc.example.internal/": "https://mc.example.internal:25565",
		"http://192.168.1.87:31134":    "http://192.168.1.87:31134",
		"HTTP://mc.example.internal":   "http://mc.example.internal:25565",
	} {
		setRequired(t)
		t.Setenv("MC_HOST", host)
		t.Setenv("MC_PORT", "25565")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load with MC_HOST=%q: %v", host, err)
		}
		if got := cfg.Address(); got != want {
			t.Errorf("MC_HOST=%q: Address() = %q, want %q", host, got, want)
		}
	}
}

// Existing configs name a bare host and keep dialling RakNet, at the same
// host:port crew always built.
func TestAddressOfABareHostIsRakNet(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Address(); got != "example.invalid:19132" || cfg.NetherNet() {
		t.Errorf("Address() = %q, NetherNet() = %v; want example.invalid:19132 over RakNet", got, cfg.NetherNet())
	}
}

func TestLoadRejectsAMalformedNetherNetHost(t *testing.T) {
	for _, host := range []string{"http://", "http://mc.example/join", "http://user@mc.example", "http://mc.example?x=1"} {
		setRequired(t)
		t.Setenv("MC_HOST", host)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "MC_HOST") {
			t.Errorf("MC_HOST=%q: err = %v, want one naming MC_HOST", host, err)
		}
	}
}

// The error reaches the log, and a URL can carry credentials, so the value is
// never echoed.
func TestAMalformedNetherNetHostErrorDoesNotEchoTheValue(t *testing.T) {
	setRequired(t)
	t.Setenv("MC_HOST", "http://alice:s3cret@mc.example")
	_, err := Load()
	if err == nil {
		t.Fatal("a URL with credentials was accepted")
	}
	if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "alice") {
		t.Errorf("the error echoes the credentials: %v", err)
	}
}

// A NetherNet server answers an unsigned player with error 37 and no hint why,
// so the unit is refused here where the cause can be named.
func TestLoadRefusesAnOfflineUnitOnNetherNet(t *testing.T) {
	setRequired(t)
	t.Setenv("MC_HOST", "http://192.168.1.87:31134")
	t.Setenv("MC_OFFLINE", "true")
	_, err := Load()
	if err == nil {
		t.Fatal("Load accepted MC_OFFLINE with a NetherNet MC_HOST")
	}
	for _, want := range []string{"MC_OFFLINE", "NetherNet", "sign"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to mention %q", err, want)
		}
	}
}

func TestLoadKeepsOfflineOnRakNet(t *testing.T) {
	setRequired(t)
	t.Setenv("MC_OFFLINE", "true")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Offline {
		t.Error("Offline = false, want the lab setting kept for a RakNet server")
	}
}

func TestLoadAcceptsASignedInUnitOnNetherNet(t *testing.T) {
	setRequired(t)
	t.Setenv("MC_HOST", "http://192.168.1.87")
	t.Setenv("MC_PORT", "31134")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.NetherNet() || cfg.Address() != "http://192.168.1.87:31134" {
		t.Errorf("Address() = %q, NetherNet() = %v", cfg.Address(), cfg.NetherNet())
	}
}

func TestCameraPackDirIsOptional(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || cfg.CameraPackDir != "" {
		t.Fatalf("dir = %q, %v; want none", cfg.CameraPackDir, err)
	}
	t.Setenv("CAMERA_PACK_DIR", " /packs/wildlife/resource_pack ")
	if cfg, _ = Load(); cfg.CameraPackDir != "/packs/wildlife/resource_pack" {
		t.Errorf("dir = %q", cfg.CameraPackDir)
	}
}

func TestKitReachGearAndDropRecoveryHaveSafeDefaults(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || cfg.KitReach != 96 || cfg.KitGear || cfg.RecoverDrops {
		t.Fatalf("defaults = reach %d gear %v recover %v, err %v", cfg.KitReach, cfg.KitGear, cfg.RecoverDrops, err)
	}
	t.Setenv("KIT_REACH", "150")
	t.Setenv("KIT_GEAR", "true")
	t.Setenv("RECOVER_DROPS", "true")
	cfg, err = Load()
	if err != nil || cfg.KitReach != 150 || !cfg.KitGear || !cfg.RecoverDrops {
		t.Fatalf("set = reach %d gear %v recover %v, err %v", cfg.KitReach, cfg.KitGear, cfg.RecoverDrops, err)
	}
	for _, v := range []string{"0", "161"} {
		t.Setenv("KIT_REACH", v)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "KIT_REACH") {
			t.Errorf("KIT_REACH=%s: err = %v", v, err)
		}
	}
}

func TestInventoryManagerIsOffByDefaultAndTunable(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || cfg.InvManage || cfg.InvChest != nil || cfg.InvFullSlots != 4 || cfg.InvKeepFood != 24 ||
		cfg.InvKeepBlocks != 128 || cfg.InvKeepFiller != 64 || cfg.InvSpareTools != 1 || cfg.InvReach != 96 {
		t.Fatalf("defaults = %+v, err %v", cfg, err)
	}
	t.Setenv("KIT_CHEST", "1,2,3")
	t.Setenv("INV_MANAGE", "true")
	cfg, err = Load()
	if err != nil || !cfg.InvManage || cfg.InvChest == nil || *cfg.InvChest != [3]int32{1, 2, 3} {
		t.Fatalf("chest = %v, err %v; want the kit chest when INV_CHEST is unset", cfg.InvChest, err)
	}
	t.Setenv("INV_CHEST", "4,5,6")
	t.Setenv("INV_FULL_SLOTS", "6")
	t.Setenv("INV_KEEP_FOOD", "0")
	t.Setenv("INV_KEEP_BLOCKS", "256")
	t.Setenv("INV_KEEP_FILLER", "32")
	t.Setenv("INV_SPARE_TOOLS", "0")
	t.Setenv("INV_REACH", "120")
	cfg, err = Load()
	if err != nil || *cfg.InvChest != [3]int32{4, 5, 6} || cfg.InvFullSlots != 6 || cfg.InvKeepFood != 0 ||
		cfg.InvKeepBlocks != 256 || cfg.InvKeepFiller != 32 || cfg.InvSpareTools != 0 || cfg.InvReach != 120 {
		t.Fatalf("set = %+v, err %v", cfg, err)
	}
}

func TestInventoryManagerSettingsAreRangeChecked(t *testing.T) {
	for name, bad := range map[string][]string{
		"INV_FULL_SLOTS":  {"0", "17"},
		"INV_KEEP_FOOD":   {"-1", "257"},
		"INV_KEEP_BLOCKS": {"1025"},
		"INV_KEEP_FILLER": {"-1"},
		"INV_SPARE_TOOLS": {"5"},
		"INV_REACH":       {"7", "161"},
		"INV_CHEST":       {"1,2"},
		"INV_MANAGE":      {"maybe"},
	} {
		for _, v := range bad {
			t.Run(name+"="+v, func(t *testing.T) {
				setRequired(t)
				t.Setenv(name, v)
				if _, err := Load(); err == nil || !strings.Contains(err.Error(), name) {
					t.Errorf("err = %v", err)
				}
			})
		}
	}
}

func TestCombatBaselineDefaultsAndOverrides(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	want := Combat{Baseline: true, FleeHealth: 6, NightFleeHealth: 8, ResumeHealth: 12, MinArmour: 8, AvoidNight: true, Shield: true}
	if err != nil || cfg.Combat != want {
		t.Fatalf("defaults = %+v, err %v, want %+v", cfg.Combat, err, want)
	}
	t.Setenv("COMBAT_BASELINE", "false")
	t.Setenv("COMBAT_FLEE_HEALTH", "4")
	t.Setenv("COMBAT_NIGHT_FLEE_HEALTH", "10")
	t.Setenv("COMBAT_RESUME_HEALTH", "16")
	t.Setenv("COMBAT_MIN_ARMOUR", "0")
	t.Setenv("COMBAT_AVOID_NIGHT", "false")
	t.Setenv("COMBAT_SHIELD", "false")
	cfg, err = Load()
	want = Combat{Baseline: false, FleeHealth: 4, NightFleeHealth: 10, ResumeHealth: 16, MinArmour: 0}
	if err != nil || cfg.Combat != want {
		t.Fatalf("overrides = %+v, err %v, want %+v", cfg.Combat, err, want)
	}
}

func TestCombatBaselineRejectsBadValues(t *testing.T) {
	for _, tc := range []struct{ name, value, want string }{
		{"COMBAT_FLEE_HEALTH", "0", "COMBAT_FLEE_HEALTH"},
		{"COMBAT_FLEE_HEALTH", "abc", "COMBAT_FLEE_HEALTH"},
		{"COMBAT_RESUME_HEALTH", "21", "COMBAT_RESUME_HEALTH"},
		// Above what natural regeneration reaches.
		{"COMBAT_RESUME_HEALTH", "19", "COMBAT_RESUME_HEALTH"},
		// RETREAT_HEALTH raises the flee bars over the resume bar of 12.
		{"RETREAT_HEALTH", "12", "COMBAT_RESUME_HEALTH"},
		{"COMBAT_MIN_ARMOUR", "-1", "COMBAT_MIN_ARMOUR"},
		{"COMBAT_SHIELD", "maybe", "COMBAT_SHIELD"},
		{"COMBAT_AVOID_NIGHT", "2", "COMBAT_AVOID_NIGHT"},
		// Below the daytime flee bar of 6.
		{"COMBAT_NIGHT_FLEE_HEALTH", "5", "COMBAT_NIGHT_FLEE_HEALTH"},
		// Not above the night bar of 8.
		{"COMBAT_RESUME_HEALTH", "8", "COMBAT_RESUME_HEALTH"},
	} {
		t.Run(tc.name+"="+tc.value, func(t *testing.T) {
			setRequired(t)
			t.Setenv(tc.name, tc.value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one naming %s", err, tc.want)
			}
		})
	}
}

func TestCombatBaselineRetreatHealthBelowTheResumeBarIsAccepted(t *testing.T) {
	setRequired(t)
	t.Setenv("RETREAT_HEALTH", "11")
	if _, err := Load(); err != nil {
		t.Errorf("RETREAT_HEALTH=11 refused: %v", err)
	}
	t.Setenv("COMBAT_RESUME_HEALTH", "18")
	t.Setenv("RETREAT_HEALTH", "17")
	if _, err := Load(); err != nil {
		t.Errorf("RETREAT_HEALTH=17 with a resume bar of 18 refused: %v", err)
	}
}

func TestCombatBaselineBarsAreNotCheckedWhenItIsOff(t *testing.T) {
	setRequired(t)
	t.Setenv("COMBAT_BASELINE", "false")
	t.Setenv("COMBAT_RESUME_HEALTH", "3")
	if _, err := Load(); err != nil {
		t.Errorf("a switched-off baseline refused its bars: %v", err)
	}
}

func TestNightShelterAndHomeAreOffUnlessSet(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || cfg.NightShelter || cfg.Home != nil {
		t.Fatalf("defaults = night %v home %v, err %v", cfg.NightShelter, cfg.Home, err)
	}
	t.Setenv("NIGHT_SHELTER", "true")
	t.Setenv("HOME_POS", " 12, 64 ,-30 ")
	cfg, err = Load()
	if err != nil || !cfg.NightShelter || cfg.Home == nil || *cfg.Home != [3]int32{12, 64, -30} {
		t.Fatalf("set = night %v home %v, err %v", cfg.NightShelter, cfg.Home, err)
	}
}

func TestHomePosRejectsWhatIsNotAPosition(t *testing.T) {
	for _, v := range []string{"1,2", "1,2,3,4", "a,b,c", "~1,2,3"} {
		setRequired(t)
		t.Setenv("HOME_POS", v)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "HOME_POS") {
			t.Errorf("HOME_POS=%q: err = %v", v, err)
		}
	}
}

func TestSkinThemeIsOptionalAndCaseInsensitive(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || cfg.SkinTheme != "" {
		t.Fatalf("default SkinTheme = %q, err %v; want unset", cfg.SkinTheme, err)
	}
	t.Setenv("SKIN_THEME", " Dotablaze ")
	cfg, err = Load()
	if err != nil || cfg.SkinTheme != "dotablaze" {
		t.Fatalf("SkinTheme = %q, err %v; want dotablaze", cfg.SkinTheme, err)
	}
}

func TestSkinThemeRejectsAnUnknownTheme(t *testing.T) {
	setRequired(t)
	t.Setenv("SKIN_THEME", "pirate")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "SKIN_THEME") {
		t.Fatalf("err = %v, want one naming SKIN_THEME", err)
	}
}

func TestMemoryIsOffUnlessAFileIsNamed(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil || cfg.MemoryFile != "" {
		t.Fatalf("default = %q, err %v", cfg.MemoryFile, err)
	}
	t.Setenv("MEMORY_FILE", " /data/memory/crew-01.json ")
	if cfg, err = Load(); err != nil || cfg.MemoryFile != "/data/memory/crew-01.json" {
		t.Fatalf("set = %q, err %v", cfg.MemoryFile, err)
	}
}
