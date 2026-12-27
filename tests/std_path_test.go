package tests

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// The path functions agree with Go's path/filepath, except where a comment says so.
func TestPathsAgreeWithGo(t *testing.T) {
	t.Parallel()
	paths := []string{"", ".", "..", "/", "//", "a", "a/", "a//b", "./a", "a/.", "a/..", "a/../b", "../a", "../../a/..", "/..", "/../a",
		"/a/b/../c/", "a/b/c.txt", "a.b/c", "a/b.tar.gz", "/x.y/", ".git", "a/.git", "a/..b", "...", "a/b/../../..", "/a/../..", "é/ü.x"}
	var b, want strings.Builder
	b.WriteString(`import "std/fs"
import "std/io"
import "std/text"
fn show(r: Option<str>) {
    match r {
        Option.Some(p) => io.println(p)
        Option.None => io.println("none")
    }
}
fn main() -> i32 {
`)
	for _, p := range paths {
		fmt.Fprintf(&b, "    io.println(text.join([fs.clean(%q), fs.dir(%[1]q), fs.base(%[1]q), fs.ext(%[1]q)], \"|\"))\n", p)
		ext := filepath.Ext(p)
		if base := filepath.Base(p); strings.LastIndex(base, ".") == 0 || base == ".." || base == "." {
			ext = "" // a name that only starts with a dot has no extension, as in Rust, Swift and Zig
		}
		if strings.HasSuffix(p, "/") {
			ext = filepath.Ext(filepath.Clean(p)) // "x.y/" is the directory x.y
		}
		// Go gives the parent of "a/" as "a", which names a itself.
		fmt.Fprintf(&want, "%s|%s|%s|%s\n", filepath.Clean(p), filepath.Dir(strings.TrimRight(p, "/")+strings.Repeat("/", boolInt(strings.Trim(p, "/") == "" && p != ""))), filepath.Base(p), ext)
	}
	for _, p := range paths {
		for _, q := range paths {
			fmt.Fprintf(&b, "    io.println(fs.join([%q, %q]))\n    show(fs.rel(%[1]q, %[2]q))\n", p, q)
			rel, err := filepath.Rel(p, q)
			if rel = filepath.Clean(rel); err != nil { // Go gives "../." for some
				rel = "none"
			}
			fmt.Fprintf(&want, "%s\n%s\n", filepath.Join(p, q), rel)
		}
	}
	b.WriteString("    return 0\n}\n")
	code, out := runSanitized(t, sanitizedProgram(t, b.String(), ""))
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	got, wants := strings.Split(out, "\n"), strings.Split(want.String(), "\n")
	for i := range max(len(got), len(wants)) {
		if i >= len(got) || i >= len(wants) || got[i] != wants[i] {
			t.Errorf("line %d: got %q, want %q", i, got[min(i, len(got)-1)], wants[min(i, len(wants)-1)])
		}
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestWalkTempAndLinks(t *testing.T) {
	t.Parallel()
	src := `import "std/fs"
import "std/io"
import "std/text"

fn list(root: str, skip: str) -> Result<bool, fs.Error> {
    fs.walk(root, [root, skip] |path, m| {
        var kind = "other"
        if m.is_file() { kind = "file" }
        if m.is_dir() { kind = "dir" }
        if m.is_symlink() { kind = "link" }
        io.println(text.format("{} {}", [fs.rel(root, path).unwrap_or("?"), kind]))
        return fs.base(path) != skip
    })?
    return Result.Ok(true)
}

fn run() -> Result<bool, fs.Error> {
    let d = fs.make_temp_dir(fs.temp_dir(), "aster-test-")?
    let other = fs.make_temp_dir(fs.temp_dir(), "aster-test-")?
    io.println(d != other && text.starts_with(fs.base(d), "aster-test-") && fs.metadata(d)?.mode() == 0o700)
    let _ = fs.mkdir_all(fs.join([d, "b/deep/er"]))?
    let _ = fs.write_file(fs.join([d, "b", "z.txt"]), "z")?
    let _ = fs.write_file(fs.join([d, "a.txt"]), "a")?
    let _ = fs.write_file(fs.join([other, "kept"]), "kept")?
    let _ = fs.symlink(other, fs.join([d, "c"]))?
    let _ = fs.symlink("nowhere", fs.join([d, "dead"]))?
    list(d, "")?
    io.println("-- without deep")
    list(d, "deep")?

    io.println(fs.read_link(fs.join([d, "dead"]))?)
    io.println(fs.real_path(fs.join([d, "c", "kept"]))? == fs.join([fs.real_path(other)?, "kept"]))
    io.println(fs.metadata(fs.join([d, "c"]))?.is_dir())
    io.println(fs.symlink_metadata(fs.join([d, "c"]))?.is_symlink())
    match fs.metadata(fs.join([d, "dead"])) {
        Result.Ok(_) => io.println("exists")
        Result.Err(e) => io.println(e.is_not_found())
    }
    match fs.read_link(d) {
        Result.Ok(_) => io.println("a link")
        Result.Err(e) => io.println(e)
    }
    match fs.walk(fs.join([d, "none"]), |p, m| true) {
        Result.Ok(_) => io.println("walked")
        Result.Err(e) => io.println(e)
    }

    let f = fs.make_temp_file(d, "new-")?
    let _ = fs.write_file(f, "replaced")?
    let _ = fs.rename(f, fs.join([d, "a.txt"]))?
    io.println(fs.read_file(fs.join([d, "a.txt"]))?)

    // Many files, so that the directory is read in several parts while it is being emptied.
    for i in 0..500 {
        let _ = fs.write_file(fs.join([d, "b", text.format("file-with-a-long-name-{}", [core.to_str(i)])]), "")?
    }
    let _ = fs.remove_all(d)?
    io.println(fs.exists(d))
    io.println(fs.read_file(fs.join([other, "kept"]))?) // the link to it was removed, not what it leads to
    let _ = fs.remove_all(fs.join([other, "kept"]))? // a file
    let _ = fs.remove_dir(other)?
    let _ = fs.remove_all(other)? // nothing there
    io.println(fs.abs("/a/../b")?)
    io.println(fs.is_abs(fs.abs("x")?))
    return Result.Ok(true)
}

fn main() -> i32 {
    match run() {
        Result.Ok(_) => return 0
        Result.Err(e) => {
            io.println(e)
            return 1
        }
    }
}
`
	src = strings.Replace(src, `import "std/fs"`, "import \"std/core\"\nimport \"std/fs\"", 1)
	runInEveryMode(t, map[string]string{"app/main.aster": src}, `true
. dir
a.txt file
b dir
b/deep dir
b/deep/er dir
b/z.txt file
c link
dead link
-- without deep
. dir
a.txt file
b dir
b/deep dir
b/z.txt file
c link
dead link
nowhere
true
true
true
true
read_link: Invalid argument
stat: No such file or directory
replaced
false
kept
/b
true
`)
}
