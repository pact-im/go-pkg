module go.pact.im/x/traces/_example

go 1.27.0

require (
	github.com/jackc/pgx/v5 v5.12.0
	go.pact.im/x/clock v0.0.24
	go.pact.im/x/flaky v0.0.24
	go.pact.im/x/grpcprocess v0.0.24
	go.pact.im/x/httpclient v0.0.24
	go.pact.im/x/httpprocess v0.0.24
	go.pact.im/x/logs v0.0.24
	go.pact.im/x/pgxprocess v0.0.24
	go.pact.im/x/pgxslog v0.0.24
	go.pact.im/x/process v0.0.24
	go.pact.im/x/traces v0.0.0-00010101000000-000000000000
	google.golang.org/grpc v1.85.0
	google.golang.org/grpc/examples v0.0.0-20261202132333-7c42533bea77
)

require (
	github.com/felixge/httpsnoop v1.1.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	go.opentelemetry.io/proto/otlp v1.11.1 // indirect
	go.pact.im/x/httptrack v0.0.24 // indirect
	go.pact.im/x/task v0.0.24 // indirect
	golang.org/x/net v0.63.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261123191846-1e707ab9fbc2 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
)

replace go.pact.im/x/traces => ../
