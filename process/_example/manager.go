package main

import (
	"context"
	"errors"

	"go.pact.im/x/process"
)

// Manager coordinates dynamic keyed workers with create, suspend, resume, and
// delete operations backed by [process.Table] and a [Store].
type Manager struct {
	table process.Table[string, *Worker]
	store Store
}

// NewManager returns a new Manager backed by store and ready to be started via
// [Manager.Run].
func NewManager(store Store) *Manager {
	m := &Manager{
		store: store,
	}
	m.table.OnExit = m.onExit
	return m
}

// Run implements [process.Runner].
func (m *Manager) Run(ctx context.Context, callback process.Callback) error {
	return m.table.Run(ctx, func(ctx context.Context) error {
		if err := m.load(ctx); err != nil {
			return err
		}
		return callback(ctx)
	})
}

func (m *Manager) load(ctx context.Context) error {
	for rec, err := range m.store.List(ctx) {
		if err != nil {
			return err
		}
		if rec.Suspended {
			err = m.table.Edit(ctx, rec.ID, func(_ context.Context, e *process.Entry[*Worker]) error {
				return e.PutStopped()
			})
		} else {
			err = m.table.Start(ctx, rec.ID, NewWorker(rec.Config))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) onExit(ctx context.Context, id string, e *process.Entry[*Worker], _ *Worker, err error) {
	if !errors.Is(err, ErrFatalExit) {
		return
	}
	if err := m.store.Delete(ctx, id); err != nil {
		return
	}
	_ = e.Remove(ctx)
}

// Create persists, registers, and starts a new worker for id. It returns
// [process.ErrInvalidState] if id already exists.
func (m *Manager) Create(ctx context.Context, id string, cfg WorkerConfig) (string, error) {
	return m.table.EditResult(ctx, id, func(ctx context.Context, e *process.Entry[*Worker]) (string, error) {
		if e.State() != process.EntryAbsent {
			return "", process.ErrInvalidState
		}
		if err := m.store.Create(ctx, id, cfg); err != nil {
			return "", err
		}
		if err := e.Start(ctx, NewWorker(cfg)); err != nil {
			_ = m.store.Delete(e.Context(), id)
			return "", err
		}
		return id, nil
	})
}

// Suspend gracefully drains in-flight jobs, stops id, and marks it suspended in
// the store while retaining its configuration for a future [Manager.Resume].
// Suspend is idempotent if id is already stopped.
func (m *Manager) Suspend(ctx context.Context, id string) error {
	return m.table.Edit(ctx, id, func(ctx context.Context, e *process.Entry[*Worker]) error {
		if err := e.Stop(ctx); err != nil {
			return err
		}
		return m.store.Suspend(ctx, id)
	})
}

// Resume clears the suspended state for id in the store and starts a fresh
// worker instance from the returned configuration. Resume is idempotent if id
// is already running.
func (m *Manager) Resume(ctx context.Context, id string) error {
	return m.table.Edit(ctx, id, func(ctx context.Context, e *process.Entry[*Worker]) error {
		switch e.State() {
		case process.EntryAbsent:
			return process.ErrNotFound
		case process.EntryRunning:
			return nil
		}
		cfg, err := m.store.Resume(ctx, id)
		if err != nil {
			return err
		}
		return e.Start(ctx, NewWorker(cfg))
	})
}

// Delete drains and stops id if running, removes its record from the store, and
// removes the entry from the table. Delete is idempotent if id is absent.
func (m *Manager) Delete(ctx context.Context, id string) error {
	return m.table.Edit(ctx, id, func(ctx context.Context, e *process.Entry[*Worker]) error {
		if e.State() == process.EntryAbsent {
			return nil
		}
		if err := e.Stop(ctx); err != nil {
			return err
		}
		if err := m.store.Delete(ctx, id); err != nil {
			return err
		}
		return e.Remove(ctx)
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
