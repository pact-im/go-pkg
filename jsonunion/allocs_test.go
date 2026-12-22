//go:build !race

package jsonunion_test

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"go.pact.im/x/jsonunion"
)

func TestZeroAllocs(t *testing.T) {
	numInput := `{"apiCompatibility":{"num":42}}`
	var r strings.Reader
	dec := jsontext.NewDecoder(&r)
	var dst samplePayload

	readAllocs := testing.AllocsPerRun(100, func() {
		r.Reset(numInput)
		dec.Reset(&r)
		err := jsonunion.ReadExternalTag(dec, func(tag jsontext.Token, dec *jsontext.Decoder) error {
			switch tag.String() {
			case "apiCompatibility":
				return json.UnmarshalDecode(dec, &dst)
			default:
				return errors.New("unknown tag")
			}
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	if readAllocs != 0 {
		t.Fatalf("ReadExternalTag allocs = %v, want 0", readAllocs)
	}

	var buf bytes.Buffer
	enc := jsontext.NewEncoder(&buf)
	src := samplePayload{Name: "hello", Num: 42}

	writeAllocs := testing.AllocsPerRun(100, func() {
		buf.Reset()
		enc.Reset(&buf)
		err := jsonunion.WriteExternalTag(enc, "apiCompatibility", func(enc *jsontext.Encoder) error {
			return json.MarshalEncode(enc, &src)
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	if writeAllocs != 0 {
		t.Fatalf("WriteExternalTag allocs = %v, want 0", writeAllocs)
	}

	marshalAllocs := testing.AllocsPerRun(100, func() {
		buf.Reset()
		enc.Reset(&buf)
		if err := jsonunion.MarshalExternalTag(enc, "apiCompatibility", &src); err != nil {
			t.Fatal(err)
		}
	})
	if marshalAllocs != 0 {
		t.Fatalf("MarshalExternalTag allocs = %v, want 0", marshalAllocs)
	}
}
