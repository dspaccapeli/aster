package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A rival is a language whose own build command is timed on the synthetic project, written the same way in each.
type rival struct {
	name       string
	dir        string // of the project
	leaf       string // the file of lib0
	dev, optim []string
	env        []string
	reset      func() // forgets the project's builds, but not those of the standard library
}

// against times the build commands of Aster, Go and Rust on the project that writeSynthetic makes. Each one's caches are
// in tmp. Every full build finds the standard library built, as it is after the first build on a machine: Rust's always
// is.
func against(repo, tmp string, nPkgs, nFns, reps int) {
	at := func(parts ...string) string { return filepath.Join(append([]string{tmp}, parts...)...) }
	aster := at("aster")
	command(repo, nil, "go", "build", "-o", aster, "./cmd/aster")

	lines := writeSynthetic(at("a"), nPkgs, nFns, false)
	fmt.Printf("%d packages, %d lines of Aster\n", nPkgs+1, lines)
	rivals := []rival{{
		name: "aster", dir: at("a"), leaf: at("a", "lib0", "lib0.aster"),
		dev:   []string{aster, "build", "app", "-o", at("a.out")},
		optim: []string{aster, "build", "app", "-o", at("a.opt"), "--release"},
		env:   []string{"ASTER_HOME=" + repo, "ASTER_CACHE_DIR=" + at("aster-cache")},
		reset: func() {
			check(os.RemoveAll(at("a", ".aster-cache")))
			check(os.RemoveAll(at("a", "app", ".aster-cache")))
			lto, _ := filepath.Glob(at("aster-cache", "build", "*", "lto"))
			for _, dir := range lto {
				check(os.RemoveAll(dir))
			}
		},
	}}
	small := at("small", "main.aster")
	writeSource(small, "import \"std/io\"\nimport \"std/vec\"\n\nfn main() {\n    let v = vec.from([1])\n    io.println(v[0])\n}\n")
	for _, args := range [][]string{{aster, "build", small, "-o", at("small.out")}, {aster, "build", small, "-o", at("small.out"), "--release"}} {
		command(at("small"), rivals[0].env, args...)
	}

	writeGo(at("go"), nPkgs, nFns)
	goEnv := []string{"GOCACHE=" + at("go-cache"), "GOWORK=off"}
	command(at("go"), goEnv, "go", "build", "fmt")
	check(os.CopyFS(at("go-std"), os.DirFS(at("go-cache"))))
	rivals = append(rivals, rival{
		name: "go", dir: at("go"), leaf: at("go", "lib0", "lib0.go"),
		dev: []string{"go", "build", "-o", at("go.out"), "./app"},
		env: goEnv,
		reset: func() {
			check(os.RemoveAll(at("go-cache")))
			check(os.CopyFS(at("go-cache"), os.DirFS(at("go-std"))))
		},
	})

	if _, err := exec.LookPath("cargo"); err == nil {
		writeRust(at("rust"), nPkgs, nFns)
		rivals = append(rivals, rival{
			name: "rust", dir: at("rust"), leaf: at("rust", "lib0", "src", "lib.rs"),
			dev:   []string{"cargo", "build", "--offline", "--quiet"},
			optim: []string{"cargo", "build", "--offline", "--quiet", "--release"},
			env:   []string{"CARGO_TARGET_DIR=" + at("rust-target")},
			reset: func() { check(os.RemoveAll(at("rust-target"))) },
		})
	} else {
		fmt.Println("rust is left out: no cargo on PATH")
	}

	fmt.Printf("\n%-6s %14s %14s %14s %14s\n", "", "full", "one function", "optimized full", "one function")
	edits := 0
	for _, r := range rivals {
		orig, err := os.ReadFile(r.leaf)
		check(err)
		measure := func(args []string) (full, edited []time.Duration) {
			for i := 0; i < reps; i++ {
				r.reset()
				full = append(full, command(r.dir, r.env, args...))
				edits++
				text := strings.Replace(string(orig), "3 + jj", fmt.Sprintf("3 + jj + %d", edits), 1)
				text = strings.Replace(text, "3+jj", fmt.Sprintf("3+jj+%d", edits), 1)
				if text == string(orig) {
					fatal("nothing to change in %s", r.leaf)
				}
				check(os.WriteFile(r.leaf, []byte(text), 0644))
				edited = append(edited, command(r.dir, r.env, args...))
				check(os.WriteFile(r.leaf, orig, 0644))
			}
			return full, edited
		}
		full, edited := measure(r.dev)
		row := fmt.Sprintf("%-6s %14s %14s", r.name, ms(median(full)), ms(median(edited)))
		if r.optim != nil {
			full, edited = measure(r.optim)
			row += fmt.Sprintf(" %14s %14s", ms(median(full)), ms(median(edited)))
		} else {
			row += fmt.Sprintf(" %14s %14s", "the same", "the same")
		}
		fmt.Println(row)
	}
	fmt.Printf("\nMedians of %d. full: only the standard library was built before. one function: the body of a function in the\n", reps)
	fmt.Println("package that all others depend on changed. Go has one kind of build, which optimizes.")
}

