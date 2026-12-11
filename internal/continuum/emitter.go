// Package continuum emits Orion decisions to the Continuum journal
// (trinité Pulsar) through the continuum_writer Unix socket.
//
// Frontier (docs/trinity/continuum-orion-contract.md in the Pulsar
// repo, enforced by the writer): Orion decides, Continuum journals
// and replays, the engine states execution. This package therefore
// only ever emits intent / abort / marker as emitter "orion" —
// never take, mutation or output facts.
//
// The emitter is inert without explicit configuration: an empty
// socket path disables it entirely and Orion's behaviour is byte-for-
// byte the default one, exactly like the LSDP/2.0 decision sink
// (internal/lsdpv2) it mirrors. Emission is best-effort with a short
// deadline: the local decision stands even if the writer is down,
// every failure is returned to the caller for logging, and the
// decision path is never blocked longer than the deadline.
package continuum

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultDeadline bounds one emission (dial + write + ack). A take
// decision must not wait on journaling; 250 ms is far above the
// measured local-socket ack latency (sub-ms) and far below any
// operator-visible delay.
const DefaultDeadline = 250 * time.Millisecond

// Decision is one Orion scene selection, before execution.
type Decision struct {
	Lane         string // "program" | "preview"
	SceneID      string
	Version      string
	StreamID     string
	ActivationID string // unique intent id (native.NewID)
	DecidedAt    time.Time
}

// OutputID maps an Orion lane to the Continuum output identity the
// engine plugin reports (PGM for program; PVW for preview).
func OutputID(lane string) string {
	if lane == "preview" {
		return "PVW"
	}
	return "PGM"
}

func payloadField(v string) string {
	// Payload is k=v;k=v with writer caps; keep values single-line
	// and separator-free so the journal stays parseable.
	r := strings.NewReplacer(";", "_", "=", "_", "\n", "_", "\r", "_", "\t", "_")
	return r.Replace(v)
}

// Emitter is one serialised connection to continuum_writer. Safe for
// concurrent use; reconnects lazily after a failure.
type Emitter struct {
	socket   string
	token    string
	deadline time.Duration

	mu   sync.Mutex
	conn net.Conn
	r    *bufio.Reader

	acked  atomic.Uint64
	failed atomic.Uint64
	lastNs atomic.Int64 // last ack latency, ns
}

// New returns an emitter for the writer socket, or a disabled
// emitter when socketPath is empty. Token is the optional shared
// writer token (CONTINUUM_WRITER_TOKEN on the writer side); it is
// sent per event and never journaled.
func New(socketPath, token string) *Emitter {
	return &Emitter{socket: strings.TrimSpace(socketPath), token: token, deadline: DefaultDeadline}
}

// Enabled reports whether this emitter publishes anywhere.
func (e *Emitter) Enabled() bool { return e != nil && e.socket != "" }

// Stats returns acked/failed counts and the last ack latency.
func (e *Emitter) Stats() (acked, failed uint64, lastLatency time.Duration) {
	if e == nil {
		return 0, 0, 0
	}
	return e.acked.Load(), e.failed.Load(), time.Duration(e.lastNs.Load())
}

type wireEvent struct {
	Emitter     string `json:"emitter"`
	Type        string `json:"type"`
	MediaTimeNs int64  `json:"media_time_ns"`
	WallTimeNs  int64  `json:"wall_time_ns"`
	IntentID    string `json:"intent_id"`
	OutputID    string `json:"output_id"`
	SourceID    string `json:"source_id"`
	Payload     string `json:"payload"`
	Token       string `json:"token,omitempty"`
}

type wireAck struct {
	OK    bool   `json:"ok"`
	Seq   uint64 `json:"seq"`
	Hash  string `json:"hash"`
	Error string `json:"error"`
}

