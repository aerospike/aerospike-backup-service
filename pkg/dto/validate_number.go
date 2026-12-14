package dto

// signed is the set of integer types the range validators accept.
type signed interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64
}

// validatePositive reports an error if v is set and not positive.
func validatePositive[T signed](field string, v *T) error {
	if v != nil && *v <= 0 {
		return errValidationNonPositive(field, *v)
	}

	return nil
}

// validateNonNegative reports an error if v is set and negative.
func validateNonNegative[T signed](field string, v *T) error {
	if v != nil && *v < 0 {
		return errValidationNegative(field, *v)
	}

	return nil
}

// validateAtMost reports an error if v is set and greater than limit.
func validateAtMost[T signed](field string, v *T, limit T) error {
	if v != nil && *v > limit {
		return errValidationExceed(field, *v, limit)
	}

	return nil
}
