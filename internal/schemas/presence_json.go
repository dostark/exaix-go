package schemas

import (
	"bytes"
	"encoding/json"
)

const jsonNullLiteral = "null"

// MarshalJSON encodes a set field as its value and an absent or null field as null.
// A struct field tagged with omitzero omits an absent field.
func (f Field[T]) MarshalJSON() ([]byte, error) {
	if f.State != StateSet {
		return []byte(jsonNullLiteral), nil
	}
	return json.Marshal(f.Value)
}

// UnmarshalJSON decodes JSON null as a null field and any other value as a set field.
func (f *Field[T]) UnmarshalJSON(data []byte) error {
	if string(bytes.TrimSpace(data)) == jsonNullLiteral {
		*f = Null[T]()
		return nil
	}
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*f = Set(value)
	return nil
}
