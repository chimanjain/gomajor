// Package retry provides generic retry mechanisms using exponential backoff.
package retry

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxBackoffInterval = 30 * time.Second

type permanentError struct {
	err error
}

func (e permanentError) Error() string {
	return e.err.Error()
}

func (e permanentError) Unwrap() error {
	return e.err
}

// Permanent wraps err in a permanentError indicating it should not be retried.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err: err}
}

type retryAfterError struct {
	err   error
	delay time.Duration
}

func (e retryAfterError) Error() string {
	return e.err.Error()
}

func (e retryAfterError) Unwrap() error {
	return e.err
}

// WithRetryAfter wraps err with an explicit minimum retry delay (e.g., from an HTTP Retry-After header).
func WithRetryAfter(err error, delay time.Duration) error {
	if err == nil || delay <= 0 {
		return err
	}
	return retryAfterError{err: err, delay: delay}
}

// ParseRetryAfter parses an HTTP Retry-After header value (delta-seconds or HTTP-date)
// relative to now, clamping negative durations to 0 and capping at maxBackoffInterval.
func ParseRetryAfter(header string, now time.Time) (time.Duration, bool) {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(header); err == nil {
		if secs <= 0 {
			return 0, false
		}
		return min(time.Duration(secs)*time.Second, maxBackoffInterval), true
	}
	if t, err := http.ParseTime(header); err == nil {
		d := t.Sub(now)
		if d <= 0 {
			return 0, false
		}
		return min(d, maxBackoffInterval), true
	}
	return 0, false
}

func computeDelay(interval time.Duration, err error) time.Duration {
	var ra retryAfterError
	if errors.As(err, &ra) && ra.delay > 0 {
		return min(ra.delay, maxBackoffInterval)
	}
	if interval <= 0 {
		return 0
	}
	// Equal jitter in [interval/2, 1.5*interval) to avoid synchronized retry bursts.
	half := interval / 2
	var jitter time.Duration
	if int64(interval) > 0 {
		jitter = time.Duration(rand.Int64N(int64(interval))) // #nosec G404 -- non-cryptographic jitter for retry backoff
	}
	return min(half+jitter, maxBackoffInterval)
}

// Do executes op and retries on retryable errors using jittered exponential backoff up to maxTries total attempts.
func Do[T any](ctx context.Context, maxTries uint, initialInterval time.Duration, op func() (T, error)) (T, error) {
	var zero T
	if maxTries == 0 {
		maxTries = 1
	}

	interval := initialInterval
	for attempt := uint(1); attempt <= maxTries; attempt++ {
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}

		val, err := op()
		if err == nil {
			return val, nil
		}

		var perm permanentError
		if errors.As(err, &perm) {
			return zero, perm.err
		}

		if attempt == maxTries {
			return zero, err
		}

		delay := computeDelay(interval, err)
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return zero, ctx.Err()
			case <-timer.C:
			}
		}

		if interval < maxBackoffInterval {
			interval = min(interval*2, maxBackoffInterval)
		}
	}

	return zero, ctx.Err()
}
