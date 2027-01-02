package pkg

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"aster-lang/internal/tar"
)

// fetchTarball downloads the .tar.gz archive at url and unpacks it into destDir.
func fetchTarball(url, destDir string) error {
	if _, err := exec.LookPath("gzip"); err != nil {
		return errors.New("a url dependency is decompressed with gzip, which was not found; install it")
	}
	compressed, err := download(url)
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	archive, err := gunzip(compressed)
	if err != nil {
		return fmt.Errorf("decompress %s: %w", url, err)
	}
	entries, err := tar.Read(archive)
	if err != nil {
		return fmt.Errorf("unpack %s: %w", url, err)
	}
	for _, e := range entries {
		if err := writeEntry(e, destDir); err != nil {
			return fmt.Errorf("unpack %s: %w", url, err)
		}
	}
	return unwrapSingleDir(destDir)
}

// download returns what is at url. It runs curl or else GNU Wget, as install.sh does, and ignores their configuration
// files, which could turn off the check of certificates.
func download(url string) ([]byte, error) {
	scheme, _, _ := strings.Cut(url, "://")
	if scheme = strings.ToLower(scheme); scheme != "http" && scheme != "https" {
		return nil, errors.New("the url must start with https:// or http://")
	}
	if _, err := exec.LookPath("curl"); err == nil {
		return runTool(nil, "curl", "-q", "--proto", "=http,https", "--proto-redir", "=http,https", "--globoff", "-fsSL", "--url", url)
	}
	if version, err := runTool(nil, "wget", "--version"); err == nil && bytes.HasPrefix(version, []byte("GNU Wget ")) {
		return runTool(nil, "wget", "--no-config", "--no-verbose", "--tries=1", "-O", "-", url)
	}
	return nil, errors.New("a url dependency is downloaded with curl or GNU Wget, and neither was found; install curl")
}

func gunzip(data []byte) ([]byte, error) {
	// On macOS, gzip also reads other formats, with which a package would work there and nowhere else.
	if !bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		return nil, errors.New("this is not a .tar.gz archive")
	}
	return runTool(data, "gzip", "-dc")
}

// runTool runs a program with stdin as its input, and returns what it prints.
func runTool(stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %w\n%s", name, err, bytes.TrimSpace(stderr.Bytes()))
	}
	return stdout.Bytes(), nil
}

// writeEntry creates e in destDir. It skips links and other special files, so none is ever followed, and names that are
// absolute or lead out of destDir. aster.lock depends on what it skips.
func writeEntry(e tar.Entry, destDir string) error {
	clean := filepath.Clean(e.Name)
	if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return nil
	}
	target := filepath.Join(destDir, clean)
	switch e.Kind {
	case tar.Dir:
		return os.MkdirAll(target, 0755)
	case tar.File:
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		return os.WriteFile(target, e.Data, 0644)
	}
	return nil
}

// unwrapSingleDir replaces the only directory in dir, if it has nothing else, with what that holds. Most archives have one.
func unwrapSingleDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != 1 || !entries[0].IsDir() {
		return nil
	}
	sub := filepath.Join(dir, entries[0].Name())
	subEntries, err := os.ReadDir(sub)
	if err != nil {
		return err
	}
	for _, se := range subEntries {
		if err := os.Rename(filepath.Join(sub, se.Name()), filepath.Join(dir, se.Name())); err != nil {
			return err
		}
	}
	_ = os.Remove(sub)
	return nil
}
