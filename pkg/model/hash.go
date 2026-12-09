package model

import (
	"fmt"
	"hash/fnv"
	"reflect"
)

// hashValues hashes the formatted values. A non-nil pointer is hashed by the value it points
// to, so equal configurations hash equally whichever objects hold them.
func hashValues(values ...any) uint64 {
	resolved := make([]any, len(values))
	for i, v := range values {
		if rv := reflect.ValueOf(v); rv.Kind() == reflect.Pointer && !rv.IsNil() {
			v = rv.Elem().Interface()
		}
		resolved[i] = v
	}

	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%v", resolved)

	return h.Sum64()
}
