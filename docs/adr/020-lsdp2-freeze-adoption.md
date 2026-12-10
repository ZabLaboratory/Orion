# ADR 020 — Adoption of the LSDP/2.0 freeze (LSML 1.2) in Orion

- **Status**: proposed — research branch only, merge-blocked (see §7)
- **Date**: 2026-12-09
- **Deciders**: @ClodoCapeo (Mathias — confirmation required, §7)
- **Author**: Anaïs
- **Supersedes**: —
- **Superseded by**: —
- **Branch**: `Anaïs-Recherche-orion-lsdp2-gel` (from `Anaïs-Recherche-orion-lsdp-proof` `a81b5aaf`)
- **Freeze reference**: `Lumencast/lumencast-protocol` main `46bafae4`, `spec/LSDP-2.0.md`
  (decisions D-1–D-18), gel report `LSDP-2.0-GEL-2026-12-09.md`, impact report
  `LSDP-2.0-IMPACT-2026-12-09.md` §6 (Orion).

---

## 1. Context

The LSDP/2.0 + LSML 1.2 freeze is merged in `lumencast-protocol`
(main `46bafae4`). Orion already emitted LSML 1.2 bundles
(`internal/compiler/emit_lsml.go`, `LSMLVersion = "1.2"`) and published
scene decisions to the LSDP/2.0 server (ADR 019, `internal/lsdpv2`),
but three things were still draft2 / 1.0:

- the native TCP client spoke only the draft token
  (`third_party/lsdpnative/client.go`, `wire = "LSDP-TCP/2.0-draft2"`);
- the vendored LSML validator still implemented 1.0
  (`third_party/lumencast-go/lsml/bundle.go`, `Version = "1.0"`,
  `validate.go` — 8 primitives, no `meet.peer`);
- the authoring gate never checked the `x-zab.capture` vendor contract
  (`internal/compiler/authoring_gate.go` never called
  `lsml.CheckZabCaptureNodes`), so an invalid capture node passed the
  gate.

The freeze also retires LSDP/1.1 after a 12-month legacy window (D-15),
which re-scopes ADR 007 / issue #24 (open) from "the wire" to "the
retirement".

## 2. Decision

Orion adopts the freeze, with the following scope. Everything in this
section is implemented on the branch unless marked otherwise.

### 2.1 Wire rename D-15 — implemented, coordinated deployment required

`third_party/lsdpnative/client.go`: `wire = "lsdp/2.0-tcp"`. The same
constant is the only HELLO token of both the decision sink
(`internal/lsdpv2`, `ORION_LSDP2_ADDRESS`) and the shared native
reception (`internal/lsdpreception`, `ORION_LSDP_NATIVE_ADDRESS`),
so one rename moves both. The `/ready` wire label
(`internal/api/public.go`) and the contracts table
(`docs/contracts/README.md`) follow it. The WS sub-protocol token
stays `lsdp.v2-ws` (`/` is invalid in a RFC 6455 token).

**Coordinated deployment (one window, no partial rollout):** the Rust
`lsdpd` server (`src/core.rs` `WIRE`, `src/transport.rs`,
`src/websocket.rs`), Solar (`src/server/native-server.ts`
`NATIVE_WIRE`, `vendor/lsdp-native-browser/src/browser.js`) and Orion
(this branch) must ship the rename together. During the window the
three sides accepted the four window values in reply
(`lsdp/2.0-tcp`, `lsdp.v2`, `LSDP-TCP/2.0-draft2`, `draft2` —
marqueur `D15-WINDOW`, pinned by
`third_party/lsdpnative/client_test.go`), so the order inside the
window no longer mattered: any side could migrate first. Window
step 5 — removal of the transitional acceptance — was executed
2026-12-10 on this branch: since then only `lsdp/2.0-tcp` is
accepted in reply and any other value is `INCOMPATIBLE_HELLO`
(`wireAccepted`, `TestDialRejectsTransitionalWireStrings`). The
window is still a single scheduled operation, with an end-to-end
handshake check after each move. Until that window, every side
stays on draft2.

