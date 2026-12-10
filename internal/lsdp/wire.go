// Package lsdp mounts Orion's LSDP/1.1 wire on top of the lumencast-go
// server kit (ADR 007 §C.3b), driven from the SAME reactive source as
// the bespoke WS wire (internal/ws).
//
// # What this package is, and is NOT
//
// It is a thin adapter that:
//
//   - builds one lumencast-go server.Server, configured with the
//     header-trust seam Config.IdentityFromRequest (ADR 007 §C.3a) so
//     the kit derives identity from ZabGate's injected
//     X-Authenticated-* headers and IGNORES the Subscribe Token;
//   - pairs every runtime.Scene with a kit server.Scene and forwards
//     the reactive loop's output (snapshot/delta/scene_changed) onto it
//     via Scene.Set / Scene.Emit / Server.SetActive;
//   - exposes the kit's LSDP/1.1 WebSocket handler so api.RegisterPublic
//     can mount it.
//
// It is NOT an auth layer. Orion validates no JWT — the gateway-first
// non-negotiable (_shared/architecture.md §"NO local auth on
// microservices") holds **by construction**: the identity comes from the
// configured AuthSource (HeaderAuthSource on the antenne = gateway-injected
// headers already validated at the edge; localOperatorAuth on
// embedded-local = the loopback handshake), and the kit's token
// Authenticator is never instantiated.
package lsdp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Lumencast/lumencast-go/protocol"
	lserver "github.com/Lumencast/lumencast-go/server"

	"github.com/ZabLaboratory/Orion/internal/auth"
	"github.com/ZabLaboratory/Orion/internal/compiler"
	"github.com/ZabLaboratory/Orion/internal/runtime"
)

var _ runtime.MirrorRegistry = (*Wire)(nil)

// Wire owns the lumencast-go server.Server and the scene pairing. It
// implements runtime.MirrorRegistry (MirrorFor / SetActive / Drop) and
// runtime.SceneMirror (per scene, via sceneMirror).
//
// Constructed only in dual/lsdp mode; in bespoke mode no Wire exists
// and the kit code path is never reached (no-op deploy).
type Wire struct {
	srv    *lserver.Server
	logger *slog.Logger

	mu     sync.Mutex
	scenes map[string]*lserver.Scene
	// seededVersions records the scene digest of the last snapshot that was
	// actually applied to the corresponding kit scene. A later activation of
	// the same immutable render bundle can reuse that keyframe; a new digest
	// must still receive a full seed.
	seededVersions map[string]string
	// boundLeavesCache stores the immutable wire surface derived from a
	// validated LSML bundle. The bundle is content-addressed, so revisiting a
	// scene never needs to parse the same bytes again.
	boundLeavesCache map[string]boundLeafSet

	// slots is the stream-level slot-assignment mirror (ADR Blue 009 §3.3,
	// issue #260): slot_ref → peer_label, the derived LSDP cache. Guarded by
	// its own mutex (written by the assign-slot op on a scene goroutine, read
	// at SetActive replay). See slot_mirror.go.
	slotMu sync.Mutex
	slots  map[string]string

	// overlay is the stream-level overlay-app control mirror (ADR 016 Prism
	// §3.2, issue #283): app_id → {running, on_air}, the derived LSDP cache
	// (memory only — RC #11). Guarded by its own mutex (written by the
	// overlay-app.set op on a scene goroutine, read at SetActive replay). See
	// overlay_mirror.go.
	overlayMu sync.Mutex
	overlay   map[string]*overlayState

	// viewer carries the stream-level Meet viewer-credentials arming on the
	// wire (ADR Blue 009 §3.2, issue #261). nil = arming disabled (bespoke
	// mode, or no CredsFetcher wired). Set once at boot by EnableViewerCreds,
	// before any scene goroutine runs; read-only thereafter. See viewer_arm.go.
	viewer *viewerArmer

	// snapshotMetrics is the regression guard for the LSDP Snapshot-reseed
	// identity gap (ADR-BLUE-012 §16.1, B3-R6-16-ORION-PGM). Before
	// lumencast-go 0c7cfc6 (#22), protocol.Snapshot (kit type) had no
	// metadata field at all, so a scene's known projection identity was
	// UNCONDITIONALLY dropped on every bootstrap/scene-switch reseed —
	// SnapshotIdentityGap counted that real loss on every occurrence. Since
	// 0c7cfc6, Scene.emitWithCause records the metadata of every
	// EmitWithCauseAndMetadata call and stamps it onto every Snapshot the
	// kit later constructs (Set/refreshAll, join, backpressure collapse,
	// live migration) — the same call, on the same *lserver.Scene, that
	// also updates sceneMirror's own lastIdentity/hasIdentity (see
	// mirror.go recordIdentity/observeSnapshotIdentityGap), so the two are
	// structurally synchronized and a known identity is now guaranteed to
	// ride the Snapshot frame. SnapshotIdentityGap is therefore expected to
	// report zero under current code; it is kept wired (not deleted) as a
	// regression guard — a future change that desynchronizes the mirror's
	// memory from the kit scene's (e.g. a mirror rebound to a scene without
	// replaying its Delta history) is exactly the kind of bug this seam
	// exists to catch. nil = disabled (SetSnapshotMetrics never called),
	// same nil-safe posture as every other optional sink in this codebase.
	// Set once at boot, before any scene goroutine runs; read-only
	// thereafter.
	snapshotMetrics SnapshotMetrics
}

