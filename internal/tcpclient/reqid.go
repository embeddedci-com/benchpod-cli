package tcpclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/features"
)

// ── request ids (pod firmware with request_ids, features revision 38) ───────
//
// A command that changes something carries a fresh "req_id". When the connection drops before the
// reply, the client sends the same line again with the same id: the pod runs it once and answers a
// second copy with {"repeat":true,"state":"done"|"running","ok":true|false|null,"run_id":N,"code":...}.
// ResolveRepeat turns that back into what the reply would have been. A pod without the feature
// gets no id and no resend: a lost command is reported (it may have run).

// ErrUnacknowledged is in the error of a command with a request id that no attempt got an answer to.
var ErrUnacknowledged = errors.New("unacknowledged")

// MaxResends is how often a command with a request id is sent again after a lost connection.
const MaxResends = 3

// resendPause is the wait before resend n.
var resendPause = []time.Duration{200 * time.Millisecond, 500 * time.Millisecond, time.Second}

// repeatPoll is how often a "running" repeat is polled for the run to end.
var repeatPoll = 250 * time.Millisecond

var requestIDPods sync.Map // address -> bool: the pod has request_ids

// NoteStatus records, from a status reply, whether the pod at addr has request ids.
func NoteStatus(addr string, status json.RawMessage) {
	has, err := features.Has(status, "request_ids")
	if err == nil {
		requestIDPods.Store(strings.TrimSpace(addr), has)
	}
}

// HasRequestIDs says the pod at addr is known (from a status reply) to have request ids.
func HasRequestIDs(addr string) bool {
	v, ok := requestIDPods.Load(strings.TrimSpace(addr))
	return ok && v.(bool)
}

// ForgetRequestIDs forgets what is known about every pod (tests).
func ForgetRequestIDs() { requestIDPods = sync.Map{} }

// NewRequestID is a fresh unique id: 32 hex characters (the pod takes 1 to 64).
func NewRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// readOnlyOps are the sequence ops a repeat changes nothing for.
var readOnlyOps = map[string]bool{"status": true, "result": true, "compile": true}

// readOnlyCmds are commands that only read: they carry no id and are simply sent again.
var readOnlyCmds = map[string]bool{
	"status": true, "ping": true, "identity_public": true, "diag": true, "target_status": true,
	"power_status": true, "sensor_status": true, "can_status": true, "i2c_status": true,
	"cloud_status": true, "wiring_list": true, "wiring_get": true, "capture_read": true, "lan_clients": true,
}

// WantsRequestID says req is a command that should carry an id: it has a command name, no id yet, and
// it is not a plain read.
func WantsRequestID(req map[string]any) bool {
	cmd, _ := req["cmd"].(string)
	if cmd == "" {
		return false
	}
	if _, has := req["req_id"]; has {
		return false
	}
	if cmd == "sequence" {
		op, _ := req["op"].(string)
		return !readOnlyOps[op]
	}
	return !readOnlyCmds[cmd]
}

// withRequestID is req with a fresh id (a copy), when the pod at addr has the feature and req needs one.
func withRequestID(addr string, req map[string]any) map[string]any {
	if !HasRequestIDs(addr) || !WantsRequestID(req) {
		return req
	}
	out := make(map[string]any, len(req)+1)
	for k, v := range req {
		out[k] = v
	}
	out["req_id"] = NewRequestID()
	return out
}

// WithRequestID is the exported form of withRequestID for another transport (embeddedci.com's command
// channel): has says the pod has request ids.
func WithRequestID(has bool, req map[string]any) map[string]any {
	if !has || !WantsRequestID(req) {
		return req
	}
	out := make(map[string]any, len(req)+1)
	for k, v := range req {
		out[k] = v
	}
	out["req_id"] = NewRequestID()
	return out
}

// connLost marks an error as a connection that ended before the reply was read: a send that failed,
// a reset, or a pod that closed the line.
type connLost struct{ err error }

func (e *connLost) Error() string { return e.err.Error() }
func (e *connLost) Unwrap() error { return e.err }

func lost(err error) error {
	if err == nil {
		return nil
	}
	return &connLost{err: err}
}

// IsConnectionLost says err is a connection that dropped before the reply (not a refusal, a timeout of
// the caller's context or a parse failure).
func IsConnectionLost(err error) bool {
	var cl *connLost
	return errors.As(err, &cl)
}

// MarkConnectionLost marks err (from another transport) as a lost connection, for Resending.
func MarkConnectionLost(err error) error { return lost(err) }

// Repeat is the data of a repeat reply.
type Repeat struct {
	Repeat bool   `json:"repeat"`
	State  string `json:"state"`
	OK     *bool  `json:"ok"`
	RunID  int    `json:"run_id"`
	Code   string `json:"code"`
	// Message and Args are the refusal's detail when the pod's record of the first attempt has any (the line
	// and step of a refused sequence run); today's firmware keeps the code only.
	Message string         `json:"message"`
	Args    map[string]any `json:"args"`
}

