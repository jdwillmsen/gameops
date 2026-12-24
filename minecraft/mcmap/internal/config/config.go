// Package config reads the map service's settings from the environment.
package config

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/render"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/schedule"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/structures"
)

// The renderer build this service was verified against. The address always
// serves the newest dev build, so the digest is what actually pins it.
// DefaultStructuresWithheld is the kinds of structure kept off the map
// unless the owner says otherwise. A buried treasure is nothing but a chest
// under a beach: where each one is, is a treasure map of the whole world.
const (
	DefaultStructuresWithheld = "buried_treasure"
	// withholdNothing is what STRUCTURES_WITHHELD is set to for every kind
	// to be on the map; left empty it is the default.
	withholdNothing = "none"
)

const (
	DefaultUnminedURL    = "https://unmined.net/download/unmined-cli-linux-x64-dev/"
	DefaultUnminedSHA256 = "2e557e28bc507acc0c0327f676f243f18133dc05e5840ba3fd9317ffb76234b2"
)

// The revision of Mojang's published samples the mob icons are read from:
// the commit tagged v1.26.50.4, the release nearest the game server's own
// 1.26.5x line. It is a commit, not the tag, because a tag can be moved and
// what is fetched should not change unless this does.
const DefaultIconsRef = "46ba6ea985fb5a92d79a9419198f10dda14c199d"

// The renderers that can draw the map. uNmINeD is the one in use; the other
// is this service's own, which is not yet its equal.
const (
	RendererUnmined = "unmined"
	RendererNative  = "native"
)

var iconsRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

type Config struct {
	HTTPAddr string
	// DataDir holds the world mirror, the rendered tiles and the installed
	// renderer; all of it can be rebuilt, but only slowly.
	DataDir string

	BridgeURL   string
	BridgeToken string
	// Level is the world's directory name on the server.
	Level string

	Refresh time.Duration
	Quiet   schedule.Quiet

	// Renderer is which of the two draws the map.
	Renderer        string
	UnminedURL      string
	UnminedSHA256   string
	ChunkProcessors int
	NetherTopY      int
	// NetherLevels are further cuts of the nether, each a render of its own,
	// beside the one at NetherTopY. Empty by default.
	NetherLevels []render.NetherLevel

	// InternalAddr serves metrics and the agent's login claims. It is a
	// separate listener so that publishing HTTPAddr cannot publish these.
	InternalAddr string
	// Login is whether the map is behind a login. It is on unless
	// AUTH_DISABLED says otherwise by name.
	Login         bool
	InternalToken string
	SessionTTL    time.Duration
	// ServiceSecret is what an automated check exchanges for a short
	// read-only session of its own. Empty, which is the default, there is
	// no such session and no way to ask for one.
	ServiceSecret string
	// ServiceSessionTTL is how long one of those sessions lasts.
	ServiceSessionTTL time.Duration

	// Admin is whether the game's operators are the map's admins. Off, no
	// admin route is served and nobody is told they are one.
	Admin bool
	// Passkeys is whether an admin may add a passkey and log in with it.
	// It needs Admin, and PublicOrigin, the one origin a passkey is bound
	// to; PasskeyRPID is that origin's host.
	Passkeys     bool
	PublicOrigin string
	PasskeyRPID  string

	// XboxLogin is whether known players may sign in with an Xbox account.
	// It needs PublicOrigin, which the redirect URI is made from, and the
	// registered app's client ID and secret. XboxAllowlist also lets in the
	// players the game server's allowlist names.
	XboxLogin        bool
	XboxClientID     string
	XboxClientSecret string
	XboxAllowlist    bool

	// Live is whether players and mobs are drawn on the map as they move.
	// Off, nothing asks the bridge for them and the page is not offered a
	// stream.
	Live bool
	// LivePollWait is how long the bridge may hold one request for records
	// open.
	LivePollWait time.Duration
	// LiveTTL is how old a position may be and still be drawn.
	LiveTTL time.Duration
	// LiveKeepalive is the longest a live stream stays silent.
	LiveKeepalive time.Duration
	// LiveMaxEntities caps each of players and mobs, per dimension, in what
	// is sent to a browser.
	LiveMaxEntities int

	// Markers is whether beds, containers and named mobs are read from each
	// snapshot and drawn.
	Markers bool
	// AgentURL is the server agent, which holds each player's waypoints.
	// Empty leaves waypoints off the map.
	AgentURL string

	// Icons is whether live markers are drawn as mob icons and player
	// heads. Off, nothing is fetched and the page draws dots.
	Icons bool
	// IconsRef is the tag or commit of the published samples the mob icons
	// are fetched at.
	IconsRef string

	// Structures is whether the world's structures are read and served.
	Structures bool
	// StructuresWithheld is the kinds of structure kept off the map
	// altogether, for everybody.
	StructuresWithheld []structures.Kind
	// StructureSeed, when set, is the 32 bits structure placement is
	// seeded with, for a world whose level.dat does not hold them. A whole
	// world seed given for it has been cut to its low 32 bits.
	StructureSeed *uint32
	// StructureSeedSearch is whether a seed the world's records refute is
	// worked out from those records, which is about an hour of one CPU.
	StructureSeedSearch bool

	// Biomes is whether the world's biomes are read and served.
	Biomes bool
	// Layers is whether the cave and level views are drawn on request, and
	// the Nether's floors read for its topography. LayersCacheMB bounds the
	// pictures kept and LayersMaxRenders how many are drawn at once.
	Layers           bool
	LayersCacheMB    int
	LayersMaxRenders int
	// Trails is whether players' recent positions are kept and served. It
	// needs the live layer, which is where the positions come from.
	Trails bool
	// TrailMaxAge is how long a trail point is kept, and TrailMaxPoints
	// the most kept for one player.
	TrailMaxAge    time.Duration
	TrailMaxPoints int

	// History is whether the map is kept as it was on each day, and
	// HistoryDir where. Unlike the tiles and the mirror it cannot be rebuilt.
	History    bool
	HistoryDir string
}

