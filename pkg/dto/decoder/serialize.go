package decoder

import (
	"encoding/json"
	"fmt"

	"gopkg.in/yaml.v3"
)

// Marshal serializes v to JSON or YAML bytes.
// When redact is true, Secret-typed fields are replaced before serialization.
func Marshal(v any, format SerializationFormat, redact bool) ([]byte, error) {
	if redact {
		v = RedactSecrets(v)
	}

	switch format {
	case JSON:
		return json.Marshal(v)
	case YAML:
		return yaml.Marshal(v)
	default:
		return nil, fmt.Errorf("unsupported format: %v", format)
	}
}
