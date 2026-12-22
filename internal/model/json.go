package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

// Duration is a timeout serialized as a Go duration string such as "30s".
type Duration time.Duration

// MarshalJSON writes the duration in the same format used by workflow YAML.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

// UnmarshalJSON parses a duration string and rejects non-positive durations.
func (d *Duration) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("duration must be a JSON string: %w", err)
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", raw, err)
	}
	if parsed <= 0 {
		return fmt.Errorf("duration %q must be greater than zero", raw)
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
