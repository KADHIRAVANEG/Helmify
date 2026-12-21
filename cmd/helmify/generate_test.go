package main

import (
	"os"
	"path/filepath"
	"testing"
)

func resetFlags() {
	input = ""
	output = "./chart"
	name = ""
	secure = false
	lint = false
	argocd = false
	flux = false
	rbac = false
	repoURL = ""
	namespace = "default"
}

func TestGenerateCmd_MissingInput(t *testing.T) {
	resetFlags()
	rootCmd.SetArgs([]string{"generate"})
	if err := rootCmd.Execute(); err == nil {
		t.Fatal("expected error when --input is missing, got nil")
	}
}

func TestGenerateCmd_InvalidInputType(t *testing.T) {
	resetFlags()
	dir := t.TempDir()
	txt := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(txt, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	rootCmd.SetArgs([]string{"generate", "--input", txt, "--output", filepath.Join(dir, "out")})
	if err := rootCmd.Execute(); err == nil {
		t.Fatal("expected error for unsupported --input file type, got nil")
	}
}

func TestGenerateCmd_ArgoCDRequiresRepoURL(t *testing.T) {
	resetFlags()
	dir := t.TempDir()
	df := filepath.Join(dir, "Dockerfile")
	if err := os.WriteFile(df, []byte("FROM alpine:3.20\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rootCmd.SetArgs([]string{"generate", "--input", df, "--output", filepath.Join(dir, "out"), "--argocd"})
	if err := rootCmd.Execute(); err == nil {
		t.Fatal("expected error when --argocd is set without --repo-url, got nil")
	}
}

func TestGenerateCmd_EndToEndDockerfile(t *testing.T) {
	resetFlags()
	dir := t.TempDir()
	df := filepath.Join(dir, "Dockerfile")
	if err := os.WriteFile(df, []byte("FROM alpine:3.20\nEXPOSE 8080\nCMD [\"/bin/sh\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(dir, "chart-out")
	rootCmd.SetArgs([]string{"generate", "--input", df, "--output", out, "--name", "My_Service", "--secure", "--rbac"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for _, rel := range []string{
		"Chart.yaml",
		"values.yaml",
		"README.md",
		"templates/deployment-my-service.yaml",
		"templates/networkpolicy-my-service.yaml",
		"templates/service-my-service.yaml",
		"templates/serviceaccount.yaml",
	} {
		if _, err := os.Stat(filepath.Join(out, rel)); err != nil {
			t.Errorf("expected %s to exist: %v", rel, err)
		}
	}
}

func TestRunHelmLint_RequiresHelm(t *testing.T) {
	chart := t.TempDir()
	if err := os.WriteFile(filepath.Join(chart, "Chart.yaml"), []byte("apiVersion: v2\nname: test\nversion: 0.1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	if err := runHelmLint(chart); err == nil {
		t.Fatal("explicit --lint silently skipped without Helm")
	}
}

func TestGenerateRejectsMalformedInputBeforeWriting(t *testing.T) {
	resetFlags()
	dir := t.TempDir()
	source := "kind: Deployment\nmetadata: {name: app}\nspec:\n  template:\n    spec:\n      containers:\n        - name: app\n          image: nginx\n          command: [echo, null]\n"
	if err := os.WriteFile(filepath.Join(dir, "input.yaml"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "chart")
	rootCmd.SetArgs([]string{"generate", "--input", dir, "--output", out, "--name", "test"})
	if err := rootCmd.Execute(); err == nil {
		t.Fatal("malformed command accepted")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("invalid input created output")
	}
}
