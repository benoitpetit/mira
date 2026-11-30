#!/usr/bin/env bash
set -euo pipefail

VERSION="${1:-}"
if [[ ! "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "Usage: make bench-candidate VERSION=x.y.z" >&2
  exit 2
fi

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

EXPECTED_VERSION="$(sed -n 's/.*CurrentVersion[[:space:]]*=[[:space:]]*"\([0-9.]*\)".*/\1/p' internal/config/config.go | head -1)"
if [[ "$EXPECTED_VERSION" != "$VERSION" ]]; then
  echo "Core version is ${EXPECTED_VERSION:-unknown}; expected $VERSION" >&2
  exit 1
fi
if [[ -n "$(git status --porcelain)" ]]; then
  echo "Core worktree must be clean before generating a candidate benchmark" >&2
  exit 1
fi
if [[ -z "${MIRA_BENCH_MODEL_DIR:-}" || ! -d "$MIRA_BENCH_MODEL_DIR" ]]; then
  echo "Set MIRA_BENCH_MODEL_DIR to the directory containing the pinned model files" >&2
  exit 1
fi

REPORT="benchmarks/candidates/mira-benchmark-v${VERSION}-candidate.json"
if [[ -e "$REPORT" ]]; then
  echo "Candidate report already exists: $REPORT" >&2
  echo "Review or archive it before generating another report for this version." >&2
  exit 1
fi

mkdir -p "$(dirname "$REPORT")"
"${GO:-go}" run -tags fts5 ./cmd/mira-benchmark run \
  --track all \
  --config benchmarks/config.release.json \
  --output "$REPORT" \
  --warmups 2 \
  --repetitions 5
"${GO:-go}" run -tags fts5 ./cmd/mira-benchmark validate --report "$REPORT" --official

echo "Validated pre-release candidate report: $REPORT"
echo "No tag, GitHub release, or site publication was created."
