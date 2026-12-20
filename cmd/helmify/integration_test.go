package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/KADHIRAVANEG/helmify/internal/testutil"
)

// Exercise real process exit statuses and packaged command wiring, including
// regeneration and user-edit protection, rather than invoking Cobra globals.
func TestCLIWorkflow(t *testing.T) {
	testutil.RequireHelm(t)
	dir := t.TempDir()
	binary := filepath.Join(dir, "helmify")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	run := func(program string, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Env = append(os.Environ(), "KUBECONFIG="+filepath.Join(dir, "kubeconfig"))
		return cmd.CombinedOutput()
	}
	if err := os.WriteFile(filepath.Join(dir, "kubeconfig"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	requireCLICommand(t, run, "go", "build", "-o", binary, ".")
	for _, tc := range []struct{ name, input string }{
		{"yaml", "examples/yaml-input/manifests"},
		{"compose", "examples/compose-input/docker-compose.yml"},
		{"dockerfile", "examples/dockerfile-input/Dockerfile"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chart := filepath.Join(dir, tc.name)
			inputPath := filepath.Join("..", "..", filepath.FromSlash(tc.input))
			generate := []string{"generate", "--input", inputPath, "--output", chart, "--name", "integration", "--secure", "--rbac", "--lint"}
			for i := 0; i < 2; i++ {
				requireCLICommand(t, run, binary, generate...)
			}
			if out, err := run("helm", "template", "integration", chart); err != nil || !strings.Contains(string(out), "kind: NetworkPolicy") {
				t.Fatalf("render: %v\n%s", err, out)
			}
			if out, err := run(binary, "audit", "--input", chart, "--strict"); err != nil {
				t.Fatalf("secure audit: %v\n%s", err, out)
			}
			plain := filepath.Join(dir, tc.name+"-plain")
			if out, err := run(binary, "generate", "--input", inputPath, "--output", plain, "--name", "integration"); err != nil {
				t.Fatalf("plain generation: %v\n%s", err, out)
			}
			out, err := run(binary, "audit", "--input", plain, "--strict")
			if failed, ok := err.(*exec.ExitError); !ok || failed.ExitCode() != 1 || !strings.Contains(string(out), "audit failed") {
				t.Fatalf("strict audit must exit 1: %v\n%s", err, out)
			}
			path := filepath.Join(chart, "values.yaml")
			if err := os.WriteFile(path, []byte("# user edit\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if out, err := run(binary, generate...); err == nil || !strings.Contains(string(out), "modified/untracked") {
				t.Fatalf("manual edit protection: %v\n%s", err, out)
			}
		})
	}
}

func requireCLICommand(t *testing.T, run func(string, ...string) ([]byte, error), program string, args ...string) {
	t.Helper()
	if out, err := run(program, args...); err != nil {
		t.Fatalf("command %s %v: %v\n%s", program, args, err, out)
	}
}
