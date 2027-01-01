package pkg

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// fetchTarball downloads the .tar.gz archive at url and unpacks it into destDir.
func fetchTarball(url, destDir string) error {
	tar, err := findTar()
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp(filepath.Dir(destDir), ".fetch-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	if err := download(url, filepath.Join(work, archiveName)); err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	if err := tar.unpack(work, destDir); err != nil {
		return fmt.Errorf("unpack %s: %w", url, err)
	}
	return unwrapSingleDir(destDir)
}

// download writes what is at url to the file dest, with curl or else GNU Wget, as install.sh does. It ignores their
// configuration files, which could turn off the check of certificates.
func download(url, dest string) error {
	scheme, _, _ := strings.Cut(url, "://")
	if scheme = strings.ToLower(scheme); scheme != "http" && scheme != "https" {
		return errors.New("the url must start with https:// or http://")
	}
	var cmd *exec.Cmd
	if _, err := exec.LookPath("curl"); err == nil {
		cmd = exec.Command("curl", "-q", "--proto", "=http,https", "--proto-redir", "=http,https", "--globoff", "-fsSL", "-o", dest, "--url", url)
	} else if strings.HasPrefix(toolVersion("wget"), "GNU Wget ") {
		cmd = exec.Command("wget", "--no-config", "--no-verbose", "--tries=1", "-O", dest, url)
	} else {
		return errors.New("a url dependency is downloaded with curl or GNU Wget, and neither was found; install curl")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w\n%s", cmd.Args[0], err, bytes.TrimSpace(out))
	}
	return nil
}

// toolVersion is what the program name prints for --version, or "" if it can't be run.
func toolVersion(name string) string {
	out, err := exec.Command(name, "--version").Output()
	if err != nil {
		return ""
	}
	return string(out)
}

const archiveName = "archive.tar.gz"

// tarTool is one of the two tar programs whose lists unpack can read.
type tarTool struct {
	options   []string
	sizeField int // the column of the size in a verbose list
}

func findTar() (tarTool, error) {
	if _, err := exec.LookPath("tar"); err != nil {
		return tarTool{}, errors.New("a url dependency is unpacked with tar, which was not found; install it")
	}
	version := toolVersion("tar")
	switch {
	case strings.Contains(version, "GNU tar"):
		return tarTool{sizeField: 2}, nil
	case strings.HasPrefix(version, "bsdtar"):
		// On macOS, it would otherwise leave out the files whose name starts with "._".
		return tarTool{options: []string{"--options", "!mac-ext"}, sizeField: 4}, nil
	}
	return tarTool{}, errors.New("a url dependency is unpacked with GNU tar or bsdtar, and the tar that was found is neither; install one of them")
}

// unpack writes the files and directories of the archive in work to destDir. Tar itself creates nothing: it lists the
// entries and prints what the files hold, one after another. So no link in an archive is ever created or followed, and
// the same archive gives the same files with every tar. aster.lock depends on that.
func (t tarTool) unpack(work, destDir string) error {
	var names, details bytes.Buffer
	if err := t.run(work, "-tPzf", &names); err != nil {
		return err
	}
	if err := t.run(work, "-tvPzf", &details); err != nil {
		return err
	}
	contents, err := os.Create(filepath.Join(work, "contents"))
	if err != nil {
		return err
	}
	defer contents.Close()
	if err := t.run(work, "-xOPzf", contents); err != nil {
		return err
	}

	entries, err := t.parseEntries(names.String(), details.String())
	if err != nil {
		return err
	}
	var total int64
	for _, e := range entries {
		total += e.size
	}
	if info, err := contents.Stat(); err != nil {
		return err
	} else if info.Size() != total {
		return fmt.Errorf("tar printed %d bytes, but its list of the files adds up to %d", info.Size(), total)
	}
	if _, err := contents.Seek(0, io.SeekStart); err != nil {
		return err
	}
	for _, e := range entries {
		if err := e.write(destDir, contents); err != nil {
			return err
		}
	}
	return nil
}

// run runs tar on the archive in work and writes what it prints to stdout.
func (t tarTool) run(work, mode string, stdout io.Writer) error {
	// -P keeps names as they are; write checks them. In the C locale, names have escapes for all but ASCII.
	args := append(append([]string{}, t.options...), "--numeric-owner", mode, archiveName)
	cmd := exec.Command("tar", args...)
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TAR_OPTIONS=")
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && onlyNameWarnings(stderr.String()) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("tar: %w\n%s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// onlyNameWarnings reports whether bsdtar failed only because a name is not ASCII. It still gives the name unchanged,
// while in a UTF-8 locale it may change how the name is encoded, and with it the checksum.
func onlyNameWarnings(stderr string) bool {
	found := false
	for line := range strings.Lines(stderr) {
		if strings.Contains(line, " can't be converted from UTF-8 to current locale") {
			found = true
		} else if !strings.Contains(line, "Error exit delayed from previous errors") {
			return false
		}
	}
	return found
}

// tarEntry is an entry of an archive. kind is the first letter of its mode: '-' for a file, 'd' for a directory.
type tarEntry struct {
	name string
	kind byte
	size int64 // 0 if it is not a file
}

// parseEntries reads the two lists that tar prints, which have a line for each entry. Only one has the names alone.
func (t tarTool) parseEntries(names, details string) ([]tarEntry, error) {
	nameLines := strings.Split(strings.TrimSuffix(names, "\n"), "\n")
	detailLines := strings.Split(strings.TrimSuffix(details, "\n"), "\n")
	if len(nameLines) != len(detailLines) {
		return nil, fmt.Errorf("tar listed %d names, but details of %d", len(nameLines), len(detailLines))
	}
	if names == "" {
		return nil, nil
	}
	entries := make([]tarEntry, 0, len(nameLines))
	for i, detail := range detailLines {
		name, err := unescapeName(nameLines[i])
		if err != nil {
			return nil, fmt.Errorf("unexpected name from tar: %q", nameLines[i])
		}
		fields := strings.Fields(detail)
		if len(fields) <= t.sizeField {
			return nil, fmt.Errorf("unexpected line from tar: %q", detail)
		}
		e := tarEntry{name: name, kind: detail[0]}
		if e.kind == '-' {
			if e.size, err = strconv.ParseInt(fields[t.sizeField], 10, 64); err != nil || e.size < 0 {
				return nil, fmt.Errorf("unexpected size from tar: %q", detail)
			}
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// unescapeName undoes the escapes in a name that tar lists, such as \n and \303.
func unescapeName(s string) (string, error) {
	var sb strings.Builder
	for {
		i := strings.IndexByte(s, '\\')
		if i < 0 {
			sb.WriteString(s)
			return sb.String(), nil
		}
		sb.WriteString(s[:i])
		c, _, rest, err := strconv.UnquoteChar(s[i:], 0)
		if err != nil {
			return "", err
		}
		sb.WriteByte(byte(c))
		s = rest
	}
}

// write creates e in destDir, with what it holds from contents. It skips links, other special files, and names that are
// absolute or lead out of destDir.
func (e tarEntry) write(destDir string, contents io.Reader) error {
	clean := filepath.Clean(e.name)
	target := filepath.Join(destDir, clean)
	skip := clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean)
	switch {
	case e.kind == '-' && skip:
		_, err := io.CopyN(io.Discard, contents, e.size)
		return err
	case e.kind == 'd' && !skip:
		return os.MkdirAll(target, 0755)
	case e.kind != '-':
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	_, err = io.CopyN(f, contents, e.size)
	return errors.Join(err, f.Close())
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
