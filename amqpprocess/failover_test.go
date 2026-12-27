package amqpprocess

import (
	"context"
	"errors"
	"reflect"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
)

func TestFailoverRotatingAndAllFail(t *testing.T) {
	errNode1 := errors.New("node 1 down")
	errNode2 := errors.New("node 2 down")
	errNode3 := errors.New("node 3 down")

	var tried []int
	f := &Failover{
		Connectors: []Connector{
			ConnectorFunc(func(context.Context) (*amqp.Connection, error) {
				tried = append(tried, 1)
				return nil, errNode1
			}),
			ConnectorFunc(func(context.Context) (*amqp.Connection, error) {
				tried = append(tried, 2)
				return nil, errNode2
			}),
			ConnectorFunc(func(context.Context) (*amqp.Connection, error) {
				tried = append(tried, 3)
				return nil, errNode3
			}),
		},
	}

	// First Connect starts at node 1, tries all three, and returns joined errors.
	_, err := f.Connect(t.Context())
	if !errors.Is(err, errNode1) || !errors.Is(err, errNode2) || !errors.Is(err, errNode3) {
		t.Fatalf("Connect(1) err = %v, want all three node errors", err)
	}
	if !reflect.DeepEqual(tried, []int{1, 2, 3}) {
		t.Fatalf("Connect(1) order = %v, want [1 2 3]", tried)
	}

	// Second Connect rotates start to node 2.
	tried = nil
	_, err = f.Connect(t.Context())
	if !errors.Is(err, errNode1) || !errors.Is(err, errNode2) || !errors.Is(err, errNode3) {
		t.Fatalf("Connect(2) err = %v, want all three node errors", err)
	}
	if !reflect.DeepEqual(tried, []int{2, 3, 1}) {
		t.Fatalf("Connect(2) order = %v, want [2 3 1]", tried)
	}
}

func TestFailoverSucceedsOnFallbackNode(t *testing.T) {
	want := &amqp.Connection{}
	var tried []int
	f := &Failover{
		Connectors: []Connector{
			ConnectorFunc(func(context.Context) (*amqp.Connection, error) {
				tried = append(tried, 1)
				return nil, errors.New("node 1 refused")
			}),
			ConnectorFunc(func(context.Context) (*amqp.Connection, error) {
				tried = append(tried, 2)
				return want, nil
			}),
			ConnectorFunc(func(context.Context) (*amqp.Connection, error) {
				tried = append(tried, 3)
				return nil, errors.New("should not be reached")
			}),
		},
	}

	got, err := f.Connect(t.Context())
	if err != nil {
		t.Fatalf("Connect() = %v, want nil", err)
	}
	if got != want {
		t.Fatalf("Connect() conn = %p, want %p", got, want)
	}
	if !reflect.DeepEqual(tried, []int{1, 2}) {
		t.Fatalf("tried = %v, want [1 2]", tried)
	}
}

func TestFailoverContextCancellation(t *testing.T) {
	t.Run("BeforeAttempt", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		var called bool
		f := &Failover{
			Connectors: []Connector{
				ConnectorFunc(func(context.Context) (*amqp.Connection, error) {
					called = true
					return nil, nil
				}),
			},
		}
		if _, err := f.Connect(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("Connect(canceled) = %v, want context.Canceled", err)
		}
		if called {
			t.Fatal("connector should not be called when ctx is already canceled")
		}
	})

	t.Run("DuringAttempt", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		var secondCalled bool
		f := &Failover{
			Connectors: []Connector{
				ConnectorFunc(func(context.Context) (*amqp.Connection, error) {
					cancel()
					return nil, errors.New("aborted")
				}),
				ConnectorFunc(func(context.Context) (*amqp.Connection, error) {
					secondCalled = true
					return nil, nil
				}),
			},
		}
		if _, err := f.Connect(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("Connect(canceled during attempt) = %v, want context.Canceled", err)
		}
		if secondCalled {
			t.Fatal("second connector should not be called after ctx is canceled")
		}
	})
}

func TestFailoverPanicsOnEmptyConnectors(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic on empty Connectors")
		}
	}()
	var f Failover
	_, _ = f.Connect(t.Context())
}
