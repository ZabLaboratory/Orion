#!/usr/bin/env bash
# Version gate (PRD-P0-3): the displayed Orion version must match VERSION.
#
# Checks, all fail-closed:
#   1. VERSION contains a single semver x.y.z (nothing else).
#   2. README.md states that version (header `Version : x.y.z` and the
#      Version table row).
#   3. CHANGELOG.md has a `## [x.y.z]` section (release.yml extracts it as
#      the GitHub Release body; a missing section ships empty notes, which
#      is exactly what happened to v2.0.3).
#   4. No stale "dérive de version" note remains in the docs.
#   5. When run inside a git checkout with tags present, tag `vx.y.z`
#      must exist. A checkout with zero tags cannot prove anything, so the
#      check is skipped with a warning there — CI avoids that blind spot by
#      checking out with `fetch-tags: true` (see .github/workflows/ci.yml).
#
# Usage: bash scripts/check-version.sh  (from the repo root)
# Also covered by version_test.go, which runs in `go test ./...` (CI
# build-test job). Keep both in sync.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

fail=0
say() { printf '%s\n' "$*"; }
err() { printf 'version-gate: FAIL: %s\n' "$*" >&2; fail=1; }

VERSION="$(tr -d '[:space:]' < VERSION)"
if ! [[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  err "VERSION is not a bare semver: '$(cat VERSION)'"
  exit 1
fi
say "version-gate: VERSION=$VERSION"

grep -qF "**Version : $VERSION**" README.md \
  || err "README.md header does not state Version : $VERSION"
grep -qF "| Orion | **$VERSION**" README.md \
  || err "README.md Version table does not list $VERSION"

grep -qF "## [$VERSION]" CHANGELOG.md \
  || err "CHANGELOG.md has no '## [$VERSION]' section (release would ship empty notes)"

if grep -rn "dérive de version" README.md docs/README.md ARCHITECTURE.md \
    docs/architecture/overview.md CLAUDE.md WORK-ITEMS.md docs/WORK-ITEMS.md 2>/dev/null | grep -q .; then
  err "stale 'dérive de version' note still present in docs"
fi

if git rev-parse --git-dir >/dev/null 2>&1; then
  if git tag --list | grep -qx "v$VERSION"; then
    say "version-gate: tag v$VERSION exists"
  elif [ "$(git tag --list | wc -l)" -eq 0 ]; then
    say "version-gate: WARN: no tags in this checkout, tag check skipped"
  else
    err "tag v$VERSION does not exist in this checkout"
  fi
else
  say "version-gate: WARN: not a git checkout, tag check skipped"
fi

if [ "$fail" -ne 0 ]; then
  say "version-gate: FAILED" >&2
  exit 1
fi
say "version-gate: OK ($VERSION)"
