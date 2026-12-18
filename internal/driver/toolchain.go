package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"aster-lang/internal/pkg"
)

// compilerHash identifies this build of the Aster compiler by the contents of its executable: any change
// to the compiler may change the C it generates. A version number would miss development builds.
var compilerHash = sync.OnceValues(func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	f, err := os.Open(exe)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
})

// toolchainKey identifies everything besides a package's source and dependencies that its cached object
// file depends on: this compiler, the C compiler and its flags, and the runtime header.
func toolchainKey(cfg CCConfig, runtimeDir string) (string, error) {
	self, err := compilerHash()
	if err != nil {
		return "", fmt.Errorf("identify the compiler for the build cache: %w", err)
	}
	header, err := os.ReadFile(filepath.Join(runtimeDir, "runtime.h"))
	if err != nil {
		return "", fmt.Errorf("read the runtime header: %w", err)
	}
	for _, src := range runtimeSources(runtimeDir) {
		b, err := os.ReadFile(src)
		if err != nil {
			return "", fmt.Errorf("read the runtime: %w", err)
		}
		header = append(header, b...)
	}
	// Size and modification time notice a C compiler upgraded in place without running it.
	cc := cfg.Compiler
	if path, err := exec.LookPath(cc); err == nil {
		cc = path
		if info, err := os.Stat(path); err == nil {
			cc = fmt.Sprintf("%s %d %d", path, info.Size(), info.ModTime().UnixNano())
		}
	}
	key := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%t", self, pkg.HashBytes(header), cc, cfg.Sysroot, cfg.Sanitizer, cfg.Release)
	return pkg.HashBytes([]byte(key)), nil
}

// runtimeSources lists the runtime's C files: state that must exist once per program, such as the task scheduler,
// lives there rather than in runtime.h, which every package's C file includes.
func runtimeSources(runtimeDir string) []string {
	srcs, _ := filepath.Glob(filepath.Join(runtimeDir, "*.c"))
	return srcs
}

// runtimeObjects compiles the runtime's C files into cacheDir, once per toolchain, and returns the objects to link.
func runtimeObjects(cfg CCConfig, runtimeDir, cacheDir, toolchain string) ([]string, error) {
	var objs []string
	for _, src := range runtimeSources(runtimeDir) {
		stem := strings.TrimSuffix(filepath.Base(src), ".c")
		obj := filepath.Join(cacheDir, "runtime_"+stem+".o")
		keyPath := obj + ".key"
		if key, err := os.ReadFile(keyPath); err != nil || string(key) != toolchain || !fileExists(obj) {
			_ = os.Remove(keyPath)
			if err := compileToObjectAtomic(cfg, src, []string{runtimeDir}, obj); err != nil {
				return nil, err
			}
			if err := writeFileAtomic(keyPath, []byte(toolchain), 0644); err != nil {
				return nil, err
			}
		}
		objs = append(objs, obj)
	}
	return objs, nil
}
