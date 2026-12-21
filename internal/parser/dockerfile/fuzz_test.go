package dockerfile

import (
	"encoding/json"
	"strings"
	"testing"
)

func FuzzExecCommand(f *testing.F) {
	for _, input := range []string{`["echo","a,b",""]`, `["say","a\"b"]`, `echo hello`, `["bad",]`, `[]`, "\v[]", `["echo",null]`, `[null]`} {
		f.Add(input)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 4096 {
			return
		}
		command, args, err := parseExec(input)
		if err != nil || !strings.HasPrefix(strings.TrimSpace(input), "[") {
			return
		}
		var expected []string
		if err := json.Unmarshal([]byte(strings.TrimSpace(input)), &expected); err != nil {
			t.Fatal("invalid exec JSON accepted")
		}
		actual := append(command, args...)
		if len(actual) != len(expected) {
			t.Fatal("argument count changed")
		}
		for i := range actual {
			if actual[i] != expected[i] {
				t.Fatal("argument data changed")
			}
		}
	})
}
