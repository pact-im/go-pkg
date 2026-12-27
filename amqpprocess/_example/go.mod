module go.pact.im/x/amqpprocess/_example

go 1.27.0

require (
	github.com/rabbitmq/amqp091-go v1.16.0
	go.pact.im/x/amqpprocess v0.0.0
	go.pact.im/x/flaky v0.0.33
	go.pact.im/x/httpprocess v0.0.33
	go.pact.im/x/process v0.0.33
)

require (
	go.pact.im/x/clock v0.0.33 // indirect
	go.pact.im/x/httptrack v0.0.33 // indirect
)

replace go.pact.im/x/amqpprocess => ..
