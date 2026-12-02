package dockerfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParse_Dockerfile(t *testing.T) {
	dir := t.TempDir()
	df := filepath.Join(dir, "Dockerfile")
	content := `FROM golang:1.22
ENV APP_NAME="My App" \
    LOG_LEVEL=debug
EXPOSE 8080/tcp
ENTRYPOINT ["./server"]
CMD ["--port", "8080"]
`
	if err := os.WriteFile(df, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	proj, err := Parse(df, "my-app")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	if len(proj.Workloads) != 1 {
		t.Fatalf("expected 1 workload, got %d", len(proj.Workloads))
	}
	c := proj.Workloads[0].Container
	if len(c.Env) != 2 || c.Env[0].Name != "APP_NAME" || c.Env[0].Value != "My App" || c.Env[1].Name != "LOG_LEVEL" {
		t.Errorf("unexpected env: %+v", c.Env)
	}
	if len(c.Ports) != 1 || c.Ports[0].ContainerPort != 8080 {
		t.Errorf("unexpected ports: %+v", c.Ports)
	}
	if len(c.Command) != 1 || c.Command[0] != "./server" {
		t.Errorf("unexpected command: %v", c.Command)
	}
	if len(proj.Services) != 1 || proj.Services[0].Port != 8080 {
		t.Errorf("unexpected services: %+v", proj.Services)
	}
}

func TestParse_RejectsInvalidExposePorts(t *testing.T) {
	for _, port := range []string{"4294967376", "-1", "0", "65536", "not-a-port"} {
		path := filepath.Join(t.TempDir(), "Dockerfile")
		if err := os.WriteFile(path, []byte("FROM nginx\nEXPOSE "+port+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(path, "test"); err == nil {
			t.Errorf("invalid port accepted: %s", port)
		}
	}
}
