package l0

// MaxFixIterations is the fixed number of repair iterations allowed per run (OD-268-1).
const MaxFixIterations = 3

// FixIterationAllowed reports whether a run with completed fix iterations may start another one.
func FixIterationAllowed(completed int) bool {
	return completed >= 0 && completed < MaxFixIterations
}
