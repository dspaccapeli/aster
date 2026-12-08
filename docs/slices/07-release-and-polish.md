# Slice 07: Release Mode, `tcc` Dev Backend & Polish

## Goal
Deliver the full two-tier compilation story (instant dev builds + fast native release binaries), `aster check`, clean source-snippet diagnostics, and compile-time/runtime benchmarks.

## Files Touched
- `cmd/aster/main.go` (`aster build [--release] [--cc=clang|tcc]`, `aster run`, `aster check`)
- `internal/driver/cc.go` (dev flags vs `--release` `-O2 -flto`, auto-detect `tcc` if requested)
- `internal/diag/diag.go` (multi-line source context with `^~~~` underlines)

## Scope
- **`aster check`:** Runs `lexer` → `parser` → `types` → `borrow` without invoking the C compiler (sub-50ms feedback loop).
- **Dev mode (default):** `clang -std=c11 -O0 -g -fwrapv -fno-strict-aliasing` (or `tcc` when selected on supported targets) + `#line` directives for source-level `lldb`/`gdb` debugging.
- **Release mode (`--release`):** `clang -std=c11 -O2 -flto -fwrapv -fno-strict-aliasing` so LLVM optimizes across package boundaries and devirtualizes hot witness-table calls.
- **Benchmarks:** A small multi-package synthetic benchmark measuring:
  1. Cold dev build time
  2. Incremental 1-line body edit rebuild time
  3. Release runtime speed vs. equivalent C / Go / Rust programs

## Exit Criteria
- `aster check`, `aster build`, `aster build --release`, and `aster run` all work cleanly.
- `#line` directives map crash/debugger frames back to `.aster` lines.
- All v0.1 tests pass in both dev and `--release` modes.
