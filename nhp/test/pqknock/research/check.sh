#!/bin/sh
set -eu
cd "$(dirname "$0")"
result=$(mktemp)
trap 'rm -f "$result"' EXIT
for model in knock flow; do
    proverif "$model.pv" > "$result"
    grep '^RESULT ' "$result"
    expected="true true false"
    if [ "$model" = flow ]; then
        expected="true true true true true true false false"
    fi
    actual=$(awk '/^RESULT / {printf "%s%s", sep, $NF; sep=" "}' "$result" | tr -d '.')
    if [ "$actual" != "$expected" ]; then
        echo "Unexpected results for $model.pv" >&2
        exit 1
    fi
done
