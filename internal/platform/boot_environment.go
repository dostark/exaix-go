package platform

import "os"

// BootEnvironment is an immutable copy of the allowlisted startup environment.
type BootEnvironment struct {
	values map[string]string
}

// SnapshotBootEnvironment copies the named variables that are set. It captures no other variable.
func SnapshotBootEnvironment(allowed ...string) BootEnvironment {
	values := make(map[string]string, len(allowed))
	for _, key := range allowed {
		if value, found := os.LookupEnv(key); found {
			values[key] = value
		}
	}
	return BootEnvironment{values: values}
}

// Lookup returns the captured value. An empty value is distinct from an absent one.
func (e BootEnvironment) Lookup(key string) (string, bool) {
	value, found := e.values[key]
	return value, found
}
