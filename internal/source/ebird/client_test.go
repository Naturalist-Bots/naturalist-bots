package ebird

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// limitedServer answers 429 to the first n requests, then 200.
func limitedServer(t *testing.T, n int, retryAfter string) (*Client, *int) {
	t.Helper()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls <= n {
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "key")
	c.MinInterval, c.RetryWait = 0, time.Millisecond
	return c, &calls
}

func TestRetriesWhenRateLimited(t *testing.T) {
	c, calls := limitedServer(t, 2, "")
	var out struct{}
	if err := c.get(context.Background(), "/x", nil, &out); err != nil {
		t.Fatal(err)
	}
	if *calls != 3 {
		t.Fatalf("calls = %d, want 3", *calls)
	}
}

func TestRateLimitGivesUp(t *testing.T) {
	for name, tc := range map[string]struct {
		retryAfter string
		calls      int
	}{
		"after three attempts":    {"", 3},
		"at once if wait is long": {"1800", 1},
	} {
		t.Run(name, func(t *testing.T) {
			c, calls := limitedServer(t, 100, tc.retryAfter)
			var out struct{}
			err := c.get(context.Background(), "/x", nil, &out)
			var he *HTTPError
			if !errors.As(err, &he) || he.Status != http.StatusTooManyRequests {
				t.Fatalf("err = %v, want a 429", err)
			}
			if *calls != tc.calls {
				t.Fatalf("calls = %d, want %d", *calls, tc.calls)
			}
		})
	}
}

func TestRequestsArePaced(t *testing.T) {
	c, _ := limitedServer(t, 0, "")
	c.MinInterval = 20 * time.Millisecond
	start := time.Now()
	for range 4 {
		var out struct{}
		if err := c.get(context.Background(), "/x", nil, &out); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 60*time.Millisecond {
		t.Fatalf("4 requests took %v, want at least 60ms", d)
	}
}
