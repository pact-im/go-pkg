// Command httpsnoopgen generates the 511 optional-interface wrapper types and
// combo dispatch switch for go.pact.im/x/httpsnoop.
//
// Usage:
//
//	httpsnoopgen [-package name] [-out path]
//
// Flags:
//
//   - -package: target Go package name (default "httpsnoop")
//   - -out: output Go file path (default "wrap.go")
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	pkg := flag.String("package", "httpsnoop", "target Go package name")
	out := flag.String("out", "wrap.go", "output Go file path")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintf(os.Stderr, "httpsnoopgen: unexpected positional arguments: %v\n", flag.Args())
		flag.Usage()
		os.Exit(1)
	}

	if err := run(*pkg, *out); err != nil {
		fmt.Fprintf(os.Stderr, "httpsnoopgen: %v\n", err)
		os.Exit(1)
	}
}

func run(pkg, outPath string) error {
	src, err := generate(pkg)
	if err != nil {
		return err
	}
	return os.WriteFile(outPath, src, 0o644)
}
