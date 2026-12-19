package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

var linkSeq atomic.Int64

// linkIfChanged links objFiles into outBin unless outBin is what the same link made last time: same objects, same
// options, and outBin untouched since. It reports whether it linked. The record of the last link lives in cacheDir.
//
// It links into a temporary file next to outBin and renames it into place, so a program that is running, or another
// build of the same program, never sees half a file.
func linkIfChanged(cfg CCConfig, toolchain, cacheDir string, objFiles []string, outBin string) (bool, error) {
	absOut, err := filepath.Abs(outBin)
	if err != nil {
		return false, err
	}
	key, err := linkKey(cfg, toolchain, objFiles, absOut)
	if err != nil {
		return false, err
	}
	sum := sha256.Sum256([]byte(absOut))
	recordPath := filepath.Join(cacheDir, "link", hex.EncodeToString(sum[:8]))
	if rec, err := os.ReadFile(recordPath); err == nil {
		if stamp, ok := fileStamp(absOut); ok && string(rec) == key+"\n"+stamp {
			return false, nil
		}
	}

	_ = os.Remove(recordPath)
	if err := os.MkdirAll(filepath.Dir(absOut), 0755); err != nil {
		return false, err
	}
	tmp := filepath.Join(filepath.Dir(absOut), fmt.Sprintf(".%s.%d-%d.link-tmp", filepath.Base(absOut), os.Getpid(), linkSeq.Add(1)))
	defer os.Remove(tmp) // does nothing once it is renamed
	if err := LinkObjects(cfg, objFiles, tmp); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, absOut); err != nil {
		return false, err
	}
	// The record is only an optimization: if it cannot be written, the next build links again.
	if stamp, ok := fileStamp(absOut); ok && os.MkdirAll(filepath.Dir(recordPath), 0755) == nil {
		_ = os.WriteFile(recordPath, []byte(key+"\n"+stamp), 0644)
	}
	return true, nil
}

// linkKey identifies a link by everything that goes into it. Objects are identified by size and modification time:
// the build replaces an object by renaming a new file over it, which always gives it a new modification time.
func linkKey(cfg CCConfig, toolchain string, objFiles []string, absOut string) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n%s\n%q\n", toolchain, cfg.Compiler, absOut, cfg.linkFlags())
	for _, obj := range objFiles {
		stamp, ok := fileStamp(obj)
		if !ok {
			return "", fmt.Errorf("linking: missing object %s", obj)
		}
		fmt.Fprintf(&b, "%s %s\n", obj, stamp)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:]), nil
}

// fileStamp is a file's size and modification time.
func fileStamp(path string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return "", false
	}
	return fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano()), true
}
