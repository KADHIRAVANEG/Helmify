package compose

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParse_Compose(t *testing.T) {
	dir := t.TempDir()
	composeFile := filepath.Join(dir, "docker-compose.yml")
	content := `services:
  zeta_worker:
    image: python:3.12
    command: ["python", "worker.py"]
    environment:
      - MODE=fast
      - RETRIES=3
    deploy:
      replicas: 2
      resources:
        reservations:
          cpus: "0.25"
          memory: 128Mi
        limits:
          cpus: "1.0"
          memory: 512Mi
  alpha_web:
    image: nginx:1.27
    ports:
      - "8080:80"
    environment:
      LOG_LEVEL: info
      PORT: 80
`
	if err := os.WriteFile(composeFile, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	proj, err := Parse(composeFile, "myapp")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	if len(proj.Workloads) != 2 {
		t.Fatalf("expected 2 workloads, got %d", len(proj.Workloads))
	}

	// Sorted alphabetically: alpha_web -> alpha-web first, zeta_worker -> zeta-worker second.
	if proj.Workloads[0].Name != "alpha-web" || proj.Workloads[1].Name != "zeta-worker" {
		t.Fatalf("expected deterministic sorted workloads, got %q and %q", proj.Workloads[0].Name, proj.Workloads[1].Name)
	}

	web := proj.Workloads[0]
	if len(web.Container.Env) != 2 || web.Container.Env[0].Name != "LOG_LEVEL" || web.Container.Env[1].Name != "PORT" {
		t.Errorf("expected sorted env vars, got %+v", web.Container.Env)
	}
	if len(proj.Services) != 1 || proj.Services[0].Name != "alpha-web" || proj.Services[0].Port != 80 {
		t.Errorf("unexpected services: %+v", proj.Services)
	}

	worker := proj.Workloads[1]
	if worker.Replicas != 2 || worker.Container.Resources.RequestsCPU != "250m" || worker.Container.Resources.LimitsCPU != "1000m" {
		t.Errorf("unexpected worker resources/replicas: %+v", worker)
	}
	if len(worker.Container.Command) != 1 || worker.Container.Command[0] != "python" || len(worker.Container.Args) != 1 {
		t.Errorf("unexpected command/args: cmd=%v args=%v", worker.Container.Command, worker.Container.Args)
	}
}

func TestParsePort_RejectsInvalidNumbers(t *testing.T) {
	for _, value := range []any{"4294967376", "-1", "0", "65536", "80:4294967376", map[string]any{"target": 4294967376}, map[string]any{"target": 80, "published": -1}, map[string]any{"target": 1.5}} {
		if _, _, ok := parsePort(value); ok {
			t.Errorf("invalid port accepted: %v", value)
		}
	}
	for _, value := range []any{"80", "8080:80", map[string]any{"target": 80, "published": 8080}} {
		if _, _, ok := parsePort(value); !ok {
			t.Errorf("valid port rejected: %v", value)
		}
	}
}

func TestParse_RejectsReplicaOverflow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "compose.yaml")
	if err := os.WriteFile(path, []byte("services:\n  app:\n    image: nginx\n    deploy:\n      replicas: 4294967297\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(path, "test"); err == nil {
		t.Fatal("overflowing replica count accepted")
	}
}
