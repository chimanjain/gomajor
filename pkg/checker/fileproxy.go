package checker

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"

	"github.com/chimanjain/gomajor/internal/safefs"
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

func readRootFile(root *os.Root, relPath string, maxBytes int64) ([]byte, error) {
	f, err := root.Open(relPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return safefs.ReadLimited(f, relPath, maxBytes)
}

func readLatestFromRoot(root *os.Root, relPath string, maxBytes int64) (string, error) {
	data, err := readRootFile(root, relPath, maxBytes)
	if err != nil {
		return "", err
	}
	return parseLatestInfoJSON(data)
}

func readVersionListFromRoot(root *os.Root, relPath string, maxBytes int64) (string, error) {
	data, err := readRootFile(root, relPath, maxBytes)
	if err != nil {
		return "", err
	}
	return latestVersionFromListReader(bytes.NewReader(data))
}

func latestVersionFromListReader(r io.Reader) (string, error) {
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
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if bestStable != "" {
		return bestStable, nil
	}
	return bestPre, nil
}
