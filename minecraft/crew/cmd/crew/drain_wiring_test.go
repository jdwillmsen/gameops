package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/oauth2"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/config"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/drain"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/life"
)

type drainController struct {
	mu           sync.Mutex
	word         string
	phase        string
	capabilities []string
	squadPosts   int
}

func (c *drainController) say(word string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.word = word
}

func (c *drainController) read() (phase string, capabilities []string, squadPosts int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.phase, c.capabilities, c.squadPosts
}

func (c *drainController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var said struct {
		Phase        string   `json:"phase"`
		Capabilities []string `json:"capabilities"`
	}
	_ = json.Unmarshal(body, &said)
	c.mu.Lock()
	switch {
	case strings.HasPrefix(r.URL.Path, "/v1/squads/"):
		if r.Method == http.MethodPost {
			c.squadPosts++
		}
	case said.Phase != "":
		c.phase = said.Phase
		if said.Capabilities != nil {
			c.capabilities = said.Capabilities
		}
	}
	if p := r.Header.Get("X-Crew-Phase"); p != "" {
		c.phase = p
	}
	word := c.word
	c.mu.Unlock()
	if r.Method == http.MethodGet {
		time.Sleep(100 * time.Millisecond)
		if word != "" {
			w.Header().Set("X-Crew-Drain", word)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_, _ = w.Write([]byte(`{"state":"ready","drain":false}`))
}

func comesTrue(t *testing.T, within time.Duration, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(within); !ok(); {
		if time.Now().After(deadline) {
			t.Fatalf("never %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Runs a warrior end to end against a fake server and controller, so that
// unplugging any part of a drain from the process fails here.
func TestARunningUnitIsDrainedAndParked(t *testing.T) {
	listener, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu     sync.Mutex
		emotes int
	)
	world := &netherNetWorld{listener: listener, held: map[string]bool{}, left: make(chan string, 16)}
	world.onPacket = func(pk packet.Packet) {
		if e, ok := pk.(*packet.Emote); ok && e.EmoteID == drainEmote {
			mu.Lock()
			emotes++
			mu.Unlock()
		}
	}
	emoted := func() int {
		mu.Lock()
		defer mu.Unlock()
		return emotes
	}
	t.Cleanup(func() { _ = listener.Close() })
	go world.accept()

	controller := &drainController{}
	server := httptest.NewServer(controller)
	t.Cleanup(server.Close)

	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"MC_HOST": host, "MC_PORT": port, "MC_OFFLINE": "true", "MC_USERNAME": "crew-01",
		"CREW_ROLE": "vanguard", "CONTROL_URL": server.URL, "CONTROL_TOKEN": "t",
		"RECONNECT_MIN_MS": "50", "RECONNECT_MAX_MS": "50",
		"DRAIN_FILE": filepath.Join(t.TempDir(), "drain"), "STATUS_ADDR": freeAddr(t),
	} {
		t.Setenv(k, v)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	open := func(context.Context, config.Config) (oauth2.TokenSource, error) { return nil, nil }
	go func() { done <- run(ctx, cancel, cfg, open, logging.New("")) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	statePhase := func() string {
		resp, err := (&http.Client{Timeout: time.Second}).Get("http://" + cfg.StatusAddr + "/v1/state")
		if err != nil {
			return "unreachable"
		}
		defer func() { _ = resp.Body.Close() }()
		var s struct {
			Phase string `json:"phase"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&s)
		return s.Phase
	}

	comesTrue(t, 30*time.Second, "reported kitting", func() bool { p, _, _ := controller.read(); return p == "kitting" })
	comesTrue(t, 15*time.Second, "said hello", func() bool { _, c, _ := controller.read(); return len(c) > 0 })
	_, capabilities, _ := controller.read()
	if !slices.Contains(capabilities, "drain") {
		t.Errorf("capabilities %v lack drain", capabilities)
	}
	comesTrue(t, 15*time.Second, "posted to its squad", func() bool { _, _, n := controller.read(); return n > 0 })
	if n := emoted(); n != 0 {
		t.Errorf("a unit in service sent the drain emote %d times", n)
	}

	controller.say(drain.Drain)
	comesTrue(t, 15*time.Second, "showed draining on /v1/state", func() bool { return statePhase() == drain.PhaseDraining })
	// Its chest never answered, so only the drain itself makes it ready.
	comesTrue(t, 15*time.Second, "reported ready", func() bool { p, _, _ := controller.read(); return p == "ready" })
	comesTrue(t, 15*time.Second, "told the server it is draining", func() bool { return emoted() > 1 })

	controller.say(drain.Leave)
	select {
	case <-world.left:
	case <-time.After(15 * time.Second):
		t.Fatal("the unit never left")
	}
	comesTrue(t, 15*time.Second, "reported parked", func() bool { p, _, _ := controller.read(); return p == drain.PhaseParked })
	// A post already on its way when the word arrived is let land.
	time.Sleep(time.Second)
	_, _, before := controller.read()
	time.Sleep(5 * time.Second)
	if _, _, after := controller.read(); after != before {
		t.Errorf("a parked unit posted to its squad %d times", after-before)
	}
	world.mu.Lock()
	logins := world.logins
	world.mu.Unlock()
	if logins != 1 {
		t.Errorf("a parked unit logged in %d times, want 1", logins)
	}
}

func TestOpeningADrainTellsTheUnitsLife(t *testing.T) {
	lf := life.New(life.Config{}, nil, nil, nil, nil)
	s := openDrain(filepath.Join(t.TempDir(), "drain"), lf, logging.New(""))
	if lf.Draining() {
		t.Fatal("a unit in service")
	}
	s.Apply(drain.Drain)
	if !lf.Draining() {
		t.Error("its life was not told of the drain")
	}
}

// Idle units, FWB's among them, have no drain switch at all.
func TestAUnitWithoutADrainNeverSendsTheDrainEmote(t *testing.T) {
	var s *drain.Switch
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	sent := 0
	markDraining(ctx, func(packet.Packet) error { sent++; return nil }, 1, s.Draining, time.Millisecond)
	if sent != 0 {
		t.Errorf("sent %d", sent)
	}
}
