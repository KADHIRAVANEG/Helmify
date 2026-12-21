package compose

import (
	"strings"

	"os"
	"path/filepath"
	"testing"

	"github.com/KADHIRAVANEG/helmify/internal/generator"
)

//nolint:gocyclo // Regression scenario checks related output invariants together.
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

func TestParsePortBindingsAndProtocols(t *testing.T) {
	for _, input := range []any{"127.0.0.1:8080:53/udp", "[::1]:8080:53/udp", "8080:53/udp", map[string]any{"target": 53, "published": "8080", "protocol": "udp"}, 53} {
		target, _, proto, ok := parsePortDetails(input)
		if !ok || target != 53 {
			t.Fatalf("valid port rejected: %v", input)
		}
		if _, numeric := input.(int); !numeric && proto != "UDP" {
			t.Fatal("UDP lost")
		}
	}
	for _, input := range []any{"8000-8010:80", "80/bogus", "bad-host:8080:80", map[string]any{"target": 80, "published": "70000"}} {
		if _, _, _, ok := parsePortDetails(input); ok {
			t.Fatalf("invalid port accepted: %v", input)
		}
	}
}

func TestParseReplicaZeroAndNegative(t *testing.T) {
	for _, replicas := range []string{"", "    deploy:\n      replicas: 0\n", "    deploy:\n      replicas: -1\n"} {
		path := filepath.Join(t.TempDir(), "compose.yaml")
		if err := os.WriteFile(path, []byte("services:\n  app:\n    image: nginx\n"+replicas), 0o600); err != nil {
			t.Fatal(err)
		}
		proj, err := Parse(path, "app")
		if strings.Contains(replicas, "-1") {
			if err == nil {
				t.Fatal("negative replicas accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		expected := int32(1)
		if replicas != "" {
			expected = 0
		}
		if proj.Workloads[0].Replicas != expected {
			t.Fatal("replica count changed")
		}
	}
}

func TestDuplicatePublishedBindingsShareOneContainerPort(t *testing.T) {
	path := filepath.Join(t.TempDir(), "compose.yaml")
	source := "services:\n  app:\n    image: nginx\n    ports:\n      - '8080:80'\n      - '8081:80/tcp'\n      - '8082:80/udp'\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	project, err := Parse(path, "test")
	if err != nil {
		t.Fatal(err)
	}
	ports := project.Workloads[0].Container.Ports
	if len(ports) != 2 || len(project.Services[0].Ports) != 2 {
		t.Fatalf("duplicate container ports: %+v", ports)
	}
	if ports[0].Protocol != "TCP" || ports[1].Protocol != "UDP" {
		t.Fatal("different protocols collapsed")
	}
	if err := generator.Generate(project, generator.Options{OutputDir: t.TempDir()}); err != nil {
		t.Fatalf("valid repeated host bindings must generate a chart: %v", err)
	}
}
