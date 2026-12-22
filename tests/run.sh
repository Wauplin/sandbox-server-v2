#!/bin/bash
# Run every test file at once, one Job each.
cd "$(dirname "$0")"; D=$(mktemp -d); for t in ${@:-test_*.py}; do (timeout 170 python3 "$t" >"$D/$t" 2>&1; echo "exit $?" >>"$D/$t") & done; wait
for f in "$D"/*; do echo "=== $(basename "$f")"; cat "$f"; done; ! grep -L '^exit 0' "$D"/* | grep .
