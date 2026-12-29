#!/usr/bin/env bash
# Mutation spot-check (TDD rule 13): apply one textual mutation, run the tests, report which
# tests caught it, and always restore the file from a copy (works for untracked files too).
#
#   scripts/mutate.sh <file> <old-text> <new-text> [label]
#
# Non-compiling mutants are reported as INVALID, not as "not caught".
set -uo pipefail
export PATH=/usr/local/go/bin:$PATH
file=$1 old=$2 new=$3 label=${4:-mutation}
bak=$(mktemp)
cp "$file" "$bak"
trap 'cp "$bak" "$file"; rm -f "$bak"' EXIT

python3 - "$file" "$old" "$new" <<'PY' || { echo "$label => pattern must occur exactly once"; exit 2; }
import sys
p, o, n = sys.argv[1:4]
s = open(p).read()
if s.count(o) != 1:
    sys.exit(1)
open(p, "w").write(s.replace(o, n))
PY

if ! go vet ./... >/dev/null 2>&1; then
  echo "$label => INVALID (does not compile)"; exit 3
fi
caught=$(go test -count=1 -timeout 20m ./... 2>&1 | grep -E '^--- FAIL' | sed 's/--- FAIL: //;s/ (.*//' | tr '\n' ' ')
if [ -z "$caught" ]; then
  echo "$label => NOT CAUGHT (missing test)"; exit 1
fi
echo "$label => caught by: $caught"
