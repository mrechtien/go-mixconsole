package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// wsServer is a WebSocket server that sends greeting to every client and
// records the text messages it receives.
type wsServer struct {
	*httptest.Server
	greeting string

	mu       sync.Mutex
	received []string
	conns    []*websocket.Conn
}

func newWSServer(t *testing.T, greeting string) *wsServer {
	t.Helper()
	s := &wsServer{greeting: greeting}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns = append(s.conns, conn)
		s.mu.Unlock()
		ctx := r.Context()
		if s.greeting != "" {
			_ = conn.Write(ctx, websocket.MessageText, []byte(s.greeting))
		}
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			s.mu.Lock()
			s.received = append(s.received, string(data))
			s.mu.Unlock()
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *wsServer) addr() string { return strings.TrimPrefix(s.URL, "http://") }

func (s *wsServer) messages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.received...)
}

func (s *wsServer) connections() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns)
}

// dropClients closes all server side connections.
func (s *wsServer) dropClients() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, conn := range s.conns {
		_ = conn.CloseNow()
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestWebSocketSendAndReceive(t *testing.T) {
	server := newWSServer(t, "hello")
	var mu sync.Mutex
	var got []string
	connects := 0
	ws, err := NewWebSocket(server.addr(),
		WithWebSocketReceiver(func(msg string) {
			mu.Lock()
			got = append(got, msg)
			mu.Unlock()
		}),
		WithWebSocketConnectHandler(func() { connects++ }),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	if err := ws.SendText(context.Background(), "one"); err != nil {
		t.Fatalf("SendText() error = %v", err)
	}
	if err := ws.SendText(context.Background(), "two"); err != nil {
		t.Fatalf("SendText() error = %v", err)
	}
	waitFor(t, "messages at the server", func() bool { return len(server.messages()) == 2 })
	waitFor(t, "greeting", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) == 1 && got[0] == "hello"
	})
	if server.connections() != 1 || connects != 1 {
		t.Fatalf("connections = %d, connect handler calls = %d; want one persistent connection", server.connections(), connects)
	}
}

func TestWebSocketReconnects(t *testing.T) {
	server := newWSServer(t, "")
	ws, err := NewWebSocket(server.addr())
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	if err := ws.Connect(context.Background()); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	server.dropClients()
	// The reader notices the closed connection; the next send reconnects.
	waitFor(t, "dropped connection", func() bool {
		ws.mu.Lock()
		defer ws.mu.Unlock()
		return ws.conn == nil
	})
	if err := ws.SendText(context.Background(), "after"); err != nil {
		t.Fatalf("SendText() error = %v", err)
	}
	waitFor(t, "message after reconnect", func() bool { return len(server.messages()) == 1 })
	if server.connections() != 2 {
		t.Fatalf("connections = %d, want 2", server.connections())
	}
}

func TestWebSocketKeepAlive(t *testing.T) {
	server := newWSServer(t, "")
	ws, err := NewWebSocket(server.addr(), WithWebSocketKeepAlive(10*time.Millisecond, "ALIVE"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Connect(context.Background()); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	waitFor(t, "keep-alive messages", func() bool { return len(server.messages()) >= 3 })
	for _, msg := range server.messages() {
		if msg != "ALIVE" {
			t.Fatalf("message = %q, want ALIVE", msg)
		}
	}

	if err := ws.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := ws.SendText(context.Background(), "x"); err != ErrClosed {
		t.Fatalf("SendText() after Close error = %v, want ErrClosed", err)
	}
}

func TestWebSocketConnectRefused(t *testing.T) {
	server := newWSServer(t, "")
	addr := server.addr()
	server.Close()

	ws, err := NewWebSocket(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if err := ws.Connect(context.Background()); err == nil {
		t.Fatal("Connect() to a closed server succeeded")
	}
}

func TestNewWebSocketRejectsInvalidAddress(t *testing.T) {
	if _, err := NewWebSocket("10.10.1.1"); err == nil {
		t.Fatal("NewWebSocket() without port succeeded")
	}
}
