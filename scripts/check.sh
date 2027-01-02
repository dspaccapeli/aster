#!/usr/bin/env bash
set -euo pipefail

# Single parity check script for local use and CI.
cd "$(dirname "$0")/.."

fail=0

echo "==> gofmt"
unformatted="$(gofmt -l .)"
if [ -n "$unformatted" ]; then
    echo "error: the following Go files are not gofmt-formatted:" >&2
    echo "$unformatted" >&2
    fail=1
fi

echo "==> go vet"
go vet ./...

if command -v golangci-lint >/dev/null 2>&1; then
    echo "==> golangci-lint"
    golangci-lint run ./...
else
    echo "==> golangci-lint (skipped: not found on PATH)"
fi

echo "==> strict C11 syntax check"
cc_bin="${CC:-}"
if [ -z "$cc_bin" ]; then
    if [ -n "${DEVELOPER_DIR:-}" ] && [ -x "$DEVELOPER_DIR/usr/bin/clang" ]; then
        cc_bin="$DEVELOPER_DIR/usr/bin/clang"
    elif command -v clang >/dev/null 2>&1; then
        cc_bin="clang"
    elif command -v gcc >/dev/null 2>&1; then
        cc_bin="gcc"
    else
        cc_bin="cc"
    fi
fi

cc_flags=(-std=c11 -Wall -Wextra -Werror -fsyntax-only -Iruntime)
if [ -n "${DEVELOPER_DIR:-}" ] && [ -d "$DEVELOPER_DIR/SDKs/MacOSX.sdk" ]; then
    cc_flags=(-isysroot "$DEVELOPER_DIR/SDKs/MacOSX.sdk" "${cc_flags[@]}")
fi

"$cc_bin" "${cc_flags[@]}" runtime/core.c std/*/*.c

echo "==> Go file size cap (<900 LOC for non-test files under cmd/ and internal/)"
max_lines=900
while IFS= read -r -d '' file; do
    lines="$(wc -l < "$file" | tr -d '[:space:]')"
    if [ "$lines" -gt "$max_lines" ]; then
        echo "error: $file has $lines lines (limit: $max_lines)" >&2
        fail=1
    fi
done < <(find cmd internal -name '*.go' ! -name '*_test.go' -print0)

echo "==> repo hygiene"
tracked_cache="$(git ls-files | grep -E '(^|/)\.aster-cache(/|$)' || true)"
if [ -n "$tracked_cache" ]; then
    echo "error: .aster-cache paths must not be tracked in git:" >&2
    echo "$tracked_cache" >&2
    fail=1
fi

phase_tests="$(find . -path './.git' -prune -o -type f \( -name 'slice[0-9]_test.go' -o -name 'hardening_*_test.go' \) -print)"
if [ -n "$phase_tests" ]; then
    echo "error: phase-named test files are not allowed (use feature-named tests instead):" >&2
    echo "$phase_tests" >&2
    fail=1
fi

internal_imports="$(grep -n '"aster-lang/' tests/*.go || true)"
if [ -n "$internal_imports" ]; then
    echo "error: tests/ must run the aster program, not import its packages:" >&2
    echo "$internal_imports" >&2
    fail=1
fi

if [ "$fail" -ne 0 ]; then
    exit 1
fi

echo "==> all checks passed"
