package api

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ZabLaboratory/Orion/internal/attestation"
	"github.com/ZabLaboratory/Orion/internal/bluehost"
	"github.com/ZabLaboratory/Orion/internal/bluewire"
	"github.com/ZabLaboratory/Orion/internal/lsdp"
	"github.com/ZabLaboratory/Orion/internal/runtime"
)

// End-to-end test of the #398 fix, at the scene-intent handler seam
// (docs/architecture/switch-authority.md §5 "Preuve").
//
// The wire-level E2E (cmd/orion/mirror_e2e_test.go) proves the real
// router through real *lsdp.Wire kit servers and real WebSocket
// subscribers. THIS test proves the seam that test cannot see: the
// HTTP scene-intent handler actually uses the REAL router —
// postSceneIntent → startBridge → lsdp.SceneIntentMirrorFor — with
// recording registries standing in for the two wires. It fails if:
//   - a prepare-preview produces ANY MirrorForLSML call, Forward, roster
//     or activation on the antenne registry, or
//   - a take-on-air produces any of those on the preview registry, or
//   - a Take without an admitted scene-intent (untrusted signature)
//     reaches either wire at all.
//
// What it does NOT prove (out of this repo by design): the Solar render
// and the Pulsar Take. See cmd/orion/mirror_e2e_test.go's header.
//
// The no-program fixture (signedRefNoProgram + noProgramEnvelope) keeps
// the test deterministic: hasProgram=false, so startBridge forwards the
// initial snapshot synchronously and activates the wire before the
// handler answers — no bridge goroutine, no Blue instance involved.
type e2e398Registry struct {
	mirrorCalls int
	mirror      *recordingMirror
	active      []string
	rosters     int
}

func (r *e2e398Registry) MirrorForLSML(_, _ string, _ []byte) runtime.SceneMirror {
	r.mirrorCalls++
	return r.mirror
}

func (r *e2e398Registry) SetActive(sceneID string) {
	r.active = append(r.active, sceneID)
}

func (r *e2e398Registry) EmitRoster(entries []runtime.RosterEntry) {
	r.rosters++
}

func (r *e2e398Registry) forwarded() int { return r.mirror.count() }

func e2e398Deps(t *testing.T, pub ed25519.PublicKey, body json.RawMessage) (SceneIntentDeps, *e2e398Registry, *e2e398Registry) {
	t.Helper()
	preview := &e2e398Registry{mirror: &recordingMirror{}}
	antenne := &e2e398Registry{mirror: &recordingMirror{}}
	wires := lsdp.IntentWires{Preview: preview, Antenne: antenne}
	deps := SceneIntentDeps{
		Trust:         attestation.TrustSet{"canvas-key-1": pub},
		LocatorPrefix: "scenes/",
		OwnerID:       "owner-1",
		TenantID:      "tenant-1",
		Workload:      &fakeWorkload{body: body},
		Host:          bluehost.NewHost(),
		MirrorFor:     lsdp.SceneIntentMirrorFor(wires),
		Activate:      lsdp.SceneIntentActivate(wires),
		EmitRoster:    lsdp.SceneIntentEmitRoster(wires),
		Bridges:       bluewire.NewRegistry(),
	}
	return deps, preview, antenne
}

func (r *e2e398Registry) assertSilent(t *testing.T, where string) {
	t.Helper()
	if r.mirrorCalls != 0 || r.forwarded() != 0 || len(r.active) != 0 || r.rosters != 0 {
		t.Fatalf("%s: expected zero wire activity, got mirrorCalls=%d forwarded=%d active=%v rosters=%d",
			where, r.mirrorCalls, r.forwarded(), r.active, r.rosters)
	}
}

