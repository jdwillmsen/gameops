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
	// deliver sends the packets together in one datagram.
	deliver := func(pks ...packet) {
		t.Helper()
		var b bytes.Buffer
		b.WriteByte(bitFlagDatagram)
		writeUint24(&b, seq.Inc())
		for _, pk := range pks {
			pk.write(&b)
		}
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

	// A whole message that is not ordered has nothing else to stop a copy.
	whole := func(content ...byte) packet {
		return packet{reliability: reliabilityReliable, messageIndex: messageIndex.Inc(), content: content}
	}
	once := whole(0xfe, 4)
	deliver(once)
	read(0xfe, 4)
	// A copy must not cost the rest of the datagram it arrives in.
	deliver(once, whole(0xfe, 5))
	read(0xfe, 5)
	// An unreliable message has no index of its own to be judged by.
	deliver(packet{reliability: reliabilityUnreliable, content: []byte{0xfe, 6}})
	read(0xfe, 6)

	// Anything left behind would grow for as long as the connection lasts.
	if n := len(conn.messages.queue); n != 0 {
		t.Errorf("%d message indices still held", n)
	}
	if n := len(conn.splits); n != 0 {
		t.Errorf("%d split messages still waiting", n)
	}
}
