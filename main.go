package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

func main() {
	port := getenv("PORT", "8080")
	modelURL := os.Getenv("MODEL_URL") // empty = use the built-in mock model
	workers := getenvInt("WORKERS", 4)
	queue := getenvInt("QUEUE", 64)
	cacheSize := getenvInt("CACHE_SIZE", 1000)
	cacheTTL := time.Duration(getenvInt("CACHE_TTL_SECONDS", 300)) * time.Second

	var predictor Predictor
	if modelURL != "" {
		predictor = HTTPPredictor{URL: modelURL, Client: &http.Client{Timeout: 10 * time.Second}}
		log.Printf("using model service at %s", modelURL)
	} else {
		predictor = MockPredictor{Delay: 50 * time.Millisecond}
		log.Printf("MODEL_URL not set, using mock model (50ms delay)")
	}

	cache := NewCache(cacheSize, cacheTTL)
	pool := NewPool(workers, queue, predictor)
	srv := NewServer(cache, pool, 5*time.Second)

	httpServer := &http.Server{
		Addr:              ":" + port,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	// Shut down cleanly on Ctrl+C or SIGTERM (for example from Docker).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("gateway listening on :%s (workers=%d queue=%d cache=%d ttl=%s)",
			port, workers, queue, cacheSize, cacheTTL)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	httpServer.Shutdown(shutdownCtx)
	pool.Close()
	log.Println("stopped")
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getenvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}
