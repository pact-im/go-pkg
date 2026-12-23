package process_test

import (
	"context"
	"fmt"
	"slices"

	"go.pact.im/x/process"
)

func ExampleChain() {
	makeDep := func(name string) process.Runner {
		return process.RunnerFunc(func(ctx context.Context, callback process.Callback) error {
			fmt.Println("start", name)
			err := callback(ctx)
			fmt.Println("stop", name)
			return err
		})
	}

	r := process.Chain(makeDep("db"), makeDep("api"))
	_ = r.Run(context.Background(), func(_ context.Context) error {
		fmt.Println("ready")
		return nil
	})
	// Output:
	// start db
	// start api
	// ready
	// stop api
	// stop db
}

func ExampleSequential() {
	makeDep := func(name string) process.Runner {
		return process.RunnerFunc(func(ctx context.Context, callback process.Callback) error {
			fmt.Println("start", name)
			err := callback(ctx)
			fmt.Println("stop", name)
			return err
		})
	}

	r := process.Sequential(makeDep("storage"), makeDep("worker"))
	_ = r.Run(context.Background(), func(_ context.Context) error {
		fmt.Println("serving")
		return nil
	})
	// Output:
	// start storage
	// start worker
	// serving
	// stop worker
	// stop storage
}

type greetingWorker struct {
	prefix string
}

func (w *greetingWorker) Run(ctx context.Context, callback process.Callback) error {
	return callback(ctx)
}

func (w *greetingWorker) Greet(name string) string {
	return w.prefix + ", " + name
}

func ExampleTable() {
	var tbl process.Table[string, *greetingWorker]

	_ = tbl.Run(context.Background(), func(ctx context.Context) error {
		if err := tbl.Start(ctx, "en", &greetingWorker{prefix: "hello"}); err != nil {
			return err
		}
		if err := tbl.Edit(ctx, "draft", func(_ context.Context, e *process.Entry[*greetingWorker]) error {
			return e.PutStopped()
		}); err != nil {
			return err
		}

		msg, err := tbl.UseResult("en", func(w *greetingWorker) (string, error) {
			return w.Greet("world"), nil
		})
		if err != nil {
			return err
		}
		fmt.Println(msg)

		var keys []string
		for k, st := range tbl.All() {
			keys = append(keys, fmt.Sprintf("%s=%s", k, st))
		}
		slices.Sort(keys)
		fmt.Println(keys, tbl.Len())
		return nil
	})
	// Output:
	// hello, world
	// [draft=stopped en=running] 2
}