// minTokenLength keeps a placeholder from standing in for a credential.
const minTokenLength = 16

// minRefresh keeps a mistyped interval from pausing world saving in a loop.
const minRefresh = time.Minute

const (
	// maxLivePollWait is the longest wait the bridge honours; it shortens a
	// longer one without saying so.
	maxLivePollWait = 25 * time.Second

	// pathIdleTimeout is the shortest idle timeout between this service and
	// a browser: the load balancer's. A stream silent for this long is cut.
	pathIdleTimeout = 30 * time.Second
	// maxLiveKeepalive leaves a third of that for a keepalive that is
	// written late or delivered slowly. Reaching the timeout itself would
	// drop every quiet stream, so the setting cannot be raised that far.
	maxLiveKeepalive = pathIdleTimeout * 2 / 3

	maxLiveEntities = 10_000

	maxTrailAge    = 7 * 24 * time.Hour
	maxTrailPoints = 50_000
)

var guid = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// endsInNumber is the browsers' test for reading a host as IPv4, shorthand
// forms included: its last label is decimal or 0x hex.
var endsInNumber = regexp.MustCompile(`(^|\.)([0-9]+|0[xX][0-9a-fA-F]*)$`)

// rewrittenByBrowsers says whether a browser would write host as some other
// string, or could not be relied on to keep it: an IPv4 address, a name
// with a trailing dot, or one it would encode. Judged before lower-casing,
// which folds some non-ASCII letters into ASCII ones.
func rewrittenByBrowsers(host string) bool {
	nonASCII := strings.ContainsFunc(host, func(r rune) bool { return r > unicode.MaxASCII })
	return nonASCII || strings.HasSuffix(host, ".") || endsInNumber.MatchString(host)
}

// minXboxSecret is well under a generated client secret's length, so it
// refuses only a placeholder or a value cut short.
const minXboxSecret = 16

// xboxSecret reads the client secret from the file a mounted Secret makes,
// or from the environment for a local run, and not from both. Messages name
// the variable and never the value.
func xboxSecret(getenv func(string) string) (string, error) {
	path, direct := getenv("XBOX_CLIENT_SECRET_FILE"), getenv("XBOX_CLIENT_SECRET")
	if path != "" && direct != "" {
		return "", errors.New("set XBOX_CLIENT_SECRET_FILE or XBOX_CLIENT_SECRET, not both")
	}
	secret := direct
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("XBOX_CLIENT_SECRET_FILE: %w", err)
		}
		secret = strings.TrimRight(string(raw), "\r\n")
	}
	if len(secret) < minXboxSecret || strings.ContainsAny(secret, " \t\r\n") {
		return "", fmt.Errorf("the Xbox client secret (XBOX_CLIENT_SECRET_FILE or XBOX_CLIENT_SECRET) must be the app's secret value: at least %d characters, no whitespace", minXboxSecret)
	}
	return secret, nil
}

