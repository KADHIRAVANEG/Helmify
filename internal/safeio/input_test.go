package safeio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDecodeYAMLRejectsExpansionAndLimits(t *testing.T) {
	for name, input := range map[string]string{
		"alias":     "first: &a [1, 2]\nsecond: *a\n",
		"deep":      "a: " + strings.Repeat("[", 70) + "0" + strings.Repeat("]", 70),
		"documents": strings.Repeat("---\na: 1\n", MaxDocuments+1),
		"bytes":     strings.Repeat(" ", MaxBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := DecodeYAML([]byte(input), func(*yaml.Node) error { return nil }); err == nil {
				t.Fatal("unsafe input accepted")
			}
		})
	}
}

func TestReadRejectsSymlinkAndOversize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "input.yaml")
	if err := os.WriteFile(path, []byte("safe"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.yaml")
	if err := os.Symlink(path, link); err == nil {
		if _, err := ReadFile(link); err == nil {
			t.Fatal("symlink accepted")
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(path); err == nil {
		t.Fatal("oversized file accepted")
	}
	if _, err := ReadFile(dir); err == nil {
		t.Fatal("directory accepted as file")
	}
}
