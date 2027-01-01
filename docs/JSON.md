# JSON output

`aster check`, `aster build`, `aster test`, `aster list` and `aster query` print their result for programs, such as editors, scripts
and coding agents, when they get `--json`:

```sh
aster check ./... --tests --json
aster build app --json
aster test ./... --json
aster list --json
aster query references std/vec.Vec.push --json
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
| `ambiguous-name` | Several declarations have this name, and `aster query` needs one of them |
| `not-exported` | Another package does not have this, or keeps it private |
| `no-such-member` | A type has no such field, method or variant |
| `duplicate-name` | Something is declared or listed twice |
| `type-mismatch` | A value has another type than is needed there |
| `const-assertion-failed` | A compile-time assertion evaluated to false |
| `argument-count` | Too many or too few arguments, or type arguments |
| `argument-mode` | An argument needs `inout` or `sink`, or has one that it must not have |
| `argument-name` | An argument is written with a name that is not its parameter's |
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
| `not-consumed` | A value of a `@linear` type is dropped, or could be |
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
| `assertion` | The `test.eq` or `test.ne` that failed: `op` is `"eq"` or `"ne"`, and `actual` the first argument. The second is `expected` for `eq` and `not_expected` for `ne`. `differences` says where the values of an `eq` differ (below) |
| `counterexample` | The values for which a `test.check` failed (below) |
| `panic` | What ended the test: the `message`, and the `file` and `line` in the program. If that line called a function that panicked for it, `in` says where in there |
| `output` | What the test printed, with the panic and its stack trace. For a test that passed, only with `-v` |

A field that does not apply is left out. The values in `assertion` are texts, as `io.println` prints them.

`differences` is left out if the values differ as a whole, as two numbers do. `more_differences` is how many there are after the first
ten, and is left out if there are none.

| Field of a difference | Meaning |
| :--- | :--- |
| `path` | Where it is in both values: `.items[3].name` is a field of an element, `[Ada]` the value of a key of a `Map`, and `.Some` what a variant holds |
| `actual`, `expected` | The text of that part. `actual` is left out if only the expected value has such an element or key, and `expected` if only the actual one has |

| Field of `counterexample` | Meaning |
| :--- | :--- |
| `run` | Which run failed first |
| `values` | What the `test.Gen` made, in order: the `method`, such as `"any_i64"`, and the `value` as it is written in Aster, so a text has quotes |
| `shrunk` | Whether these are the smallest values found. A test that does not end is not shrunk |
| `flaky` | `true` if the test did not fail again with the same values, so there are none here. Left out otherwise |
| `truncated` | `true` if there are more values than are listed. Left out otherwise |

## `aster list`

`aster list` shows what a project is made of: its packages, which of them are programs or have tests, what each imports, and what
every dependency uses of what [`[allow]`](../SPEC.md) restricts. It needs no network and no build. Without a directory, a directory
with `/...` or a file after it, it is about `./...`. A recursive listing includes nested manifests, even without source
files, and follows directory symlinks. Symlink cycles are reported as errors.

Only the syntax and the imports matter to it, so type errors do not. If an import cannot be found or a file has syntax errors, `ok`
is `false` and `diagnostics` says why, but the rest is still listed. A dependency that uses more than `[allow]` lists is no error
here, only in `aster check` and the other commands.

| Field | Meaning |
| :--- | :--- |
| `version` | `1`. It goes up when a field changes its meaning or goes away, but not when one is added |
| `projects` | Each `aster.pkg` that the packages belong to, sorted by directory. Packages without one are a project too |

```json
{
  "name": "shop",
  "dir": "/home/me/shop",
  "complete": true,
  "packages": [
    {
      "name": "app",
      "dir": "/home/me/shop/app",
      "program": true,
      "tests": true,
      "imports": ["@bob/csv", "std/io"],
      "test_imports": ["std/test"]
    }
  ],
  "dependencies": [
    {
      "name": "@bob/csv",
      "source": "git+https://example.com/csv.git#v1.0.0",
      "vendored": false,
      "dir": "/home/me/.cache/aster/src/0f3a...",
      "packages": [{ "name": "@bob/csv", "dir": "/home/me/.cache/aster/src/0f3a...", "imports": ["std/fs"] }],
      "uses": [
        {
          "name": "std/fs",
          "file": "/home/me/.cache/aster/src/0f3a.../csv.aster",
          "start": { "line": 1, "column": 1 },
          "end": { "line": 1, "column": 16 }
        }
      ],
      "allowed": ["unsafe", "std/fs"],
      "not_allowed": [],
      "unused": ["unsafe"]
    }
  ]
}
```

| Field of a project | Meaning |
| :--- | :--- |
| `name` | From its `aster.pkg`. Left out if that has none |
| `dir` | Where its `aster.pkg` is. The names of its packages are paths from there |
| `complete` | Whether all its packages were looked at, without errors. It is `false` if the command was only about some of them |
| `packages` | Its packages that were asked about, and those that they import, sorted by name |
| `dependencies` | The external packages that those import, directly or not, and those that `[deps]` or `[allow]` names, sorted by name |

| Field of a package | Meaning |
| :--- | :--- |
| `name`, `dir` | Its path from the project's root, and its directory |
| `file` | The file, if it is a program of its own beside others in the directory. Left out otherwise |
| `program` | Whether it has a `main` |
| `tests` | Whether it has `*_test.aster` files |
| `imports` | The names of the packages that it imports itself, sorted. `std/core` is there only if the source imports it |
| `test_imports` | What only its `*_test.aster` files import |

| Field of a dependency | Meaning |
| :--- | :--- |
| `source` | `git+<url>#<tag>` or `url+<url>` as in `aster.lock`, or `path+<dir>`, where a relative directory starts at `dir` of the project. Left out if nothing says where it comes from |
| `vendored` | Whether it is taken from `vendor/` |
| `dir` | Where it is. Left out if nothing imports it |
| `packages` | Those of its packages that the project imports, directly or not. Empty if nothing imports it |
| `uses` | What these packages use of what `[allow]` restricts, each with the place of its first use. For `unsafe`, `reason` says what needs it |
| `allowed` | What `[allow]` lists for it |
| `not_allowed` | The names in `uses` that `[allow]` does not cover |
| `unused` | What `[allow]` lists although the dependency does not use it, so the entry can go. Left out if `complete` is `false`, since a package that was not looked at may need it |

