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

func TestAuditCmd_StrictRejectsPrivilegedPodAndEmptyScan(t *testing.T) {
	for _, manifests := range []string{
		"apiVersion: v1\nkind: Pod\nmetadata: {name: root}\nspec:\n  containers:\n    - name: app\n      image: nginx\n      securityContext: {privileged: true}\n",
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: no-workload}\n",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "input.yaml"), []byte(manifests), 0o600); err != nil {
			t.Fatal(err)
		}
		resetFlags()
		auditInput = ""
		auditStrict = false
		rootCmd.SetArgs([]string{"audit", "--input", dir, "--strict"})
		if err := rootCmd.Execute(); err == nil {
			t.Fatal("strict audit incorrectly succeeded")
		}
	}
}
