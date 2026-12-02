package model

import (
	"math"
	"testing"
)

func TestSplitImage(t *testing.T) {
	tests := []struct {
		name        string
		image       string
		expectedImg string
		expectedTag string
	}{
		{"image with tag", "nginx:1.19", "nginx", "1.19"},
		{"image without tag", "nginx", "nginx", "latest"},
		{"empty image", "", "", "latest"},
		{"image with port and tag", "localhost:5000/app:v1", "localhost:5000/app", "v1"},
		{"image with port no tag", "localhost:5000/app", "localhost:5000/app", "latest"},
		{"complex repo with tag", "gcr.io/my-project/my-app:1.2.3", "gcr.io/my-project/my-app", "1.2.3"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			img, tag := SplitImage(tt.image)
			if img != tt.expectedImg {
				t.Errorf("expected img %q, got %q", tt.expectedImg, img)
			}
			if tag != tt.expectedTag {
				t.Errorf("expected tag %q, got %q", tt.expectedTag, tag)
			}
		})
	}
}

func TestToInt32(t *testing.T) {
	tests := []struct {
		name     string
		input    any
		expected int32
		ok       bool
	}{
		{"int", int(42), 42, true},
		{"int64", int64(42), 42, true},
		{"float64", float64(42.0), 42, true},
		{"string", "42", 0, false},
		{"nil", nil, 0, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			val, ok := ToInt32(tt.input)
			if ok != tt.ok {
				t.Errorf("expected ok=%v, got %v", tt.ok, ok)
			}
			if val != tt.expected {
				t.Errorf("expected val=%v, got %v", tt.expected, val)
			}
		})
	}
}

func TestSanitizeName(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"My_App", "my-app"},
		{"  web service  ", "web-service"},
		{"_leading_trailing_", "leading-trailing"},
		{"already-valid", "already-valid"},
	}

	for _, tt := range tests {
		if got := SanitizeName(tt.input); got != tt.expected {
			t.Errorf("SanitizeName(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}

func TestToInt32_RejectsOverflowAndFractions(t *testing.T) {
	for _, value := range []any{int64(2147483648), int64(-2147483649), 1.5, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, ok := ToInt32(value); ok {
			t.Errorf("accepted invalid int32: %v", value)
		}
	}
	for _, value := range []any{int64(2147483647), int64(-2147483648), float64(0)} {
		if _, ok := ToInt32(value); !ok {
			t.Errorf("rejected valid int32: %v", value)
		}
	}
}

func TestSanitizeName_RemovesPathAndTemplateCharacters(t *testing.T) {
	for _, input := range []string{"../../../../escaped", `a\b`, "{{ print 1 }}", "name\nkey: value"} {
		name := SanitizeName(input)
		for _, char := range name {
			if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-') {
				t.Fatalf("unsafe character in %q", name)
			}
		}
	}
}
