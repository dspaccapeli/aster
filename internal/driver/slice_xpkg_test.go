package driver_test

import (
	"os"
	"path/filepath"
	"testing"

	"aster-lang/internal/driver"
)

// A Slice<T> must be the same C type in every package that mentions it.
func TestSliceAcrossPackages(t *testing.T) {
	root := t.TempDir()
	rtDir, _ := filepath.Abs("../../runtime")
	_ = os.MkdirAll(filepath.Join(root, "lib"), 0755)
	_ = os.MkdirAll(filepath.Join(root, "app"), 0755)
	lib := `
pub fn sum(xs: Slice<i32>) -> i32 {
    var total = 0
    for i in 0..xs.len() {
        total += xs[i]
    }
    return total
}

pub fn first_over(xs: Slice<i32>, limit: i32) -> Option<i32> {
    for i in 0..xs.len() {
        if xs[i] > limit {
            return Option<i32>.Some(xs[i])
        }
    }
    return Option<i32>.None
}
`
	app := `
import "lib"

fn main() -> i32 {
    let a: Slice<i32> = [1, 2, 3]
    var extra = 0
    match lib.first_over(a, 1) {
        Option.Some(v) => extra = v,
        Option.None => extra = 100,
    }
    return lib.sum(a) + extra // 6 + 2 = 8
}
`
	_ = os.WriteFile(filepath.Join(root, "lib", "lib.aster"), []byte(lib), 0644)
	_ = os.WriteFile(filepath.Join(root, "app", "main.aster"), []byte(app), 0644)
	out := filepath.Join(root, "bin")
	if _, err := driver.BuildProject(root, "app", driver.Options{RuntimeDir: rtDir, Output: out}); err != nil {
		t.Fatalf("build failed:\n%v", err)
	}
	if code := runBin(t, out); code != 8 {
		t.Fatalf("expected exit 8, got %d", code)
	}
}
