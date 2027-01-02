// Package tar reads tar archives: the original format, ustar, pax and GNU's. It knows nothing of packages or of where
// files go, so that it can become a package of std.
package tar

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Kind says what an entry is.
type Kind int

const (
	File  Kind = iota
	Dir        // a directory
	Other      // a link, a device or anything else that is neither
)

// Entry is an entry of an archive. Its name is as the archive has it: it can be absolute or have ".." in it.
type Entry struct {
	Name string
	Kind Kind
}

const blockSize = 512

// Walk reads entries in archive order. The visitor can read the entry's data until it returns.
func Walk(archive io.Reader, visit func(Entry, io.Reader) error) error {
	var longName string
	var pax map[string]string
	var block [blockSize]byte
	var at int64
	for {
		fail := func(err error) error { return fmt.Errorf("tar header at byte %d: %w", at, err) }
		if _, err := io.ReadFull(archive, block[:]); err != nil {
			if err == io.EOF {
				return nil // some programs omit the two zero blocks at the end
			}
			return fail(errCutShort)
		}
		if isZero(block[:]) {
			_, err := io.ReadFull(archive, block[:])
			if err == io.EOF || err == nil && isZero(block[:]) {
				return nil
			}
			return fail(errors.New("a block of zeros inside the archive"))
		}

		h, err := parseHeader(block[:])
		if err != nil {
			return fail(err)
		}
		isMeta := strings.IndexByte("xgLK", h.kind) >= 0
		if !isMeta {
			if v := pax["path"]; v != "" {
				h.name = v
			}
			if longName != "" {
				h.name = longName
			}
			if v := pax["size"]; v != "" {
				if h.size, err = strconv.ParseInt(v, 10, 64); err != nil {
					return fail(fmt.Errorf("bad size %q", v))
				}
			}
			for key := range pax {
				if strings.HasPrefix(key, "GNU.sparse.") {
					return fail(errSparse)
				}
			}
			longName, pax = "", nil
		}
		if strings.IndexByte("123456", h.kind) >= 0 {
			h.size = 0 // links, devices, directories and pipes have no data, whatever their size says
		}
		if h.size < 0 {
			return fail(errCutShort)
		}
		data := &io.LimitedReader{R: archive, N: h.size}
		switch h.kind {
		case 'x', 'L':
			const maxMetadataSize = 1 << 20 // matches Go's archive/tar limit for extended headers
			if h.size > maxMetadataSize {
				return fail(errors.New("extended header exceeds 1 MiB"))
			}
			metadata, err := io.ReadAll(data)
			if err != nil {
				return fail(err)
			}
			if h.kind == 'x' {
				if pax, err = parsePax(string(metadata)); err != nil {
					return fail(err)
				}
			} else {
				longName = cString(metadata)
			}
		case 'g', 'K': // a comment of git, say, and the target of a link
		case 'S':
			return fail(errSparse)
		default:
			kind := Other
			switch {
			case h.kind == '5' || h.kind == 0 && strings.HasSuffix(h.name, "/"):
				kind = Dir
			case h.kind == '0' || h.kind == 0:
				kind = File
			}
			if err := visit(Entry{Name: h.name, Kind: kind}, data); err != nil {
				return fail(err)
			}
		}

		if _, err := io.Copy(io.Discard, data); err != nil {
			return fail(err)
		}
		if data.N != 0 {
			return fail(errCutShort)
		}
		padding := (blockSize - h.size%blockSize) % blockSize
		if _, err := io.Copy(io.Discard, io.LimitReader(archive, padding)); err != nil {
			return fail(err)
		}
		at += blockSize + h.size + padding
	}
}

var (
	errCutShort = errors.New("the archive is cut short")
	errSparse   = errors.New("sparse files are not supported")
)

type header struct {
	name string
	kind byte
	size int64
}

func parseHeader(b []byte) (header, error) {
	sum, err := parseNumber(b[148:156])
	if err != nil || !checksumMatches(b, sum) {
		return header{}, errors.New("wrong checksum; this is not a tar archive, or it is damaged")
	}
	h := header{name: cString(b[:100]), kind: b[156]}
	if h.size, err = parseNumber(b[124:136]); err != nil {
		return header{}, err
	}
	// ustar has room for the start of a long name. GNU has times there.
	prefix := ""
	switch {
	case string(b[257:263]) == "ustar\x00" && string(b[508:512]) == "tar\x00": // the format of star
		prefix = cString(b[345:476])
	case string(b[257:263]) == "ustar\x00":
		prefix = cString(b[345:500])
	case string(b[257:265]) == "ustar  \x00":
		// Go before 1.8 wrote the start of a name there. Without it, the name would be wrong.
		for _, time := range [][]byte{b[345:357], b[357:369]} {
			if _, err := parseNumber(time); err != nil {
				return header{}, err
			}
		}
	}
	if prefix != "" {
		h.name = prefix + "/" + h.name
	}
	return h, nil
}

// checksumMatches reports whether sum is that of the header b, whose own checksum counts as spaces. Some old programs
// added signed bytes.
func checksumMatches(b []byte, sum int64) bool {
	var unsigned, signed int64
	for i, c := range b {
		if i >= 148 && i < 156 {
			c = ' '
		}
		unsigned += int64(c)
		signed += int64(int8(c))
	}
	return sum == unsigned || sum == signed
}

// parseNumber reads octal digits, or a big-endian binary number if the first bit is set, for what octal has no room for.
func parseNumber(b []byte) (int64, error) {
	if b[0]&0x80 == 0 {
		digits := cString(bytes.Trim(b, " \x00"))
		if digits == "" {
			return 0, nil
		}
		n, err := strconv.ParseInt(digits, 8, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("bad number %q", b)
		}
		return n, nil
	}
	n := int64(b[0] & 0x7f)
	for _, c := range b[1:] {
		if n >= 1<<55 {
			return 0, fmt.Errorf("bad number %q", b) // too large, or negative
		}
		n = n<<8 | int64(c)
	}
	return n, nil
}

// parsePax reads records such as "16 path=a/b.txt\n", which start with their own length.
func parsePax(s string) (map[string]string, error) {
	records := make(map[string]string)
	for s != "" {
		digits, _, _ := strings.Cut(s, " ")
		n, err := strconv.Atoi(digits)
		if err != nil || n <= len(digits)+1 || n > len(s) || s[n-1] != '\n' {
			return nil, errors.New("bad pax record")
		}
		key, value, ok := strings.Cut(s[len(digits)+1:n-1], "=")
		if !ok || key == "" || key == "path" && strings.Contains(value, "\x00") {
			return nil, errors.New("bad pax record")
		}
		records[key] = value
		s = s[n:]
	}
	return records, nil
}

// cString is b up to its first zero byte.
func cString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

func isZero(b []byte) bool {
	return len(bytes.Trim(b, "\x00")) == 0
}
