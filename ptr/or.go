// Package ptr provides helpers for reading optional pointers.
package ptr

// Or returns the pointed-to value, or fallback if v is nil.
func Or[T any](v *T, fallback T) T {
	if v != nil {
		return *v
	}

	return fallback
}
