package raknet

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
	"time"
)

// Copied into the library by go.sh: the counters it sets are unexported, and
// reaching the wrap through traffic alone takes about 42 hours.

const (
	wireSpan  = 1 << 24
	beforeTop = wireSpan - 20
)

func pair(t *testing.T) (a, b *Conn) {
	t.Helper()
	socks := [2]net.PacketConn{}
	for i := range socks {
		s, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		socks[i] = s
	}
	conns := [2]*Conn{}
	for i := range conns {
		c := newConn(socks[i], socks[1-i].LocalAddr(), 1400, dialerConnectionHandler{})
		t.Cleanup(c.closeImmediately)
		c.mu.Lock()
		c.seq, c.orderIndex, c.messageIndex = beforeTop, beforeTop, beforeTop
		c.mu.Unlock()
		c.win.lowest, c.win.highest = beforeTop, beforeTop
		c.messages.lowest, c.messages.highest = beforeTop, beforeTop
		c.packetQueue.lowest, c.packetQueue.highest = beforeTop, beforeTop
		conns[i] = c
	}
	for i := range conns {
		go func(s net.PacketConn, c *Conn) {
			buf := make([]byte, 1500)
			for {
				n, _, err := s.ReadFrom(buf)
				if err != nil {
					return
				}
				if err := c.receive(buf[:n]); err != nil {
					t.Error(err)
					return
				}
			}
		}(socks[i], conns[i])
	}
	return conns[0], conns[1]
}

func TestCountersWrap(t *testing.T) {
	a, b := pair(t)
	const messages = 200
	for _, dir := range []struct {
		name     string
		from, to *Conn
	}{{"a to b", a, b}, {"b to a", b, a}} {
		for i := range messages {
			msg := []byte{0xfe, 0, 0}
			binary.BigEndian.PutUint16(msg[1:], uint16(i))
			if _, err := dir.from.Write(msg); err != nil {
				t.Fatal(err)
			}
		}
		for i := range messages {
			got := make(chan []byte, 1)
			go func() { p, _ := dir.to.ReadPacket(); got <- p }()
			select {
			case p := <-got:
				if len(p) != 3 || binary.BigEndian.Uint16(p[1:]) != uint16(i) {
					t.Fatalf("%s: message %d arrived as %v", dir.name, i, p)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("%s: message %d of %d never arrived", dir.name, i, messages)
			}
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			dir.from.mu.Lock()
			left := len(dir.from.retransmission.unacknowledged)
			dir.from.mu.Unlock()
			if left == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d datagrams were never acknowledged", dir.name, left)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

func TestAcknowledgementRangeAcrossWrap(t *testing.T) {
	sent := []uint24{wireSpan - 2, wireSpan - 1, wireSpan, wireSpan + 1}
	out := new(bytes.Buffer)
	(&acknowledgement{packets: append([]uint24(nil), sent...)}).write(out, 1400)
	var got acknowledgement
	if err := got.read(out.Bytes()); err != nil {
		t.Fatal(err)
	}
	want := []uint24{wireSpan - 2, wireSpan - 1, 0, 1}
	if len(got.packets) != len(want) {
		t.Fatalf("read %v, want %v", got.packets, want)
	}
	for i := range want {
		if got.packets[i] != want[i] {
			t.Fatalf("read %v, want %v", got.packets, want)
		}
	}

	// A peer may also send one range that runs over the top.
	got = acknowledgement{}
	if err := got.read([]byte{0, 1, packetRange, 0xfe, 0xff, 0xff, 1, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if len(got.packets) != 4 {
		t.Fatalf("a range over the top read as %v", got.packets)
	}
}
