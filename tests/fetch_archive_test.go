package tests

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/pkg"
)

func packArchive(t *testing.T, format tar.Format, entries []tar.Header, contents []string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for i, hdr := range entries {
		hdr.Format = format
		hdr.Size = int64(len(contents[i]))
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(contents[i])); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fetchURL fetches a project that depends on url, and returns the directory and checksum of the dependency.
func fetchURL(t *testing.T, url string) (dir, sum string, err error) {
	t.Helper()
	proj, cache := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(proj, "aster.pkg"), fmt.Sprintf("[deps]\n\"@acme/x\" = { url = %q }\n", url))
	lf, err := pkg.Fetch(proj, cache)
	left, globErr := filepath.Glob(filepath.Join(cache, "src", ".fetch-*"))
	if globErr != nil || len(left) != 0 {
		t.Errorf("the fetch left %v, %v", left, globErr)
	}
	if err != nil {
		return "", "", err
	}
	sum = lf.Packages["@acme/x"].SHA256
	return filepath.Join(cache, "src", sum), sum, nil
}

func serve(t *testing.T, data []byte) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(data) }))
	t.Cleanup(srv.Close)
	return srv.URL + "/x.tar.gz"
}

// The checksums are from before archives were unpacked with tar, so they show that an aster.lock from then still matches.
func TestFetchArchiveEntries(t *testing.T) {
	t.Parallel()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret")
	writeFile(t, secret, "secret")
	var entries []tar.Header
	var contents []string
	add := func(name string, kind byte, link, content string) {
		entries = append(entries, tar.Header{Name: name, Typeflag: kind, Linkname: link, Mode: 0755, Uname: "a b", Gname: "c d"})
		contents = append(contents, content)
	}
	add("x-1.0/", tar.TypeDir, "", "")
	add("x-1.0/x.aster", tar.TypeReg, "", "replaced below")
	add("x-1.0/empty", tar.TypeReg, "", "")
	add("x-1.0/a b -> c", tar.TypeReg, "", "spaces\n")
	add("x-1.0/caf\u00e9-cafe\u0301", tar.TypeReg, "", "both forms of an accent")
	add("x-1.0/back\\slash\\n", tar.TypeReg, "", "backslash")
	add("x-1.0/new\nline\ttab", tar.TypeReg, "", "newline")
	add("x-1.0/"+strings.Repeat("long/", 40)+"\u4e16", tar.TypeReg, "", "long")
	add("x-1.0/*", tar.TypeReg, "", "star")
	add("x-1.0/._x.aster", tar.TypeReg, "", "not metadata")
	add("x-1.0/link", tar.TypeSymlink, "x.aster", "")
	add("x-1.0/hard", tar.TypeLink, "x-1.0/x.aster", "")
	add("x-1.0/fifo", tar.TypeFifo, "", "")
	add("x-1.0/out", tar.TypeSymlink, outside, "")
	add("x-1.0/out/secret", tar.TypeReg, "", "through a symlink")
	add("x-1.0/file", tar.TypeSymlink, secret, "")
	add("x-1.0/file", tar.TypeReg, "", "over a symlink")
	add("x-1.0/hardout", tar.TypeLink, secret, "")
	add("x-1.0/hardout", tar.TypeReg, "", "over a hard link")
	add("../up", tar.TypeReg, "", "up")
	add("x-1.0/../../up", tar.TypeReg, "", "up from inside")
	add(filepath.Join(outside, "absolute"), tar.TypeReg, "", "absolute")
	add("./x-1.0/sub/../dots", tar.TypeReg, "", "dots inside")
	add("x-1.0/x.aster", tar.TypeReg, "", "the last one counts")

	for _, tc := range []struct {
		name   string
		format tar.Format
	}{{"pax", tar.FormatPAX}, {"gnu", tar.FormatGNU}} {
		t.Run(tc.name, func(t *testing.T) {
			dir, sum, err := fetchURL(t, serve(t, packArchive(t, tc.format, entries, contents)))
			if err != nil {
				t.Fatal(err)
			}
			if want := "d16a85422ba5a68fe1d27f07b0a0a1bbae25be300a25475aec18e23b38c628ab"; sum != want {
				t.Errorf("checksum %s, want %s", sum, want)
			}
			err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				info, err := d.Info()
				if err == nil && (!info.Mode().IsRegular() || info.Mode().Perm()&0111 != 0) {
					t.Errorf("%s has mode %v", path, info.Mode())
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
	if got, err := os.ReadFile(secret); err != nil || string(got) != "secret" {
		t.Errorf("a file outside the package now holds %q, %v", got, err)
	}
	if files, err := os.ReadDir(outside); err != nil || len(files) != 1 {
		t.Errorf("files outside the package: %v, %v", files, err)
	}
}

func TestFetchArchiveFails(t *testing.T) {
	t.Parallel()
	whole := makeTarGz(t, "x/", map[string]string{"x.aster": strings.Repeat("pub fn x() {}\n", 100)})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cut-short":
			w.Header().Set("Content-Length", fmt.Sprint(len(whole)))
			_, _ = w.Write(whole[:len(whole)/2])
		case "/half":
			_, _ = w.Write(whole[:len(whole)/2])
		case "/page":
			_, _ = w.Write([]byte("<html>sign in</html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	local := filepath.Join(t.TempDir(), "x.tar.gz")
	writeFile(t, local, string(whole))
	for _, tc := range []struct{ name, url, want string }{
		{"not found", srv.URL + "/missing", "404"},
		{"cut short", srv.URL + "/cut-short", "download "},
		{"half an archive", srv.URL + "/half", "unpack "},
		{"not an archive", srv.URL + "/page", "unpack "},
		{"nobody listens", "http://127.0.0.1:1/x.tar.gz", "download "},
		{"another scheme", "file://" + local, "must start with https://"},
		{"an option", "--version", "must start with https://"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := fetchURL(t, tc.url); err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "@acme/x") {
				t.Errorf("want an error about @acme/x with %q, got %v", tc.want, err)
			}
		})
	}
}

// Not parallel, since it changes PATH.
func TestFetchArchiveTools(t *testing.T) {
	url := serve(t, makeTarGz(t, "x/", map[string]string{"x.aster": "pub fn x() {}\n"}))
	programs := map[string]string{}
	for _, name := range []string{"curl", "wget", "tar", "gzip"} {
		programs[name], _ = exec.LookPath(name)
	}
	for _, tc := range []struct{ tools, want string }{
		{"curl tar gzip", ""},
		{"wget tar gzip", ""},
		{"tar gzip", "curl or GNU Wget"},
		{"curl", "unpacked with tar, which was not found"},
	} {
		t.Run(tc.tools, func(t *testing.T) {
			bin := t.TempDir()
			for _, name := range strings.Fields(tc.tools) {
				if programs[name] == "" {
					t.Skipf("%s not installed", name)
				}
				if err := os.Symlink(programs[name], filepath.Join(bin, name)); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", bin)
			_, _, err := fetchURL(t, url)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("want an error with %q, got %v", tc.want, err)
			}
		})
	}
}
