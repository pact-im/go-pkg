package process

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
)

func TestChainOrderAndNesting(t *testing.T) {
	for count := range 5 {
		t.Run("N="+strconv.Itoa(count), func(t *testing.T) {
			var events []string
			deps := make([]Runner, count)
			for i := range deps {
				label := strconv.Itoa(i)
				deps[i] = RunnerFunc(func(ctx context.Context, callback Callback) error {
					events = append(events, "start:"+label)
					err := callback(ctx)
					events = append(events, "stop:"+label)
					return err
				})
			}

			err := Chain(deps...).Run(t.Context(), func(_ context.Context) error {
				events = append(events, "cb")
				return nil
			})
			if err != nil {
				t.Fatalf("Chain.Run() = %v, want nil", err)
			}

			want := make([]string, 0, 2*count+1)
			for i := range count {
				want = append(want, "start:"+strconv.Itoa(i))
			}
			want = append(want, "cb")
			for i := count - 1; i >= 0; i-- {
				want = append(want, "stop:"+strconv.Itoa(i))
			}
			if !slices.Equal(events, want) {
				t.Fatalf("events = %v, want %v", events, want)
			}
		})
	}
}

func TestChainStartFailureUnwindsStarted(t *testing.T) {
	errBoom := errors.New("start boom")
	var events []string

	dep0 := RunnerFunc(func(ctx context.Context, callback Callback) error {
		events = append(events, "start:0")
		err := callback(ctx)
		events = append(events, "stop:0")
		return err
	})
	dep1 := RunnerFunc(func(_ context.Context, _ Callback) error {
		events = append(events, "fail:1")
		return errBoom
	})
	dep2 := RunnerFunc(func(ctx context.Context, callback Callback) error {
		events = append(events, "start:2")
		return callback(ctx)
	})

	err := Chain(dep0, dep1, dep2).Run(t.Context(), func(_ context.Context) error {
		events = append(events, "cb")
		return nil
	})
	if !errors.Is(err, errBoom) {
		t.Fatalf("Chain.Run() = %v, want %v", err, errBoom)
	}
	want := []string{"start:0", "fail:1", "stop:0"}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
}

func TestChainSliceIsolationAndReuse(t *testing.T) {
	var runs int
	dep0 := RunnerFunc(func(ctx context.Context, callback Callback) error {
		runs++
		return callback(ctx)
	})
	dep1 := RunnerFunc(func(ctx context.Context, callback Callback) error {
		runs++
		return callback(ctx)
	})

	deps := []Runner{dep0, dep1}
	ch := Chain(deps...)
	// Mutating the caller slice must not affect the constructed Chain.
	deps[0] = RunnerFunc(func(_ context.Context, _ Callback) error {
		return errors.New("mutated")
	})

	for i := range 2 {
		if err := ch.Run(t.Context(), func(_ context.Context) error { return nil }); err != nil {
			t.Fatalf("cycle %d: Chain.Run() = %v, want nil", i, err)
		}
	}
	if runs != 4 {
		t.Fatalf("runs = %d, want 4", runs)
	}
}
