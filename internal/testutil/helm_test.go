package testutil

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestRequireHelmMissing(t *testing.T) {
	if os.Getenv("HELMIFY_PREREQUISITE_CHILD") == "1" {
		t.Setenv("PATH", t.TempDir())
		RequireHelm(t)
		t.Fatal("missing Helm prerequisite returned without failing/skipping")
	}
	for _, ci := range []string{"", "true"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestRequireHelmMissing$", "-test.v")
		for _, entry := range os.Environ() {
			if !strings.HasPrefix(entry, "CI=") && !strings.HasPrefix(entry, "HELMIFY_PREREQUISITE_CHILD=") {
				cmd.Env = append(cmd.Env, entry)
			}
		}
		cmd.Env = append(cmd.Env, "CI="+ci, "HELMIFY_PREREQUISITE_CHILD=1")
		output, err := cmd.CombinedOutput()
		if ci == "" && (err != nil || !strings.Contains(string(output), "SKIP")) {
			t.Fatalf("local prerequisite should skip: %v\n%s", err, output)
		}
		if ci != "" && (err == nil || !strings.Contains(string(output), "cannot be skipped")) {
			t.Fatalf("CI prerequisite should fail: %v\n%s", err, output)
		}
	}
}
