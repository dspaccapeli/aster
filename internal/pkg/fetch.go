package pkg

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Fetch resolves all direct and transitive remote dependencies declared in projectDir/aster.pkg,
// downloads them into <globalCacheDir>/src/<sha256>, verifies hashes, and writes projectDir/aster.lock.
func Fetch(projectDir, globalCacheDir string) (*Lockfile, error) {
	manifest, err := LoadManifest(projectDir)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", ManifestFile, err)
	}
	if globalCacheDir == "" {
		if globalCacheDir, err = GlobalCacheDir(); err != nil {
			return nil, err
		}
	}
	srcCacheDir := filepath.Join(globalCacheDir, "src")
	if err := os.MkdirAll(srcCacheDir, 0755); err != nil {
		return nil, err
	}

	existingLock, err := LoadLockfile(projectDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	newLock := &Lockfile{Packages: make(map[string]LockedDep)}
	rootPinned := make(map[string]DepSpec, len(manifest.Deps))
	chosen := make(map[string]DepSpec)
	visited := make(map[string]bool)

	type queueItem struct {
		name    string
		spec    DepSpec
		baseDir string // directory relative to which spec.Path is resolved
	}
	var queue []queueItem

	enqueueDeps := func(m *Manifest, isRoot bool) error {
		names := make([]string, 0, len(m.Deps))
		for name := range m.Deps {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			spec := m.Deps[name]
			if isRoot {
				rootPinned[name] = spec
				chosen[name] = spec
				queue = append(queue, queueItem{name: name, spec: spec, baseDir: m.Dir})
				continue
			}
			if _, ok := rootPinned[name]; ok {
				continue // root manifest pin overrides transitive requests
			}
			if prev, ok := chosen[name]; ok {
				if prev != spec {
					return fmt.Errorf("conflicting dependency specs for %q (%+v vs %+v); pin %q in root %s", name, prev, spec, name, ManifestFile)
				}
				continue
			}
			chosen[name] = spec
			queue = append(queue, queueItem{name: name, spec: spec, baseDir: m.Dir})
		}
		return nil
	}

	if err := enqueueDeps(manifest, true); err != nil {
		return nil, err
	}

	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]
		if visited[item.name] {
			continue
		}
		visited[item.name] = true

		if item.spec.Path != "" {
			dir := item.spec.Path
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(item.baseDir, filepath.FromSlash(dir))
			}
			dir = filepath.Clean(dir)
			if sub, err := LoadManifest(dir); err == nil {
				if err := enqueueDeps(sub, false); err != nil {
					return nil, err
				}
			}
			continue
		}

		srcStr := item.spec.Source()
		var locked LockedDep
		var pkgDir string

		// Reuse existing lock + verified cache entry if unchanged.
		if prev, ok := existingLock.Packages[item.name]; ok && prev.Source == srcStr && prev.SHA256 != "" {
			cand := filepath.Join(srcCacheDir, prev.SHA256)
			if info, err := os.Stat(cand); err == nil && info.IsDir() {
				if actual, err := HashDir(cand); err == nil && actual == prev.SHA256 {
					locked = prev
					pkgDir = cand
				}
			}
		}

		if pkgDir == "" {
			tmpDir, err := os.MkdirTemp(srcCacheDir, ".fetch-*")
			if err != nil {
				return nil, err
			}
			var rev string
			if item.spec.Git != "" {
				rev, err = fetchGit(item.spec, tmpDir)
			} else {
				err = fetchTarball(item.spec.URL, tmpDir)
			}
			if err != nil {
				_ = os.RemoveAll(tmpDir)
				return nil, fmt.Errorf("fetch %s: %w", item.name, err)
			}
			if err := removeUnpinned(tmpDir); err != nil {
				_ = os.RemoveAll(tmpDir)
				return nil, fmt.Errorf("clean %s: %w", item.name, err)
			}
			sum, err := HashDir(tmpDir)
			if err != nil {
				_ = os.RemoveAll(tmpDir)
				return nil, fmt.Errorf("hash %s: %w", item.name, err)
			}
			if prev, ok := existingLock.Packages[item.name]; ok && prev.Source == srcStr && prev.SHA256 != "" && prev.SHA256 != sum {
				_ = os.RemoveAll(tmpDir)
				return nil, fmt.Errorf("checksum mismatch for %s: %s has %s, fetched %s", item.name, LockFile, prev.SHA256, sum)
			}
			destDir := filepath.Join(srcCacheDir, sum)
			if info, err := os.Stat(destDir); err == nil && info.IsDir() {
				_ = os.RemoveAll(tmpDir)
			} else if err := os.Rename(tmpDir, destDir); err != nil {
				_ = os.RemoveAll(tmpDir)
				return nil, fmt.Errorf("install %s into cache: %w", item.name, err)
			}
			locked = LockedDep{Source: srcStr, Rev: rev, SHA256: sum}
			pkgDir = destDir
		}

		newLock.Packages[item.name] = locked

		if sub, err := LoadManifest(pkgDir); err == nil {
			if err := enqueueDeps(sub, false); err != nil {
				return nil, err
			}
		}
	}

	lockPath := filepath.Join(projectDir, LockFile)
	if err := WriteFileAtomic(lockPath, FormatLockfile(newLock), 0644); err != nil {
		return nil, fmt.Errorf("write %s: %w", LockFile, err)
	}
	return newLock, nil
}

