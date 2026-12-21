package dockerfile

import (
	"reflect"
	"strings"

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

func TestParsePreservesExecJSONAndFinalStage(t *testing.T) {
	for _, instructions := range []string{
		"ENTRYPOINT [\"runner\", \"fixed\"]\nCMD [\"a,b\", \"\", \"say \\\"hello\\\"\"]\n",
		"CMD [\"a,b\", \"\", \"say \\\"hello\\\"\"]\nENTRYPOINT [\"runner\", \"fixed\"]\n",
	} {
		input := "FROM build AS builder\nENV BUILD_ONLY=yes\nEXPOSE 9999\nCMD [\"bad\"]\nFROM alpine\nEXPOSE 53/udp 8080\n" + instructions
		path := filepath.Join(t.TempDir(), "Dockerfile")
		if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
			t.Fatal(err)
		}
		proj, err := Parse(path, "app")
		if err != nil {
			t.Fatal(err)
		}
		c := proj.Workloads[0].Container
		if !reflect.DeepEqual(c.Command, []string{"runner", "fixed"}) || !reflect.DeepEqual(c.Args, []string{"a,b", "", `say "hello"`}) {
			t.Fatalf("changed command: %q %q", c.Command, c.Args)
		}
		if len(c.Env) != 0 || len(c.Ports) != 2 || c.Ports[0].Protocol != "UDP" || c.Ports[0].Name == c.Ports[1].Name {
			t.Fatalf("incorrect final stage: %+v", c)
		}
		if len(proj.Services[0].Ports) != 2 || proj.Services[0].Ports[0].Protocol != "UDP" {
			t.Fatal("service lost ports/protocol")
		}
	}
}

func TestParseRejectsMalformedExecAndLongLines(t *testing.T) {
	for _, input := range []string{"FROM alpine\nCMD [\"bad\",]\n", "FROM alpine\nCMD " + strings.Repeat("x", 1<<20), "CMD [\"no-from\"]\n"} {
		path := filepath.Join(t.TempDir(), "Dockerfile")
		if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(path, "app"); err == nil {
			t.Fatal("invalid Dockerfile accepted")
		}
	}
}

func TestParseInheritsNamedStage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Dockerfile")
	if err := os.WriteFile(path, []byte("FROM alpine AS base\nENV MODE=base\nEXPOSE 53/udp\nCMD [\"echo\",\"base\"]\nFROM base\nENV MODE=final\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	proj, err := Parse(path, "app")
	if err != nil {
		t.Fatal(err)
	}
	c := proj.Workloads[0].Container
	if len(c.Env) != 1 || c.Env[0].Value != "final" || len(c.Ports) != 1 || len(c.Command) == 0 {
		t.Fatalf("stage inheritance broken: %+v", c)
	}
}

func TestParseDeduplicatesExposedPortsAcrossStages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Dockerfile")
	source := "FROM alpine AS base\nEXPOSE 80 80/tcp 53/udp\nFROM base\nEXPOSE 80/tcp 53/udp 53/tcp\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	project, err := Parse(path, "app")
	if err != nil {
		t.Fatal(err)
	}
	ports := project.Workloads[0].Container.Ports
	if len(ports) != 3 || len(project.Services[0].Ports) != 3 {
		t.Fatalf("EXPOSE declarations must be a set; got %+v", ports)
	}
	if ports[1].Protocol != "UDP" || ports[2].Protocol != "TCP" {
		t.Fatal("protocol-specific ports were collapsed")
	}
}

func TestParseExecRejectsNonStringElements(t *testing.T) {
	for _, input := range []string{`["echo",null]`, `[null]`, `["echo",1]`, `["echo",true]`, `["echo",{}]`, `["echo",[]]`} {
		if _, _, err := parseExec(input); err == nil {
			t.Errorf("non-string exec argument accepted: %s", input)
		}
	}
}

func TestParseContinuationComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Dockerfile")
	source := "FROM alpine\nENV FIRST=one \\\n# continued instructions can contain comment lines\n    SECOND=two\nCMD [\"echo\", \\\n# arguments continue after this comment\n    \"hello\"]\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	project, err := Parse(path, "app")
	if err != nil {
		t.Fatal(err)
	}
	container := project.Workloads[0].Container
	if len(container.Env) != 2 || container.Env[1].Value != "two" {
		t.Fatalf("comment interrupted ENV continuation: %+v", container.Env)
	}
	if !reflect.DeepEqual(container.Args, []string{"hello"}) {
		t.Fatalf("comment interrupted CMD continuation: %q", container.Args)
	}
}
