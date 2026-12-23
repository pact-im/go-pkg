package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"go.pact.im/x/process"
)

// ErrFatalExit signals a permanent worker failure that removes the entry from
// the manager rather than leaving it stopped.
var ErrFatalExit = errors.New("fatal worker exit")

// WorkerConfig holds configuration persisted in [Store] across suspend, resume,
// and service restarts.
type WorkerConfig struct {
	Prefix string `json:"prefix"`
}

// Worker processes submitted payloads while running and implements
// [process.Runner].
type Worker struct {
	cfg      WorkerConfig
	jobs     chan jobReq
	fail     chan error
	handled  atomic.Int64
	failOnce sync.Once
}

type jobReq struct {
	payload string
	reply   chan string
}

// NewWorker returns a new Worker for cfg.
func NewWorker(cfg WorkerConfig) *Worker {
	return &Worker{
		cfg:  cfg,
		jobs: make(chan jobReq),
		fail: make(chan error, 1),
	}
}

// Submit sends payload to the running worker and waits for the transformed
// response or ctx cancellation.
func (w *Worker) Submit(ctx context.Context, payload string) (string, error) {
	reply := make(chan string, 1)
	select {
	case w.jobs <- jobReq{payload: payload, reply: reply}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	select {
	case out := <-reply:
		return out, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// Handled returns the number of jobs completed by this worker instance.
func (w *Worker) Handled() int64 {
	return w.handled.Load()
}

// Fail causes the running worker to exit on its own with err.
func (w *Worker) Fail(err error) {
	w.failOnce.Do(func() {
		w.fail <- err
	})
}

// Run implements [process.Runner].
func (w *Worker) Run(ctx context.Context, callback process.Callback) error {
	return process.Leaf(
		func(bgctx context.Context) error {
			for {
				select {
				case req := <-w.jobs:
					w.handled.Add(1)
					req.reply <- w.cfg.Prefix + ":" + req.payload
				case err := <-w.fail:
					return err
				case <-bgctx.Done():
					return nil
				}
			}
		},
		nil,
	).Run(ctx, callback)
}
