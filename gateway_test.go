package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countingPredictor counts how many times the model is really called.
type countingPredictor struct {
	calls atomic.Int64
	delay time.Duration
}

func (c *countingPredictor) Predict(ctx context.Context, input []byte) ([]byte, error) {
	c.calls.Add(1)
	select {
	case <-time.After(c.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return []byte(`{"label":"ok"}`), nil
}

func newTestServer(p Predictor, workers, queue int) (*Server, *httptest.Server) {
	cache := NewCache(100, time.Minute)
	pool := NewPool(workers, queue, p)
	srv := NewServer(cache, pool, 2*time.Second)
	return srv, httptest.NewServer(srv.Routes())
}

func post(t *testing.T, url, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(url+"/predict", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	return resp
}

func TestCacheEvictsLeastRecentlyUsed(t *testing.T) {
	c := NewCache(2, 0)
	c.Set("a", []byte("1"))
	c.Set("b", []byte("2"))
	c.Get("a")              // "a" is now the most recently used
	c.Set("c", []byte("3")) // should evict "b"

	if _, ok := c.Get("b"); ok {
		t.Error("expected b to be evicted")
	}
	if _, ok := c.Get("a"); !ok {
		t.Error("expected a to stay in the cache")
	}
	if _, ok := c.Get("c"); !ok {
		t.Error("expected c to be in the cache")
	}
}

func TestCacheExpiresEntries(t *testing.T) {
	c := NewCache(10, time.Minute)
	now := time.Now()
	c.now = func() time.Time { return now }

	c.Set("k", []byte("v"))
	if _, ok := c.Get("k"); !ok {
		t.Fatal("expected a hit before expiry")
	}
	now = now.Add(2 * time.Minute)
	if _, ok := c.Get("k"); ok {
		t.Error("expected the entry to expire")
	}
}

func TestHealth(t *testing.T) {
	_, ts := newTestServer(&countingPredictor{}, 1, 1)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("got status %d, want 200", resp.StatusCode)
	}
}

func TestPredictMissThenHit(t *testing.T) {
	p := &countingPredictor{}
	_, ts := newTestServer(p, 2, 4)
	defer ts.Close()

	first := post(t, ts.URL, `{"text":"hello"}`)
	if first.StatusCode != 200 || first.Header.Get("X-Cache") != "MISS" {
		t.Fatalf("first call: status %d, X-Cache %q", first.StatusCode, first.Header.Get("X-Cache"))
	}

	// Same JSON with different whitespace must hit the cache.
	second := post(t, ts.URL, `{ "text" : "hello" }`)
	if second.StatusCode != 200 || second.Header.Get("X-Cache") != "HIT" {
		t.Fatalf("second call: status %d, X-Cache %q", second.StatusCode, second.Header.Get("X-Cache"))
	}
	if got := p.calls.Load(); got != 1 {
		t.Errorf("model called %d times, want 1", got)
	}
}

func TestPredictRejectsBadInput(t *testing.T) {
	_, ts := newTestServer(&countingPredictor{}, 1, 1)
	defer ts.Close()

	for _, body := range []string{``, `not json`, `{"a":`} {
		resp := post(t, ts.URL, body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("body %q: got status %d, want 400", body, resp.StatusCode)
		}
	}
}

func TestQueueFullReturns503(t *testing.T) {
	// One slow worker and a queue of one: the third request must be rejected.
	p := &countingPredictor{delay: 300 * time.Millisecond}
	_, ts := newTestServer(p, 1, 1)
	defer ts.Close()

	var wg sync.WaitGroup
	statuses := make(chan int, 3)
	for i, body := range []string{`{"n":1}`, `{"n":2}`, `{"n":3}`} {
		wg.Add(1)
		go func(body string) {
			defer wg.Done()
			resp := post(t, ts.URL, body)
			statuses <- resp.StatusCode
		}(body)
		// Small gap so the requests reach the pool in order.
		if i < 2 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	wg.Wait()
	close(statuses)

	rejected := 0
	for s := range statuses {
		if s == http.StatusServiceUnavailable {
			rejected++
		}
	}
	if rejected != 1 {
		t.Errorf("got %d rejected requests, want 1", rejected)
	}
}

func TestConcurrentRequestsAreSafe(t *testing.T) {
	p := &countingPredictor{delay: 5 * time.Millisecond}
	_, ts := newTestServer(p, 8, 200)
	defer ts.Close()

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body := `{"n":` + string(rune('0'+i%5)) + `}` // only 5 distinct inputs
			resp := post(t, ts.URL, body)
			if resp.StatusCode != http.StatusOK {
				t.Errorf("got status %d", resp.StatusCode)
			}
		}(i)
	}
	wg.Wait()
}

func TestHTTPPredictorMaps429ToServiceUnavailable(t *testing.T) {
	// A fake model service that always rate-limits, like QuantGate's token bucket.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":"Rate limit exceeded"}`, http.StatusTooManyRequests)
	}))
	defer upstream.Close()

	p := HTTPPredictor{URL: upstream.URL + "/infer", Client: &http.Client{Timeout: time.Second}}
	_, ts := newTestServer(p, 1, 1)
	defer ts.Close()

	resp := post(t, ts.URL, `{"request_key":"k","embedding_hint":[0.1,0.2]}`)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("got status %d, want 503", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Error("expected a Retry-After header")
	}
}
