package config

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/render"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/structures"
)

func env(pairs ...string) func(string) string {
	m := map[string]string{}
	for i := 0; i < len(pairs); i += 2 {
		m[pairs[i]] = pairs[i+1]
	}
	return func(k string) string { return m[k] }
}

var required = []string{"BRIDGE_URL", "http://bridge:8766", "BRIDGE_TOKEN", "tok", "LEVEL_NAME", "FWB", "INTERNAL_TOKEN", "internal-token-0123456789"}

func with(extra ...string) func(string) string {
	return env(append(append([]string{}, required...), extra...)...)
}

func TestLoad_Defaults(t *testing.T) {
	c, err := Load(with())
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTPAddr != ":8080" || c.DataDir != "/data" || c.Refresh != 15*time.Minute ||
		c.ChunkProcessors != 1 || c.NetherTopY != 100 || len(c.Quiet) != 0 ||
		c.UnminedURL != DefaultUnminedURL || c.UnminedSHA256 != DefaultUnminedSHA256 {
		t.Errorf("defaults = %+v", c)
	}
	if c.BridgeURL != "http://bridge:8766" || c.BridgeToken != "tok" || c.Level != "FWB" {
		t.Errorf("required values = %+v", c)
	}
	if c.InternalAddr != ":9090" || !c.Login || c.InternalToken != "internal-token-0123456789" || c.SessionTTL != 7*24*time.Hour {
		t.Errorf("login defaults = %+v", c)
	}
}

// The map shows where every base is. Forgetting the login's settings must
// stop the service, not serve the map to whoever finds it; running open has
// to be asked for by name.
func TestLoad_LoginIsRequiredUnlessTurnedOffExplicitly(t *testing.T) {
	bare := []string{"BRIDGE_URL", "http://bridge:8766", "BRIDGE_TOKEN", "tok", "LEVEL_NAME", "FWB"}
	if _, err := Load(env(bare...)); err == nil {
		t.Error("started with no login and no explicit AUTH_DISABLED")
	}
	if _, err := Load(env(append(bare, "INTERNAL_TOKEN", "short")...)); err == nil {
		t.Error("accepted a 5-character internal token")
	}
	c, err := Load(env(append(bare, "AUTH_DISABLED", "true")...))
	if err != nil || c.Login {
		t.Errorf("AUTH_DISABLED=true: %+v, %v", c, err)
	}
	// With no login the token still guards the internal API, which can clear
	// the lost-chunks alert, so a short one is refused there too.
	if _, err := Load(env(append(bare, "AUTH_DISABLED", "true", "INTERNAL_TOKEN", "short")...)); err == nil {
		t.Error("accepted a short INTERNAL_TOKEN with the login off")
	}
	if _, err := Load(env(append(bare, "AUTH_DISABLED", "yes please")...)); err == nil {
		t.Error("accepted AUTH_DISABLED with a value that is not a boolean")
	}
}

