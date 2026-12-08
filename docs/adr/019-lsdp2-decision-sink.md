# ADR 019 — Scene decisions published to the LSDP/2.0 server (Orion decides)

- **Status**: accepted
- **Date**: 2026-12-08
- **Decided**: 2026-12-08
- **Deciders**: @ClodoCapeo
- **Author**: Anaïs
- **Supersedes**: —
- **Superseded by**: —

---

## 1. Context

LSDP/2.0 is frozen (2026-12-08): one protocol, binary TCP/TLS execution
wire, WebSocket as a binding, LSML 1.2, signed bundles. The chain of
responsibility is: **Orion decides, the LSDP server holds the state,
Solar hosts, Vision renders**.

Orion already decides scene selections for the `program` and `preview`
lanes (`internal/api/scene_control.go`, schema `orion.scene-control.v1`)
and already speaks the LSDP/2.0 native TCP wire
(`third_party/lsdpnative`, `LSDP-TCP/2.0-draft2`) for the shared native
resource (`orion/state`, `ORION_LSDP_NATIVE_ADDRESS`). What was missing:
the decision itself was never published to the LSDP/2.0 server as a
mutation — the server could not be the single authority of state for
Solar/Vision, and no end-to-end proof (Orion decides → server →
Solar → Vision) could be produced.

## 2. Decision

When `SceneControl.selectScene` accepts a selection (scene intent
already accepted by the host API, observation `active` recorded), it
also publishes the decision to the LSDP/2.0 server through a new
package, `internal/lsdpv2`:

- One `lsdp.apply/1` mutation on target `orion/state`, operation
  `replace` (or `add` when the lane has no desired selection yet) on
  `/scene_control/defaults/desired/<lane>`, value
  `{scene_id, scene_version, stream_id}`.
- `beforeHash` is read from the server first (`get` on `orion/state`),
  so the mutation is always chained on the server's current state.
  A `BASE_MISMATCH` (state moved between `get` and `apply`) is
  retried exactly once with a fresh hash.
- The activation id (`native.NewID`, 32 hex) is the stable
  idempotency key: a retry never re-applies an accepted decision.
- The sink is best-effort: the local decision stands even if the
  LSDP/2.0 server is unreachable; every failure is logged, never
  retried in place, and a refused mutation is never applied by the
  server. The sink is disabled entirely when `ORION_LSDP2_ADDRESS`
  is empty.

Configuration: `ORION_LSDP2_ADDRESS` (host:port of the Rust `lsdpd`),
loaded as `config.LSDP2Address`. Loopback may be cleartext; any other
address requires TLS (enforced by the native client). This address is
deliberately separate from `ORION_LSDP_NATIVE_ADDRESS` (the LSDP/1.1
shared native resource): the two wires are not mixed, and the 2.0
server is the only authority the new sink talks to.

## 3. Consequences

- **Positive**: the LSDP/2.0 server becomes the single authority of
  state for scene decisions; Solar/Vision can subscribe to
  `orion/state` and observe every decision with its application `seq`,
  receipts and replay — the end-to-end proof becomes possible.
- **Positive**: no change to the local decision path when the sink is
  disabled; no change to the LSDP/1.1 mirror (ADR 007 §C.3b), which
  keeps running untouched.
- **Negative / risk**: two decision emitters exist while the 1.1
  mirror lives (dual emission). The 2.0 sink never writes the 1.1
  resource and never reads it; the day the 1.1 mirror is retired,
  only this sink remains. The retirement itself needs its own ADR.
- **Negative / risk**: publication is best-effort, so a decision can
  exist locally without existing on the LSDP server. The proof
  harness (not Orion) must assert that a decision reached the server;
  Orion only logs the failure. A future gate may promote publication
  failures to decision failures — explicitly out of scope here.

## 4. Alternatives considered

- **Publish before the local decision**: rejected — the local
  scene-intent call is the authority for admission; publishing first
  would let a refused local decision leak onto the wire.
- **Reuse the LSDP/1.1 mirror**: rejected — the 1.1 wire is a
  different protocol generation with its own sequencing; mixing the
  two wires in one emitter recreates the divergence LSDP/2.0 was
  frozen to end.
- **Make publication blocking/fatal**: rejected for this step — the
  live must not fail because the proof server is down. Revisit when
  the 2.0 server is the production authority.

## 5. Tests

`internal/lsdpv2/sink_test.go` drives the sink against a fake
LSDP/2.0 TCP server (HELLO + BEGIN/DATA/COMMIT + ACK/ERROR): add vs
replace by lane presence, one retry on `BASE_MISMATCH`, refusal
surfaced (`AUTH_DENIED`) with redial on the next decision, disabled
sink as a no-op. The full-chain proof (Orion → lsdpd → Solar →
Vision) lives outside this repo, in the LSDP/2.0 proof harness.
