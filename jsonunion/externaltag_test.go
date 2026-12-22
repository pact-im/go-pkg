package jsonunion_test

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"strings"
	"testing"

	"go.pact.im/x/jsonunion"
)

type samplePayload struct {
	Name string `json:"name"`
	Num  int    `json:"num"`
}

func TestReadExternalTag(t *testing.T) {
	t.Run("single variant", func(t *testing.T) {
		dec := jsontext.NewDecoder(strings.NewReader(`{"file":"path.txt"}`))
		var gotTag, gotVal string
		err := jsonunion.ReadExternalTag(dec, func(tag jsontext.Token, dec *jsontext.Decoder) error {
			gotTag = strings.Clone(tag.String())
			return json.UnmarshalDecode(dec, &gotVal)
		})
		if err != nil {
			t.Fatalf("ReadExternalTag() error = %v", err)
		}
		if gotTag != "file" || gotVal != "path.txt" {
			t.Fatalf("got (%q, %q), want (%q, %q)", gotTag, gotVal, "file", "path.txt")
		}
	})

	t.Run("null and empty object", func(t *testing.T) {
		for _, input := range []string{`null`, `{}`} {
			t.Run(input, func(t *testing.T) {
				dec := jsontext.NewDecoder(strings.NewReader(input))
				called := false
				err := jsonunion.ReadExternalTag(dec, func(_ jsontext.Token, _ *jsontext.Decoder) error {
					called = true
					return nil
				})
				if err != nil {
					t.Fatalf("ReadExternalTag(%s) error = %v", input, err)
				}
				if called {
					t.Fatalf("ReadExternalTag(%s) unexpectedly called callback", input)
				}
			})
		}
	})

	t.Run("unexpected token", func(t *testing.T) {
		for _, input := range []string{`"value"`, `123`, `true`, `[]`} {
			t.Run(input, func(t *testing.T) {
				dec := jsontext.NewDecoder(strings.NewReader(input))
				err := jsonunion.ReadExternalTag(dec, func(_ jsontext.Token, _ *jsontext.Decoder) error {
					t.Fatal("callback should not be called")
					return nil
				})
				if !errors.Is(err, jsonunion.ErrUnexpectedToken) {
					t.Fatalf("ReadExternalTag(%s) error = %v, want %v", input, err, jsonunion.ErrUnexpectedToken)
				}
			})
		}
	})

	t.Run("multiple tags", func(t *testing.T) {
		dec := jsontext.NewDecoder(strings.NewReader(`{"file":"path.txt","env":"PATH"}`))
		err := jsonunion.ReadExternalTag(dec, func(_ jsontext.Token, dec *jsontext.Decoder) error {
			var s string
			return json.UnmarshalDecode(dec, &s)
		})
		if !errors.Is(err, jsonunion.ErrMultipleTags) {
			t.Fatalf("ReadExternalTag() error = %v, want %v", err, jsonunion.ErrMultipleTags)
		}
	})

	t.Run("callback error propagated", func(t *testing.T) {
		wantErr := errors.New("unknown variant")
		dec := jsontext.NewDecoder(strings.NewReader(`{"unknown":{}}`))
		err := jsonunion.ReadExternalTag(dec, func(_ jsontext.Token, _ *jsontext.Decoder) error {
			return wantErr
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("ReadExternalTag() error = %v, want %v", err, wantErr)
		}
	})

	t.Run("malformed and truncated inputs", func(t *testing.T) {
		tests := []struct {
			name    string
			input   string
			wantEOF bool
		}{
			{name: "empty input", input: ``, wantEOF: true},
			{name: "truncated after open brace", input: `{`},
			{name: "truncated after key", input: `{"a":`},
			{name: "truncated after value", input: `{"a":1`},
			{name: "non-string key", input: `{123:1}`},
			{name: "trailing comma", input: `{"a":1,}`},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				dec := jsontext.NewDecoder(strings.NewReader(tc.input))
				err := jsonunion.ReadExternalTag(dec, func(_ jsontext.Token, dec *jsontext.Decoder) error {
					var v int
					return json.UnmarshalDecode(dec, &v)
				})
				if err == nil {
					t.Fatalf("ReadExternalTag(%q) = nil, want error", tc.input)
				}
				if errors.Is(err, jsonunion.ErrMultipleTags) {
					t.Fatalf("ReadExternalTag(%q) returned ErrMultipleTags for malformed JSON: %v", tc.input, err)
				}
				if tc.wantEOF && !errors.Is(err, io.EOF) {
					t.Fatalf("ReadExternalTag(%q) error = %v, want io.EOF", tc.input, err)
				}
			})
		}
	})
}

