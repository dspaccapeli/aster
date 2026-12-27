package main

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"aster-lang/internal/asterfmt"
)

func runFmtCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var check, listOnly, toStdout bool
	var targets []string

	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			usage(stdout)
			return 0
		case "--check":
			check = true
		case "-l", "--list":
			listOnly = true
		case "--stdout":
			toStdout = true
		default:
			if strings.HasPrefix(arg, "-") && arg != "-" {
				fmt.Fprintf(stderr, "error: unknown flag %q for \"fmt\"\n", arg)
				return 2
			}
			targets = append(targets, arg)
		}
	}

	if len(targets) == 0 {
		targets = []string{"."}
	}

	// Single "-" reads from stdin and writes formatted source to stdout.
	if len(targets) == 1 && targets[0] == "-" {
		src, err := io.ReadAll(stdin)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		out, err := asterfmt.FormatFile("<stdin>", src)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if check {
			if !bytes.Equal(src, out) {
				fmt.Fprintln(stdout, "<stdin>")
				return 1
			}
			return 0
		}
		_, _ = stdout.Write(out)
		return 0
	}

	files, err := collectFmtFiles(targets)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if toStdout && len(files) != 1 {
		fmt.Fprintln(stderr, "error: --stdout requires exactly one file")
		return 2
	}

	exitCode := 0
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			exitCode = 1
			continue
		}
		out, err := asterfmt.FormatFile(path, src)
		if err != nil {
			fmt.Fprintln(stderr, err)
			exitCode = 1
			continue
		}
		if toStdout {
			_, _ = stdout.Write(out)
			continue
		}
		changed := !bytes.Equal(src, out)
		if check {
			if changed {
				fmt.Fprintln(stdout, path)
				exitCode = 1
			}
			continue
		}
		if listOnly {
			if changed {
				fmt.Fprintln(stdout, path)
			}
			continue
		}
		if changed {
			info, statErr := os.Stat(path)
			mode := fs.FileMode(0o644)
			if statErr == nil {
				mode = info.Mode().Perm()
			}
			if err := os.WriteFile(path, out, mode); err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				exitCode = 1
			}
		}
	}
	return exitCode
}

func collectFmtFiles(targets []string) ([]string, error) {
	seen := make(map[string]bool)
	var files []string

	addFile := func(p string) {
		clean := filepath.Clean(p)
		if !seen[clean] {
			seen[clean] = true
			files = append(files, clean)
		}
	}

	for _, t := range targets {
		recursive := false
		if t == "./..." || t == "..." {
			t = "."
			recursive = true
		} else if strings.HasSuffix(t, "/...") {
			t = strings.TrimSuffix(t, "/...")
			if t == "" {
				t = "."
			}
			recursive = true
		}

		info, err := os.Stat(t)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			addFile(t)
			continue
		}
		if !recursive {
			entries, err := os.ReadDir(t)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(e.Name(), ".aster") {
					addFile(filepath.Join(t, e.Name()))
				}
			}
			continue
		}
		err = filepath.WalkDir(t, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				name := d.Name()
				if path != t && (strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(path, ".aster") {
				addFile(path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(files)
	return files, nil
}