// SnapshotMetrics is the LSDP Snapshot-reseed identity-gap observability
// seam. SnapshotIdentityGap counts a Snapshot forward for a scene that has a
// known current projection identity WHICH THE FRAME ACTUALLY FAILED TO
// CARRY — a genuine loss. Since lumencast-go 0c7cfc6 (#22) stamps a scene's
// last known metadata onto every Snapshot it constructs, this can no longer
// happen through the normal EmitWithCauseAndMetadata path (see the
// snapshotMetrics field doc above) — the seam is kept as a regression guard,
// not deleted, so a future desync would still be caught. A scene with no
// known identity yet (nothing has forwarded a Delta for it) is not a gap and
// is not counted here — the kit legitimately omits fields it never learned.
type SnapshotMetrics interface {
	SnapshotIdentityGap(sceneID string)
}

// SetSnapshotMetrics installs the Snapshot identity-gap metrics sink.
// nil-safe: a nil sink (never called) disables counting; the Snapshot
// forward itself is unaffected either way — same posture as
// SetWSMetrics/SetExecMetrics. Call once at boot, before any scene is
// loaded.
func (w *Wire) SetSnapshotMetrics(m SnapshotMetrics) { w.snapshotMetrics = m }

// EnableViewerCreds turns on stream-level Meet viewer-credentials arming on
// this wire (ADR Blue 009 §3.2, issue #261). Called once at boot, before any
// scene is loaded. fetch resolves a `peer_label` to its room viewer creds;
// refresh is the rotation interval (<= 0 disables the ticker — re-arms only on
// a peer-set change). The armer goroutine exits on ctx cancel.
func (w *Wire) EnableViewerCreds(ctx context.Context, fetch CredsFetcher, refresh time.Duration) {
	if fetch == nil {
		return
	}
	a := &viewerArmer{
		wire:    w,
		fetch:   fetch,
		refresh: refresh,
		logger:  w.logger,
		ctx:     ctx,
		dirty:   make(chan struct{}, 1),
		peers:   map[string]struct{}{},
	}
	w.viewer = a
	go a.loop()
}

// NewWire builds the kit server. The kit Server is constructed but its
// own Run() is never called — Orion mounts the handler on its existing
// public mux (Handler()), so the kit shares Orion's listener rather than
// binding a second port.
//
// IdentityFromRequest is the ADR 007 §C.3a seam: serveLSDP calls it
// instead of Auth.Authenticate(token). Auth is left nil — Orion validates
// no JWT, and the kit's New() accepts IdentityFromRequest alone.
//
// src is the SAME identity seam the HTTP gates and the bespoke WS use
// (ADR 016 §3.2-2): HeaderAuthSource on the antenne (ZabGate-injected
// X-Authenticated-* headers), localOperatorAuth on embedded-local (the
// loopback handshake header X-Orion-Local-Auth). nil ⇒ HeaderAuthSource,
// keeping the antenne path byte-for-byte. Only WHO derives the Identity
// changes; the role mapping below is identical either way.
func NewWire(logger *slog.Logger, src auth.AuthSource) (*Wire, error) {
	srv, err := lserver.New(lserver.Config{
		// ListenAddr is required by New() even though we never call
		// Run(); a sentinel keeps construction valid. The kit handler
		// is mounted on Orion's mux via Handler(), not bound here.
		ListenAddr:          "127.0.0.1:0",
		IdentityFromRequest: identityFromRequest(src),
		Logger:              logger.With("component", "lsdp"),
	})
	if err != nil {
		return nil, err
	}
	return &Wire{
		srv:              srv,
		logger:           logger.With("component", "lsdp"),
		scenes:           make(map[string]*lserver.Scene),
		seededVersions:   make(map[string]string),
		boundLeavesCache: make(map[string]boundLeafSet),
	}, nil
}

