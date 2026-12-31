#!/usr/bin/env bash
#
# Smoke test for the zigcc / zigc++ wrappers in the build image.
# It cross-compiles a small cgo program for every target the image supports and checks the output:
#
#   - the binary is built for the expected OS and architecture
#   - ELF binaries are stripped when Go passes -s (see the -Wl,--strip-all workaround in zigcc)
#   - Linux binaries don't need a newer glibc than the zigcc baseline
#   - ELF binaries don't export their C symbols in the dynamic symbol table (see the --export-dynamic-symbol workaround in zigcc)
#
# Run it inside the build image: `bash build-tools/build-image/zigcc-smoke-test.sh`.
set -euo pipefail

# The cgo program lives in testdata, so `make test` doesn't pick up its go.mod.
src=$(cd "$(dirname "${BASH_SOURCE[0]}")/testdata/zigcc-smoke" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failed=0

fail() {
  echo "FAIL $1: $2" >&2
  failed=1
}

# check GOOS GOARCH file-pattern [max-glibc]
check() {
  local goos=$1 goarch=$2 pattern=$3 max_glibc=${4:-}
  local target="$goos/$goarch" out="$work/bin-$goos-$goarch"

  if ! CGO_ENABLED=1 GOOS=$goos GOARCH=$goarch go build -C "$src" -ldflags "-s -w" -o "$out" .; then
    fail "$target" "build failed"
    return
  fi

  local desc
  desc=$(file -b "$out")
  echo "$target: $desc"

  grep -q "$pattern" <<<"$desc" || fail "$target" "expected '$pattern' in file output"

  # PE binaries have no ELF symbol table, so `file` doesn't report them as stripped.
  if [ "$goos" != windows ]; then
    grep -q ', stripped' <<<"$desc" || fail "$target" "binary is not stripped"

    # If Go falls back to -rdynamic, the C function from main.go is listed as a defined dynamic symbol.
    # The name is the last column, and readelf adds a column before it on ppc64le.
    local dynsyms
    dynsyms=$(readelf --dyn-syms -W "$out")
    if awk '$NF == "hi" && !/ UND / { found = 1 } END { exit !found }' <<<"$dynsyms"; then
      fail "$target" "C symbols are exported in the dynamic symbol table"
    fi
  fi

  if [ -n "$max_glibc" ]; then
    local max
    max=$(readelf --dyn-syms -W "$out" | grep -o 'GLIBC_[0-9.]*' | sort -uV | tail -1)
    if [ "$(printf '%s\n' "GLIBC_$max_glibc" "$max" | sort -V | tail -1)" != "GLIBC_$max_glibc" ]; then
      fail "$target" "needs $max, newer than GLIBC_$max_glibc"
    fi
  fi
}

check linux   amd64   'x86-64'  2.17
check linux   arm64   'aarch64' 2.17
check linux   ppc64le 'PowerPC' 2.19
check linux   s390x   'S/390'   2.17
check freebsd amd64   'FreeBSD'
check windows amd64   'PE32+'

if [ "$failed" -ne 0 ]; then
  echo "zigcc smoke test failed" >&2
  exit 1
fi
echo "zigcc smoke test passed"
