package raknet

import (
	"bytes"
	"net"
	"testing"
	"time"
)

// Copied into the library by go.sh: a datagram is built from unexported parts.

func TestSplitDuplicateDoesNotStallALaterSplit(t *testing.T) {
	sock, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sock.Close() })
	conn := newConn(sock, sock.LocalAddr(), 1400, dialerConnectionHandler{})
	t.Cleanup(conn.closeImmediately)

	var seq, messageIndex uint24
	deliver := func(pk packet) {
		t.Helper()
		var b bytes.Buffer
		b.WriteByte(bitFlagDatagram)
		writeUint24(&b, seq.Inc())
		pk.write(&b)
		if err := conn.receive(b.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	// split sends one message in fragments and returns them for resending.
	split := func(id uint16, order uint24, content ...byte) []packet {
		var sent []packet
		for i, c := range content {
			pk := packet{
				reliability: reliabilityReliableOrdered, messageIndex: messageIndex.Inc(), orderIndex: order,
				split: true, splitID: id, splitCount: uint32(len(content)), splitIndex: uint32(i), content: []byte{c},
			}
			deliver(pk)
			sent = append(sent, pk)
		}
		return sent
	}
	read := func(want ...byte) {
		t.Helper()
		got := make(chan []byte, 1)
		go func() { p, _ := conn.ReadPacket(); got <- p }()
		select {
		case p := <-got:
			if !bytes.Equal(p, want) {
				t.Fatalf("got %v, want %v", p, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("message %v never arrived", want)
		}
	}

	first := split(7, 0, 0xfe, 1, 2)
	read(0xfe, 1, 2)
	// The sender missed the acknowledgement and sends a fragment again.
	deliver(first[0])
	// Its 16-bit split ID comes round again on a shorter message.
	split(7, 1, 0xfe, 3)
	read(0xfe, 3)
}
