# Slice 01: Walking Skeleton

## Goal
Compile and execute a real `.aster` program end-to-end (`aster build` and `aster run`) through every core pipeline stage (`diag` → `lexer` → `parser` → `ast` → `types` → `codegen` → `driver/cc`).

## Target Program (`examples/hello.aster`)
```rust
extern "C" fn puts(s: str) -> i32

fn add(a: i32, b: i32) -> i32 {
    return a + b
}

fn main() -> i32 {
    var sum = 0
    var i = 1
    while i <= 5 {
        sum += i
        i += 1
    }
    if sum == 15 {
        return add(sum, 27) // exits with 42
    }
    return 1
}
```

## Negative Tests (Must Fail to Compile)
- Reassigning a `let` variable (`let x = 1; x = 2`).
- Type mismatch in binary op (`1 + true`) or return type.
- Calling an undefined function or passing wrong arity.

## Files Touched
- `go.mod`
- `cmd/aster/main.go`
- `internal/diag/diag.go`
- `internal/lexer/token.go`, `internal/lexer/lexer.go`
- `internal/ast/ast.go`
- `internal/parser/parser.go`
- `internal/types/types.go`, `internal/types/checker.go`
- `internal/codegen/c11.go`, `internal/codegen/mangle.go`
- `internal/driver/driver.go`, `internal/driver/cc.go`
- `runtime/runtime.h`
- `examples/hello.aster`

## Scope by Stage
- **`diag`**: `FileSet`, `Span{File, Start, End}`, `Error` collection and formatting (`file:line:col: msg`).
- **`lexer`**: Identifiers, integer/bool/string literals, operators (`+ - * / == != < <= > >= = += -=`), delimiters, comments, newline statement termination.
- **`ast` & `parser`**: `FnDecl`, `ExternFnDecl`, `Block`, `LetStmt`, `VarStmt`, `AssignStmt`, `ReturnStmt`, `IfExpr`/`IfStmt`, `WhileStmt`, binary/unary/call/ident/literal expressions (Pratt parser).
- **`types`**: Primitive types (`bool`, `i32`, `i64`, `usize`, `void`, `str`), forward-only `let`/`var` inference, mutability check on assignment, function call & return checking.
- **`codegen`**: Emit minimal C11 (`#include "runtime.h"`, prototypes, mangled functions, `main` wrapper).
- **`driver`**: Single-file compile → invoke `clang -std=c11 -O0 -fwrapv -fno-strict-aliasing` → run binary.

## Exit Criteria
- `go run ./cmd/aster run examples/hello.aster` exits with code `42`.
- `go test ./...` passes lexer, parser, type-error, and end-to-end execution tests.
