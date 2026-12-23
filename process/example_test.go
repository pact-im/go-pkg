package process_test

import (
	"context"
	"fmt"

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

