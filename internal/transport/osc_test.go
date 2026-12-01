package transport

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/hypebeast/go-osc/osc"
)

func TestOSCSendAndReceive(t *testing.T) {
	server, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })

	// Echo every message back to its source, once plain and once as bundle.
	go func() {
		buf := make([]byte, 1024)
		for {
			n, from, err := server.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = server.WriteToUDP(buf[:n], from)
			packet, _ := osc.ParsePacket(string(buf[:n]))
			if msg, ok := packet.(*osc.Message); ok {
				bundle := osc.NewBundle(time.Now())
				_ = bundle.Append(msg)
				data, _ := bundle.MarshalBinary()
				_, _ = server.WriteToUDP(data, from)
			}
		}
	}()

	received := make(chan *osc.Message, 4)
	o, err := NewOSC(server.LocalAddr().String(), WithOSCReceiver(func(msg *osc.Message) { received <- msg }))
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Send(context.Background(), osc.NewMessage("/config/mute/1", int32(1))); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	for i := 0; i < 2; i++ {
		select {
		case msg := <-received:
			if msg.Address != "/config/mute/1" || len(msg.Arguments) != 1 || msg.Arguments[0] != int32(1) {
				t.Fatalf("received %s %v", msg.Address, msg.Arguments)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for reply %d", i+1)
		}
	}

	done := make(chan struct{})
	go func() { _ = o.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close() did not return")
	}
	if err := o.Send(context.Background(), osc.NewMessage("/x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Send() after Close error = %v, want ErrClosed", err)
	}
}

func TestNewOSCRejectsInvalidAddress(t *testing.T) {
	for _, addr := range []string{"nope", ":10024", "10.0.0.1:0", "10.0.0.1:x"} {
		if _, err := NewOSC(addr); err == nil {
			t.Errorf("NewOSC(%q) succeeded, want error", addr)
		}
	}
}
