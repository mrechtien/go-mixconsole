package transport

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestTCPPersistentConnection(t *testing.T) {
	addr, received, accepts := startServer(t)
	sender, err := NewTCP(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()

	if err := sender.Send(context.Background(), []byte("one")); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	expectMessage(t, received, "one")

	if err := sender.Send(context.Background(), []byte("two")); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	expectMessage(t, received, "two")

	if got := <-accepts; got != 1 {
		t.Fatalf("connections = %d, want 1", got)
	}
}

func expectMessage(t *testing.T, received <-chan string, want string) {
	t.Helper()
	select {
	case got := <-received:
		if got != want {
			t.Fatalf("received %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %q", want)
	}
}

func TestTCPClose(t *testing.T) {
	sender, err := NewTCP("127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := sender.Send(context.Background(), []byte("x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Send() error = %v, want ErrClosed", err)
	}
	if err := sender.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
}

func TestNewTCPRejectsInvalidAddress(t *testing.T) {
	if _, err := NewTCP("not-an-address"); err == nil {
		t.Fatal("NewTCP() succeeded, want error")
	}
}

func TestTCPSendCancelledContext(t *testing.T) {
	sender, err := NewTCP("127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sender.Send(ctx, []byte("x")); err == nil {
		t.Fatal("Send() succeeded, want error")
	}
}

func startServer(t *testing.T) (addr string, messages <-chan string, accepts <-chan int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	msgCh := make(chan string, 16)
	acceptCh := make(chan int, 16)
	go func() {
		connections := 0
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections++
			acceptCh <- connections
			go func(conn net.Conn) {
				defer conn.Close()
				for {
					buf := make([]byte, 64)
					n, err := conn.Read(buf)
					if err != nil {
						if err != io.EOF {
							return
						}
						return
					}
					msgCh <- string(buf[:n])
				}
			}(conn)
		}
	}()
	return listener.Addr().String(), msgCh, acceptCh
}

func TestTCPReceivesData(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	// The server echoes the request twice and then closes the connection,
	// like a console dropping the client.
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 64)
			n, _ := conn.Read(buf)
			_, _ = conn.Write(buf[:n])
			_, _ = conn.Write(buf[:n])
			_ = conn.Close()
		}
	}()

	received := make(chan string, 16)
	sender, err := NewTCP(listener.Addr().String(), WithReceiver(func(data []byte) {
		received <- string(data)
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()

	if err := sender.Send(context.Background(), []byte("ab")); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	expectBytes(t, received, "abab")

	// The reader noticed the closed connection; the next send reconnects.
	deadline := time.Now().Add(2 * time.Second)
	for {
		sender.mu.Lock()
		disconnected := sender.conn == nil
		sender.mu.Unlock()
		if disconnected {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("connection was not dropped after EOF")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := sender.Send(context.Background(), []byte("cd")); err != nil {
		t.Fatalf("Send() after reconnect error = %v", err)
	}
	expectBytes(t, received, "cdcd")
}

// expectBytes collects fragments until want was received.
func expectBytes(t *testing.T, received <-chan string, want string) {
	t.Helper()
	var got string
	timeout := time.After(2 * time.Second)
	for len(got) < len(want) {
		select {
		case chunk := <-received:
			got += chunk
		case <-timeout:
			t.Fatalf("received %q, want %q", got, want)
		}
	}
	if got != want {
		t.Fatalf("received %q, want %q", got, want)
	}
}

func TestTCPCloseStopsReader(t *testing.T) {
	addr, _, _ := startServer(t)
	calls := make(chan struct{}, 1)
	sender, err := NewTCP(addr, WithReceiver(func([]byte) { calls <- struct{}{} }))
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), []byte("x")); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	done := make(chan struct{})
	go func() {
		_ = sender.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close() did not return; reader goroutine still running")
	}
}

func TestTCPConnectHandler(t *testing.T) {
	addr, received, _ := startServer(t)
	connects := 0
	sender, err := NewTCP(addr, WithConnectHandler(func() { connects++ }))
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()

	for _, payload := range []string{"a", "b"} {
		if err := sender.Send(context.Background(), []byte(payload)); err != nil {
			t.Fatal(err)
		}
		expectMessage(t, received, payload)
	}
	if connects != 1 {
		t.Fatalf("connects = %d, want 1", connects)
	}
	sender.mu.Lock()
	sender.closeConnLocked()
	sender.mu.Unlock()
	if err := sender.Send(context.Background(), []byte("c")); err != nil {
		t.Fatal(err)
	}
	if connects != 2 {
		t.Fatalf("connects = %d, want 2 after reconnect", connects)
	}
}

func TestTCPConnectReusesConnection(t *testing.T) {
	addr, received, accepts := startServer(t)
	sender, err := NewTCP(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()

	if err := sender.Connect(context.Background()); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	if err := sender.Connect(context.Background()); err != nil {
		t.Fatalf("second Connect() error = %v", err)
	}
	if err := sender.Send(context.Background(), []byte("x")); err != nil {
		t.Fatal(err)
	}
	expectMessage(t, received, "x")
	if got := <-accepts; got != 1 {
		t.Fatalf("connections = %d, want 1", got)
	}
	select {
	case n := <-accepts:
		t.Fatalf("unexpected connection %d", n)
	default:
	}
}

func TestTCPConnectRefused(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close() // nothing listens any more

	sender, err := NewTCP(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	if err := sender.Connect(context.Background()); err == nil {
		t.Fatal("Connect() succeeded without a server")
	}
	_ = sender.Close()
	if err := sender.Connect(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("Connect() after Close error = %v, want ErrClosed", err)
	}
}
