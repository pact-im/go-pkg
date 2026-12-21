package tracecontext_test

import (
	"net/http"
	"testing"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/tracecontext"
)

func TestParseAndFormatParent(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		wantSampled bool
		wantFormat  string
		wantErr     bool
	}{
		{
			name:        "valid sampled",
			input:       "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			wantSampled: true,
			wantFormat:  "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		},
		{
			name:        "valid unsampled",
			input:       "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00",
			wantSampled: false,
			wantFormat:  "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00",
		},
		{
			name:        "valid unsampled with non-sampled flag bits set",
			input:       "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-02",
			wantSampled: false,
			wantFormat:  "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00",
		},
		{
			name:        "future version 01 exact length",
			input:       "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			wantSampled: true,
			wantFormat:  "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		},
		{
			name:        "future version with trailing fields",
			input:       "cc-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-ff-what",
			wantSampled: true,
			wantFormat:  "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		},
		{
			name:    "empty",
			input:   "",
			wantErr: true,
		},
		{
			name:    "v00 trailing dash",
			input:   "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-",
			wantErr: true,
		},
		{
			name:    "future version trailing bare dash",
			input:   "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-",
			wantErr: true,
		},
		{
			name:    "v00 trailing field",
			input:   "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-foo",
			wantErr: true,
		},
		{
			name:    "version ff",
			input:   "ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			wantErr: true,
		},
		{
			name:    "zero trace-id",
			input:   "00-00000000000000000000000000000000-00f067aa0ba902b7-01",
			wantErr: true,
		},
		{
			name:    "zero parent-id",
			input:   "00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01",
			wantErr: true,
		},
		{
			name:    "uppercase trace-id",
			input:   "00-4BF92F3577B34DA6A3CE929D0E0E4736-00f067aa0ba902b7-01",
			wantErr: true,
		},
		{
			name:    "uppercase parent-id",
			input:   "00-4bf92f3577b34da6a3ce929d0e0e4736-00F067AA0BA902B7-01",
			wantErr: true,
		},
		{
			name:    "non-hex flags",
			input:   "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-0g",
			wantErr: true,
		},
		{
			name:    "short trace-id",
			input:   "00-4bf92f3577b34da6a3ce929d0e0e473-00f067aa0ba902b7-01",
			wantErr: true,
		},
		{
			name:    "short parent-id",
			input:   "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b-01",
			wantErr: true,
		},
		{
			name:    "future version without dash",
			input:   "cc-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01.what",
			wantErr: true,
		},
		{
			name:    "wrong delimiter",
			input:   "00_4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			wantErr: true,
		},
		{
			name:    "version too short",
			input:   "0-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			wantErr: true,
		},
		{
			name:    "version too long",
			input:   "000-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			wantErr: true,
		},
		{
			name:    "version illegal character",
			input:   "0g-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			wantErr: true,
		},
		{
			name:    "trace-id too long",
			input:   "00-4bf92f3577b34da6a3ce929d0e0e47360-00f067aa0ba902b7-01",
			wantErr: true,
		},
		{
			name:    "parent-id too long",
			input:   "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b70-01",
			wantErr: true,
		},
		{
			name:    "flags too short",
			input:   "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-1",
			wantErr: true,
		},
		{
			name:    "flags too long",
			input:   "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-010",
			wantErr: true,
		},
		{
			name:    "leading space",
			input:   " 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ref, err := tracecontext.ParseParent(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", ref)
				}
				if ref != (traces.SpanRef{}) {
					t.Fatalf("on error expected zero SpanRef, got %+v", ref)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !ref.IsValid() || ref.Sampled != tt.wantSampled || !ref.Remote {
				t.Fatalf("ref = %+v, want Sampled=%v Remote=true", ref, tt.wantSampled)
			}
			if got := tracecontext.FormatParent(ref); got != tt.wantFormat {
				t.Fatalf("FormatParent = %q, want %q", got, tt.wantFormat)
			}
		})
	}
}

