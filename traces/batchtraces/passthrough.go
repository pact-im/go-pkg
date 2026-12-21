package batchtraces

import (
	"context"

	"go.pact.im/x/traces"
)

type passthrough struct {
	exp Exporter
}

// Passthrough returns a [traces.Handler] that immediately exports each finished
// span synchronously as a single-element batch instead of buffering.
//
// Its Handle method forwards the span’s ctx directly to [Exporter.Export],
// ignores the returned exported count, and returns Export’s error directly.
// Because [traces.Handler] may be called concurrently, exp must be safe for
// concurrent use. Passthrough panics if exp is nil.
func Passthrough(exp Exporter) traces.Handler {
	if exp == nil {
		panic("batchtraces: nil Exporter")
	}
	return &passthrough{exp: exp}
}

func (p *passthrough) Handle(ctx context.Context, rec traces.Record) error {
	_, err := p.exp.Export(ctx, []traces.Record{rec})
	return err
}
