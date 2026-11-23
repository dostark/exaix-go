package schemas

// ApplyDefault returns fallback when field is absent and field.Value otherwise.
func ApplyDefault[T any](field Field[T], fallback T) T {
	if field.IsAbsent() {
		return fallback
	}
	return field.Value
}
