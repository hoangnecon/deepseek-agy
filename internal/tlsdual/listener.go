package tlsdual

import (
	"crypto/tls"
	"io"
	"net"
	"sync"
	"time"
)

const (
	tlsClientHelloFirstByte = 0x16
	peekReadDeadline        = 5 * time.Second
)

type acceptResult struct {
	conn net.Conn
	err  error
}

type dualListener struct {
	net.Listener
	tlsCfg *tls.Config
	ch     chan acceptResult
	done   chan struct{}
	once   sync.Once
}

// WrapDualListener wraps ln so incoming TLS connections (first byte 0x16) are
// wrapped in *tls.Conn while plain HTTP connections pass through untouched.
// Peeking runs in a per-connection goroutine with a 5s read deadline so slow
// clients never stall Accept().
func WrapDualListener(ln net.Listener, tlsCfg *tls.Config) net.Listener {
	if tlsCfg == nil {
		return ln
	}
	dl := &dualListener{
		Listener: ln,
		tlsCfg:   tlsCfg.Clone(),
		ch:       make(chan acceptResult, 64),
		done:     make(chan struct{}),
	}
	go dl.acceptLoop()
	return dl
}

func (dl *dualListener) acceptLoop() {
	for {
		c, err := dl.Listener.Accept()
		if err != nil {
			select {
			case dl.ch <- acceptResult{err: err}:
			case <-dl.done:
			}
			return
		}
		go dl.sniffAndDispatch(c)
	}
}

func (dl *dualListener) sniffAndDispatch(c net.Conn) {
	_ = c.SetReadDeadline(time.Now().Add(peekReadDeadline))
	var first [1]byte
	n, err := io.ReadFull(c, first[:])
	_ = c.SetReadDeadline(time.Time{})
	if err != nil || n != 1 {
		_ = c.Close()
		return
	}

	wrapped := net.Conn(&prefixedConn{
		Conn:   c,
		first:  first[0],
		unread: true,
	})
	if first[0] == tlsClientHelloFirstByte {
		wrapped = tls.Server(wrapped, dl.tlsCfg)
	}

	select {
	case dl.ch <- acceptResult{conn: wrapped}:
	case <-dl.done:
		_ = wrapped.Close()
	}
}

func (dl *dualListener) Accept() (net.Conn, error) {
	select {
	case <-dl.done:
		return nil, net.ErrClosed
	default:
	}
	select {
	case res := <-dl.ch:
		return res.conn, res.err
	case <-dl.done:
		return nil, net.ErrClosed
	}
}

func (dl *dualListener) Close() error {
	dl.once.Do(func() {
		close(dl.done)
	})
	return dl.Listener.Close()
}

type prefixedConn struct {
	net.Conn
	first  byte
	unread bool
}

func (p *prefixedConn) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if p.unread {
		b[0] = p.first
		p.unread = false
		return 1, nil
	}
	return p.Conn.Read(b)
}
