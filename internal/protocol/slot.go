package protocol

// Slot names the two isolated instance roles a Host manages. Per §4.4
// step 6 and invariant §5.10, no on-air effect is ever armed before a
// take is committed — Preview and OnAir are always distinct instances,
// never the same handle re-tagged.
//
// Slot lives here, not in internal/bluehost, so internal/lsdp can route
// scene-intent mirrors on it (#398) without importing bluehost: bluehost's
// own tests import internal/lsdpreception, which imports internal/lsdp,
// so an lsdp → bluehost edge cycles the bluehost test binary
// ("import cycle not allowed in test"). bluehost re-exports this type
// under its own name (type alias), so callers keep writing bluehost.Slot.
type Slot string

const (
	SlotPreview Slot = "preview"
	SlotOnAir   Slot = "on-air"
)
