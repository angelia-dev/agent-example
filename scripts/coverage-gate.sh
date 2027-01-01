#!/usr/bin/env bash
# Fails when the statement coverage of all internal/ packages together is below
# the threshold.
#
# Usage: scripts/coverage-gate.sh [coverprofile] [threshold-percent]
set -euo pipefail

profile="${1:-coverage.out}"
threshold="${2:-80}"

if [[ ! -s "$profile" ]]; then
	echo "coverage-gate: profile '$profile' is missing or empty" >&2
	exit 2
fi

# With -coverpkg a block appears once per test binary: keep each block once,
# with its highest count.
awk -v t="$threshold" '
	/^mode:/ || !/\/internal\// { next }
	{ n[$1] = $2; if ($3 + 0 > c[$1] + 0) c[$1] = $3 }
	END {
		for (k in n) { total += n[k]; if (c[k] + 0 > 0) hit += n[k] }
		if (total == 0) { print "coverage-gate: no statements in internal/: FAIL"; exit 1 }
		pct = 100 * hit / total
		ok = pct >= t + 0
		printf "coverage-gate: internal/ total %.1f%% (threshold %s%%): %s\n", pct, t, ok ? "PASS" : "FAIL"
		exit !ok
	}
' "$profile"
