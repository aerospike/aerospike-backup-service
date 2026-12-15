package model

import "github.com/aerospike/backup-go"

// CompressionMode identifies the compression algorithm used for backup files.
type CompressionMode string

const (
	CompressionModeNone CompressionMode = "NONE"
	CompressionModeZSTD CompressionMode = "ZSTD"
)

// String returns the wire value of the compression mode.
func (m CompressionMode) String() string {
	return string(m)
}

// CompressionPolicy contains backup compression information.
type CompressionPolicy struct {
	// The compression mode to be used (default is NONE).
	Mode CompressionMode
	// The compression level to use (or -1 if unspecified).
	// This field is ignored if the compression mode is NONE.
	// This field is ignored during restoration.
	Level int32
}

// GetModeOrDefault returns the compression mode, or CompressionModeNone when no policy is set.
func (p *CompressionPolicy) GetModeOrDefault() CompressionMode {
	if p == nil {
		return CompressionModeNone
	}

	return p.Mode
}

// ToLibraryPolicy converts the policy into its backup-go representation.
// A nil policy yields nil, which backup-go reads as "no compression".
func (p *CompressionPolicy) ToLibraryPolicy() *backup.CompressionPolicy {
	if p == nil {
		return nil
	}

	return &backup.CompressionPolicy{
		Mode:  p.Mode.String(),
		Level: int(p.Level),
	}
}
