package schemas

import (
	"bytes"
	"encoding/json"
	"sort"
)

type encodeField struct {
	key     string
	value   any
	present bool
}

func fieldValue(key string, value any) encodeField {
	return encodeField{key: key, value: value, present: true}
}

func fieldOf[T any](key string, field Field[T]) encodeField {
	if field.State != StateSet {
		return encodeField{key: key}
	}
	return encodeField{key: key, value: field.Value, present: true}
}

func encodeOrdered(fields []encodeField) ([]byte, error) {
	var buffer bytes.Buffer
	buffer.WriteByte('{')
	first := true
	for _, field := range fields {
		if !field.present {
			continue
		}
		if !first {
			buffer.WriteByte(',')
		}
		first = false
		key, err := json.Marshal(field.key)
		if err != nil {
			return nil, err
		}
		buffer.Write(key)
		buffer.WriteByte(':')
		value, err := json.Marshal(field.value)
		if err != nil {
			return nil, err
		}
		buffer.Write(value)
	}
	buffer.WriteByte('}')
	return buffer.Bytes(), nil
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func stringIDs[T ~string](values []T) []string {
	out := make([]string, len(values))
	for index, value := range values {
		out[index] = string(value)
	}
	return out
}

func encodeValidated(fields []encodeField, validate func([]byte) error) ([]byte, error) {
	raw, err := encodeOrdered(fields)
	if err != nil {
		return nil, err
	}
	if err := validate(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func valueToJSON(value Value) any {
	switch value.Kind {
	case KindNull:
		return nil
	case KindBool:
		return value.Bool
	case KindInt, KindFloat:
		return json.RawMessage(value.Number)
	case KindString, KindDatetime, KindLocalDatetime, KindDate, KindTime:
		return value.Text
	case KindList:
		items := make([]any, len(value.Items))
		for index, item := range value.Items {
			items[index] = valueToJSON(item)
		}
		return items
	case KindMap:
		fields := make(map[string]any, len(value.Fields))
		for key, field := range value.Fields {
			fields[key] = valueToJSON(field)
		}
		return fields
	default:
		return nil
	}
}

func sortStrings(values []string) {
	sort.Strings(values)
}
