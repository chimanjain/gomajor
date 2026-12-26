package checker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

func TestNewClient(t *testing.T) {
	t.Run("Defaults", func(t *testing.T) {
		c := NewClient()
		if c.HTTPClient == nil {
			t.Error("HTTPClient should not be nil")
		}
		if c.ProxyBase != "https://proxy.golang.org" {
			t.Errorf("ProxyBase = %q, want default proxy", c.ProxyBase)
		}
		if len(c.ProxyURLs) != 1 || c.ProxyURLs[0] != "https://proxy.golang.org" {
			t.Errorf("ProxyURLs = %v, want [https://proxy.golang.org]", c.ProxyURLs)
		}
	})

	t.Run("WithOptions", func(t *testing.T) {
		customClient := &http.Client{Timeout: 5 * time.Second}
		urls := []string{"https://proxy1.com", "https://proxy2.com"}

		c := NewClient(
			WithHTTPClient(customClient),
			WithProxyURLs(urls),
			WithDisableMinor(true),
			WithDisableMajor(true),
			WithConcurrencyLimit(5),
		)

		if c.HTTPClient != customClient {
			t.Error("HTTPClient not set by WithHTTPClient")
		}
		if c.ProxyBase != "https://proxy1.com" {
			t.Errorf("ProxyBase = %q, want https://proxy1.com", c.ProxyBase)
		}
		if len(c.ProxyURLs) != 2 {
			t.Errorf("ProxyURLs length = %d, want 2", len(c.ProxyURLs))
		}
		if !c.DisableMinor {
			t.Error("DisableMinor should be true")
		}
		if !c.DisableMajor {
			t.Error("DisableMajor should be true")
		}
	})

	t.Run("WithConcurrencyLimit_Zero", func(t *testing.T) {
		c := NewClient(WithConcurrencyLimit(0))
		if cap(c.sem) == 0 {
			t.Error("sem capacity should not be 0")
		}
	})
}

func TestDefaultClient(t *testing.T) {
	tests := []struct {
		name      string
		goproxy   string
		wantProxy string
		wantURLs  []string
	}{
		{"Default", "", "https://proxy.golang.org", []string{"https://proxy.golang.org"}},
		{"Custom", "https://myproxy.com", "https://myproxy.com", []string{"https://myproxy.com"}},
		{"List", "https://proxy1.com,https://proxy2.com,direct", "https://proxy1.com", []string{"https://proxy1.com", "https://proxy2.com"}},
		{"ListWithOff", "https://proxy1.com,off,https://proxy2.com", "https://proxy1.com", []string{"https://proxy1.com"}},
		{"Direct", "direct", "https://proxy.golang.org", []string{"https://proxy.golang.org"}},
		{"Off", "off", "", nil},
		{"FileProxy", "file:///tmp/goproxy", "file:///tmp/goproxy", []string{"file:///tmp/goproxy"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.goproxy != "" {
				t.Setenv("GOPROXY", tt.goproxy)
			} else {
				_ = os.Unsetenv("GOPROXY")
			}
			c := DefaultClient()
			if c.ProxyBase != tt.wantProxy {
				t.Errorf("DefaultClient() ProxyBase = %s, want %s", c.ProxyBase, tt.wantProxy)
			}
			if len(c.ProxyURLs) != len(tt.wantURLs) {
				t.Fatalf("DefaultClient() ProxyURLs length = %d, want %d", len(c.ProxyURLs), len(tt.wantURLs))
			}
			for i, u := range c.ProxyURLs {
				if u != tt.wantURLs[i] {
					t.Errorf("DefaultClient() ProxyURLs[%d] = %s, want %s", i, u, tt.wantURLs[i])
				}
			}
		})
	}
}

func TestDefaultClient_OptionsAppliedOnce(t *testing.T) {
	callCount := 0
	opt := func(_ *Client) { callCount++ }
	_ = DefaultClient(opt)
	if callCount != 1 {
		t.Errorf("expected option to be invoked exactly once, got %d", callCount)
	}
}

func TestClient_Close(t *testing.T) {
	c := NewClient()
	c.Close()
}

func TestClient_WithLogger(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	c := NewClient(WithLogger(logger))
	if c.Logger != logger {
		t.Error("Logger was not set on Client")
	}

	t.Setenv("GOPROXY", "direct")
	c2 := DefaultClient(WithLogger(logger))
	if c2.Logger != logger {
		t.Error("Logger was not set on DefaultClient")
	}
	if !strings.Contains(logBuf.String(), "GOPROXY value not supported") {
		t.Errorf("Expected fallback warning in custom logger buffer, got: %s", logBuf.String())
	}

	logBuf.Reset()
	_ = DefaultClient(WithLogger(logger), WithProxyURLs([]string{"https://proxy.golang.org"}))
	if strings.Contains(logBuf.String(), "GOPROXY value not supported") {
		t.Errorf("Expected no fallback warning when WithProxyURLs overrides GOPROXY, got: %s", logBuf.String())
	}
}

func TestWithBaseContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := NewClient(WithBaseContext(ctx))
	if c.BaseContext != ctx {
		t.Errorf("expected BaseContext to be set")
	}

	cancel()
	if _, ok := c.latestVersion(context.Background(), "github.com/foo/bar"); ok {
		t.Error("expected latestVersion to fail when BaseContext is cancelled")
	}
}

func TestClient_Retry(t *testing.T) {
	tests := []struct {
		name         string
		firstStatus  int
		wantOk       bool
		wantAttempts int
	}{
		{"TransientErrorsRetried", http.StatusBadGateway, true, 2},
		{"TerminalErrorImmediateFail", http.StatusNotFound, false, 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			attempts := 0
			server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				attempts++
				if attempts < 2 && tt.firstStatus != http.StatusOK {
					rw.WriteHeader(tt.firstStatus)
					return
				}
				_ = json.NewEncoder(rw).Encode(map[string]string{"Version": "v1.2.3"})
			}))
			defer server.Close()

			c := &Client{HTTPClient: server.Client(), ProxyBase: server.URL}
			ver, ok := c.latestVersion(context.Background(), "github.com/foo/bar")
			if ok != tt.wantOk {
				t.Errorf("latestVersion ok = %t, want %t", ok, tt.wantOk)
			}
			if tt.wantOk && ver != "v1.2.3" {
				t.Errorf("latestVersion ver = %q, want v1.2.3", ver)
			}
			if attempts != tt.wantAttempts {
				t.Errorf("attempts = %d, want %d", attempts, tt.wantAttempts)
			}
		})
	}
}

func TestClient_Concurrency(t *testing.T) {
	var inFlight, maxInFlight int
	var mu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		mu.Unlock()

		time.Sleep(50 * time.Millisecond)

		mu.Lock()
		inFlight--
		mu.Unlock()

		_ = json.NewEncoder(rw).Encode(map[string]string{"Version": "v1.0.0"})
	}))
	defer server.Close()

	client := &Client{
		HTTPClient: server.Client(),
		ProxyBase:  server.URL,
		sem:        make(chan struct{}, 3),
	}

	const totalRequests = 10
	var wg sync.WaitGroup
	wg.Add(totalRequests)

	for i := range totalRequests {
		go func(idx int) {
			defer wg.Done()
			_, _, _ = client.fetchLatestVersionWithStatus(context.Background(), fmt.Sprintf("github.com/foo/bar%d", idx))
		}(i)
	}

	wg.Wait()

	if maxInFlight > 3 {
		t.Errorf("expected max in-flight requests to be <= 3, got %d", maxInFlight)
	}
}

func TestClient_GoPrivate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if strings.Contains(req.URL.Path, "private") {
			t.Errorf("Server should not be hit for private modules, but got request to %s", req.URL.Path)
		}
		rw.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	client := &Client{
		HTTPClient: server.Client(),
		ProxyBase:  server.URL,
	}

	tests := []struct {
		name      string
		goprivate string
		modPath   string
		wantOk    bool
	}{
		{"WildcardMatch", "github.com/myorg/private-*,git.internal.corp", "github.com/myorg/private-repo", false},
		{"PrefixMatch", "github.com/myorg/private-*,git.internal.corp", "git.internal.corp/foo/bar", false},
		{"NoMatch", "github.com/myorg/private-*,git.internal.corp", "github.com/myorg/public-repo", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("GOPRIVATE", tt.goprivate)
			_, ok := client.latestVersion(context.Background(), tt.modPath)
			if ok != tt.wantOk {
				t.Errorf("latestVersion(%s) ok = %t, want %t", tt.modPath, ok, tt.wantOk)
			}
		})
	}
}

func TestClient_PrivateShortCircuit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		t.Errorf("Proxy should never be queried for private module, got: %s", req.URL.Path)
		rw.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	client := &Client{
		HTTPClient: server.Client(),
		ProxyBase:  server.URL,
	}

	t.Setenv("GOPRIVATE", "corp.internal/*")
	info := client.Check(context.Background(), "corp.internal/secret/repo/v2", "v2.1.0", 5)
	if info.HasUpdate || info.HasMinorUpdate {
		t.Errorf("Expected no updates for private module, got: %+v", info)
	}
	if info.Current != "corp.internal/secret/repo/v2" || info.CurrentMajor != 2 {
		t.Errorf("Unexpected info for private module: %+v", info)
	}
}

func TestClient_TransientFailureNotNegativeCached(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	var hits atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if fail.Load() {
			rw.WriteHeader(http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(rw).Encode(map[string]string{"Version": "v1.2.3"})
	}))
	defer server.Close()

	client := &Client{HTTPClient: server.Client(), ProxyBase: server.URL}

	if _, ok := client.latestVersion(context.Background(), "github.com/transient/mod"); ok {
		t.Fatal("expected initial transient failure to return ok=false")
	}
	firstHits := hits.Load()
	if firstHits == 0 {
		t.Fatal("expected at least one HTTP attempt")
	}

	fail.Store(false)
	ver, ok := client.latestVersion(context.Background(), "github.com/transient/mod")
	if !ok || ver != "v1.2.3" {
		t.Fatalf("expected recovery after transient failure, got ver=%q, ok=%t", ver, ok)
	}
	if hits.Load() <= firstHits {
		t.Errorf("expected subsequent call to retry proxy rather than hitting negative cache")
	}
}

