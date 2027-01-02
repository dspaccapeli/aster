// Package tar reads tar archives: the original format, ustar, pax and GNU's. It knows nothing of packages or of where
// files go, so that it can become a package of std.
package tar

import (
	"bytes"
	"errors"
	"fmt"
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
	Data []byte // what a file holds: a part of the archive, not a copy
}

const blockSize = 512

// Read returns the entries of an archive in their order. A name can occur more than once. What it does not understand is
// an error, because skipping it could give other files than the archive has.
func Read(archive []byte) ([]Entry, error) {
	var entries []Entry
	rest := archive
	var longName string       // from a GNU header about the next entry
	var pax map[string]string // from a pax header about the next entry
	for {
		at := len(archive) - len(rest)
		fail := func(err error) ([]Entry, error) { return nil, fmt.Errorf("tar header at byte %d: %w", at, err) }
		if len(rest) == 0 {
			return entries, nil // some programs leave out the two blocks of zeros at the end
		}
		if len(rest) < blockSize {
			return fail(errCutShort)
		}
		block := rest[:blockSize]
		rest = rest[blockSize:]
		if isZero(block) {
			if len(rest) > 0 && (len(rest) < blockSize || !isZero(rest[:blockSize])) {
				return fail(errors.New("a block of zeros inside the archive"))
			}
			return entries, nil
		}

		h, err := parseHeader(block)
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
		if h.size < 0 || h.size > int64(len(rest)) {
			return fail(errCutShort)
		}
		data := rest[:h.size]
		padded := (h.size + blockSize - 1) / blockSize * blockSize
		rest = rest[min(padded, int64(len(rest))):]

		switch h.kind {
		case 'x':
			if pax, err = parsePax(string(data)); err != nil {
				return fail(err)
			}
		case 'L':
			longName = cString(data)
		case 'g', 'K': // a comment of git, say, and the target of a link
		case 'S':
			return fail(errSparse)
		case '0':
			entries = append(entries, Entry{Name: h.name, Kind: File, Data: data})
		case 0: // from before there were kinds
			if strings.HasSuffix(h.name, "/") {
				entries = append(entries, Entry{Name: h.name, Kind: Dir})
			} else {
				entries = append(entries, Entry{Name: h.name, Kind: File, Data: data})
			}
		case '5':
			entries = append(entries, Entry{Name: h.name, Kind: Dir})
		default:
			entries = append(entries, Entry{Name: h.name, Kind: Other})
		}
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
