// Command runtimebench compares the run time of equivalent kernels written in Aster (--release),
// C, Go and Rust.
//
// Usage (from the repository root):
//
//	go run ./bench/runtimebench [-runs 5] [kernel ...]
//
// Each kernel lives in bench/testdata/kernels/<name>/ as main.aster, main.c, main.go and main.rs. Languages
// whose toolchain is not installed are skipped. All implementations must print the same output;
// a mismatch is reported as an error so a fast-but-wrong binary can never win.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"time"

	"aster-lang/internal/driver"
)

type impl struct {
	lang  string
	build func(kernelDir, out string) error
}

func main() {
	runs := flag.Int("runs", 5, "timed runs per binary; the best one is reported")
	flag.Parse()

	kernelsRoot := filepath.Join("bench", "testdata", "kernels")
	names := flag.Args()
	if len(names) == 0 {
		entries, err := os.ReadDir(kernelsRoot)
		if err != nil {
			fatal("run from the repository root: %v", err)
		}
		for _, e := range entries {
			if e.IsDir() && e.Name()[0] != '.' {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
	}

	tmp, err := os.MkdirTemp("", "aster-runtimebench-*")
	if err != nil {
		fatal("%v", err)
	}
	defer os.RemoveAll(tmp)

	impls := implementations()
	failed := false
	for _, name := range names {
		dir := filepath.Join(kernelsRoot, name)
		fmt.Printf("\n%s (best of %d)\n", name, *runs)
		var refOut string
		var base time.Duration
		for _, im := range impls {
			out := filepath.Join(tmp, name+"-"+im.lang)
			if err := im.build(dir, out); err != nil {
				if err == errSkip {
					fmt.Printf("  %-6s skipped (toolchain not found)\n", im.lang)
					continue
				}
				fmt.Printf("  %-6s BUILD FAILED: %v\n", im.lang, err)
				failed = true
				continue
			}
			best, stdout, err := timeBinary(out, *runs)
			if err != nil {
				fmt.Printf("  %-6s RUN FAILED: %v\n", im.lang, err)
				failed = true
				continue
			}
			if refOut == "" {
				refOut = stdout
			} else if stdout != refOut {
				fmt.Printf("  %-6s WRONG OUTPUT: got %q, want %q\n", im.lang, stdout, refOut)
				failed = true
				continue
			}
			if base == 0 {
				base = best
			}
			fmt.Printf("  %-6s %8.1f ms   %.2fx of %s\n", im.lang, ms(best), float64(best)/float64(base), impls[0].lang)
		}
	}
	if failed {
		os.Exit(1)
	}
}

var errSkip = fmt.Errorf("skip")

func implementations() []impl {
	return []impl{
		{"aster", func(dir, out string) error {
			abs, err := filepath.Abs(dir)
			if err != nil {
				return err
			}
			_, err = driver.BuildProject(filepath.Dir(abs), filepath.Base(abs), driver.Options{
				Release:  true,
				Output:   out,
				CacheDir: out + ".cache",
			})
			return err
		}},
		{"c", func(dir, out string) error {
			cc := os.Getenv("CC")
			if cc == "" {
				cc = "clang"
			}
			if _, err := exec.LookPath(cc); err != nil {
				return errSkip
			}
			return run(cc, "-std=c11", "-O2", "-flto", "-fwrapv", "-fno-strict-aliasing", filepath.Join(dir, "main.c"), "-o", out)
		}},
		{"go", func(dir, out string) error {
			if _, err := exec.LookPath("go"); err != nil {
				return errSkip
			}
			return run("go", "build", "-o", out, filepath.Join(dir, "main.go"))
		}},
		{"rust", func(dir, out string) error {
			if _, err := exec.LookPath("rustc"); err != nil {
				return errSkip
			}
			return run("rustc", "-O", filepath.Join(dir, "main.rs"), "-o", out)
		}},
	}
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	var buf bytes.Buffer
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%v\n%s", err, buf.String())
	}
	return nil
}

func timeBinary(path string, runs int) (time.Duration, string, error) {
	var best time.Duration
	var stdout string
	for i := 0; i < runs; i++ {
		var out bytes.Buffer
		cmd := exec.Command(path)
		cmd.Stdout = &out
		start := time.Now()
		if err := cmd.Run(); err != nil {
			return 0, "", err
		}
		d := time.Since(start)
		if best == 0 || d < best {
			best = d
		}
		stdout = out.String()
	}
	return best, stdout, nil
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", args...)
	os.Exit(1)
}
