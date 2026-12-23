package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
)

func startExampleServer(t *testing.T) (*Manager, *httptest.Server, func()) {
	t.Helper()

	mgr := NewManager(new(MemoryStore))
	opened := make(chan struct{})
	release := make(chan struct{})
	runDone := make(chan error, 1)

	go func() {
		runDone <- mgr.Run(t.Context(), func(_ context.Context) error {
			close(opened)
			<-release
			return nil
		})
	}()
	<-opened
	synctest.Wait()

	srv := httptest.NewTestServer(t, NewHandler(mgr))
	stop := func() {
		close(release)
		synctest.Wait()
		if err := <-runDone; err != nil {
			t.Errorf("Manager.Run() = %v, want nil", err)
		}
	}
	return mgr, srv, stop
}

func doRequest(t *testing.T, srv *httptest.Server, method, path string, body io.Reader) (int, []byte) {
	t.Helper()

	client := srv.Client()
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp.StatusCode, data
}

func doJSONRequest(t *testing.T, srv *httptest.Server, method, path string, body any) (int, []byte) {
	t.Helper()

	var buf bytes.Buffer
	if body != nil {
		if err := json.MarshalWrite(&buf, body); err != nil {
			t.Fatalf("marshal request: %v", err)
		}
	}
	return doRequest(t, srv, method, path, &buf)
}

