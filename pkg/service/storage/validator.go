package storage

import (
	"fmt"
	"strings"
)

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
