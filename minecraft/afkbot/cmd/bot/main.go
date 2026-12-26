// Command bot holds a player slot on a Bedrock server so the chunks around it
// stay loaded.
//
// That is the whole job. It does not answer chat, run commands or persist
// anything: minecraft-server-agent does those, and keeping this program to
// presence alone is what stops the two overlapping (docs/decisions.md).
package main

import (
	"context"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/afkbot/internal/config"
	"github.com/jdwillmsen/gameops/minecraft/afkbot/internal/liveness"
	"github.com/jdwillmsen/gameops/minecraft/afkbot/internal/logging"
	"github.com/jdwillmsen/gameops/minecraft/afkbot/internal/mcaddr"
	"github.com/jdwillmsen/gameops/minecraft/afkbot/internal/mcauth"
	"github.com/jdwillmsen/gameops/minecraft/afkbot/internal/mcdial"
	"github.com/jdwillmsen/gameops/minecraft/afkbot/internal/mcproto"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/librarylog"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/presence"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/skin"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/oauth2"
)

// A session lasting at least this long is treated as healthy and resets the
// reconnect backoff. Without it, a bot that connects and is immediately kicked
// retries as eagerly as one recovering from a momentary blip.
const stableSession = 60 * time.Second

// connectTimeout bounds reaching the server at all. It is how long a server
// that is down takes to be reported as a failed session.
const connectTimeout = 30 * time.Second

// netherNetConnectTimeout replaces connectTimeout for NetherNet addresses.
// Reaching the server there is signaling over HTTP, then ICE, DTLS and SCTP
// before the first game packet, and the Xbox and PlayFab sign-in that runs
// first counts against the same budget.
const netherNetConnectTimeout = 60 * time.Second

// spawnTimeout bounds the wait for the world once the server has answered.
// Far longer than connectTimeout on purpose: a server that has just started
// loads its world for the first player to log in, which took 22s the one
// time it was measured, and giving up on a login the server goes on to
// complete is worse than waiting for it.
const spawnTimeout = 90 * time.Second

// Bounds one poll of the agent, so a hung agent delays the next answer
// rather than stopping the poller.
const presenceTimeout = 5 * time.Second

// version is what the bot reports to the agent. The image build stamps the
// release into it; a plain go build reports "dev".
var version = "dev"

func main() {
	log := logging.New(os.Getenv("LOG_LEVEL"))

	cfg, err := config.Load()
	if err != nil {
		log.Error("config_invalid", logging.Fields{"error": err.Error()})
		os.Exit(1)
	}

	if cfg.PortConflict() {
		log.Warn("mc_port_ignored", logging.Fields{
			"reason":  "MC_HOST is a URL that carries its own port, which wins",
			"mc_host": cfg.Host,
			"mc_port": cfg.Port,
		})
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// The device code is printed by design: the first start against a fresh
	// cache genuinely needs a human, and this is the only place it appears.
	ts, err := mcauth.TokenSource(ctx, cfg.AuthCacheDir, cfg.Username, os.Stdout)
	if err != nil {
		log.Error("auth_failed", logging.Fields{"error": err.Error()})
		os.Exit(1)
	}

	gate, runPresence := presenceGate(cfg, presenceLog{log})
	if runPresence != nil {
		go runPresence(ctx)
	}

	runConnectLoop(ctx, cfg, gate, func(ctx context.Context, spawned func()) error {
		return session(ctx, cfg, ts, log, spawned)
	}, log)
}

// presenceGate returns what the connect loop waits on, and the poller to run
// beside it when PRESENCE_URL is set.
func presenceGate(cfg config.Config, log presence.Logger) (presence.Gate, func(context.Context)) {
	p := cfg.Presence
	if !p.Enabled() {
		return presence.AlwaysPresent{}, nil
	}
	client := presence.NewClient(p.URL, p.ActorID, p.Token, &http.Client{Timeout: presenceTimeout})
	r := presence.NewReconciler(client, p.Default, time.Duration(p.PollMs)*time.Millisecond, version, log)
	log.Info("presence_enabled", logging.Fields{
		"actor_id": p.ActorID,
		"url":      redactedURL(p.URL),
		"default":  string(p.Default),
		"poll_ms":  p.PollMs,
	})
	return r, r.Run
}

// presenceLog exists because Go method sets do not unify the named
// logging.Fields with the plain map the shared presence package is written
// against.
type presenceLog struct{ l *logging.Logger }

func (a presenceLog) Info(e string, f map[string]any)  { a.l.Info(e, logging.Fields(f)) }
func (a presenceLog) Warn(e string, f map[string]any)  { a.l.Warn(e, logging.Fields(f)) }
func (a presenceLog) Error(e string, f map[string]any) { a.l.Error(e, logging.Fields(f)) }

// redactedURL hides a URL's userinfo password before it reaches the log.
// config.Load already proved p.URL parses, so the fallback here is normally
// unreached; it exists only so a caller that skips Load (a test, or a future
// caller) still cannot leak a password through this line.
func redactedURL(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Redacted()
	}
	return raw
}