func TestHandlerEndpoints(t *testing.T) {
	cases := []struct {
		name       string
		setup      func(t *testing.T, mgr *Manager)
		method     string
		path       string
		body       any
		rawBody    string
		wantStatus int
		check      func(t *testing.T, mgr *Manager, body []byte)
	}{
		{
			name:       "CreateWorker",
			method:     http.MethodPost,
			path:       "/workers/alpha",
			body:       WorkerConfig{Prefix: "hi"},
			wantStatus: http.StatusCreated,
			check: func(t *testing.T, _ *Manager, body []byte) {
				t.Helper()
				var res createResponse
				if err := json.Unmarshal(body, &res); err != nil {
					t.Fatalf("unmarshal: %v", err)
				}
				if res.ID != "alpha" {
					t.Fatalf("id = %q, want alpha", res.ID)
				}
			},
		},
		{
			name:       "CreateBadJSON",
			method:     http.MethodPost,
			path:       "/workers/alpha",
			rawBody:    "{bad",
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "DuplicateCreateConflict",
			setup: func(t *testing.T, mgr *Manager) {
				t.Helper()
				if _, err := mgr.Create(t.Context(), "alpha", WorkerConfig{Prefix: "hi"}); err != nil {
					t.Fatalf("Create: %v", err)
				}
			},
			method:     http.MethodPost,
			path:       "/workers/alpha",
			body:       WorkerConfig{Prefix: "dup"},
			wantStatus: http.StatusConflict,
		},
		{
			name: "SubmitRunning",
			setup: func(t *testing.T, mgr *Manager) {
				t.Helper()
				if _, err := mgr.Create(t.Context(), "alpha", WorkerConfig{Prefix: "hi"}); err != nil {
					t.Fatalf("Create: %v", err)
				}
				if _, err := mgr.Submit(t.Context(), "alpha", "warmup"); err != nil {
					t.Fatalf("warmup Submit: %v", err)
				}
			},
			method:     http.MethodPost,
			path:       "/workers/alpha/jobs",
			body:       submitRequest{Payload: "job1"},
			wantStatus: http.StatusOK,
			check: func(t *testing.T, _ *Manager, body []byte) {
				t.Helper()
				var res JobResult
				if err := json.Unmarshal(body, &res); err != nil {
					t.Fatalf("unmarshal: %v", err)
				}
				if res.Result != "hi:job1" || res.Handled != 2 {
					t.Fatalf("res = %+v, want {Result:hi:job1 Handled:2}", res)
				}
			},
		},
		{
			name:       "SubmitBadJSON",
			method:     http.MethodPost,
			path:       "/workers/alpha/jobs",
			rawBody:    "{bad",
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "SubmitSuspendedConflict",
			setup: func(t *testing.T, mgr *Manager) {
				t.Helper()
				if _, err := mgr.Create(t.Context(), "alpha", WorkerConfig{Prefix: "hi"}); err != nil {
					t.Fatalf("Create: %v", err)
				}
				if err := mgr.Suspend(t.Context(), "alpha"); err != nil {
					t.Fatalf("Suspend: %v", err)
				}
			},
			method:     http.MethodPost,
			path:       "/workers/alpha/jobs",
			body:       submitRequest{Payload: "job2"},
			wantStatus: http.StatusConflict,
		},
		{
			name: "Suspend",
			setup: func(t *testing.T, mgr *Manager) {
				t.Helper()
				if _, err := mgr.Create(t.Context(), "alpha", WorkerConfig{Prefix: "hi"}); err != nil {
					t.Fatalf("Create: %v", err)
				}
			},
			method:     http.MethodPost,
			path:       "/workers/alpha/suspend",
			wantStatus: http.StatusNoContent,
			check: func(t *testing.T, mgr *Manager, _ []byte) {
				t.Helper()
				if got := mgr.Snapshot(); !maps.Equal(got, map[string]string{"alpha": "stopped"}) {
					t.Fatalf("Snapshot() = %v, want alpha=stopped", got)
				}
			},
		},
		{
			name: "SuspendStoppedIdempotent",
			setup: func(t *testing.T, mgr *Manager) {
				t.Helper()
				if _, err := mgr.Create(t.Context(), "alpha", WorkerConfig{Prefix: "hi"}); err != nil {
					t.Fatalf("Create: %v", err)
				}
				if err := mgr.Suspend(t.Context(), "alpha"); err != nil {
					t.Fatalf("Suspend: %v", err)
				}
			},
			method:     http.MethodPost,
			path:       "/workers/alpha/suspend",
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "SuspendMissingNotFound",
			method:     http.MethodPost,
			path:       "/workers/missing/suspend",
			wantStatus: http.StatusNotFound,
		},
		{
			name: "ResumeRetainsConfigAndResetsInstance",
			setup: func(t *testing.T, mgr *Manager) {
				t.Helper()
				if _, err := mgr.Create(t.Context(), "alpha", WorkerConfig{Prefix: "hi"}); err != nil {
					t.Fatalf("Create: %v", err)
				}
				if _, err := mgr.Submit(t.Context(), "alpha", "before"); err != nil {
					t.Fatalf("Submit before suspend: %v", err)
				}
				if err := mgr.Suspend(t.Context(), "alpha"); err != nil {
					t.Fatalf("Suspend: %v", err)
				}
			},
			method:     http.MethodPost,
			path:       "/workers/alpha/resume",
			wantStatus: http.StatusNoContent,
			check: func(t *testing.T, mgr *Manager, _ []byte) {
				t.Helper()
				res, err := mgr.Submit(t.Context(), "alpha", "job3")
				if err != nil || res.Result != "hi:job3" || res.Handled != 1 {
					t.Fatalf("Submit after resume = (%+v, %v), want ({Result:hi:job3 Handled:1}, nil)", res, err)
				}
			},
		},
		{
			name: "ResumeRunningIdempotent",
			setup: func(t *testing.T, mgr *Manager) {
				t.Helper()
				if _, err := mgr.Create(t.Context(), "alpha", WorkerConfig{Prefix: "hi"}); err != nil {
					t.Fatalf("Create: %v", err)
				}
			},
			method:     http.MethodPost,
			path:       "/workers/alpha/resume",
			wantStatus: http.StatusNoContent,
			check: func(t *testing.T, mgr *Manager, _ []byte) {
				t.Helper()
				res, err := mgr.Submit(t.Context(), "alpha", "still-running")
				if err != nil || res.Result != "hi:still-running" || res.Handled != 1 {
					t.Fatalf("Submit after idempotent resume = (%+v, %v), want ({Result:hi:still-running Handled:1}, nil)", res, err)
				}
			},
		},
		{
			name:       "ResumeMissingNotFound",
			method:     http.MethodPost,
			path:       "/workers/missing/resume",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "DeleteMissingIdempotent",
			method:     http.MethodDelete,
			path:       "/workers/missing",
			wantStatus: http.StatusNoContent,
		},
		{
			name: "DeleteRemovesEntry",
			setup: func(t *testing.T, mgr *Manager) {
				t.Helper()
				if _, err := mgr.Create(t.Context(), "alpha", WorkerConfig{Prefix: "hi"}); err != nil {
					t.Fatalf("Create: %v", err)
				}
			},
			method:     http.MethodDelete,
			path:       "/workers/alpha",
			wantStatus: http.StatusNoContent,
			check: func(t *testing.T, mgr *Manager, _ []byte) {
				t.Helper()
				if got := mgr.Snapshot(); len(got) != 0 {
					t.Fatalf("Snapshot() = %v, want empty", got)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mgr, srv, stop := startExampleServer(t)
				defer stop()

				if tc.setup != nil {
					tc.setup(t, mgr)
				}

				var status int
				var body []byte
				if tc.rawBody != "" {
					status, body = doRequest(t, srv, tc.method, tc.path, strings.NewReader(tc.rawBody))
				} else {
					status, body = doJSONRequest(t, srv, tc.method, tc.path, tc.body)
				}
				if status != tc.wantStatus {
					t.Fatalf("%s %s = %d (%s), want %d", tc.method, tc.path, status, body, tc.wantStatus)
				}
				if tc.check != nil {
					tc.check(t, mgr, body)
				}
			})
		})
	}
}

