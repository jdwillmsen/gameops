package mcdial

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/df-mc/go-nethernet"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// slowWorld is a Bedrock server whose world takes spawnDelay to spawn a
// player, and which -- like the real one -- refuses a login from a player it
// believes is still connected.
type slowWorld struct {
	listener *minecraft.Listener
	// dialAddr overrides the listener's own address where clients reach the
	// server some other way, as they do a NetherNet one.
	dialAddr   string
	spawnDelay time.Duration

	mu      sync.Mutex
	held    map[string]bool
	refused int
	// left receives a player's name when the server learns it has gone.
	left chan string
}

func startSlowWorld(t *testing.T, spawnDelay time.Duration) *slowWorld {
	t.Helper()
	return startWorldOn(t, spawnDelay, nil, "127.0.0.1:0", "")
}

// startNetherNetWorld is the same server behind a NetherNet signaling port.
func startNetherNetWorld(t *testing.T, spawnDelay time.Duration) *slowWorld {
	t.Helper()
	// The signaling server binds its own socket, so a port is reserved first
	// and handed over: the URL clients dial has to be known up front.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	hostport := l.Addr().String()
	_ = l.Close()
	return startWorldOn(t, spawnDelay, minecraft.NetherNet{ListenConfig: nethernet.ListenConfig{AllowAnonymous: true}}, hostport, "http://"+hostport)
}

func startWorldOn(t *testing.T, spawnDelay time.Duration, network minecraft.Network, listenAddr, dialAddr string) *slowWorld {
	t.Helper()
	cfg := minecraft.ListenConfig{AuthenticationDisabled: true}
	var (
		listener *minecraft.Listener
		err      error
	)
	if network == nil {
		listener, err = cfg.Listen("raknet", listenAddr)
	} else {
		listener, err = cfg.ListenNetwork(network, listenAddr)
	}
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	w := &slowWorld{
		dialAddr:   dialAddr,
		listener:   listener,
		spawnDelay: spawnDelay,
		held:       map[string]bool{},
		left:       make(chan string, 16),
	}
	t.Cleanup(func() { _ = listener.Close() })
	go w.accept()
	return w
}

func (w *slowWorld) address() string {
	if w.dialAddr != "" {
		return w.dialAddr
	}
	return w.listener.Addr().String()
}

func (w *slowWorld) refusals() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.refused
}

func (w *slowWorld) accept() {
	for {
		c, err := w.listener.Accept()
		if err != nil {
			return
		}
		conn := c.(*minecraft.Conn)
		name := conn.IdentityData().DisplayName

		w.mu.Lock()
		if w.held[name] {
			w.refused++
			w.mu.Unlock()
			_ = w.listener.Disconnect(conn, "")
			continue
		}
		w.held[name] = true
		w.mu.Unlock()

		go w.play(conn, name)
	}
}

// play holds the player's session for as long as the server has no reason to
// think the client is gone, which is the whole of what makes a ghost.
func (w *slowWorld) play(conn *minecraft.Conn, name string) {
	select {
	case <-time.After(w.spawnDelay):
		_ = conn.StartGameContext(conn.Context(), minecraft.GameData{})
	case <-conn.Context().Done():
	}
	<-conn.Context().Done()

	w.mu.Lock()
	delete(w.held, name)
	w.mu.Unlock()
	w.left <- name
}

func dialerFor(name string) minecraft.Dialer {
	return minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: name}}
}

// The failure this package exists for: the world spawns the player after the
// client has stopped waiting. The server must learn the client left, and the
// next login must be let in.
func TestDialThatGivesUpBeforeSpawnLeavesNoSession(t *testing.T) {
	world := startSlowWorld(t, 1500*time.Millisecond)

	// The transport comes up well inside connect; the spawn does not arrive
	// inside spawn.
	_, err := Dial(context.Background(), dialerFor("Agent"), world.address(), 400*time.Millisecond, 100*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Dial error = %v, want a deadline", err)
	}
	if !strings.Contains(err.Error(), "awaiting spawn") {
		t.Errorf("Dial error = %q, want it to say the server had been reached", err)
	}

	select {
	case name := <-world.left:
		if name != "Agent" {
			t.Fatalf("server saw %q leave, want Agent", name)
		}
	case <-time.After(10 * time.Second):
		// Not fatal: the redial below shows what holding it costs.
		t.Error("server still holds the abandoned session after 10s: the client never told it it left")
	}

	conn, err := Dial(context.Background(), dialerFor("Agent"), world.address(), 5*time.Second, 20*time.Second)
	if err != nil {
		t.Fatalf("redial after giving up: %v (server refused %d logins)", err, world.refusals())
	}
	_ = conn.Close()
	if n := world.refusals(); n != 0 {
		t.Errorf("server refused %d logins, want 0", n)
	}
}

