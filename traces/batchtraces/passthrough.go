package batchtraces

import (
	"context"

	"go.pact.im/x/traces"
)

type passthrough struct {
	exp Exporter
}

// Passthrough returns a [traces.Handler] implementation that immediately
// exports each finished span synchronously instead of batching.
func Passthrough(exp Exporter) traces.Handler {
	return &passthrough{exp: exp}
}

func (p *passthrough) Handle(ctx context.Context, rec traces.Record) error {
	return p.exp.Export(ctx, []traces.Record{rec})
}
