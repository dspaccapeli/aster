# Slice 05: Acyclic Packages & Incremental Separate Compilation

## Goal
Support multi-file, multi-package projects with Go-style separate compilation: acyclic import DAG, `pub` visibility, `.iface` summaries, `.h` headers, and per-package `.o` caching so editing a function body never re-typechecks or recompiles dependents.

## Target Project Layout (Test Fixture)
```text
project/
├── math/
│   └── math.aster      # pub struct Vec2, pub fn dot, pub fn max<T: Ord>
└── app/
    └── main.aster      # import "math"; calls math.dot and math.max
```

## Negative Tests (Must Fail to Compile)
- Cyclic imports (`pkg_a` imports `pkg_b` which imports `pkg_a`).
- Accessing a private (non-`pub`) function, struct, or field from another package.
- Implementing a trait for a type defined in a *different* package (violates package-local coherence).

## Files Touched
- `internal/pkg/graph.go` (package directory discovery, import scanning, cycle detection, topological sort)
- `internal/pkg/iface.go` (serialize/deserialize `pkg.iface` containing `pub` signatures, layouts, and trait impls—no function bodies)
- `internal/types/checker.go` (load imported symbols from `.iface`, enforce `pub` visibility and coherence)
- `internal/codegen/c11.go` (emit `pkg.h` + `pkg.c` separately per package)
- `internal/driver/driver.go`, `internal/driver/cc.go` (content-hash cache for `.iface` and `.o`, link all `.o` files into final binary)

## Scope by Stage
- **`driver`**: Build cache under `.aster-cache/<pkg>/` storing `pkg.iface`, `pkg.h`, `pkg.c`, `pkg.o`, and input hashes.
- **Incremental rule:**
  - If a package's `.aster` source hash is unchanged and imported `.iface` hashes are unchanged → skip completely.
  - If a package's function body changes, recompile `pkg.c` → `pkg.o`; if the newly emitted `pkg.iface` hash is **identical** to the previous `pkg.iface`, downstream packages are **not** re-typechecked or recompiled—only re-linked!

## Exit Criteria
- Multi-package program compiles and runs end-to-end.
- Automated incremental-build test verifies: editing a function body in `math/math.aster` recompiles `math.o` and re-links, while `app.o` is **not** recompiled.
- Cyclic import, visibility violation, and orphan-impl tests fail with clear diagnostics.
