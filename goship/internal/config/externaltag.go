// TODO: Move externally tagged JSON union helpers to a separate
// go.pact.im/x/jsonunion module.

package config

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"go.pact.im/x/option"
)

// readExternalTag consumes the beginning of an externally tagged JSON union.
//
// For null and empty-object values, readExternalTag consumes the entire value
// and returns an empty option. For a non-empty object, it consumes the object
// start and returns the provider name token. The decoder is left positioned
// at the provider value, which the caller must decode before calling
// [readExternalTagEnd].
func readExternalTag(dec *jsontext.Decoder) (option.Of[jsontext.Token], error) {
	switch got := dec.PeekKind(); got {
	case jsontext.KindBeginObject:
	case jsontext.KindNull:
		if _, err := dec.ReadToken(); err != nil {
			return option.Nil[jsontext.Token](), err
		}
		return option.Nil[jsontext.Token](), nil
	default:
		return option.Nil[jsontext.Token](), fmt.Errorf("unexpected token %s", got)
	}

	if _, err := dec.ReadToken(); err != nil {
		return option.Nil[jsontext.Token](), err
	}
	if dec.PeekKind() == jsontext.KindEndObject {
		if _, err := dec.ReadToken(); err != nil {
			return option.Nil[jsontext.Token](), err
		}
		return option.Nil[jsontext.Token](), nil
	}

	tok, err := dec.ReadToken()
	if err != nil {
		return option.Nil[jsontext.Token](), err
	}
	if got := tok.Kind(); got != jsontext.KindString {
		return option.Nil[jsontext.Token](), fmt.Errorf("tag must be a string, got %s", got)
	}
	return option.Value(tok), nil
}

// readExternalTagEnd consumes the end of an externally tagged JSON union.
//
// The decoder must be positioned after the provider value. readExternalTagEnd
// rejects objects with more than one provider.
func readExternalTagEnd(dec *jsontext.Decoder) error {
	if got := dec.PeekKind(); got != jsontext.KindEndObject {
		return errors.New("must contain exactly one tag")
	}
	_, err := dec.ReadToken()
	return err
}
