package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

// The project of -closures: package `calls`, whose functions take, make and keep callables, and a chain of packages
// lib0 <- lib1 <- ... <- app that use them. Each function in the chain calls through every kind of callable, and
// each package gives the generic functions of `calls` a type of its own, so more packages mean more instantiations of
// the same code.

const closureCalls = `
pub fn each(n: i64, f: inout fn(i64)) {
    for i in 0..n { f(i) }
}

pub fn count(n: i64, pred: fn(i64) -> bool) -> i64 {
    var hits: i64 = 0
    each(n, [pred, hits] |i| {
        if pred(i) { hits += 1 }
    })
    return hits
}

pub fn adder(n: i64) -> fn(i64) -> i64 {
    return [sink n] |x| x + n
}

pub fn counter(start: i64) -> inout fn() -> i64 {
    return [sink start] || {
        start += 1
        return start
    }
}

pub fn finish(sink f: sink fn() -> i64) -> i64 {
    return f()
}

pub fn twice(sink x: i64) -> i64 {
    return x * 2
}

pub fn map<T, U>(sink x: T, f: fn(sink T) -> U) -> U {
    return f(sink x)
}

pub fn later<T>(sink x: T) -> sink fn() -> T {
    return [sink x] || x
}
`

const closureFn = `
pub fn f$I(x: i64) -> i64 {
    var acc: i64 = $PREV
    calls.each($N, [acc] |jj| { acc = acc * $M + jj })
    let hits = calls.count($N, [acc] |j| (acc + j) % 3 == 0)
    let add = calls.adder(hits)
    var next = calls.counter(hits)
    let name = "f$I"
    let size = calls.finish([sink name, sink acc] || name.len() as i64 + acc % 7)
    let doubled = calls.map(size, calls.twice)
    let tag = calls.map(doubled, |id| Tag { id: id })
    let kept = calls.later(sink tag)
    return (add(next() + next()) + kept().id + acc) % 1000003
}
`

// writeClosures writes the project of -closures and returns its number of lines.
func writeClosures(root string, nPkgs, nFns int) int {
	lines := 0
	write := func(path, text string) {
		writeSource(filepath.Join(root, path), text)
		lines += strings.Count(text, "\n")
	}
	write("aster.pkg", "name = \"buildbench\"\n")
	write("calls/calls.aster", closureCalls)
	for k := 0; k < nPkgs; k++ {
		var b strings.Builder
		b.WriteString("import \"calls\"\n")
		if k > 0 {
			fmt.Fprintf(&b, "import \"lib%d\"\n", k-1)
		}
		b.WriteString("\nstruct Tag { id: i64 }\n")
		for i := 0; i < nFns; i++ {
			prev := "x"
			if i > 0 {
				prev = fmt.Sprintf("f%d(x)", i-1)
			}
			b.WriteString(strings.NewReplacer("$I", fmt.Sprint(i), "$PREV", prev, "$N", fmt.Sprint(4+i%7), "$M",
				fmt.Sprint(i+3)).Replace(closureFn))
		}
		b.WriteString(topFn(k, nFns-1, nFns))
		write(fmt.Sprintf("lib%d/lib%d.aster", k, k), b.String())
	}
	write("app/main.aster", appMain(nPkgs))
	return lines
}
