# Slice 11 (investigation): `aster check` on packages

**Status: investigation, not started.** Nothing has been changed. The goal is to decide how `aster check` should
handle programs that import packages.

## Symptom

```
$ aster check examples/pipeline/main.aster
examples/pipeline/main.aster:17:9: error: undefined identifier "io"

$ aster check examples/pipeline
error: read examples/pipeline: is a directory

$ aster build examples/pipeline      # works
```

The same happens with `examples/generics_traits`. So a program that imports anything can be built but not checked.

## What we know

- `check` (`cmd/aster/main.go`) reads one file and calls `driver.CheckSource`. It has no directory branch, unlike
  `build` and `run`.
- `CheckSource` lexes, parses, type-checks and borrow-checks that file alone. It never resolves `import`.
- Single-file `build` and `run` (`driver.BuildFile`) use `CheckSource` too, so they fail on the same files. The
  README's examples pass `pipeline` as a directory, which goes through `driver.BuildProject`.
- `BuildProject` is where imports are resolved: `pkg.Discover` orders the packages and each importer is checked
  against its dependencies' `.iface` summaries. Checking and C compilation happen in the same loop.
- The error names the undefined identifier, not the real cause (imports are not resolved in this mode).

## Questions to answer

1. Should `aster check <dir>` check a package and its imports, stopping before the C compiler?
2. Should `check`, `build` and `run` on a single file with imports resolve them, or reject the file with an error
   that says to pass the directory?
3. Can the check stage be split out of `BuildProject` so both commands share it?
4. Does checking a package need to write `.iface` files and `.aster-cache`, or can it stay in memory?
5. How should `std` and the project root be found for a single file?

## Done when

- The answers above are written here with a recommended design.
- There is a follow-up implementation slice, with tests that check every program under `examples/`.
