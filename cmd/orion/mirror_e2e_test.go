package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	lproto "github.com/Lumencast/lumencast-go/protocol"

	"github.com/ZabLaboratory/Orion/internal/bluehost"
	"github.com/ZabLaboratory/Orion/internal/lsdp"
	"github.com/ZabLaboratory/Orion/internal/protocol"
)

// End-to-end test of the #398 fix, at the Orion boundary
// (docs/architecture/switch-authority.md §5 "Preuve").
//
// The unit test (internal/lsdp/mirror_routing_test.go) proves the routing
// functions pick the right registry. THIS test proves the same routing
// through the REAL production artefacts: two real *lsdp.Wire kit servers
// (preview + antenne), real LSDP/1.1 WebSocket subscribers on each, and
// the real lsdp.SceneIntentMirrorFor / lsdp.SceneIntentActivate closures
// main.go wires into the scene-intent deps. It fails if:
//   - a prepare-preview produces ANY state frame on the antenne wire, or
//   - a take produces no state frame on the antenne wire, or
//   - a take produces a state frame on the preview wire, or
//   - an unrecognised slot yields a mirror at all (fail-closed leg:
//     a Take emitted without an admitted scene-intent has no slot, so
//     it must reach no wire).
//
// What it does NOT prove (out of this repo by design): the Solar render
// and the Pulsar Take. Solar re-keying / WebRTC join is Solar's job and
// the frame-boundary Take is Pulsar's; the full Orion → Solar → Pulsar
// chain needs the proof harness outside this repo, where a real Solar
// and a real Pulsar observe these same wires. Here we assert the exact
// frontier Orion owns: which wire carries the delta.
//
// Type pitfall, pinned: the snapshots forwarded below are
// *protocol.Snapshot (Orion internal). Forwarding the kit's
// *lproto.Snapshot instead compiles fine (same fields) but is silently
// dropped — sceneMirror.Forward switches on the internal type.
func TestSceneIntent_E2E_PreviewNeverReachesAntenne(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	previewWire, err := lsdp.NewWire(logger, nil)
	if err != nil {
		t.Fatalf("NewWire preview: %v", err)
	}
	antenneWire, err := lsdp.NewWire(logger, nil)
	if err != nil {
		t.Fatalf("NewWire antenne: %v", err)
	}

	// NOTE on connections: with coder/websocket a Read whose context
	// times out CLOSES the connection, so a connection used for a
	// silence check (e2eExpectSilence) must never be read again. Each
	// leg below therefore dials the connections it observes with, and
	// a silence-checked connection is discarded afterwards.
	previewConn := e2eDial(t, ctx, e2eMountWire(t, previewWire))
	defer previewConn.Close(websocket.StatusNormalClosure, "")
	antenneSilent := e2eDial(t, ctx, e2eMountWire(t, antenneWire))
	defer antenneSilent.Close(websocket.StatusNormalClosure, "")

	// Drain the join snapshots (holding scene — no active scene yet).
	e2eReadFrame(t, ctx, previewConn)
	e2eReadFrame(t, ctx, antenneSilent)

	wires := lsdp.IntentWires{Preview: previewWire, Antenne: antenneWire}
	mirrorFor := lsdp.SceneIntentMirrorFor(wires)
	activate := lsdp.SceneIntentActivate(wires)

	// 1. prepare-preview: mirror + activate on preview, then a state
	//    update. The preview subscriber must observe score.team_a = 14;
	//    the antenne subscriber must observe NOTHING (#398 defect).
	previewMirror := mirrorFor("scene-1", "sha256:test-1", bluehost.SlotPreview, nil)
	if previewMirror == nil {
		t.Fatal("prepare-preview must yield a mirror")
	}
	activate("scene-1", "sha256:test-1", bluehost.SlotPreview)
	previewMirror.Forward(&protocol.Snapshot{
		SceneVersion: "sha256:test-1",
		State:        map[string]json.RawMessage{"score.team_a": json.RawMessage(`14`)},
	})
	if got := e2eReadLeaf(t, ctx, previewConn, "score.team_a"); got != "14" {
		t.Fatalf("preview subscriber saw score.team_a = %q, want 14", got)
	}
	e2eExpectSilence(t, antenneSilent, "prepare-preview produced a frame on the antenne wire (#398)")

	// 2. take: mirror + activate on antenne, then a state update. A
	//    late joiner on the antenne wire must observe score.team_a = 42
	//    in its join snapshot; the preview subscriber must observe
	//    nothing new.
	antenneMirror := mirrorFor("scene-1", "sha256:test-1", bluehost.SlotOnAir, nil)
	if antenneMirror == nil {
		t.Fatal("take must yield a mirror")
	}
	activate("scene-1", "sha256:test-1", bluehost.SlotOnAir)
	antenneMirror.Forward(&protocol.Snapshot{
		SceneVersion: "sha256:test-1",
		State:        map[string]json.RawMessage{"score.team_a": json.RawMessage(`42`)},
	})
	antenneConn := e2eDial(t, ctx, e2eMountWire(t, antenneWire))
	defer antenneConn.Close(websocket.StatusNormalClosure, "")
	if got := e2eReadLeaf(t, ctx, antenneConn, "score.team_a"); got != "42" {
		t.Fatalf("antenne subscriber saw score.team_a = %q, want 42 (take never reached the antenna)", got)
	}
	e2eExpectSilence(t, previewConn, "take produced a frame on the preview wire")

	// 3. Fail-closed: no admitted scene-intent means no slot, and an
	//    unrecognised slot must reach NO wire at all. Fresh subscribers
	//    on both wires (the earlier ones are spent by their silence
	//    checks) must observe nothing.
	previewFresh := e2eDial(t, ctx, e2eMountWire(t, previewWire))
	defer previewFresh.Close(websocket.StatusNormalClosure, "")
	antenneFresh := e2eDial(t, ctx, e2eMountWire(t, antenneWire))
	defer antenneFresh.Close(websocket.StatusNormalClosure, "")
	e2eReadFrame(t, ctx, previewFresh)
	e2eReadFrame(t, ctx, antenneFresh)
	if m := mirrorFor("scene-1", "sha256:test-1", bluehost.Slot("unknown"), nil); m != nil {
		t.Fatal("unrecognised slot must yield no mirror (fail-closed)")
	}
	activate("scene-1", "sha256:test-1", bluehost.Slot("unknown"))
	e2eExpectSilence(t, previewFresh, "unrecognised slot produced a frame on the preview wire")
	e2eExpectSilence(t, antenneFresh, "unrecognised slot produced a frame on the antenne wire")
}

