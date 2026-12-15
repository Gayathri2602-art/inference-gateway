package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"
)

// Server wires the cache, the worker pool and the metrics together.
type Server struct {
	cache   *Cache
	pool    *Pool
	metrics *Metrics
	timeout time.Duration // per-request limit for the model call
}

func NewServer(cache *Cache, pool *Pool, timeout time.Duration) *Server {
	return &Server{cache: cache, pool: pool, metrics: &Metrics{}, timeout: timeout}
}

// Routes returns the HTTP handler with all endpoints.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("POST /predict", s.handlePredict)
	mux.HandleFunc("GET /metrics", s.metrics.Handler(s.cache.Len))
	return mux
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handlePredict(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	s.metrics.requests.Add(1)
	defer func() { s.metrics.observe(time.Since(start)) }()

	// Limit the body size so one client cannot send huge payloads.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		s.fail(w, http.StatusRequestEntityTooLarge, "request body too large or unreadable")
		return
	}
	if len(bytes.TrimSpace(body)) == 0 || !json.Valid(body) {
		s.fail(w, http.StatusBadRequest, "body must be valid JSON")
		return
	}

	key, err := cacheKey(body)
	if err != nil {
		s.fail(w, http.StatusBadRequest, "body must be valid JSON")
		return
	}

	if cached, ok := s.cache.Get(key); ok {
		s.metrics.cacheHits.Add(1)
		w.Header().Set("X-Cache", "HIT")
		writeRaw(w, http.StatusOK, cached)
		return
	}
	s.metrics.cacheMisses.Add(1)

	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()

	out, err := s.pool.Submit(ctx, body)
	switch {
	case errors.Is(err, ErrQueueFull), errors.Is(err, ErrUpstreamBusy):
		s.metrics.queueRejects.Add(1)
		w.Header().Set("Retry-After", "1")
		s.fail(w, http.StatusServiceUnavailable, "server busy, try again")
		return
	case errors.Is(err, context.DeadlineExceeded):
		s.fail(w, http.StatusGatewayTimeout, "model call timed out")
		return
	case err != nil:
		log.Printf("predict error: %v", err)
		s.fail(w, http.StatusBadGateway, "model call failed")
		return
	}

	s.cache.Set(key, out)
	w.Header().Set("X-Cache", "MISS")
	writeRaw(w, http.StatusOK, out)
}

func (s *Server) fail(w http.ResponseWriter, status int, msg string) {
	s.metrics.errors.Add(1)
	writeJSON(w, status, map[string]string{"error": msg})
}

// cacheKey hashes the compacted JSON, so whitespace differences
// in the request do not create separate cache entries.
func cacheKey(body []byte) (string, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, body); err != nil {
		return "", err
	}
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:]), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	data, _ := json.Marshal(v)
	writeRaw(w, status, data)
}

func writeRaw(w http.ResponseWriter, status int, data []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(data)
}
