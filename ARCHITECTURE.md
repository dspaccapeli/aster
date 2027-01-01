# Architecture

This document describes the `aster-lang` compiler pipeline, package boundaries, key invariants, and local verification workflow.

## Compiler Pipeline

Aster compiles source packages to portable C11 and invokes the host C compiler (`clang` or `gcc`) to produce native binaries:

```
.aster source
    │
    ▼
internal/lexer    Tokenizes UTF-8 source into spans and tokens
    │
    ▼
internal/parser   Recursive-descent parser producing an arena-allocated AST (internal/ast)
    │
    ▼
internal/types    Name resolution, type inference, trait/generic checking, Sendable/structural checks
    │
    ▼
internal/borrow   Ownership, move/copy tracking, call-site exclusivity, holds, and deterministic DropPlan
    │
    ▼
internal/codegen  Emits C11 headers/sources (per-package + synthesized trait/closure/generic glue)
    │
    ▼
cc (clang / gcc)  Compiles emitted C11 + runtime/core.c + std/*/*.c and links the final binary
```

Diagnostics from every front-end stage accumulate in `internal/diag.Bag` with byte-offset `diag.Span` locations and a `diag.Code`. The driver passes them on as `diag.Message`, which has files, lines and columns, for text and for `--json` ([docs/JSON.md](docs/JSON.md)).

## Package Boundaries

| Package | Responsibility |
| :--- | :--- |
| `cmd/aster` | CLI entry point (`init`, `build`, `run`, `check`, `test`, `fmt`, `clean`, `fetch`, `vendor`, `list`, `query`, `doc`, `lsp`, `env`) and embedded project templates. |
| `internal/version` | Single source of truth for the toolchain semantic version (`version.Number`). |
| `internal/lexer`, `internal/ast`, `internal/parser`, `internal/diag` | Front-end syntax representation, lexing, parsing, and structured diagnostics. |
| `internal/types` | Type system, type checker, trait/generic instantiation, structural/Sendable analysis, `@linear` types and `let` unpacking (`linear.go`), the `core.Decode` methods that it writes as Aster code (`decode.go`), and cross-package interface bridging (`iface_bridge.go`). |
| `internal/borrow` | Move semantics, call-site exclusivity (`exclusivity.go`), active borrow/view holds (`holds.go`), temporary lifetimes (`temps.go`), values that must be used up (`linear.go`), and deterministic `DropPlan` generation (`drop.go`, `ownership.go`, `ownership_expr.go`). |
| `internal/codegen` | C11 code emission (`emitter.go`, `expr.go`, `stmt.go`, `types.go`, `closure.go`, `generic_ops.go`, `synth.go`, `witness.go`, `descriptor.go`, `pertype.go`, `package.go`, `ccall.go`, `mangle.go`). Consumes `types.CheckedFile` and `borrow.DropPlan` without mutating type-checker state. |
| `internal/driver` | End-to-end build orchestration, incremental caching, C compiler/linker invocation (`cc.go`, `link.go`), C header/library integration (`cheader.go`, `clib.go`, `pcfile.go`), embedded `std/`/`runtime/` extraction (`embedded.go`), `aster check ./...` (`check_all.go`), the packages of a directory with their syntax trees and checker results for `aster query` (`workspace.go`), the packages and dependencies of a project for `aster list`, from imports and syntax alone (`list.go`), what `[allow]` restricts (`capability_audit.go`), the interface of one package for `aster doc` (`interface.go`), and `aster test` runner (`test.go`, `property.go`, `testreport.go`). |
| `internal/pkg` | Project manifest (`aster.pkg`), lockfile (`aster.lock`), dependency graph resolution (`graph.go`), package fetching/vendoring (`fetch.go`), and package interface serialization (`iface.go`). |
| `internal/asterfmt` | Canonical, comment-preserving source formatter (`aster fmt` and LSP `textDocument/formatting`). |
| `internal/semantic` | What a name in the source refers to and where a declaration is used (`resolve.go`, `scope.go`), and how declarations read (`format.go`). Shared by `internal/lsp` and `internal/query`, and knows neither's output. |
| `internal/query` | The answers of `aster query`: full names of declarations (`query.go`, `symbols.go`) and the calls that lead to restricted capabilities (`capabilities.go`). `cmd/aster/query.go` prints them. Also the text of `aster doc`, which is made from a package's interface alone (`doc.go`). |
| `internal/lsp` | Language Server Protocol implementation (`server.go`, `protocol.go`, `transport.go`, `hover.go`, `definition.go`, `completion.go`, `signature.go`, `symbols.go`) layered on `internal/driver` analysis and `internal/semantic`. |
| `internal/trace` | Runtime panic stack-trace symbolizer invoked by compiled binaries via the hidden `aster trace` subcommand. |

## Semantic Queries

