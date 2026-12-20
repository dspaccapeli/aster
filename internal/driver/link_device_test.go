//go:build unix

package driver_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"aster-lang/internal/driver"
)

// A program linked to a device such as /dev/null goes straight to the device, every time: it is not linked next to
// it and renamed over it, which as root would replace the device with the program.
func TestLinkToDevice(t *testing.T) {
	out := "/dev/null" // a user other than root cannot replace it
	if os.Geteuid() == 0 {
		// Root could, so root gets a null device of its own.
		var st syscall.Stat_t
		if err := syscall.Stat("/dev/null", &st); err != nil {
			t.Skip(err)
		}
		out = filepath.Join(t.TempDir(), "null")
		if err := syscall.Mknod(out, syscall.S_IFCHR|0666, int(st.Rdev)); err != nil {
			t.Skipf("cannot make a device: %v", err)
		}
		f, err := os.OpenFile(out, os.O_WRONLY, 0)
		if err != nil {
			t.Skipf("cannot open a device here: %v", err)
		}
		f.Close()
	}
	for _, release := range []bool{false, true} {
		root := t.TempDir()
		writeBenchProject(t, root, 1, 2)
		opts := benchOpts(t, root, release)
		opts.GlobalCacheDir = filepath.Join(root, ".global-cache")
		opts.Output = out
		for _, step := range []string{"first build", "second build"} {
			rep, err := driver.BuildProject(root, "app", opts)
			if err != nil {
				t.Fatalf("release=%v, %s: %v", release, step, err)
			}
			if !rep.Linked {
				t.Errorf("release=%v, %s: not linked", release, step)
			}
			info, err := os.Stat(out)
			if err != nil || info.Mode()&os.ModeCharDevice == 0 {
				t.Fatalf("release=%v, %s: %s is no longer a device: %v, %v", release, step, out, info.Mode(), err)
			}
		}
	}
	if leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(out), ".null.*.link-tmp")); len(leftovers) > 0 {
		t.Errorf("temporary programs left: %v", leftovers)
	}
}
