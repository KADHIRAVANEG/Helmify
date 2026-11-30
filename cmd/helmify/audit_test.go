package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAuditCmd_StrictFailsOnUnhardened(t *testing.T) {
	resetFlags()
	auditInput = ""
	auditStrict = false

	dir := t.TempDir()
	dep := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\nspec:\n  template:\n    spec:\n      containers:\n        - name: web\n          image: nginx:1.27\n"
	if err := os.WriteFile(filepath.Join(dir, "dep.yaml"), []byte(dep), 0o644); err != nil {
		t.Fatal(err)
	}

	rootCmd.SetArgs([]string{"audit", "--input", dir, "--strict"})
	if err := rootCmd.Execute(); err == nil {
		t.Fatal("expected audit --strict to fail on unhardened deployment, got nil")
	}
}
