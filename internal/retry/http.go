package retry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// ErrBodyTooLarge is returned when an HTTP response body exceeds MaxBytes.
var ErrBodyTooLarge = errors.New("response body exceeds maximum allowed size")

// HTTPStatusError represents a non-200 HTTP response status.
type HTTPStatusError struct {
	StatusCode int
	Status     string
}

func (e *HTTPStatusError) Error() string {
	if e.Status != "" {
		return fmt.Sprintf("HTTP status %d: %s", e.StatusCode, e.Status)
	}
	return fmt.Sprintf("status %d", e.StatusCode)
}

// FetchOptions configures a bounded HTTP GET with retry and Retry-After handling.
type FetchOptions struct {
	Client       *http.Client
	MaxBytes     int64
	MaxAttempts  uint // total attempts including the initial request (0 treated as 1)
	InitialDelay time.Duration
	Headers      http.Header
}

// FetchBytes performs an HTTP GET request to rawURL with retries on 429 and 5xx
// responses, enforcing opts.MaxBytes and honoring Retry-After headers.
// It returns the response body, the last observed HTTP status code (0 on transport errors), and any error.
func FetchBytes(ctx context.Context, rawURL string, opts FetchOptions) ([]byte, int, error) {
	client := opts.Client
	if client == nil {
		client = http.DefaultClient
	}

	baseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	for k, vals := range opts.Headers {
		for _, v := range vals {
			baseReq.Header.Add(k, v)
		}
	}

	var lastStatus int
	attempt := 0
	body, err := Do(ctx, opts.MaxAttempts, opts.InitialDelay, func() ([]byte, error) {
		req := baseReq
		if attempt > 0 {
			req = baseReq.Clone(ctx)
		}
		attempt++

		resp, doErr := client.Do(req)
		if doErr != nil {
			return nil, doErr
		}

		lastStatus = resp.StatusCode
		if resp.StatusCode == http.StatusOK {
			var r io.Reader = resp.Body
			if opts.MaxBytes > 0 {
				r = io.LimitReader(resp.Body, opts.MaxBytes+1)
			}
			data, readErr := io.ReadAll(r)
			_ = resp.Body.Close()
			if readErr != nil {
				return nil, readErr
			}
			if opts.MaxBytes > 0 && int64(len(data)) > opts.MaxBytes {
				return nil, Permanent(fmt.Errorf("%w (%d bytes)", ErrBodyTooLarge, opts.MaxBytes))
			}
			return data, nil
		}

		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()

		statusErr := &HTTPStatusError{StatusCode: resp.StatusCode, Status: resp.Status}
		if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
			return nil, Permanent(statusErr)
		}
		if delay, ok := ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); ok {
			return nil, WithRetryAfter(statusErr, delay)
		}
		return nil, statusErr
	})

	return body, lastStatus, err
}
