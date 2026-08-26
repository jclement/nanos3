package buckets

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Human-facing spellings for the two settings a person types: a size cap and a
// retention window. Shared so the admin form and the command-line flags accept
// exactly the same input.
// ParseSize accepts plain bytes or human sizes like "512MB", "10GiB", "1.5TB".
func ParseSize(s string) (int64, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" || s == "0" {
		return 0, nil
	}
	units := []struct {
		suffix string
		mult   float64
	}{
		{"TIB", 1 << 40}, {"GIB", 1 << 30}, {"MIB", 1 << 20}, {"KIB", 1 << 10},
		{"TB", 1e12}, {"GB", 1e9}, {"MB", 1e6}, {"KB", 1e3}, {"B", 1},
	}
	for _, u := range units {
		if num, ok := strings.CutSuffix(s, u.suffix); ok {
			f, err := strconv.ParseFloat(strings.TrimSpace(num), 64)
			if err != nil {
				return 0, fmt.Errorf("invalid size %q", s)
			}
			if f < 0 || math.IsNaN(f) || math.IsInf(f, 0) || f*u.mult > math.MaxInt64 {
				return 0, fmt.Errorf("invalid size %q", s)
			}
			return int64(f * u.mult), nil
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	if n < 0 {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	return n, nil
}

// ParseDuration is time.ParseDuration plus a whole-unit "d" (days) suffix,
// so retention windows read naturally: "30d", "12h", "0".
func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" {
		return 0, nil
	}
	if num, ok := strings.CutSuffix(s, "d"); ok && !strings.ContainsAny(num, "hms") {
		f, err := strconv.ParseFloat(num, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		if f < 0 || math.IsNaN(f) || math.IsInf(f, 0) || f*float64(24*time.Hour) > float64(math.MaxInt64) {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		return time.Duration(f * float64(24*time.Hour)), nil
	}
	d, err := time.ParseDuration(s)
	if err == nil && d < 0 {
		return 0, fmt.Errorf("invalid duration %q", s)
	}
	return d, err
}

// FormatSize renders bytes the way ParseSize reads them back, so a settings
// form round-trips without surprising the person editing it. Decimal units are
// tried first because that is what people type: someone who entered "200GB"
// should see "200GB" again, not the binary spelling of the same number.
func FormatSize(n int64) string {
	if n == 0 {
		return "0"
	}
	for _, u := range []struct {
		suffix string
		mult   int64
	}{
		{"TB", 1e12}, {"GB", 1e9}, {"MB", 1e6}, {"KB", 1e3},
		{"TiB", 1 << 40}, {"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10},
	} {
		if n%u.mult == 0 {
			return strconv.FormatInt(n/u.mult, 10) + u.suffix
		}
	}
	return strconv.FormatInt(n, 10)
}

// FormatDuration renders a retention window in whole days where it divides
// evenly, matching how ParseDuration reads "30d".
func FormatDuration(d time.Duration) string {
	switch {
	case d == 0:
		return "0"
	case d%(24*time.Hour) == 0:
		return strconv.FormatInt(int64(d/(24*time.Hour)), 10) + "d"
	default:
		return d.String()
	}
}
