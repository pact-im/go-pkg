package tracecontext_test

import (
	"fmt"
	"net/http"

	"go.pact.im/x/traces/tracecontext"
)

func ExampleExtractMIME() {
	in := http.Header{}
	in.Set(tracecontext.ParentHeader, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	in.Set(tracecontext.StateHeader, "rojo=00f067aa0ba902b7")

	ref := tracecontext.ExtractMIME(in)

	out := http.Header{}
	tracecontext.InjectMIME(ref, out)
	fmt.Println(out.Get(tracecontext.ParentHeader))
	fmt.Println(out.Get(tracecontext.StateHeader))
	// Output:
	// 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01
	// rojo=00f067aa0ba902b7
}

func ExampleExtractLower() {
	in := map[string][]string{
		tracecontext.ParentHeader: {"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
		tracecontext.StateHeader:  {"rojo=00f067aa0ba902b7"},
	}
	ref := tracecontext.ExtractLower(in)

	out := map[string][]string{}
	tracecontext.InjectLower(ref, out)
	fmt.Println(out[tracecontext.ParentHeader][0])
	// Output: 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01
}

func ExampleExtract() {
	type pair struct{ k, v string }
	headers := []pair{
		{tracecontext.ParentHeader, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
	}
	ref := tracecontext.Extract(headers, func(hs []pair, k string) []string {
		var out []string
		for _, p := range hs {
			if p.k == k {
				out = append(out, p.v)
			}
		}
		return out
	})
	out := tracecontext.Inject(ref, []pair(nil), func(hs []pair, k, v string) []pair {
		return append(hs, pair{k, v})
	})
	fmt.Println(out[0].k, out[0].v)
	// Output: traceparent 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01
}