### 2.2 Tension D-15 — RE-TRANCHÉE (décision Mathias 2026-12-10 ~10:06 CET)

Valeur unique : **`lsdp/2.0-tcp`** pour le champ HELLO `wire` (TCP).
Le chantier 2/7 (2026-12-09) avait choisi `lsdp.v2` en traitant la
ligne 139 du §3 de la spec (`wire: "lsdp/2.0-tcp"`) comme un erratum
— elle ne l'était pas : c'est la valeur décidée, et D-15, D-1, l'ADR
0001 et le tableau §2 sont relus en ce sens. La branche d'erratum
`Anaïs-Recherche-lsdp-2-wire-d15` (côté `lumencast-protocol`) est
abandonnée. `lsdp/2.0-tcp` contient `/`, invalide comme token de
sous-protocole (RFC 6455) : il ne peut donc pas servir de nom unifié
des deux bindings — le token WS reste `lsdp.v2-ws` (inchangé). Le
serveur natif (`src/core.rs`, `WIRE`) et Solar (`NATIVE_WIRE`)
doivent annoncer la même valeur dans la même fenêtre coordonnée.
La `lsdp.v2` reading is no longer the offered value: it was accepted
inbound only, during the window (`wireAccepted`, marqueur
`D15-WINDOW`, pinned by `TestDialAcceptsTransitionalWireStrings`),
and that acceptance was removed by window step 5, executed
2026-12-10 on this branch (now pinned by
`TestDialRejectsTransitionalWireStrings` — any non-`lsdp/2.0-tcp`
reply is `INCOMPATIBLE_HELLO`). This section is no longer a
merge-blocker; row 1 of §7 is closed by this correction (the
remaining merge-blockers are D-10, D-9, D-6, D-7, D-16, slots, #398,
#399, best-effort).

### 2.3 Vendored validator → LSML 1.2 — implemented

`third_party/lumencast-go/lsml`: `Version = "1.2"`;
`knownPrimitive` is the nine 1.1 closed primitives (spec §6.1 —
including `instance`, which the old 1.0 validator wrongly rejected)
plus `meet.peer` (§6.5, D-10). Version acceptance stays exact-match
(this package validates 1.2 bundles only; a legacy 1.0/1.1 bundle is
validated by its own minor's validator — the pre-existing posture,
kept deliberately). `lsml.Validate` still has no live caller
(`emit_lsml.go`); the validator remains the vendored reference.

**Vendored divergence (recorded in
`third_party/lumencast-go/README.orion.md`):** this vendored copy is
no longer byte-identical to upstream `0c7cfc65…`. Upstream has not
published a 1.2 validator yet; on the next resync, either upstream has
caught up (drop the local deltas) or the deltas must be re-applied.
Do not resync by blind copy while that note stands.

### 2.4 `x-zab.capture` — gate wired, kind maintained, supersession gated

- `gateLSMLBundle` now calls `lsml.CheckZabCaptureNodes` on the raw
  layout (children + repeat templates, which the core walk does not
  visit) and refuses with `GATE_ZAB_CAPTURE_INVALID` on the first
  violation (unknown `x-zab.sourceKind`, non-logical `x-zab.deviceRef`,
  visual kind without `size`). Tests:
  `internal/compiler/authoring_gate_test.go`
  (`TestGate_ZabCapture*_Rejected`, `TestGate_ZabCaptureValid_Passes`).
- `x-zab.capture` itself is **maintained, not removed**: per D-10 it
  is deprecated but NOT retired; supersession by `meet.peer` stays
  gated on RC-Q + RC-live (`lumencast-protocol#38`, volet 2). Nothing
  is removed from `third_party/lumencast-go/lsml/capture.go`.

### 2.5 `meet.peer` — prepared, merge-blocked on D-10

`meet.peer` is admitted in the validator (§2.3) and already carried
on the 1.1 wire as stream-level slots (`internal/lsdp/slot_mirror.go`,
`__cam.slots.*` + `__cam.viewer` arming). Orion emits no `meet.peer`
scene nodes itself (it is a scene kind carried to Solar, which already
renders it). **D-10 is a new decision awaiting explicit confirmation
by Mathias; the branch must not merge before it.**

### 2.6 Numbers (D-9) — FIXED on this branch, merge-blocked on D-9

Chantier 1/7, 2026-12-09: `lsml.HashRaw`/`canonicalize`
(`third_party/lumencast-go/lsml/hash.go`) now renders float64 `-0` as
`"0"` (LSML §3 rule 5), including the `json.Number` `"-0"`/`"-0.0"`
path. Integers beyond float64's exact range already rounded to the
nearest representable value (`9007199254740993` → `9007199254740992`)
and `2.0` renders `"2"`. The 13 cases of
`conformance/v1/fixtures/number-canon.json` are asserted in
`hash_rule5_test.go` (`TestHashRaw_NumberCanonRule5`, 13/13). **The
branch must not merge before Mathias confirms D-9** — the rounding is
an explicit precision loss, and it changes `scene_version` digests
for any bundle carrying a `-0` (or an integer beyond 2^53 hashed
before this fix).

### 2.7 D-6 / D-7 — IMPLEMENTED on this branch (chantier 1/7); D-16 conformant

- D-6 (`src` OU `bind.src`, `value` OU `bind.value`, mutually
  exclusive): exclusivity check in `authoring_gate.go` (`gateWalk`,
  `GATE_MALFORMED_NODE`); tests `TestGate_StaticSrcAndBindSrc_Rejected`,
  `TestGate_StaticValueAndBindValue_Rejected`,
  `TestGate_OneSideAlone_Passes`.
- D-7 (`__lit.*` reserved): explicit guard in `wireLegal`
  (`internal/lsdp/mirror.go`) — a `__lit.*` path is wire-legal only
  when the bundle seeder knows it (bound-leaf set); an adapter must
  not write a `__lit.*` leaf the seeder never emitted, even when the
  bound-leaf gate is inactive. Test `TestWireLegal_LitReserved`
  (`internal/lsdp/mirror_test.go`). Seeding via `bundle.defaults`
  is untouched.
- D-16 (specs in English): Orion's normative LSDP/2.0 specs are this
  ADR and ADR 019, both written in English; no translation was needed
  in this repo.
- All three decisions are new and await explicit confirmation by
  Mathias; the branch must not merge before it. They are additive and
  reversible.

### 2.8 LSDP/1.1 retirement — M9

LSDP/1.1 becomes legacy binding `lsdp.v1.1`, supported 12 months
after 2.0 publication, then withdrawn (D-15). ADR 007 stays open
until then; issue #24 is re-scoped to the retirement (it no longer
asks "which wire" — the freeze answered that — it tracks the
retirement itself). The 1.1 mirror (`internal/lsdp`, ADR 007 §C.3b)
keeps running untouched by this branch; dual emission (1.1 mirror +
2.0 sink) persists until retirement.

