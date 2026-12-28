package config

import (
	"testing"
	"time"
)

func TestParseInterval(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"1w": 7 * 24 * time.Hour, "2d": 48 * time.Hour, "12h": 12 * time.Hour, "1h30m": 90 * time.Minute,
		"": 0, "w": 0, "0d": 0, "-1d": 0, "30s": 0, "99999w": 0, "1.5d": 0,
	} {
		got, err := ParseInterval(in)
		if got != want || (err != nil) != (want == 0) {
			t.Errorf("%q: got %v, %v; want %v", in, got, err, want)
		}
	}
}
