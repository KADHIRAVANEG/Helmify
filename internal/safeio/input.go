// Package safeio bounds untrusted local inputs and confines directory reads.
package safeio

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// MaxBytes bounds each input file or rendered output stream.
const MaxBytes = 8 << 20

// MaxDocuments bounds documents per file and files per input directory.
const MaxDocuments = 256

// MaxTotalBytes bounds aggregate bytes in an input directory.
const MaxTotalBytes = 32 << 20

// ReadFile accepts regular files only. Root operations prevent symlink races
// from escaping the selected parent directory; nonblocking opens avoid FIFOs.
func ReadFile(path string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path)) // #nosec G304 -- caller explicitly selects this local input directory.
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return Read(root, filepath.Base(path))
}

// Read reads one bounded regular file beneath a pinned directory.
func Read(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("input %q must be a regular file (symlinks and special files are unsupported)", name)
	}
	f, err := root.OpenFile(name, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err = f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("input %q is not a regular file", name)
	}
	return ReadBounded(f, MaxBytes)
}

// ReadBounded rejects streams larger than limit instead of truncating them.
func ReadBounded(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("input exceeds %d byte limit", limit)
	}
	return b, nil
}

// DecodeYAML inspects the syntax tree before expanding untrusted input into Go
// values. Aliases are rejected explicitly rather than risking expansion bombs.
func DecodeYAML(raw []byte, apply func(*yaml.Node) error) error {
	if len(raw) > MaxBytes {
		return fmt.Errorf("YAML exceeds %d byte limit", MaxBytes)
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	nodes := 0
	var inspect func(*yaml.Node, int) error
	inspect = func(n *yaml.Node, depth int) error {
		nodes++
		if depth > 64 || nodes > 100000 {
			return fmt.Errorf("YAML nesting or node limit exceeded")
		}
		if n.Kind == yaml.AliasNode {
			return fmt.Errorf("YAML aliases are unsupported; expand anchors explicitly")
		}
		for _, child := range n.Content {
			if err := inspect(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	for count := 0; ; count++ {
		var node yaml.Node
		if err := dec.Decode(&node); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if count >= MaxDocuments {
			return fmt.Errorf("YAML exceeds %d document limit", MaxDocuments)
		}
		if err := inspect(&node, 0); err != nil {
			return err
		}
		if err := apply(&node); err != nil {
			return err
		}
	}
}
