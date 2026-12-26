#!/bin/sh
# Runs span-roundtrip over both suites of the pin, several batches at a time,
# and passes only if the cases that fail are exactly known-mismatches.txt.
# Run from the repository root, after `harness fetch`, with an absolute
# directory holding span-dumper and span-roundtrip.
set -eu

[ "$#" -eq 1 ] || { echo "usage: sh tools/span-dumper/audit.sh /absolute/scratch-directory" >&2; exit 2; }
bin=$1
tools=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
logs=$(mktemp -d)
trap 'rm -rf "$logs"' EXIT

# Baseline counts at the pin.
compiler=6147
conformance=6008
for suite in compiler conformance; do
    case "$suite" in
        compiler) count=$compiler ;;
        conformance) count=$conformance ;;
    esac
    offset=0
    while [ "$offset" -lt "$count" ]; do
        echo "$suite $offset"
        offset=$((offset + 100))
    done
done |
    # A batch with a mismatch exits 1; the totals below decide the result.
    BIN="$bin" LOGS="$logs" GOMAXPROCS=1 xargs -n 2 -P 4 sh -c '
        "$BIN/span-roundtrip" -dumper "$BIN/span-dumper" -suite "$0" -offset "$1" -limit 100 >"$LOGS/$0-$1.log" 2>&1 || :'

totals=$(sed -n 's/.* checked=\([0-9]*\) matched=\([0-9]*\) mismatched=\([0-9]*\) skipped=\([0-9]*\)$/\1 \2 \3 \4/p' "$logs"/*.log |
    awk '{c += $1; m += $2; x += $3; s += $4} END {print "checked=" c, "matched=" m, "mismatched=" x, "skipped=" s}')
cat "$logs"/*.log | grep -E '^(MISMATCH|SKIP) ' || :
sed -n 's/^spans compared=\([0-9]*\) ambiguous=\([0-9]*\) unanchored=\([0-9]*\)$/\1 \2 \3/p' "$logs"/*.log |
    awk '{c += $1; a += $2; u += $3} END {print "spans compared=" c, "ambiguous=" a, "unanchored=" u}'
echo "$totals"
sed -n 's/^MISMATCH \([^:]*\):.*/\1/p' "$logs"/*.log | sort >"$logs/mismatches"
diff -u "$tools/known-mismatches.txt" "$logs/mismatches"
expected="checked=$((compiler + conformance)) matched=$((compiler + conformance - 7)) mismatched=6 skipped=1"
if [ "$totals" != "$expected" ]; then
    echo "audit: expected $expected" >&2
    # A batch that never finished has no totals; show why.
    grep -L ' checked=' "$logs"/*.log | head -n 3 | xargs -r tail -n 5 >&2
    exit 1
fi
