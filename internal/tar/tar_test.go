package tar

import (
	gotar "archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type readEntry struct {
	Name string
	Kind Kind
	Data []byte
}

func readArchive(archive []byte) ([]readEntry, error) {
	var entries []readEntry
	err := Walk(bytes.NewReader(archive), func(e Entry, data io.Reader) error {
		out := readEntry{Name: e.Name, Kind: e.Kind}
		if e.Kind == File {
			var err error
			out.Data, err = io.ReadAll(data)
			if err != nil {
				return err
			}
		}
		entries = append(entries, out)
		return nil
	})
	return entries, err
}

// readWithGo is Read, but with Go's package.
func readWithGo(archive []byte) ([]readEntry, error) {
	var entries []readEntry
	r := gotar.NewReader(bytes.NewReader(archive))
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
		e := readEntry{Name: h.Name, Kind: Other}
		switch h.Typeflag {
		case gotar.TypeXGlobalHeader:
			continue
		case gotar.TypeDir:
			e.Kind = Dir
		case gotar.TypeReg:
			e.Kind = File
			if e.Data, err = io.ReadAll(r); err != nil {
				return nil, err
			}
		}
		entries = append(entries, e)
	}
}

func describe(entries []readEntry) string {
	var sb strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&sb, "%d %q %q\n", e.Kind, e.Name, e.Data)
	}
	return sb.String()
}

func sameAsGo(t *testing.T, archive []byte) {
	t.Helper()
	want, err := readWithGo(archive)
	if err != nil {
		t.Fatalf("Go's package: %v", err)
	}
	if len(want) == 0 {
		t.Fatal("the archive is empty")
	}
	got, err := readArchive(archive)
	if err != nil {
		t.Fatal(err)
	}
	if describe(got) != describe(want) {
		t.Errorf("got:\n%s\nwant:\n%s", describe(got), describe(want))
	}
}

// goArchive has an entry of each kind, in one of the formats that Go writes.
func goArchive(t *testing.T, format gotar.Format) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gotar.NewWriter(&buf)
	add := func(name string, kind byte, link, data string) {
		h := &gotar.Header{Name: name, Typeflag: kind, Linkname: link, Size: int64(len(data)), Mode: 0644, Format: format}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, data); err != nil {
			t.Fatal(err)
		}
	}
	if format == gotar.FormatPAX {
		if err := w.WriteHeader(&gotar.Header{Typeflag: gotar.TypeXGlobalHeader, PAXRecords: map[string]string{"path": "not this", "comment": "a commit"}}); err != nil {
			t.Fatal(err)
		}
	}
	add("d/", gotar.TypeDir, "", "")
	add("d/empty", gotar.TypeReg, "", "")
	add("d/block", gotar.TypeReg, "", strings.Repeat("x", blockSize))
	add("d/more", gotar.TypeReg, "", strings.Repeat("y", blockSize+1))
	add("d/"+strings.Repeat("dir/", 30)+"file", gotar.TypeReg, "", "a long name")
	add("d/after", gotar.TypeReg, "", "a short name")
	add("d/sym", gotar.TypeSymlink, "more", "")
	add("d/hard", gotar.TypeLink, "d/more", "")
	add("d/fifo", gotar.TypeFifo, "", "")
	add("../up", gotar.TypeReg, "", "up")
	add("/absolute", gotar.TypeReg, "", "absolute")
	if format != gotar.FormatUSTAR {
		add("d/"+strings.Repeat("n", 300), gotar.TypeReg, "", "a longer name")
		add("d/long link", gotar.TypeSymlink, strings.Repeat("l", 300), "")
		add("d/caf\u00e9-cafe\u0301-\u4e16", gotar.TypeReg, "", "accents")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

var goFormats = map[string]gotar.Format{"ustar": gotar.FormatUSTAR, "pax": gotar.FormatPAX, "gnu": gotar.FormatGNU}

func TestReadWhatGoWrites(t *testing.T) {
	for name, format := range goFormats {
		t.Run(name, func(t *testing.T) { sameAsGo(t, goArchive(t, format)) })
	}
}

func TestReadWhatTarAndGitWrite(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{
		"a.txt": "hello", "empty": "", "caf\u00e9": "accent", "a b": "space",
		strings.Repeat("dir/", 20) + "deep":                         "deep",
		strings.Repeat("directory/", 12) + strings.Repeat("n", 120): "deeper",
	} {
		path := filepath.Join(dir, "p", name)
		if len(data) > 5 { // also data of more than a block
			data = strings.Repeat(data, 200)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("a.txt", filepath.Join(dir, "p", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, "p", "a.txt"), filepath.Join(dir, "p", "hard")); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, name string, args ...string) []byte {
		t.Helper()
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s not installed", name)
		}
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Skipf("%s %v: %v\n%s", name, args, err, &stderr) // GNU tar and bsdtar know different formats
		}
		return out
	}
	for _, format := range []string{"gnu", "oldgnu", "gnutar", "pax", "posix"} {
		t.Run("tar "+format, func(t *testing.T) {
			sameAsGo(t, run(t, "tar", "--format="+format, "-cf", "-", "p"))
		})
	}
	for _, format := range []string{"ustar", "v7"} { // these have no room for the longest name
		t.Run("tar "+format, func(t *testing.T) {
			sameAsGo(t, run(t, "tar", "--format="+format, "-cf", "-", "p/a.txt", "p/link", "p/hard", "p/a b", "p/dir"))
		})
	}
	t.Run("git", func(t *testing.T) {
		run(t, "git", "init", "-q")
		run(t, "git", "add", ".")
		run(t, "git", "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-qm", "x")
		sameAsGo(t, run(t, "git", "archive", "--prefix=x-1.0/", "HEAD"))
	})
}

