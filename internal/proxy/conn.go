package proxy

import (
	"bufio"
	"net"
	"sync"
)

// ─── peekConn ─────────────────────────────────────────────────────────────────

// peekConn wraps a net.Conn with a buffered reader so we can inspect the first
// bytes of the stream (e.g. the TLS ClientHello) without consuming them.
type peekConn struct {
	net.Conn
	r *bufio.Reader
}

func newPeekConn(conn net.Conn) *peekConn {
	return &peekConn{
		Conn: conn,
		r:    bufio.NewReaderSize(conn, 4096),
	}
}

// Read delegates to the buffered reader so peeked bytes are re-delivered.
func (c *peekConn) Read(b []byte) (int, error) {
	return c.r.Read(b)
}

// Peek returns the next n bytes without advancing the reader.
// It returns whatever is available even if fewer than n bytes could be buffered.
func (c *peekConn) Peek(n int) []byte {
	data, _ := c.r.Peek(n)
	return data
}

// ─── metaConn ─────────────────────────────────────────────────────────────────

// metaConn wraps a net.Conn and carries the firewall metadata that was computed
// before the HTTP server receives the connection. http.Server.ConnContext reads
// these fields to inject them into the request context.
type metaConn struct {
	net.Conn
	remoteIP    string
	fingerprint string // JA4 (preferred) or JA3
	ja3         string
	ja4         string
}

// ─── chanListener ─────────────────────────────────────────────────────────────

// chanListener is a net.Listener that returns pre-processed connections
// delivered through a channel. It lets us hand off connections that have
// already passed the TCP/TLS firewall checks to an http.Server.
type chanListener struct {
	connCh chan net.Conn
	addr   net.Addr
	once   sync.Once
	closed chan struct{}
}

func newChanListener(addr net.Addr) *chanListener {
	return &chanListener{
		connCh: make(chan net.Conn, 256),
		addr:   addr,
		closed: make(chan struct{}),
	}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case conn, ok := <-l.connCh:
		if !ok {
			return nil, net.ErrClosed
		}
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }
