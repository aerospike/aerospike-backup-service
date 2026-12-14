package storage

import (
	"fmt"
	"strings"
)

// Validator decides which files a streaming reader keeps while it lists a storage path.
type Validator interface {
	// Run validates a file path and returns an error if it should be skipped.
	Run(fileName string) error
}

type nameValidator struct {
	filter string
}

func newNameValidator(s string) *nameValidator {
	return &nameValidator{filter: s}
}

func (n *nameValidator) Run(path string) error {
	if strings.HasSuffix(path, n.filter) {
		return nil
	}

	return fmt.Errorf("skipped by filter '%s'", n.filter)
}
