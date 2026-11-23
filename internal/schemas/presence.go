package schemas

// PresenceState distinguishes omitted, null, and explicitly supplied fields.
type PresenceState uint8

// PresenceState values cover absent, null, and set fields.
const (
	StateAbsent PresenceState = iota
	StateNull
	StateSet
)

// Field wraps a typed value with explicit presence metadata.
type Field[T any] struct {
	State PresenceState
	Value T
}

// Absent returns a Field representing an omitted input key.
func Absent[T any]() Field[T] {
	return Field[T]{State: StateAbsent}
}

// Null returns a Field representing an explicit null value.
func Null[T any]() Field[T] {
	return Field[T]{State: StateNull}
}

// Set returns a Field carrying an explicitly provided value.
func Set[T any](value T) Field[T] {
	return Field[T]{State: StateSet, Value: value}
}

// IsAbsent reports whether the field was omitted.
func (f Field[T]) IsAbsent() bool { return f.State == StateAbsent }

// IsNull reports whether the field was explicitly null.
func (f Field[T]) IsNull() bool { return f.State == StateNull }

// IsSet reports whether the field holds an explicit non-null value.
func (f Field[T]) IsSet() bool { return f.State == StateSet }
