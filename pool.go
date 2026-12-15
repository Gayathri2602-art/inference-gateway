package main

import (
	"context"
	"errors"
	"sync"
)

// ErrQueueFull is returned when every worker is busy and the queue is full.
// The server turns it into HTTP 503 so clients can back off.
var ErrQueueFull = errors.New("queue full")

type job struct {
	ctx    context.Context
	input  []byte
	result chan jobResult
}

type jobResult struct {
	out []byte
	err error
}

// Pool runs inference jobs on a fixed number of worker goroutines.
// Limiting workers protects the model service from being overloaded.
type Pool struct {
	jobs      chan job
	wg        sync.WaitGroup
	predictor Predictor
}

// NewPool starts `workers` goroutines that read from a queue of `queueSize` jobs.
func NewPool(workers, queueSize int, p Predictor) *Pool {
	if workers < 1 {
		workers = 1
	}
	if queueSize < 0 {
		queueSize = 0
	}
	pool := &Pool{
		jobs:      make(chan job, queueSize),
		predictor: p,
	}
	for i := 0; i < workers; i++ {
		pool.wg.Add(1)
		go pool.worker()
	}
	return pool
}

func (p *Pool) worker() {
	defer p.wg.Done()
	for j := range p.jobs {
		// Skip work whose caller has already gone away.
		if err := j.ctx.Err(); err != nil {
			j.result <- jobResult{err: err}
			continue
		}
		out, err := p.predictor.Predict(j.ctx, j.input)
		j.result <- jobResult{out: out, err: err}
	}
}

// Submit queues a job and waits for the result. It returns ErrQueueFull
// immediately if the queue has no room, and respects ctx cancellation.
func (p *Pool) Submit(ctx context.Context, input []byte) ([]byte, error) {
	j := job{ctx: ctx, input: input, result: make(chan jobResult, 1)}

	select {
	case p.jobs <- j:
	default:
		return nil, ErrQueueFull
	}

	select {
	case r := <-j.result:
		return r.out, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Close stops accepting jobs and waits for running jobs to finish.
// Call it only after the HTTP server has stopped.
func (p *Pool) Close() {
	close(p.jobs)
	p.wg.Wait()
}
