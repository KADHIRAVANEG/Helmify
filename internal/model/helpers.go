package model

import (
	"math"
	"strings"
)

// SplitImage splits "repo/image:tag" into ("repo/image", "tag").
// Defaults tag to "latest" when none is present.
func SplitImage(image string) (string, string) {
	if strings.Contains(image, "@") {
		return image, ""
	}
	if image == "" {
		return "", "latest"
	}
	idx := strings.LastIndex(image, ":")
	// Guard against a colon that's part of a registry port, e.g. localhost:5000/app
	slashIdx := strings.LastIndex(image, "/")
	if idx == -1 || idx < slashIdx {
		return image, "latest"
	}
	return image[:idx], image[idx+1:]
}

// SanitizeName normalizes a name into a Kubernetes/Helm-safe lowercase
// hyphen-separated identifier.
func SanitizeName(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.ReplaceAll(s, " ", "-")
	s = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '-'
	}, s)
	return strings.Trim(s, "-")
}

// ToInt32 converts common YAML numeric types to int32.
func ToInt32(v any) (int32, bool) {
	switch n := v.(type) {
	case int32:
		return n, true
	case int:
		if n < math.MinInt32 || n > math.MaxInt32 {
			return 0, false
		}
		return int32(n), true
	case int64:
		if n < math.MinInt32 || n > math.MaxInt32 {
			return 0, false
		}
		return int32(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n < math.MinInt32 || n > math.MaxInt32 {
			return 0, false
		}
		return int32(n), true
	default:
		return 0, false
	}
}

// ToInt converts common YAML numeric types to int.
func ToInt(v any) (int, bool) {
	n, ok := ToInt32(v)
	return int(n), ok
}