func lsmlBundleKey(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func (w *Wire) boundLeavesForLSML(sceneID string, raw []byte) boundLeafSet {
	key := lsmlBundleKey(raw)
	w.mu.Lock()
	if bound, ok := w.boundLeavesCache[key]; ok {
		w.mu.Unlock()
		return bound
	}
	w.mu.Unlock()

	bound := boundLeavesFromLSML(sceneID, raw, w.logger)
	w.mu.Lock()
	if existing, ok := w.boundLeavesCache[key]; ok {
		w.mu.Unlock()
		return existing
	}
	w.boundLeavesCache[key] = bound
	w.mu.Unlock()
	return bound
}

// Close drains the LSDP wire for shutdown (Orion #399): it sends a WS
// Close frame (1001 GoingAway) to every live subscriber through the
// kit's Server.CloseAll, BEFORE the owning http.Server is shut down.
// Without this step the process exit cuts the connections with no Close
// frame and clients observe an abrupt EOF. It does not wait for clients
// to acknowledge; subscribers resync via snapshot / since_sequence on
// reconnect, as before. Nil-safe on a never-built wire only via the
// caller checking w != nil (Wire is always constructed by NewWire).
func (w *Wire) Close() {
	w.srv.CloseAll(websocket.StatusGoingAway, "orion shutting down")
}

// Handler returns the kit's LSDP/1.1 WebSocket handler so the public
// router can mount it (ADR 007 §C.5 dual-wire — a distinct route, the
// bespoke /show/stream is untouched). The kit's Mux() fixes the route
// at /lsdp.v1; we strip whatever prefix Orion mounts it under so the
// kit sees its own route.
func (w *Wire) Handler() http.Handler {
	return w.srv.Mux()
}

// AllowLoopbackBrowserOrigin adapts the browser Origin for an embedded-local
// Orion listener. Prism's Solar document is served from a different ephemeral
// loopback port than Orion, so coder/websocket's default same-host origin
// check rejects a legitimate local viewer before LSDP authentication runs.
// The adapter is intentionally limited to loopback hosts and rewrites only a
// cloned request; the remote/antenne handler remains byte-for-byte unchanged.
func AllowLoopbackBrowserOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") == "" || !isLoopbackHost(r.Host) {
			next.ServeHTTP(w, r)
			return
		}
		clone := r.Clone(r.Context())
		clone.Header.Set("Origin", "http://"+r.Host)
		next.ServeHTTP(w, clone)
	})
}

func isLoopbackHost(hostport string) bool {
	host := hostport
	if parsed, _, err := net.SplitHostPort(hostport); err == nil {
		host = parsed
	}
	host = strings.Trim(host, "[]")
	parsedIP := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (parsedIP != nil && parsedIP.IsLoopback())
}

// MirrorFor registers (or returns the existing) kit scene for sceneID
// and returns a runtime.SceneMirror that forwards onto it. The first
// registered scene becomes the kit's active scene (matching the kit's
// own NewScene semantics), so a single-scene live show needs no
// explicit SetActive.
func (w *Wire) MirrorFor(sceneID, sceneVersion string, bundle *compiler.RenderBundle) runtime.SceneMirror {
	return w.mirrorFor(sceneID, sceneVersion, boundLeavesFromBundle(bundle))
}

// MirrorForLSML is MirrorFor's counterpart for the stateless path (#396,
// ADR-BLUE-012): the bluehost slot only ever holds LSML bytes (see
// boundLeavesFromLSML's doc), never a *compiler.RenderBundle, so the
// bound-leaf surface is derived from those bytes directly instead of
// going through boundLeavesFromBundle. Scene registration is otherwise
// identical to MirrorFor (same kit scene get-or-create, same mirror
// shape) — only the bound-set source differs.
func (w *Wire) MirrorForLSML(sceneID, sceneVersion string, lsmlBundle []byte) runtime.SceneMirror {
	return w.mirrorFor(sceneID, sceneVersion, w.boundLeavesForLSML(sceneID, lsmlBundle))
}

// mirrorFor is the shared scene get-or-create body both MirrorFor and
// MirrorForLSML drive, parameterised only by the already-computed bound
// set so neither caller duplicates the kit scene bookkeeping.
func (w *Wire) mirrorFor(sceneID, sceneVersion string, bound boundLeafSet) runtime.SceneMirror {
	w.mu.Lock()
	defer w.mu.Unlock()
	sc, ok := w.scenes[sceneID]
	skipSnapshot := false
	if !ok {
		sc = w.srv.NewScene(sceneID, lserver.WithSceneVersion(sceneVersion))
		w.scenes[sceneID] = sc
	} else {
		sc.SetVersion(sceneVersion)
		skipSnapshot = sceneVersion != "" && w.seededVersions[sceneID] == sceneVersion
	}
	return &sceneMirror{
		wire:         w,
		sceneID:      sceneID,
		scene:        sc,
		bound:        bound,
		skipSnapshot: skipSnapshot,
	}
}

