# Pinned Lumencast Go module for Orion

This directory contains the `lsml`, `protocol`, and `server` packages from
`Lumencast/lumencast-go` revision
`0c7cfc65c694ce4ab943eb4e7711fd226c671180`, copied unchanged from that
revision with its `go.mod`, `go.sum`, `LICENSE`, and `NOTICE`. Orion's `go.mod`
replaces only this exact module with this local path so its CI and Windows
sidecar build do not depend on a cross-organization private Git credential.

When the pinned module revision changes, replace these files from that revision
and run `go mod tidy` and the full Orion tests before updating the requirement.

## Orion-local divergence (2026-12-09, branch `Anaïs-Recherche-orion-lsdp2-gel`)

The vendored `lsml` package in this branch is NO LONGER byte-identical to
upstream revision `0c7cfc65…`: it carries Orion-local LSML 1.2 deltas for the
LSDP/2.0 freeze — `Version = "1.2"`, the nine 1.1 primitives
(incl. `instance`, which the old 1.0 validator wrongly rejected) plus
`meet.peer` admitted in `knownPrimitive` (D-10), 1.2 wording in
`validate.go`/`hash.go`, and a documented `-0` canonicalisation gap
vs freeze rule 5 (D-9, verified, not changed). The `lsdp/2.0-tcp` wire rename lives in `third_party/lsdpnative`
(D-15, same branch).

This divergence is DELIBERATE and TEMPORARY: the upstream
`Lumencast/lumencast-go` module has not published a 1.2 validator yet, and
Orion needs the 1.2 reference now. On the next resync from upstream, either
upstream has caught up (drop the local deltas) or the deltas must be
re-applied and this note updated. Do NOT resync by blind copy while this
note stands — the diff against upstream is the 1.2 delta, and losing it
silently reverts the validator to 1.0. The merge of this branch is blocked
until Mathias confirms D-6/D-7/D-10/D-16 and D-9 (see ADR 020).

## Orion-local divergence (2026-12-10, branch `Anaïs-Recherche-orion-399-drain`)

The vendored `server` package carries one more Orion-local addition:
connection tracking + `Server.CloseAll` (`server.go`, `ws_handler.go`) —
the drain half of a graceful shutdown for Orion #399. Without it, a
process restart cuts every live LSDP WebSocket with no Close frame
(observed EOF / 1006). `CloseAll` sends `StatusGoingAway` (1001) to
every live connection before `http.Server.Shutdown`. Same resync rule
as above: on the next resync from upstream, either upstream has an
equivalent drain (drop the local copy) or re-apply it and update this
note. Do NOT resync by blind copy while this note stands.
