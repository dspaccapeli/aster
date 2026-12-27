package tests

import (
	"os/exec"
	"strings"
	"testing"
)

// Tests for Slice D1: std/os and std/fs (plain + ASan + TSan + UBSan).

const osArgsAndEnvProgram = `
import "std/core"
import "std/io"
import "std/os"

fn main() -> i32 {
    // 1. CLI args
    let argv = os.args()
    if argv.len() != 3 { return 10 }
    if argv[1] != "hello" || argv[2] != "--flag=1" { return 11 }

    // 2. Environment variables (get, set, overwrite, empty value, unset, invalid names)
    match os.set_env("ASTER_TEST_VAR", "val123") {
        Result.Ok(ok) => {}
        Result.Err(e) => { io.eprintln(e); return 12 }
    }
    match os.env("ASTER_TEST_VAR") {
        Option.Some(v) => { if v != "val123" { return 13 } }
        Option.None => { return 14 }
    }
    match os.set_env("ASTER_TEST_EMPTY", "") {
        Result.Ok(ok) => {}
        Result.Err(e) => { return 15 }
    }
    match os.env("ASTER_TEST_EMPTY") {
        Option.Some(v) => { if v.len() != 0 { return 16 } }
        Option.None => { return 17 }
    }
    match os.unset_env("ASTER_TEST_VAR") {
        Result.Ok(ok) => {}
        Result.Err(e) => { return 18 }
    }
    match os.env("ASTER_TEST_VAR") {
        Option.Some(v) => { return 19 }
        Option.None => {}
    }
    // Invalid env name with '=' or NUL must fail cleanly.
    match os.set_env("BAD=NAME", "x") {
        Result.Ok(ok) => { return 20 }
        Result.Err(e) => {
            if !e.op().eq(os.Op.SetEnv) { return 21 }
        }
    }
    var bad = core.Builder.new()
    bad.push("A")
    unsafe { bad.push_byte(0) }
    bad.push("B")
    match os.set_env(bad.to_str(), "x") {
        Result.Ok(ok) => { return 22 }
        Result.Err(e) => {}
    }

    // 3. cwd + chdir error check
    match os.cwd() {
        Result.Ok(d) => { if d.len() == 0 { return 23 } }
        Result.Err(e) => { return 24 }
    }
    match os.chdir("/nonexistent_aster_dir_xyz_999") {
        Result.Ok(ok) => { return 25 }
        Result.Err(e) => {
            if !e.op().eq(os.Op.Chdir) { return 26 }
            var msg = core.Builder.new()
            msg.push(e)
            if msg.len() == 0 { return 27 }
        }
    }

    io.println("os ok")
    return 0
}
`

func TestStdOsArgsEnvAndCwd(t *testing.T) {
	t.Parallel()
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			bin := sanitizedProgram(t, osArgsAndEnvProgram, san)
			outBytes, err := exec.Command(bin, "hello", "--flag=1").CombinedOutput()
			out := string(outBytes)
			if err != nil {
				t.Fatalf("run failed (%v):\n%s", err, out)
			}
			if !strings.Contains(out, "os ok") || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("unexpected output:\n%s", out)
			}
		})
	}
}

const osExitProgram = `
import "std/io"
import "std/os"

fn main() -> i32 {
    io.print("exiting")
    os.exit(42)
    return 0
}
`

func TestStdOsExit(t *testing.T) {
	t.Parallel()
	bin := sanitizedProgram(t, osExitProgram, "")
	code, out := runSanitized(t, bin)
	if code != 42 || out != "exiting" {
		t.Fatalf("exit %d, output %q; want 42 and %q", code, out, "exiting")
	}
}

