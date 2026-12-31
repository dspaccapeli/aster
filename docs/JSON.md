# JSON output

`aster check`, `aster build` and `aster test` print their result for programs, such as editors, scripts and coding agents, when
they get `--json`:

```sh
aster check ./... --tests --json
aster build app --json
aster test ./... --json
```

- The result is one object on one line of standard output, also when there are errors. Nothing else is printed there.
- The exit status is the same as without `--json`: 0 if `ok` is `true`, and 1 if not. A mistake in the command line itself,
  such as an unknown flag, has status 2 and is only a text on standard error.
- Aster is in alpha, so fields may still change between releases.

## Diagnostics

Every result has `ok` and `diagnostics`. Diagnostics are sorted by file, line, column, and message. Diagnostics without a source location come last.

```json
{
  "ok": false,
  "diagnostics": [
    {
      "severity": "error",
      "code": "use-after-move",
      "message": "use of moved value \"a\"",
      "file": "/home/me/shop/app/main.aster",
      "start": { "line": 9, "column": 14 },
      "end": { "line": 9, "column": 15 },
      "labels": [
        {
          "message": "value moved here",
          "file": "/home/me/shop/app/main.aster",
          "start": { "line": 8, "column": 14 },
          "end": { "line": 8, "column": 15 }
        }
      ]
    }
  ]
}
```

| Field | Meaning |
| :--- | :--- |
| `severity` | `"error"` or `"warning"` |
| `code` | The kind of mistake, from the table below. It stays the same when the wording of a message changes |
| `message` | What is wrong, and often how to put it right |
| `file` | The absolute path of the source file |
| `start`, `end` | Where it is. `end` is the place after the last character. Lines and columns start at 1, and columns count bytes |
| `labels` | Other places that explain it, each with a `message`. Left out if there are none |
| `notes` | More about it, as a list of texts. Left out if there are none |

`file`, `start` and `end` are left out if it is not about a place in a source file, as when the linker fails.

| Code | Meaning |
| :--- | :--- |
| `syntax` | The text is not Aster |
| `type` | Any other mistake that the type checker finds |
| `ownership` | Any other mistake that the ownership checker finds |
| `undefined-name` | Nothing has this name |
| `not-exported` | Another package does not have this, or keeps it private |
| `no-such-member` | A type has no such field, method or variant |
| `duplicate-name` | Something is declared or listed twice |
| `type-mismatch` | A value has another type than is needed there |
| `const-assertion-failed` | A compile-time assertion evaluated to false |
| `argument-count` | Too many or too few arguments, or type arguments |
| `argument-mode` | An argument needs `inout` or `sink`, or has one that it must not have |
| `cannot-infer` | A type has to be written, since nothing says what it is |
| `not-implemented` | A type does not implement a trait that is needed there |
| `impl-mismatch` | An `impl` lacks a method of its trait, or has one that is not as the trait says |
| `coherence` | An `impl` belongs in another package |
| `missing-field` | A struct literal does not give every field |
| `missing-return` | A function can end without returning its value, or the `else` block of a `let` can reach its end |
| `missing-capture` | A closure uses a variable that it does not list |
| `unused-result` | A `Result` or an `Option` is neither used nor ignored with `_ = ...` |
| `non-exhaustive-match` | A `match` does not have an arm for every value |
| `out-of-range` | A number does not fit in its type |
| `immutable` | Something is changed that cannot change, such as a `let` |
| `needs-unsafe` | This is only allowed in `unsafe` code |
| `not-sendable` | A value cannot go to another thread |
| `use-after-move` | A value is used after it was given away |
| `conditional-move` | A value is given away on some paths only |
| `move-out-of-borrow` | A value is given away that is only lent |
| `aliasing` | A value is changed while something else in the same call, statement, loop or `match` uses it |
| `borrow-escapes` | A slice or a lent callable is kept for longer than the call it is lent for |
| `unused-import` | A warning: the import is not used |
| `unused-variable` | A warning: the variable is not used |
| `todo` | A placeholder still needs an implementation. It is a warning in development and an error in release builds |
| `import` | A package is not found or not fetched, or packages import each other in a circle |
| `manifest` | `aster.pkg` or `aster.lock` cannot be read |
| `capability-not-allowed` | A dependency uses `unsafe` or a restricted package, such as `std/fs`, and `[allow]` in `aster.pkg` does not list that. A note has the line to add |
| `c-compiler` | The C compiler fails. The message has what it says |
| `linker` | The linker fails, likewise |
| `other` | Anything else, such as a file that does not exist |

## `aster check`

`aster check ./...` checks all packages in the directory and below, each of them once, without compiling C. `--tests` also checks
their `*_test.aster` files. A package with errors does not keep the others from being checked, except those that import it:

| Field | Meaning |
| :--- | :--- |
| `not_checked` | The directories of packages that were not checked, since one that they import has errors. Left out if there are none |

## `aster build`

| Field | Meaning |
| :--- | :--- |
| `output` | The absolute path of the program. Left out if the build failed |
| `profile` | How it was compiled |
| `timings` | With `--timings`: `front_end_ms`, `c_compile_ms`, `link_ms` and `total_ms`, the packages in `recompiled` and `cached`, and whether the program was `linked` again |

## `aster test`

`diagnostics` includes compiler warnings and errors. If a package with tests does not compile, the packages after it are not tested.

| Field | Meaning |
| :--- | :--- |
| `passed`, `failed` | How many tests did |
| `duration_ms` | How long everything took, builds included |
| `tests` | The tests that ran, sorted by package and test name |

```json
{
  "package": "app",
  "name": "adds",
  "status": "failed",
  "duration_ms": 4.8,
  "assertion": { "op": "eq", "actual": "4", "expected": "5" },
  "panic": {
    "message": "test.eq failed",
    "file": "/home/me/shop/app/main_test.aster",
    "line": 5,
    "in": { "file": "/home/me/aster/std/test/test.aster", "line": 23 }
  },
  "output": "assertion failed: got 4, want 5\npanic at app/main_test.aster:5: test.eq failed\n  in std/test/test.aster:23\n"
}
```

| Field of a test | Meaning |
| :--- | :--- |
| `package`, `name` | Which test it is |
| `status` | `"passed"`, `"failed"`, or `"timeout"` if it took longer than `--timeout` |
| `duration_ms` | How long it took, with the search for smaller values |
| `assertion` | The `test.eq` or `test.ne` that failed: `op` is `"eq"` or `"ne"`, and `actual` the first argument. The second is `expected` for `eq` and `not_expected` for `ne` |
| `counterexample` | The values for which a `test.check` failed (below) |
| `panic` | What ended the test: the `message`, and the `file` and `line` in the program. If that line called a function that panicked for it, `in` says where in there |
| `output` | What the test printed, with the panic and its stack trace. For a test that passed, only with `-v` |

A field that does not apply is left out. The values in `assertion` are texts, as `io.println` prints them.

| Field of `counterexample` | Meaning |
| :--- | :--- |
| `run` | Which run failed first |
| `values` | What the `test.Gen` made, in order: the `method`, such as `"any_i64"`, and the `value` as it is written in Aster, so a text has quotes |
| `shrunk` | Whether these are the smallest values found. A test that does not end is not shrunk |
| `flaky` | `true` if the test did not fail again with the same values, so there are none here. Left out otherwise |
| `truncated` | `true` if there are more values than are listed. Left out otherwise |
