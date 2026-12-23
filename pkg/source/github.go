package source

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/chimanjain/gomajor/internal/retry"
	"github.com/chimanjain/gomajor/pkg/config"
)

// FetchGithubMod retrieves a go.mod from a GitHub repository or URL using default URL resolution.
func FetchGithubMod(ctx context.Context, client *http.Client, pathOrURL string) ([]byte, string, error) {
	return FetchGithubModWithResolver(ctx, client, pathOrURL, getGithubRawURLs)
}

// FetchGithubModWithResolver retrieves a go.mod using a specified URL resolver.
func FetchGithubModWithResolver(ctx context.Context, client *http.Client, pathOrURL string, resolver func(string) []string) ([]byte, string, error) {
	if resolver == nil {
		resolver = getGithubRawURLs
	}
	urls := resolver(pathOrURL)
	if len(urls) == 0 {
		return nil, "", fmt.Errorf("invalid github repository format: %s", pathOrURL)
	}

	var parsedURL *url.URL
	if strings.Contains(pathOrURL, "://") {
		parsedURL, _ = url.Parse(pathOrURL)
	}

	token := resolveGithubToken(parsedURL)
	// tokenSourceHost is non-empty only when the token was embedded in the URL
	// user-info field. In that case we restrict the token to requests targeting
	// the same host, preventing accidental credential leakage to other servers.
	// Env-var tokens (tokenSourceHost == "") are restricted strictly to trusted
	// GitHub domains to prevent leaking tokens to untrusted third-party hosts.
	tokenSourceHost := resolveTokenHost(parsedURL)

	// Attempt unauthenticated requests across all candidates first so public
	// repositories (including those defaulting to master) never transmit tokens.
	res, ok, statuses, lastErr := raceCandidateURLs(ctx, client, urls, false, "")
	if ok {
		return res.content, res.url, nil
	}
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}

	if token != "" {
		var authURLs []string
		for i, u := range urls {
			if (statuses[i] == http.StatusUnauthorized || statuses[i] == http.StatusForbidden || statuses[i] == http.StatusNotFound) && shouldSendToken(u, tokenSourceHost) {
				authURLs = append(authURLs, u)
			}
		}
		if len(authURLs) > 0 {
			resAuth, okAuth, _, errAuth := raceCandidateURLs(ctx, client, authURLs, true, token)
			if okAuth {
				return resAuth.content, resAuth.url, nil
			}
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			if errAuth != nil {
				lastErr = errAuth
			}
		}
	}

	sanitizedUrls := make([]string, len(urls))
	for i, u := range urls {
		sanitizedUrls[i] = SanitizeURL(u)
	}
	// lastErr is always non-nil here: len(urls) > 0 and every attempt failed.
	return nil, "", fmt.Errorf("failed to fetch go.mod from candidates %v: %s", sanitizedUrls, SanitizeURL(lastErr.Error()))
}

type fetchCandidateResult struct {
	index   int
	content []byte
	url     string
	status  int
	err     error
}

func raceCandidateURLs(ctx context.Context, client *http.Client, urls []string, withAuth bool, token string) (fetchCandidateResult, bool, []int, error) {
	statuses := make([]int, len(urls))
	if len(urls) == 1 {
		content, status, err := doFetchURL(ctx, client, urls[0], withAuth, token)
		statuses[0] = status
		if err == nil {
			return fetchCandidateResult{index: 0, content: content, url: urls[0], status: status}, true, statuses, nil
		}
		return fetchCandidateResult{}, false, statuses, err
	}

	cCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type candidateOutcome struct {
		content []byte
		status  int
		err     error
		done    chan struct{}
	}
	outcomes := make([]candidateOutcome, len(urls))
	for i, targetURL := range urls {
		ch := make(chan struct{})
		outcomes[i].done = ch
		go func(idx int, u string) {
			defer close(ch)
			outcomes[idx].content, outcomes[idx].status, outcomes[idx].err = doFetchURL(cCtx, client, u, withAuth, token)
		}(i, targetURL)
	}

	var lastErr error
	for i, u := range urls {
		select {
		case <-outcomes[i].done:
		case <-ctx.Done():
			return fetchCandidateResult{}, false, statuses, ctx.Err()
		}
		statuses[i] = outcomes[i].status
		if outcomes[i].err == nil {
			cancel()
			return fetchCandidateResult{index: i, content: outcomes[i].content, url: u, status: outcomes[i].status}, true, statuses, nil
		}
		lastErr = outcomes[i].err
	}

	return fetchCandidateResult{}, false, statuses, lastErr
}