// A damaged archive is an error, or gives what Go's package gives. It never gives other files, and never panics.
func TestReadDamaged(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for name, format := range goFormats {
		t.Run(name, func(t *testing.T) {
			whole := goArchive(t, format)
			agreed := 0
			for range 20000 {
				damaged := bytes.Clone(whole)
				for range 1 + rng.Intn(3) {
					block := damaged[rng.Intn(len(damaged)/blockSize)*blockSize:][:blockSize]
					fields := []int{rng.Intn(blockSize), rng.Intn(100), 124 + rng.Intn(12), 156, 257 + rng.Intn(8), 345 + rng.Intn(24)}
					block[fields[rng.Intn(len(fields))]] = []byte{0, ' ', '0', '5', '7', 'x', 'L', 'S', 0x80, 0xff, byte(rng.Intn(256))}[rng.Intn(11)]
					if rng.Intn(4) > 0 { // mostly with a checksum that is right again
						copy(block[148:156], "        ")
						sum := 0
						for _, c := range block {
							sum += int(c)
						}
						copy(block[148:156], fmt.Sprintf("%06o\x00 ", sum))
					}
				}
				if rng.Intn(4) == 0 {
					damaged = damaged[:rng.Intn(len(damaged))]
				}
				got, err := readArchive(damaged)
				if err != nil {
					continue
				}
				want, err := readWithGo(damaged)
				if err != nil {
					continue // such as a bad owner, which Read does not look at
				}
				agreed++
				if describe(got) != describe(want) {
					t.Fatalf("got:\n%s\nwant:\n%s", describe(got), describe(want))
				}
			}
			if agreed < 1000 {
				t.Errorf("only %d damaged archives were read by both", agreed)
			}
		})
	}
}

func TestReadRejects(t *testing.T) {
	whole := goArchive(t, gotar.FormatGNU)
	sparse := bytes.Clone(whole[:blockSize])
	sum, _ := parseNumber(sparse[148:156])
	sum += 'S' - int64(sparse[156])
	sparse[156] = 'S'
	copy(sparse[148:156], fmt.Sprintf("%06o\x00 ", sum))
	for name, tc := range map[string]struct {
		archive []byte
		want    string
	}{
		"not an archive":  {bytes.Repeat([]byte("<html>"), 200), "not a tar archive"},
		"cut in a header": {whole[:100], "cut short"},
		"cut in a file":   {whole[:3*blockSize], "cut short"}, // after the header of d/block
		"sparse":          {sparse, "sparse"},
		"zeros inside":    {append(make([]byte, blockSize), whole...), "zeros"},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := readArchive(tc.archive); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want an error with %q, got %v, %v", tc.want, got, err)
			}
		})
	}
}
