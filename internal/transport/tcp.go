// Package transport contains shared network transports for mixer adapters.
package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

const (
	writeTimeout = 2 * time.Second
	readBufSize  = 1024
)

// ErrClosed is returned when a closed sender is used.
var ErrClosed = errors.New("transport is closed")

// Sender sends raw protocol payloads to a mixer.
type Sender interface {
	Send(ctx context.Context, payload []byte) error
	Close() error
}

// Connector is implemented by transports with a connection that can be
// established ahead of the first send.
type Connector interface {
	Connect(ctx context.Context) error
}

// ReceiveFunc handles bytes received from the mixer. The slice is only valid
// for the duration of the call. Data arrives in arbitrary fragments, so
// receivers must parse it as a stream. It is called from a reader goroutine,
// never concurrently for the same connection.
type ReceiveFunc func(data []byte)

// TCPOption configures a TCP transport.
type TCPOption func(*TCP)

// WithReceiver registers fn for all data the mixer sends back. Without a
// receiver incoming data is read and discarded, so the mixer can never block
// on a full socket buffer.
func WithReceiver(fn ReceiveFunc) TCPOption {
	return func(t *TCP) { t.receive = fn }
}

// WithConnectHandler registers fn to be called after every (re)connect,
// before the pending payload is written. fn is called with the transport lock
// held and must not call Send.
func WithConnectHandler(fn func()) TCPOption {
	return func(t *TCP) { t.onConnect = fn }
}

// TCP keeps a single persistent connection and reconnects on demand. A reader
// goroutine runs per connection; a read error closes the connection, and the
// next Send reconnects.
type TCP struct {
	addr      string
	dialer    net.Dialer
	receive   ReceiveFunc
	onConnect func()

	mu     sync.Mutex
	conn   net.Conn
	closed bool
	// readers tracks reader goroutines so Close can wait for them.
	readers sync.WaitGroup
}

// NewTCP creates a TCP sender for addr (host:port).
func NewTCP(addr string, opts ...TCPOption) (*TCP, error) {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return nil, fmt.Errorf("invalid TCP address %q: %w", addr, err)
	}
	t := &TCP{
		addr:   addr,
		dialer: net.Dialer{Timeout: 5 * time.Second},
	}
	for _, opt := range opts {
		opt(t)
	}
	return t, nil
}

// Send writes payload, reconnecting once if the existing connection broke.
func (t *TCP) Send(ctx context.Context, payload []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed {
		return ErrClosed
	}
	err := t.sendLocked(ctx, payload)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return err
	}

	// The console may have closed the connection; reconnect and retry once.
	t.closeConnLocked()
	return t.sendLocked(ctx, payload)
}

// Connect opens the connection unless it is already open. The connection is
// then used by the following sends.
func (t *TCP) Connect(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return ErrClosed
	}
	return t.connectLocked(ctx)
}

func (t *TCP) connectLocked(ctx context.Context) error {
	if t.conn != nil {
		return nil
	}
	conn, err := t.dialer.DialContext(ctx, "tcp", t.addr)
	if err != nil {
		return fmt.Errorf("dial %s: %w", t.addr, err)
	}
	t.conn = conn
	t.readers.Add(1)
	go t.readLoop(conn)
	if t.onConnect != nil {
		t.onConnect()
	}
	return nil
}

func (t *TCP) sendLocked(ctx context.Context, payload []byte) error {
	if err := t.connectLocked(ctx); err != nil {
		return err
	}

	deadline := time.Now().Add(writeTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = t.conn.SetWriteDeadline(deadline)
	if _, err := t.conn.Write(payload); err != nil {
		t.closeConnLocked()
		return fmt.Errorf("write %s: %w", t.addr, err)
	}
	return nil
}

// readLoop reads from conn until it fails or is closed.
func (t *TCP) readLoop(conn net.Conn) {
	defer t.readers.Done()
	buf := make([]byte, readBufSize)
	for {
		n, err := conn.Read(buf)
		if n > 0 && t.receive != nil {
			t.receive(buf[:n])
		}
		if err != nil {
			t.mu.Lock()
			if t.conn == conn {
				t.closeConnLocked()
			}
			t.mu.Unlock()
			return
		}
	}
}

// Close closes the underlying connection and waits for the reader to stop.
// It is safe to call multiple times.
func (t *TCP) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	err := t.closeConnLocked()
	t.mu.Unlock()

	t.readers.Wait()
	return err
}

func (t *TCP) closeConnLocked() error {
	if t.conn == nil {
		return nil
	}
	err := t.conn.Close()
	t.conn = nil
	return err
}
