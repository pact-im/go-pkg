package jsonunion

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
)

var (
	// ErrUnexpectedToken is returned when an externally tagged JSON value
	// begins with a token other than an object or null.
	ErrUnexpectedToken = errors.New("jsonunion: unexpected token")

	// ErrMultipleTags is returned when an externally tagged JSON object
	// contains more than one member.
	ErrMultipleTags = errors.New("jsonunion: object must contain a single tag")
)

// ReadExternalTag decodes an externally tagged JSON union value of the form
// {"tag": value} from dec, invoking fn with the tag token and dec positioned
// at the associated value.
//
// JSON null and empty objects ({}) are consumed without calling fn.
// After fn returns nil, ReadExternalTag verifies and consumes the closing
// object delimiter, returning [ErrMultipleTags] if additional members follow.
//
// The token passed to fn is owned by dec and becomes invalid after the next
// read from dec; inspect it (for example via switch tag.String()) before
// decoding the payload.
func ReadExternalTag(dec *jsontext.Decoder, fn func(tag jsontext.Token, dec *jsontext.Decoder) error) error {
	switch got := dec.PeekKind(); got {
	case jsontext.KindBeginObject:
	case jsontext.KindNull:
		_, err := dec.ReadToken()
		return err
	case jsontext.KindInvalid:
		_, err := dec.ReadToken()
		return err
	default:
		return fmt.Errorf("%w: %s", ErrUnexpectedToken, got)
	}

	if _, err := dec.ReadToken(); err != nil {
		return err
	}
	if dec.PeekKind() == jsontext.KindEndObject {
		_, err := dec.ReadToken()
		return err
	}

	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if err := fn(tok, dec); err != nil {
		return err
	}

	switch dec.PeekKind() {
	case jsontext.KindEndObject:
		_, err = dec.ReadToken()
		return err
	case jsontext.KindString:
		return ErrMultipleTags
	default:
		_, err = dec.ReadToken()
		return err
	}
}

// WriteExternalTag encodes an externally tagged JSON union value of the form
// {"tag": value} to enc, invoking fn to write the payload value.
func WriteExternalTag(enc *jsontext.Encoder, tag string, fn func(enc *jsontext.Encoder) error) error {
	if err := enc.WriteToken(jsontext.BeginObject); err != nil {
		return err
	}
	if err := enc.WriteToken(jsontext.String(tag)); err != nil {
		return err
	}
	if err := fn(enc); err != nil {
		return err
	}
	return enc.WriteToken(jsontext.EndObject)
}

// MarshalExternalTag encodes an externally tagged JSON union value of the form
// {"tag": val} to enc using [json.MarshalEncode].
//
// Pass a pointer to val when marshaling structs to avoid interface boxing
// allocations.
func MarshalExternalTag(enc *jsontext.Encoder, tag string, val any, opts ...json.Options) error {
	if err := enc.WriteToken(jsontext.BeginObject); err != nil {
		return err
	}
	if err := enc.WriteToken(jsontext.String(tag)); err != nil {
		return err
	}
	if err := json.MarshalEncode(enc, val, opts...); err != nil {
		return err
	}
	return enc.WriteToken(jsontext.EndObject)
}