// Intent emits the decision before execution is requested, so the
// journal's causal order is intent < engine take. media_time_ns is
// -1: Orion does not own the engine frame clock, the writer
// estimates media time (contract §Sémantique).
func (e *Emitter) Intent(ctx context.Context, d Decision) (uint64, error) {
	action := "take-on-air"
	if d.Lane == "preview" {
		action = "prepare-preview"
	}
	return e.emit(ctx, wireEvent{
		Type:     "intent",
		IntentID: d.ActivationID,
		OutputID: OutputID(d.Lane),
		SourceID: d.SceneID,
		Payload: "action=" + action +
			";lane=" + payloadField(d.Lane) +
			";scene_version=" + payloadField(d.Version) +
			";stream_id=" + payloadField(d.StreamID) +
			";origin=orion-scene-control",
	}, d.DecidedAt)
}

// Abort emits the cancellation of a previously emitted intent whose
// execution failed or was superseded before taking effect.
func (e *Emitter) Abort(ctx context.Context, d Decision, reason string) (uint64, error) {
	return e.emit(ctx, wireEvent{
		Type:     "abort",
		IntentID: d.ActivationID,
		OutputID: OutputID(d.Lane),
		SourceID: d.SceneID,
		Payload:  "reason=" + payloadField(reason) + ";lane=" + payloadField(d.Lane) + ";origin=orion-scene-control",
	}, time.Now())
}

// Marker emits a free-form decision-side marker (never a fact).
func (e *Emitter) Marker(ctx context.Context, outputID, payload string) (uint64, error) {
	return e.emit(ctx, wireEvent{Type: "marker", OutputID: outputID, Payload: payload}, time.Now())
}

func (e *Emitter) emit(ctx context.Context, ev wireEvent, at time.Time) (uint64, error) {
	if !e.Enabled() {
		return 0, nil
	}
	if at.IsZero() {
		at = time.Now()
	}
	ev.Emitter = "orion"
	ev.MediaTimeNs = -1
	ev.WallTimeNs = at.UnixNano()
	ev.Token = e.token
	raw, err := json.Marshal(ev)
	if err != nil {
		e.failed.Add(1)
		return 0, err
	}
	raw = append(raw, '\n')

	e.mu.Lock()
	defer e.mu.Unlock()
	start := time.Now()
	seq, err := e.exchange(ctx, raw)
	if err != nil {
		// One reconnect retry: a writer restart must not lose the
		// decision if it is already back. A second failure is
		// reported; the decision itself is never blocked further.
		e.dropLocked()
		seq, err = e.exchange(ctx, raw)
	}
	if err != nil {
		e.dropLocked()
		e.failed.Add(1)
		return 0, err
	}
	e.acked.Add(1)
	e.lastNs.Store(time.Since(start).Nanoseconds())
	return seq, nil
}

func (e *Emitter) exchange(ctx context.Context, raw []byte) (uint64, error) {
	deadline := time.Now().Add(e.deadline)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if e.conn == nil {
		dialer := net.Dialer{Deadline: deadline}
		conn, err := dialer.DialContext(ctx, "unix", e.socket)
		if err != nil {
			return 0, fmt.Errorf("continuum dial %s: %w", e.socket, err)
		}
		e.conn = conn
		e.r = bufio.NewReader(conn)
	}
	_ = e.conn.SetDeadline(deadline)
	if _, err := e.conn.Write(raw); err != nil {
		return 0, fmt.Errorf("continuum write: %w", err)
	}
	line, err := e.r.ReadBytes('\n')
	if err != nil {
		return 0, fmt.Errorf("continuum ack read: %w", err)
	}
	var ack wireAck
	if err := json.Unmarshal(line, &ack); err != nil {
		return 0, fmt.Errorf("continuum ack parse: %w", err)
	}
	if !ack.OK {
		return 0, errors.New("continuum writer rejected event: " + ack.Error)
	}
	return ack.Seq, nil
}

func (e *Emitter) dropLocked() {
	if e.conn != nil {
		_ = e.conn.Close()
		e.conn = nil
		e.r = nil
	}
}

// Close drops the writer connection. The emitter stays usable
// (lazy reconnect) unless disabled.
func (e *Emitter) Close() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dropLocked()
}
