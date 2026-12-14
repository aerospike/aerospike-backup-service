package dto

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Configuration names end up in the storage layout: a routine's backups live under
// <storage root>/<routine>/<type>/<timestamp>/data/<namespace>, and retention removes
// folders by the same path. A name that is not a single path segment would place all of
// that outside the configured root, so names are validated here rather than where the
// paths are built.

// The Aerospike limits on names.
// See https://aerospike.com/docs/database/reference/limitations/
const (
	maxNamespaceNameLength = 31
	maxSetNameLength       = 63
	maxBinNameLength       = 15
	// reservedNamespaceName is the one name the Aerospike server keeps for itself.
	reservedNamespaceName = "null"
	// namespaceNameChars is the full set of characters an Aerospike namespace name may use.
	namespaceNameChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-$"
)

// NamespaceName represents a validated Aerospike namespace name in the DTO layer.
// A namespace is not only a name in the cluster: it is also the folder a routine's data for
// that namespace is written to, so an unchecked name reaches the storage layout.
type NamespaceName string

// Validate checks the name against the Aerospike naming rules: at most 31 bytes of Latin
// letters, digits, '_', '-' and '$', and not the reserved name "null". Those rules are
// stricter than a single path segment has to be, so they cover the storage layout as well.
// See https://aerospike.com/docs/database/reference/limitations/#namespace
//
// Validate reports only the reason. Call sites must wrap with errValidationInvalidName, which
// adds the field name and the offending value, and classifies the error (errEmpty for a
// missing name, errInvalidValue for an unusable one).
func (n NamespaceName) Validate() error {
	if n == "" {
		return errEmpty
	}

	if len(n) > maxNamespaceNameLength {
		return fmt.Errorf("must not exceed %d bytes", maxNamespaceNameLength)
	}

	if n == reservedNamespaceName {
		return fmt.Errorf("%q is reserved by the Aerospike server", reservedNamespaceName)
	}

	// TrimLeft drops the leading run of allowed characters, so the remainder, if any,
	// starts with the first character that is not allowed.
	if rest := strings.TrimLeft(string(n), namespaceNameChars); rest != "" {
		r, _ := utf8.DecodeRuneInString(rest)

		return fmt.Errorf(
			"must contain only Latin letters, digits, \"_\", \"-\" and \"$\", found %q", r)
	}

	return nil
}

// validateNames checks a list of names for duplicates and each name with check.
func validateNames[T ~string](field string, names []T, check func(T) error) error {
	if err := validateUnique(field, names); err != nil {
		return err
	}

	for i, name := range names {
		if err := errValidationInvalidName(fmt.Sprintf("%s[%d]", field, i), string(name), check(name)); err != nil {
			return err
		}
	}

	return nil
}

// checkSetName reports why name cannot be a set name: more than the 63 bytes the server allows,
// or anything checkSetOrBinName rejects.
func checkSetName(name string) error {
	if len(name) > maxSetNameLength {
		return fmt.Errorf("must not exceed %d bytes", maxSetNameLength)
	}

	return checkSetOrBinName(name)
}

// checkBinName reports why name cannot be a bin name: more than the 15 bytes the server allows,
// or anything checkSetOrBinName rejects.
func checkBinName(name string) error {
	if len(name) > maxBinNameLength {
		return fmt.Errorf("must not exceed %d bytes", maxBinNameLength)
	}

	return checkSetOrBinName(name)
}

// checkSetOrBinName reports why name cannot be a set or bin name in either backup mode: it is
// empty, or server-side backup cannot send it in its info commands. There "," separates the
// entries of a list, backup-go refuses ";" and "|", and the server refuses control characters
// and invalid UTF-8.
func checkSetOrBinName(name string) error {
	switch {
	case name == "":
		return errEmpty
	case !utf8.ValidString(name):
		return errors.New("must be valid UTF-8")
	case strings.ContainsAny(name, ",;|") || strings.IndexFunc(name, unicode.IsControl) >= 0:
		return errors.New(`must not contain ",", ";", "|" or a control character`)
	}

	return nil
}

// newNamespaceNames adopts the model's plain strings as namespace names.
func newNamespaceNames(values []string) []NamespaceName {
	names := make([]NamespaceName, len(values))
	for i, value := range values {
		names[i] = NamespaceName(value)
	}

	return names
}

// namespaceStrings returns the names as the plain strings the model carries.
func namespaceStrings(names []NamespaceName) []string {
	values := make([]string, len(names))
	for i, name := range names {
		values[i] = string(name)
	}

	return values
}

// validateEntityName checks that the key of a routine, storage, cluster, policy or secret
// agent is a single path segment.
func validateEntityName(field, name string) error {
	return errValidationInvalidName(field, name, checkPathSegment(name))
}

// RoutineName is the name of a backup routine in the DTO layer. It is also the folder the
// routine's backups are written to, and server-side backup sends that folder in its info commands.
type RoutineName string

// Validate checks that the routine name is valid.
func (n RoutineName) Validate() error {
	if err := validateEntityName("routine name", string(n)); err != nil {
		return err
	}

	return validateInfoValue("routine name", string(n))
}

// infoSeparators are the characters an Aerospike info command cannot carry in a value. Server-side
// backup sends the routine name and the S3 location in info commands, where ";" separates
// parameters, "|" separates the values the server keeps with a job, a line break ends the
// command and a NUL byte can cut the command short.
const infoSeparators = ";|\r\n\x00"

// validateInfoValue fails when an info command cannot carry the value of field. It applies in
// both backup modes, so a configuration stays valid when it moves to server mode.
func validateInfoValue(field, value string) error {
	if strings.ContainsAny(value, infoSeparators) {
		return errValidationInvalidName(field, value, errors.New(`must not contain ";", "|", a line break or a NUL byte`))
	}

	return nil
}

// checkPathSegment reports why name cannot be used as one element of a path.
func checkPathSegment(name string) error {
	switch {
	case name == "":
		return errEmpty
	case strings.TrimSpace(name) == "":
		return errors.New("must not be blank")
	case strings.TrimSpace(name) != name:
		// Surrounding whitespace survives into the folder name, where "daily " and "daily" are
		// two routines that list identically and cannot be told apart by an operator.
		return errors.New("must not start or end with whitespace")
	case strings.ContainsRune(name, 0):
		return errors.New("must not contain a NUL byte")
	case name == "." || name == "..":
		return errors.New("must not be \".\" or \"..\" (path traversal not allowed)")
	case strings.ContainsAny(name, `/\`):
		return errors.New(`must not contain a path separator ("/" or "\")`)
	case strings.HasPrefix(name, "~"):
		return errors.New(`must not start with "~": home-directory expansion is not supported`)
	}

	return nil
}
