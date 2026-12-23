package main

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"

	"go.pact.im/x/process"
)

type createResponse struct {
	ID string `json:"id"`
}

type submitRequest struct {
	Payload string `json:"payload"`
}

// NewHandler returns an [http.Handler] exposing [Manager] operations.
func NewHandler(mgr *Manager) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /workers", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, mgr.Snapshot())
	})

	mux.HandleFunc("POST /workers/{id}", func(w http.ResponseWriter, r *http.Request) {
		var cfg WorkerConfig
		if err := json.UnmarshalRead(r.Body, &cfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		id, err := mgr.Create(r.Context(), r.PathValue("id"), cfg)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, createResponse{ID: id})
	})

	mux.HandleFunc("POST /workers/{id}/suspend", func(w http.ResponseWriter, r *http.Request) {
		if err := mgr.Suspend(r.Context(), r.PathValue("id")); err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /workers/{id}/resume", func(w http.ResponseWriter, r *http.Request) {
		if err := mgr.Resume(r.Context(), r.PathValue("id")); err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("DELETE /workers/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := mgr.Delete(r.Context(), r.PathValue("id")); err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /workers/{id}/jobs", func(w http.ResponseWriter, r *http.Request) {
		var req submitRequest
		if err := json.UnmarshalRead(r.Body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mgr.Submit(r.Context(), r.PathValue("id"), req.Payload)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.MarshalWrite(w, v)
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, process.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, process.ErrNotRunning), errors.Is(err, process.ErrInvalidState):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, process.ErrClosed):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	default:
		http.Error(w, fmt.Sprintf("internal error: %v", err), http.StatusInternalServerError)
	}
}
