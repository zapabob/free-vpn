// Package config holds shared configuration helpers.
package config

import (
	"encoding/json"
	"fmt"
	"time"
)

// Duration is a time.Duration that accepts both a JSON string ("30s") and a
// raw number of nanoseconds. Without this, every duration field in the JSON
// config files fails to unmarshal, which the live integration run hit.
type Duration time.Duration

// UnmarshalJSON accepts "30s"/"5m" style strings and nanosecond numbers.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		v, err := time.ParseDuration(s)
		if err != nil {
			return fmt.Errorf("invalid duration %q: %w", s, err)
		}
		*d = Duration(v)
		return nil
	}
	var n int64
	if err := json.Unmarshal(b, &n); err != nil {
		return fmt.Errorf("duration must be a string like \"30s\" or nanoseconds, got %s", string(b))
	}
	*d = Duration(n)
	return nil
}

// D returns the value as a time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// String renders the duration the way the config files spell it.
func (d Duration) String() string { return time.Duration(d).String() }
