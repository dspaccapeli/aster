# Install Aster

You need:

- macOS or Linux, on an x86-64 or arm64 machine
- a C compiler, `clang` or `gcc`, because Aster compiles through C

On macOS, `xcode-select --install` installs clang. On Linux, use your package manager.

## With the install script

```sh
curl -fsSL https://dspaccapeli.github.io/aster/install.sh | sh
```

The script downloads the latest release for your machine, checks it against the release's SHA-256 sums, and installs it in `~/.aster`, with the command `aster` in `~/.aster/bin`. If that folder is not on your `PATH` yet, the script prints the line to add to your shell profile.

Aster uses `clang` unless you say otherwise. If you only have gcc, add this to your shell profile too:

```sh
export CC=gcc
```

Open a new terminal and check that it works:

```sh
aster --version
```

Now go on to [your first program](learn/first-program.md).

To install a certain version, name it: `curl -fsSL https://dspaccapeli.github.io/aster/install.sh | sh -s v0.0.11`. To install somewhere else, set `ASTER_HOME` to that folder first.

## By hand

Each [release](https://github.com/dspaccapeli/aster/releases/latest) has one archive for each platform:

| Machine | Archive |
| :--- | :--- |
| Mac with Apple silicon | `aster-darwin-arm64.tar.gz` |
| Mac with an Intel processor | `aster-darwin-amd64.tar.gz` |
| Linux on x86-64 | `aster-linux-amd64.tar.gz` |
| Linux on arm64 | `aster-linux-arm64.tar.gz` |

Download the archive and the list of sums, compare the two, and unpack. For Linux on x86-64:

```sh
curl -fsSLO https://github.com/dspaccapeli/aster/releases/latest/download/aster-linux-amd64.tar.gz
curl -fsSLO https://github.com/dspaccapeli/aster/releases/latest/download/SHA256SUMS
sha256sum --check --ignore-missing SHA256SUMS
mkdir -p ~/aster
tar -xzf aster-linux-amd64.tar.gz -C ~/aster
```

On a Mac, `shasum -a 256 --check --ignore-missing SHA256SUMS` does the check. The folder can have any name and place. Add its `bin` folder to your `PATH`, or make a symbolic link to `bin/aster` in a folder that is on it. Do not move `aster` out of there, since it looks for the standard library beside its `bin` folder.

Releases are also signed. With the [GitHub CLI](https://cli.github.com) you can check that a file was built from Aster's repository:

```sh
gh attestation verify aster-linux-amd64.tar.gz --repo dspaccapeli/aster
```

## From source

This needs [Go](https://go.dev/dl/) 1.24 or later:

```sh
git clone https://github.com/dspaccapeli/aster.git
cd aster
go build -o aster ./cmd/aster
./aster run examples/hello.aster
```

## Upgrade

Run the install script again. It installs the latest release beside the version you have and switches to it. The version that you used before stays in `~/.aster/versions` until the next upgrade, for editors that still run it.

## Uninstall

Aster keeps everything in two folders. One has the program, and the other is a cache of compiled packages:

| | Program | Cache |
| :--- | :--- | :--- |
| Linux | `~/.aster` | `~/.cache/aster` |
| macOS | `~/.aster` | `~/Library/Caches/aster` |

Delete both, and remove the lines that you added to your shell profile.

If you set `ASTER_HOME` or `ASTER_CACHE_DIR`, the files are in that folder instead. Other programs may use it too, so delete only what is Aster's: `bin/aster` and `versions` in `ASTER_HOME`, and the folders `build`, `iface`, `src` and `toolchain` in `ASTER_CACHE_DIR`.

A project you built also has an `.aster-cache` folder of its own, which you can delete at any time.

## Editor setup

`aster lsp` is a language server. In an editor that supports the Language Server Protocol, it shows errors as you type, shows the type of what you point at, and jumps to definitions.

**Neovim** 0.11 or later, in `init.lua`:

```lua
vim.filetype.add({ extension = { aster = "aster" } })
vim.lsp.config("aster", {
  cmd = { "aster", "lsp" },
  filetypes = { "aster" },
  root_markers = { "aster.pkg", ".git" },
})
vim.lsp.enable("aster")
```

**Helix**, in `~/.config/helix/languages.toml`:

```toml
[language-server.aster]
command = "aster"
args = ["lsp"]

[[language]]
name = "aster"
scope = "source.aster"
file-types = ["aster"]
roots = ["aster.pkg"]
comment-token = "//"
indent = { tab-width = 4, unit = "    " }
language-servers = ["aster"]
```

**Other editors** need the command `aster lsp`, which talks over standard input and output, for files that end in `.aster`. There is no extension for VS Code yet.

For syntax highlighting there is a [Tree-sitter grammar](https://github.com/dspaccapeli/aster/tree/master/editors/tree-sitter). Until your editor has it, highlighting the files as Rust comes close.