// A spawn slower than the connect budget is not a failure: the server
// answered, and the spawn budget is what the wait is measured against.
func TestDialWaitsPastConnectBudgetForSpawn(t *testing.T) {
	world := startSlowWorld(t, 1500*time.Millisecond)

	started := time.Now()
	conn, err := Dial(context.Background(), dialerFor("Agent"), world.address(), time.Second, 20*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if waited := time.Since(started); waited < time.Second {
		t.Errorf("spawned after %v, want it to have outlasted the 1s connect budget", waited)
	}
	if err := conn.DoSpawnContext(context.Background()); err != nil {
		t.Errorf("DoSpawnContext on a dialled connection: %v", err)
	}
}

// A server that answers nothing is given up on at the connect budget, not
// at the far longer one a spawn is allowed.
func TestDialGivesUpOnSilentServerAtConnectBudget(t *testing.T) {
	silent, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = silent.Close() }()

	started := time.Now()
	_, err = Dial(context.Background(), dialerFor("Agent"), silent.LocalAddr().String(), 500*time.Millisecond, time.Minute)
	waited := time.Since(started)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Dial error = %v, want a deadline", err)
	}
	if strings.Contains(err.Error(), "awaiting spawn") {
		t.Errorf("Dial error = %q, want no claim that the server was reached", err)
	}
	if waited < 400*time.Millisecond || waited > 5*time.Second {
		t.Errorf("gave up after %v, want about the 500ms connect budget", waited)
	}
}

// Cancelling the caller's context ends a dial in either phase.
func TestDialStopsWhenCallerCancels(t *testing.T) {
	world := startSlowWorld(t, time.Minute)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(500*time.Millisecond, cancel)

	_, err := Dial(ctx, dialerFor("Agent"), world.address(), 5*time.Second, time.Minute)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Dial error = %v, want cancellation", err)
	}
	select {
	case <-world.left:
	case <-time.After(10 * time.Second):
		t.Fatal("server still holds the session of a cancelled dial after 10s")
	}
}

