package client

import (
	"context"
	"errors"
	"testing"
)

func TestClientRun(t *testing.T) {
	errOpen := errors.New("open failed")
	errCallback := errors.New("callback failed")

	type handle struct {
		id int
	}

	testCases := []struct {
		name         string
		openErr      error
		callbackErr  error
		wantCallback bool
		wantClose    bool
		wantErr      error
	}{
		{
			name:         "Success",
			wantCallback: true,
			wantClose:    true,
		},
		{
			name:    "Open error skips callback and close",
			openErr: errOpen,
			wantErr: errOpen,
		},
		{
			name:         "Callback error still closes handle",
			callbackErr:  errCallback,
			wantCallback: true,
			wantClose:    true,
			wantErr:      errCallback,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				callbackCalled bool
				closeCalled    bool
				closedHandle   *handle
			)
			wantHandle := &handle{id: 42}

			c := &Client[*handle]{
				Open: func(_ context.Context) (*handle, error) {
					if tc.openErr != nil {
						return nil, tc.openErr
					}
					return wantHandle, nil
				},
				Close: func(h *handle) {
					closeCalled = true
					closedHandle = h
				},
			}

			if got := c.Handle(); got != nil {
				t.Fatalf("Handle before Run = %v, want nil", got)
			}

			err := c.Run(t.Context(), func(_ context.Context) error {
				callbackCalled = true
				if got := c.Handle(); got != wantHandle {
					t.Fatalf("Handle inside Run = %v, want %v", got, wantHandle)
				}
				return tc.callbackErr
			})

			if got := c.Handle(); got != nil {
				t.Fatalf("Handle after Run = %v, want nil", got)
			}
			if callbackCalled != tc.wantCallback {
				t.Fatalf("callbackCalled = %v, want %v", callbackCalled, tc.wantCallback)
			}
			if closeCalled != tc.wantClose {
				t.Fatalf("closeCalled = %v, want %v", closeCalled, tc.wantClose)
			}
			if tc.wantClose && closedHandle != wantHandle {
				t.Fatalf("closedHandle = %v, want %v", closedHandle, wantHandle)
			}
			if err != tc.wantErr {
				t.Fatalf("Run error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestClientRunReuse(t *testing.T) {
	var seq int
	c := &Client[int]{
		Open: func(_ context.Context) (int, error) {
			seq++
			return seq, nil
		},
		Close: func(int) {},
	}

	for want := 1; want <= 3; want++ {
		if got := c.Handle(); got != 0 {
			t.Fatalf("iter %d: Handle before Run = %d, want 0", want, got)
		}
		err := c.Run(t.Context(), func(_ context.Context) error {
			if got := c.Handle(); got != want {
				t.Fatalf("iter %d: Handle inside Run = %d, want %d", want, got, want)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("iter %d: Run failed: %v", want, err)
		}
		if got := c.Handle(); got != 0 {
			t.Fatalf("iter %d: Handle after Run = %d, want 0", want, got)
		}
	}
}
