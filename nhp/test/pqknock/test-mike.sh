#!/bin/sh
# Opt-in only. Build a reviewed, pinned source tree outside the Go module.
set -eu
src=${1:?usage: sh test-mike.sh /path/to/mike_c [new-output-dir]}
out=${2:-}
case "$out" in
    ""|/*) ;;
    *) out="$PWD/$out" ;;
esac
rev=6057473e460165cc8721c05dc3fbbb73a009d147
if [ -n "$out" ] && { [ -e "$out" ] || [ -L "$out" ] || [ ! -d "$(dirname "$out")" ]; }; then
    echo "Choose a new output directory under an existing directory" >&2
    exit 1
fi
case "$(uname -s)" in
    Darwin|Linux) ;;
    *) echo "The UDP fixture requires macOS or Linux" >&2; exit 1 ;;
esac
export GIT_NO_REPLACE_OBJECTS=1
if [ "$(git -C "$src" rev-parse HEAD)" != "$rev" ]; then
    echo "Expected tensor-MIKE/mike_c at $rev" >&2
    exit 1
fi
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git -C "$src" archive "$rev" > "$tmp/mike.tar"
cd "$(dirname "$0")"
mkdir "$tmp/mike"
tar -xf "$tmp/mike.tar" -C "$tmp/mike"
cp testdata/adapter.c "$tmp/mike/"
cat >> "$tmp/mike/CMakeLists.txt" <<'END'

add_library(pqknock STATIC adapter.c)
target_link_libraries(pqknock PRIVATE mike_p566_77)
END
cmake -S "$tmp/mike" -B "$tmp/build" -DMIKE_PRIME_CHOICE=conservative \
    -DMIKE_BUILD_TYPE=ref -DCMAKE_BUILD_TYPE=Release
cmake --build "$tmp/build" -j 4 --target pqknock mike_test_scheme_p566_77
"$tmp/build/test/mike_test_scheme_p566_77" --iterations=2 > "$tmp/selftest.log" || {
    cat "$tmp/selftest.log" >&2
    exit 1
}
grep 'All MIKE tests passed' "$tmp/selftest.log"

# Include only the reference variant and system RNG. Never link the
# deterministic generator used by upstream known-answer tests.
mkdir "$tmp/lib"
(
    cd "$tmp/build"
    set -- libpqknock.a src/libmike_p566_77.a src/*/ref/p566_77/*.a src/common/generic/libmike_common_sys.a
    case "$(uname -s)" in
        Darwin) xcrun libtool -static -o ../lib/libpqknock.a "$@" ;;
        Linux)
            {
                echo 'create ../lib/libpqknock.a'
                printf 'addlib %s\n' "$@"
                echo save
                echo end
            } | ar -M ;;
    esac
)
export CGO_ENABLED=1
export LIBRARY_PATH="$tmp/lib${LIBRARY_PATH:+:$LIBRARY_PATH}"
go vet -tags=pqmike ./...
go test -run . -count=1 -race -tags=pqmike -v ./...
if [ "${PQKNOCK_BENCH:-}" = 1 ]; then
    go test -tags=pqmike -run '^$' -bench BenchmarkUDP -benchtime=256x -count=3 .
    go test -tags=pqmike -run '^$' -bench BenchmarkOpenLink -benchtime=32x -count=3 .
fi
if [ -n "$out" ]; then
    go build -tags=pqmike -o "$tmp/pqknock" ./cmd/pqknock
    mkdir -m 700 "$out"
    cp "$tmp/mike/LICENSE" "$tmp/mike/NOTICE" "$tmp/pqknock" "$out/"
fi
