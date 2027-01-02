# Using other people's packages

*Real programs*

The file `aster.pkg` in your project's folder names the project and the packages that it needs from elsewhere. This one adds [`@aster/task`](https://github.com/dspaccapeli/aster-task), which runs many small tasks on a few threads:

```toml
name = "hello"

[deps]
"@aster/task" = { git = "https://github.com/dspaccapeli/aster-task.git", tag = "v0.0.4" }

[allow]
"@aster/task" = ["unsafe"]
```

Then fetch it:

```sh
aster fetch
```

From now on, `import "@aster/task"` makes the package available as `task`, like any other.

## What the lines mean

- A dependency has a name of the form `@org/name` and says where it comes from:
  - `{ git = "...", tag = "v0.0.4" }` or `{ git = "...", rev = "<commit>" }` for a git repository
  - `{ url = "https://.../pkg.tar.gz" }` for a `.tar.gz` archive (symbolic and hard links in it are left out)
  - `{ path = "../other" }` for a local folder on your machine (useful while developing a library alongside an app; not fetched or locked)
- If a dependency has subfolders with `.aster` files, you can import them too: `import "@org/name/sub"`.
- `aster fetch` is the only command that downloads anything. `aster build`, `run` and `test` never use the network, and a package can't run code while you build.
- To download, `fetch` runs programs that most machines have: `git` for a `git` dependency, and `curl` (or GNU Wget) and `gzip` for a `url` one. A URL with a literal `.` or `..` path segment requires `curl`.
- `fetch` also writes `aster.lock`, with a checksum of each remote package. Commit it together with `aster.pkg`. If someone changes what is behind the tag, the next `fetch` stops with an error instead of giving you the new code.
- `aster vendor` copies the packages to the folder `vendor/`. Do this if you want to have them in your own repository.

## What a dependency may use

Most packages only compute something. Those that do more need your permission, one line for each under `[allow]`:

```toml
[allow]
"@aster/task"  = ["unsafe"]
"@dave/runner" = ["std/fs", "std/os"]
```

| Entry | The package |
| :--- | :--- |
| `"unsafe"` | has `unsafe` code or calls C, so Aster's rules about memory don't cover all of it |
| `"std/fs"` | works with files |
| `"std/os"` | starts other programs, or reads the environment |

You don't have to know this beforehand. If something is missing, the build stops, shows where the package uses it, and gives you the line to add. That goes for the packages that your dependencies use as well. If a package that formats dates suddenly needs a line, ask why.

`aster list` shows what each dependency uses and where, and which entries under `[allow]` are not needed any more. Remove those, or a later version could use them without asking you.

`[allow]` is about what a package does itself. One that may work with files can do so for another that may not, and one with `"unsafe"` or `"std/os"` can do anything that your program can. So give those to packages that you trust.

## Where to find packages

There is no central list of packages yet. These two are made together with Aster:

| Package | For |
| :--- | :--- |
| [`@aster/task`](https://github.com/dspaccapeli/aster-task) | many tasks on a few threads |
| [`@aster/net`](https://github.com/dspaccapeli/aster-net) | network connections |

Before you add a package, look at the [standard library](../reference/std.md). Files, JSON, time and running programs are already there.

To share a package of your own, put an `aster.pkg` at the root of a git repository, place your library's `.aster` files at the root (and in subfolders for any subpackages), and add a git tag.

If your package reaches outside the program, for example over the network, say so in its `aster.pkg`:

```toml
name = "@you/http"
restricted = ["@you/http"]
```

Then other packages need `"@you/http"` under `[allow]` to import it. Leave it out for everything else, so that these lists stay short.
