package main

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/df-mc/go-nethernet"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/librarylog"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/skin"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/sessiondiag"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
)

// rawNetherNet hands the test each transport a server accepts, so it can send
// bytes no well-formed server would.
type rawNetherNet struct {
	minecraft.NetherNet
	accepted chan net.Conn
}

func (n rawNetherNet) Listen(address string) (minecraft.NetworkListener, error) {
	l, err := n.NetherNet.Listen(address)
	if err != nil {
		return nil, err
	}
	return rawListener{l, n.accepted}, nil
}

type rawListener struct {
	minecraft.NetworkListener
	accepted chan net.Conn
}

func (l rawListener) Accept() (net.Conn, error) {
	c, err := l.NetworkListener.Accept()
	if err == nil {
		l.accepted <- c
	}
	return c, err
}

// A batch the client cannot decode closes the connection with nothing but "use
// of closed network connection" on the read; the reason has to reach the log
// through the library's logger.
func TestAnUndecodableBatchIsNamedByTheLibraryLog(t *testing.T) {
	signaling, hostport := loopbackSignaling(t)
	network := rawNetherNet{
		NetherNet: minecraft.NetherNet{Signaling: signaling, ListenConfig: nethernet.ListenConfig{AllowAnonymous: true}},
		accepted:  make(chan net.Conn, 1),
	}
	listener, err := minecraft.ListenConfig{AuthenticationDisabled: true}.ListenNetwork(network, hostport)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		c, err := listener.Accept()
		if err != nil {
			return
		}
		conn := c.(*minecraft.Conn)
		_ = conn.StartGameContext(conn.Context(), minecraft.GameData{})
	}()

	lines := make(chan map[string]any, 64)
	lib := librarylog.New(func(_ string, f map[string]any) {
		select {
		case lines <- f:
		default:
		}
	}, time.Now)
	cfg := netherNetConfig(t, "http://"+hostport)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, leave, err := dialServer(ctx, cfg, authn{identity: login.IdentityData{DisplayName: "crew-01"}}, skin.Skin{}, cfg.Address(), lib.Logger(), logging.New(""))
	if err != nil {
		t.Fatalf("dialServer: %v", err)
	}
	defer leave(time.Second)
	if err := conn.DoSpawnContext(ctx); err != nil {
		t.Fatalf("spawn: %v", err)
	}

	if _, err := (<-network.accepted).Write([]byte{0x7f, 0x00}); err != nil {
		t.Fatalf("write bad batch: %v", err)
	}
	var readErr error
	for readErr == nil {
		_, readErr = conn.ReadPacket()
	}

	if !strings.HasSuffix(readErr.Error(), "use of closed network connection") {
		t.Fatalf("read error = %v", readErr)
	}
	if got := lib.Last(); !strings.Contains(got, "unknown compression algorithm") {
		t.Errorf("Last() = %q, want the decode failure", got)
	}
	select {
	case f := <-lines:
		t.Logf("library_log %v", f)
	default:
		t.Error("nothing was forwarded to the log")
	}
	f := sessiondiag.NewStats(time.Now).Fields(conn.Context(), readErr)
	t.Logf("session_closed %v", f)
	if f["disconnect_received"] != false || f["cause"] != net.ErrClosed.Error() {
		t.Errorf("close fields = %v", f)
	}
}

// A session often ends inside the rate limit's window, so what was dropped is
// counted in a last line as it ends.
func TestASessionsEndReportsSuppressedLibraryLines(t *testing.T) {
	w := startNetherNetWorld(t, 0)
	w.junk = 30
	logged := captureLogs(t)
	if spawned, _, err := sessionAgainst(t, w, 3*time.Second); !spawned || err != nil {
		t.Fatalf("spawned %v, err %v", spawned, err)
	}
	if out := logged(); !strings.Contains(out, `"message":"records suppressed"`) {
		t.Errorf("the session ended without counting what it dropped: %s", out)
	}
}
