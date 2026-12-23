package process

import (
	"context"
	"errors"
	"testing"
)

func TestRunnerFunc(t *testing.T) {
	errBoom := errors.New("boom")
	called := false

	r := RunnerFunc(func(ctx context.Context, callback Callback) error {
		called = true
		return callback(ctx)
	})
	err := r.Run(t.Context(), func(_ context.Context) error {
		return errBoom
	})
	if !called {
		t.Fatal("RunnerFunc was not invoked")
	}
	if !errors.Is(err, errBoom) {
		t.Fatalf("RunnerFunc.Run() = %v, want %v", err, errBoom)
	}
}

func TestNop(t *testing.T) {
	errBoom := errors.New("boom")

	if err := Nop().Run(t.Context(), func(_ context.Context) error {
		return nil
	}); err != nil {
		t.Fatalf("Nop.Run(nil) = %v, want nil", err)
	}
	if err := Nop().Run(t.Context(), func(_ context.Context) error {
		return errBoom
	}); !errors.Is(err, errBoom) {
		t.Fatalf("Nop.Run(err) = %v, want %v", err, errBoom)
	}
}

func TestPrefixedError(t *testing.T) {
	sentinel := errors.New("boom")

	if err := PrefixedError("svc", Nop()).Run(t.Context(), func(_ context.Context) error {
		return nil
	}); err != nil {
		t.Fatalf("PrefixedError(nil): got %v, want nil", err)
	}

	err := PrefixedError("svc", Nop()).Run(t.Context(), func(_ context.Context) error {
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("PrefixedError error = %v, want wraps %v", err, sentinel)
	}
	if got := err.Error(); got != "svc: boom" {
		t.Fatalf("PrefixedError.Error() = %q, want %q", got, "svc: boom")
	}
}
