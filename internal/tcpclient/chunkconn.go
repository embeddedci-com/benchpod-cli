package tcpclient

import (
	"crypto/tls"
	"io"
	"net"
)

// maxTLSWrite is the most plaintext one Write puts into a single TLS record. crypto/tls turns a
// Write into records of up to 16 KB; the pod's TLS receive buffers may be as small as 4 KB, so
// the client writes in pieces of at most this size and no record it sends is larger.
const maxTLSWrite = 4096

// chunkedConn is a TLS connection whose Write passes at most maxTLSWrite bytes at a time to the
// *tls.Conn (each call is its own record). Everything else (Read, deadlines, Close, CloseWrite,
// ConnectionState) is the *tls.Conn's.
type chunkedConn struct {
	*tls.Conn
}

// newChunkedConn wraps c.
func newChunkedConn(c *tls.Conn) *chunkedConn { return &chunkedConn{Conn: c} }

// Write writes b in pieces of at most maxTLSWrite bytes. It returns the bytes written.
func (c *chunkedConn) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return c.Conn.Write(b)
	}
	total := 0
	for len(b) > 0 {
		n := min(len(b), maxTLSWrite)
		w, err := c.Conn.Write(b[:n])
		total += w
		if err != nil {
			return total, err
		}
		b = b[n:]
	}
	return total, nil
}

// ReadFrom copies r through Write, so io.Copy into the connection is chunked too.
func (c *chunkedConn) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{c}, r)
}

// connState is implemented by *tls.Conn and chunkedConn.
type connState interface {
	ConnectionState() tls.ConnectionState
}

var _ net.Conn = (*chunkedConn)(nil)
