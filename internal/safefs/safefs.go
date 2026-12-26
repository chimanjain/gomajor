// Package safefs provides bounded, regular-file reading helpers that guard
// against memory exhaustion, non-regular files, and stat/open TOCTOU races.
package safefs

import (
	"bytes"
	"fmt"
	"io"
	"os"
)

// ReadLimitedFile opens path, verifies it is a regular file within maxBytes,
// and returns its contents.
func ReadLimitedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return ReadLimited(f, path, maxBytes)
}

// ReadLimited verifies f is a regular file within maxBytes and returns its contents.
func ReadLimited(f *os.File, label string, maxBytes int64) ([]byte, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("target is not a regular file: %s", label)
	}
	if fi.Size() > maxBytes {
		return nil, fmt.Errorf("file exceeds maximum allowed size (%d bytes): %s", maxBytes, label)
	}

	var buf bytes.Buffer
	if fi.Size() > 0 {
		buf.Grow(int(min(fi.Size(), maxBytes)) + 1)
	}
	if _, err := buf.ReadFrom(io.LimitReader(f, maxBytes+1)); err != nil {
		return nil, err
	}
	if int64(buf.Len()) > maxBytes {
		return nil, fmt.Errorf("file exceeds maximum allowed size (%d bytes): %s", maxBytes, label)
	}
	return buf.Bytes(), nil
}
