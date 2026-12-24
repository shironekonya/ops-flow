package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"gopkg.in/yaml.v3"
)

// Duration is a timeout serialized as a Go duration string such as "30s".
type Duration time.Duration

// MarshalJSON writes the duration in the same format used by workflow YAML.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

// UnmarshalJSON parses a duration string and rejects negative durations.
// Zero is allowed for optional fields such as retry_interval; the workflow
// schema enforces "greater than zero" where a value is required.
func (d *Duration) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("duration must be a JSON string: %w", err)
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", raw, err)
	}
	if parsed < 0 {
		return fmt.Errorf("duration %q must not be negative", raw)
	}
	*d = Duration(parsed)
	return nil
}

// MarshalYAML writes the duration as a string such as "30s".
func (d Duration) MarshalYAML() (any, error) {
	return time.Duration(d).String(), nil
}

// UnmarshalYAML parses a duration string and rejects negative durations.
// Zero is allowed for optional fields; the schema requires positive timeouts.
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
		return fmt.Errorf("duration must be a string at line %d", value.Line)
	}
	parsed, err := time.ParseDuration(value.Value)
	if err != nil {
		return fmt.Errorf("invalid duration %q at line %d: %w", value.Value, value.Line, err)
	}
	if parsed < 0 {
		return fmt.Errorf("duration %q at line %d must not be negative", value.Value, value.Line)
	}
	*d = Duration(parsed)
	return nil
}

// JSONObject is a JSON object used for step config, input, and output.
// A nil value represents JSON null.
type JSONObject map[string]any

// MarshalJSON emits null for a nil map.
func (o JSONObject) MarshalJSON() ([]byte, error) {
	if o == nil {
		return []byte("null"), nil
	}
	return json.Marshal(map[string]any(o))
}

// UnmarshalJSON accepts either a JSON object or null.
func (o *JSONObject) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		*o = nil
		return nil
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("value must be a JSON object: %w", err)
	}
	*o = value
	return nil
}
