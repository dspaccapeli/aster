# Using other people's packages

*Real programs*

The file `aster.pkg` in your project's folder names the project and the packages that it needs from elsewhere. This one adds [`@aster/task`](https://github.com/dspaccapeli/aster-task), which runs many small tasks on a few threads:

```toml
name = "hello"
allow_unsafe = ["@aster/task"]

[deps]
"@aster/task" = { git = "https://github.com/dspaccapeli/aster-task.git", tag = "v0.0.4" }
```

Then fetch it:

```sh
aster fetch
```

From now on, `import "@aster/task"` makes the package available as `task`, like any other.

## What the lines mean

- A dependency has a name of the form `@org/name` and says where it comes from:
  - `{ git = "...", tag = "v0.0.4" }` or `{ git = "...", rev = "<commit>" }` for a git repository
  - `{ url = "https://.../pkg.tar.gz" }` for a `.tar.gz` archive
  - `{ path = "../other" }` for a local folder on your machine (useful while developing a library alongside an app; not fetched or locked)
- If a dependency has subfolders with `.aster` files, you can import them too: `import "@org/name/sub"`.
- `aster fetch` is the only command that downloads anything. `aster build`, `run` and `test` never use the network, and a package can't run code while you build.
- `fetch` also writes `aster.lock`, with a checksum of each remote package. Commit it together with `aster.pkg`. If someone changes what is behind the tag, the next `fetch` stops with an error instead of giving you the new code.
- `aster vendor` copies the packages to the folder `vendor/`. Do this if you want to have them in your own repository.

## `allow_unsafe`

Aster's rules make most mistakes with memory impossible. A package that calls C, or that has `unsafe` code, can step outside these rules, so you have to name it in `allow_unsafe`. Likewise, a package that imports `std/fs` must be listed in `allow_fs`, and one that imports `std/os` must be listed in `allow_os`. That goes for the packages that your dependencies use as well.

Each list is checked on its own: `allow_unsafe` does not silently grant `allow_fs` or `allow_os` (though C and `unsafe` code can still call the OS directly). Together, these lists show which code you trust and with what. If a package that formats dates suddenly has to be on one of them, ask why.

## Where to find packages

There is no central list of packages yet. These two are made together with Aster:

| Package | For |
| :--- | :--- |
| [`@aster/task`](https://github.com/dspaccapeli/aster-task) | many tasks on a few threads |
| [`@aster/net`](https://github.com/dspaccapeli/aster-net) | network connections |

Before you add a package, look at the [standard library](../reference/std.md). Files, JSON, time and running programs are already there.

To share a package of your own, put an `aster.pkg` at the root of a git repository, place your library's `.aster` files at the root (and in subfolders for any subpackages), and add a git tag.
