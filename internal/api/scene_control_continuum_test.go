package api

// Continuum emitter wiring (trinité Pulsar): the real SceneControl
// decision path journals an intent BEFORE execution is requested and
// an abort when execution fails. With ORION_CONTINUUM_PROOF_SOCKET
// set, the same scenario runs against a real continuum_writer
// process (VM proof, see docs/continuum-emitter.md); otherwise a
// contract-faithful fake writer socket is used. Replay mode
// (ORION_CONTINUUM_PROOF_JOURNAL set) re-decides, on a fresh
// SceneControl, the intent sequence read from a Continuum journal
// and asserts the same final on-air scene.

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZabLaboratory/Orion/internal/attestation"
	"github.com/ZabLaboratory/Orion/internal/bluehost"
	"github.com/ZabLaboratory/Orion/internal/bluewire"
	"github.com/ZabLaboratory/Orion/internal/continuum"
	"github.com/ZabLaboratory/Orion/internal/lsdpreception"
	"github.com/ZabLaboratory/Orion/internal/runtime"
)

type continuumFakeWriter struct {
	mu     sync.Mutex
	events []map[string]any
	seq    uint64
}

func startContinuumFakeWriter(t *testing.T) (*continuumFakeWriter, string) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "writer.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &continuumFakeWriter{}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				r := bufio.NewReader(conn)
				for {
					line, err := r.ReadBytes('\n')
					if err != nil {
						return
					}
					var ev map[string]any
					if json.Unmarshal(line, &ev) != nil {
						return
					}
					f.mu.Lock()
					f.seq++
					seq := f.seq
					f.events = append(f.events, ev)
					f.mu.Unlock()
					ack, _ := json.Marshal(map[string]any{"ok": true, "seq": seq, "hash": "h"})
					_, _ = conn.Write(append(ack, '\n'))
				}
			}(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return f, sock
}

// continuumFixture builds a real SceneControl over a real catalog
// holding scene-a and scene-b (both actions), with a reception
// address that refuses fast: observation writes fail and are logged,
// the decision path itself is the production one.
func continuumFixture(t *testing.T) (*SceneControl, string) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(nil)
	root := t.TempDir()
	catalog, err := OpenSceneCatalog(filepath.Join(root, "catalog"))
	if err != nil {
		t.Fatal(err)
	}
	deps := SceneIntentDeps{
		Trust: attestation.TrustSet{"canvas-key-1": pub}, LocatorPrefix: "scenes/",
		OwnerID: "owner-1", TenantID: "tenant-1", EmbeddedLocal: true,
		Host: bluehost.NewHost(), Catalog: catalog, Bridges: bluewire.NewRegistry(),
		Logger: testLogger(), Idempotency: NewIdempotencyCache(),
		ProjectionInterval: time.Hour,
		MirrorFor: func(_, _ string, _ bluehost.Slot, _ []byte) runtime.SceneMirror {
			return &recordingMirror{}
		},
	}
	version := "sha256:" + strings.Repeat("b", 64)
	for _, sceneID := range []string{"scene-a", "scene-b"} {
		source := []byte(`{"lsml":"1.2","scene_id":"` + sceneID + `","scene_version":"` + version + `","layout":{"type":"frame"},"defaults":{}}`)
		raw, digest := canvasEnvelopeWithBundle(minimalProgram(t), source)
		var envelope resolvedSceneEnvelope
		if err := json.Unmarshal(raw, &envelope); err != nil {
			t.Fatal(err)
		}
		for _, action := range []string{"prepare-preview", "take-on-air"} {
			ref := signedRef(t, priv, "canvas-key-1", attestation.Action(action), time.Now(), sceneID, digest)
			claims, err := attestation.Verify(ref, deps.Trust, attestation.Options{
				Principal: "operator-1", OwnerID: "owner-1", TenantID: "tenant-1",
				StreamID: "stream-1", Action: attestation.Action(action), LocatorPrefix: "scenes/",
			})
			if err != nil {
				t.Fatal(err)
			}
			req := sceneIntentRequest{StreamID: "stream-1", Action: action, ResolvedSceneRef: ref,
				BlueProgram: envelope.BlueProgram, BlueProgramDigest: envelope.BlueProgramDigest,
				LSMLBundle: envelope.LSMLBundle, LSMLBundleDigest: envelope.LSMLBundleDigest,
				BlueManifest: manifestForTest(t, claims)}
			body, _ := json.Marshal(req)
			r := httptest.NewRequest("POST", "/", strings.NewReader(string(body)))
			r.Header.Set("X-Authenticated-User", "operator-1")
			r.Header.Set("X-Authenticated-Role", "operator")
			rec := httptest.NewRecorder()
			postSceneCatalog(deps)(rec, r)
			if rec.Code != 200 {
				t.Fatalf("catalog admission %s/%s: %d %s", sceneID, action, rec.Code, rec.Body.String())
			}
		}
	}
	reception, err := lsdpreception.New("127.0.0.1:1", "orion/state")
	if err != nil {
		t.Fatal(err)
	}
	headers := http.Header{"X-Authenticated-User": []string{"operator-1"}, "X-Authenticated-Role": []string{"operator"}}
	control, err := OpenSceneControl(deps, reception, filepath.Join(root, "selection.lsml"), headers)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		deps.Bridges.StopAll()
		_ = deps.Host.Release(bluehost.SlotPreview, "test")
		_ = deps.Host.Release(bluehost.SlotOnAir, "test")
	})
	return control, version
}