// SetActive points the kit's live endpoint at sceneID and migrates its
// live subscribers (scene_changed + fresh snapshot), mirroring
// Show.SetActive. A miss is logged, not fatal — the bespoke wire is the
// source of truth for the switch; the kit is a parallel consumer.
func (w *Wire) SetActive(sceneID string) {
	if err := w.srv.SetActive(sceneID); err != nil && !errors.Is(err, lserver.ErrSceneNotFound) {
		w.logger.Warn("lsdp set active failed", "scene_id", sceneID, "err", err)
		return
	} else if errors.Is(err, lserver.ErrSceneNotFound) {
		w.logger.Warn("lsdp set active: scene not registered", "scene_id", sceneID)
		return
	}
	// Stream-level slot bindings outlive any scene (ADR Blue 009 §3.3): re-key
	// them onto the freshly-activated scene so a `meet-peer` slot persists
	// across the switch and a late joiner sees them in the destination
	// snapshot. issue #260.
	w.replaySlots(sceneID)
	// Overlay-app control is stream-level too (ADR 016 Prism §3.2, issue #283)
	// but is now carried on the show-level `overlay_apps` frame (lumencast-go
	// v0.2.0, #292), which the kit caches + replays on join independently of any
	// scene — so there is NO per-SetActive overlay replay here anymore.
	// Viewer credentials are stream-level too (ADR Blue 009 §3.2): replay the
	// last-armed `__cam.viewer` payload onto the freshly-activated scene so a
	// `meet-peer` slot keeps rendering across the switch. issue #261.
	if w.viewer != nil {
		w.viewer.replay(sceneID)
	}
}

// Drop forgets a scene's pairing on Unload. The kit has no public
// scene-removal API; dropping the local handle is enough — a re-Load of
// the same id calls NewScene again, which the kit replaces atomically.
func (w *Wire) Drop(sceneID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.scenes, sceneID)
}

// EmitRoster publishes the show's scene roster on the kit (Prism#230).
// It maps the runtime entries onto protocol.RosterEntry and hands them to
// server.SetRoster, which caches the roster and fans a scene_roster frame
// out to every live 1.1 subscriber (and replays it to each new one after
// its snapshot). An empty roster is valid (idle show → entries: []).
func (w *Wire) EmitRoster(entries []runtime.RosterEntry) {
	wire := make([]protocol.RosterEntry, len(entries))
	for i, e := range entries {
		wire[i] = protocol.RosterEntry{SceneID: e.SceneID, SceneVersion: e.SceneVersion}
	}
	w.srv.SetRoster(wire)
}

// identityFromRequest builds the kit's identity seam (ADR 007
// §C.3a/§C.3.seam) over a configurable AuthSource — the SAME seam the
// HTTP gates and the bespoke WS use (ADR 016 §3.2-2). It maps the derived
// Orion Identity onto the kit's server.Identity. The Subscribe frame's
// Token is never consulted; no JWT is validated here.
//
// On the antenne the source is HeaderAuthSource (ZabGate-injected
// X-Authenticated-* headers — the historical behaviour); on embedded-local
// it is localOperatorAuth, so the loopback handshake header
// X-Orion-Local-Auth is honoured on the .lsdp route too. A nil source
// defaults to HeaderAuthSource, keeping every existing call site
// byte-for-byte.
//
// Role mapping: Orion's RoleAdmin has no kit equivalent (the kit knows
// viewer/operator/service/test). Admins write everywhere, which is the
// kit operator's privilege, so admin maps to operator. An anonymous /
// unrecognised role yields an Anonymous identity, which the kit treats
// as auth failure (closes with AUTH_DENIED) — same as the bespoke
// wire's IsAuthenticated gate.
func identityFromRequest(src auth.AuthSource) func(*http.Request) (lserver.Identity, error) {
	if src == nil {
		src = auth.HeaderAuthSource{}
	}
	return func(r *http.Request) (lserver.Identity, error) {
		id := src.FromHeaders(r.Header)
		role, ok := mapRole(id.Role)
		if !ok {
			return lserver.Anonymous(), nil
		}
		return lserver.Identity{
			Subject: id.UserID,
			Role:    role,
			Paths:   id.Paths,
		}, nil
	}
}
