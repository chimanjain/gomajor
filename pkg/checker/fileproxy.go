package checker

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"

	"github.com/chimanjain/gomajor/pkg/config"
	"golang.org/x/mod/semver"
)

func fileProxyDir(u *url.URL) string {
	p := u.Path
	// On Windows, file:///C:/path parses with a leading slash before the drive letter.
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.Clean(filepath.FromSlash(p))
}

func (c *Client) fetchFromFileProxy(ctx context.Context, target proxyTarget, escaped string) (string, fetchStatus) {
	if ctx.Err() != nil {
		return "", fetchAbort
	}
	if target.root == nil {
		return "", fetchError
	}

	modRelDir := filepath.FromSlash(escaped)
	latestRelPath := filepath.Join(modRelDir, "@latest")
	if ver, err := readLatestFromRoot(target.root, latestRelPath, config.ProxyResponseMaxBytes); err == nil {
		return ver, fetchOK
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fetchError
	}

	listRelPath := filepath.Join(modRelDir, "@v", "list")
	ver, err := readVersionListFromRoot(target.root, listRelPath, config.ProxyResponseMaxBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fetchNotFound
		}
		return "", fetchError
	}
	if ver != "" {
		return ver, fetchOK
	}
	return "", fetchNotFound
}

func openLimitedRootFile(root *os.Root, relPath string, maxBytes int64) (*os.File, error) {
	f, err := root.Open(relPath)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, os.ErrInvalid
	}
	if fi.Size() > maxBytes {
		_ = f.Close()
		return nil, fmt.Errorf("file exceeds maximum allowed size (%d bytes)", maxBytes)
	}
	return f, nil
}

func readLatestFromRoot(root *os.Root, relPath string, maxBytes int64) (string, error) {
	f, err := openLimitedRootFile(root, relPath, maxBytes)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return "", err
	}
	return parseLatestInfoJSON(data)
}

func readVersionListFromRoot(root *os.Root, relPath string, maxBytes int64) (string, error) {
	f, err := openLimitedRootFile(root, relPath, maxBytes)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return latestVersionFromListReader(io.LimitReader(f, maxBytes)), nil
}

func latestVersionFromListReader(r io.Reader) string {
	var bestStable, bestPre string
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		b := bytes.TrimSpace(scanner.Bytes())
		if len(b) == 0 {
			continue
		}
		v := string(b)
		if !semver.IsValid(v) {
			continue
		}
		if semver.Prerelease(v) == "" {
			if bestStable == "" || semver.Compare(v, bestStable) > 0 {
				bestStable = v
			}
		} else if bestPre == "" || semver.Compare(v, bestPre) > 0 {
			bestPre = v
		}
	}
	if bestStable != "" {
		return bestStable
	}
	return bestPre
}