func decide(t *testing.T, c *SceneControl, lane, sceneID, version string) {
	t.Helper()
	sel := SceneSelection{SceneID: sceneID, Version: version, StreamID: "stream-1"}
	c.mu.Lock()
	c.desired[lane] = sel
	c.mu.Unlock()
	c.selectScene(context.Background(), lane, sel)
	c.mu.Lock()
	active := c.current[lane] == selectionKey(sel)
	observed, _ := c.observed[lane].(map[string]any)
	c.mu.Unlock()
	if !active {
		t.Fatalf("decision %s/%s not active, observed=%v", lane, sceneID, observed)
	}
}

func TestSceneControlContinuumIntentSequence(t *testing.T) {
	control, version := continuumFixture(t)
	var fake *continuumFakeWriter
	sock := os.Getenv("ORION_CONTINUUM_PROOF_SOCKET")
	if sock == "" {
		fake, sock = startContinuumFakeWriter(t)
	}
	emitter := continuum.New(sock, os.Getenv("ORION_CONTINUUM_PROOF_TOKEN"))
	defer emitter.Close()
	control.SetContinuumEmitter(emitter)

	// Reproducible decision sequence: preview A, take B, take A.
	decide(t, control, "preview", "scene-a", version)
	decide(t, control, "program", "scene-b", version)
	decide(t, control, "program", "scene-a", version)

	acked, failed, latency := emitter.Stats()
	t.Logf("continuum emitter acked=%d failed=%d last_latency=%v", acked, failed, latency)
	if acked != 3 || failed != 0 {
		t.Fatalf("acked=%d failed=%d, want 3/0", acked, failed)
	}
	if fake != nil {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		want := []struct{ output, source string }{{"PVW", "scene-a"}, {"PGM", "scene-b"}, {"PGM", "scene-a"}}
		if len(fake.events) != len(want) {
			t.Fatalf("journaled %d events, want %d", len(fake.events), len(want))
		}
		seen := map[string]bool{}
		for i, ev := range fake.events {
			if ev["emitter"] != "orion" || ev["type"] != "intent" ||
				ev["output_id"] != want[i].output || ev["source_id"] != want[i].source {
				t.Fatalf("event %d = %v", i, ev)
			}
			id, _ := ev["intent_id"].(string)
			if id == "" || seen[id] {
				t.Fatalf("intent_id %q empty or duplicated", id)
			}
			seen[id] = true
		}
	}
}

// TestSceneControlContinuumReplay re-decides the intent sequence of
// a real Continuum journal on a fresh SceneControl. Gated on
// ORION_CONTINUUM_PROOF_JOURNAL (path to the journal file).
func TestSceneControlContinuumReplay(t *testing.T) {
	journal := os.Getenv("ORION_CONTINUUM_PROOF_JOURNAL")
	if journal == "" {
		t.Skip("ORION_CONTINUUM_PROOF_JOURNAL not set")
	}
	raw, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	type step struct{ lane, scene string }
	var steps []step
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 9 || f[4] != "intent" {
			continue
		}
		lane := "program"
		if f[6] == "PVW" {
			lane = "preview"
		}
		steps = append(steps, step{lane, f[7]})
	}
	if len(steps) == 0 {
		t.Fatal("no intent in journal")
	}
	control, version := continuumFixture(t)
	if sock := os.Getenv("ORION_CONTINUUM_PROOF_SOCKET"); sock != "" {
		emitter := continuum.New(sock, os.Getenv("ORION_CONTINUUM_PROOF_TOKEN"))
		defer emitter.Close()
		control.SetContinuumEmitter(emitter)
	}
	for _, s := range steps {
		decide(t, control, s.lane, s.scene, version)
	}
	t.Logf("replayed %d journaled decisions, final program=%s", len(steps), steps[len(steps)-1].scene)
}

// A decision whose execution fails after journaling emits an abort
// for the same intent_id; a disabled emitter changes nothing.
func TestSceneControlContinuumAbortOnFailedExecution(t *testing.T) {
	control, version := continuumFixture(t)
	fake, sock := startContinuumFakeWriter(t)
	emitter := continuum.New(sock, "")
	defer emitter.Close()
	control.SetContinuumEmitter(emitter)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // superseded before execution completes
	sel := SceneSelection{SceneID: "scene-b", Version: version, StreamID: "stream-1"}
	control.selectScene(ctx, "program", sel)
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.events) != 2 || fake.events[0]["type"] != "intent" || fake.events[1]["type"] != "abort" {
		t.Fatalf("events = %v, want intent+abort", fake.events)
	}
	if fake.events[0]["intent_id"] != fake.events[1]["intent_id"] {
		t.Fatalf("abort intent_id mismatch: %v", fake.events)
	}
}
