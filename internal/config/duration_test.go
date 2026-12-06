package config

import (
	"encoding/json"
	"testing"
	"time"
)

func TestDurationUnmarshalString(t *testing.T) {
	var d Duration
	if err := json.Unmarshal([]byte(`"30s"`), &d); err != nil {
		t.Fatal(err)
	}
	if d.D() != 30*time.Second {
		t.Fatalf("got %v", d.D())
	}
}

func TestDurationUnmarshalNumber(t *testing.T) {
	var d Duration
	if err := json.Unmarshal([]byte(`5000000000`), &d); err != nil {
		t.Fatal(err)
	}
	if d.D() != 5*time.Second {
		t.Fatalf("got %v", d.D())
	}
}

func TestDurationUnmarshalInvalid(t *testing.T) {
	var d Duration
	if err := json.Unmarshal([]byte(`"not-a-duration"`), &d); err == nil {
		t.Fatal("invalid duration strings must be rejected")
	}
	if err := json.Unmarshal([]byte(`true`), &d); err == nil {
		t.Fatal("non-string/number JSON must be rejected")
	}
}

func TestDurationInStruct(t *testing.T) {
	type cfg struct {
		Interval Duration `json:"interval"`
	}
	var c cfg
	if err := json.Unmarshal([]byte(`{"interval":"1m"}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.Interval.D() != time.Minute {
		t.Fatalf("struct field: got %v", c.Interval.D())
	}
}
