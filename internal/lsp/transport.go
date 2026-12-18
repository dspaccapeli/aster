package lsp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

// Transport reads and writes Content-Length framed JSON-RPC 2.0 messages.
type Transport struct {
	r   *bufio.Reader
	w   io.Writer
	wmu sync.Mutex
}

func NewTransport(r io.Reader, w io.Writer) *Transport {
	return &Transport{
		r: bufio.NewReader(r),
		w: w,
	}
}

// ReadMessage reads one Content-Length framed JSON-RPC message.
// Returns io.EOF when the input stream closes cleanly between messages.
func (t *Transport) ReadMessage() ([]byte, error) {
	contentLength := -1
	for {
		line, err := t.r.ReadString('\n')
		if err != nil {
			if err == io.EOF && line == "" && contentLength < 0 {
				return nil, io.EOF
			}
			return nil, err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			if contentLength < 0 {
				// Ignore leading blank lines if any, or reject missing Content-Length?
				// Standard LSP sends headers followed by an empty line.
				continue
			}
			break
		}
		colon := strings.IndexByte(trimmed, ':')
		if colon < 0 {
			continue
		}
		key := strings.TrimSpace(trimmed[:colon])
		val := strings.TrimSpace(trimmed[colon+1:])
		if strings.EqualFold(key, "Content-Length") {
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("invalid Content-Length: %q", val)
			}
			contentLength = n
		}
	}

	body := make([]byte, contentLength)
	if _, err := io.ReadFull(t.r, body); err != nil {
		return nil, err
	}
	return body, nil
}

// WriteMessage marshals msg as JSON and writes it with a Content-Length header.
func (t *Transport) WriteMessage(msg any) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	t.wmu.Lock()
	defer t.wmu.Unlock()
	if _, err := fmt.Fprintf(t.w, "Content-Length: %d\r\n\r\n", len(body)); err != nil {
		return err
	}
	_, err = t.w.Write(body)
	return err
}
