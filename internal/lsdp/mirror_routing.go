// Package lsdp — scene-intent mirror routing (#398).
//
// Moved here from cmd/orion/mirror_wiring.go on the LSDP/2.0 freeze
// branch (2026-12-09, Anaïs-Recherche-orion-lsdp2-gel) so the routing
// itself is testable end-to-end: internal/api's scene-intent handler
// tests cannot import package main, so as long as the router lived in
// cmd/orion the only tests that could exercise it were unit tests that
// built their own call — exactly the blind spot #398's own review
// flagged (a test that writes its own arguments can never observe a
// reorder at the real call site). The router is pure (no I/O, no
// state); moving it changes no behaviour, only the seam: main.go now
// calls lsdp.SceneIntentMirrorFor and the handler E2E test
// (internal/api/scene_intent_e2e_398_test.go) drives the real router
// through the real HTTP handler.
package lsdp

import (
	"github.com/ZabLaboratory/Orion/internal/protocol"
	"github.com/ZabLaboratory/Orion/internal/runtime"
)

// SceneMirrorRegistry is the slice of a wire sceneIntentMirrorFor
// depends on — an interface so a test substitutes a fake instead of
// standing up a live LSDP websocket kit. *lsdp.Wire and
// *lsdpreception.Lane satisfy this directly (MirrorForLSML already
// exists there, #396).
type SceneMirrorRegistry interface {
	MirrorForLSML(sceneID, sceneVersion string, lsmlBundle []byte) runtime.SceneMirror
	SetActive(sceneID string)
}

type rosterEmitter interface {
	EmitRoster(entries []runtime.RosterEntry)
}

// GenerationMirrorRegistry is the generation-wire counterpart of
// SceneMirrorRegistry: MirrorForLSML is keyed by slot owner, and
// SetActive carries the version (generation identity never retargets
// without it).
type GenerationMirrorRegistry interface {
	MirrorForLSML(sceneID, sceneVersion, owner string, lsmlBundle []byte) runtime.SceneMirror
	SetActive(sceneID, sceneVersion string)
}

type fanoutSceneMirror []runtime.SceneMirror

func (f fanoutSceneMirror) Forward(message runtime.SubscriberMsg) {
	for _, mirror := range f {
		if mirror != nil {
			mirror.Forward(message)
		}
	}
}

// IntentWires names the preview and antenne wires BY FIELD, not
// position (#398 F1, Vigil review on d448def). sceneIntentMirrorFor's
// prior shape — two positional, identically-typed *lsdp.Wire arguments
// — compiled cleanly if silently swapped at the call site
// (`sceneIntentMirrorFor(a, b)` vs `sceneIntentMirrorFor(b, a)`), and
// no test could have caught it: a test that builds its own call always
// writes its own arguments in "the right order" by construction, so it
// never independently observes a reorder at the REAL call site. Named
// fields do not make a reorder impossible — Go still accepts the
// unkeyed positional literal `IntentWires{previewWire, antenneWire}`,
// `go vet`'s composites check only flags that for structs imported
// from another package, and IntentWires is declared here — so the
// guarantee below is CONVENTIONAL, held by both call sites writing the
// keyed `IntentWires{Preview: ..., Antenne: ...}` form, not enforced by
// the compiler. Under that convention, the only way to misroute is to
// write the wrong FIELD NAME, a visible, deliberate edit rather than an
// invisible transposition.
type IntentWires struct {
	Preview    SceneMirrorRegistry
	Antenne    SceneMirrorRegistry
	Generation GenerationMirrorRegistry
}

// SceneIntentMirrorFor resolves scene-intent's LSDP projection target
// BY FLUX (#398): the flux the caller is bridging (protocol.Slot —
// already computed by startBridge from the attestation action,
// SlotPreview for prepare-preview / SlotOnAir for take) is a required
// parameter of the resolution itself, never information the closure can
// be built without.
//
// Before #398, cmd/orion wired scene-intent's MirrorFor directly onto
// antenneWire.MirrorForLSML regardless of slot — the ONLY LSDP artefact
// a prepare-preview ever reached was the live antenne wire, because the
// function's own signature had no parameter through which "which wire"
// could even be expressed. That is the defect this function closes: the
// signature itself now makes an unrouted flux inexpressible, not just
// the one call site that used to get it wrong.
//
// sceneVersion is threaded straight through to whichever wire is picked
// (ORION-TAKE-SLOT-IDENTITY, Blue#345, #401) — the caller passes the real
// digest Prepare/Take committed on the slot; this function never hardcodes
// its own "" (the pre-#401 posture, when #398's own scope didn't yet know
// about the resolver-keying fix).
//
// F2 (Vigil): protocol.Slot is `type Slot string` (protocol/slot.go), not a
// closed enum — the prior `if slot == SlotPreview { preview } else {
// antenne }` sent EVERY non-preview value, including one that is neither
// SlotPreview nor SlotOnAir, to the live antenne wire: "unknown → live"
// is exactly the fail-open shape #398 exists to remove (the same shape
// as the cockpit's unfiltered-`target` finding). No slot value other than
// the two protocol constants reaches this function today — slot is
// derived strictly binary from the attested action in startBridge — so
// this is not a live path, but the explicit switch with a nil default
// makes an unrecognised slot fail CLOSED (no mirror, no bridge) instead
// of silently landing on the antenne.
func SceneIntentMirrorFor(wires IntentWires) func(sceneID, sceneVersion string, slot protocol.Slot, bundle []byte) runtime.SceneMirror {
	return func(sceneID, sceneVersion string, slot protocol.Slot, bundle []byte) runtime.SceneMirror {
		var mirror runtime.SceneMirror
		switch slot {
		case protocol.SlotPreview:
			mirror = wires.Preview.MirrorForLSML(sceneID, sceneVersion, bundle)
		case protocol.SlotOnAir:
			mirror = wires.Antenne.MirrorForLSML(sceneID, sceneVersion, bundle)
		default:
			return nil
		}
		if wires.Generation == nil {
			return mirror
		}
		generation := wires.Generation.MirrorForLSML(sceneID, sceneVersion, string(slot), bundle)
		return fanoutSceneMirror{mirror, generation}
	}
}

// SceneIntentActivate changes the selected wire's active scene after the
// caller has applied the real validated keyframe. SetActive must not publish
// an empty snapshot before the render bundle state is present.
func SceneIntentActivate(wires IntentWires) func(sceneID, sceneVersion string, slot protocol.Slot) {
	return func(sceneID, sceneVersion string, slot protocol.Slot) {
		switch slot {
		case protocol.SlotPreview:
			wires.Preview.SetActive(sceneID)
		case protocol.SlotOnAir:
			wires.Antenne.SetActive(sceneID)
		}
		if wires.Generation != nil {
			wires.Generation.SetActive(sceneID, sceneVersion)
		}
	}
}

// SceneIntentEmitRoster keeps the preload hint on the same wire as the
// scene-intent mirror. It is a best-effort capability of the dual LSDP wire:
// minimal test registries and bespoke embedders may omit it without changing
// scene-intent execution.
func SceneIntentEmitRoster(wires IntentWires) func(protocol.Slot, []runtime.RosterEntry) {
	return func(slot protocol.Slot, entries []runtime.RosterEntry) {
		var target SceneMirrorRegistry
		switch slot {
		case protocol.SlotPreview:
			target = wires.Preview
		case protocol.SlotOnAir:
			target = wires.Antenne
		default:
			return
		}
		emitter, ok := target.(rosterEmitter)
		if ok {
			emitter.EmitRoster(entries)
		}
	}
}
