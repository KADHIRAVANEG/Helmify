package safeio

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func FuzzDecodeYAML(f *testing.F) {
	for _, input := range []string{"kind: Pod\n", "---\n---\n", "a: &a [*a]\n", "a: [1, 2", "a: {b: true}\n"} {
		f.Add([]byte(input))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 65536 {
			return
		}
		documents := 0
		_ = DecodeYAML(raw, func(node *yaml.Node) error {
			documents++
			if documents > MaxDocuments {
				t.Fatal("document limit bypassed")
			}
			var inspect func(*yaml.Node, int)
			inspect = func(n *yaml.Node, depth int) {
				if depth > 64 || n.Kind == yaml.AliasNode {
					t.Fatal("unsafe YAML reached consumer")
				}
				for _, child := range n.Content {
					inspect(child, depth+1)
				}
			}
			inspect(node, 0)
			var value any
			return node.Decode(&value)
		})
	})
}
