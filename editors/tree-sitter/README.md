# tree-sitter-aster

Tree-sitter grammar and syntax highlighting queries for the [Aster](../../README.md) programming language.

## Files

- `grammar.js` — Tree-sitter grammar definition covering Aster declarations, types, statements, patterns, expressions, closures, attributes, and comments.
- `src/scanner.c` — Finds what `grammar.js` cannot describe: the new lines that end a statement, nested comments, the contents of texts, and `>>` as opposed to the end of nested type arguments. An editor that builds the parser itself needs this file as well as the generated `src/parser.c`.
- `test/corpus/*.txt` — Cases with the tree that each must give, such as which operator binds tighter.
- `queries/highlights.scm` — Syntax highlighting capture queries compatible with standard Tree-sitter editors.
- `tree-sitter.json` — Tree-sitter CLI metadata and file-type configuration (`.aster`).
- `package.json` — Package manifest for generating and testing the parser with `tree-sitter-cli` (pinned to an exact version).
- `check.sh` — Checks the grammar against the repository's Aster sources; CI runs it as the `Tree-sitter grammar` job.

## Generating and Testing

Install the `tree-sitter-cli` version pinned in `package.json` (tree-sitter also needs a C compiler to build the parser), then run:

```sh
cd editors/tree-sitter
tree-sitter generate
tree-sitter parse ../../examples/hello.aster
```

To run the same check as CI, from the repository root:

```sh
cli_version=$(node -p "require('./editors/tree-sitter/package.json').devDependencies['tree-sitter-cli']")
npm install -g "tree-sitter-cli@$cli_version"
editors/tree-sitter/check.sh
```

`check.sh` generates the parser, compares the trees of the cases in `test/corpus/`, and parses every `.aster` file tracked by git. It fails on a tree that differs and on any syntax error, printing Tree-sitter's own diagnostics. It then runs `queries/highlights.scm` over the same files, which fails if the query names a node, field or token that the grammar no longer has. Run it after changing the language's syntax, `grammar.js` or `highlights.scm`.

Valid complete programs from the parser tests live in `internal/parser/testdata/*.aster`, so the Go parser tests and this check use the same sources. Intentionally invalid syntax cases and expression-only test tables stay inline in Go tests.

To add a case, write it with `(source_file)` as its tree and run `tree-sitter test -u`, which fills in the tree that the grammar gives. Check it before you keep it.

The other files under `editors/tree-sitter/src/` are generated. They are marked `linguist-generated=true` in the repository `.gitattributes`.
