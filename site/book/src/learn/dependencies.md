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

- A dependency has a name with `@` and says where it comes from: a git repository and a tag, or the `url` of a `.tar.gz` file.
- `aster fetch` is the only command that downloads anything. `aster build`, `run` and `test` never use the network, and a package can't run code while you build.
- `fetch` also writes `aster.lock`, with a checksum of each package. Commit it together with `aster.pkg`. If someone changes what is behind the tag, the next `fetch` stops with an error instead of giving you the new code.
- `aster vendor` copies the packages to the folder `vendor/`. Do this if you want to have them in your own repository.

## `allow_unsafe`

Aster's rules make most mistakes with memory impossible. A package that calls C, or that has `unsafe` code, can step outside these rules, so you have to name it in `allow_unsafe`. That goes for the packages that your dependencies use as well.

So the list shows you which code you trust. If a package that formats dates suddenly has to be on it, ask why.

## Where to find packages

There is no central list of packages yet. These two are made together with Aster:

| Package | For |
| :--- | :--- |
| [`@aster/task`](https://github.com/dspaccapeli/aster-task) | many tasks on a few threads |
| [`@aster/net`](https://github.com/dspaccapeli/aster-net) | network connections |

Before you add a package, look at the [standard library](../reference/std.md). Files, JSON, time and running programs are already there.

To share a package of your own, put it in a git repository with an `aster.pkg` and add a tag.