func median(d []time.Duration) time.Duration {
	sort.Slice(d, func(a, b int) bool { return d[a] < d[b] })
	return d[len(d)/2]
}

// command runs a command and returns how long it took.
func command(dir string, env []string, args ...string) time.Duration {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	start := time.Now()
	if out, err := cmd.CombinedOutput(); err != nil {
		fatal("%s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return time.Since(start)
}

// writeGo writes the project of writeSynthetic in Go.
func writeGo(root string, nPkgs, nFns int) {
	writeSource(filepath.Join(root, "go.mod"), "module buildbench\n\ngo 1.24\n")
	for k := 0; k < nPkgs; k++ {
		var b strings.Builder
		fmt.Fprintf(&b, "package lib%d\n", k)
		if k > 0 {
			fmt.Fprintf(&b, "\nimport \"buildbench/lib%d\"\n", k-1)
		}
		for i := 0; i < nFns; i++ {
			prev := "x"
			if i > 0 {
				prev = fmt.Sprintf("F%d(x)", (i-1)/2)
			}
			fmt.Fprintf(&b, `
func F%d(x int64) int64 {
	var acc int64 = %s
	v := make([]int64, 0, 8)
	for j := 0; j < %d; j++ {
		jj := int64(j)
		v = append(v, acc*%d+jj)
		if acc%%3 == 0 {
			acc = acc/2 + %d
		} else {
			acc = acc*3 + 1
		}
	}
	var s int64 = 0
	for j := 0; j < len(v); j++ {
		s = s + v[j]
	}
	return acc + s%%1000
}
`, i, prev, 4+i%7, i+3, k)
		}
		top := strings.ReplaceAll(callsFrom(nFns/2, nFns), "f", "F")
		if k > 0 {
			top = fmt.Sprintf("lib%d.Top(%s)", k-1, top)
		}
		fmt.Fprintf(&b, "\nfunc Top(x int64) int64 {\n\treturn %s\n}\n", top)
		writeSource(filepath.Join(root, fmt.Sprintf("lib%d", k), fmt.Sprintf("lib%d.go", k)), b.String())
	}
	writeSource(filepath.Join(root, "app", "main.go"), fmt.Sprintf(
		"package main\n\nimport (\n\t\"buildbench/lib%d\"\n\t\"fmt\"\n)\n\nfunc main() { fmt.Println(lib%d.Top(1)) }\n", nPkgs-1, nPkgs-1))
}

// writeRust writes the project of writeSynthetic in Rust, with a crate for each package.
func writeRust(root string, nPkgs, nFns int) {
	manifest := func(name string, dep int) string {
		text := fmt.Sprintf("[package]\nname = %q\nversion = \"0.1.0\"\nedition = \"2021\"\n\n[dependencies]\n", name)
		if dep >= 0 {
			text += fmt.Sprintf("lib%d = { path = \"../lib%d\" }\n", dep, dep)
		}
		return text
	}
	members := []string{`"app"`}
	for k := 0; k < nPkgs; k++ {
		name := fmt.Sprintf("lib%d", k)
		members = append(members, fmt.Sprintf("%q", name))
		var b strings.Builder
		for i := 0; i < nFns; i++ {
			prev := "x"
			if i > 0 {
				prev = fmt.Sprintf("f%d(x)", (i-1)/2)
			}
			fmt.Fprintf(&b, `
pub fn f%d(x: i64) -> i64 {
    let mut acc: i64 = %s;
    let mut v: Vec<i64> = Vec::with_capacity(8);
    for j in 0..%d {
        let jj: i64 = j as i64;
        v.push(acc * %d + jj);
        if acc %% 3 == 0 {
            acc = acc / 2 + %d;
        } else {
            acc = acc * 3 + 1;
        }
    }
    let mut s: i64 = 0;
    for j in 0..v.len() {
        s = s + v[j];
    }
    return acc + s %% 1000;
}
`, i, prev, 4+i%7, i+3, k)
		}
		top := callsFrom(nFns/2, nFns)
		if k > 0 {
			top = fmt.Sprintf("lib%d::top(%s)", k-1, top)
		}
		fmt.Fprintf(&b, "\npub fn top(x: i64) -> i64 {\n    return %s;\n}\n", top)
		writeSource(filepath.Join(root, name, "src", "lib.rs"), b.String())
		writeSource(filepath.Join(root, name, "Cargo.toml"), manifest(name, k-1))
	}
	writeSource(filepath.Join(root, "Cargo.toml"), fmt.Sprintf("[workspace]\nresolver = \"2\"\nmembers = [%s]\n", strings.Join(members, ", ")))
	writeSource(filepath.Join(root, "app", "Cargo.toml"), manifest("app", nPkgs-1))
	writeSource(filepath.Join(root, "app", "src", "main.rs"), fmt.Sprintf("fn main() {\n    println!(\"{}\", lib%d::top(1));\n}\n", nPkgs-1))
}