func Load(getenv func(string) string) (Config, error) {
	c := Config{
		HTTPAddr:      or(getenv("HTTP_ADDR"), ":8080"),
		DataDir:       or(getenv("DATA_DIR"), "/data"),
		BridgeURL:     getenv("BRIDGE_URL"),
		BridgeToken:   getenv("BRIDGE_TOKEN"),
		Level:         getenv("LEVEL_NAME"),
		Renderer:      or(getenv("RENDERER"), RendererUnmined),
		UnminedURL:    or(getenv("UNMINED_URL"), DefaultUnminedURL),
		UnminedSHA256: strings.ToLower(or(getenv("UNMINED_SHA256"), DefaultUnminedSHA256)),
		InternalAddr:  or(getenv("INTERNAL_ADDR"), ":9090"),
		InternalToken: getenv("INTERNAL_TOKEN"),
	}
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if u, err := url.Parse(c.BridgeURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		fail("BRIDGE_URL must be an http(s) URL, got %q", c.BridgeURL)
	}
	if c.BridgeToken == "" {
		fail("BRIDGE_TOKEN is required")
	}
	if c.Level == "" || strings.ContainsAny(c.Level, `/\`) || c.Level == "." || c.Level == ".." {
		fail("LEVEL_NAME must be the world's directory name, got %q", c.Level)
	}
	if c.Renderer != RendererUnmined && c.Renderer != RendererNative {
		fail("RENDERER must be %s or %s, got %q", RendererUnmined, RendererNative, c.Renderer)
	}
	if u, err := url.Parse(c.UnminedURL); err != nil || u.Scheme != "https" || u.Host == "" {
		fail("UNMINED_URL must be an https URL, got %q", c.UnminedURL)
	}
	if raw, err := hex.DecodeString(c.UnminedSHA256); err != nil || len(raw) != 32 {
		fail("UNMINED_SHA256 must be 64 hex characters")
	}

	// The map shows where every base is, so the absence of a login is
	// something to ask for, never something to fall into.
	disabled, err := strconv.ParseBool(or(getenv("AUTH_DISABLED"), "false"))
	if err != nil {
		fail("AUTH_DISABLED must be true or false")
	}
	c.Login = !disabled
	if (c.Login || c.InternalToken != "") && len(c.InternalToken) < minTokenLength {
		fail("INTERNAL_TOKEN must be at least %d characters; set AUTH_DISABLED=true and leave it unset to run with no login", minTokenLength)
	}
	if c.SessionTTL, err = time.ParseDuration(or(getenv("SESSION_TTL"), "168h")); err != nil || c.SessionTTL <= 0 {
		fail("SESSION_TTL must be a positive duration")
	}

	// Off unless a secret is given. The messages name the variable and
	// never the value.
	c.ServiceSessionTTL = 10 * time.Minute
	if c.ServiceSecret = getenv("SERVICE_SESSION_SECRET"); c.ServiceSecret != "" {
		if len(c.ServiceSecret) < auth.MinServiceSecret {
			fail("SERVICE_SESSION_SECRET must be at least %d characters; leave it unset to have no service sessions", auth.MinServiceSecret)
		}
		// Each of the other two can do more than look: one logs in as any
		// player, the other speaks to the game server's console.
		if c.ServiceSecret == c.InternalToken || c.ServiceSecret == c.BridgeToken {
			fail("SERVICE_SESSION_SECRET must be a secret of its own, not INTERNAL_TOKEN or BRIDGE_TOKEN")
		}
		if !c.Login {
			fail("SERVICE_SESSION_SECRET needs the login: with AUTH_DISABLED=true there is no session to issue")
		}
		if c.ServiceSessionTTL, err = time.ParseDuration(or(getenv("SERVICE_SESSION_TTL"), "10m")); err != nil || c.ServiceSessionTTL < auth.MinServiceTTL || c.ServiceSessionTTL > auth.MaxServiceTTL {
			fail("SERVICE_SESSION_TTL must be a duration between %s and %s", auth.MinServiceTTL, auth.MaxServiceTTL)
		}
	}

	if c.Admin, err = strconv.ParseBool(or(getenv("ADMIN_ENABLED"), "false")); err != nil {
		fail("ADMIN_ENABLED must be true or false")
	}
	if c.Passkeys, err = strconv.ParseBool(or(getenv("PASSKEYS_ENABLED"), "false")); err != nil {
		fail("PASSKEYS_ENABLED must be true or false")
	}
	if c.Passkeys && c.Login && !c.Admin {
		fail("PASSKEYS_ENABLED needs ADMIN_ENABLED: only an admin may add a passkey")
	}
	if c.XboxLogin, err = strconv.ParseBool(or(getenv("XBOX_LOGIN_ENABLED"), "false")); err != nil {
		fail("XBOX_LOGIN_ENABLED must be true or false")
	}
	if c.XboxAllowlist, err = strconv.ParseBool(or(getenv("XBOX_ALLOWLIST"), "false")); err != nil {
		fail("XBOX_ALLOWLIST must be true or false")
	}
	if c.XboxLogin && c.Login {
		c.XboxClientID = getenv("XBOX_CLIENT_ID")
		if !guid.MatchString(c.XboxClientID) {
			fail("XBOX_CLIENT_ID must be the app registration's application (client) ID, a GUID")
		}
		secret, serr := xboxSecret(getenv)
		if serr != nil {
			fail("%v", serr)
		}
		c.XboxClientSecret = secret
	}
	// A passkey is bound to the exact host it was made on, so anything but
	// a bare https origin would make passkeys nobody can use; the Xbox
	// redirect URI is made from the same origin and is registered with
	// Microsoft exactly. The browser compares both strings as it writes
	// them, lower case and with no trailing colon, and an IP address
	// cannot be an RP ID.
	if (c.Passkeys || c.XboxLogin) && c.Login {
		raw := getenv("PUBLIC_ORIGIN")
		u, perr := url.Parse(raw)
		if perr != nil || u.Scheme != "https" || u.Host == "" || strings.HasSuffix(u.Host, ":") || u.Port() != "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil || net.ParseIP(u.Hostname()) != nil || rewrittenByBrowsers(u.Hostname()) {
			fail("PUBLIC_ORIGIN must be the map's https origin by an ASCII name with no trailing dot, with no port, path or fragment, got %q", raw)
		} else {
			h := strings.ToLower(u.Hostname())
			c.PublicOrigin, c.PasskeyRPID = "https://"+h, h
		}
	}
	// No login means no player, and so no admin. The switches are turned off
	// here, after which nothing about them is checked; the caller logs it.
	if !c.Login {
		c.Admin, c.Passkeys, c.XboxLogin = false, false, false
	}

	if c.Refresh, err = time.ParseDuration(or(getenv("REFRESH_INTERVAL"), "15m")); err != nil {
		fail("REFRESH_INTERVAL: %v", err)
	} else if c.Refresh < minRefresh {
		fail("REFRESH_INTERVAL must be at least %s, got %s", minRefresh, c.Refresh)
	}
	if c.Quiet, err = schedule.ParseQuiet(getenv("QUIET_UTC")); err != nil {
		fail("QUIET_UTC: %v", err)
	}
	if c.ChunkProcessors, err = strconv.Atoi(or(getenv("RENDER_CHUNK_PROCESSORS"), "1")); err != nil || c.ChunkProcessors < 1 || c.ChunkProcessors > 64 {
		fail("RENDER_CHUNK_PROCESSORS must be between 1 and 64")
	}
	// The nether is 128 blocks tall with bedrock at both ends.
	if c.NetherTopY, err = strconv.Atoi(or(getenv("NETHER_TOP_Y"), "100")); err != nil || c.NetherTopY < 1 || c.NetherTopY > 127 {
		fail("NETHER_TOP_Y must be between 1 and 127")
	}
	if c.NetherLevels, err = parseNetherLevels(getenv("NETHER_LEVELS"), c.NetherTopY); err != nil {
		fail("NETHER_LEVELS: %v", err)
	}

	if c.Live, err = strconv.ParseBool(or(getenv("LIVE_ENABLED"), "true")); err != nil {
		fail("LIVE_ENABLED must be true or false")
	}
	if c.LivePollWait, err = time.ParseDuration(or(getenv("LIVE_POLL_WAIT"), "2s")); err != nil || c.LivePollWait < 100*time.Millisecond || c.LivePollWait > maxLivePollWait {
		fail("LIVE_POLL_WAIT must be a duration between 100ms and %s", maxLivePollWait)
	}
	// The pack samples once a second, so a shorter life than that would
	// blink every marker off between samples.
	if c.LiveTTL, err = time.ParseDuration(or(getenv("LIVE_TTL"), "10s")); err != nil || c.LiveTTL < 2*time.Second || c.LiveTTL > 10*time.Minute {
		fail("LIVE_TTL must be a duration between 2s and 10m")
	}
	if c.LiveKeepalive, err = time.ParseDuration(or(getenv("LIVE_KEEPALIVE"), "15s")); err != nil || c.LiveKeepalive < time.Second || c.LiveKeepalive > maxLiveKeepalive {
		fail("LIVE_KEEPALIVE must be a duration between 1s and %s: connections idle for %s are cut on the way to the browser", maxLiveKeepalive, pathIdleTimeout)
	}
	if c.LiveMaxEntities, err = strconv.Atoi(or(getenv("LIVE_MAX_ENTITIES"), "1000")); err != nil || c.LiveMaxEntities < 1 || c.LiveMaxEntities > maxLiveEntities {
		fail("LIVE_MAX_ENTITIES must be between 1 and %d", maxLiveEntities)
	}

	if c.Markers, err = strconv.ParseBool(or(getenv("MARKERS_ENABLED"), "true")); err != nil {
		fail("MARKERS_ENABLED must be true or false")
	}
	if c.AgentURL = getenv("AGENT_URL"); c.AgentURL != "" {
		if u, err := url.Parse(c.AgentURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			fail("AGENT_URL must be the http(s) address of the server agent, got %q", c.AgentURL)
		}
		// The agent is asked with the internal token, and waypoints belong
		// to whoever is logged in.
		if !c.Login {
			fail("AGENT_URL needs the login: without one there is no player to show waypoints to")
		}
	}

	if c.Icons, err = strconv.ParseBool(or(getenv("ICONS_ENABLED"), "true")); err != nil {
		fail("ICONS_ENABLED must be true or false")
	}
	// It becomes part of an address, so it is held to what a tag or a
	// commit can be.
	if c.IconsRef = or(getenv("ICONS_REF"), DefaultIconsRef); !iconsRef.MatchString(c.IconsRef) {
		fail("ICONS_REF must be a tag or commit of the samples repository, got %q", c.IconsRef)
	}

	if c.Structures, err = strconv.ParseBool(or(getenv("STRUCTURES_ENABLED"), "true")); err != nil {
		fail("STRUCTURES_ENABLED must be true or false")
	}
	withheld := or(strings.TrimSpace(getenv("STRUCTURES_WITHHELD")), DefaultStructuresWithheld)
	if withheld == withholdNothing {
		withheld = ""
	}
	for _, name := range strings.FieldsFunc(withheld, func(r rune) bool { return r == ',' || r == ' ' }) {
		kind := structures.Kind(name)
		if _, known := structures.InfoOf(kind); !known {
			fail("STRUCTURES_WITHHELD names %q, which is no kind of structure the map shows", name)
			continue
		}
		if !slices.Contains(c.StructuresWithheld, kind) {
			c.StructuresWithheld = append(c.StructuresWithheld, kind)
		}
	}
	if c.StructureSeedSearch, err = strconv.ParseBool(or(getenv("STRUCTURE_SEED_SEARCH"), "true")); err != nil {
		fail("STRUCTURE_SEED_SEARCH must be true or false")
	}
	if raw := strings.TrimSpace(getenv("STRUCTURE_SEED")); raw != "" {
		// A whole world seed is taken as the game takes it, by its low 32
		// bits, so the number the server prints can be given as it is. The
		// value is left out of the message: it is as good as the seed.
		if seed, err := strconv.ParseInt(raw, 10, 64); err != nil {
			fail("STRUCTURE_SEED must be a whole number: a world seed, or the 32 bits of one from 0 to 4294967295")
		} else {
			// The low four bytes, taken as bytes so that cutting the seed
			// down reads as meant and not as a conversion left unchecked.
			seed32 := binary.LittleEndian.Uint32(binary.LittleEndian.AppendUint64(nil, uint64(seed)))
			c.StructureSeed = &seed32
		}
	}

	// Unlike the older features these start off: the biome pass costs about
	// ten seconds of a CPU per reading, and an image update must not switch
	// that on by itself.
	if c.Biomes, err = strconv.ParseBool(or(getenv("BIOMES_ENABLED"), "false")); err != nil {
		fail("BIOMES_ENABLED must be true or false")
	}
	// Off until asked for: a tile costs a sixth of a second of a CPU the
	// game server shares, and the Nether's floors a ten second pass.
	if c.Layers, err = strconv.ParseBool(or(getenv("LAYERS_ENABLED"), "false")); err != nil {
		fail("LAYERS_ENABLED must be true or false")
	}
	c.LayersCacheMB, c.LayersMaxRenders = 64, 2
	if c.Layers {
		if c.LayersCacheMB, err = strconv.Atoi(or(getenv("LAYERS_CACHE_MB"), "64")); err != nil || c.LayersCacheMB < 1 || c.LayersCacheMB > 1024 {
			fail("LAYERS_CACHE_MB must be between 1 and 1024")
		}
		if c.LayersMaxRenders, err = strconv.Atoi(or(getenv("LAYERS_MAX_RENDERS"), "2")); err != nil || c.LayersMaxRenders < 1 || c.LayersMaxRenders > 8 {
			fail("LAYERS_MAX_RENDERS must be between 1 and 8")
		}
	}
	if c.Trails, err = strconv.ParseBool(or(getenv("TRAILS_ENABLED"), "false")); err != nil {
		fail("TRAILS_ENABLED must be true or false")
	}
	c.TrailMaxAge, c.TrailMaxPoints = 24*time.Hour, 5000
	// Trails are held in memory for every player seen, so both limits have
	// a ceiling: at the top of each, 64 players come to about 100 MB. A
	// disabled feature does not fail startup over its limits.
	if c.Trails {
		if c.TrailMaxAge, err = time.ParseDuration(or(getenv("TRAILS_MAX_AGE"), "24h")); err != nil || c.TrailMaxAge < time.Minute || c.TrailMaxAge > maxTrailAge {
			fail("TRAILS_MAX_AGE must be a duration between 1m and %s", maxTrailAge)
		}
		if c.TrailMaxPoints, err = strconv.Atoi(or(getenv("TRAILS_MAX_POINTS"), "5000")); err != nil || c.TrailMaxPoints < 10 || c.TrailMaxPoints > maxTrailPoints {
			fail("TRAILS_MAX_POINTS must be between 10 and %d", maxTrailPoints)
		}
	}

	// Off until asked for, as the other later features are: it writes to
	// the volume every day and never deletes.
	if c.History, err = strconv.ParseBool(or(getenv("HISTORY_ENABLED"), "false")); err != nil {
		fail("HISTORY_ENABLED must be true or false")
	}
	if c.HistoryDir = or(getenv("HISTORY_DIR"), filepath.Join(c.DataDir, "history")); c.History && !filepath.IsAbs(c.HistoryDir) {
		fail("HISTORY_DIR must be an absolute path, got %q", c.HistoryDir)
	}
	return c, errors.Join(errs...)
}

// maxNetherLevels is how many cuts beside the default one may be asked for.
// Each is a full render, of about the same cost as the nether's own, on a
// CPU the game server shares.
const maxNetherLevels = 3

var levelLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 -]{0,11}$`)

// parseNetherLevels reads "<top y>:<label>" pairs separated by commas. The
// label is what the page's picker shows, so it is short and plain.
func parseNetherLevels(raw string, defaultTopY int) ([]render.NetherLevel, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var levels []render.NetherLevel
	labels := []string{strings.ToLower(render.DefaultNetherLabel)}
	for _, item := range strings.Split(raw, ",") {
		y, label, ok := strings.Cut(strings.TrimSpace(item), ":")
		top, err := strconv.Atoi(strings.TrimSpace(y))
		label = strings.TrimSpace(label)
		switch {
		case !ok || err != nil:
			return nil, fmt.Errorf("%q is not <y>:<label>, as in 66:Mid", item)
		case top < 1 || top > 127:
			return nil, fmt.Errorf("the height %d is outside 1 to 127", top)
		case top == defaultTopY || slices.ContainsFunc(levels, func(l render.NetherLevel) bool { return l.TopY == top }):
			return nil, fmt.Errorf("the height %d is given twice, or is NETHER_TOP_Y", top)
		case !levelLabel.MatchString(label):
			return nil, fmt.Errorf("the label %q must be 1 to 12 letters, digits, spaces or hyphens, starting with a letter or digit", label)
		case slices.Contains(labels, strings.ToLower(label)):
			return nil, fmt.Errorf("the label %q is used twice, or is the default level's", label)
		}
		labels = append(labels, strings.ToLower(label))
		levels = append(levels, render.NetherLevel{TopY: top, Label: label})
		if len(levels) > maxNetherLevels {
			return nil, fmt.Errorf("at most %d levels beside the default one", maxNetherLevels)
		}
	}
	return levels, nil
}

func or(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
