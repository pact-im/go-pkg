package jsonunion_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strings"

	"go.pact.im/x/jsonunion"
)

type transportType string

const (
	transportDiscard transportType = "discard"
	transportHTTP    transportType = "http"
)

type transport struct {
	Type    transportType
	Discard struct{}
	HTTP    struct {
		URL string `json:"url"`
	}
}

func (t *transport) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	*t = transport{}
	return jsonunion.ReadExternalTag(dec, func(tag jsontext.Token, dec *jsontext.Decoder) error {
		switch name := tag.String(); transportType(name) {
		case transportDiscard:
			t.Type = transportDiscard
			return json.UnmarshalDecode(dec, &t.Discard, json.RejectUnknownMembers(true))
		case transportHTTP:
			t.Type = transportHTTP
			return json.UnmarshalDecode(dec, &t.HTTP, json.RejectUnknownMembers(true))
		default:
			return fmt.Errorf("unknown transport %q", strings.Clone(name))
		}
	})
}

func (t *transport) MarshalJSONTo(enc *jsontext.Encoder) error {
	switch t.Type {
	case transportHTTP:
		return jsonunion.MarshalExternalTag(enc, string(transportHTTP), &t.HTTP)
	default:
		return jsonunion.MarshalExternalTag(enc, string(transportDiscard), &t.Discard)
	}
}

func ExampleReadExternalTag() {
	var tr transport
	if err := json.Unmarshal([]byte(`{"http":{"url":"https://example.com"}}`), &tr); err != nil {
		panic(err)
	}
	encoded, err := json.Marshal(&tr)
	if err != nil {
		panic(err)
	}
	fmt.Println(tr.Type, tr.HTTP.URL)
	fmt.Println(string(encoded))
	// Output:
	// http https://example.com
	// {"http":{"url":"https://example.com"}}
}