// getGithubRawURLs normalizes a GitHub path or URL into candidate raw URL(s).
// It strictly validates that inputs are valid GitHub repositories or URLs,
// returning nil for non-GitHub or invalid inputs to prevent SSRF.
func getGithubRawURLs(input string) []string {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil
	}

	if strings.HasPrefix(input, "http://") || strings.HasPrefix(input, "https://") {
		u, err := url.Parse(input)
		if err != nil || !isTrustedGitHubHost(input) {
			return nil
		}

		if strings.Contains(u.Host, "raw.githubusercontent.com") {
			if strings.EqualFold(u.Scheme, "http") {
				u.Scheme = "https"
			}
			// Strip embedded credentials so unauthenticated attempts never send Basic auth
			// and resolved Source URLs never retain raw secrets.
			u.User = nil
			return []string{u.String()}
		}

		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 && parts[0] != "" {
			owner, repo := parts[0], strings.TrimSuffix(parts[1], ".git")
			if len(parts) >= 5 && parts[2] == "blob" {
				return []string{fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/%s", owner, repo, parts[3], strings.Join(parts[4:], "/"))}
			}
			if len(parts) >= 4 && parts[2] == "tree" {
				if len(parts) == 4 {
					return []string{fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/go.mod", owner, repo, parts[3])}
				}
				return []string{fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/%s/go.mod", owner, repo, parts[3], strings.Join(parts[4:], "/"))}
			}
			return rawModCandidates(owner, repo)
		}
		return nil
	}

	trimmed := strings.TrimPrefix(strings.Trim(input, "/"), "github.com/")
	parts := strings.Split(trimmed, "/")
	if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
		owner, repo := parts[0], strings.TrimSuffix(parts[1], ".git")
		if !strings.ContainsAny(owner, " \t\n\r/\\:@?#") && !strings.ContainsAny(repo, " \t\n\r/\\:@?#") {
			return rawModCandidates(owner, repo)
		}
	}

	return nil
}

func rawModCandidates(owner, repo string) []string {
	return []string{
		fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/main/go.mod", owner, repo),
		fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/master/go.mod", owner, repo),
	}
}

// parseGithubModWithResolver parses GitHub mod content using a custom URL resolver function.
func parseGithubModWithResolver(ctx context.Context, httpClient *http.Client, pathOrURL string, resolver func(string) []string) (ParsedSource, error) {
	content, resolvedURL, err := FetchGithubModWithResolver(ctx, httpClient, pathOrURL, resolver)
	if err != nil {
		return ParsedSource{}, err
	}
	return parseModContent(resolvedURL, GitHub, content)
}

// resolveGithubToken extracts a token from the URL user-info field, falling
// back to the GITHUB_TOKEN, GH_TOKEN, and GITHUB_PAT environment variables.
func resolveGithubToken(u *url.URL) string {
	if u != nil && u.User != nil {
		if passwd, ok := u.User.Password(); ok {
			return passwd
		}
		return u.User.Username()
	}
	return cmp.Or(os.Getenv("GITHUB_TOKEN"), os.Getenv("GH_TOKEN"), os.Getenv("GITHUB_PAT"))
}

// resolveTokenHost returns the hostname that a URL-embedded token was scoped to.
// If the token came from an environment variable (no user-info in the URL) an
// empty string is returned.
func resolveTokenHost(u *url.URL) string {
	if u != nil && u.User != nil && u.Host != "" {
		return u.Hostname()
	}
	return ""
}

// isTrustedGitHubHost reports whether targetURL is an official GitHub host.
func isTrustedGitHubHost(targetURL string) bool {
	u, err := url.Parse(targetURL)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "github.com" || strings.HasSuffix(host, ".github.com") ||
		host == "githubusercontent.com" || strings.HasSuffix(host, ".githubusercontent.com")
}

// shouldSendToken determines whether the authentication token should be sent to targetURL.
// Tokens are strictly transmitted over HTTPS.
// Scoped tokens (from URL user-info) are sent only to the host in targetURL matching tokenSourceHost,
// or between trusted GitHub hosts (e.g. github.com and raw.githubusercontent.com).
// Global environment tokens (tokenSourceHost == "") are restricted strictly to trusted GitHub domains.
func shouldSendToken(targetURL, tokenSourceHost string) bool {
	u, err := url.Parse(targetURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	if tokenSourceHost != "" {
		if isTrustedGitHubHost("https://"+tokenSourceHost) && isTrustedGitHubHost(targetURL) {
			return true
		}
		return urlHostMatches(targetURL, tokenSourceHost)
	}
	return isTrustedGitHubHost(targetURL)
}

// urlHostMatches reports whether targetURL's hostname equals wantHost.
func urlHostMatches(targetURL, wantHost string) bool {
	u, err := url.Parse(targetURL)
	return err == nil && strings.EqualFold(u.Hostname(), wantHost)
}

func doFetchURL(ctx context.Context, client *http.Client, u string, withAuth bool, token string) ([]byte, int, error) {
	var headers http.Header
	if withAuth && token != "" {
		headers = http.Header{}
		if strings.Contains(token, " ") {
			headers.Set("Authorization", token)
		} else {
			headers.Set("Authorization", "token "+token)
		}
	}

	return retry.FetchBytes(ctx, u, retry.FetchOptions{
		Client:       client,
		MaxBytes:     config.GitHubModMaxBytes,
		MaxRetries:   uint(config.HTTPMaxRetries),
		InitialDelay: config.HTTPRetryInitialDelay,
		Headers:      headers,
	})
}
