package model

import (
	"strings"
)

// SplitImage splits "repo/image:tag" into ("repo/image", "tag").
// Defaults tag to "latest" when none is present.
func SplitImage(image string) (string, string) {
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
	return strings.Trim(s, "-")
}

// ToInt32 converts common YAML numeric types to int32.
func ToInt32(v any) (int32, bool) {
	switch n := v.(type) {
	case int:
		return int32(n), true
	case int64:
		return int32(n), true
	case float64:
		return int32(n), true
	default:
		return 0, false
	}
}

// ToInt converts common YAML numeric types to int.
func ToInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}
