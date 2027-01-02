package pkg

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"aster-lang/internal/tar"
)

// fetchTarball downloads the .tar.gz archive at url and unpacks it into destDir.
func fetchTarball(url, destDir string) error {
	if _, err := exec.LookPath("gzip"); err != nil {
		return errors.New("a url dependency is decompressed with gzip, which was not found; install it")
	}
	archive, err := os.CreateTemp(filepath.Dir(destDir), ".archive-*")
	if err != nil {
		return err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	encoded, err := download(url, archive.Name())
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}

	if encoded {
		decoded, err := os.CreateTemp(filepath.Dir(destDir), ".archive-*")
		if err != nil {
			return err
		}
		defer os.Remove(decoded.Name())
		defer decoded.Close()
		gzip := exec.Command("gzip", "-dc")
		gzip.Stdin, gzip.Stdout = archive, decoded
		if err := gzip.Run(); err != nil {
			return fmt.Errorf("decode HTTP response %s: %w", url, err)
		}
		if _, err := decoded.Seek(0, io.SeekStart); err != nil {
			return err
		}
		archive = decoded
	}

	// On macOS, gzip also reads other formats, with which a package would work there and nowhere else.
	var magic [2]byte
	if _, err := archive.ReadAt(magic[:], 0); err != nil || magic != [2]byte{0x1f, 0x8b} {
		return fmt.Errorf("decompress %s: this is not a .tar.gz archive", url)
	}
	gzip := exec.Command("gzip", "-dc")
	gzip.Stdin = archive
	var stderr bytes.Buffer
	gzip.Stderr = &stderr
	stream, err := gzip.StdoutPipe()
	if err != nil {
		return fmt.Errorf("decompress %s: %w", url, err)
	}
	if err := gzip.Start(); err != nil {
		return fmt.Errorf("decompress %s: %w", url, err)
	}

	unpackErr := tar.Walk(stream, func(entry tar.Entry, data io.Reader) error {
		return writeEntry(entry, data, destDir)
	})
	// Drain past the tar terminator so gzip can validate its trailer and exit.
	_, drainErr := io.Copy(io.Discard, stream)
	if err := gzip.Wait(); err != nil {
		return fmt.Errorf("decompress %s: gzip: %w\n%s", url, err, bytes.TrimSpace(stderr.Bytes()))
	}
	if drainErr != nil {
		return fmt.Errorf("decompress %s: %w", url, drainErr)
	}
	if unpackErr != nil {
		return fmt.Errorf("unpack %s: %w", url, unpackErr)
	}
	return unwrapSingleDir(destDir)
}

var wgetStatus = regexp.MustCompile(`(?m)^  HTTP/[0-9.]+ ([0-9]{3})(?:[ \r]|$)`)

// download writes the final response body to dest. Its result tells the caller whether to decode an HTTP gzip layer.
func download(rawURL, dest string) (bool, error) {
	address, err := url.Parse(rawURL)
	if err != nil {
		return false, err
	}
	if address.Scheme != "http" && address.Scheme != "https" || address.Host == "" {
		return false, errors.New("the url must start with https:// or http://")
	}
	if _, err := exec.LookPath("curl"); err == nil {
		cmd := exec.Command("curl", "-q", "--proto", "=http,https", "--proto-redir", "=http,https", "--globoff",
			"--path-as-is", "--compressed", "-fsSL", "--output", dest, "--write-out", "%{http_code}", "--url", rawURL)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		status, err := cmd.Output()
		if err != nil {
			return false, fmt.Errorf("curl: %w\n%s", err, bytes.TrimSpace(stderr.Bytes()))
		}
		return false, checkHTTPStatus(string(status))
	}
	if version, err := runTool("wget", "--version"); err == nil && bytes.HasPrefix(version, []byte("GNU Wget ")) {
		for _, segment := range strings.Split(address.EscapedPath(), "/") {
			if segment == "." || segment == ".." {
				return false, errors.New("this URL requires curl to preserve its path segments")
			}
		}
		// Wget can leave an HTTP gzip layer on a .gz download. Request the raw body and read the final headers.
		output, err := runTool("wget", "--no-config", "--no-verbose", "--server-response", "--header", "Accept-Encoding: gzip",
			"--tries=1", "-O", dest, rawURL)
		if err != nil {
			return false, err
		}
		statuses := wgetStatus.FindAllSubmatchIndex(output, -1)
		if len(statuses) == 0 {
			return false, errors.New("wget did not report an HTTP status")
		}
		status := statuses[len(statuses)-1]
		if err := checkHTTPStatus(string(output[status[2]:status[3]])); err != nil {
			return false, err
		}
		for _, line := range strings.Split(string(output[status[1]:]), "\n") {
			name, value, _ := strings.Cut(line, ":")
			if strings.EqualFold(strings.TrimSpace(name), "Content-Encoding") {
				switch strings.ToLower(strings.TrimSpace(value)) {
				case "gzip":
					return true, nil
				case "", "identity":
					return false, nil
				default:
					return false, fmt.Errorf("unsupported HTTP content encoding %q", strings.TrimSpace(value))
				}
			}
		}
		return false, nil
	}
	return false, errors.New("a url dependency is downloaded with curl or GNU Wget, and neither was found; install curl")
}

func checkHTTPStatus(status string) error {
	if status != "200" {
		return fmt.Errorf("HTTP %s", status)
	}
	return nil
}

func runTool(name string, args ...string) ([]byte, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s: %w\n%s", name, err, bytes.TrimSpace(out))
	}
	return out, nil
}

// writeEntry creates e in destDir. It skips links and other special files, so none is ever followed, and names that are
// absolute or lead out of destDir. aster.lock depends on what it skips.
func writeEntry(e tar.Entry, data io.Reader, destDir string) error {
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
		file, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(file, data)
		return errors.Join(copyErr, file.Close())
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