func TestExtractAndInject(t *testing.T) {
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

	tests := []struct {
		name      string
		parents   []string
		states    []string
		wantValid bool
		wantState string
	}{
		{
			name:      "missing",
			wantValid: false,
		},
		{
			name:      "tracestate without traceparent ignored",
			states:    []string{"rojo=1"},
			wantValid: false,
		},
		{
			name:      "traceparent with leading and trailing OWS",
			parents:   []string{"\t " + tp + " \t"},
			wantValid: true,
		},
		{
			name:      "multiple tracestate headers with duplicate keys discarded",
			parents:   []string{tp},
			states:    []string{"rojo=1", "rojo=2"},
			wantValid: true,
			wantState: "",
		},
		{
			name:      "empty tracestate header ignored",
			parents:   []string{tp},
			states:    []string{""},
			wantValid: true,
			wantState: "",
		},
		{
			name:      "single valid without tracestate",
			parents:   []string{tp},
			wantValid: true,
		},
		{
			name:      "single valid with single tracestate",
			parents:   []string{tp},
			states:    []string{"rojo=00f067aa0ba902b7,congo=t61rcWkgMzE"},
			wantValid: true,
			wantState: "rojo=00f067aa0ba902b7,congo=t61rcWkgMzE",
		},
		{
			name:      "single valid with multiple tracestate headers joined",
			parents:   []string{tp},
			states:    []string{"rojo=1", "congo=2"},
			wantValid: true,
			wantState: "rojo=1,congo=2",
		},
		{
			name:      "invalid tracestate does not invalidate traceparent",
			parents:   []string{tp},
			states:    []string{"INVALID=1"},
			wantValid: true,
			wantState: "",
		},
		{
			name:      "single invalid traceparent",
			parents:   []string{"bad"},
			wantValid: false,
		},
		{
			name:      "duplicate traceparent headers ignored",
			parents:   []string{tp, tp},
			wantValid: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := http.Header{}
			for _, v := range tt.parents {
				h.Add("Traceparent", v)
			}
			for _, v := range tt.states {
				h.Add("Tracestate", v)
			}
			ref := tracecontext.Extract(h, http.Header.Values)
			if ref.IsValid() != tt.wantValid {
				t.Fatalf("IsValid = %v, want %v", ref.IsValid(), tt.wantValid)
			}
			if tt.wantValid && !ref.Remote {
				t.Fatal("expected Remote=true")
			}
			if ref.TraceState.String() != tt.wantState {
				t.Fatalf("TraceState = %q, want %q", ref.TraceState.String(), tt.wantState)
			}

			out := tracecontext.Inject(ref, http.Header{}, func(h http.Header, k, v string) http.Header {
				h.Set(k, v)
				return h
			})
			if tt.wantValid && out.Get(tracecontext.ParentHeader) != tp {
				t.Fatalf("injected traceparent = %q, want %q", out.Get(tracecontext.ParentHeader), tp)
			}
			if !tt.wantValid && out.Get(tracecontext.ParentHeader) != "" {
				t.Fatalf("expected empty traceparent, got %q", out.Get(tracecontext.ParentHeader))
			}
			if got := out.Get(tracecontext.StateHeader); got != tt.wantState {
				t.Fatalf("injected tracestate = %q, want %q", got, tt.wantState)
			}

			// Verify ExtractMIME / InjectMIME match Extract / Inject on http.Header.
			mimeRef := tracecontext.ExtractMIME(h)
			if mimeRef != ref {
				t.Fatalf("ExtractMIME = %+v, want %+v", mimeRef, ref)
			}
			outMIME := http.Header{}
			tracecontext.InjectMIME(mimeRef, outMIME)
			if got := outMIME.Get(tracecontext.ParentHeader); (tt.wantValid && got != tp) || (!tt.wantValid && got != "") {
				t.Fatalf("InjectMIME traceparent = %q", got)
			}
			if got := outMIME.Get(tracecontext.StateHeader); got != tt.wantState {
				t.Fatalf("InjectMIME tracestate = %q, want %q", got, tt.wantState)
			}

			// Verify ExtractLower / InjectLower on lowercase map[string][]string.
			lower := map[string][]string{}
			if len(tt.parents) > 0 {
				lower[tracecontext.ParentHeader] = tt.parents
			}
			if len(tt.states) > 0 {
				lower[tracecontext.StateHeader] = tt.states
			}
			lowerRef := tracecontext.ExtractLower(lower)
			if lowerRef != ref {
				t.Fatalf("ExtractLower = %+v, want %+v", lowerRef, ref)
			}
			outLower := map[string][]string{}
			tracecontext.InjectLower(lowerRef, outLower)
			if tt.wantValid {
				if got := outLower[tracecontext.ParentHeader]; len(got) != 1 || got[0] != tp {
					t.Fatalf("InjectLower traceparent = %v, want [%q]", got, tp)
				}
			} else if len(outLower) != 0 {
				t.Fatalf("InjectLower wrote to map for invalid ref: %v", outLower)
			}
			if tt.wantState != "" {
				if got := outLower[tracecontext.StateHeader]; len(got) != 1 || got[0] != tt.wantState {
					t.Fatalf("InjectLower tracestate = %v, want [%q]", got, tt.wantState)
				}
			} else if _, ok := outLower[tracecontext.StateHeader]; ok {
				t.Fatalf("InjectLower unexpectedly wrote tracestate: %v", outLower[tracecontext.StateHeader])
			}
		})
	}

	t.Run("InjectMIME and InjectLower clear stale tracestate when TraceState is empty", func(t *testing.T) {
		ref, err := tracecontext.ParseParent(tp)
		if err != nil {
			t.Fatal(err)
		}
		h := http.Header{
			"Traceparent": {"00-11111111111111111111111111111111-1111111111111111-01"},
			"Tracestate":  {"stale=1"},
		}
		tracecontext.InjectMIME(ref, h)
		if got := h.Get(tracecontext.StateHeader); got != "" {
			t.Fatalf("InjectMIME left stale tracestate: %q", got)
		}
		lower := map[string][]string{
			tracecontext.ParentHeader: {"00-11111111111111111111111111111111-1111111111111111-01"},
			tracecontext.StateHeader:  {"stale=1"},
		}
		tracecontext.InjectLower(ref, lower)
		if _, ok := lower[tracecontext.StateHeader]; ok {
			t.Fatalf("InjectLower left stale tracestate: %v", lower[tracecontext.StateHeader])
		}
	})
}

