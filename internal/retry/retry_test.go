package retry

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDo_SuccessFirstTry(t *testing.T) {
	t.Parallel()
	calls := 0
	val, err := Do(context.Background(), 3, 10*time.Millisecond, func() (string, error) {
		calls++
		return "success", nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if val != "success" {
		t.Errorf("got %q, want %q", val, "success")
	}
	if calls != 1 {
		t.Errorf("call count = %d, want 1", calls)
	}
}

func TestDo_RetryThenSuccess(t *testing.T) {
	t.Parallel()
	calls := 0
	val, err := Do(context.Background(), 3, 10*time.Millisecond, func() (int, error) {
		calls++
		if calls < 2 {
			return 0, errors.New("transient error")
		}
		return 42, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if val != 42 {
		t.Errorf("got %d, want 42", val)
	}
	if calls != 2 {
		t.Errorf("call count = %d, want 2", calls)
	}
}

func TestDo_RetryBackoffDelay(t *testing.T) {
	t.Parallel()
	start := time.Now()
	calls := 0
	interval := 20 * time.Millisecond
	_, _ = Do(context.Background(), 2, interval, func() (int, error) {
		calls++
		if calls < 2 {
			return 0, errors.New("fail once")
		}
		return 1, nil
	})
	elapsed := time.Since(start)
	if elapsed < interval/2 {
		t.Errorf("expected backoff delay around %v, elapsed = %v", interval, elapsed)
	}
}

func TestDo_PermanentError(t *testing.T) {
	t.Parallel()
	calls := 0
	permErr := errors.New("fatal")
	_, err := Do(context.Background(), 5, 10*time.Millisecond, func() (string, error) {
		calls++
		return "", Permanent(permErr)
	})
	if !errors.Is(err, permErr) {
		t.Fatalf("expected permanent error %v, got %v", permErr, err)
	}
	if calls != 1 {
		t.Errorf("call count = %d, want 1 (should not retry permanent errors)", calls)
	}
}

func TestDo_MaxTriesExceeded(t *testing.T) {
	t.Parallel()
	calls := 0
	_, err := Do(context.Background(), 3, 5*time.Millisecond, func() (string, error) {
		calls++
		return "", errors.New("transient")
	})
	if err == nil {
		t.Fatal("expected error after max tries exceeded, got nil")
	}
	if calls != 3 {
		t.Errorf("call count = %d, want 3", calls)
	}
}

func TestDo_ContextCancelled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	_, err := Do(ctx, 5, 50*time.Millisecond, func() (string, error) {
		calls++
		cancel()
		return "", errors.New("retryable error")
	})
	if err == nil {
		t.Fatal("expected error due to cancelled context, got nil")
	}
}

func BenchmarkRetryDo_PermanentError(b *testing.B) {
	ctx := context.Background()
	permErr := Permanent(errors.New("not found"))
	op := func() (string, error) {
		return "", permErr
	}
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		_, _ = Do(ctx, 3, time.Millisecond, op)
	}
}

func TestDo_RetryAfter(t *testing.T) {
	t.Parallel()
	start := time.Now()
	calls := 0
	val, err := Do(context.Background(), 2, time.Millisecond, func() (string, error) {
		calls++
		if calls == 1 {
			return "", WithRetryAfter(errors.New("rate limited"), 25*time.Millisecond)
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if val != "ok" {
		t.Errorf("got %q, want ok", val)
	}
	if elapsed := time.Since(start); elapsed < 20*time.Millisecond {
		t.Errorf("expected RetryAfter delay >= 20ms, elapsed = %v", elapsed)
	}
}

func TestParseRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name   string
		header string
		wantD  time.Duration
		wantOK bool
	}{
		{"Seconds", "5", 5 * time.Second, true},
		{"SecondsCapped", "120", maxBackoffInterval, true},
		{"ZeroSeconds", "0", 0, false},
		{"NegativeSeconds", "-3", 0, false},
		{"HTTPDateFuture", "Sun, 06 Dec 2026 12:00:10 GMT", 10 * time.Second, true},
		{"HTTPDatePast", "Sun, 06 Dec 2026 11:59:50 GMT", 0, false},
		{"Invalid", "not-a-date", 0, false},
		{"Empty", "", 0, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, ok := ParseRetryAfter(tt.header, now)
			if ok != tt.wantOK || d != tt.wantD {
				t.Errorf("ParseRetryAfter(%q) = (%v, %t), want (%v, %t)", tt.header, d, ok, tt.wantD, tt.wantOK)
			}
		})
	}
}

func TestFetchBytes(t *testing.T) {
	t.Parallel()

	t.Run("RetriesThenSuccessWithHeaders", func(t *testing.T) {
		t.Parallel()
		attempts := 0
		server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
			attempts++
			if req.Header.Get("X-Test") != "val" {
				t.Errorf("expected X-Test header val, got %q", req.Header.Get("X-Test"))
			}
			if attempts == 1 {
				rw.WriteHeader(http.StatusBadGateway)
				return
			}
			_, _ = rw.Write([]byte("hello"))
		}))
		defer server.Close()

		headers := http.Header{}
		headers.Set("X-Test", "val")
		body, status, err := FetchBytes(context.Background(), server.URL, FetchOptions{
			Client:       server.Client(),
			MaxBytes:     1024,
			MaxAttempts:  3,
			InitialDelay: time.Millisecond,
			Headers:      headers,
		})
		if err != nil {
			t.Fatalf("FetchBytes failed: %v", err)
		}
		if status != http.StatusOK || string(body) != "hello" || attempts != 2 {
			t.Errorf("got (%q, %d, attempts=%d), want (hello, 200, attempts=2)", string(body), status, attempts)
		}
	})

	t.Run("BodyTooLarge", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			_, _ = rw.Write([]byte(strings.Repeat("a", 20)))
		}))
		defer server.Close()

		_, _, err := FetchBytes(context.Background(), server.URL, FetchOptions{
			Client:      server.Client(),
			MaxBytes:    10,
			MaxAttempts: 2,
		})
		if !errors.Is(err, ErrBodyTooLarge) {
			t.Errorf("expected ErrBodyTooLarge, got %v", err)
		}
	})

	t.Run("MaxAttemptsExhausted", func(t *testing.T) {
		t.Parallel()
		attempts := 0
		server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			attempts++
			rw.WriteHeader(http.StatusBadGateway)
		}))
		defer server.Close()

		_, status, err := FetchBytes(context.Background(), server.URL, FetchOptions{
			Client:       server.Client(),
			MaxBytes:     1024,
			MaxAttempts:  3,
			InitialDelay: time.Millisecond,
		})
		if err == nil {
			t.Fatal("expected error after exhausting MaxAttempts, got nil")
		}
		if status != http.StatusBadGateway || attempts != 3 {
			t.Errorf("got (status=%d, attempts=%d), want (502, 3)", status, attempts)
		}
	})
}
