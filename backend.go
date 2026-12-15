package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// ErrUpstreamBusy means the model service itself rate-limited us (HTTP 429).
var ErrUpstreamBusy = errors.New("model service rate limited the request")

// Predictor runs one model inference. The gateway only depends on this
// interface, so the real model service can be swapped for a mock in tests.
type Predictor interface {
	Predict(ctx context.Context, input []byte) ([]byte, error)
}

// MockPredictor simulates a model with a fixed delay. It is used when
// MODEL_URL is not set, so the gateway can run without any other service.
type MockPredictor struct {
	Delay time.Duration
}

func (m MockPredictor) Predict(ctx context.Context, input []byte) ([]byte, error) {
	select {
	case <-time.After(m.Delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	sum := sha256.Sum256(input)
	labels := []string{"class_a", "class_b", "class_c"}
	return json.Marshal(map[string]string{"label": labels[int(sum[0])%len(labels)]})
}

// HTTPPredictor forwards the request body to a real model service,
// for example a Python FastAPI app, and returns its JSON response.
type HTTPPredictor struct {
	URL    string
	Client *http.Client
}

func (h HTTPPredictor) Predict(ctx context.Context, input []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.URL, bytes.NewReader(input))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := h.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, ErrUpstreamBusy
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("model service returned status %d", resp.StatusCode)
	}
	return body, nil
}
