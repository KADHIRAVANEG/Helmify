package model

import (
	"math"
	"strings"
	"testing"
)

func FuzzSanitizeName(f *testing.F) {
	for _, name := range []string{"web", "../../escape", "{{ value }}", "", "_API Server_", "日本語", "a\x00b"} {
		f.Add(name)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 4096 {
			return
		}
		name := SanitizeName(input)
		if name != SanitizeName(name) {
			t.Fatal("normalization is not idempotent")
		}
		if strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") {
			t.Fatal("name has boundary hyphen")
		}
		for _, char := range name {
			if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '-' {
				t.Fatalf("unsafe normalized name %q", name)
			}
		}
	})
}

func FuzzToInt32(f *testing.F) {
	for _, n := range []int64{0, 1, -1, math.MinInt32, math.MaxInt32, math.MinInt64, math.MaxInt64} {
		f.Add(n)
	}
	f.Fuzz(func(t *testing.T, input int64) {
		value, ok := ToInt32(input)
		fits := input >= math.MinInt32 && input <= math.MaxInt32
		if ok != fits {
			t.Fatal("incorrect range validation")
		}
		if ok && int64(value) != input {
			t.Fatal("numeric value changed")
		}
	})
}
