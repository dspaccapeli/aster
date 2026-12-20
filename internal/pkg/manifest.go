package pkg

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	ManifestFile = "aster.pkg"
	LockFile     = "aster.lock"
)

// Manifest is a parsed aster.pkg file.
type Manifest struct {
	Name        string
	Dir         string             // directory containing aster.pkg
	Deps        map[string]DepSpec // "@org/pkg" -> source spec
	AllowUnsafe []string           // "@org/pkg" entries allowed to use unsafe / extern "C" / *.c / link
	Link        []CLibrary         // installed C libraries this project's packages call
	Headers     []string           // C headers that declare the functions they call
}

// CLibrary is an entry of `link`: an installed C library, by its pkg-config or -l name.
type CLibrary struct {
	Name         string
	MinVersion   string // the oldest version that will do, or ""
	BelowVersion string // the version from which on none will do, or ""
}

func (l CLibrary) String() string {
	var limits []string
	if l.MinVersion != "" {
		limits = append(limits, ">= "+l.MinVersion)
	}
	if l.BelowVersion != "" {
		limits = append(limits, "< "+l.BelowVersion)
	}
	return strings.TrimSpace(l.Name + " " + strings.Join(limits, ", "))
}

// DepSpec describes where an external @org/pkg dependency comes from.
type DepSpec struct {
	Path string // local filesystem path (relative to Manifest.Dir if not absolute)
	Git  string // git repository URL or path
	Tag  string // git tag / ref
	Rev  string // exact git commit SHA
	URL  string // tarball (.tar.gz) URL
}

// Lockfile is a parsed aster.lock file pinning every direct and transitive remote dependency.
type Lockfile struct {
	Packages map[string]LockedDep
}

// LockedDep is one pinned entry in aster.lock.
type LockedDep struct {
	Source string // "git+<url>#<ref>" or "url+<url>"
	Rev    string // resolved git commit hash, when Source is git+
	SHA256 string // deterministic directory tree SHA-256 (hex)
}

// AllowUnsafeSet returns the root manifest's allow_unsafe list as a lookup set.
func (m *Manifest) AllowUnsafeSet() map[string]bool {
	if m == nil {
		return nil
	}
	out := make(map[string]bool, len(m.AllowUnsafe))
	for _, name := range m.AllowUnsafe {
		out[name] = true
	}
	return out
}

// ValidateScopedName checks that name has the form "@org/pkg" with safe identifier segments.
func ValidateScopedName(name string) error {
	if !strings.HasPrefix(name, "@") {
		return fmt.Errorf("scoped dependency %q must start with '@'", name)
	}
	parts := strings.Split(name[1:], "/")
	if len(parts) != 2 || !isSafeSegment(parts[0]) || !isSafeSegment(parts[1]) {
		return fmt.Errorf("invalid scoped dependency name %q (expected @org/name)", name)
	}
	return nil
}

// SplitScopedImport splits "@org/pkg" or "@org/pkg/sub/path" into (depName, subPath, ok).
func SplitScopedImport(impPath string) (depName, subPath string, ok bool) {
	if !strings.HasPrefix(impPath, "@") {
		return "", "", false
	}
	parts := strings.Split(impPath[1:], "/")
	if len(parts) < 2 || !isSafeSegment(parts[0]) || !isSafeSegment(parts[1]) {
		return "", "", false
	}
	for _, seg := range parts[2:] {
		if !isSafeSegment(seg) {
			return "", "", false
		}
	}
	depName = "@" + parts[0] + "/" + parts[1]
	if len(parts) > 2 {
		subPath = strings.Join(parts[2:], "/")
	}
	return depName, subPath, true
}

// parseCLibrary parses a name and, optionally, the versions that will do: "openssl >= 3.0, < 4". The name and versions
// become arguments of pkg-config, and the name one of the linker too, so nothing that either could read as an option or a
// path may pass.
func parseCLibrary(s string) (CLibrary, error) {
	invalid := fmt.Errorf("invalid C library %q (expected a plain name, without -l or a path, and optionally versions, such as \"sqlite3\" or \"openssl >= 3.0, < 4\")", s)
	name, limits := s, ""
	if i := strings.IndexAny(s, "<>"); i >= 0 {
		name, limits = s[:i], s[i:]
	}
	lib := CLibrary{Name: strings.TrimSpace(name)}
	if !isPlainWord(lib.Name) {
		return CLibrary{}, invalid
	}
	if limits == "" {
		return lib, nil
	}
	for _, limit := range strings.Split(limits, ",") {
		limit = strings.TrimSpace(limit)
		field := &lib.MinVersion
		version, ok := strings.CutPrefix(limit, ">=")
		if !ok {
			field = &lib.BelowVersion
			version, ok = strings.CutPrefix(limit, "<")
		}
		version = strings.TrimSpace(version)
		if !ok || !isPlainWord(version) || *field != "" {
			return CLibrary{}, invalid
		}
		*field = version
	}
	return lib, nil
}