The language server and `aster query` ask the same thing of the same code, `semantic.Resolver`: which declaration a place in a checked package refers to. "Go to definition" is one such question, and references are the places with the declaration's name for which the answer is that declaration. A change to name resolution belongs there, and `internal/lsp/query_agreement_test.go` checks that both sides agree on every name in `std/`.

- **Reused from the language server**: the resolver itself, the lookup of local bindings, the formatting of signatures, and what the checker already records in `types.CheckedFile` (`MethodCalls`, `PkgFnCalls`, `NamedCallables`, `DeclSigs` and so on). The query code has no resolver of its own, and `CheckedFile` got no new fields for it.
- **Missing for references across packages**: the language server analyzes one package at a time and knows only the interfaces of the others. `driver.Workspace` keeps every package of a directory checked, and `Resolver.References` takes a declaration by its place, so it may be in another package. Some names in the source led nowhere before: patterns in `match`, bounds, the headers of `impl`, and the fields, variants and trait methods of other packages.
- **Cost**: only `aster query` loads a workspace, each time from the source and without an index on disk, which takes about 0.1 s for all of `std/`. Builds and `aster check` do nothing for it.

`aster doc` asks less, so it needs no workspace: only the `.iface` of one package. Those of `std/` and locked dependencies are kept in `iface/` in the machine-wide cache, under a key of their sources, their imports and the size and time of the compiler's file. The build cache has them too, but only for packages that were built, and finding one there takes the hash of the compiler. The project's own packages are checked each time.

## Self-hosting

`selfhost/` is an Aster project for the parts of a compiler written in Aster. It is not part of the `aster` binary yet.

- `embedded` holds the files that a program carries, where the Go compiler uses `go:embed` (`embed.go`). They are C arrays in `embedded/files.c`, which is not in git: `gen_embedded` writes it from `std/`, `runtime/` and `cmd/aster/templates/`.
- `tree` reads such files, hashes them and stores them in the cache. `internal/driver/embedded.go` does the same, and both have to leave out the same files and get the same hash, so a change to one needs the same change in the other.
- `unpack` is a small program that carries `std/` and `runtime/` and unpacks them, until there is a compiler to do it.

`selfhost/build.sh <package> <output>` builds one of its programs with the compiler in `$ASTER` (default: `aster`). It writes `files.c` anew each time, and builds with the `std/` and `runtime/` of the checkout, which are also those that the program carries. `cmd/aster/selfhost_test.go` checks this.

## Key Invariants

- **Single version source**: `internal/version/version.go` (`version.Number`) is the only place the toolchain version is defined. CLI output, cache keys, and release metadata derive from it.
- **Centralized type traversal**: Recursive operations over `*types.Type` must go through the shared walkers in `internal/types/walk.go` (`walkType`, `anyType`, `forEachMember`, and the exported `EachPart` and `Reaches`) and `mapType` in `types.go` rather than ad-hoc `switch t.Kind` loops, so new `TypeKind` variants are handled uniformly.
- **Semantic predicates on `types.Type`**: Use `t.CopyOnUse()` (whether reading a value leaves the source place intact, i.e., `@copy` types and shared `str`) and `t.NonEscaping()` (types that are stack-bound views such as `Slice<T>` and lent callables) instead of duplicating kind checks across `types`, `borrow`, and `codegen`.
- **No mutable side-channel maps or `KindInvalid` sentinels**: Pass analysis results explicitly through `types.CheckedFile` and `borrow.DropPlan`. Do not stash ad-hoc mutable state in global maps, and use the canonical `types.Invalid` singleton rather than inventing synthetic invalid-kind sentinels.
- **Strict C11 runtime and stdlib**: `runtime/core.c`, all `std/*/*.c` files and `selfhost/embedded/embedded.c` must compile cleanly under `-std=c11 -Wall -Wextra -Werror -fsyntax-only -Iruntime` with both `clang` and `gcc`.
- **File size discipline**: Every non-test `.go` file under `cmd/` and `internal/` must stay under 900 lines. Split large files along cohesive boundaries (e.g., `ownership.go` / `ownership_expr.go`).
- **Feature-named tests**: Tests in `tests/` and package directories must be named after the feature or invariant they verify. Phase-named test files (`slice[0-9]_test.go`, `hardening_*_test.go`) are prohibited.
- **No committed build caches**: `.aster-cache/` directories must never be tracked in git.

## Local Checks

Run the parity check script before pushing:

```sh
./scripts/check.sh
```

`scripts/check.sh` runs `gofmt`, `go vet`, `golangci-lint` (when installed on `PATH`), strict C11 syntax checks on `runtime/core.c`, `std/*/*.c` and `selfhost/embedded/embedded.c`, the 900-line non-test Go file cap, and repo hygiene checks (no tracked `.aster-cache/` paths and no phase-named test files). CI runs the same script in the `lint` job alongside `golangci-lint`.

### Opt-in Pre-commit Hook

To run `scripts/check.sh` automatically on every commit, enable the tracked hooks directory:

```sh
git config core.hooksPath .githooks
```
