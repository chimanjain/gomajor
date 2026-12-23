package checker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chimanjain/gomajor/internal/goenv"
	"github.com/chimanjain/gomajor/internal/retry"
	"github.com/chimanjain/gomajor/pkg/config"
	"golang.org/x/mod/module"
	"golang.org/x/sync/singleflight"
)

const (
	defaultProxy = "https://proxy.golang.org"
	directProxy  = "direct"
	offProxy     = "off"
)

// Client handles HTTP requests to the Go module proxy.
type Client struct {
	HTTPClient   *http.Client
	ProxyBase    string
	ProxyURLs    []string
	DisableMinor bool
	DisableMajor bool
	Logger       *slog.Logger
	BaseContext  context.Context

	proxyTargets   []proxyTarget
	proxyOff       bool
	latestCache    sync.Map // maps modPath to latest version found
	sfGroup        singleflight.Group
	sem            chan struct{}
	privateMatcher privateModuleMatcher
}

type proxyTarget struct {
	rawURL          string
	isFile          bool
	dir             string
	root            *os.Root
	fallbackOnError bool
}

// Option configures a Client.
type Option func(*Client)

// NewClient creates a Client with default settings, then applies opts.
func NewClient(opts ...Option) *Client {
	c := &Client{
		HTTPClient:   NewHTTPClient(),
		ProxyBase:    defaultProxy,
		ProxyURLs:    []string{defaultProxy},
		proxyTargets: []proxyTarget{{rawURL: defaultProxy}},
		sem:          make(chan struct{}, config.CheckerConcurrencyLimit),
	}
	c.privateMatcher.init()

	for _, opt := range opts {
		opt(c)
	}
	return c
}

type parsedProxyToken struct {
	url             string
	fallbackOnError bool
}

func parseGoProxy(rawProxy string) (tokens []parsedProxyToken, proxyOff bool, fallbackVal string) {
	if rawProxy == "" {
		rawProxy = defaultProxy
	}
	var seen []string
	rest := rawProxy
	for rest != "" {
		sepIdx := strings.IndexAny(rest, ",|")
		var token string
		var sep byte
		if sepIdx == -1 {
			token = rest
			rest = ""
		} else {
			token = rest[:sepIdx]
			sep = rest[sepIdx]
			rest = rest[sepIdx+1:]
		}
		token = strings.TrimRight(strings.TrimSpace(token), "/")
		if token == "" {
			continue
		}
		if token == offProxy {
			if len(tokens) == 0 {
				proxyOff = true
			}
			break
		}
		if token == directProxy {
			if fallbackVal == "" {
				fallbackVal = token
			}
			continue
		}
		if isAllowedProxyURL(token) {
			if !slices.Contains(seen, token) {
				seen = append(seen, token)
				tokens = append(tokens, parsedProxyToken{
					url:             token,
					fallbackOnError: sep == '|',
				})
			}
		} else if fallbackVal == "" {
			fallbackVal = token
		}
	}
	return tokens, proxyOff, fallbackVal
}

// DefaultClient returns a client configured from environment variables
// (GOPROXY) with production-grade HTTP transport settings.
// Any provided opts are applied after the environment-based configuration.
func DefaultClient(opts ...Option) *Client {
	c := NewClient()
	parsedTokens, proxyOff, fallbackVal := parseGoProxy(strings.TrimSpace(goenv.Get("GOPROXY")))

	hasFallback := false
	if proxyOff {
		c.proxyOff = true
		c.ProxyBase = ""
		c.ProxyURLs = nil
		closeProxyTargets(c.proxyTargets)
		c.proxyTargets = nil
	} else {
		proxyURLs := []string{defaultProxy}
		if len(parsedTokens) == 0 {
			hasFallback = true
		} else {
			proxyURLs = make([]string, len(parsedTokens))
			for i, pt := range parsedTokens {
				proxyURLs[i] = pt.url
			}
		}
		WithProxyURLs(proxyURLs)(c)
		if !hasFallback {
			for i := range c.proxyTargets {
				c.proxyTargets[i].fallbackOnError = parsedTokens[i].fallbackOnError
			}
		}
	}

	for _, opt := range opts {
		opt(c)
	}

	if c.Logger != nil {
		if c.proxyOff {
			c.Logger.Debug("GOPROXY=off: module proxy lookups disabled")
		} else if hasFallback && fallbackVal != "" {
			c.Logger.Warn("GOPROXY value not supported for major version discovery, falling back",
				"value", fallbackVal, "fallback", defaultProxy)
		}
	}

	return c
}

