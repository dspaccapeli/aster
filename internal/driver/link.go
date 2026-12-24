package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
)

var linkSeq atomic.Int64

// afterLinkRename, when set by a test, runs right after a link's program is renamed into place.
var afterLinkRename func(out string)

// linkInput is an object to link and what it was built from: a key that changes whenever the build would compile the
// object differently. The build's own cache keys say when an object is out of date, so they also say when the program is.
type linkInput struct {
	path     string
	identity string
}

// linkIfChanged links objs into outBin unless outBin is what the same link made last time: same objects, built from the
// same inputs, same options, and outBin untouched since. It reports whether it linked. The record of the last link
// lives in cacheDir. libFlags name the C libraries. A program that links installed ones is linked every time: nothing
// here would notice that one of them was upgraded in place. One that comes with a package is a file like any object.
//
// It links into a temporary file next to outBin and renames it into place, so a program that is running, or another
// build of the same program, never sees half a file. An outBin that exists and is not a regular file, such as
// /dev/null, is linked to directly and every time: renaming over it would replace the device itself.
func linkIfChanged(cfg CCConfig, toolchain, cacheDir string, objs []linkInput, libFlags []string, outBin string) (bool, error) {
	absOut, err := filepath.Abs(outBin)
	if err != nil {
		return false, err
	}
	libs, installed := libFiles(libFlags)
	key, err := linkKey(cfg, toolchain, append(slices.Clone(objs), libs...), absOut)
	if err != nil {
		return false, err
	}
	sum := sha256.Sum256([]byte(absOut))
	recordPath := filepath.Join(cacheDir, "link", hex.EncodeToString(sum[:8]))
	objFiles := make([]string, len(objs))
	for i, o := range objs {
		objFiles[i] = o.path
	}
	if info, err := os.Stat(absOut); err == nil && !info.Mode().IsRegular() {
		if info.IsDir() {
			return false, fmt.Errorf("cannot write the program to %s: it is a directory; name another file with -o", absOut)
		}
		_ = os.Remove(recordPath)
		if err := LinkObjects(cfg, objFiles, libFlags, absOut); err != nil {
			return false, err
		}
		return true, nil
	}
	if rec, err := os.ReadFile(recordPath); err == nil && !installed {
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
	if err := LinkObjects(cfg, objFiles, libFlags, tmp); err != nil {
		return false, err
	}
	// The stamp is taken from this link's own file, which the rename keeps. Taken from outBin after the rename, it
	// could be that of another build's program renamed over this one in between, which this record would then vouch for.
	stamp, stamped := fileStamp(tmp)
	if err := os.Rename(tmp, absOut); err != nil {
		return false, err
	}
	if afterLinkRename != nil {
		afterLinkRename(absOut)
	}
	// The record is only an optimization: if it cannot be written, the next build links again.
	if stamped && !installed && os.MkdirAll(filepath.Dir(recordPath), 0755) == nil {
		_ = os.WriteFile(recordPath, []byte(key+"\n"+stamp), 0644)
	}
	return true, nil
}

// libFiles returns the libraries that libFlags name by their files, and whether there are flags of other kinds, which
// lead to installed libraries.
func libFiles(libFlags []string) (files []linkInput, installed bool) {
	for _, flag := range libFlags {
		if !filepath.IsAbs(flag) {
			installed = true
			continue
		}
		files = append(files, linkInput{path: flag, identity: "library"})
	}
	return files, installed
}

// linkKey identifies a link by everything that goes into it. Each object counts by what it was built from, and by its
// size and modification time. The modification time alone is not enough: a filesystem that keeps it to the second,
// or coarser, gives an object rebuilt in the same second at the same size the same stamp.
func linkKey(cfg CCConfig, toolchain string, objs []linkInput, absOut string) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n%s\n%q\n", toolchain, cfg.Compiler, absOut, cfg.linkFlags())
	for _, obj := range objs {
		stamp, ok := fileStamp(obj.path)
		if !ok {
			return "", fmt.Errorf("linking: missing object %s", obj.path)
		}
		fmt.Fprintf(&b, "%s %s %s\n", obj.path, obj.identity, stamp)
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
