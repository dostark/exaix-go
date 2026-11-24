package schemas

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// ValueKind identifies a normalized value representation across TOML, YAML, and JSON.
type ValueKind string

// ValueKind values are the closed set of normalized representations.
const (
	KindAbsent        ValueKind = "absent"
	KindNull          ValueKind = "null"
	KindString        ValueKind = "string"
	KindBool          ValueKind = "bool"
	KindInt           ValueKind = "int"
	KindFloat         ValueKind = "float"
	KindDatetime      ValueKind = "datetime"
	KindLocalDatetime ValueKind = "local_datetime"
	KindDate          ValueKind = "date"
	KindTime          ValueKind = "time"
	KindList          ValueKind = "list"
	KindMap           ValueKind = "map"
)

const (
	// Numeric widths.
	decimalBase = 10
)

// Value is a presence-aware normalized value produced by any schema front door.
type Value struct {
	Kind   ValueKind
	Number string
	Text   string
	Bool   bool
	Items  []Value
	Fields map[string]Value
}

// SelectPath walks nested map fields and returns KindAbsent when any key is missing.
func SelectPath(current Value, path []string) Value {
	for _, key := range path {
		next, ok := current.Fields[key]
		if !ok {
			return Value{Kind: KindAbsent}
		}
		current = next
	}
	return current
}

func normalizeBoundedValue(raw any, depth int, limits Limits) (Value, error) {
	if err := checkDepthLimit(depth, limits.MaxNestingDepth); err != nil {
		return Value{}, err
	}
	switch item := raw.(type) {
	case nil:
		return Value{Kind: KindNull}, nil
	case string:
		return Value{Kind: KindString, Text: item}, nil
	case bool:
		return Value{Kind: KindBool, Bool: item}, nil
	case map[string]any:
		return normalizeMap(item, depth, limits)
	case []any:
		return normalizeList(item, depth, limits)
	default:
		return normalizeScalar(item), nil
	}
}

func normalizeMap(raw map[string]any, depth int, limits Limits) (Value, error) {
	if len(raw) > limits.MaxCollectionEntries {
		return Value{}, collectionLimitError(objectCollection, limits.MaxCollectionEntries)
	}
	fields := make(map[string]Value, len(raw))
	for key, child := range raw {
		value, err := normalizeBoundedValue(child, depth+1, limits)
		if err != nil {
			return Value{}, err
		}
		fields[key] = value
	}
	return Value{Kind: KindMap, Fields: fields}, nil
}

func normalizeList(raw []any, depth int, limits Limits) (Value, error) {
	if len(raw) > limits.MaxCollectionEntries {
		return Value{}, collectionLimitError(listCollection, limits.MaxCollectionEntries)
	}
	items := make([]Value, len(raw))
	for index, child := range raw {
		value, err := normalizeBoundedValue(child, depth+1, limits)
		if err != nil {
			return Value{}, err
		}
		items[index] = value
	}
	return Value{Kind: KindList, Items: items}, nil
}

func normalizeScalar(raw any) Value {
	switch item := raw.(type) {
	case int:
		return Value{Kind: KindInt, Number: strconv.Itoa(item)}
	case int64:
		return Value{Kind: KindInt, Number: strconv.FormatInt(item, decimalBase)}
	case uint64:
		return Value{Kind: KindInt, Number: strconv.FormatUint(item, decimalBase)}
	case float64:
		return Value{Kind: KindFloat, Number: strconv.FormatFloat(item, 'g', -1, floatBits)}
	case time.Time:
		return Value{Kind: KindDatetime, Text: item.UTC().Format(time.RFC3339Nano)}
	case toml.LocalDateTime:
		return Value{Kind: KindLocalDatetime, Text: item.String()}
	case toml.LocalDate:
		return Value{Kind: KindDate, Text: item.String()}
	case toml.LocalTime:
		return Value{Kind: KindTime, Text: item.String()}
	default:
		return Value{Kind: KindString, Text: fmt.Sprint(item)}
	}
}

func isFloatToken(raw string) bool {
	return strings.ContainsAny(raw, ".eE")
}
