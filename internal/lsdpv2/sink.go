// Package lsdpv2 emits Orion scene decisions as LSDP/2.0 mutations to
// the LSDP server (schema orion.scene-control.v1).
//
// Chain of responsibility, LSDP/2.0 frozen decision (2026-12-08):
// Orion decides, the LSDP server holds the state, Solar hosts, Vision
// renders. This package is the first link: when Orion selects a scene
// for a lane (program / preview), the decision is published as one
// `lsdp.apply/1` mutation on the `orion/state` target, addressed by
// the server's current state hash. The server — never Orion — owns
// sequencing, receipts and replay; a refused mutation is never
// applied, and a retry never re-applies an accepted one (the
// activation id is the stable idempotency key).
//
// The sink is best-effort by design: the local decision (scene intent
// already accepted by the host API) stands even if the LSDP server is
// unreachable, and every failure is logged by the caller. It is
// disabled entirely when no LSDP/2.0 address is configured.
package lsdpv2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	native "github.com/ZabLaboratory/Orion/third_party/lsdpnative"
)

// Target is the LSDP target holding the orion.scene-control.v1 document.
const Target = "orion/state"

// Decision is one Orion scene selection for one lane.
type Decision struct {
	Lane         string // "program" | "preview"
	SceneID      string
	Version      string // scene_version (sha256:…)
	StreamID     string
	ActivationID string // 32-hex idempotency id (native.NewID)
	DecidedAt    time.Time
}

// Sink publishes decisions to one LSDP/2.0 server over its native TCP
// binding. It is safe for concurrent use; exchanges on one connection
// are serialised by the underlying client.
type Sink struct {
	addr  string
	token string

	mu     sync.Mutex
	client *native.Client
}

// New returns a sink for addr (host:port), or a disabled sink when addr
// is empty. A loopback address may be cleartext; any other address
// requires TLS (enforced by the native client).
func New(addr, token string) *Sink {
	return &Sink{addr: strings.TrimSpace(addr), token: token}
}

// Enabled reports whether this sink publishes anywhere.
func (s *Sink) Enabled() bool { return s != nil && s.addr != "" }

func (s *Sink) dial(ctx context.Context) (*native.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		return s.client, nil
	}
	client, err := native.Dial(ctx, s.addr, s.token, nil)
	if err != nil {
		return nil, fmt.Errorf("lsdpv2 dial %s: %w", s.addr, err)
	}
	s.client = client
	return client, nil
}

func (s *Sink) drop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		_ = s.client.Close()
		s.client = nil
	}
}

// state is the server's `get` result for Target.
type state struct {
	StateHash string         `json:"stateHash"`
	State     map[string]any `json:"state"`
}

func (s *Sink) getState(ctx context.Context, client *native.Client) (state, error) {
	raw, err := client.Exchange(ctx, map[string]any{"kind": "get", "target": Target})
	if err != nil {
		return state{}, err
	}
	var st state
	if err := json.Unmarshal(raw, &st); err != nil {
		return state{}, fmt.Errorf("lsdpv2 get: invalid state: %w", err)
	}
	if st.StateHash == "" {
		return state{}, errors.New("lsdpv2 get: empty stateHash")
	}
	return st, nil
}

// Emit publishes one decision. It fetches the current state hash, then
// applies a single mutation replacing (or adding) the desired selection
// for the lane. A BASE_MISMATCH — the state moved between get and
// apply — is retried once with a fresh hash; any other failure closes
// the connection so the next decision redials.
func (s *Sink) Emit(ctx context.Context, d Decision) error {
	if !s.Enabled() {
		return nil
	}
	if d.Lane != "program" && d.Lane != "preview" {
		return fmt.Errorf("lsdpv2: invalid lane %q", d.Lane)
	}
	if d.SceneID == "" || d.Version == "" || d.StreamID == "" || d.ActivationID == "" {
		return errors.New("lsdpv2: incomplete decision")
	}
	client, err := s.dial(ctx)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		st, err := s.getState(ctx, client)
		if err != nil {
			s.drop()
			return fmt.Errorf("lsdpv2 get: %w", err)
		}
		op, path, value := desiredOp(st.State, d)
		mutation := map[string]any{
			"format":     "lsdp.apply/1",
			"id":         d.ActivationID,
			"target":     Target,
			"beforeHash": st.StateHash,
			"operations": []map[string]any{{
				"op":    op,
				"path":  path,
				"value": value,
			}},
			"require": "applied",
		}
		_, err = client.Exchange(ctx, mutation)
		if err == nil {
			return nil
		}
		var wire *native.WireError
		if errors.As(err, &wire) && wire.Code == "BASE_MISMATCH" && attempt == 0 {
			continue // State moved under us; re-read the hash and retry once.
		}
		s.drop()
		return fmt.Errorf("lsdpv2 apply: %w", err)
	}
	return errors.New("lsdpv2 apply: retry exhausted")
}

// desiredOp returns the single operation recording the decision,
// creating any missing ancestors (scene_control/defaults/desired) with
// the selection nested inside. The real server rejects an `add` whose
// parent path does not exist (PATH_MISSING), so the first decision
// against an empty orion/state must add at the highest missing level
// (found live against lsdpd, 2026-12-08: first Emit on `{}` failed).
func desiredOp(state map[string]any, d Decision) (op, path string, value any) {
	sel := map[string]any{
		"scene_id":      d.SceneID,
		"scene_version": d.Version,
		"stream_id":     d.StreamID,
	}
	lanePath := "/scene_control/defaults/desired/" + d.Lane
	root, _ := state["scene_control"].(map[string]any)
	if root == nil {
		return "add", "/scene_control", map[string]any{
			"defaults": map[string]any{
				"desired": map[string]any{d.Lane: sel},
			},
		}
	}
	defaults, _ := root["defaults"].(map[string]any)
	if defaults == nil {
		return "add", "/scene_control/defaults", map[string]any{
			"desired": map[string]any{d.Lane: sel},
		}
	}
	desired, _ := defaults["desired"].(map[string]any)
	if desired == nil {
		return "add", "/scene_control/defaults/desired", map[string]any{d.Lane: sel}
	}
	if _, exists := desired[d.Lane]; exists {
		return "replace", lanePath, sel
	}
	return "add", lanePath, sel
}
