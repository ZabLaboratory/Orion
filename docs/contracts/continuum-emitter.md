# Orion → Continuum decision emitter

Status: implemented on `Anaïs-Recherche-orion-continuum-emitter`,
inert by default, no merge without explicit Go.

Frontier (trinité Pulsar, `docs/trinity/continuum-orion-contract.md`
in the Pulsar repo, enforced by `continuum_writer`): **Orion
decides, Continuum journals and replays, the engine states
execution.** Orion therefore only emits `intent` / `abort` /
`marker` as emitter `orion` — never `take`, `mutation` or output
facts. Continuum never duplicates the decision; it records it.

## Wiring

- Package `internal/continuum` (mirrors the LSDP/2.0 decision sink,
  `internal/lsdpv2`): one serialised JSON-lines connection to the
  `continuum_writer` Unix socket, ack per event, one reconnect
  retry, 250 ms deadline so journaling never blocks a take.
- Hook: `SceneControl.selectScene` (`internal/api/scene_control.go`)
  — the place Orion decisions are born (desired selection per lane
  from `orion/state`, catalog-resolved, then executed through the
  scene-intent path). The `intent` is emitted **before** execution
  is requested, so journal causal order is intent < engine take and
  the writer correlates them (`correlated=writer`). If execution
  then fails or is superseded, an `abort` with the same
  `intent_id` follows. A superseded (cancelled) decision is still
  journaled, then aborted.
- `intent_id` = the activation id (`native.NewID`), unique per
  decision. `output_id`: `program` → `PGM`, `preview` → `PVW`
  (the identity the engine plugin reports). `source_id` = scene id;
  payload carries `action`, `lane`, `scene_version`, `stream_id`.
  `media_time_ns: -1` — Orion does not own the engine frame clock,
  the writer estimates media time.
- Best-effort: a down writer is logged (`continuum intent emit
  failed`), the local decision stands, exactly like the LSDP/2.0
  sink. Stats (acked/failed/last latency) via `Emitter.Stats()`.

## Configuration (inert by default)

| Env | Meaning |
|---|---|
| `ORION_CONTINUUM_SOCKET` | `continuum_writer` Unix socket path. Empty = emitter disabled, behaviour unchanged. |
| `ORION_CONTINUUM_TOKEN` | Optional shared writer token (`CONTINUUM_WRITER_TOKEN` writer-side). Sent per event, never journaled. |

## Limits (honest)

- **Source identity**: writer correlation matches intent↔take on
  `source_id`/`output_id`. Orion emits the scene id; the Pulsar
  engine plugin reports the program scene *name*. Correlation only
  lands when both are the same string (name the Pulsar scene with
  the scene id today; durable `SourceRef` identity is the Concordia
  step). Otherwise the intent expires in the writer (30 s default)
  as a journaled `abort reason=intent_expired` — visible, not silent.
- **Decision surface covered**: `SceneControl` selections
  (program/preview). Direct `POST /api/v1/host/scene-intent` calls
  that bypass SceneControl are execution admissions, not journaled
  here (journaling them too would double-count SceneControl's own
  internal call). Lane-commit / program-release / operator paths
  are not journaled yet.
- **Windows**: Unix socket only, like the writer and the engine
  plugin; named pipe is the documented port.
- **Ack-lost retry**: if the writer journaled but the ack was lost,
  the reconnect retry re-sends the same `intent_id` and the writer
  rejects the duplicate — counted as failed, journal stays correct.

## Proof (VM, 2026-12-11)

Real `continuum_writer` + real Orion `selectScene` sequence
(preview scene-a, take scene-b, take scene-a): 3 intents journaled
seq 0-2, engine takes (harness client, engine plugin already
proven by Continuum `show_e2e`) correlated by the writer to the
program intents, `continuum_tool verify` clean (count=5,
torn_tail=0), replay of the journaled sequence on a fresh
SceneControl reproduces the same decisions and final on-air scene,
second journal verified. Writer ack latency p50 0.072 ms /
p95 0.213 ms over 100 events (fsync per append); emitter overhead
48.6 µs/op (benchmark, fake writer).

Reproduce: build Continuum from the Pulsar trinité branch, start
`continuum_writer --journal J --socket S`, then

```bash
ORION_CONTINUUM_PROOF_SOCKET=S go test ./internal/api/ \
  -run TestSceneControlContinuumIntentSequence -count=1 -v
continuum_tool verify J && continuum_tool replay J
ORION_CONTINUUM_PROOF_SOCKET=S2 ORION_CONTINUUM_PROOF_JOURNAL=J \
  go test ./internal/api/ -run TestSceneControlContinuumReplay -count=1 -v
```
