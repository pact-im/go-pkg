// Package jsonunion provides streaming helpers for encoding and decoding
// tagged JSON union values with [encoding/json/v2] and [encoding/json/jsontext].
//
// # Externally Tagged Unions
//
// An externally tagged union represents a single variant as a one-member JSON
// object whose key is the variant tag and whose value is the variant payload:
//
//	{"otlp": {"endpoint": "https://otel.example.com"}}
//	{"none": {}}
//
// [ReadExternalTag] and [WriteExternalTag] operate directly on
// [jsontext.Decoder] and [jsontext.Encoder] without allocating closures or
// tag strings when the caller switches on tok.String() before advancing dec.
// [MarshalExternalTag] provides a convenience helper for payloads encoded via
// [encoding/json/v2.MarshalEncode].
package jsonunion