type fetchStatus uint8

const (
	fetchOK fetchStatus = iota
	fetchNotFound
	fetchError
	fetchAbort
)

// latestVersion returns the latest released version for a module path from the
// Go proxy. Returns ("", false) if nothing is found or an error occurs.
func (c *Client) latestVersion(ctx context.Context, modPath string) (string, bool) {
	if c.proxyOff || c.privateMatcher.isPrivate(modPath) {
		return "", false
	}

	if ver, ok := c.latestCache.Load(modPath); ok {
		return ver.(string), ver.(string) != ""
	}

	ch := c.sfGroup.DoChan(modPath, func() (any, error) {
		baseCtx := c.BaseContext
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		targetCount := max(1, len(c.proxyTargets), len(c.ProxyURLs))
		budget := (config.HTTPTimeout*time.Duration(config.HTTPMaxRetries) + time.Second) * time.Duration(targetCount)
		fetchCtx, cancel := context.WithTimeout(baseCtx, budget)
		defer cancel()
		version, ok, cacheNegative := c.fetchLatestVersionWithStatus(fetchCtx, modPath)
		if !ok {
			if cacheNegative {
				c.latestCache.Store(modPath, "")
			}
			return "", fmt.Errorf("failed to fetch")
		}
		c.latestCache.Store(modPath, version)
		return version, nil
	})

	select {
	case res := <-ch:
		if res.Err != nil {
			return "", false
		}
		return res.Val.(string), true
	case <-ctx.Done():
		return "", false
	}
}

// fetchLatestVersion performs the actual HTTP request to the Go proxy.
func (c *Client) fetchLatestVersion(ctx context.Context, modPath string) (string, bool) {
	ver, ok, _ := c.fetchLatestVersionWithStatus(ctx, modPath)
	return ver, ok
}

func (c *Client) resolveProxyTargets() ([]proxyTarget, bool) {
	if len(c.proxyTargets) > 0 {
		return c.proxyTargets, false
	}
	proxyList := c.ProxyURLs
	if len(proxyList) == 0 {
		proxyList = []string{cmp.Or(c.ProxyBase, defaultProxy)}
	}
	return buildProxyTargets(proxyList), true
}

func (c *Client) fetchLatestVersionWithStatus(ctx context.Context, modPath string) (string, bool, bool) {
	if c.proxyOff {
		return "", false, true
	}
	if c.sem != nil {
		select {
		case c.sem <- struct{}{}:
			defer func() { <-c.sem }()
		case <-ctx.Done():
			return "", false, false
		}
	}

	escaped, err := module.EscapePath(modPath)
	if err != nil {
		return "", false, true
	}

	targets, transientTargets := c.resolveProxyTargets()
	if transientTargets {
		defer closeProxyTargets(targets)
	}

	allNotFound := true
	for i := range targets {
		var ver string
		var status fetchStatus
		if targets[i].isFile {
			ver, status = c.fetchFromFileProxy(ctx, targets[i], escaped)
		} else {
			ver, status = c.fetchFromProxy(ctx, targets[i].rawURL, escaped)
		}
		switch status {
		case fetchOK:
			return ver, true, false
		case fetchAbort:
			return "", false, false
		case fetchError:
			allNotFound = false
			if !targets[i].fallbackOnError {
				if c.Logger != nil {
					c.Logger.Debug("proxy error without pipe fallback, stopping proxy chain", "module", modPath, "proxy", targets[i].rawURL)
				}
				return "", false, false
			}
		case fetchNotFound:
		}
	}

	return "", false, allNotFound
}

func buildProxyTargets(urls []string) []proxyTarget {
	targets := make([]proxyTarget, 0, len(urls))
	for _, raw := range urls {
		t := proxyTarget{rawURL: raw}
		if isFileProxyURL(raw) {
			t.isFile = true
			if u, err := url.Parse(raw); err == nil {
				t.dir = fileProxyDir(u)
				if root, openErr := os.OpenRoot(t.dir); openErr == nil {
					t.root = root
				}
			}
		}
		targets = append(targets, t)
	}
	return targets
}