## `aster query`

`aster query` answers questions about the declarations in a project. It needs no network, no build and no language server, but
finds the same as an editor does with one:

```sh
aster query symbol push                      # which declarations are called that, and how they read
aster query references std/vec.Vec.push      # where one is used
aster query exports std/vec                  # what other packages can use of a package
aster query capabilities app.main            # which restricted capabilities a function may use
```

After the name comes what to look at: a directory, a directory with `/...` for each package in it and below, or a file. Without
it that is `./...`. The `*_test.aster` files belong to it.

**Names.** The full name of a declaration is its package, the type or trait if it belongs to one, and its own name, as in
`app.main`, `std/vec.Vec.push` or `shapes.Shade.Dark`. Packages are called by their path from the project's root, `std/...` or
`@org/pkg`. The end of a full name is enough, such as `Vec.push` or `push`. A few names need more:

- If a type has methods of the same name from several traits, their names include the trait, as in `app.Point.Area.size`.
  If the receiver or trait names still collide, use the import-qualified names shown in the candidates, such as
  `app.Point.geometry.Area.size`.
- If a type has a field and a method of the same name, the method's ends in `()`: `std/io.Error.code()`. `()` can follow any
  function's name, and then only functions and methods are found.

Names are looked up in the packages asked about and in those that they import. A package of `std` or a dependency that nothing
imports is found if the name starts with its path. Variables, parameters and what is declared inside a function have no full
name, so they cannot be asked for, and they are never mixed up with a declaration that they hide.

