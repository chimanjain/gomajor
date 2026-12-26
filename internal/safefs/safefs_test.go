package safefs

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestReadLimitedFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	t.Run("ValidFile", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(dir, "ok.txt")
		if err := os.WriteFile(p, []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := ReadLimitedFile(p, 10)
		if err != nil || string(got) != "hello" {
			t.Errorf("ReadLimitedFile = (%q, %v), want (hello, nil)", string(got), err)
		}
	})

	t.Run("TooLarge", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(dir, "big.txt")
		if err := os.WriteFile(p, bytes.Repeat([]byte("a"), 11), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadLimitedFile(p, 10); err == nil {
			t.Error("expected error for oversized file, got nil")
		}
	})

	t.Run("NonRegular", func(t *testing.T) {
		t.Parallel()
		if _, err := ReadLimitedFile(dir, 10); err == nil {
			t.Error("expected error for directory, got nil")
		}
	})
}
