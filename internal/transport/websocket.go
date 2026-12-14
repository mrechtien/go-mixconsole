package transport

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	dialTimeout = 5 * time.Second
	// wsReadLimit bounds a single message. Consoles send their complete
	// state as one large message right after connecting.
	wsReadLimit = 8 << 20
)

// TextReceiveFunc handles a text message received from the mixer. It is
// called from a reader goroutine, never concurrently for the same
// connection.
type TextReceiveFunc func(msg string)

// WebSocketOption configures a WebSocket transport.
type WebSocketOption func(*WebSocket)

// WithWebSocketReceiver registers fn for all text messages the mixer sends.
func WithWebSocketReceiver(fn TextReceiveFunc) WebSocketOption {
	return func(w *WebSocket) { w.receive = fn }
}

// WithWebSocketConnectHandler registers fn to be called after every
// (re)connect, before any message of the new connection is received or sent.
// fn is called with the transport lock held and must not send.
func WithWebSocketConnectHandler(fn func()) WebSocketOption {
	return func(w *WebSocket) { w.onConnect = fn }
}

// WithWebSocketKeepAlive sends msg every interval while connected.
func WithWebSocketKeepAlive(interval time.Duration, msg string) WebSocketOption {
	return func(w *WebSocket) { w.keepAlive, w.keepAliveMsg = interval, msg }
}

// WebSocket keeps a single persistent WebSocket connection and reconnects on
// demand, like TCP. A reader goroutine (and the keep-alive, if configured)
// runs per connection; a read error closes the connection, and the next send
// reconnects.
type WebSocket struct {
	url          string
	receive      TextReceiveFunc
	onConnect    func()
	keepAlive    time.Duration
	keepAliveMsg string

	mu     sync.Mutex
	conn   *websocket.Conn
	stop   context.CancelFunc // stops the goroutines of conn
	closed bool
	// workers tracks the per connection goroutines so Close can wait.
	workers sync.WaitGroup
}

// NewWebSocket creates a WebSocket transport for addr (host:port), connecting
// to ws://host:port/.
func NewWebSocket(addr string, opts ...WebSocketOption) (*WebSocket, error) {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return nil, fmt.Errorf("invalid WebSocket address %q: %w", addr, err)
	}
	w := &WebSocket{url: (&url.URL{Scheme: "ws", Host: addr, Path: "/"}).String()}
	for _, opt := range opts {
		opt(w)
	}
	return w, nil
}

// SendText sends msg as a text message, reconnecting once if the existing
// connection broke.
func (w *WebSocket) SendText(ctx context.Context, msg string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return ErrClosed
	}
	err := w.sendLocked(ctx, msg)
	if err == nil || ctx.Err() != nil {
		return err
	}
	w.closeConnLocked()
	return w.sendLocked(ctx, msg)
}

// Connect opens the connection unless it is already open.
func (w *WebSocket) Connect(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return ErrClosed
	}
	return w.connectLocked(ctx)
}

func (w *WebSocket) connectLocked(ctx context.Context) error {
	if w.conn != nil {
		return nil
	}
	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	conn, _, err := websocket.Dial(dialCtx, w.url, nil)
	if err != nil {
		return fmt.Errorf("dial %s: %w", w.url, err)
	}
	conn.SetReadLimit(wsReadLimit)
	w.conn = conn
	if w.onConnect != nil {
		w.onConnect()
	}

	runCtx, stop := context.WithCancel(context.Background())
	w.stop = stop
	w.workers.Add(1)
	go w.readLoop(runCtx, conn)
	if w.keepAlive > 0 {
		w.workers.Add(1)
		go w.keepAliveLoop(runCtx, conn)
	}
	return nil
}

func (w *WebSocket) sendLocked(ctx context.Context, msg string) error {
	if err := w.connectLocked(ctx); err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	if err := w.conn.Write(writeCtx, websocket.MessageText, []byte(msg)); err != nil {
		w.closeConnLocked()
		return fmt.Errorf("write %s: %w", w.url, err)
	}
	return nil
}

func (w *WebSocket) readLoop(ctx context.Context, conn *websocket.Conn) {
	defer w.workers.Done()
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			w.dropConn(conn)
			return
		}
		if typ == websocket.MessageText && w.receive != nil {
			w.receive(string(data))
		}
	}
}

func (w *WebSocket) keepAliveLoop(ctx context.Context, conn *websocket.Conn) {
	defer w.workers.Done()
	ticker := time.NewTicker(w.keepAlive)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		writeCtx, cancel := context.WithTimeout(ctx, writeTimeout)
		err := conn.Write(writeCtx, websocket.MessageText, []byte(w.keepAliveMsg))
		cancel()
		if err != nil {
			w.dropConn(conn)
			return
		}
	}
}

// dropConn closes conn if it is still the current connection.
func (w *WebSocket) dropConn(conn *websocket.Conn) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn == conn {
		w.closeConnLocked()
	}
}

// Close closes the connection and waits for its goroutines to stop. It is
// safe to call multiple times.
func (w *WebSocket) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	err := w.closeConnLocked()
	w.mu.Unlock()

	w.workers.Wait()
	return err
}

func (w *WebSocket) closeConnLocked() error {
	if w.conn == nil {
		return nil
	}
	w.stop()
	err := w.conn.CloseNow()
	w.conn, w.stop = nil, nil
	return err
}