// e2eMountWire serves a real kit LSDP handler on an httptest server and
// returns its ws URL (same mount shape as the public router).
func e2eMountWire(t *testing.T, wire *lsdp.Wire) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/lsdp.v1"
		wire.Handler().ServeHTTP(w, r2)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

// e2eDial opens an LSDP/1.1 connection carrying ZabGate header-trust
// headers (operator) and subscribes to the live endpoint.
func e2eDial(t *testing.T, ctx context.Context, wsURL string) *websocket.Conn {
	t.Helper()
	c, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{lproto.SubProtocolV1_1},
		HTTPHeader: http.Header{
			"X-Authenticated-User": {"user-abc"},
			"X-Authenticated-Role": {"operator"},
		},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	sub, _ := lproto.Encode(&lproto.Subscribe{})
	if err := c.Write(ctx, websocket.MessageText, sub); err != nil {
		t.Fatalf("write subscribe: %v", err)
	}
	return c
}

// e2eReadFrame returns the next state frame, skipping out-of-band roster
// frames.
func e2eReadFrame(t *testing.T, ctx context.Context, c *websocket.Conn) any {
	t.Helper()
	for {
		_, raw, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		msg, err := lproto.DecodeServer(raw)
		if err != nil {
			t.Fatalf("decode server frame %q: %v", raw, err)
		}
		if _, isRoster := msg.(*lproto.SceneRoster); isRoster {
			continue
		}
		return msg
	}
}

// e2eReadLeaf reads state frames until one carries leaf, and returns its
// value (Snapshot state or Delta patch). Fails if no such frame arrives
// before the deadline.
func e2eReadLeaf(t *testing.T, ctx context.Context, c *websocket.Conn, leaf string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		readCtx, cancel := context.WithTimeout(ctx, time.Until(deadline))
		_, raw, err := c.Read(readCtx)
		cancel()
		if err != nil {
			t.Fatalf("leaf %q never reached the subscriber (last read: %v)", leaf, err)
		}
		msg, err := lproto.DecodeServer(raw)
		if err != nil {
			t.Fatalf("decode server frame %q: %v", raw, err)
		}
		if _, isRoster := msg.(*lproto.SceneRoster); isRoster {
			continue
		}
		switch m := msg.(type) {
		case *lproto.Snapshot:
			if v, ok := m.State[leaf]; ok {
				return string(v)
			}
		case *lproto.Delta:
			for _, p := range m.Patches {
				if p.Path == leaf {
					return string(p.Value)
				}
			}
		}
		// SceneChanged and unrelated frames: keep reading.
	}
	t.Fatalf("leaf %q never reached the subscriber", leaf)
	return ""
}

// e2eExpectSilence fails if ANY state frame arrives on the connection
// within the window. A read timeout (context deadline) is the expected
// outcome: silence is the proof. Out-of-band roster frames are skipped,
// not counted — they carry show metadata, not scene state.
func e2eExpectSilence(t *testing.T, c *websocket.Conn, why string) {
	t.Helper()
	readCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	for {
		_, raw, err := c.Read(readCtx)
		if err != nil {
			return // Deadline (or close): silence observed.
		}
		msg, err := lproto.DecodeServer(raw)
		if err != nil {
			t.Fatalf("%s: undecodable frame %q: %v", why, raw, err)
		}
		if _, isRoster := msg.(*lproto.SceneRoster); isRoster {
			continue
		}
		t.Fatalf("%s: got frame %q", why, raw)
	}
}