func TestLoad_Live(t *testing.T) {
	c, err := Load(with())
	if err != nil {
		t.Fatal(err)
	}
	if !c.Live || c.LivePollWait != 2*time.Second || c.LiveTTL != 10*time.Second || c.LiveKeepalive != 15*time.Second || c.LiveMaxEntities != 1000 {
		t.Errorf("live defaults = %+v", c)
	}
	c, err = Load(with("LIVE_ENABLED", "false", "LIVE_POLL_WAIT", "25s", "LIVE_TTL", "30s", "LIVE_KEEPALIVE", "20s", "LIVE_MAX_ENTITIES", "250"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Live || c.LivePollWait != 25*time.Second || c.LiveTTL != 30*time.Second || c.LiveKeepalive != 20*time.Second || c.LiveMaxEntities != 250 {
		t.Errorf("live overrides = %+v", c)
	}
}

// The load balancer cuts a connection that is silent for 30 seconds. A
// keepalive at or past that would drop every quiet stream, so it is not a
// value the setting accepts.
func TestLoad_LiveKeepaliveStaysUnderThePathsIdleTimeout(t *testing.T) {
	for _, v := range []string{"21s", "29s", "30s", "31s", "1m", "0s", "-5s", "500ms", "15"} {
		if _, err := Load(with("LIVE_KEEPALIVE", v)); err == nil {
			t.Errorf("accepted LIVE_KEEPALIVE=%s", v)
		}
	}
	for _, v := range []string{"1s", "15s", "20s"} {
		if _, err := Load(with("LIVE_KEEPALIVE", v)); err != nil {
			t.Errorf("LIVE_KEEPALIVE=%s: %v", v, err)
		}
	}
}

func TestLoad_Overrides(t *testing.T) {
	c, err := Load(with("REFRESH_INTERVAL", "5m", "QUIET_UTC", "03:50-05:10,05:30-06:10", "RENDER_CHUNK_PROCESSORS", "4",
		"NETHER_TOP_Y", "90", "UNMINED_SHA256", strings.Repeat("a", 64), "HTTP_ADDR", ":9000", "DATA_DIR", "/var/map"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Refresh != 5*time.Minute || len(c.Quiet) != 2 || c.ChunkProcessors != 4 || c.NetherTopY != 90 ||
		c.UnminedSHA256 != strings.Repeat("a", 64) || c.HTTPAddr != ":9000" || c.DataDir != "/var/map" {
		t.Errorf("overrides = %+v", c)
	}
}

func TestLoad_Rejects(t *testing.T) {
	cases := map[string]func(string) string{
		"no bridge url":              with("BRIDGE_URL", ""),
		"no bridge token":            with("BRIDGE_TOKEN", ""),
		"no level name":              with("LEVEL_NAME", ""),
		"bridge url not http":        with("BRIDGE_URL", "bridge:8766"),
		"session ttl not a duration": with("SESSION_TTL", "30d"),
		"level name with a slash":    with("LEVEL_NAME", "../FWB"),
		"refresh not a duration":     with("REFRESH_INTERVAL", "15"),
		// Each cycle pauses world saving; a typo must not turn that into a
		// loop that never lets the server write.
		"refresh under a minute":        with("REFRESH_INTERVAL", "10s"),
		"bad quiet window":              with("QUIET_UTC", "4-5"),
		"chunk processors zero":         with("RENDER_CHUNK_PROCESSORS", "0"),
		"chunk processors not a number": with("RENDER_CHUNK_PROCESSORS", "many"),
		"sha256 wrong length":           with("UNMINED_SHA256", "abc"),
		"sha256 not hex":                with("UNMINED_SHA256", strings.Repeat("z", 64)),
		"renderer url not https":        with("UNMINED_URL", "http://unmined.net/x"),
		"live enabled not a boolean":    with("LIVE_ENABLED", "on please"),
		"live poll wait not a duration": with("LIVE_POLL_WAIT", "2"),
		"live poll wait zero":           with("LIVE_POLL_WAIT", "0s"),
		"live poll wait past the cap":   with("LIVE_POLL_WAIT", "26s"),
		"live ttl not a duration":       with("LIVE_TTL", "ten"),
		"live ttl under a sample":       with("LIVE_TTL", "500ms"),
		"live ttl absurd":               with("LIVE_TTL", "24h"),
		"live max entities zero":        with("LIVE_MAX_ENTITIES", "0"),
		"live max entities negative":    with("LIVE_MAX_ENTITIES", "-1"),
		"live max entities not a count": with("LIVE_MAX_ENTITIES", "lots"),
		"live max entities absurd":      with("LIVE_MAX_ENTITIES", "1000000"),
		// A bad value is refused even with the layer off, so turning it on
		// later is not where the typo is found.
		"live off with a bad ttl": with("LIVE_ENABLED", "false", "LIVE_TTL", "ten"),
	}
	for name, getenv := range cases {
		if _, err := Load(getenv); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestLoad_Structures(t *testing.T) {
	c, err := Load(with())
	if err != nil {
		t.Fatal(err)
	}
	if !c.Structures || c.StructureSeed != nil || !c.StructureSeedSearch {
		t.Errorf("defaults: structures %v, seed %v, search %v", c.Structures, c.StructureSeed, c.StructureSeedSearch)
	}
	c, err = Load(with("STRUCTURES_ENABLED", "false", "STRUCTURE_SEED", "4294967295", "STRUCTURE_SEED_SEARCH", "false"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Structures || c.StructureSeed == nil || *c.StructureSeed != 4294967295 || c.StructureSeedSearch {
		t.Errorf("overrides: structures %v, seed %v", c.Structures, c.StructureSeed)
	}
	// Zero is a seed, and must not be read as "none given".
	if c, err = Load(with("STRUCTURE_SEED", "0")); err != nil || c.StructureSeed == nil || *c.StructureSeed != 0 {
		t.Errorf("a seed of 0: %v, %v", c.StructureSeed, err)
	}
	// A whole world seed is cut to the half the game places structures by,
	// and a newline from the file it was read out of is not part of it.
	for raw, want := range map[string]uint32{
		"4294967296":            0,
		"3000000000000000001\n": 3000000000000000001 & 0xffffffff,
		"-5":                    0xfffffffb,
		" 7 ":                   7,
	} {
		if c, err = Load(with("STRUCTURE_SEED", raw)); err != nil || c.StructureSeed == nil || *c.StructureSeed != want {
			t.Errorf("a world seed: %v, %v, want %d", c.StructureSeed, err, want)
		}
	}
	for name, getenv := range map[string]func(string) string{
		"enabled not a boolean": with("STRUCTURES_ENABLED", "maybe"),
		"search not a boolean":  with("STRUCTURE_SEED_SEARCH", "maybe"),
		"seed over 64 bits":     with("STRUCTURE_SEED", "9223372036854775808"),
		"seed not a number":     with("STRUCTURE_SEED", "0x1234"),
	} {
		_, err := Load(getenv)
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "9223372036854775808") || strings.Contains(err.Error(), "0x1234") {
			t.Errorf("%s: the refusal repeats the value: %v", name, err)
		}
	}
}

// Which kinds of structure are kept off the map is the owner's to say, by
// the kinds' own names; a name that is no kind's stops the service, since
// the kind meant would otherwise be shown.
func TestLoad_StructuresWithheld(t *testing.T) {
	for value, want := range map[string][]structures.Kind{
		"":                              {structures.BuriedTreasure},
		"none":                          nil,
		"buried_treasure, ancient_city": {structures.BuriedTreasure, structures.AncientCity},
		"mansion mansion":               {structures.Mansion},
	} {
		c, err := Load(with("STRUCTURES_WITHHELD", value))
		if err != nil || !slices.Equal(c.StructuresWithheld, want) {
			t.Errorf("STRUCTURES_WITHHELD=%q withholds %v (%v), want %v", value, c.StructuresWithheld, err, want)
		}
	}
	for _, value := range []string{"buried_treasures", "treasure", "none,mansion", "Mansion"} {
		if c, err := Load(with("STRUCTURES_WITHHELD", value)); err == nil {
			t.Errorf("STRUCTURES_WITHHELD=%q was taken to mean %v", value, c.StructuresWithheld)
		}
	}
}

func TestLoad_NetherLevelsAreOffByDefault(t *testing.T) {
	c, err := Load(with())
	if err != nil {
		t.Fatal(err)
	}
	if len(c.NetherLevels) != 0 {
		t.Errorf("levels = %+v, want none", c.NetherLevels)
	}
}

func TestLoad_NetherLevels(t *testing.T) {
	c, err := Load(with("NETHER_LEVELS", " 66:Mid , 34:Low lava "))
	if err != nil {
		t.Fatal(err)
	}
	want := []render.NetherLevel{{TopY: 66, Label: "Mid"}, {TopY: 34, Label: "Low lava"}}
	if !slices.Equal(c.NetherLevels, want) {
		t.Errorf("levels = %+v, want %+v", c.NetherLevels, want)
	}
}

func TestLoad_NetherLevelsRefusesWhatCannotBeServed(t *testing.T) {
	cases := map[string]string{
		"no label":           "66",
		"empty label":        "66:",
		"not a number":       "x:Mid",
		"above the roof":     "128:Mid",
		"at the floor":       "0:Mid",
		"same height twice":  "66:Mid,66:Other",
		"the default's":      "100:Mid",
		"same label twice":   "66:Mid,34:mid",
		"the default label":  "66:top",
		"long label":         "66:A very long label",
		"markup in a label":  "66:<b>",
		"too many":           "10:A,20:B,30:C,40:D",
		"stray comma":        "66:Mid,",
		"label with a colon": "66:a:b",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(with("NETHER_LEVELS", value))
			if err == nil || !strings.Contains(err.Error(), "NETHER_LEVELS") {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestLoad_NetherLevelsFollowANetherTopYOfTheirOwn(t *testing.T) {
	if _, err := Load(with("NETHER_TOP_Y", "66", "NETHER_LEVELS", "66:Mid")); err == nil {
		t.Error("a level at NETHER_TOP_Y was accepted")
	}
	if _, err := Load(with("NETHER_TOP_Y", "90", "NETHER_LEVELS", "100:Roof")); err != nil {
		t.Error(err)
	}
}

// Off unless asked for, and asked for in an order that makes sense: a
// passkey belongs to an admin, and is bound to one exact origin.
func TestLoad_AdminAndPasskeys(t *testing.T) {
	c, err := Load(with())
	if err != nil {
		t.Fatal(err)
	}
	if c.Admin || c.Passkeys || c.PublicOrigin != "" {
		t.Errorf("defaults: admin %v, passkeys %v, origin %q", c.Admin, c.Passkeys, c.PublicOrigin)
	}

	c, err = Load(with("ADMIN_ENABLED", "true", "PASSKEYS_ENABLED", "true", "PUBLIC_ORIGIN", "https://map.example"))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Admin || !c.Passkeys || c.PublicOrigin != "https://map.example" || c.PasskeyRPID != "map.example" {
		t.Errorf("on: %+v", c)
	}

	for name, getenv := range map[string]func(string) string{
		"passkeys without admin":     with("PASSKEYS_ENABLED", "true", "PUBLIC_ORIGIN", "https://map.example"),
		"passkeys without an origin": with("ADMIN_ENABLED", "true", "PASSKEYS_ENABLED", "true"),
		"origin over plain http":     with("ADMIN_ENABLED", "true", "PASSKEYS_ENABLED", "true", "PUBLIC_ORIGIN", "http://map.example"),
		"origin with a path":         with("ADMIN_ENABLED", "true", "PASSKEYS_ENABLED", "true", "PUBLIC_ORIGIN", "https://map.example/map"),
		"origin with a port":         with("ADMIN_ENABLED", "true", "PASSKEYS_ENABLED", "true", "PUBLIC_ORIGIN", "https://map.example:8443"),
		"admin not a boolean":        with("ADMIN_ENABLED", "yes please"),
		"passkeys not a boolean":     with("PASSKEYS_ENABLED", "maybe"),
	} {
		if _, err := Load(getenv); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

// The browser compares the origin and the RP ID as it writes them, lower
// case with no trailing colon, so the map must hold the same strings or
// every passkey ceremony fails.
func TestLoad_PublicOriginIsNormalised(t *testing.T) {
	on := func(origin string) func(string) string {
		return with("ADMIN_ENABLED", "true", "PASSKEYS_ENABLED", "true", "PUBLIC_ORIGIN", origin)
	}
	for origin, want := range map[string]string{
		"https://Map.Example":  "map.example",
		"https://map.example/": "map.example",
	} {
		c, err := Load(on(origin))
		if err != nil {
			t.Errorf("%q: %v", origin, err)
			continue
		}
		if c.PublicOrigin != "https://"+want || c.PasskeyRPID != want {
			t.Errorf("%q: origin %q, RP ID %q, want https://%s and %s", origin, c.PublicOrigin, c.PasskeyRPID, want, want)
		}
	}
	for name, origin := range map[string]string{
		"a trailing colon":         "https://map.example:",
		"an IPv4 literal":          "https://192.0.2.10",
		"an IPv6 literal":          "https://[2001:db8::1]",
		"a fragment":               "https://map.example#top",
		"a fragment after a slash": "https://map.example/#x",
	} {
		if _, err := Load(on(origin)); err == nil {
			t.Errorf("%s (%q): want an error", name, origin)
		}
	}
}

// With no login there is no player to be an admin. That is a state to run
// in, never a reason to stop.
func TestLoad_AdminWithNoLoginIsNotAnError(t *testing.T) {
	bare := []string{"BRIDGE_URL", "http://bridge:8766", "BRIDGE_TOKEN", "tok", "LEVEL_NAME", "FWB", "AUTH_DISABLED", "true"}
	c, err := Load(env(append(bare, "ADMIN_ENABLED", "true", "PASSKEYS_ENABLED", "true", "PUBLIC_ORIGIN", "https://map.example")...))
	if err != nil {
		t.Fatalf("admin and passkeys with the login off: %v", err)
	}
	if c.Admin || c.Passkeys {
		t.Errorf("with no login, admin %v and passkeys %v, want both off", c.Admin, c.Passkeys)
	}

	for name, extra := range map[string][]string{
		"passkeys without admin":         {"PASSKEYS_ENABLED", "true", "PUBLIC_ORIGIN", "https://map.example"},
		"passkeys with a bad origin":     {"ADMIN_ENABLED", "true", "PASSKEYS_ENABLED", "true", "PUBLIC_ORIGIN", "http://map.example:80/x"},
		"passkeys with a missing origin": {"ADMIN_ENABLED", "true", "PASSKEYS_ENABLED", "true"},
	} {
		c, err := Load(env(append(append([]string{}, bare...), extra...)...))
		if err != nil {
			t.Errorf("%s with the login off: %v", name, err)
			continue
		}
		if c.Admin || c.Passkeys {
			t.Errorf("%s with the login off: admin %v, passkeys %v, want both off", name, c.Admin, c.Passkeys)
		}
	}
}

func TestLoad_Renderer(t *testing.T) {
	base := []string{"BRIDGE_URL", "http://bridge", "BRIDGE_TOKEN", "t", "LEVEL_NAME", "world", "AUTH_DISABLED", "true"}
	for set, want := range map[string]string{"": RendererUnmined, "unmined": RendererUnmined, "native": RendererNative} {
		c, err := Load(env(append(base, "RENDERER", set)...))
		if err != nil || c.Renderer != want {
			t.Errorf("RENDERER=%q: %q, %v; want %q", set, c.Renderer, err, want)
		}
	}
	if _, err := Load(env(append(base, "RENDERER", "papyrus")...)); err == nil {
		t.Error("an unknown renderer was accepted")
	}
}

// A browser reads each of these as something other than the string given,
// an IPv4 address or an encoded name, so no passkey bound to it could work.
func TestLoad_PublicOriginRefusesAHostABrowserRewrites(t *testing.T) {
	on := func(origin string) func(string) string {
		return with("ADMIN_ENABLED", "true", "PASSKEYS_ENABLED", "true", "PUBLIC_ORIGIN", origin)
	}
	for name, origin := range map[string]string{
		"two-part IPv4":            "https://127.1",
		"whole-number IPv4":        "https://2130706433",
		"hex IPv4":                 "https://0x7f000001",
		"hex last part":            "https://10.0.0.0X1",
		"a bare hex prefix":        "https://map.0x",
		"a number as the last":     "https://map.example.42",
		"a trailing dot":           "https://map.example.",
		"a trailing-dot IPv4":      "https://192.0.2.10.",
		"a non-ASCII name":         "https://mäp.example",
		"an escaped non-ASCII":     "https://m%C3%A4p.example",
		"full-width digits":        "https://１２７.１",
		"a letter folding to a k":  "https://\u212Aay.example",
		"an ideographic full stop": "https://map。example",
	} {
		if _, err := Load(on(origin)); err == nil {
			t.Errorf("%s (%q): want an error", name, origin)
		}
	}
}

// A refused origin stops the map at start, so what is deployed, and names
// that only look numeric, have to stay accepted.
func TestLoad_PublicOriginKeepsTheNamesInUse(t *testing.T) {
	for _, host := range []string{"fwb.prd.jdwlabs.com", "map.example", "xn--mp-via.example", "1.example", "0x1.example", "map.example42", "map.0xfg", "localhost"} {
		c, err := Load(with("ADMIN_ENABLED", "true", "PASSKEYS_ENABLED", "true", "PUBLIC_ORIGIN", "https://"+host))
		if err != nil || c.PasskeyRPID != host {
			t.Errorf("%q: RP ID %q, %v", host, c.PasskeyRPID, err)
		}
	}
}