// isPlainWord reports whether s is made of letters, digits and "_-+.", and starts with a letter or digit.
func isPlainWord(s string) bool {
	for i := 0; i < len(s); i++ {
		ch := s[i]
		alnum := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
		if !alnum && (i == 0 || !strings.ContainsRune("_-+.", rune(ch))) {
			return false
		}
	}
	return s != ""
}

// isHeaderName reports whether s is a relative path of plain words, so that it can be written into an #include.
func isHeaderName(s string) bool {
	for _, part := range strings.Split(s, "/") {
		if !isPlainWord(part) {
			return false
		}
	}
	return true
}

func isSafeSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		ok := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-'
		if !ok || (i == 0 && (ch == '_' || ch == '-')) {
			return false
		}
	}
	return true
}

// FindProjectRoot walks up from startDir looking for aster.pkg.
func FindProjectRoot(startDir string) (string, bool) {
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return "", false
	}
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		dir = filepath.Dir(dir)
	}
	for {
		if info, err := os.Stat(filepath.Join(dir, ManifestFile)); err == nil && !info.IsDir() {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// GlobalCacheDir returns the machine-wide Aster cache directory ($ASTER_CACHE_DIR or <UserCacheDir>/aster).
func GlobalCacheDir() (string, error) {
	if env := os.Getenv("ASTER_CACHE_DIR"); env != "" {
		return filepath.Abs(env)
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locate user cache directory: %w", err)
	}
	return filepath.Join(base, "aster"), nil
}

// LoadManifest reads and parses aster.pkg from dir.
func LoadManifest(dir string) (*Manifest, error) {
	p := filepath.Join(dir, ManifestFile)
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return ParseManifest(data, dir)
}

// ParseManifest parses an aster.pkg file.
func ParseManifest(data []byte, dir string) (*Manifest, error) {
	m := &Manifest{
		Dir:  dir,
		Deps: make(map[string]DepSpec),
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	section := ""
	for i := 0; i < len(lines); i++ {
		lineNo := i + 1
		line := strings.TrimSpace(stripComment(lines[i]))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			if section != "deps" {
				return nil, fmt.Errorf("aster.pkg:%d: unknown section [%s]", lineNo, section)
			}
			continue
		}
		eq := indexOutsideQuotes(line, '=')
		if eq < 0 {
			return nil, fmt.Errorf("aster.pkg:%d: expected key = value", lineNo)
		}
		rawKey := strings.TrimSpace(line[:eq])
		rawVal := strings.TrimSpace(line[eq+1:])

		// Allow multi-line arrays (e.g. allow_unsafe = [\n ...\n]).
		if strings.HasPrefix(rawVal, "[") && !strings.HasSuffix(rawVal, "]") {
			var sb strings.Builder
			sb.WriteString(rawVal)
			closed := false
			for i+1 < len(lines) {
				i++
				next := strings.TrimSpace(stripComment(lines[i]))
				if next == "" {
					continue
				}
				sb.WriteByte(' ')
				sb.WriteString(next)
				if strings.HasSuffix(next, "]") {
					closed = true
					break
				}
			}
			if !closed {
				return nil, fmt.Errorf("aster.pkg:%d: unterminated array", lineNo)
			}
			rawVal = sb.String()
		}

		switch section {
		case "":
			switch rawKey {
			case "name":
				v, err := parseQuotedString(rawVal)
				if err != nil {
					return nil, fmt.Errorf("aster.pkg:%d: name: %w", lineNo, err)
				}
				m.Name = v
			case "allow_unsafe":
				items, err := parseStringArray(rawVal)
				if err != nil {
					return nil, fmt.Errorf("aster.pkg:%d: allow_unsafe: %w", lineNo, err)
				}
				for _, item := range items {
					if err := ValidateScopedName(item); err != nil {
						return nil, fmt.Errorf("aster.pkg:%d: allow_unsafe: %w", lineNo, err)
					}
				}
				m.AllowUnsafe = append(m.AllowUnsafe, items...)
			case "link":
				items, err := parseStringArray(rawVal)
				if err != nil {
					return nil, fmt.Errorf("aster.pkg:%d: link: %w", lineNo, err)
				}
				for _, item := range items {
					lib, err := parseCLibrary(item)
					if err != nil {
						return nil, fmt.Errorf("aster.pkg:%d: link: %w", lineNo, err)
					}
					m.Link = append(m.Link, lib)
				}
			case "headers":
				items, err := parseStringArray(rawVal)
				if err != nil {
					return nil, fmt.Errorf("aster.pkg:%d: headers: %w", lineNo, err)
				}
				for _, item := range items {
					if !isHeaderName(item) {
						return nil, fmt.Errorf("aster.pkg:%d: headers: invalid C header %q (expected a name as in #include <...>, such as \"curl/curl.h\")", lineNo, item)
					}
				}
				m.Headers = append(m.Headers, items...)
			default:
				return nil, fmt.Errorf("aster.pkg:%d: unknown key %q", lineNo, rawKey)
			}
		case "deps":
			depName, err := parseQuotedString(rawKey)
			if err != nil {
				return nil, fmt.Errorf("aster.pkg:%d: dependency name must be a quoted \"@org/pkg\" string: %w", lineNo, err)
			}
			if err := ValidateScopedName(depName); err != nil {
				return nil, fmt.Errorf("aster.pkg:%d: %w", lineNo, err)
			}
			if _, dup := m.Deps[depName]; dup {
				return nil, fmt.Errorf("aster.pkg:%d: duplicate dependency %q", lineNo, depName)
			}
			spec, err := parseDepSpec(rawVal)
			if err != nil {
				return nil, fmt.Errorf("aster.pkg:%d: %s: %w", lineNo, depName, err)
			}
			m.Deps[depName] = spec
		}
	}
	return m, nil
}

func parseDepSpec(raw string) (DepSpec, error) {
	if !strings.HasPrefix(raw, "{") || !strings.HasSuffix(raw, "}") {
		return DepSpec{}, fmt.Errorf("expected inline table { ... }")
	}
	inner := strings.TrimSpace(raw[1 : len(raw)-1])
	if inner == "" {
		return DepSpec{}, fmt.Errorf("empty dependency spec")
	}
	var spec DepSpec
	for _, field := range splitOutsideQuotes(inner, ',') {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		eq := indexOutsideQuotes(field, '=')
		if eq < 0 {
			return DepSpec{}, fmt.Errorf("expected key = \"value\" in %q", field)
		}
		k := strings.TrimSpace(field[:eq])
		v, err := parseQuotedString(strings.TrimSpace(field[eq+1:]))
		if err != nil {
			return DepSpec{}, fmt.Errorf("%s: %w", k, err)
		}
		switch k {
		case "path":
			spec.Path = v
		case "git":
			spec.Git = v
		case "tag":
			spec.Tag = v
		case "rev":
			spec.Rev = v
		case "url":
			spec.URL = v
		default:
			return DepSpec{}, fmt.Errorf("unknown dependency field %q", k)
		}
	}
	sources := 0
	if spec.Path != "" {
		sources++
	}
	if spec.Git != "" {
		sources++
	}
	if spec.URL != "" {
		sources++
	}
	if sources != 1 {
		return DepSpec{}, fmt.Errorf("must specify exactly one of path, git, or url")
	}
	if spec.Git == "" && (spec.Tag != "" || spec.Rev != "") {
		return DepSpec{}, fmt.Errorf("tag/rev are only valid with git")
	}
	if spec.Git != "" && spec.Tag == "" && spec.Rev == "" {
		return DepSpec{}, fmt.Errorf("git dependency must specify tag or rev")
	}
	if spec.Tag != "" && spec.Rev != "" {
		return DepSpec{}, fmt.Errorf("git dependency cannot specify both tag and rev")
	}
	return spec, nil
}

// LoadLockfile reads and parses aster.lock from dir. If aster.lock does not exist, returns an empty Lockfile and os.ErrNotExist.
func LoadLockfile(dir string) (*Lockfile, error) {
	p := filepath.Join(dir, LockFile)
	data, err := os.ReadFile(p)
	if err != nil {
		return &Lockfile{Packages: make(map[string]LockedDep)}, err
	}
	return ParseLockfile(data)
}

// ParseLockfile parses an aster.lock file.
func ParseLockfile(data []byte) (*Lockfile, error) {
	lf := &Lockfile{Packages: make(map[string]LockedDep)}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	curPkg := ""
	for i, rawLine := range lines {
		lineNo := i + 1
		line := strings.TrimSpace(stripComment(rawLine))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			hdr := strings.TrimSpace(line[1 : len(line)-1])
			if !strings.HasPrefix(hdr, "pkg.") {
				return nil, fmt.Errorf("aster.lock:%d: unknown section [%s]", lineNo, hdr)
			}
			name, err := parseQuotedString(strings.TrimSpace(strings.TrimPrefix(hdr, "pkg.")))
			if err != nil {
				return nil, fmt.Errorf("aster.lock:%d: invalid package header: %w", lineNo, err)
			}
			if err := ValidateScopedName(name); err != nil {
				return nil, fmt.Errorf("aster.lock:%d: %w", lineNo, err)
			}
			curPkg = name
			continue
		}
		if curPkg == "" {
			return nil, fmt.Errorf("aster.lock:%d: key outside [pkg.\"...\"] section", lineNo)
		}
		eq := indexOutsideQuotes(line, '=')
		if eq < 0 {
			return nil, fmt.Errorf("aster.lock:%d: expected key = value", lineNo)
		}
		k := strings.TrimSpace(line[:eq])
		v, err := parseQuotedString(strings.TrimSpace(line[eq+1:]))
		if err != nil {
			return nil, fmt.Errorf("aster.lock:%d: %s: %w", lineNo, k, err)
		}
		entry := lf.Packages[curPkg]
		switch k {
		case "source":
			entry.Source = v
		case "rev":
			entry.Rev = v
		case "sha256":
			entry.SHA256 = v
		default:
			return nil, fmt.Errorf("aster.lock:%d: unknown key %q", lineNo, k)
		}
		lf.Packages[curPkg] = entry
	}
	return lf, nil
}

// FormatLockfile renders a Lockfile deterministically.
func FormatLockfile(lf *Lockfile) []byte {
	var sb strings.Builder
	sb.WriteString("# Managed by `aster fetch`. Do not edit by hand.\n")
	names := make([]string, 0, len(lf.Packages))
	for name := range lf.Packages {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		e := lf.Packages[name]
		fmt.Fprintf(&sb, "\n[pkg.%s]\n", strconv.Quote(name))
		fmt.Fprintf(&sb, "source = %s\n", strconv.Quote(e.Source))
		if e.Rev != "" {
			fmt.Fprintf(&sb, "rev = %s\n", strconv.Quote(e.Rev))
		}
		fmt.Fprintf(&sb, "sha256 = %s\n", strconv.Quote(e.SHA256))
	}
	return []byte(sb.String())
}

// HashDir computes a deterministic SHA-256 over all regular files in dir, ignoring VCS/cache directories.
func HashDir(dir string) (string, error) {
	var rels []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == ".aster-cache" || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if name == ".DS_Store" || !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rels = append(rels, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(rels)
	h := sha256.New()
	for _, rel := range rels {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", rel, len(data))
		h.Write(data)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func stripComment(line string) string {
	if i := indexOutsideQuotes(line, '#'); i >= 0 {
		return line[:i]
	}
	return line
}

func indexOutsideQuotes(s string, target byte) int {
	inStr := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && inStr {
			escaped = true
			continue
		}
		if ch == '"' {
			inStr = !inStr
			continue
		}
		if ch == target && !inStr {
			return i
		}
	}
	return -1
}

func splitOutsideQuotes(s string, sep byte) []string {
	var parts []string
	for {
		i := indexOutsideQuotes(s, sep)
		if i < 0 {
			return append(parts, s)
		}
		parts = append(parts, s[:i])
		s = s[i+1:]
	}
}

func parseQuotedString(s string) (string, error) {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return "", fmt.Errorf("expected quoted string, got %q", s)
	}
	return strconv.Unquote(s)
}

func parseStringArray(s string) ([]string, error) {
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil, fmt.Errorf("expected [...] array")
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil, nil
	}
	var out []string
	for _, part := range splitOutsideQuotes(inner, ',') {
		part = strings.TrimSpace(part)
		if part == "" {
			continue // allow trailing comma
		}
		v, err := parseQuotedString(part)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}
