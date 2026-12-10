package lsml_test

import (
	"encoding/json"
	"testing"

	"github.com/Lumencast/lumencast-go/lsml"
)

func TestValidate_Minimal(t *testing.T) {
	b := &lsml.Bundle{
		LSML:         "1.2",
		SceneID:      "main",
		SceneVersion: "sha256:abc",
		Layout:       json.RawMessage(`{"kind":"text","bind":{"value":"x"}}`),
	}
	rep := lsml.Validate(b)
	if len(rep.Errors) != 0 {
		t.Fatalf("unexpected errors: %+v", rep.Errors)
	}
}

func TestValidate_ImageRequiresAlt(t *testing.T) {
	b := &lsml.Bundle{
		LSML:         "1.2",
		SceneID:      "main",
		SceneVersion: "sha256:abc",
		Layout: json.RawMessage(`{
			"kind": "frame",
			"size": {"w":100,"h":100},
			"children": [
				{"kind":"image","bind":{"src":"team.logo"},"size":{"w":10,"h":10}}
			]
		}`),
	}
	rep := lsml.Validate(b)
	if len(rep.Errors) == 0 {
		t.Fatal("missing alt should error")
	}
}

func TestValidate_AnimateDiscipline(t *testing.T) {
	b := &lsml.Bundle{
		LSML:         "1.2",
		SceneID:      "main",
		SceneVersion: "sha256:abc",
		Layout: json.RawMessage(`{
			"kind": "frame",
			"animate": { "width": 200 }
		}`),
	}
	rep := lsml.Validate(b)
	if len(rep.Errors) == 0 {
		t.Fatal("animating width should error")
	}
}

func TestValidate_UnknownPrimitive(t *testing.T) {
	b := &lsml.Bundle{
		LSML:         "1.2",
		SceneID:      "main",
		SceneVersion: "sha256:abc",
		Layout:       json.RawMessage(`{"kind":"unicorn"}`),
	}
	rep := lsml.Validate(b)
	if len(rep.Errors) == 0 {
		t.Fatal("unknown primitive should error")
	}
}

func TestValidate_RejectsBadVersion(t *testing.T) {
	b := &lsml.Bundle{
		LSML:         "2.0",
		SceneID:      "main",
		SceneVersion: "sha256:abc",
		Layout:       json.RawMessage(`{"kind":"text","bind":{"value":"x"}}`),
	}
	rep := lsml.Validate(b)
	if len(rep.Errors) == 0 {
		t.Fatal("LSML 2.0 should error")
	}
}

// TestValidate_InstancePrimitiveAccepted is the 1.1 catalog fix the
// 1.2 update surfaced (freeze spec §6.1): `instance` is the ninth
// closed primitive and the old 1.0 validator wrongly rejected it.
func TestValidate_InstancePrimitiveAccepted(t *testing.T) {
	b := &lsml.Bundle{
		LSML:         "1.2",
		SceneID:      "main",
		SceneVersion: "sha256:abc",
		Layout:       json.RawMessage(`{"kind":"instance","bind":{"value":"x"}}`),
	}
	rep := lsml.Validate(b)
	if len(rep.Errors) != 0 {
		t.Fatalf("instance should validate in 1.2: %+v", rep.Errors)
	}
}

// TestValidate_MeetPeerAccepted is the LSML 1.2 catalog change (freeze
// D-10, #38 volet 1): `meet.peer` is an admitted primitive in 1.2.
// D-10 awaits explicit confirmation by Mathias — this test documents
// the prepared behaviour of this research branch, not a merged decision.
func TestValidate_MeetPeerAccepted(t *testing.T) {
	b := &lsml.Bundle{
		LSML:         "1.2",
		SceneID:      "main",
		SceneVersion: "sha256:abc",
		Layout:       json.RawMessage(`{"kind":"meet.peer"}`),
	}
	rep := lsml.Validate(b)
	if len(rep.Errors) != 0 {
		t.Fatalf("meet.peer should validate in 1.2: %+v", rep.Errors)
	}
}

// TestValidate_InstanceAccepted: `instance` is one of the nine closed
// 1.1 primitives (freeze spec §6.1) — the old 1.0 validator wrongly
// rejected it. A 1.2 validator must accept it.
func TestValidate_InstanceAccepted(t *testing.T) {
	b := &lsml.Bundle{
		LSML:         "1.2",
		SceneID:      "main",
		SceneVersion: "sha256:abc",
		Layout:       json.RawMessage(`{"kind":"instance"}`),
	}
	rep := lsml.Validate(b)
	if len(rep.Errors) != 0 {
		t.Fatalf("instance should validate in 1.2: %+v", rep.Errors)
	}
}

// TestValidate_RejectsLegacyVersion documents the exact-match posture:
// this package validates 1.2 bundles only. A legacy 1.0/1.1 bundle is
// validated by its own minor's validator (12-month legacy window, D-15).
func TestValidate_RejectsLegacyVersion(t *testing.T) {
	for _, v := range []string{"1.0", "1.1"} {
		b := &lsml.Bundle{
			LSML:         v,
			SceneID:      "main",
			SceneVersion: "sha256:abc",
			Layout:       json.RawMessage(`{"kind":"text","bind":{"value":"x"}}`),
		}
		rep := lsml.Validate(b)
		if len(rep.Errors) == 0 {
			t.Fatalf("LSML %s should error on a 1.2-only validator", v)
		}
	}
}

func TestHashBundle_Stable(t *testing.T) {
	b := &lsml.Bundle{
		LSML:         "1.2",
		SceneID:      "main",
		SceneVersion: "sha256:placeholder",
		Layout:       json.RawMessage(`{"kind":"text","bind":{"value":"x"}}`),
		Defaults:     map[string]any{"x": "Hello"},
	}
	h1, _, err := lsml.HashBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	h2, _, err := lsml.HashBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 {
		t.Fatalf("hash unstable: %s vs %s", h1, h2)
	}
	if len(h1) != 64 {
		t.Fatalf("hex length = %d, want 64", len(h1))
	}
}

func TestHashBundle_IndependentOfSceneVersion(t *testing.T) {
	b1 := &lsml.Bundle{
		LSML:         "1.2",
		SceneID:      "main",
		SceneVersion: "sha256:aaa",
		Layout:       json.RawMessage(`{"kind":"text","bind":{"value":"x"}}`),
	}
	b2 := *b1
	b2.SceneVersion = "sha256:bbb"
	h1, _, _ := lsml.HashBundle(b1)
	h2, _, _ := lsml.HashBundle(&b2)
	if h1 != h2 {
		t.Fatalf("scene_version influences hash: %s vs %s", h1, h2)
	}
}