// connectFunc runs one session until it ends, calling spawned once the bot
// is in the world.
type connectFunc func(ctx context.Context, spawned func()) error

// runConnectLoop keeps the bot connected for the life of the process, except
// while the gate holds it out.
//
// It reconnects rather than exiting, because exiting moves the retry loop into
// Kubernetes: a coarser backoff, a fresh pod, and a token reload on every
// attempt.
func runConnectLoop(ctx context.Context, cfg config.Config, gate presence.Gate, connect connectFunc, log *logging.Logger) {
	minDelay := time.Duration(cfg.ReconnectMinMs) * time.Millisecond
	maxDelay := time.Duration(cfg.ReconnectMaxMs) * time.Millisecond
	delay := minDelay
	first := true

	for {
		if ctx.Err() != nil {
			return
		}
		if !first {
			wait := jitter(delay)
			log.Info("reconnecting", logging.Fields{"in_ms": wait.Milliseconds()})
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return
			}
		}
		first = false

		sess, release, err := gate.Admit(ctx)
		if err != nil {
			return
		}
		started := time.Now()
		err = connect(sess, func() { gate.Connected(true) })
		lasted := time.Since(started)
		gate.Connected(false)
		parked := sess.Err() != nil
		release()
		if ctx.Err() != nil {
			return
		}
		if parked {
			// A deliberate disconnect is not a failure, so it neither grows
			// the backoff nor delays the return once the gate admits again.
			log.Info("session_parked", logging.Fields{"session_lasted_ms": lasted.Milliseconds()})
			delay = minDelay
			first = true
			continue
		}
		if err != nil {
			log.Error("session_error", logging.Fields{"error": err.Error(), "session_lasted_ms": lasted.Milliseconds()})
		} else {
			log.Info("session_ended", logging.Fields{"session_lasted_ms": lasted.Milliseconds()})
		}
		delay = backoff(delay, lasted, minDelay, maxDelay)
	}
}

