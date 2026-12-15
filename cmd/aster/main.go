package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"aster-lang/internal/driver"
)

func usage() {
	fmt.Fprintf(os.Stderr, "Usage:\n")
	fmt.Fprintf(os.Stderr, "  aster build <file.aster|pkg-dir> [-o <output>] [--release] [--cc=clang|tcc]\n")
	fmt.Fprintf(os.Stderr, "  aster run   <file.aster|pkg-dir> [--release] [--cc=clang|tcc]\n")
	fmt.Fprintf(os.Stderr, "  aster check <file.aster|pkg-dir>\n")
}

func main() {
	if len(os.Args) < 3 {
		usage()
		os.Exit(2)
	}

	cmd := os.Args[1]
	target := os.Args[2]
	opts := driver.Options{}

	for i := 3; i < len(os.Args); i++ {
		arg := os.Args[i]
		switch {
		case arg == "--release":
			opts.Release = true
		case strings.HasPrefix(arg, "--cc="):
			opts.CC = strings.TrimPrefix(arg, "--cc=")
		case arg == "--cc":
			if i+1 >= len(os.Args) {
				fmt.Fprintln(os.Stderr, "error: --cc requires an argument")
				os.Exit(2)
			}
			i++
			opts.CC = os.Args[i]
		case arg == "-o":
			if i+1 >= len(os.Args) {
				fmt.Fprintln(os.Stderr, "error: -o requires an argument")
				os.Exit(2)
			}
			i++
			opts.Output = os.Args[i]
		default:
			fmt.Fprintf(os.Stderr, "error: unknown flag %q\n", arg)
			os.Exit(2)
		}
	}

	info, statErr := os.Stat(target)
	isDir := statErr == nil && info.IsDir()

	switch cmd {
	case "check":
		var err error
		if isDir {
			absDir, _ := filepath.Abs(target)
			err = driver.CheckProject(filepath.Dir(absDir), filepath.Base(absDir), opts)
		} else {
			err = driver.CheckFile(target, opts)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, strings.TrimRight(err.Error(), "\n"))
			os.Exit(1)
		}

	case "build":
		if isDir {
			absDir, _ := filepath.Abs(target)
			rootDir := filepath.Dir(absDir)
			entryPkg := filepath.Base(absDir)
			if _, err := driver.BuildProject(rootDir, entryPkg, opts); err != nil {
				fmt.Fprintf(os.Stderr, "%v\n", err)
				os.Exit(1)
			}
		} else {
			if _, err := driver.BuildFile(target, opts); err != nil {
				fmt.Fprintf(os.Stderr, "%v\n", err)
				os.Exit(1)
			}
		}

	case "run":
		if isDir {
			tmpDir, err := os.MkdirTemp("", "aster-run-*")
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			defer os.RemoveAll(tmpDir)
			opts.Output = filepath.Join(tmpDir, "app")
			absDir, _ := filepath.Abs(target)
			rep, err := driver.BuildProject(filepath.Dir(absDir), filepath.Base(absDir), opts)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%v\n", err)
				os.Exit(1)
			}
			c := exec.Command(rep.OutputBin)
			c.Stdout = os.Stdout
			c.Stderr = os.Stderr
			c.Stdin = os.Stdin
			if err := c.Run(); err != nil {
				if exitErr, ok := err.(*exec.ExitError); ok {
					os.Exit(exitErr.ExitCode())
				}
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
		} else {
			code, err := driver.RunFile(target, opts)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%v\n", err)
				os.Exit(1)
			}
			os.Exit(code)
		}

	default:
		usage()
		os.Exit(2)
	}
}
