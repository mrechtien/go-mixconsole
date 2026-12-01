package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/hypebeast/go-osc/osc"
)

// oscReadBufSize fits the largest UDP datagram an OSC mixer sends.
const oscReadBufSize = 65535

// OSCReceiveFunc handles an OSC message received from the mixer. It is
// called from the reader goroutine.
type OSCReceiveFunc func(msg *osc.Message)

// OSCOption configures an OSC transport.
type OSCOption func(*OSC)

// WithOSCReceiver registers fn for all OSC messages the mixer sends back.
// Messages inside bundles are delivered one by one.
func WithOSCReceiver(fn OSCReceiveFunc) OSCOption {
	return func(o *OSC) { o.receive = fn }
}

// OSC sends and receives OSC messages over a single UDP socket. Mixers such
// as the X Air answer to the source address of a request, so replies and
// subscribed updates arrive on the same socket.
type OSC struct {
	addr    *net.UDPAddr
	receive OSCReceiveFunc

	mu     sync.Mutex
	conn   *net.UDPConn
	closed bool
	reader sync.WaitGroup
}

// NewOSC creates an OSC transport for addr (host:port). The socket is opened
// on first use.
func NewOSC(addr string, opts ...OSCOption) (*OSC, error) {
	host, portRaw, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid OSC address %q: %w", addr, err)
	}
	port, err := strconv.Atoi(portRaw)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid OSC port %q", portRaw)
	}
	if host == "" {
		return nil, fmt.Errorf("invalid OSC address %q: host must not be empty", addr)
	}
	resolved, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("resolve OSC address %q: %w", addr, err)
	}
	o := &OSC{addr: resolved}
	for _, opt := range opts {
		opt(o)
	}
	return o, nil
}

// Send sends an OSC message. UDP sends are not cancellable, so ctx is only
// checked before sending.
func (o *OSC) Send(ctx context.Context, msg *osc.Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := msg.MarshalBinary()
	if err != nil {
		return fmt.Errorf("encode OSC message %s: %w", msg.Address, err)
	}

	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return ErrClosed
	}
	conn, err := o.connLocked()
	if err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := conn.Write(data); err != nil {
		return fmt.Errorf("send OSC message %s: %w", msg.Address, err)
	}
	return nil
}

func (o *OSC) connLocked() (*net.UDPConn, error) {
	if o.conn != nil {
		return o.conn, nil
	}
	conn, err := net.DialUDP("udp", nil, o.addr)
	if err != nil {
		return nil, fmt.Errorf("open UDP socket to %s: %w", o.addr, err)
	}
	o.conn = conn
	o.reader.Add(1)
	go o.readLoop(conn)
	return conn, nil
}

func (o *OSC) readLoop(conn *net.UDPConn) {
	defer o.reader.Done()
	buf := make([]byte, oscReadBufSize)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// ICMP errors (e.g. port unreachable while the mixer boots)
			// are reported on the next read; keep listening.
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if o.receive == nil {
			continue
		}
		packet, err := osc.ParsePacket(string(buf[:n]))
		if err != nil {
			continue
		}
		o.deliver(packet)
	}
}

func (o *OSC) deliver(packet osc.Packet) {
	switch p := packet.(type) {
	case *osc.Message:
		o.receive(p)
	case *osc.Bundle:
		for _, msg := range p.Messages {
			o.receive(msg)
		}
		for _, bundle := range p.Bundles {
			o.deliver(bundle)
		}
	}
}

// Close closes the socket and waits for the reader to stop. It is safe to
// call multiple times.
func (o *OSC) Close() error {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return nil
	}
	o.closed = true
	var err error
	if o.conn != nil {
		err = o.conn.Close()
		o.conn = nil
	}
	o.mu.Unlock()

	o.reader.Wait()
	return err
}
