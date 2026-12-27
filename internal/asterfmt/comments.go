// Package asterfmt implements the canonical, comment-preserving formatter for Aster source files.
package asterfmt

import (
	"bytes"
	"strings"
)

type comment struct {
	start  int
	end    int
	text   string
	isLine bool
}

// scanComments extracts all line (`//...`) and nested block (`/*...*/`) comments
// from src in byte-offset order, skipping over string and character literals.
func scanComments(src []byte) []comment {
	var out []comment
	n := len(src)
	i := 0
	for i < n {
		ch := src[i]
		if ch == '"' {
			i++
			for i < n && src[i] != '"' {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				i++
			}
			if i < n {
				i++
			}
			continue
		}
		if ch == '\'' {
			i++
			for i < n && src[i] != '\'' {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				i++
			}
			if i < n {
				i++
			}
			continue
		}
		if ch == '/' && i+1 < n && src[i+1] == '/' {
			start := i
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			text := strings.TrimRight(string(src[start:i]), " \t\r")
			out = append(out, comment{start: start, end: i, text: text, isLine: true})
			continue
		}
		if ch == '/' && i+1 < n && src[i+1] == '*' {
			start := i
			i += 2
			depth := 1
			for i < n && depth > 0 {
				if src[i] == '/' && i+1 < n && src[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if src[i] == '*' && i+1 < n && src[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				i++
			}
			out = append(out, comment{start: start, end: i, text: string(src[start:i]), isLine: false})
			continue
		}
		i++
	}
	return out
}

// countNewlines returns the number of '\n' bytes in src[start:end].
func countNewlines(src []byte, start, end int) int {
	if start < 0 {
		start = 0
	}
	if end > len(src) {
		end = len(src)
	}
	if start >= end {
		return 0
	}
	return bytes.Count(src[start:end], []byte{'\n'})
}

// hasNewline reports whether src[start:end] contains a newline.
func hasNewline(src []byte, start, end int) bool {
	return countNewlines(src, start, end) > 0
}
