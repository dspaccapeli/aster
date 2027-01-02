package tests

import (
	"path/filepath"
	"testing"
)

// The linker gets the path of the cache whole: -Wl would split it at a comma.
func TestReleaseWithCommaInCachePath(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{"app/main.aster": "fn main() -> i32 { return 7 }\n"})
	opts := options{}
	opts.CacheDir = filepath.Join(t.TempDir(), "a cache, with a comma") // which has what ThinLTO keeps
	opts.Release, opts.LTO, opts.Output = true, true, filepath.Join(root, "bin")
	if err := buildProject(t, root, "app", opts); err != nil {
		t.Fatal(err)
	}
	if code, out := runSanitized(t, opts.Output); code != 7 {
		t.Fatalf("exit %d, output:\n%s", code, out)
	}
}
