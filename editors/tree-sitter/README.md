# tree-sitter-aster

Tree-sitter grammar and syntax highlighting queries for the [Aster](../../README.md) programming language.

## Files

- `grammar.js` — Tree-sitter grammar definition covering Aster declarations, types, statements, patterns, expressions, closures, attributes, and comments.
- `queries/highlights.scm` — Syntax highlighting capture queries compatible with standard Tree-sitter editors.
- `tree-sitter.json` — Tree-sitter CLI metadata and file-type configuration (`.aster`).
- `package.json` — Package manifest for generating and testing the parser with `tree-sitter-cli`.

## Generating and Testing

Install `tree-sitter-cli`, then run:

```sh
cd editors/tree-sitter
tree-sitter generate
tree-sitter parse ../../examples/hello.aster
```

Generated parser files under `editors/tree-sitter/src/` are marked `linguist-generated=true` in the repository `.gitattributes`.
