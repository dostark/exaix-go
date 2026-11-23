package schemas

// ApplyDefault returns fallback when field is absent and field.Value otherwise.
func ApplyDefault[T any](field Field[T], fallback T) T {
	if field.IsAbsent() {
		return fallback
	}
	return field.Value
}

// ApplyDefaultFunc invokes fallback when field is absent and returns field.Value otherwise.
func ApplyDefaultFunc[T any](field Field[T], fallback func() T) T {
	if field.IsAbsent() {
		return fallback()
	}
	return field.Value
}