const fsRoundTripProgram = `
import "std/core"
import "std/fs"
import "std/io"
import "std/os"

fn join2(a: str, b: str) -> str {
    var sb = core.Builder.new()
    sb.push(a)
    sb.push("/")
    sb.push(b)
    return sb.to_str()
}

fn run_fs(root: str) -> Result<i32, fs.Error> {
    // 1. mkdir_all (nested + idempotent)
    let sub = join2(join2(root, "a"), "b")
    let _ = fs.mkdir_all(sub)?
    let _ = fs.mkdir_all(sub)?
    let dm = fs.metadata(sub)?
    if !dm.is_dir() || dm.is_file() { return Result.Ok(10) }

    // 2. write_file, read_file, append_file, metadata, exists
    let p1 = join2(sub, "note.txt")
    let w1 = fs.write_file(p1, "hello ")?
    if w1 != 6 { return Result.Ok(11) }
    let w2 = fs.append_file(p1, "aster")?
    if w2 != 5 { return Result.Ok(12) }
    if !fs.exists(p1) { return Result.Ok(13) }

    let content = fs.read_file(p1)?
    if content != "hello aster" { return Result.Ok(14) }

    let fm = fs.metadata(p1)?
    if !fm.is_file() || fm.is_dir() || fm.size() != 11 || fm.mtime_ms() <= 0 {
        return Result.Ok(15)
    }

    // 3. File open_rw, seek, partial read, write, sync, fstat, binary bytes (including NUL)
    var bin_data = core.Builder.new()
    bin_data.push("AB")
    unsafe { bin_data.push_byte(0) }
    bin_data.push("CD")
    let p2 = join2(sub, "bin.dat")
    {
        var f = fs.open_rw(p2)?
        let _ = f.write(bin_data.to_str())?
        let _ = f.sync()?
        let pos0 = f.seek(0, fs.SEEK_START)?
        if pos0 != 0 { return Result.Ok(16) }
        let part1 = f.read(2)?
        if part1 != "AB" { return Result.Ok(17) }
        let rest = f.read_all()?
        if rest.len() != 3 || rest[0] != 0 || rest[1] != 67 || rest[2] != 68 {
            return Result.Ok(18)
        }
        let end_pos = f.seek(0, fs.SEEK_END)?
        if end_pos != 5 { return Result.Ok(19) }
        let fmeta = f.metadata()?
        if fmeta.size() != 5 || !fmeta.is_file() { return Result.Ok(20) }
    }

    // 4. rename + read_dir
    let p3 = join2(sub, "moved.txt")
    let _ = fs.rename(p1, p3)?
    if fs.exists(p1) || !fs.exists(p3) { return Result.Ok(21) }

    let entries = fs.read_dir(sub)?
    if entries.len() != 2 { return Result.Ok(22) }
    if !entries.contains("moved.txt") || !entries.contains("bin.dat") {
        return Result.Ok(23)
    }

    // 5. remove + remove_dir + error handling (missing file, embedded NUL path)
    let _ = fs.remove(p2)?
    let _ = fs.remove(p3)?
    let _ = fs.remove_dir(sub)?
    if fs.exists(sub) { return Result.Ok(24) }

    match fs.open(p1) {
        Result.Ok(f) => { return Result.Ok(25) }
        Result.Err(e) => {
            if !e.op().eq(fs.Op.Open) || e.code() <= 0 { return Result.Ok(26) }
            var msg = core.Builder.new()
            msg.push(e)
            if msg.len() == 0 { return Result.Ok(27) }
        }
    }
    var nul_path = core.Builder.new()
    nul_path.push(root)
    unsafe { nul_path.push_byte(0) }
    nul_path.push("x")
    match fs.open(nul_path.to_str()) {
        Result.Ok(f) => { return Result.Ok(28) }
        Result.Err(e) => {}
    }
    match fs.rename(nul_path.to_str(), p1) {
        Result.Ok(_) => { return Result.Ok(29) }
        Result.Err(e) => {
            if !e.op().eq(fs.Op.Rename) || e.code() <= 0 { return Result.Ok(30) }
        }
    }

    // Empty print/eprint must not pass a NULL Builder pointer to fwrite (UBSan regression).
    io.print("")
    io.eprint("")

    return Result.Ok(0)
}

fn main() -> i32 {
    let argv = os.args()
    if argv.len() < 2 { return 99 }
    match run_fs(argv[1]) {
        Result.Ok(code) => {
            if code == 0 {
                io.println("fs ok")
            }
            return code
        }
        Result.Err(e) => {
            io.eprintln(e)
            return 98
        }
    }
}
`

func TestStdFsRoundTripAndMetadata(t *testing.T) {
	t.Parallel()
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			bin := sanitizedProgram(t, fsRoundTripProgram, san)
			tmp := t.TempDir()
			outBytes, err := exec.Command(bin, tmp).CombinedOutput()
			out := string(outBytes)
			if err != nil {
				t.Fatalf("run failed (%v):\n%s", err, out)
			}
			if !strings.Contains(out, "fs ok") || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("unexpected output:\n%s", out)
			}
		})
	}
}
