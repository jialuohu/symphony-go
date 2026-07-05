#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT

expected="$repo_root/schemas/codex-app-server"
generated="$tmpdir/generated"
expected_canonical="$tmpdir/expected-canonical"
generated_canonical="$tmpdir/generated-canonical"

command -v jq >/dev/null || {
  echo "jq is required for canonical JSON schema comparison." >&2
  exit 1
}

codex app-server generate-json-schema --out "$generated"

(cd "$expected" && find . -type f | sort) >"$tmpdir/expected-files.txt"
(cd "$generated" && find . -type f | sort) >"$tmpdir/generated-files.txt"

if ! diff -u "$tmpdir/expected-files.txt" "$tmpdir/generated-files.txt"; then
  echo "Codex app-server schema file list drift detected." >&2
  exit 1
fi

while IFS= read -r rel; do
  mkdir -p "$expected_canonical/$(dirname "$rel")" "$generated_canonical/$(dirname "$rel")"
  jq -S . "$expected/$rel" >"$expected_canonical/$rel"
  jq -S . "$generated/$rel" >"$generated_canonical/$rel"
done <"$tmpdir/expected-files.txt"

if ! diff -ru "$expected_canonical" "$generated_canonical"; then
  echo "Codex app-server schema drift detected." >&2
  echo "Regenerate schemas intentionally and review internal/codex compatibility." >&2
  exit 1
fi
