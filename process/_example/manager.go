package main

import (
	"context"
	"errors"
	"sync"

	"go.pact.im/x/process"
)

// Manager coordinates dynamic keyed workers with create, suspend, resume, and
// delete operations backed by [process.Table].
type Manager struct {
	table process.Table[string, *Worker]

	mu      sync.RWMutex
	configs map[string]WorkerConfig
}

// NewManager returns a new Manager ready to be started via [Manager.Run].
func NewManager() *Manager {
	m := &Manager{
		configs: make(map[string]WorkerConfig),
	}
	m.table.OnExit = m.onExit
	return m
}

// Run implements [process.Runner].
func (m *Manager) Run(ctx context.Context, callback process.Callback) error {
	return m.table.Run(ctx, func(ctx context.Context) error {
		defer m.clearConfigs()
		return callback(ctx)
	})
}

func (m *Manager) clearConfigs() {
	m.mu.Lock()
	clear(m.configs)
	m.mu.Unlock()
}

func (m *Manager) onExit(ctx context.Context, id string, e *process.Entry[*Worker], _ *Worker, err error) {
	if !errors.Is(err, ErrFatalExit) {
		return
	}
	m.mu.Lock()
	delete(m.configs, id)
	m.mu.Unlock()
	_ = e.Remove(ctx)
}

// Create registers and starts a new worker for id. It returns
// [process.ErrInvalidState] if id already exists.
func (m *Manager) Create(ctx context.Context, id string, cfg WorkerConfig) (string, error) {
	return m.table.EditResult(ctx, id, func(ctx context.Context, e *process.Entry[*Worker]) (string, error) {
		if e.State() != process.EntryAbsent {
			return "", process.ErrInvalidState
		}
		w := NewWorker(cfg)
		if err := e.Start(ctx, w); err != nil {
			return "", err
		}
		m.mu.Lock()
		m.configs[id] = cfg
		m.mu.Unlock()
		return id, nil
	})
}

// Suspend gracefully drains in-flight jobs and stops id while retaining its
// configuration for a future [Manager.Resume].
func (m *Manager) Suspend(ctx context.Context, id string) error {
	return m.table.Stop(ctx, id)
}

// Resume starts a fresh worker instance for a previously suspended id.
func (m *Manager) Resume(ctx context.Context, id string) error {
	return m.table.Edit(ctx, id, func(ctx context.Context, e *process.Entry[*Worker]) error {
		if e.State() == process.EntryAbsent {
			return process.ErrNotFound
		}
		if e.State() != process.EntryStopped {
			return process.ErrInvalidState
		}
		m.mu.RLock()
		cfg := m.configs[id]
		m.mu.RUnlock()
		return e.Start(ctx, NewWorker(cfg))
	})
}

// Delete drains and stops id if running and removes both the entry and its
// stored configuration.
func (m *Manager) Delete(ctx context.Context, id string) error {
	return m.table.Edit(ctx, id, func(ctx context.Context, e *process.Entry[*Worker]) error {
		if err := e.Remove(ctx); err != nil {
			return err
		}
		m.mu.Lock()
		delete(m.configs, id)
		m.mu.Unlock()
		return nil
	})
}

// JobResult holds the output of a submitted job together with the worker’s
// cumulative handled count.
type JobResult struct {
	Result  string `json:"result"`
	Handled int64  `json:"handled"`
}

// Submit routes a job to the running worker under a draining lease.
func (m *Manager) Submit(ctx context.Context, id, payload string) (JobResult, error) {
	return m.table.UseResult(id, func(w *Worker) (JobResult, error) {
		out, err := w.Submit(ctx, payload)
		if err != nil {
			return JobResult{}, err
		}
		return JobResult{
			Result:  out,
			Handled: w.Handled(),
		}, nil
	})
}

// Fail triggers a spontaneous exit on the running worker for id.
func (m *Manager) Fail(id string, err error) error {
	return m.table.Use(id, func(w *Worker) error {
		w.Fail(err)
		return nil
	})
}

// Snapshot returns the current states of all non-absent workers.
func (m *Manager) Snapshot() map[string]string {
	out := make(map[string]string, m.table.Len())
	for id, st := range m.table.All() {
		out[id] = st.String()
	}
	return out
}