## 3. Publication best-effort — decision (kept, with a promotion trigger)

ADR 019 §3 left publication best-effort and deferred the question.
**Decision: keep best-effort, and promote publication failure to
decision failure only when both of these hold:**

1. Solar consumes `orion/state` as its switch source (M8 — the Solar
   consumer does not exist yet), **and**
2. the LSDP/1.1 mirror is retired (§2.8).

Rationale: today the local decision path still works through the 1.1
mirror while the 2.0 server is a proof authority. Failing a decision
because `lsdpd` is unreachable would break the live for a proof-server
outage — the exact failure ADR 019 §4 rejected ("the live must not
fail because the proof server is down"). The proof harness (not Orion)
asserts a decision reached the server; Orion logs the failure. Once
the 2.0 server is the production authority (both conditions above),
a decision that never reaches the server is a decision that never
happened, and best-effort becomes a silent divergence — that is the
moment to promote. No code changes on this branch: the trigger is
recorded here so the promotion is a one-line change
(`internal/lsdpv2/sink.go` + `internal/api/scene_control.go`) when
its conditions are met, not a re-decision.

## 4. `__cam.slots.*` on the 2.0 wire — DECIDED (option A), implementation deferred

Today the stream-level slot bindings ride the 1.1 wire only
(`slot_mirror.go`: `EmitSlotAssignment` / `EmitSlotCleared` /
`replaySlots` on the kit scene, plus the `__cam.viewer` arming). If
Solar reads slots from `orion/state` in 2.0, they are absent there.

**Decision (this branch): option A — publish the slots into
`orion/state` through the 2.0 sink, under the same leaf names
(`__cam.slots.<slot_ref>` → peer label, `null` on clear), via new
sink methods wired from the assign-slot op.** There is no viable
alternative at cutover: if the 1.1 mirror retires without a 2.0
slot path, `meet.peer` goes dark the moment the old wire dies —
every camera slot unbinds with no error anywhere — and Solar #28
re-keys the rendered `meet.peer` from exactly those leaves. The
server holds leaves opaquely, so no server change is needed, and
Solar keeps a single 2.0 source of truth — consistent with ADR 019
("the server is the single authority of state"). Option B — Solar
keeps reading slots from the 1.1 wire until the 1.1 mirror retires —
is rejected as the end state (it would keep the antenna dependent
on a retired wire); it remains only a fallback if Solar cannot read
them from `orion/state` yet.

**NOT implemented on this branch** (deferred, not declined):
implementation needs D-10 confirmed first, and Solar-side
confirmation that it reads `__cam.slots.*` from `orion/state`
(§7, row 7). The mechanism is specified: a `Sink` method mirroring
`Wire.EmitSlotAssignment` — `get` the current `stateHash`, one
`lsdp.apply/1` op (`add`/`replace` on `/__cam.slots.<slot_ref>`,
`null` on clear), same `BASE_MISMATCH` single retry and
activation-id idempotency discipline as `Sink.Emit`, and replay of
the whole slot map after each decision so a late subscriber sees
the bindings. It must be proven against a real `lsdpd` (the sink
has no live server in this repo's tests).

## 5. #398 — E2E test added, issue left open for review

The code fix (slot-parameterised `MirrorFor`, fail-closed unknown
slot) predates this branch. This branch adds the E2E proof
`switch-authority.md` §5 requires, at the two seams Orion owns:

- `cmd/orion/mirror_e2e_test.go` — real `*lsdp.Wire` kit servers
  (preview + antenne), real LSDP/1.1 WebSocket subscribers, real
  router closures: a prepare-preview produces zero frames on the
  antenne wire; a take produces the frame on antenne and nothing on
  preview; an unrecognised slot reaches no wire. (Found and fixed
  while writing it: the first version forwarded the kit's
  `*lproto.Snapshot`, which `sceneMirror.Forward` silently drops —
  it switches on Orion's internal `*protocol.Snapshot`. The test
  header pins the pitfall.)
- `internal/api/scene_intent_e2e_398_test.go` — the real HTTP
  scene-intent handler driving the real router
  (`lsdp.SceneIntentMirrorFor`) with recording registries: same three
  legs, plus a Take without an admitted scene-intent (untrusted
  signature → 403) reaching neither wire.

To make the handler seam testable, the router moved from
`cmd/orion/mirror_wiring.go` to `internal/lsdp/mirror_routing.go`
(`IntentWires`, `SceneIntentMirrorFor` / `SceneIntentActivate` /
`SceneIntentEmitRoster` — pure move, no behaviour change; `main.go`
call sites updated). The Solar render and Pulsar Take legs remain
out of this repo by design; the full Orion → Solar → Pulsar chain
needs the external proof harness.

**Issue #398 stays open.** Its closure belongs to the review of this
branch, not to this branch itself.

## 6. #399 — not fixed here, and why

Verified 2026-12-09 on the branch head:

- The rotation coordinator (`orion-workload-identity-rotation.timer`,
  2 min; threshold 240 s; certificate TTL 600 s; `docker restart
  orion` in hard) lives on the VPS host: the script it runs
  (`scripts/orion_workload_identity_rotate.py`) does not exist in this
  repo — only the runbook (`docs/runbooks/orion-workload-identity.md`)
  and the client (`internal/workload/client.go`) do. The compose file
  that wires the agent (`docker-compose.prod.yml`) is not in this repo
  either.
- Orion loads the workload mTLS keypair exactly once at boot
  (`cmd/orion/scene_intent_wiring.go:66`, `tls.LoadX509KeyPair`).
  There is no reload path anywhere: no `GetClientCertificate`, no
  SIGHUP/inotify hook. A rotation can only take effect through a
  process restart — which is the defect.
- The shutdown path (`cmd/orion/main.go:65,598-601`) gracefully shuts
  down the two HTTP servers (10 s timeout) and then logs `orion
  stopped`; no LSDP-wire / Show / bridge drain step is visible in
  that path, consistent with the runbook's observed ~0.3 ms window
  between `shutdown signal` and `orion stopped`.

The fix is therefore not an Orion code change that can be written and
proven from here. It needs, in order: (1) the spectator-impact
measurement over ≥ 2 rotation cycles and the drain-vs-clean-cut
finding the runbook requires; (2) the Atlas-side choice — longer-lived
certificate vs rotation without restart — with **Bastion clearance**
(the runbook forbids touching the certificate lifetime or the rotation
script without it, and forbids "just lengthening the 240 s
threshold": it moves the cadence, not the mechanism); (3) if the
choice is rotation without restart, an Orion-side hot reload
(`GetClientCertificate` + file watch, with trust re-validation) that
can only be proven against a real rotation environment. None of the
three is available from this session, and none was attempted. #399
remains open, P0, and the most dangerous item for the live — see the
runbook qualification checklist, all five items still unrecorded.

**VPS observation added 2026-12-09 ~13:35 CET (read-only SSH,
this branch):** the rotation timer unit exists on the host but is
`disabled; Active: inactive (dead)`, the rotation service is
`inactive (dead)`, and no `orion`/`workload` timer is scheduled.
Docker and the journal are NOT readable as user `anais`
(`permission denied` on `/var/run/docker.sock`, journal closed), so
the current restart cadence of the Orion container could NOT be
observed from here. The disabled timer means the loop described by
the runbook is not currently scheduled under that unit — whether the
restarts have stopped, or moved to another mechanism, needs a
root-level read (container restart count + logs) before any fix is
designed.

## 7. Merge-blockers — what Mathias must decide

This branch must not merge until each of these is answered:

| # | Question | Blocks |
|---|---|---|
| 1 | **D-15 tension — RE-TRANCHÉE par décision Mathias 2026-12-10 ~10:06 CET** : HELLO TCP carries `lsdp/2.0-tcp` (spec §3 l.139 — pas un erratum, la branche `Anaïs-Recherche-lsdp-2-wire-d15` est abandonnée) ; token WS `lsdp.v2-ws` inchangé (`/` invalide RFC 6455) ; fenêtre D-15 fermée par l'étape 5 exécutée 2026-12-10 sur cette branche (`lsdp.v2` + draft2 désormais refusés, `INCOMPATIBLE_HELLO`) | — (was: the wire rename, §2.1–2.2) |
| 2 | **D-10**: confirm `meet.peer` admitted in LSML 1.2 (conformance recommended, not required) | The validator update (§2.3, §2.5) |
| 3 | **D-9**: confirm rule 5 — integers > 2^53 round to the nearest float64 (precision loss), or exact integers as strings everywhere (breaks existing bundles)? | The `-0` fix (§2.6) and the signed-admission hash |
| 4 | **D-6**: confirm `src` OU `bind.src` / `value` OU `bind.value` exclusivity | Exclusivity checks (implemented chantier 1/7, §2.7) |
| 5 | **D-7**: confirm `__lit.*` reserved (read-only runtimes, adapters must not write, UIs must not surface) | The explicit guard (implemented chantier 1/7, §2.7) |
| 6 | **D-16**: confirm specs in English | Nothing in code; this ADR's language |
| 7 | **Slots (§4)**: Solar-side confirmation that it reads `__cam.slots.*` from `orion/state` (option A decided here; implementation deferred until confirmed) | Slot emission on the 2.0 wire |
| 8 | **#398**: review this branch's E2E proof and close the issue | Issue closure (not done here) |
| 9 | **#399**: Bastion clearance + the Atlas-side choice (longer-lived cert vs rotation without restart) + the ≥ 2-cycle impact measurement | Any fix for the ~6 min restarts |
| 10 | **Best-effort (§3)**: confirm the promotion trigger — publication failure becomes a decision failure only once Solar consumes `orion/state` AND the 1.1 mirror is retired | The §3 decision stands as recorded, but is not final until confirmed |

Additionally, the coordinated D-15 deployment window (§2.1) must be
scheduled with the native-server and Solar owners — this branch alone
deploys nothing.

## 8. Consequences

- **Positive**: the sink and the native reception speak the frozen
  wire; the vendored validator is the 1.2 reference; invalid capture
  nodes can no longer pass the authoring gate; #398 has an E2E proof
  at both Orion-owned seams; the 1.1 retirement has an owner (this
  ADR) and a date rule (M9).
- **Positive**: nothing in this branch changes the local decision
  path when the sink is disabled, the 1.1 mirror, or any live
  behaviour — the wire rename is the only behavioural change, and it
  is inert until the coordinated window (after window step 5,
  executed 2026-12-10, any non-`lsdp/2.0-tcp` reply is refused,
  which is the freeze's own rule; during the window the four values
  were accepted transitionally).
- **Negative / risk**: the vendored validator now deliberately drifts
  from upstream (§2.3) — the resync procedure must honour the
  divergence note or the 1.2 delta is silently lost.
- **Negative / risk**: `meet.peer` in the validator is prepared
  before D-10 is confirmed — the merge-blocker table (§7) is the only
  thing standing between this branch and a premature 1.2 claim.
- **Negative / risk**: #399 is untouched and remains the P0 most
  likely to hurt the live (§6).

## 9. Tests (this branch, local only — zero CI)

- `third_party/lumencast-go/lsml`: validator 1.2 incl. `instance` +
  `meet.peer`, legacy-version rejection, hash stability.
- `third_party/lsdpnative`: HELLO carries `lsdp/2.0-tcp`; the former
  transitional replies (`lsdp.v2`, draft2) are refused since window
  step 5 (executed 2026-12-10), other wire strings refused
  (`INCOMPATIBLE_HELLO`).
- `internal/lsdpv2`: sink behaviour unchanged (fake server now
  answers `lsdp/2.0-tcp`).
- `internal/compiler`: authoring gate incl. the four
  `GATE_ZAB_CAPTURE_INVALID` cases; emitter comment alignment.
- `internal/lsdp`: moved router unit tests (slot routing, roster,
  unknown slot fail-closed).
- `internal/api`: handler E2E (#398, three legs) + the pre-existing
  scene-intent suite.
- `cmd/orion`: wire-level E2E (#398) + the pre-existing suite.
- `internal/config`: `ORION_LSDP2_ADDRESS` read from env / empty
  disables the sink.
- `internal/api` readiness label: `/ready` reports `lsdp/2.0-tcp`
  (`native_reception_proof_test.go`).
- Ops: `ORION_LSDP2_ADDRESS` added to `.env.template` (§2.1).
