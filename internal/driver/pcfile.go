package driver

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"aster-lang/internal/pkg"
)

// Installed C libraries describe themselves in .pc files, which pkg-config reads. This reads them on a machine that has
// no pkg-config.

// errNoPC says that no .pc file describes a library.
var errNoPC = errors.New("no .pc file")

// pcFile is what a library's .pc file says.
type pcFile struct {
	version      string
	cflags, libs []string
	requires     []pcRequirement // the libraries that this one needs
	private      []pcRequirement // those that only its headers and its own code need
}

// pcRequirement is an entry of a .pc file's Requires. Without a version, op is "".
type pcRequirement struct {
	name, op, version string
}

func (r pcRequirement) allows(version string) bool {
	c := compareVersions(version, r.version)
	switch r.op {
	case "=":
		return c == 0
	case "!=":
		return c != 0
	case "<":
		return c < 0
	case "<=":
		return c <= 0
	case ">":
		return c > 0
	case ">=":
		return c >= 0
	}
	return true
}

// debianTriplet names the directories in which Debian and its relatives keep libraries of this CPU,
// or "" if this GOARCH has no known Debian multiarch triplet.
func debianTriplet() string {
	cpu := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if cpu == "" {
		return ""
	}
	return cpu + "-linux-gnu"
}

// pcDirs lists the directories that may hold .pc files, first the ones to prefer. The variables are pkg-config's.
func pcDirs() []string {
	dirs := filepath.SplitList(os.Getenv("PKG_CONFIG_PATH"))
	if only, ok := os.LookupEnv("PKG_CONFIG_LIBDIR"); ok {
		return append(dirs, filepath.SplitList(only)...)
	}
	prefixes := []string{"/usr/local", "/usr"}
	var subdirs []string
	if t := debianTriplet(); t != "" {
		subdirs = append(subdirs, "lib/"+t)
	}
	subdirs = append(subdirs, "lib64", "lib", "share")
	if runtime.GOOS == "darwin" {
		prefixes = []string{"/opt/homebrew", "/usr/local", "/usr"}
		subdirs = []string{"lib", "share"}
	}
	for _, prefix := range prefixes {
		for _, sub := range subdirs {
			dirs = append(dirs, filepath.Join(prefix, sub, "pkgconfig"))
		}
	}
	return dirs
}

// readPC returns the flags for lib and for what it requires, as pkg-config would. The error is errNoPC if no .pc file
// in dirs describes lib itself.
func readPC(lib pkg.CLibrary, dirs []string) (cLib, error) {
	files := make(map[string]*pcFile)
	load := func(name string) (*pcFile, error) {
		if f, ok := files[name]; ok {
			return f, nil
		}
		for _, dir := range dirs {
			// Homebrew links to the files. A path in one can start from where the file really is.
			file, err := filepath.EvalSymlinks(filepath.Join(dir, name+".pc"))
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			data, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			f, err := parsePC(string(data), filepath.Dir(file))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", file, err)
			}
			files[name] = f
			return f, nil
		}
		return nil, errNoPC
	}

	root, err := load(lib.Name)
	if err != nil {
		return cLib{}, err
	}
	if lib.MinVersion != "" && compareVersions(root.version, lib.MinVersion) < 0 ||
		lib.BelowVersion != "" && compareVersions(root.version, lib.BelowVersion) >= 0 {
		return cLib{}, fmt.Errorf("C library %s is needed, found %s", lib.Requirement(), root.version)
	}

	// A library's flags come before those of what it requires. Private requirements count only for compiling.
	walk := func(private bool) ([]*pcFile, error) {
		var out []*pcFile // in reverse
		seen := make(map[string]bool)
		var visit func(name string) error
		visit = func(name string) error {
			if seen[name] {
				return nil
			}
			seen[name] = true
			f := files[name]
			needs := f.requires
			if private {
				needs = slices.Concat(f.requires, f.private)
			}
			for _, need := range slices.Backward(needs) {
				dep, err := load(need.name)
				if errors.Is(err, errNoPC) {
					return fmt.Errorf("C library %s needs %s, which is not installed (found no %s.pc)", name, need.name, need.name)
				}
				if err != nil {
					return err
				}
				if !need.allows(dep.version) {
					return fmt.Errorf("C library %s needs %s %s %s, found %s", name, need.name, need.op, need.version, dep.version)
				}
				if err := visit(need.name); err != nil {
					return err
				}
			}
			out = append(out, f)
			return nil
		}
		err := visit(lib.Name)
		slices.Reverse(out)
		return out, err
	}
	var flags cLib
	forCompiling, err := walk(true)
	if err != nil {
		return cLib{}, err
	}
	for _, f := range forCompiling {
		flags.cflags = append(flags.cflags, f.cflags...)
	}
	forLinking, err := walk(false)
	if err != nil {
		return cLib{}, err
	}
	for _, f := range forLinking {
		flags.ldflags = append(flags.ldflags, f.libs...)
	}
	return flags, nil
}

