package semver

import "testing"

func TestHighest(t *testing.T) {
	versions := []string{"1.0.0", "2.10.0", "2.9.0", "3.0.0", "4.0.0-rc1", "not-semver"}
	for constraint, want := range map[string]string{
		"*": "3.0.0", "": "3.0.0", ">=2.0.0": "3.0.0", ">=2.0.0,<3.0.0": "2.10.0", ">= 2.0 , < 3": "2.10.0",
		"2.9.0": "2.9.0", "==2.9": "2.9.0", "=1": "1.0.0", "!=3.0.0": "2.10.0", ">3.0.0": "4.0.0-rc1",
		"<=1.0.0": "1.0.0", "<1.0.0": "", "4.0.0-rc1": "4.0.0-rc1",
	} {
		if got, err := Highest(versions, constraint); err != nil || got != want {
			t.Errorf("%q: %q, %v; want %q", constraint, got, err, want)
		}
	}
	for _, bad := range []string{"~=1.0.0", "latest", ">=", "=>1.0.0"} {
		if got, err := Highest(versions, bad); err == nil {
			t.Errorf("%q accepted: %q", bad, got)
		}
	}
}
