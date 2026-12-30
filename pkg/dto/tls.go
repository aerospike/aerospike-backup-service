package dto

import (
	"crypto/tls"
	"slices"
	"strings"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

const (
	clusterTLSProtocol12 = "TLSv1.2"
	clusterTLSProtocol13 = "TLSv1.3"
)

var clusterTLSProtocols = []string{clusterTLSProtocol12, clusterTLSProtocol13}

var clusterCipherSuites = func() map[string]bool {
	result := make(map[string]bool)
	for _, suite := range append(tls.CipherSuites(), tls.InsecureCipherSuites()...) {
		result[suite.Name] = true
	}
	return result
}()

// TLS represents the Aerospike cluster TLS configuration options.
// @Description TLS represents the Aerospike cluster TLS configuration options.
//
//nolint:lll
type TLS struct {
	ClientTLS `yaml:",inline"`
	// Path to a directory of trusted CA certificates.
	CAPath Path `yaml:"ca-path,omitempty" json:"ca-path,omitempty" example:"/path/to/ca" extensions:"x-nullable"`
	// Space-separated TLS versions to allow: TLSv1.2, TLSv1.3 or both.
	// Empty by default, which negotiates TLS 1.3 and falls back to TLS 1.2.
	// TLSv1.3 requires TLS 1.3; TLSv1.2 pins TLS 1.2.
	Protocols string `yaml:"protocols,omitempty" json:"protocols,omitempty" extensions:"x-nullable"`
	// Colon-separated IANA TLS 1.2 cipher suite names (not OpenSSL nicknames).
	// The suite must match the certificate key type (RSA vs ECDSA).
	// If omitted, the client offers Go crypto/tls TLS 1.2 defaults:
	// TLS_ECDHE_{ECDSA,RSA}_WITH_AES_128_GCM_SHA256,
	// TLS_ECDHE_{ECDSA,RSA}_WITH_AES_256_GCM_SHA384,
	// TLS_ECDHE_{ECDSA,RSA}_WITH_CHACHA20_POLY1305_SHA256,
	// and ECDHE AES-CBC SHA for compatibility.
	// RSA key-exchange, 3DES, RC4, and CBC-SHA256 are not offered.
	// This field does not select TLS 1.3 suites.
	CipherSuite string `yaml:"cipher-suite,omitempty" json:"cipher-suite,omitempty" example:"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256" extensions:"x-nullable"`
	// Passphrase for an encrypted TLS key file, in PKCS#8 (the OpenSSL 3 default) or legacy PEM encryption.
	// This is sensitive information. Can be a path in secret agent or an actual value.
	// Literal values are redacted as "[secret]" in API responses; secret agent references are returned as-is.
	KeyfilePassword Secret `yaml:"key-file-password,omitempty" json:"key-file-password,omitempty" format:"password" extensions:"x-nullable"`
}

func (t *TLS) Validate() error {
	if t == nil {
		return nil // TLS is optional
	}

	if err := t.ClientTLS.Validate(); err != nil {
		return err
	}

	if err := t.validatePaths(); err != nil {
		return err
	}

	if err := t.validateCACertificates(); err != nil {
		return err
	}

	if err := t.validateKeyfilePassword(); err != nil {
		return err
	}

	return t.validateTLSFields()
}

func (t *TLS) validatePaths() error {
	if err := t.CAPath.Validate(ValidationOptionalLocalFile); err != nil {
		return errValidationInvalidPath("ca-path", t.CAPath, err)
	}

	return nil
}

// validateCACertificates ensures CA file and path are mutually exclusive.
// Both are optional ways to trust the server certificate; see ClientTLS.Validate.
func (t *TLS) validateCACertificates() error {
	if t.CAFile != "" && t.CAPath != "" {
		return errValidationMutuallyExclusive("ca-file", "ca-path")
	}

	return nil
}

// validateKeyfilePassword ensures keyfile password is only set when keyfile is present.
func (t *TLS) validateKeyfilePassword() error {
	if t.KeyfilePassword != "" && t.Keyfile == "" {
		return errValidationRequires("key-file-password", "key-file")
	}

	if err := validateSecretForm("key-file-password", t.KeyfilePassword); err != nil {
		return err
	}

	return nil
}

func (t *TLS) validateTLSFields() error {
	for protocol := range strings.FieldsSeq(t.Protocols) {
		if !slices.Contains(clusterTLSProtocols, protocol) {
			return errValidationInvalidValue("protocols", protocol, clusterTLSProtocols)
		}
	}

	if t.CipherSuite == "" {
		return nil
	}
	found := false
	for suite := range strings.SplitSeq(t.CipherSuite, ":") {
		suite = strings.TrimSpace(suite)
		if suite == "" {
			continue
		}
		found = true
		if !clusterCipherSuites[suite] {
			return errValidationInvalidValue("cipher-suite", suite, "known Go TLS cipher suites")
		}
	}
	if !found {
		return errValidationInvalidValue("cipher-suite", t.CipherSuite, "known Go TLS cipher suites")
	}

	return nil
}

func (t *TLS) fromModel(m *model.TLS) {
	t.CAFile = Path(m.CAFile)
	t.CAPath = Path(m.CAPath)
	t.Name = m.Name
	t.Protocols = m.Protocols
	t.CipherSuite = m.CipherSuite
	t.Keyfile = Path(m.Keyfile)
	t.KeyfilePassword = m.KeyfilePassword
	t.Certfile = Path(m.Certfile)
}

func (t *TLS) toModel() *model.TLS {
	if t == nil {
		return nil
	}

	return &model.TLS{
		ClientTLS:       t.ToModel(),
		CAPath:          string(t.CAPath),
		Protocols:       t.Protocols,
		CipherSuite:     t.CipherSuite,
		KeyfilePassword: t.KeyfilePassword,
	}
}