// parsePC reads the text of a .pc file, which is in dir.
func parsePC(text, dir string) (*pcFile, error) {
	vars := map[string]string{"pcfiledir": dir, "pc_sysrootdir": "/"}
	f := &pcFile{}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\\\n", " ")
	for line := range strings.SplitSeq(text, "\n") {
		line, _, _ = strings.Cut(line, "#")
		i := strings.IndexAny(line, ":=")
		if i < 0 {
			continue
		}
		key := strings.TrimSpace(line[:i])
		value, err := expandPC(strings.TrimSpace(line[i+1:]), vars)
		if err != nil {
			return nil, err
		}
		if line[i] == '=' {
			vars[key] = value
			continue
		}
		switch key {
		case "Version":
			f.version = value
		case "Cflags", "CFlags":
			f.cflags = withoutSystemDirs(splitShell(value))
		case "Libs":
			f.libs = withoutSystemDirs(splitShell(value))
		case "Requires":
			f.requires = parseRequires(value)
		case "Requires.private":
			f.private = parseRequires(value)
		}
	}
	return f, nil
}

// expandPC replaces each ${name} in s with the variable's value, and $$ with a dollar sign.
func expandPC(s string, vars map[string]string) (string, error) {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '$' || i+1 == len(s) {
			out.WriteByte(s[i])
			continue
		}
		switch s[i+1] {
		case '$':
			out.WriteByte('$')
			i++
		case '{':
			name, _, ok := strings.Cut(s[i+2:], "}")
			value, known := vars[name]
			if !ok || !known {
				return "", fmt.Errorf("unknown variable in %q", s)
			}
			out.WriteString(value)
			i += len("${}") + len(name) - 1
		default:
			out.WriteByte('$')
		}
	}
	return out.String(), nil
}

// parseRequires reads a list such as "libcrypto, zlib >= 1.2.3 libfoo", in which commas are optional.
func parseRequires(s string) []pcRequirement {
	var out []pcRequirement
	words := strings.Fields(strings.ReplaceAll(s, ",", " "))
	for i := 0; i < len(words); i++ {
		need := pcRequirement{name: words[i]}
		if i+2 < len(words) && strings.Trim(words[i+1], "<>=!") == "" {
			need.op, need.version = words[i+1], words[i+2]
			i += 2
		}
		out = append(out, need)
	}
	return out
}

// withoutSystemDirs drops -I and -L for the directories that compilers and linkers search anyway. Naming them would move
// them ahead of others, which breaks headers that include the next one of their own name.
func withoutSystemDirs(flags []string) []string {
	system := []string{"-I/usr/include", "-L/usr/lib", "-L/usr/lib64", "-L/lib", "-L/lib64"}
	if t := debianTriplet(); t != "" {
		system = append(system, "-L/usr/lib/"+t, "-L/lib/"+t)
	}
	return slices.DeleteFunc(flags, func(flag string) bool {
		return len(flag) > 2 && slices.Contains(system, flag[:2]+filepath.Clean(flag[2:]))
	})
}

// splitShell splits s into words as a shell does: at spaces, except in quotes or after a backslash.
func splitShell(s string) []string {
	var out []string
	var cur strings.Builder
	inWord := false
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '\\' && quote != '\'' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
			inWord = true
		case quote != 0 && ch == quote:
			quote = 0
		case quote == 0 && (ch == '"' || ch == '\''):
			quote, inWord = ch, true
		case quote == 0 && (ch == ' ' || ch == '\t'):
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteByte(ch)
			inWord = true
		}
	}
	if inWord {
		out = append(out, cur.String())
	}
	return out
}

// compareVersions orders versions as pkg-config does: by runs of digits, as numbers, and runs of letters, as text. What
// separates the runs does not matter, and a version that goes on after an equal start is the newer one.
func compareVersions(a, b string) int {
	isDigit := func(r rune) bool { return r >= '0' && r <= '9' }
	isLetter := func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }
	separator := func(r rune) bool { return !isDigit(r) && !isLetter(r) }
	run := func(s string, in func(rune) bool) (string, string) {
		rest := strings.TrimLeftFunc(s, in)
		return s[:len(s)-len(rest)], rest
	}
	for {
		a, b = strings.TrimLeftFunc(a, separator), strings.TrimLeftFunc(b, separator)
		if a == "" || b == "" {
			return min(len(a), 1) - min(len(b), 1)
		}
		kind := isLetter
		if isDigit(rune(a[0])) {
			kind = isDigit
		}
		var x, y string
		x, a = run(a, kind)
		y, b = run(b, kind)
		numbers := isDigit(rune(x[0]))
		if y == "" { // a number is newer than text
			if numbers {
				return 1
			}
			return -1
		}
		if numbers {
			x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")
			if len(x) != len(y) {
				return min(max(len(x)-len(y), -1), 1)
			}
		}
		if c := strings.Compare(x, y); c != 0 {
			return c
		}
	}
}
