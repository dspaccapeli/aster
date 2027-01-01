package pkg

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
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
	Name       string
	Dir        string              // directory containing aster.pkg
	Deps       map[string]DepSpec  // "@org/pkg" -> source spec
	Allow      map[string][]string // "@org/pkg" -> what the dependency may use: Unsafe, and restricted packages
	Restricted []string            // packages of this project that a dependency of another one may import only if [allow] there says so
	Link       []CLibrary          // C libraries this project's packages call
}

// CLibrary is an entry of `link`: an installed C library, by its pkg-config or -l name, or one that comes with the
// package, ready-built for each platform.
type CLibrary struct {
	Name         string
	MinVersion   string   // the oldest version that will do, or ""
	BelowVersion string   // the version from which on none will do, or ""
	Headers      []string // installed headers to use instead of guessing for this library, if it is an installed one
	// Path is the directory of a library that comes with the package, relative to its aster.pkg, or "" for an installed
	// one. It holds <os>-<arch>/lib<name>.a for each platform.
	Path string
}

// Requirement identifies the library and version bounds independently of the headers used.
func (l CLibrary) Requirement() string {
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

// Unsafe is what [allow] calls everything that Aster's rules do not cover: `unsafe`, `extern "C"`, C files and `link`.
const Unsafe = "unsafe"

// CompareCapabilities puts Unsafe before the names of packages.
func CompareCapabilities(a, b string) int {
	if (a == Unsafe) != (b == Unsafe) {
		if a == Unsafe {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// Allows reports whether [allow] lets a dependency use Unsafe or import a package. An entry covers the packages below it.
func (m *Manifest) Allows(depName, use string) bool {
	return m != nil && coveredBy(m.Allow[depName], use) != ""
}

// UnusedAllows returns the entries of [allow] for a dependency that cover nothing of what it uses: Unsafe and restricted imports.
func (m *Manifest) UnusedAllows(depName string, uses []string) []string {
	var unused []string
	for _, entry := range m.Allow[depName] {
		if !slices.ContainsFunc(uses, func(use string) bool { return coveredBy([]string{entry}, use) != "" }) {
			unused = append(unused, entry)
		}
	}
	return unused
}

// coveredBy returns the entry that is the package itself or one above it, or "" if there is none.
func coveredBy(entries []string, impPath string) string {
	for _, e := range entries {
		if impPath == e || strings.HasPrefix(impPath, e+"/") {
			return e
		}
	}
	return ""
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

// A link entry is a quoted requirement, or an inline table that also names an installed library's headers or where in the
// package a library that comes with it is.
func parseLinkEntry(raw string) (CLibrary, error) {
	var headers []string
	var path string
	if strings.HasPrefix(raw, "{") {
		fields, err := parseTable(raw)
		if err != nil {
			return CLibrary{}, err
		}
		for _, key := range slices.Sorted(maps.Keys(fields)) {
			if key != "name" && key != "headers" && key != "path" {
				return CLibrary{}, fmt.Errorf("unknown link field %q", key)
			}
		}
		raw = fields["name"]
		if raw == "" {
			return CLibrary{}, fmt.Errorf("link entry requires a name")
		}
		if fields["path"] != "" {
			if path, err = parsePlainPath(fields["path"]); err != nil {
				return CLibrary{}, fmt.Errorf("path: %w", err)
			}
		}
		if path != "" {
			if _, ok := fields["headers"]; ok {
				return CLibrary{}, fmt.Errorf("headers are for installed libraries; put those of one that comes with the package beside its .aster files")
			}
		} else {
			headers, err = parseArray(fields["headers"], parseHeader)
			if err != nil {
				return CLibrary{}, fmt.Errorf("headers: %w", err)
			}
			if len(headers) == 0 {
				return CLibrary{}, fmt.Errorf("headers must contain at least one name")
			}
		}
	}
	name, err := parseQuotedString(raw)
	if err != nil {
		return CLibrary{}, err
	}
	lib, err := parseCLibrary(name)
	if err == nil && path != "" && lib.Requirement() != lib.Name {
		return CLibrary{}, fmt.Errorf("%q comes with the package, so it cannot have version limits", lib.Name)
	}
	lib.Headers, lib.Path = headers, path
	return lib, err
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

// Header paths go directly into #include, so allow only relative paths of plain words.
func parseHeader(raw string) (string, error) {
	name, err := parseQuotedString(raw)
	if err != nil {
		return "", err
	}
	if !isPlainPath(name) {
		return "", fmt.Errorf("invalid C header %q (expected a name such as \"curl/curl.h\")", name)
	}
	return name, nil
}

// parsePlainPath parses the path of a directory in the package, which must not lead out of it.
func parsePlainPath(raw string) (string, error) {
	name, err := parseQuotedString(raw)
	if err != nil {
		return "", err
	}
	if !isPlainPath(name) {
		return "", fmt.Errorf("invalid directory %q (expected one in the package, such as \"native\")", name)
	}
	return name, nil
}

// isPlainPath reports whether s is a relative path of plain words.
func isPlainPath(s string) bool {
	for part := range strings.SplitSeq(s, "/") {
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
		Dir:   dir,
		Deps:  make(map[string]DepSpec),
		Allow: make(map[string][]string),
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
			if section != "deps" && section != "allow" {
				return nil, fmt.Errorf("aster.pkg:%d: unknown section [%s]", lineNo, section)
			}
			continue
		}
		eq := indexTopLevel(line, '=')
		if eq < 0 {
			return nil, fmt.Errorf("aster.pkg:%d: expected key = value", lineNo)
		}
		rawKey := strings.TrimSpace(line[:eq])
		rawVal := strings.TrimSpace(line[eq+1:])

		// A link array can itself contain arrays of header names.
		if strings.HasPrefix(rawVal, "[") && indexTopLevel(rawVal[1:], ']') < 0 {
			var sb strings.Builder
			sb.WriteString(rawVal)
			for {
				i++
				if i == len(lines) {
					return nil, fmt.Errorf("aster.pkg:%d: unterminated array", lineNo)
				}
				sb.WriteByte(' ')
				next := strings.TrimSpace(stripComment(lines[i]))
				sb.WriteString(next)
				if strings.HasSuffix(next, "]") && indexTopLevel(sb.String()[1:], ']') >= 0 {
					break
				}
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
			case "restricted":
				items, err := parseArray(rawVal, parsePackagePath)
				if err != nil {
					return nil, fmt.Errorf("aster.pkg:%d: restricted: %w", lineNo, err)
				}
				m.Restricted = append(m.Restricted, items...)
			case "link":
				items, err := parseArray(rawVal, parseLinkEntry)
				if err != nil {
					return nil, fmt.Errorf("aster.pkg:%d: link: %w", lineNo, err)
				}
				m.Link = append(m.Link, items...)
			default:
				return nil, fmt.Errorf("aster.pkg:%d: unknown key %q", lineNo, rawKey)
			}
		case "deps", "allow":
			depName, err := parseQuotedString(rawKey)
			if err != nil {
				return nil, fmt.Errorf("aster.pkg:%d: dependency name must be a quoted \"@org/pkg\" string: %w", lineNo, err)
			}
			if err := ValidateScopedName(depName); err != nil {
				return nil, fmt.Errorf("aster.pkg:%d: %w", lineNo, err)
			}
			if section == "allow" {
				if _, dup := m.Allow[depName]; dup {
					return nil, fmt.Errorf("aster.pkg:%d: duplicate [allow] line for %q", lineNo, depName)
				}
				if m.Allow[depName], err = parseArray(rawVal, parseAllowEntry); err != nil {
					return nil, fmt.Errorf("aster.pkg:%d: %s: %w", lineNo, depName, err)
				}
				continue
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

// parseAllowEntry parses what [allow] lets a dependency use.
func parseAllowEntry(raw string) (string, error) {
	if s, err := parseQuotedString(raw); err != nil || s == Unsafe {
		return s, err
	}
	return parsePackagePath(raw)
}

// parsePackagePath parses the import path of a package that other projects can import too.
func parsePackagePath(raw string) (string, error) {
	s, err := parseQuotedString(raw)
	if err != nil {
		return "", err
	}
	name, inStd := strings.CutPrefix(s, "std/")
	if _, _, scoped := SplitScopedImport(s); !scoped && (!inStd || !fs.ValidPath(name) || name == ".") {
		return "", fmt.Errorf("%q is not the path of a package, like \"std/fs\" or \"@org/pkg\"", s)
	}
	return s, nil
}

func parseTable(raw string) (map[string]string, error) {
	if !strings.HasPrefix(raw, "{") || !strings.HasSuffix(raw, "}") {
		return nil, fmt.Errorf("expected inline table { ... }")
	}
	fields := make(map[string]string)
	for _, field := range splitItems(raw[1 : len(raw)-1]) {
		key, value, ok := strings.Cut(field, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, fmt.Errorf("expected key = value in %q", field)
		}
		if _, dup := fields[key]; dup {
			return nil, fmt.Errorf("duplicate field %q", key)
		}
		fields[key] = strings.TrimSpace(value)
	}
	return fields, nil
}

func parseDepSpec(raw string) (DepSpec, error) {
	fields, err := parseTable(raw)
	if err != nil {
		return DepSpec{}, err
	}
	var spec DepSpec
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		v, err := parseQuotedString(fields[k])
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
		eq := indexTopLevel(line, '=')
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

// unpinned reports whether HashDir leaves out files and directories of this name, which tools make. Fetch removes them, so
// a dependency has nothing that aster.lock does not pin.
func unpinned(name string) bool {
	return name == ".git" || name == ".aster-cache" || name == ".DS_Store"
}

// HashDir computes a deterministic SHA-256 over all files in dir but the unpinned ones. A symlink counts by where it leads.
func HashDir(dir string) (string, error) {
	var rels []string
	links := make(map[string]string)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path != dir && unpinned(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		isLink := d.Type()&fs.ModeSymlink != 0
		if !isLink && !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if isLink {
			if links[rel], err = os.Readlink(path); err != nil {
				return err
			}
		}
		rels = append(rels, rel)
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(rels)
	h := sha256.New()
	for _, rel := range rels {
		if target, ok := links[rel]; ok {
			fmt.Fprintf(h, "%s\x00symlink\x00%s\x00", rel, target) // a file has its size there
			continue
		}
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
	if i := indexTopLevel(line, '#'); i >= 0 {
		return line[:i]
	}
	return line
}

// Ignore delimiters in quoted strings and nested arrays or tables. Comments can start at any depth.
func indexTopLevel(s string, target byte) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		if s[i] == target && (depth == 0 || target == '#') {
			return i
		}
		switch s[i] {
		case '"':
			quoted, err := strconv.QuotedPrefix(s[i:])
			if err != nil {
				return -1
			}
			i += len(quoted) - 1
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		}
	}
	return -1
}

func splitItems(s string) []string {
	var parts []string
	s = strings.TrimSpace(s)
	for s != "" {
		i := indexTopLevel(s, ',')
		if i < 0 {
			return append(parts, s)
		}
		parts = append(parts, strings.TrimSpace(s[:i]))
		s = strings.TrimSpace(s[i+1:])
	}
	return parts
}

func parseQuotedString(s string) (string, error) {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return "", fmt.Errorf("expected quoted string, got %q", s)
	}
	return strconv.Unquote(s)
}

func parseArray[T any](s string, parse func(string) (T, error)) ([]T, error) {
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil, fmt.Errorf("expected [...] array")
	}
	var out []T
	for _, part := range splitItems(s[1 : len(s)-1]) {
		v, err := parse(part)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}
