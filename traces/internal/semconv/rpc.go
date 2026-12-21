package semconv

// RPC OpenTelemetry semantic convention attribute keys.
const (
	AttrRPCSystemName         = "rpc.system.name"
	AttrRPCMethod             = "rpc.method"
	AttrRPCResponseStatusCode = "rpc.response.status_code"
)

// RPC OpenTelemetry semantic convention values.
const (
	RPCSystemGRPC = "grpc"

	RPCStatusOK                 = "OK"
	RPCStatusCancelled          = "CANCELLED" //nolint:misspell // canonical gRPC status name
	RPCStatusUnknown            = "UNKNOWN"
	RPCStatusInvalidArgument    = "INVALID_ARGUMENT"
	RPCStatusDeadlineExceeded   = "DEADLINE_EXCEEDED"
	RPCStatusNotFound           = "NOT_FOUND"
	RPCStatusAlreadyExists      = "ALREADY_EXISTS"
	RPCStatusPermissionDenied   = "PERMISSION_DENIED"
	RPCStatusResourceExhausted  = "RESOURCE_EXHAUSTED"
	RPCStatusFailedPrecondition = "FAILED_PRECONDITION"
	RPCStatusAborted            = "ABORTED"
	RPCStatusOutOfRange         = "OUT_OF_RANGE"
	RPCStatusUnimplemented      = "UNIMPLEMENTED"
	RPCStatusInternal           = "INTERNAL"
	RPCStatusUnavailable        = "UNAVAILABLE"
	RPCStatusDataLoss           = "DATA_LOSS"
	RPCStatusUnauthenticated    = "UNAUTHENTICATED"
)