// parseRepeat returns the repeat reply in data, when req carried an id and data is one.
func parseRepeat(req map[string]any, data json.RawMessage) (*Repeat, bool) {
	if _, has := req["req_id"]; !has || len(data) == 0 || data[0] != '{' {
		return nil, false
	}
	var r Repeat
	if json.Unmarshal(data, &r) != nil || !r.Repeat {
		return nil, false
	}
	return &r, true
}

// Sender is one command round trip on some transport.
type Sender func(ctx context.Context, req map[string]any) (json.RawMessage, error)

// Resending runs send for req. When the connection is lost and req carries an id, it sends the same line
// again (up to MaxResends times, with a short pause), then turns a repeat reply into the normal result
// with resolve. A request without an id is sent once.
func Resending(ctx context.Context, req map[string]any, send Sender, addr string) (json.RawMessage, error) {
	_, withID := req["req_id"]
	for attempt := 0; ; attempt++ {
		data, err := send(ctx, req)
		if err != nil {
			if withID && IsConnectionLost(err) && attempt < MaxResends && ctx.Err() == nil {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(resendPause[attempt]):
				}
				continue
			}
			if withID && IsConnectionLost(err) && attempt >= MaxResends {
				// no attempt was answered (no reply, no repeat record): the pod may never have got it
				return nil, lost(fmt.Errorf("%v: no answer after %d tries (request id %v); it is unknown whether the pod got the command: %w",
					req["cmd"], attempt+1, req["req_id"], ErrUnacknowledged))
			}
			if attempt > 0 {
				err = &resentError{err: err}
			}
			return nil, err
		}
		if rep, ok := parseRepeat(req, data); ok {
			d, err := ResolveRepeat(ctx, req, rep, send, addr)
			if err != nil {
				err = &resentError{err: err}
			}
			return d, err
		}
		return data, nil
	}
}

// ResolveRepeat is what the reply to req would have been, from the pod's repeat answer: the same
// refusal for ok:false; for a sequence run the result read by its run_id ({started, run_id} for an async
// run, polling while the pod says it is still running); null for any other command that ran ok.
func ResolveRepeat(ctx context.Context, req map[string]any, rep *Repeat, send Sender, addr string) (json.RawMessage, error) {
	cmd, _ := req["cmd"].(string)
	if rep.OK != nil && !*rep.OK {
		err := replyErrorAt(&reply{Status: "error", Code: rep.Code, Message: rep.Message, Args: rep.Args}, addr)
		if len(rep.Args) == 0 && cmd == "sequence" {
			// the pod's record of the first attempt is the code alone: say where the detail is, instead of
			// printing a refusal that looks complete
			err = &repeatedRefusal{err: err, msg: rep.Message}
		}
		return nil, err
	}
	if op, _ := req["op"].(string); cmd == "sequence" && op == "run" {
		if rep.RunID <= 0 {
			return nil, fmt.Errorf("sequence run: the pod has the run but did not report its run_id; read the pod's newest run with `sequence status`")
		}
		if async, _ := req["async"].(bool); async {
			return json.RawMessage(fmt.Sprintf(`{"started":true,"run_id":%d,"status":"running"}`, rep.RunID)), nil
		}
		for rep.State == "running" {
			st, err := send(ctx, map[string]any{"cmd": "sequence", "op": "status", "run_id": rep.RunID})
			if err != nil {
				return nil, err
			}
			var s struct {
				Done bool `json:"done"`
			}
			if json.Unmarshal(st, &s) == nil && s.Done {
				break
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(repeatPoll):
			}
		}
		return send(ctx, map[string]any{"cmd": "sequence", "op": "result", "run_id": rep.RunID, "offset": 0})
	}
	if rep.OK == nil {
		return nil, fmt.Errorf("%s: the connection was lost and the pod ran the command, but kept no reply for it (request id %v); check the pod state before repeating it", cmd, req["req_id"])
	}
	return json.RawMessage("null"), nil
}

// repeatedRefusal is a refusal read from the pod's record of a request that was sent again after the link was lost:
// the record keeps the code, not the line and step the first reply carried.
type repeatedRefusal struct {
	err error
	msg string // the pod's message, when its record kept one
}

func (e *repeatedRefusal) Error() string {
	msg := ""
	if e.msg != "" {
		msg = ": " + e.msg
	}
	return e.err.Error() + msg + " (this is the pod's record of the first attempt, which keeps the code" +
		" without the line and step: `benchpod seq check` on the file shows them)"
}

func (e *repeatedRefusal) Unwrap() error { return e.err }

// resentError marks a failure of a request that was sent again after the connection was lost (or that the pod
// answered with a repeat reply): an earlier copy may have reached the pod and run.
type resentError struct{ err error }

func (e *resentError) Error() string { return e.err.Error() }
func (e *resentError) Unwrap() error { return e.err }

// WasResent says err is the answer to a request that was sent more than once, so a copy of it may have run
// already. A caller that would start the same action again (a retry after a refusal) must not.
func WasResent(err error) bool {
	var r *resentError
	return errors.As(err, &r)
}