// The failure behind crew rejoining as "name(2)": a process that exits right
// after leaving must already have told the server, because nothing is left
// to send the goodbye afterwards.
func TestLeaveTellsServerBeforeReturning(t *testing.T) {
	world := startSlowWorld(t, 0)

	tr := &transport{connectBy: time.Now().Add(5 * time.Second)}
	conn, leave, err := dialOn(context.Background(), tr, dialerFor("Agent"), world.address(), 20*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	if err := conn.DoSpawnContext(context.Background()); err != nil {
		t.Fatalf("spawn: %v", err)
	}

	leave(5 * time.Second)

	// Close alone only marks the transport closing; its goodbye goes out on a
	// later tick, which a process that is exiting never gets to run.
	if tr.conn.(interface{ Context() context.Context }).Context().Err() == nil {
		t.Error("transport still open when leave returned: the goodbye has not been sent")
	}

	select {
	case name := <-world.left:
		if name != "Agent" {
			t.Fatalf("server saw %q leave, want Agent", name)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("server had not learned the player left by the time leave returned")
	}

	again, leaveAgain, err := DialWithLeave(context.Background(), dialerFor("Agent"), world.address(), 5*time.Second, 20*time.Second)
	if err != nil {
		t.Fatalf("rejoin: %v", err)
	}
	defer leaveAgain(time.Second)
	_ = again
	if n := world.refusals(); n != 0 {
		t.Errorf("server refused %d logins, want 0", n)
	}
	leave(time.Second) // idempotent
}

// The same guarantees over NetherNet, whose connection is torn down by Close
// itself rather than by a later tick -- so the server must learn of a gave-up
// dial just the same.
func TestNetherNetDialThatGivesUpBeforeSpawnLeavesNoSession(t *testing.T) {
	world := startNetherNetWorld(t, 8*time.Second)

	_, err := Dial(context.Background(), dialerFor("Agent"), world.address(), 4*time.Second, time.Second)
	if err == nil {
		t.Fatal("Dial succeeded before the world could spawn the player")
	}
	if !strings.Contains(err.Error(), "awaiting spawn") {
		t.Fatalf("Dial error = %q, want it to say the server had been reached", err)
	}

	select {
	case name := <-world.left:
		if name != "Agent" {
			t.Fatalf("server saw %q leave, want Agent", name)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("server still holds the abandoned session: the client never told it it left")
	}

	conn, err := Dial(context.Background(), dialerFor("Agent"), world.address(), 20*time.Second, 20*time.Second)
	if err != nil {
		t.Fatalf("redial after giving up: %v (server refused %d logins)", err, world.refusals())
	}
	_ = conn.Close()
}

func TestNetherNetLeaveTellsServerBeforeReturning(t *testing.T) {
	world := startNetherNetWorld(t, 0)

	conn, leave, err := DialWithLeave(context.Background(), dialerFor("Agent"), world.address(), 20*time.Second, 20*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	if err := conn.DoSpawnContext(context.Background()); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	leave(5 * time.Second)

	select {
	case name := <-world.left:
		if name != "Agent" {
			t.Fatalf("server saw %q leave, want Agent", name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server had not learned the player left")
	}
	leave(time.Second) // idempotent
}

// A signaling port with nothing behind it is a down server: the dial ends at
// the connect budget and claims no session.
func TestNetherNetDialGivesUpOnDeadSignalingAtConnectBudget(t *testing.T) {
	started := time.Now()
	_, err := Dial(context.Background(), dialerFor("Agent"), "http://127.0.0.1:1", time.Second, time.Minute)
	if err == nil {
		t.Fatal("Dial succeeded against nothing")
	}
	if strings.Contains(err.Error(), "awaiting spawn") {
		t.Errorf("Dial error = %q, want no claim that the server was reached", err)
	}
	if waited := time.Since(started); waited > 5*time.Second {
		t.Errorf("gave up after %v, want about the 1s connect budget", waited)
	}
}

// A server name containing ";" shifts the fields of the RakNet-style pong the
// library synthesises from a NetherNet server's status, so the field it reads
// as a redirect port holds something else -- here the game type, 0 -- and
// following it would replace the signaling port. The dial must keep the port
// it was given.
func TestNetherNetDialSurvivesSemicolonInServerName(t *testing.T) {
	world := startNetherNetWorld(t, 0)
	upstream, err := url.Parse(world.address())
	if err != nil {
		t.Fatalf("parse %q: %v", world.address(), err)
	}

	// The real server cannot be named this way -- it parses its own pong --
	// so the status a client reads is rewritten on the way through.
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	proxy.ModifyResponse = func(resp *http.Response) error {
		if resp.Request.Method != http.MethodGet || resp.Request.URL.Path != "/v1/join" {
			return nil
		}
		var status map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
			return err
		}
		_ = resp.Body.Close()
		status["name"] = "Crew;Lab"
		status["gameType"] = 0
		body, err := json.Marshal(status)
		if err != nil {
			return err
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
		resp.ContentLength = int64(len(body))
		resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
		return nil
	}
	front := httptest.NewServer(proxy)
	t.Cleanup(front.Close)

	conn, err := Dial(context.Background(), dialerFor("Agent"), front.URL, 20*time.Second, 20*time.Second)
	if err != nil {
		t.Fatalf("dial a server whose name contains ';': %v", err)
	}
	_ = conn.Close()
}

func TestNetherNetTransportLogsToTheDialersErrorLog(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tr := &transport{connectBy: time.Now(), netherNet: true}
	_, _, _ = dialOn(context.Background(), tr, minecraft.Dialer{ErrorLog: log}, "http://127.0.0.1:1", 0)
	if got := tr.nether().Log; got != log {
		t.Errorf("NetherNet log = %p, want the dialer's %p", got, log)
	}
}

// A server that has just started sends batches far past the library's 16 MB
// default, which the library answers by closing the connection.
func TestDialReadsABatchPastTheLibraryDefaultLimit(t *testing.T) {
	cfg := minecraft.ListenConfig{AuthenticationDisabled: true}
	listener, err := cfg.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	const size = 17 << 20
	go func() {
		c, err := listener.Accept()
		if err != nil {
			return
		}
		conn := c.(*minecraft.Conn)
		if conn.StartGameContext(conn.Context(), minecraft.GameData{}) != nil {
			return
		}
		_ = conn.WritePacket(&packet.LevelChunk{RawPayload: make([]byte, size)})
		_ = conn.Flush()
	}()

	conn, leave, err := DialWithLeave(context.Background(), dialerFor("Agent"), listener.Addr().String(), 5*time.Second, 20*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer leave(time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := conn.DoSpawnContext(ctx); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	for {
		pk, err := conn.ReadPacket()
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if chunk, ok := pk.(*packet.LevelChunk); ok {
			if len(chunk.RawPayload) != size {
				t.Fatalf("payload is %d bytes, want %d", len(chunk.RawPayload), size)
			}
			return
		}
	}
}
