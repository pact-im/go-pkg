module example.com/app

go 1.27.0

require (
	example.com/dep v1.0.0
	example.com/local v0.0.0
	example.com/remote v1.0.0
	example.com/indirect v0.2.0 // indirect
)

replace (
	example.com/local => ../local
	example.com/remote => example.com/fork v1.0.0
)
