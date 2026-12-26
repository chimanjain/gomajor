package sanitize

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	urlRegex                = regexp.MustCompile(`https?://[^\s"'<>\],]+`)
	schemelessUserPassRegex = regexp.MustCompile(`(^|[\s"'\(\[])([a-zA-Z0-9_.-]+:[^@\s/\\]+)@([a-zA-Z0-9_.-]+)`)
	standaloneTokenRegex    = regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{50,})\b`)
	authHeaderRegex         = regexp.MustCompile(`(?i)(bearer\s+|token\s+)[A-Za-z0-9_\-\.]{12,}`)
)

// URL strips credentials (usernames, passwords, or tokens), sensitive query
// parameters, and standalone authentication tokens from a URL or text containing URLs/errors.
func URL(raw string) string {
	if raw == "" {
		return raw
	}

	// Fast path: clean single URL with scheme, no spaces/surrounding punctuation,
	// and no potential GitHub token prefixes embedded in the URL path.
	if (strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://")) &&
		!strings.ContainsAny(raw, " \t\n\r\"'[]<>,@?") &&
		!strings.Contains(raw, "gh") &&
		!strings.Contains(raw, "github_pat") {
		return raw
	}

	sanitized := raw
	if strings.Contains(sanitized, "http://") || strings.Contains(sanitized, "https://") {
		sanitized = urlRegex.ReplaceAllStringFunc(sanitized, singleURL)
	}
	if strings.Contains(sanitized, "@") {
		sanitized = schemelessUserPassRegex.ReplaceAllString(sanitized, "${1}redacted@${3}")
	}
	if strings.Contains(sanitized, "gh") || strings.Contains(sanitized, "github_pat") {
		sanitized = standaloneTokenRegex.ReplaceAllString(sanitized, "[REDACTED_TOKEN]")
	}
	lower := strings.ToLower(sanitized)
	if strings.Contains(lower, "bearer") || strings.Contains(lower, "token") {
		sanitized = authHeaderRegex.ReplaceAllString(sanitized, "${1}[REDACTED_TOKEN]")
	}

	return sanitized
}

func singleURL(raw string) string {
	if !strings.Contains(raw, "@") && !strings.Contains(raw, "?") {
		return raw
	}

	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}

	modified := false

	if u.User != nil {
		u.User = url.User("redacted")
		modified = true
	}

	if u.RawQuery != "" {
		q := u.Query()
		queryModified := false
		for key := range q {
			if isSensitiveParam(key) {
				q.Set(key, "REDACTED")
				queryModified = true
			}
		}
		if queryModified {
			u.RawQuery = q.Encode()
			modified = true
		}
	}

	if !modified {
		return raw
	}
	return u.String()
}

func isSensitiveParam(key string) bool {
	lower := strings.ToLower(key)
	switch lower {
	case "key", "api_key", "apikey", "pat", "pass", "pwd", "bearer", "sig", "signature", "jwt", "session", "sessionid", "hash":
		return true
	}
	for _, sub := range []string{"token", "secret", "password", "auth", "credential", "private"} {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}
