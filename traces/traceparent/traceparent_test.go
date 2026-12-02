package traceparent_test

import (
	"net/http"
	"testing"

	"go.pact.im/x/traces/traceparent"
)

func TestParseAndFormat(t *testing.T) {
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
			name:    "leading space",
			input:   " 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ref, err := traceparent.Parse(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", ref)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !ref.IsValid() || ref.Sampled != tt.wantSampled {
				t.Fatalf("ref = %+v, want Sampled=%v", ref, tt.wantSampled)
			}
			if got := traceparent.Format(ref); got != tt.wantFormat {
				t.Fatalf("Format = %q, want %q", got, tt.wantFormat)
			}
		})
	}
}

func TestExtractAndInject(t *testing.T) {
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

	tests := []struct {
		name      string
		headers   []string
		wantValid bool
	}{
		{
			name:      "missing",
			headers:   nil,
			wantValid: false,
		},
		{
			name:      "single valid",
			headers:   []string{tp},
			wantValid: true,
		},
		{
			name:      "single invalid",
			headers:   []string{"bad"},
			wantValid: false,
		},
		{
			name:      "duplicate headers ignored",
			headers:   []string{tp, tp},
			wantValid: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := http.Header{}
			for _, v := range tt.headers {
				h.Add("Traceparent", v)
			}
			ref := traceparent.Extract(h.Values)
			if ref.IsValid() != tt.wantValid {
				t.Fatalf("IsValid = %v, want %v", ref.IsValid(), tt.wantValid)
			}
			out := http.Header{}
			traceparent.Inject(ref, out.Set)
			if tt.wantValid && out.Get("traceparent") != tp {
				t.Fatalf("injected = %q, want %q", out.Get("traceparent"), tp)
			}
			if !tt.wantValid && out.Get("traceparent") != "" {
				t.Fatalf("expected empty header, got %q", out.Get("traceparent"))
			}
		})
	}
}
