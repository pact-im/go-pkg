package flaky

import (
	"context"
	"time"

	"go.pact.im/x/clock"
)

// withinDeadline returns whether the duration d is within context's deadline
// according to c.
func withinDeadline(ctx context.Context, c *clock.Clock, d time.Duration) bool {
	deadline, ok := ctx.Deadline()
	if !ok {
		return true
	}
	return d < c.Until(deadline)
}