func TestHandlerOnExitPolicy(t *testing.T) {
	cases := []struct {
		name     string
		exitErr  error
		wantSnap map[string]string
	}{
		{
			name:     "TransientLeavesStopped",
			exitErr:  errors.New("transient"),
			wantSnap: map[string]string{"w1": "stopped"},
		},
		{
			name:     "FatalRemovesEntry",
			exitErr:  ErrFatalExit,
			wantSnap: map[string]string{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mgr, srv, stop := startExampleServer(t)
				defer stop()

				if _, err := mgr.Create(t.Context(), "w1", WorkerConfig{Prefix: "p"}); err != nil {
					t.Fatalf("Create: %v", err)
				}
				if err := mgr.Fail("w1", tc.exitErr); err != nil {
					t.Fatalf("Fail: %v", err)
				}
				synctest.Wait()

				status, body := doJSONRequest(t, srv, http.MethodGet, "/workers", nil)
				if status != http.StatusOK {
					t.Fatalf("GET /workers = %d, want 200", status)
				}
				var snap map[string]string
				if err := json.Unmarshal(body, &snap); err != nil {
					t.Fatalf("unmarshal snapshot: %v", err)
				}
				if !maps.Equal(snap, tc.wantSnap) {
					t.Fatalf("snapshot = %v, want %v", snap, tc.wantSnap)
				}
			})
		})
	}
}

func TestHandlerClosedAndInternalErrors(t *testing.T) {
	t.Run("DeleteWhileClosedReturns503", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			mgr := NewManager(new(MemoryStore))
			srv := httptest.NewTestServer(t, NewHandler(mgr))

			status, _ := doRequest(t, srv, http.MethodDelete, "/workers/alpha", nil)
			if status != http.StatusServiceUnavailable {
				t.Fatalf("DELETE /workers/alpha on idle manager = %d, want 503", status)
			}
		})
	})

	t.Run("WriteErrorInternalReturns500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeError(rec, errors.New("unexpected"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("writeError(default) status = %d, want 500", rec.Code)
		}
	})
}

func TestWorkerSubmitCanceled(t *testing.T) {
	t.Run("CanceledBeforeSend", func(t *testing.T) {
		w := NewWorker(WorkerConfig{Prefix: "p"})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		if _, err := w.Submit(ctx, "job"); !errors.Is(err, context.Canceled) {
			t.Fatalf("Submit(canceled) = %v, want context.Canceled", err)
		}
	})

	t.Run("CanceledWhileAwaitingReply", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := NewWorker(WorkerConfig{Prefix: "p"})
			ctx, cancel := context.WithCancel(t.Context())

			received := make(chan struct{})
			go func() {
				<-w.jobs
				close(received)
			}()

			errCh := make(chan error, 1)
			go func() {
				_, err := w.Submit(ctx, "job")
				errCh <- err
			}()

			<-received
			synctest.Wait()
			cancel()

			if err := <-errCh; !errors.Is(err, context.Canceled) {
				t.Fatalf("Submit(canceled awaiting reply) = %v, want context.Canceled", err)
			}
		})
	})
}
