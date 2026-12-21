package mockclock

//go:generate go tool -modfile=../../_tools/go.mod mockgen -package=mockclock -destination=mockclock.go -write_package_comment=false -source=clock.go
//go:generate go tool -modfile=../../_tools/go.mod mockgen -package=mockclock -destination=timer.go -write_package_comment=false go.pact.im/x/clock Timer
//go:generate go tool -modfile=../../_tools/go.mod mockgen -package=mockclock -destination=ticker.go -write_package_comment=false go.pact.im/x/clock Ticker