// session runs one connection until it drops.
func session(ctx context.Context, cfg config.Config, ts oauth2.TokenSource, log *logging.Logger, spawned func()) error {
	// Without this the bot joins as a black silhouette under a SkinID
	// regenerated every connect: Bedrock skins are uploaded by the client from
	// its own installation, and a headless client has none.
	botSkin := botSkinFor(cfg, log)
	addr := cfg.Address()

	// The server upgrades itself to Mojang's latest on restart, and a point
	// release that only bumps the protocol number still gets this client
	// kicked before login -- which is how a whole fleet of bots goes offline
	// over a release that changed no packets. One ping per session buys the
	// server's own number to announce.
	proto := mcproto.Negotiate(ctx, addr, func(ad mcproto.Advertisement) {
		log.Warn("protocol_spoofed", logging.Fields{
			"compiled_protocol":   minecraft.DefaultProtocol.ID(),
			"advertised_protocol": ad.Protocol,
			"server_version":      ad.Version,
		})
	})

	dialer, library := newDialer(ts, proto, login.ClientData{
		SkinID:            botSkin.ID,
		SkinData:          botSkin.Data,
		SkinImageWidth:    botSkin.Width,
		SkinImageHeight:   botSkin.Height,
		ArmSize:           botSkin.ArmSize(),
		SkinResourcePatch: botSkin.ResourcePatch(),
	}, log)
	defer library.Close()

	connect := connectTimeout
	if mcaddr.IsNetherNet(addr) {
		connect = netherNetConnectTimeout
	}
	conn, err := mcdial.Dial(ctx, dialer, addr, connect, spawnTimeout)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer func() { _ = conn.Close() }()

	// ReadPacket does not watch ctx, so without this a park would take effect
	// only when the server next sent something, and the player would stay
	// listed until then.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	if err := conn.DoSpawnContext(ctx); err != nil {
		return fmt.Errorf("spawn: %w", err)
	}
	log.Info("spawned", logging.Fields{
		"xuid":          conn.IdentityData().XUID,
		"view_distance": cfg.ViewDistance,
	})
	spawned()

	// The reason this program exists. Without a chunk radius request the
	// server has no view distance to honour for this client, and a bot that
	// loads nothing is indistinguishable from a healthy one until someone
	// notices the farm has stopped.
	if err := conn.WritePacket(&packet.RequestChunkRadius{
		ChunkRadius:    int32(cfg.ViewDistance),
		MaxChunkRadius: cfg.ViewDistance,
	}); err != nil {
		return fmt.Errorf("request chunk radius: %w", err)
	}
	// Until the loading screen is ended BDS holds the bot under a
	// loading-screen ability layer and silently drops its input: the facing
	// and every seat click were ignored on FWB before this was sent.
	if err := conn.WritePacket(&packet.ServerBoundLoadingScreen{Type: packet.LoadingScreenTypeEnd}); err != nil {
		return fmt.Errorf("end loading screen: %w", err)
	}

	gd := conn.GameData()
	held := newPose()
	poseEvents := newPoseLog(log)
	held.set(gd.PlayerPosition, gd.Pitch)
	if cfg.HasFacing {
		go holdFacing(ctx, conn, held, cfg.Facing, inputTick, newTickCounter())
	}

	var stow *stower
	// A seat needs the hands known to be empty, so it brings the stow with it.
	if cfg.Stow || cfg.HasSeat {
		stow = newStower(log)
	}
	var seat *seater
	if cfg.HasSeat {
		seat = newSeater(log, cfg.Seat)
	}

	respawner := liveness.New(gd.EntityRuntimeID)

	for {
		if ctx.Err() != nil {
			return nil
		}
		pk, err := conn.ReadPacket()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("read: %w", err)
		}

		held.track(pk, gd.EntityRuntimeID, gd.EntityUniqueID)
		poseEvents.event(pk, gd.EntityRuntimeID, gd.EntityUniqueID)
		if stow != nil {
			stow.handle(pk, conn, gd.EntityRuntimeID)
		}
		if seat != nil {
			seat.step(conn, held, poseEvents, gd.EntityRuntimeID, stow.selected, stow.selectedEmpty())
		}

		// A dead bot holds no chunks, and nothing outside this loop can tell
		// it is dead: the session stays open and the pod stays ready. Measured
		// on the agent on 2026-09-08 before this was handled.
		if handled, err := respawner.Handle(pk, conn); err != nil {
			log.Error("respawn_failed", logging.Fields{"error": err.Error()})
		} else if handled {
			held.setPaused(respawner.Dead())
			if respawner.Dead() {
				log.Info("died", logging.Fields{"requesting_respawn": true})
			} else {
				log.Info("respawned", nil)
				// The radius is per-session state the server drops when the
				// player is replaced, so it is asked for again rather than
				// assumed to have survived.
				if err := conn.WritePacket(&packet.RequestChunkRadius{
					ChunkRadius:    int32(cfg.ViewDistance),
					MaxChunkRadius: cfg.ViewDistance,
				}); err != nil {
					return fmt.Errorf("request chunk radius after respawn: %w", err)
				}
			}
		}

		if radius, ok := pk.(*packet.ChunkRadiusUpdated); ok {
			// Logged because it is the server's answer to the request above,
			// and the only evidence the bot is loading what it asked for.
			log.Info("chunk_radius_granted", logging.Fields{"radius": radius.ChunkRadius})
		}
	}
}

// backoff doubles up to a ceiling, resetting when a session proved stable.
func backoff(current, lasted, min, max time.Duration) time.Duration {
	if lasted >= stableSession {
		return min
	}
	if next := current * 2; next < max {
		return next
	}
	return max
}

// jitter spreads reconnects so a server restart does not have every bot
// returning in lockstep, which is how a recovering server is hit hardest at
// the moment it can least take it.
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	return d/2 + time.Duration(rand.Int63n(int64(d/2)+1))
}

// botSkinFor picks the skin for a join: a hand-painted <username>.png in
// SKIN_DIR first, then the deployment's theme.
func botSkinFor(cfg config.Config, log *logging.Logger) skin.Skin {
	custom, found, err := skin.Override(cfg.SkinDir, cfg.Username)
	if err != nil {
		log.Error("skin_override_invalid", logging.Fields{"error": err.Error()})
	}
	if found {
		return custom
	}
	if themed, ok := skin.ForTheme(cfg.Username, cfg.SkinTheme); ok {
		return themed
	}
	return skin.For(cfg.Username)
}

// newDialer is the login the bot connects with, and the log its libraries
// complain into, which the caller closes with the session.
func newDialer(ts oauth2.TokenSource, proto minecraft.Protocol, client login.ClientData, log *logging.Logger) (minecraft.Dialer, *librarylog.Log) {
	library := librarylog.New(libraryLogSink(log), time.Now)
	return minecraft.Dialer{
		TokenSource: ts,
		Protocol:    proto,
		ClientData:  client,
		// Unset, the libraries discard why they closed a connection and the
		// read that follows only says it is closed.
		ErrorLog: library.Logger(),
	}, library
}

// libraryLogSink writes what the network libraries complain about as its own
// event, the one crew units use.
func libraryLogSink(log *logging.Logger) func(string, map[string]any) {
	return func(level string, f map[string]any) {
		if level == "error" {
			log.Error("library_log", f)
			return
		}
		log.Warn("library_log", f)
	}
}
