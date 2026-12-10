package tcpclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// Session is one TCP connection that carries many request/reply round trips.
// The firmware reassembles lines per connection and dispatches on each '\n', so
// a long run of small commands (an SPI flash write is thousands of them) does not
// need a fresh connect per command the way Client.Command does. Commands are
// sequential: one request, then exactly one reply line.
//
// After a Command fails on I/O (cancel, timeout, a dropped link) the connection
// may still owe the pod's reply, so the Session is marked broken and every later
// Command fails at once; open a new one (or use Client.Command) for cleanup.
type Session struct {
	conn   net.Conn
	reader *bufio.Reader

	mu     sync.Mutex
	broken error
	addr   string  // the Client's address, for refusals (PodError.Addr)
	client *Client // dials again after a lost connection, for a command with a request id
}

// Open dials the pod and returns a Session. The caller must Close it.
func (c *Client) Open(ctx context.Context) (*Session, error) {
	addr := strings.TrimSpace(c.Addr)
	if addr == "" {
		return nil, fmt.Errorf("pod address is empty; run `benchpod set-connection <addr>` first")
	}
	if err := c.probePodAPI(ctx, map[string]any{"cmd": "session"}); err != nil {
		return nil, err
	}
	budget := c.DialTimeout
	if budget <= 0 {
		budget = DefaultDialTimeout
	}
	conn, err := c.dial(ctx, budget)
	if err != nil {
		return nil, err
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	return &Session{conn: conn, reader: bufio.NewReader(conn), addr: addr, client: c}, nil
}

// Command sends req and reads its one reply line, like Client.Command, on the
// session's connection. ctx bounds this round trip only.
func (s *Session) Command(ctx context.Context, req map[string]any) (json.RawMessage, error) {
	req = withRequestID(s.addr, req)
	return Resending(ctx, req, s.commandOnce, s.addr)
}

// reconnect replaces a connection lost mid-command with a new one (for a command with a request id,
// which the pod runs once however often it arrives).
func (s *Session) reconnect(ctx context.Context) error {
	if s.client == nil {
		return s.broken
	}
	budget := s.client.DialTimeout
	if budget <= 0 {
		budget = DefaultDialTimeout
	}
	conn, err := s.client.dial(ctx, budget)
	if err != nil {
		return err
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	_ = s.conn.Close()
	s.conn, s.reader, s.broken = conn, bufio.NewReader(conn), nil
	return nil
}

func (s *Session) commandOnce(ctx context.Context, req map[string]any) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken != nil {
		if _, withID := req["req_id"]; withID && IsConnectionLost(s.broken) {
			if err := s.reconnect(ctx); err != nil {
				return nil, err
			}
		} else {
			return nil, fmt.Errorf("connection unusable after an earlier error: %w", s.broken)
		}
	}

	deadline := time.Time{}
	if d, ok := ctx.Deadline(); ok {
		deadline = d
	}
	_ = s.conn.SetDeadline(deadline)
	defer watchContext(ctx, s.conn)()

	line, err := json.Marshal(tagRequest(req, false))
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	line = append(line, '\n')
	if _, err := s.conn.Write(line); err != nil {
		s.broken = sessionLost(ctx, err)
		return nil, fmt.Errorf("send request: %w", s.broken)
	}
	r, err := readReply(s.reader)
	if err != nil {
		s.broken = sessionLost(ctx, err)
		return nil, s.broken
	}
	switch r.Status {
	case "ok":
		if err := checkReply(req, r.Data); err != nil {
			return nil, err
		}
		if IsStatus(req) {
			NoteStatus(s.addr, r.Data)
		}
		return r.Data, nil
	case "error":
		return nil, replyErrorAt(r, s.addr)
	default:
		return nil, fmt.Errorf("unexpected response status %q", r.Status)
	}
}

// Chunks sends req and returns every reply line of a chunked reply, like Client.Chunks, on the
// session's connection (capture_read after a run polled with --async).
func (s *Session) Chunks(ctx context.Context, req map[string]any) ([]json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken != nil {
		return nil, fmt.Errorf("connection unusable after an earlier error: %w", s.broken)
	}
	deadline := time.Time{}
	if d, ok := ctx.Deadline(); ok {
		deadline = d
	}
	_ = s.conn.SetDeadline(deadline)
	defer watchContext(ctx, s.conn)()

	line, err := json.Marshal(tagRequest(req, false))
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	if _, err := s.conn.Write(append(line, '\n')); err != nil {
		s.broken = sessionErr(ctx, err)
		return nil, fmt.Errorf("send request: %w", s.broken)
	}
	var out []json.RawMessage
	for {
		raw, err := s.reader.ReadBytes('\n')
		if err != nil && len(strings.TrimSpace(string(raw))) == 0 {
			s.broken = sessionErr(ctx, err)
			return nil, s.broken
		}
		var head reply
		if jerr := json.Unmarshal(raw, &head); jerr != nil {
			s.broken = fmt.Errorf("parse reply: %w", jerr)
			return nil, s.broken
		}
		switch head.Status {
		case "error":
			return nil, replyErrorAt(&head, s.addr)
		case "ok", "chunk":
		default:
			return nil, fmt.Errorf("unexpected response status %q", head.Status)
		}
		out = append(out, json.RawMessage(append([]byte(nil), raw...)))
		if !head.More {
			return out, nil
		}
	}
}

// sessionLost is sessionErr, marked as a lost connection unless the caller's context ended.
func sessionLost(ctx context.Context, err error) error {
	e := sessionErr(ctx, err)
	if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) || IsConnectionLost(e) {
		return e
	}
	return lost(e)
}

// sessionErr is readErr plus the case where the socket deadline (set from ctx)
// fires a moment before ctx itself reports done.
func sessionErr(ctx context.Context, err error) error {
	if d, ok := ctx.Deadline(); ok && !time.Now().Before(d) && ctx.Err() == nil {
		return context.DeadlineExceeded
	}
	return readErr(ctx, err)
}

// Broken reports whether an earlier I/O failure made the session unusable.
func (s *Session) Broken() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.broken != nil
}

// TLS reports whether the session's connection is a TLS one.
func (s *Session) TLS() bool {
	_, ok := s.conn.(connState)
	return ok
}

// Close closes the connection.
func (s *Session) Close() error { return s.conn.Close() }
