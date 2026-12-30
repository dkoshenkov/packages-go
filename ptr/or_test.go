package ptr

import "testing"

func TestOr(t *testing.T) {
	if got := Or(nil, 42); got != 42 {
		t.Fatalf("Or(nil, 42) = %d, want 42", got)
	}

	if got := Or(new(0), 42); got != 0 {
		t.Fatalf("Or(&zero, 42) = %d, want 0", got)
	}
}