**Names that are missing or ambiguous.** Then `ok` is `false`, the exit status is 1, and `diagnostics` has an error without a
place, with the code `undefined-name` (`import` for the package of `exports`) or `ambiguous-name`. `candidates` lists the
declarations that an ambiguous name could mean; ask again with the full name of one. Nothing is ever chosen silently. A name
that is a full name means that declaration, also if others end with it. `symbol` is for finding names, so it lists all of them
and that is no error.

**Packages with errors.** The answer is still given, from what could be checked, but it may lack something. So `ok` is `false`,
`diagnostics` has the errors, and `not_checked` names the packages that were not checked, since one that they import has errors.
Only packages that matter for the question count: those that have the name in them for `references`, and those that the calls
lead to for `capabilities`.

| Field | Meaning |
| :--- | :--- |
| `version` | `1`. It goes up when a field changes its meaning or goes away, but not when one is added |
| `query`, `name` | What was asked |
| `not_checked` | The packages that were not checked. Left out if there are none |
| `candidates` | The declarations that an ambiguous name could mean. Left out otherwise |
| `symbols` | For `symbol`, the declarations found, sorted by name. For `exports`, those that other packages can use, in the order of the source |
| `package` | For `exports`, the name of the package |
| `symbol` | For `references` and `capabilities`, the declaration that the name means |
| `references` | For `references`, each place with `file`, `start` and `end`, sorted. The declaration itself is not among them. Only the packages asked about are searched, not those that they import |
| `capabilities`, `complete`, `unresolved` | For `capabilities`, below |

```json
{
  "name": "lib.Point.area",
  "kind": "method",
  "package": "lib",
  "pub": true,
  "trait": "lib.Area",
  "signature": "fn area(self) -> i32",
  "file": "/home/me/shop/lib/lib.aster",
  "start": { "line": 8, "column": 26 },
  "end": { "line": 8, "column": 30 }
}
```

| Field of a symbol | Meaning |
| :--- | :--- |
| `name`, `package` | Its full name, and the package that declares it |
| `kind` | `"function"`, `"method"`, `"struct"`, `"enum"`, `"trait"`, `"const"`, `"field"` or `"variant"` |
| `pub` | Whether other packages can use it, if they can use the type that it belongs to |
| `trait` | The trait whose `impl` a method is in. Left out for all others |
| `signature` | How it reads, on one line and without its body |
| `file`, `start`, `end` | The place of its name |

### Capabilities

`aster query capabilities` says which of the things that [`[allow]`](../SPEC.md) lists for a dependency a function may use, by
itself or through the functions it calls: `unsafe`, and the packages that are `restricted`, such as `std/fs`. It asks for every
function what `[allow]` asks only for dependencies. It is there to inform: it allows and forbids nothing.

```json
{
  "capabilities": [
    {
      "name": "std/fs",
      "path": ["app.main", "lib.wipe", "std/fs.remove"],
      "file": "/home/me/shop/lib/lib.aster",
      "start": { "line": 9, "column": 30 },
      "end": { "line": 9, "column": 36 }
    }
  ],
  "complete": false,
  "unresolved": [
    {
      "function": "lib.each",
      "message": "calls the function value `f`, which may come from the caller",
      "file": "/home/me/shop/lib/lib.aster",
      "start": { "line": 10, "column": 27 },
      "end": { "line": 10, "column": 28 }
    }
  ]
}
```

| Field | Meaning |
| :--- | :--- |
| `capabilities` | Each one once. `path` is the shortest way to it, from the function asked about, and the place is that of the last call, or of the `unsafe` |
| `complete` | `false` if something in `unresolved` or a package with errors may hide more. An incomplete answer alone is no error: `ok` stays `true` |
| `unresolved` | The calls that depend on the caller of the function or on C: of a function value that it gets, of methods of its type parameters, or through a pointer to a C function |

- A closure counts for the function that it is written in, and a function passed as a value for the one that passes it, whether
  or not they are called in the end. So do `drop` methods for the function that has the value. Branches that never run count too.
- `unsafe` inside `std` is left out, since `[allow]` does not ask about `std` either.
- An empty and complete answer only says that none of these capabilities was found. It does not say that the function is pure or
  deterministic: it may still print, read the time, panic or never end.
