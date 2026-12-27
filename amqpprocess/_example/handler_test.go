package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.pact.im/x/amqpprocess"
)

type stubPublisher struct {
	err error
	got []Event
}

func (s *stubPublisher) Publish(_ context.Context, key string, payload []byte) error {
	if s.err != nil {
		return s.err
	}
	s.got = append(s.got, Event{RoutingKey: key, Payload: string(payload)})
	return nil
}

func TestHandlerPublish(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		pubErr     error
		wantStatus int
		wantCount  int
	}{
		{
			name:       "Accepted",
			body:       `{"routing_key":"events.created","payload":"hello"}`,
			wantStatus: http.StatusAccepted,
			wantCount:  1,
		},
		{
			name:       "InvalidJSON",
			body:       `{`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "MissingRoutingKey",
			body:       `{"payload":"hello"}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "NotConnected",
			body:       `{"routing_key":"events.created","payload":"hello"}`,
			pubErr:     amqpprocess.ErrNotConnected,
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:       "Closed",
			body:       `{"routing_key":"events.created","payload":"hello"}`,
			pubErr:     amqpprocess.ErrClosed,
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:       "InternalError",
			body:       `{"routing_key":"events.created","payload":"hello"}`,
			pubErr:     errors.New("broker error"),
			wantStatus: http.StatusInternalServerError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pub := &stubPublisher{err: tc.pubErr}
			h := NewHandler(pub, new(EventLog))

			req := httptest.NewRequestWithContext(
				t.Context(),
				http.MethodPost,
				"/events",
				strings.NewReader(tc.body),
			)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if len(pub.got) != tc.wantCount {
				t.Fatalf("published count = %d, want %d", len(pub.got), tc.wantCount)
			}
		})
	}
}

func TestHandlerListEvents(t *testing.T) {
	log := new(EventLog)
	log.Append(Event{RoutingKey: "events.a", Payload: "one"})
	log.Append(Event{RoutingKey: "events.b", Payload: "two"})

	h := NewHandler(&stubPublisher{}, log)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/events", http.NoBody)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	var got []Event
	if err := json.UnmarshalRead(rec.Body, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(got) != 2 || got[0].RoutingKey != "events.a" || got[1].Payload != "two" {
		t.Fatalf("got events = %+v", got)
	}
}
