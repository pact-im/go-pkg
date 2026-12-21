package httprange

//go:generate go tool -modfile=../_tools/go.mod mockgen -package=httprange -destination=mockranger_test.go -write_package_comment=false go.pact.im/x/httprange Ranger