// Vendor copies all locked dependencies from the global cache into <projectDir>/vendor/@org/pkg.
func Vendor(projectDir, globalCacheDir string) (int, error) {
	if _, err := LoadManifest(projectDir); err != nil {
		return 0, fmt.Errorf("load %s: %w", ManifestFile, err)
	}
	lf, err := LoadLockfile(projectDir)
	if err != nil {
		return 0, fmt.Errorf("load %s (run \"aster fetch\" first): %w", LockFile, err)
	}
	if globalCacheDir == "" {
		if globalCacheDir, err = GlobalCacheDir(); err != nil {
			return 0, err
		}
	}
	srcCacheDir := filepath.Join(globalCacheDir, "src")
	names := make([]string, 0, len(lf.Packages))
	for name := range lf.Packages {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		locked := lf.Packages[name]
		srcDir := filepath.Join(srcCacheDir, locked.SHA256)
		if info, err := os.Stat(srcDir); err != nil || !info.IsDir() {
			return 0, fmt.Errorf("dependency %q (sha256 %s) is not in local cache; run \"aster fetch\" first", name, locked.SHA256)
		}
		actual, err := HashDir(srcDir)
		if err != nil {
			return 0, err
		}
		if actual != locked.SHA256 {
			return 0, fmt.Errorf("cached dependency %q failed checksum verification (expected %s, got %s)", name, locked.SHA256, actual)
		}
		destDir := filepath.Join(projectDir, "vendor", filepath.FromSlash(name))
		if err := os.RemoveAll(destDir); err != nil {
			return 0, err
		}
		if err := copyDir(srcDir, destDir); err != nil {
			return 0, fmt.Errorf("vendor %s: %w", name, err)
		}
	}
	return len(names), nil
}

// Source is where the dependency comes from, as aster.lock writes it. A directory, which that never has, is "path+<dir>".
func (spec DepSpec) Source() string {
	if spec.Path != "" {
		return "path+" + spec.Path
	}
	if spec.Git != "" {
		ref := spec.Tag
		if ref == "" {
			ref = spec.Rev
		}
		return "git+" + spec.Git + "#" + ref
	}
	return "url+" + spec.URL
}

func fetchGit(spec DepSpec, destDir string) (string, error) {
	ref := spec.Tag
	if ref == "" {
		ref = spec.Rev
	}
	// Try fast shallow clone for tags/branches first.
	var cloned bool
	if spec.Tag != "" {
		cmd := exec.Command("git", "clone", "--depth", "1", "--branch", spec.Tag, spec.Git, destDir)
		if _, err := cmd.CombinedOutput(); err == nil {
			cloned = true
		} else {
			_ = os.RemoveAll(destDir)
			_ = os.MkdirAll(destDir, 0755)
		}
	}
	if !cloned {
		cmd := exec.Command("git", "clone", spec.Git, destDir)
		if out, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("git clone %s: %w\n%s", spec.Git, err, strings.TrimSpace(string(out)))
		}
		chk := exec.Command("git", "-C", destDir, "checkout", "--quiet", ref)
		if out, err := chk.CombinedOutput(); err != nil {
			return "", fmt.Errorf("git checkout %s: %w\n%s", ref, err, strings.TrimSpace(string(out)))
		}
	}
	revOut, err := exec.Command("git", "-C", destDir, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse HEAD: %w", err)
	}
	return strings.TrimSpace(string(revOut)), nil
}

func fetchTarball(urlStr, destDir string) error {
	resp, err := http.Get(urlStr)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: HTTP %d", urlStr, resp.StatusCode)
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return fmt.Errorf("gzip decode %s: %w", urlStr, err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("tar decode %s: %w", urlStr, err)
		}
		clean := filepath.Clean(hdr.Name)
		if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			continue
		}
		target := filepath.Join(destDir, clean)
		if !strings.HasPrefix(target, filepath.Clean(destDir)+string(os.PathSeparator)) {
			return fmt.Errorf("tar entry %q escapes destination", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		}
	}

	// Unwrap single top-level directory (standard GitHub/release archive layout).
	entries, err := os.ReadDir(destDir)
	if err != nil {
		return err
	}
	if len(entries) == 1 && entries[0].IsDir() {
		sub := filepath.Join(destDir, entries[0].Name())
		subEntries, err := os.ReadDir(sub)
		if err != nil {
			return err
		}
		for _, se := range subEntries {
			if err := os.Rename(filepath.Join(sub, se.Name()), filepath.Join(destDir, se.Name())); err != nil {
				return err
			}
		}
		_ = os.Remove(sub)
	}
	return nil
}

// removeUnpinned removes from dir what HashDir would leave out.
func removeUnpinned(dir string) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || path == dir || !unpinned(d.Name()) {
			return walkErr
		}
		if err := os.RemoveAll(path); err != nil {
			return err
		}
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
}

// copyDir copies all that HashDir counts.
func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if path != src && unpinned(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			to, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(to, target)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0644)
	})
}

// WriteFileAtomic writes data to a temporary file in the same directory and renames it into place.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // does nothing once it is renamed
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(perm)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