func TestSceneIntent_E2E398_PreparePreviewNeverReachesAntenne(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	bundle := alignedBundle(t)
	now := time.Now()
	ref := signedRefNoProgram(t, priv, "canvas-key-1", now, "scene-1")
	deps, preview, antenne := e2e398Deps(t, pub, noProgramEnvelope(bundle))

	rec := sendIntent(t, deps, ref, attestation.ActionPreparePreview, "preview", "intent-e2e398-preview")
	if rec.Code != http.StatusOK {
		t.Fatalf("prepare-preview: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if preview.mirrorCalls != 1 {
		t.Fatalf("prepare-preview must call the preview wire exactly once, got %d", preview.mirrorCalls)
	}
	if preview.forwarded() != 1 {
		t.Fatalf("prepare-preview must forward the initial snapshot to preview once, got %d", preview.forwarded())
	}
	if len(preview.active) != 1 || preview.active[0] != "scene-1" {
		t.Fatalf("prepare-preview must activate the preview wire for scene-1, got %v", preview.active)
	}
	if preview.rosters != 1 {
		t.Fatalf("prepare-preview must emit one preview roster, got %d", preview.rosters)
	}
	// #398: the antenne wire must see NOTHING.
	antenne.assertSilent(t, "prepare-preview on antenne")
}

func TestSceneIntent_E2E398_TakeReachesAntenneOnly(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	bundle := alignedBundle(t)
	now := time.Now()
	ref := signedRefNoProgram(t, priv, "canvas-key-1", now, "scene-1")
	deps, preview, antenne := e2e398Deps(t, pub, noProgramEnvelope(bundle))

	rec := sendIntent(t, deps, ref, attestation.ActionTakeOnAir, "on-air", "intent-e2e398-take")
	if rec.Code != http.StatusOK {
		t.Fatalf("take-on-air: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if antenne.mirrorCalls != 1 {
		t.Fatalf("take must call the antenne wire exactly once, got %d", antenne.mirrorCalls)
	}
	if antenne.forwarded() != 1 {
		t.Fatalf("take must forward the initial snapshot to antenne once, got %d", antenne.forwarded())
	}
	if len(antenne.active) != 1 || antenne.active[0] != "scene-1" {
		t.Fatalf("take must activate the antenne wire for scene-1, got %v", antenne.active)
	}
	if antenne.rosters != 1 {
		t.Fatalf("take must emit one antenne roster, got %d", antenne.rosters)
	}
	// Symmetric leg: the take must not touch the preview wire.
	preview.assertSilent(t, "take-on-air on preview")
}

func TestSceneIntent_E2E398_UnadmittedTakeReachesNoWire(t *testing.T) {
	// The ref is signed by a key that is NOT in the trust set: no
	// admitted scene-intent exists, so the Take must fail before any
	// bridge — and therefore before any wire — is touched.
	otherPub, _, _ := ed25519.GenerateKey(nil)
	_, priv, _ := ed25519.GenerateKey(nil)
	bundle := alignedBundle(t)
	now := time.Now()
	ref := signedRefNoProgram(t, priv, "canvas-key-1", now, "scene-1")
	deps, preview, antenne := e2e398Deps(t, otherPub, noProgramEnvelope(bundle))

	rec := sendIntent(t, deps, ref, attestation.ActionTakeOnAir, "on-air", "intent-e2e398-unadmitted")
	if rec.Code == http.StatusOK {
		t.Fatalf("unadmitted take must not succeed, got 200: %s", rec.Body.String())
	}
	preview.assertSilent(t, "unadmitted take on preview")
	antenne.assertSilent(t, "unadmitted take on antenne")
}

// TestSceneIntent_E2E398_TargetActionMismatchRejected pins the #398
// defense-in-depth added on this branch: `target` was decoded but never
// read, so a contradictory intent (prepare-preview + target=on-air, or
// take-on-air + target=preview) was silently accepted and routed by
// action alone. Both contradictory pairs must now fail with 400
// TARGET_ACTION_MISMATCH before attestation, touching neither wire.
// An absent `target` stays accepted (legacy senders); only the exact
// preview/on-air confusion is fail-closed.
func TestSceneIntent_E2E398_TargetActionMismatchRejected(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	bundle := alignedBundle(t)
	now := time.Now()
	ref := signedRefNoProgram(t, priv, "canvas-key-1", now, "scene-1")

	cases := []struct {
		name   string
		action attestation.Action
		target string
	}{
		{"prepare-preview with target=on-air", attestation.ActionPreparePreview, "on-air"},
		{"take-on-air with target=preview", attestation.ActionTakeOnAir, "preview"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deps, preview, antenne := e2e398Deps(t, pub, noProgramEnvelope(bundle))
			rec := sendIntent(t, deps, ref, tc.action, tc.target, "intent-e2e398-mismatch")
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("mismatched target: expected 400, got %d: %s", rec.Code, rec.Body.String())
			}
			var resp sceneIntentResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("mismatched target: undecodable body %q: %v", rec.Body.String(), err)
			}
			if resp.Reason != "TARGET_ACTION_MISMATCH" {
				t.Fatalf("mismatched target: expected reason TARGET_ACTION_MISMATCH, got %q", resp.Reason)
			}
			preview.assertSilent(t, "mismatched target on preview")
			antenne.assertSilent(t, "mismatched target on antenne")
		})
	}
}
