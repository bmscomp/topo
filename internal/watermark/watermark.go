// Package watermark hides an HMAC of a report in trailing whitespace on its last line,
// one space (0) or tab (1) per bit, so kubectl topo verify can tell whether the file
// changed since topo wrote it. JSON, YAML and Mermaid readers all skip that whitespace.
package watermark

import (
	"bytes"
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"os"
	"slices"
)

// size is the watermark length in bits, and so in whitespace bytes.
const size = 128

var (
	ErrNoMark   = errors.New("no kubectl-topo watermark")
	ErrModified = errors.New("modified since kubectl-topo wrote it")
)

// key is $KUBECTL_TOPO_KEY, else a public default that only catches edits made without
// knowing this package, since anyone can read it.
func key() []byte { return []byte(cmp.Or(os.Getenv("KUBECTL_TOPO_KEY"), "kubectl-topo")) }

func mark(body []byte) []byte {
	h := hmac.New(sha256.New, key())
	h.Write(body)
	sum := h.Sum(nil)
	m := make([]byte, size)
	for i := range m {
		m[i] = " \t"[sum[i/8]>>(7-i%8)&1]
	}
	return m
}

// Sign returns out with its watermark inserted before the final newline.
func Sign(out []byte) []byte {
	body := bytes.TrimSuffix(out, []byte("\n"))
	return slices.Concat(body, mark(body), []byte("\n"))
}

// Verify returns nil when data is a report Sign wrote, unchanged since.
func Verify(data []byte) error {
	data, ok := bytes.CutSuffix(data, []byte("\n"))
	if !ok || len(data) < size || len(bytes.Trim(data[len(data)-size:], " \t")) > 0 {
		return ErrNoMark
	}
	body, m := data[:len(data)-size], data[len(data)-size:]
	if !hmac.Equal(m, mark(body)) {
		return ErrModified
	}
	return nil
}
