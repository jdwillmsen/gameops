package mcdial

import (
	"context"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sandertv/go-raknet"
)

// relay stands between a client and a server, so the test can hand the client
// a datagram no server would send.
func relay(t *testing.T, server string) (address string, inject func([]byte)) {
	t.Helper()
	front, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	back, err := net.Dial("udp", server)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = front.Close(), back.Close() })
	var mu sync.Mutex
	var client net.Addr
	to := func() net.Addr { mu.Lock(); defer mu.Unlock(); return client }
	go func() {
		b := make([]byte, 2048)
		for {
			n, from, err := front.ReadFrom(b)
			if err != nil {
				return
			}
			mu.Lock()
			client = from
			mu.Unlock()
			_, _ = back.Write(b[:n])
		}
	}()
	go func() {
		b := make([]byte, 2048)
		for {
			n, err := back.Read(b)
			if err != nil {
				return
			}
			_, _ = front.WriteTo(b[:n], to())
		}
	}()
	return front.LocalAddr().String(), func(p []byte) { _, _ = front.WriteTo(p, to()) }
}

type lockedText struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedText) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedText) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestRakNetErrorsReachTheCallersLog(t *testing.T) {
	listener, err := raknet.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	// The library races, or panics, if the listener closes while it is still
	// handing a connection over, so the test waits for that.
	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		_, _ = listener.Accept()
	}()
	address, inject := relay(t, listener.Addr().String())

	out := &lockedText{}
	log := slog.New(slog.NewTextHandler(out, nil))
	tr := &transport{connectBy: time.Now().Add(10 * time.Second), log: log}
	conn, err := tr.DialContext(context.Background(), address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	select {
	case <-accepted:
	case <-time.After(10 * time.Second):
		t.Fatal("the server never accepted the connection")
	}
	// An acknowledgement cut off after its flag byte.
	inject([]byte{0xc0})
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(out.String(), "handle packet"); {
		if time.Now().After(deadline) {
			t.Fatalf("the error never reached the log: %q", out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), "library=raknet") {
		t.Errorf("not marked as RakNet's: %q", out.String())
	}
}
