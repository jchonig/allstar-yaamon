#!/bin/sh
# Merge raw Go coverage data and report it.
# Usage: scripts/coverage-report.sh DIR[,DIR...] [MIN_PERCENT]
# Called by: make coverage, make coverage-all (inside the Go builder image)
#
# Writes coverage.out and coverage.html, prints per-package and total
# coverage, and exits 1 when the total is below MIN_PERCENT.

set -e

dirs=$1
min=${2:-0}

if [ -z "$dirs" ]; then
    echo "usage: $0 DIR[,DIR...] [MIN_PERCENT]" >&2
    exit 2
fi

go tool covdata percent -i="$dirs"
echo
go tool covdata textfmt -i="$dirs" -o coverage.out
go tool cover -html=coverage.out -o coverage.html

total=$(go tool cover -func=coverage.out | awk '/^total:/ { sub("%", "", $NF); print $NF }')
echo "Total coverage: ${total}% (minimum ${min}%)"
echo "Coverage report: coverage.html"

if awk -v t="$total" -v m="$min" 'BEGIN { exit !(t < m) }'; then
    echo "ERROR: coverage ${total}% is below the minimum ${min}%" >&2
    exit 1
fi
