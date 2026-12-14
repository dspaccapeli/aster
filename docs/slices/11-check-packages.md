# Slice 11: `aster check` on packages

**Status: done.** `aster check` used to read one file and ignore its imports, so a program that imported anything could
be built but not checked. Single-file `build` and `run` had the same problem.

## Design

`aster check` and `aster build` share one function per package, `checkPackage` in `internal/driver/check.go`. It
parses, type-checks and borrow-checks a package against the interfaces of its imports. `build` goes on to generate and
compile C; `check` stops there. So the two always agree on what is an error.

| Question | Answer |
| :--- | :--- |
| `aster check <dir>`? | Checks the package and everything it imports. |
| A single file with imports? | `check`, `build` and `run` resolve them. Other files in its directory are not read. |
| Does `check` use `.aster-cache`? | No. Interfaces stay in memory. The largest example takes about 6 ms. |
| Where are imports found for a single file? | `std` by walking up from the file; other packages next to the file's directory, as when building that directory. |

- A single file with imports has its cache in its own directory, so building it does not evict its whole package.
- If a name is missing from a single file but another file beside it declares it, the error suggests passing the directory.
- `check` accepts a package without `main`. Building one still fails, in the C linker.
- Errors, panics and debug info in packages with several files name the right file and line. They used to count lines
  from the start of the first file.
- A missing import is reported at the `import` that names it.

## Tests

`internal/driver/check_packages_test.go`: every file and package under `examples/` and `std/`; `check` and `build` give the
same errors for a bad import, a missing import and an import cycle; `check` writes no files.
