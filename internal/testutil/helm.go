// Package testutil contains shared integration-test prerequisites.
package testutil

import (
	"os"
	"os/exec"
	"testing"
)

// RequireHelm allows local Go-only tests while making missing CI prerequisites
// fail explicitly instead of silently skipping chart security checks.
func RequireHelm(t testing.TB) {
	t.Helper()
	if _, err := exec.LookPath("helm"); err == nil {
		return
	}
	if os.Getenv("CI") != "" {
		t.Fatal("Helm must be installed in CI; chart integration tests cannot be skipped")
	}
	t.Skip("install Helm to run chart integration tests")
}