func closeProxyTargets(targets []proxyTarget) {
	for i := range targets {
		if targets[i].root != nil {
			_ = targets[i].root.Close()
			targets[i].root = nil
		}
	}
}

func parseLatestInfoJSON(data []byte) (string, error) {
	var info struct {
		Version string `json:"Version"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return "", fmt.Errorf("invalid json: %w", err)
	}
	if info.Version == "" {
		return "", errors.New("invalid json: missing Version field")
	}
	return info.Version, nil
}

func (c *Client) fetchFromProxy(ctx context.Context, proxyURL, escaped string) (string, fetchStatus) {
	rawURL := fmt.Sprintf("%s/%s/@latest", proxyURL, escaped)

	body, _, err := retry.FetchBytes(ctx, rawURL, retry.FetchOptions{
		Client:       c.HTTPClient,
		MaxBytes:     config.ProxyResponseMaxBytes,
		MaxRetries:   uint(config.HTTPMaxRetries),
		InitialDelay: config.HTTPRetryInitialDelay,
	})
	if err == nil {
		ver, parseErr := parseLatestInfoJSON(body)
		if parseErr != nil {
			if c.Logger != nil {
				c.Logger.Debug("invalid proxy JSON response", "proxy", proxyURL, "module", escaped, "error", parseErr)
			}
			return "", fetchError
		}
		return ver, fetchOK
	}

	var statusErr *retry.HTTPStatusError
	if errors.As(err, &statusErr) && (statusErr.StatusCode == http.StatusNotFound || statusErr.StatusCode == http.StatusGone) {
		return "", fetchNotFound
	}
	if ctx.Err() != nil {
		return "", fetchAbort
	}
	if c.Logger != nil {
		c.Logger.Debug("proxy lookup failed", "proxy", proxyURL, "module", escaped, "error", err)
	}

	return "", fetchError
}

// Close closes idle HTTP connections and any open file:// proxy roots held by the client.
func (c *Client) Close() {
	closeProxyTargets(c.proxyTargets)
	c.proxyTargets = nil
	if c.HTTPClient != nil && c.HTTPClient.Transport != nil {
		if tr, ok := c.HTTPClient.Transport.(interface{ CloseIdleConnections() }); ok {
			tr.CloseIdleConnections()
		}
	}
}

// WithHTTPClient sets a custom HTTP client.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) { c.HTTPClient = hc }
}

// WithProxyURLs sets the ordered list of Go module proxy URLs.
// Insecure non-loopback HTTP URLs are discarded to prevent MITM and SSRF.
func WithProxyURLs(urls []string) Option {
	return func(c *Client) {
		closeProxyTargets(c.proxyTargets)
		c.proxyOff = false
		var secureURLs []string
		for _, u := range urls {
			u = strings.TrimRight(strings.TrimSpace(u), "/")
			if u != "" && isAllowedProxyURL(u) {
				secureURLs = append(secureURLs, u)
			}
		}
		if len(secureURLs) == 0 && len(urls) > 0 {
			secureURLs = []string{defaultProxy}
		}
		c.ProxyURLs = secureURLs
		c.proxyTargets = buildProxyTargets(secureURLs)
		if len(secureURLs) > 0 {
			c.ProxyBase = secureURLs[0]
		}
	}
}

// WithDisableMinor disables minor version checking.
func WithDisableMinor(b bool) Option {
	return func(c *Client) { c.DisableMinor = b }
}

// WithDisableMajor disables major version checking.
func WithDisableMajor(b bool) Option {
	return func(c *Client) { c.DisableMajor = b }
}

// WithConcurrencyLimit sets the maximum number of concurrent HTTP requests.
func WithConcurrencyLimit(n int) Option {
	return func(c *Client) {
		if n > 0 {
			c.sem = make(chan struct{}, n)
		}
	}
}

// WithLogger sets the logger for the client.
func WithLogger(logger *slog.Logger) Option {
	return func(c *Client) {
		c.Logger = logger
	}
}

// WithBaseContext sets the base context for background fetches, enabling graceful shutdown.
func WithBaseContext(ctx context.Context) Option {
	return func(c *Client) {
		c.BaseContext = ctx
	}
}
