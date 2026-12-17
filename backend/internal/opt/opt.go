// Package opt has the request value that tells "not sent" from "sent as null": a PATCH changes only the keys sent, and
// null empties one.
package opt

import (
	"encoding/json"
	"errors"
	"reflect"

	"github.com/danielgtaylor/huma/v2"
)

// Of is a value of a request body. The zero Of: the key was not sent. It is for input only.
type Of[T any] struct {
	Set   bool // the key was sent
	Null  bool // ... as null; Value is T's zero value then
	Value T
}

// errValue doesn't say what was sent, as json's own error would: it ends up in the answer.
var errValue = errors.New("not a value of the expected type")

// UnmarshalJSON implements json.Unmarshaler; it is called only for a key that was sent.
func (o *Of[T]) UnmarshalJSON(raw []byte) error {
	*o = Of[T]{Set: true, Null: string(raw) == "null"}
	if o.Null {
		return nil
	}
	if err := json.Unmarshal(raw, &o.Value); err != nil {
		*o = Of[T]{}
		return errValue
	}
	return nil
}

// Schema is T's; a field that may be null is tagged `nullable:"true"`. Huma lets null through for any key that may be
// left out, so a type with a field that may not be null refuses it itself.
func (Of[T]) Schema(r huma.Registry) *huma.Schema {
	return r.Schema(reflect.TypeFor[T](), true, "")
}
