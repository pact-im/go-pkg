package grpctraces

import (
	"strconv"

	"google.golang.org/grpc/codes"

	"go.pact.im/x/traces/internal/semconv"
)

// isServerError follows OpenTelemetry RPC semantic conventions: servers only
// mark server-side faults as span errors.
func isServerError(code codes.Code) bool {
	switch code {
	case codes.Unknown,
		codes.DeadlineExceeded,
		codes.Unimplemented,
		codes.Internal,
		codes.Unavailable,
		codes.DataLoss:
		return true
	default:
		return false
	}
}

var grpcStatusCodeNames = [...]string{
	codes.OK:                 semconv.RPCStatusOK,
	codes.Canceled:           semconv.RPCStatusCancelled,
	codes.Unknown:            semconv.RPCStatusUnknown,
	codes.InvalidArgument:    semconv.RPCStatusInvalidArgument,
	codes.DeadlineExceeded:   semconv.RPCStatusDeadlineExceeded,
	codes.NotFound:           semconv.RPCStatusNotFound,
	codes.AlreadyExists:      semconv.RPCStatusAlreadyExists,
	codes.PermissionDenied:   semconv.RPCStatusPermissionDenied,
	codes.ResourceExhausted:  semconv.RPCStatusResourceExhausted,
	codes.FailedPrecondition: semconv.RPCStatusFailedPrecondition,
	codes.Aborted:            semconv.RPCStatusAborted,
	codes.OutOfRange:         semconv.RPCStatusOutOfRange,
	codes.Unimplemented:      semconv.RPCStatusUnimplemented,
	codes.Internal:           semconv.RPCStatusInternal,
	codes.Unavailable:        semconv.RPCStatusUnavailable,
	codes.DataLoss:           semconv.RPCStatusDataLoss,
	codes.Unauthenticated:    semconv.RPCStatusUnauthenticated,
}

func grpcStatusCodeName(c codes.Code) string {
	if c < codes.Code(len(grpcStatusCodeNames)) {
		return grpcStatusCodeNames[c]
	}
	return strconv.FormatUint(uint64(c), 10)
}