func FuzzParseParent(f *testing.F) {
	seeds := []string{
		"",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00",
		"cc-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-ff-extra",
		"ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		ref, err := tracecontext.ParseParent(input)
		if err != nil {
			return
		}
		if !ref.IsValid() || !ref.Remote {
			t.Fatalf("valid ParseParent must set IsValid and Remote: %+v", ref)
		}
		formatted := tracecontext.FormatParent(ref)
		ref2, err := tracecontext.ParseParent(formatted)
		if err != nil {
			t.Fatalf("re-parse of formatted %q failed: %v", formatted, err)
		}
		if ref2 != ref {
			t.Fatalf("round-trip mismatch: %+v != %+v", ref2, ref)
		}
	})
}

func FuzzExtractInject(f *testing.F) {
	f.Add("00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "rojo=1", "congo=2")
	f.Add(" \t00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00 ", "", "")
	f.Add("bad", "rojo=1", "")
	f.Fuzz(func(t *testing.T, tp, ts1, ts2 string) {
		h := http.Header{}
		if tp != "" {
			h.Add(tracecontext.ParentHeader, tp)
		}
		if ts1 != "" {
			h.Add(tracecontext.StateHeader, ts1)
		}
		if ts2 != "" {
			h.Add(tracecontext.StateHeader, ts2)
		}
		ref := tracecontext.ExtractMIME(h)
		if !ref.IsValid() {
			return
		}
		outMIME := http.Header{}
		tracecontext.InjectMIME(ref, outMIME)
		if got := tracecontext.ExtractMIME(outMIME); got != ref {
			t.Fatalf("MIME round-trip mismatch: %+v != %+v", got, ref)
		}
		outLower := map[string][]string{}
		tracecontext.InjectLower(ref, outLower)
		if got := tracecontext.ExtractLower(outLower); got != ref {
			t.Fatalf("Lower round-trip mismatch: %+v != %+v", got, ref)
		}
	})
}
