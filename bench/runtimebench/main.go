// Command runtimebench compares the run time of equivalent kernels written in Aster (--release),
// C, Go and Rust.
//
// Usage (from the repository root):
//
//	go run ./bench/runtimebench [-runs 5] [-dev] [-kernels dir] [kernel ...]
//
// With -dev, Aster's dev build (`aster build` without --release) is measured as well, to show what the dev profile
// costs at run time.
//
// The kernels here use only std, so that no other repository can break them. A package measures itself with its own
// kernels, kept in its repository and run from here with -kernels.
//
// Each kernel lives in <kernels>/<name>/ as main.aster, main.c, main.go and main.rs. Languages
// whose toolchain is not installed, or that a kernel has no source for, are skipped. For each it reports the build
// time (one build, from scratch for Aster), the best wall time of the runs, the CPU time and peak memory (RSS) of
// that run. All implementations must print the same output;
// a mismatch is reported as an error so a fast-but-wrong binary can never win.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"aster-lang/internal/driver"
)

type impl struct {
	lang  string
	src   string
	build func(kernelDir, out string) error
}

// result is one binary's best run.
type result struct {
	wall, cpu time.Duration
	rssBytes  int64
	stdout    string
}

func main() {
	runs := flag.Int("runs", 5, "timed runs per binary; the best one is reported")
	dev := flag.Bool("dev", false, "also measure Aster's dev build")
	kernelsRoot := flag.String("kernels", filepath.Join("bench", "testdata", "kernels"), "directory with one subdirectory per kernel")
	flag.Parse()

	names := flag.Args()
	if len(names) == 0 {
		var err error
		if names, err = kernelNames(*kernelsRoot); err != nil {
			fatal("%v (run from the repository root, or say where the kernels are with -kernels)", err)
		}
	}

	tmp, err := os.MkdirTemp("", "aster-runtimebench-*")
	if err != nil {
		fatal("%v", err)
	}
	defer os.RemoveAll(tmp)

	impls := implementations(*dev)
	failed := false
	for _, name := range names {
		dir := filepath.Join(*kernelsRoot, name)
		fmt.Printf("\n%s (best of %d)\n", name, *runs)
		fmt.Printf("  %-6s %10s %10s %10s %10s %8s\n", "", "build", "run", "cpu", "peak RSS", "run vs")
		var refOut string
		var base time.Duration
		for _, im := range impls {
			out := filepath.Join(tmp, name+"-"+im.lang)
			if _, err := os.Stat(filepath.Join(dir, im.src)); err != nil {
				fmt.Printf("  %-6s skipped (no %s)\n", im.lang, im.src)
				continue
			}
			buildStart := time.Now()
			err := im.build(dir, out)
			buildTime := time.Since(buildStart)
			if err != nil {
				if err == errSkip {
					fmt.Printf("  %-6s skipped (toolchain not found)\n", im.lang)
					continue
				}
				fmt.Printf("  %-6s BUILD FAILED: %v\n", im.lang, err)
				failed = true
				continue
			}
			best, err := timeBinary(out, *runs)
			if err != nil {
				fmt.Printf("  %-6s RUN FAILED: %v\n", im.lang, err)
				failed = true
				continue
			}
			if refOut == "" {
				refOut = best.stdout
			} else if best.stdout != refOut {
				fmt.Printf("  %-6s WRONG OUTPUT: got %q, want %q\n", im.lang, best.stdout, refOut)
				failed = true
				continue
			}
			if base == 0 {
				base = best.wall
			}
			fmt.Printf("  %-6s %7.0f ms %7.1f ms %7.1f ms %7.1f MB %7.2fx\n", im.lang, ms(buildTime), ms(best.wall), ms(best.cpu),
				float64(best.rssBytes)/(1<<20), float64(best.wall)/float64(base))
		}
	}
	if failed {
		os.Exit(1)
	}
}

// kernelNames lists the kernels in root, in alphabetical order.
func kernelNames(root string) ([]string, error) {
	entries, err := os.ReadDir(root) // sorted by name
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && e.Name()[0] != '.' {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no kernels in %s", root)
	}
	return names, nil
}

var errSkip = fmt.Errorf("skip")

// asterImpl builds a kernel from scratch, std included, in the release or dev profile.
func asterImpl(lang string, release bool) impl {
	return impl{lang, "main.aster", func(dir, out string) error {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		_, err = driver.BuildFile(filepath.Join(abs, "main.aster"), driver.Options{
			Release:  release,
			Output:   out,
			CacheDir: out + ".cache",
		})
		return err
	}}
}

func implementations(dev bool) []impl {
	impls := []impl{asterImpl("aster", true)}
	if dev {
		impls = append(impls, asterImpl("a-dev", false))
	}
	return append(impls, []impl{
		{"c", "main.c", func(dir, out string) error {
			cc := os.Getenv("CC")
			if cc == "" {
				cc = "clang"
			}
			if _, err := exec.LookPath(cc); err != nil {
				return errSkip
			}
			return run(cc, "-std=c11", "-O2", "-flto", "-fwrapv", "-fno-strict-aliasing", filepath.Join(dir, "main.c"), "-o", out)
		}},
		{"go", "main.go", func(dir, out string) error {
			if _, err := exec.LookPath("go"); err != nil {
				return errSkip
			}
			return run("go", "build", "-o", out, filepath.Join(dir, "main.go"))
		}},
		{"rust", "main.rs", func(dir, out string) error {
			if _, err := exec.LookPath("rustc"); err != nil {
				return errSkip
			}
			return run("rustc", "-O", filepath.Join(dir, "main.rs"), "-o", out)
		}},
	}...)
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

func timeBinary(path string, runs int) (result, error) {
	var best result
	for i := 0; i < runs; i++ {
		var out bytes.Buffer
		cmd := exec.Command(path)
		cmd.Stdout = &out
		start := time.Now()
		if err := cmd.Run(); err != nil {
			return result{}, err
		}
		d := time.Since(start)
		if best.wall == 0 || d < best.wall {
			best = result{wall: d, cpu: cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime(), stdout: out.String()}
			if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
				best.rssBytes = ru.Maxrss // bytes on macOS
				if runtime.GOOS != "darwin" {
					best.rssBytes *= 1024 // kilobytes on Linux
				}
			}
		}
	}
	return best, nil
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", args...)
	os.Exit(1)
}
