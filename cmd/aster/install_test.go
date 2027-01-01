package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"aster-lang/internal/version"
)

// release puts an archive and its checksum in dir, where the curl of installRelease finds them.
func release(t *testing.T, dir string, pack func(archive string) *exec.Cmd) {
	t.Helper()
	name := fmt.Sprintf("aster-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	archive := filepath.Join(dir, name)
	if out, err := pack(archive).CombinedOutput(); err != nil {
		t.Fatalf("make the archive: %v\n%s", err, out)
	}
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "SHA256SUMS"), fmt.Sprintf("%x  %s\n", sha256.Sum256(data), name))
}

// fakeRelease is a release whose aster only prints its version, or fails if that is empty.
func fakeRelease(t *testing.T, dir, version string) {
	t.Helper()
	release(t, dir, func(archive string) *exec.Cmd {
		bin := filepath.Join(t.TempDir(), "aster")
		script := "#!/bin/sh\necho aster " + version + "\n"
		if version == "" {
			script = "#!/bin/sh\nexit 1\n"
		}
		if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
		return exec.Command("../../scripts/archive.sh", bin, archive)
	})
}

func installRelease(t *testing.T, dir, home string) (string, error) {
	t.Helper()
	tools := t.TempDir()
	// The script calls curl ... <url> -o <file>.
	curl := "#!/bin/sh\nfor arg; do\n\tcase \"$arg\" in https://*) url=$arg ;; esac\n\tout=$arg\ndone\ncp \"$RELEASE/${url##*/}\" \"$out\"\n"
	if err := os.WriteFile(filepath.Join(tools, "curl"), []byte(curl), 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "../../install.sh")
	cmd.Env = append(os.Environ(), "PATH="+tools+":"+os.Getenv("PATH"), "RELEASE="+dir, "ASTER_HOME="+home, beAster+"=1")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func mustInstall(t *testing.T, dir, home string) {
	t.Helper()
	if out, err := installRelease(t, dir, home); err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
}

// installed checks which version bin/aster leads to and which ones there are.
func installed(t *testing.T, home, current string, versions ...string) {
	t.Helper()
	if link, err := os.Readlink(filepath.Join(home, "bin", "aster")); err != nil || link != "../versions/"+current+"/bin/aster" {
		t.Errorf("bin/aster leads to %q, %v, want %s", link, err, current)
	}
	entries, err := os.ReadDir(filepath.Join(home, "versions"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, " ") != strings.Join(versions, " ") {
		t.Errorf("versions: %v, want %v", got, versions)
	}
}

// The archive of a release, installed by install.sh, makes, runs and tests a project. Installing it again repairs it.
func TestInstallScript(t *testing.T) {
	needCC(t)
	dir, home := t.TempDir(), filepath.Join(t.TempDir(), "aster home")
	release(t, dir, func(archive string) *exec.Cmd {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		return exec.Command("../../scripts/archive.sh", self, archive)
	})
	// An earlier install.sh put the binary itself there.
	writeFile(t, filepath.Join(home, "bin", "aster"), "old")
	current := "v" + version.Number
	mustInstall(t, dir, home)
	installed(t, home, current, current)
	if err := os.RemoveAll(filepath.Join(home, "versions", current, "std")); err != nil {
		t.Fatal(err)
	}
	mustInstall(t, dir, home)
	installed(t, home, current, current)

	bin, work, cache := filepath.Join(home, "bin", "aster"), t.TempDir(), t.TempDir()
	for _, args := range []string{"init", "run", "test"} {
		if out, err := asterCmd(bin, work, cache, args).CombinedOutput(); err != nil {
			t.Fatalf("aster %s: %v\n%s", args, err, out)
		}
	}
}

// An upgrade keeps the version that was in use, and nothing older. One that does not run changes nothing.
func TestInstallScriptUpgrades(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(home, "versions", "vendor", "notes.txt"), "not Aster's")
	for _, v := range []string{"v0.1.0", "v0.2.0", "v0.3.0", "v0.3.0"} {
		fakeRelease(t, dir, v)
		mustInstall(t, dir, home)
	}
	installed(t, home, "v0.3.0", "v0.2.0", "v0.3.0", "vendor")

	for _, bad := range []string{"", "../../elsewhere", "v1/../../x"} {
		fakeRelease(t, dir, bad)
		if out, err := installRelease(t, dir, home); err == nil {
			t.Errorf("a release with version %q was installed:\n%s", bad, out)
		}
		installed(t, home, "v0.3.0", "v0.2.0", "v0.3.0", "vendor")
	}

	// Going back installs an older version like any other.
	fakeRelease(t, dir, "v0.2.0")
	mustInstall(t, dir, home)
	installed(t, home, "v0.2.0", "v0.2.0", "v0.3.0", "vendor")
}

// A release up to v0.0.11 is one binary without files beside it.
func TestInstallScriptSingleBinaryRelease(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	release(t, dir, func(archive string) *exec.Cmd {
		stage := t.TempDir()
		if err := os.WriteFile(filepath.Join(stage, "aster"), []byte("#!/bin/sh\necho aster v0.0.11\n"), 0755); err != nil {
			t.Fatal(err)
		}
		return exec.Command("tar", "-czf", archive, "-C", stage, "aster")
	})
	mustInstall(t, dir, home)
	installed(t, home, "v0.0.11", "v0.0.11")
}

// The Aster code in selfhost/ passes its own tests and is formatted.
func TestSelfhostPackages(t *testing.T) {
	needCC(t)
	dir := filepath.Join(t.TempDir(), "selfhost")
	if err := os.CopyFS(dir, os.DirFS("../../selfhost")); err != nil {
		t.Fatal(err)
	}
	bin, cache := installedAster(t), t.TempDir()
	for _, args := range [][]string{{"test", "./..."}, {"fmt", "--check", "./..."}} {
		if out, err := asterCmd(bin, dir, cache, args...).CombinedOutput(); err != nil {
			t.Fatalf("aster %v: %v\n%s", args, err, out)
		}
	}
}
