package main

import (
	"cmp"
	"context"
	"iter"
	"slices"
	"sync"

	"go.pact.im/x/process"
)

// WorkerRecord holds persisted state for a managed worker.
type WorkerRecord struct {
	ID        string
	Config    WorkerConfig
	Suspended bool
}

// Store persists worker records across suspend, resume, and service restarts.
type Store interface {
	// List returns an iterator over all persisted worker records.
	List(ctx context.Context) iter.Seq2[WorkerRecord, error]

	// Create persists a new active worker record for id.
	Create(ctx context.Context, id string, cfg WorkerConfig) error

	// Suspend marks id as suspended.
	Suspend(ctx context.Context, id string) error

	// Resume clears the suspended mark for id and returns its stored
	// configuration.
	Resume(ctx context.Context, id string) (WorkerConfig, error)

	// Delete removes the worker record for id if present.
	Delete(ctx context.Context, id string) error
}

// MemoryStore is an in-memory [Store] implementation. The zero value is an
// empty store ready for use.
type MemoryStore struct {
	mu      sync.Mutex
	records map[string]WorkerRecord
}

// List implements [Store].
func (s *MemoryStore) List(_ context.Context) iter.Seq2[WorkerRecord, error] {
	s.mu.Lock()
	records := make([]WorkerRecord, 0, len(s.records))
	for _, rec := range s.records {
		records = append(records, rec)
	}
	s.mu.Unlock()
	slices.SortFunc(records, func(a, b WorkerRecord) int {
		return cmp.Compare(a.ID, b.ID)
	})

	return func(yield func(WorkerRecord, error) bool) {
		for _, rec := range records {
			if !yield(rec, nil) {
				return
			}
		}
	}
}

// Create implements [Store].
func (s *MemoryStore) Create(_ context.Context, id string, cfg WorkerConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.records == nil {
		s.records = make(map[string]WorkerRecord)
	}
	if _, exists := s.records[id]; exists {
		return process.ErrInvalidState
	}
	s.records[id] = WorkerRecord{
		ID:     id,
		Config: cfg,
	}
	return nil
}

// Suspend implements [Store].
func (s *MemoryStore) Suspend(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, exists := s.records[id]
	if !exists {
		return process.ErrNotFound
	}
	rec.Suspended = true
	s.records[id] = rec
	return nil
}

// Resume implements [Store].
func (s *MemoryStore) Resume(_ context.Context, id string) (WorkerConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, exists := s.records[id]
	if !exists {
		return WorkerConfig{}, process.ErrNotFound
	}
	rec.Suspended = false
	s.records[id] = rec
	return rec.Config, nil
}

// Delete implements [Store].
func (s *MemoryStore) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.records, id)
	return nil
}