func TestClient_FileProxy(t *testing.T) {
	proxyDir := t.TempDir()

	// Module with @latest JSON
	mod1Dir := filepath.Join(proxyDir, "github.com", "foo", "bar")
	if err := os.MkdirAll(mod1Dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mod1Dir, "@latest"), []byte(`{"Version":"v1.4.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Module with @v/list only (prefers latest stable over prerelease)
	mod2VDir := filepath.Join(proxyDir, "github.com", "foo", "bar", "v2", "@v")
	if err := os.MkdirAll(mod2VDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mod2VDir, "list"), []byte("v2.0.0\nv2.1.0\nv2.2.0-rc.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	proxyPath := filepath.ToSlash(proxyDir)
	if !strings.HasPrefix(proxyPath, "/") {
		proxyPath = "/" + proxyPath
	}
	fileURL := (&url.URL{Scheme: "file", Path: proxyPath}).String()
	client := NewClient(WithProxyURLs([]string{fileURL}))
	defer client.Close()

	if len(client.proxyTargets) != 1 || client.proxyTargets[0].root == nil {
		t.Fatalf("expected pre-opened os.Root in proxyTargets, got %+v", client.proxyTargets)
	}

	info := client.Check(context.Background(), "github.com/foo/bar", "v1.0.0", 2)
	if !info.HasMinorUpdate || info.LatestMinorVersion != "v1.4.0" {
		t.Errorf("expected minor v1.4.0 from file:// @latest, got %+v", info)
	}
	if !info.HasUpdate || info.LatestMajor != 2 || info.LatestMajorVersion != "v2.1.0" {
		t.Errorf("expected major v2.1.0 from file:// @v/list, got %+v", info)
	}

	if _, ok := client.latestVersion(context.Background(), "github.com/missing/mod"); ok {
		t.Error("expected missing module on file:// proxy to return false")
	}
}

func TestDefaultClient_GoProxyOff_NoRequests(t *testing.T) {
	t.Setenv("GOPROXY", "off")
	c := DefaultClient()
	defer c.Close()

	if !c.proxyOff {
		t.Fatal("expected proxyOff=true when GOPROXY=off")
	}
	if _, ok := c.latestVersion(context.Background(), "github.com/foo/bar"); ok {
		t.Error("expected latestVersion to return false when GOPROXY=off")
	}
}

func TestDefaultClient_CommaVsPipeFallback(t *testing.T) {
	var p2Hits atomic.Int32
	p1 := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusBadGateway)
	}))
	defer p1.Close()

	p2 := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		p2Hits.Add(1)
		_ = json.NewEncoder(rw).Encode(map[string]string{"Version": "v1.2.3"})
	}))
	defer p2.Close()

	// Comma separator: 502 error on p1 should NOT fall back to p2.
	t.Setenv("GOPROXY", p1.URL+","+p2.URL)
	cComma := DefaultClient(WithHTTPClient(p1.Client()))
	defer cComma.Close()
	if _, ok := cComma.latestVersion(context.Background(), "github.com/foo/comma"); ok {
		t.Error("expected comma separator not to fall back on 502 error")
	}
	if p2Hits.Load() != 0 {
		t.Errorf("expected 0 hits on p2 with comma separator, got %d", p2Hits.Load())
	}

	// Pipe separator: 502 error on p1 SHOULD fall back to p2.
	t.Setenv("GOPROXY", p1.URL+"|"+p2.URL)
	cPipe := DefaultClient(WithHTTPClient(p1.Client()))
	defer cPipe.Close()
	ver, ok := cPipe.latestVersion(context.Background(), "github.com/foo/pipe")
	if !ok || ver != "v1.2.3" {
		t.Errorf("expected pipe separator to fall back to p2, got (%q, %t)", ver, ok)
	}
}

func TestParseLatestInfoJSON_MissingVersion(t *testing.T) {
	_, err := parseLatestInfoJSON([]byte(`{}`))
	if err == nil {
		t.Fatal("expected error for missing Version field")
	}
	if strings.Contains(err.Error(), "%!w") || strings.Contains(err.Error(), "<nil>") {
		t.Errorf("unexpected nil format artifact in error: %v", err)
	}
}

func TestLatestVersionFromListReader_ScannerError(t *testing.T) {
	t.Run("LineTooLong", func(t *testing.T) {
		r := strings.NewReader("v1.0.0\n" + strings.Repeat("a", bufio.MaxScanTokenSize+1) + "\n")
		_, err := latestVersionFromListReader(r)
		if !errors.Is(err, bufio.ErrTooLong) {
			t.Errorf("expected bufio.ErrTooLong, got %v", err)
		}
	})

	t.Run("ReadFailure", func(t *testing.T) {
		wantErr := errors.New("disk read failed")
		r := io.MultiReader(strings.NewReader("v1.0.0\n"), iotest.ErrReader(wantErr))
		_, err := latestVersionFromListReader(r)
		if !errors.Is(err, wantErr) {
			t.Errorf("expected %v, got %v", wantErr, err)
		}
	})
}