func TestWriteExternalTag(t *testing.T) {
	t.Run("writes tagged value", func(t *testing.T) {
		var buf bytes.Buffer
		enc := jsontext.NewEncoder(&buf)
		err := jsonunion.WriteExternalTag(enc, "custom", func(enc *jsontext.Encoder) error {
			if err := enc.WriteToken(jsontext.BeginObject); err != nil {
				return err
			}
			if err := enc.WriteToken(jsontext.String("ok")); err != nil {
				return err
			}
			if err := enc.WriteToken(jsontext.True); err != nil {
				return err
			}
			return enc.WriteToken(jsontext.EndObject)
		})
		if err != nil {
			t.Fatalf("WriteExternalTag() error = %v", err)
		}
		if got, want := strings.TrimSpace(buf.String()), `{"custom":{"ok":true}}`; got != want {
			t.Fatalf("encoded = %s, want %s", got, want)
		}
	})

	t.Run("callback error propagated", func(t *testing.T) {
		wantErr := errors.New("encode failure")
		var buf bytes.Buffer
		enc := jsontext.NewEncoder(&buf)
		err := jsonunion.WriteExternalTag(enc, "broken", func(_ *jsontext.Encoder) error {
			return wantErr
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("WriteExternalTag() error = %v, want %v", err, wantErr)
		}
	})

	t.Run("encoder error on invalid state", func(t *testing.T) {
		var buf bytes.Buffer
		enc := jsontext.NewEncoder(&buf)
		// Open an object and emit a key expecting a value; passing a failing writer
		// or invalid nesting exercises WriteToken error returns.
		if err := enc.WriteToken(jsontext.BeginObject); err != nil {
			t.Fatal(err)
		}
		// Missing key before object value triggers a syntactic error on BeginObject.
		err := jsonunion.WriteExternalTag(enc, "x", func(enc *jsontext.Encoder) error {
			return enc.WriteToken(jsontext.Null)
		})
		if err == nil {
			t.Fatal("WriteExternalTag() = nil, want syntactic error")
		}
	})
}

func TestMarshalExternalTag(t *testing.T) {
	t.Run("marshals struct pointer", func(t *testing.T) {
		var buf bytes.Buffer
		enc := jsontext.NewEncoder(&buf)
		p := samplePayload{Name: "hello", Num: 42}
		if err := jsonunion.MarshalExternalTag(enc, "sample", &p); err != nil {
			t.Fatalf("MarshalExternalTag() error = %v", err)
		}
		if got, want := strings.TrimSpace(buf.String()), `{"sample":{"name":"hello","num":42}}`; got != want {
			t.Fatalf("encoded = %s, want %s", got, want)
		}
	})

	t.Run("marshal error propagated", func(t *testing.T) {
		var buf bytes.Buffer
		enc := jsontext.NewEncoder(&buf)
		if err := jsonunion.MarshalExternalTag(enc, "bad", make(chan int)); err == nil {
			t.Fatal("MarshalExternalTag(chan) = nil, want error")
		}
	})

	t.Run("encoder error on invalid state", func(t *testing.T) {
		var buf bytes.Buffer
		enc := jsontext.NewEncoder(&buf)
		if err := enc.WriteToken(jsontext.BeginObject); err != nil {
			t.Fatal(err)
		}
		if err := jsonunion.MarshalExternalTag(enc, "x", &samplePayload{}); err == nil {
			t.Fatal("MarshalExternalTag() = nil, want syntactic error")
		}
	})
}
