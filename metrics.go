package main

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"time"
)

// Metrics holds simple counters. They use atomics, so no lock is needed.
type Metrics struct {
	requests     atomic.Int64
	cacheHits    atomic.Int64
	cacheMisses  atomic.Int64
	errors       atomic.Int64
	queueRejects atomic.Int64
	latencyMicro atomic.Int64 // total request time in microseconds
}

func (m *Metrics) observe(d time.Duration) {
	m.latencyMicro.Add(d.Microseconds())
}

// Handler writes the counters in Prometheus text format.
func (m *Metrics) Handler(cacheSize func() int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reqs := m.requests.Load()
		avg := float64(0)
		if reqs > 0 {
			avg = float64(m.latencyMicro.Load()) / float64(reqs) / 1000.0
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		fmt.Fprintf(w, "gateway_requests_total %d\n", reqs)
		fmt.Fprintf(w, "gateway_cache_hits_total %d\n", m.cacheHits.Load())
		fmt.Fprintf(w, "gateway_cache_misses_total %d\n", m.cacheMisses.Load())
		fmt.Fprintf(w, "gateway_errors_total %d\n", m.errors.Load())
		fmt.Fprintf(w, "gateway_queue_rejects_total %d\n", m.queueRejects.Load())
		fmt.Fprintf(w, "gateway_cache_entries %d\n", cacheSize())
		fmt.Fprintf(w, "gateway_avg_latency_ms %.3f\n", avg)
	}
}
