package ptr

// ValueOrZero dereferences a pointer and returns the value.
// Zero value is returned if the pointer is nil.
func ValueOrZero[T any](p *T) T {
	if p != nil {
		return *p
	}
	var zero T
	return zero
}

// ValueOr dereferences p, or returns def if p is nil.
func ValueOr[T any](p *T, def T) T {
	if p != nil {
		return *p
	}
	return def
}

// StringOrNil returns nil when s is empty, otherwise a pointer to s.
func StringOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return new(s)
}
