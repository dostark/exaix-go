package schemas

// RefineFunc validates a decoded value and returns any issues found.
type RefineFunc[T any] func(value T, path Path) []Issue

// ApplyRefines runs each refinement check in order and collects all issues.
func ApplyRefines[T any](value T, path Path, checks ...RefineFunc[T]) []Issue {
	issues := make([]Issue, 0, len(checks))
	for _, check := range checks {
		issues = append(issues, check(value, path)...)
	}
	return issues
}
