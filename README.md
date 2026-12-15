# Inference Gateway (Go)
Designed to sit in front of QuantGate, a tiered edge-AI inference service.

A small, concurrent HTTP gateway that sits in front of an ML model service.
It caches repeated requests, limits how many model calls run at once, and
exposes health and metrics endpoints.

```
client --> [ Go gateway ] --> model service (Python / FastAPI)
              |  LRU cache with TTL
              |  worker pool (goroutines + channel)
              |  /health  /predict  /metrics
```

## Features

- **LRU cache with TTL** (`cache.go`): repeated inputs are answered without calling the model.
  Requests that differ only in JSON whitespace share one cache entry.
- **Worker pool** (`pool.go`): a fixed number of goroutines call the model, so it is never overloaded.
  When the queue is full the gateway returns `503` with `Retry-After` instead of piling up work.
- **Timeouts and cancellation**: every model call uses `context` with a deadline (`504` on timeout).
- **Metrics** (`metrics.go`): request, cache hit/miss, error and rejection counters in Prometheus text format.
- **Graceful shutdown**: finishes in-flight work on Ctrl+C or SIGTERM.
- **Swappable model**: the gateway depends on a `Predictor` interface (mock, or HTTP to a real service).
- **Tests**: unit and HTTP tests, run with the race detector.

## Run

```bash
go run .                      # uses a built-in mock model (50 ms delay)
```

With the QuantGate model service (`/infer`, port 8000):

```bash
# 1. Start QuantGate (needs the INT8 .onnx model files, see below)
cd QuantGate/gateway && uvicorn app:app --host 0.0.0.0 --port 8000

# 2. Start this gateway in front of it
MODEL_URL=http://localhost:8000/infer go run .

# 3. Send requests to the Go gateway (:8080/predict), using QuantGate's request format
curl -i -X POST localhost:8080/predict \
  -d '{"request_key":"hot_query_0","embedding_hint":[0.25,0.75,0.15,0.6]}'
```

No model files? `python_model/app.py` is a stand-in with the same `/infer` request format:
`pip install fastapi uvicorn && cd python_model && uvicorn app:app --port 8000`.

Getting the QuantGate model files: QuantGate loads `models/int8/**/*.onnx`. Download that folder from your
Colab notebook (zip `quantgate/models/int8` and download it), or run
`qai-hub-models fetch mobilenet_v3_large -r onnx -p w8a8` locally, and put the files where `app.py` looks for them.

If QuantGate answers `429` (its own rate limiter), this gateway returns `503` with `Retry-After`.

Settings (environment variables): `PORT` (8080), `MODEL_URL`, `WORKERS` (4), `QUEUE` (64),
`CACHE_SIZE` (1000), `CACHE_TTL_SECONDS` (300).

## Try it

```bash
curl localhost:8080/health
curl -i -X POST localhost:8080/predict -d '{"text":"hello"}'   # X-Cache: MISS
curl -i -X POST localhost:8080/predict -d '{"text":"hello"}'   # X-Cache: HIT
curl localhost:8080/metrics
```

## Test

```bash
go test -race ./...
```

## Docker

```bash
docker build -t inference-gateway .
docker run -p 8080:8080 inference-gateway
```

## Measure it yourself

Do not put numbers in your resume until you have measured them on your own machine and your real model:

```bash
# install: go install github.com/rakyll/hey@latest
hey -n 2000 -c 50 -m POST -d '{"text":"hello"}' http://localhost:8080/predict
```

Compare latency with the cache on (same input) and off (different inputs), and note the model you used.

## Ideas to extend

1. Collapse identical in-flight requests into one model call (the `singleflight` pattern).
2. Add retries with backoff and a circuit breaker for the model service.
3. Add per-client rate limiting.
4. Replace the in-memory cache with Redis so several gateway copies share it.
5. Add a small Vue.js page with an upload box and a result view.
