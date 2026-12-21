package tracecontext_test

import (
	"net/http"
	"testing"

	"go.pact.im/x/traces/tracecontext"
)

func BenchmarkTraceContext(b *testing.B) {
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	const ts = "rojo=00f067aa0ba902b7,congo=t61rcWkgMzE"

	b.Run("ParseParent", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = tracecontext.ParseParent(tp)
		}
	})

	ref, _ := tracecontext.ParseParent(tp)

	b.Run("FormatParent", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = tracecontext.FormatParent(ref)
		}
	})

	h := http.Header{}
	h.Set(tracecontext.ParentHeader, tp)
	h.Set(tracecontext.StateHeader, ts)

	b.Run("Extract", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = tracecontext.Extract(h, http.Header.Values)
		}
	})

	b.Run("ExtractMIME", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = tracecontext.ExtractMIME(h)
		}
	})

	emptyHeader := http.Header{}
	b.Run("ExtractMIME_Missing", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = tracecontext.ExtractMIME(emptyHeader)
		}
	})

	lower := map[string][]string{
		tracecontext.ParentHeader: {tp},
		tracecontext.StateHeader:  {ts},
	}

	b.Run("ExtractLower", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = tracecontext.ExtractLower(lower)
		}
	})

	extracted := tracecontext.ExtractMIME(h)
	out := http.Header{}

	setHeader := func(h http.Header, k, v string) http.Header {
		h.Set(k, v)
		return h
	}
	b.Run("Inject", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			out = tracecontext.Inject(extracted, out, setHeader)
		}
	})

	b.Run("InjectMIME", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			tracecontext.InjectMIME(extracted, out)
		}
	})

	b.Run("InjectMIME_NoState", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			tracecontext.InjectMIME(ref, out)
		}
	})

	outLower := map[string][]string{}

	b.Run("InjectLower", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			tracecontext.InjectLower(extracted, outLower)
		}
	})
}
