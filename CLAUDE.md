# Aster

Aster is a memory-safe systems language. The compiler is written in Go and emits C11.

## Read first

[docs/PRINCIPLES.md](docs/PRINCIPLES.md) holds the project's principles (P1–P7) and settled decisions (D1–D12). Check
every design, slice and review against it, and cite the IDs it touches. In short: builds as fast as Go (P1), memory
safety without lifetimes that still accepts ordinary programs (P2), no garbage collector (P3), errors as values and
panics that abort (P4), no special cases (P5). If a proposal breaks one, say so plainly and ask before going ahead. When
the user settles something new, add it to the decisions table.

## Working

- Pipeline: lexer → parser → types → borrow → codegen (C11) → clang. Plans for each step are in `docs/slices/`, and the
  language is in `SPEC.md`; `ROADMAP.md` lists what's next.
- Build the compiler: `go build -o <dir>/aster ./cmd/aster`. Run it from the repository root, which is how it finds `std/`.
- Tests: `go test ./...`; with sanitizers: `CC=/usr/bin/clang ASTER_TEST_SANITIZERS=1 go test ./internal/driver`.
- Every slice ends with both passing (P7).
