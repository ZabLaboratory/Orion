package lsdp

import (
	"encoding/json"
	"testing"
)

// D-7 (gel LSDP/2.0): `__lit.*` is reserved — seeded only via
// `bundle.defaults` (the bound-leaf set). An adapter must not write a
// `__lit.*` leaf the seeder never emitted, even when the bound-leaf gate
// is inactive (fail-open). Merge awaits Mathias's D-7 confirmation.
func TestWireLegal_LitReserved(t *testing.T) {
	seeded := &sceneMirror{bound: boundLeafSet{exact: map[string]struct{}{
		"__lit.text.title": {},
	}}}
	if !seeded.wireLegal("__lit.text.title", json.RawMessage(`"seeded"`)) {
		t.Error("seeded __lit leaf must stay wire-legal")
	}
	if seeded.wireLegal("__lit.text.other", json.RawMessage(`"forged"`)) {
		t.Error("unseeded __lit leaf must be dropped")
	}
	if seeded.wireLegal("__lit.image.hero", json.RawMessage(`"x.png"`)) {
		t.Error("unseeded __lit.image leaf must be dropped")
	}
	unseeded := &sceneMirror{bound: boundLeafSet{exact: map[string]struct{}{}}}
	if unseeded.wireLegal("__lit.text.title", json.RawMessage(`"forged"`)) {
		t.Error("with no seeder bundle, no __lit leaf is wire-legal")
	}
	if !unseeded.wireLegal("score", json.RawMessage(`7`)) {
		t.Error("ordinary scalar leaf must stay wire-legal without a bundle")
	}
	if unseeded.wireLegal("score", json.RawMessage(`{"o":1}`)) {
		t.Error("object leaf must stay illegal (scalar filter)")
	}
}
