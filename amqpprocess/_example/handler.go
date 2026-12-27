package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"

	"go.pact.im/x/amqpprocess"
)

// EventPublisher publishes an event payload under a routing key.
type EventPublisher interface {
	Publish(ctx context.Context, key string, payload []byte) error
}

type publishRequest struct {
	RoutingKey string `json:"routing_key"`
	Payload    string `json:"payload"`
}

// NewHandler returns an [http.Handler] exposing event publishing and consumed
// event inspection.
func NewHandler(pub EventPublisher, log *EventLog) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("POST /events", func(w http.ResponseWriter, r *http.Request) {
		var req publishRequest
		if err := json.UnmarshalRead(r.Body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.RoutingKey == "" {
			http.Error(w, "routing_key is required", http.StatusBadRequest)
			return
		}
		if err := pub.Publish(r.Context(), req.RoutingKey, []byte(req.Payload)); err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})

	mux.HandleFunc("GET /events", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, log.Snapshot())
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
	case errors.Is(err, amqpprocess.ErrNotConnected), errors.Is(err, amqpprocess.ErrClosed):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	default:
		http.Error(w, fmt.Sprintf("internal error: %v", err), http.StatusInternalServerError)
	}
}
