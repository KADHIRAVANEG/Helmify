package generator

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KADHIRAVANEG/helmify/internal/model"
	goyaml "gopkg.in/yaml.v3"
)

func testProject() *model.Project {
	return &model.Project{Name: "safe", Workloads: []model.Workload{{Kind: "Deployment", Name: "app", Replicas: 1, Container: model.Container{Name: "app", Image: "nginx", Tag: "1.27"}}}}
}

func TestGenerate_ContainsUntrustedNames(t *testing.T) {
	dir := t.TempDir()
	proj := testProject()
	proj.Workloads[0].Name = "../../../../escaped"
	if err := Generate(proj, Options{OutputDir: filepath.Join(dir, "chart")}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "escaped.yaml")); !os.IsNotExist(err) {
		t.Fatal("resource escaped output directory")
	}
	if _, err := os.Stat(filepath.Join(dir, "chart", "templates", "deployment-escaped.yaml")); err != nil {
		t.Fatal(err)
	}
}

func TestGenerate_RejectsInvalidAndCollidingNames(t *testing.T) {
	for _, name := range []string{"", "../", strings.Repeat("a", 64), "security", "rbac"} {
		t.Run(name, func(t *testing.T) {
			proj := testProject()
			proj.Workloads[0].Name = name
			if err := Generate(proj, Options{OutputDir: t.TempDir()}); err == nil {
				t.Fatal("invalid name accepted")
			}
		})
	}
	proj := testProject()
	proj.Workloads = append(proj.Workloads, proj.Workloads[0])
	if err := Generate(proj, Options{OutputDir: t.TempDir()}); err == nil {
		t.Fatal("duplicate resource accepted")
	}
	if err := Generate(nil, Options{OutputDir: t.TempDir()}); err == nil {
		t.Fatal("nil project accepted")
	}
}

func TestGenerate_DoesNotFollowOutputSymlinks(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(dir, "outside")
	chart := filepath.Join(dir, "chart")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(chart, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(outside, "victim.yaml")
	if err := os.WriteFile(victim, []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(chart, "values.yaml")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := Generate(testProject(), Options{OutputDir: chart}); err == nil {
		t.Fatal("symlink output accepted")
	}
	content, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "unchanged" {
		t.Fatal("symlink target overwritten")
	}
	if err := os.RemoveAll(filepath.Join(chart, "templates")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(chart, "templates")); err != nil {
		t.Fatal(err)
	}
	if err := Generate(testProject(), Options{OutputDir: chart}); err == nil {
		t.Fatal("symlinked template directory accepted")
	}
}

//nolint:gocyclo // Regression scenario checks related output invariants together.
func TestGenerate_PreservesHelmExpressionsAsData(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm required for render regression")
	}
	dir := t.TempDir()
	payload := "{{ print 7331 }}"
	proj := testProject()
	proj.Workloads[0].Container.Command = []string{"echo", payload}
	proj.Workloads[0].Container.Args = []string{payload}
	proj.Workloads[0].Container.Env = []model.EnvVar{{Name: "LITERAL", Value: payload}}
	sidecar := model.Container{Name: "sidecar", Image: "busybox", Tag: "1.36", Env: []model.EnvVar{{Name: "LITERAL", Value: payload}}, Ports: []model.Port{{Name: "http", ContainerPort: 8080, Protocol: "TCP"}}}
	proj.Workloads[0].Sidecars = []model.Container{sidecar}
	proj.CronJobs = []model.CronJob{{Name: "job", Schedule: "0 * * * *", Container: model.Container{Name: "job", Image: "busybox", Tag: "1.36"}, Sidecars: []model.Container{sidecar}}}
	proj.ConfigMaps = []model.ConfigMap{{Name: "cfg", Data: map[string]string{"literal": payload, "quoted": "say \"hello\"\nnextline"}}}
	if err := Generate(proj, Options{OutputDir: dir, Secure: true}); err != nil {
		t.Fatal(err)
	}
	rendered, err := exec.Command("helm", "template", "test", dir).Output()
	if err != nil {
		t.Fatal(err)
	}
	dec := goyaml.NewDecoder(bytes.NewReader(rendered))
	seenCM, seenJob := false, false
	for {
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatal(err)
		}
		if doc["kind"] == "ConfigMap" {
			data := doc["data"].(map[string]any)
			if data["literal"] != payload || data["quoted"] != "say \"hello\"\nnextline" {
				t.Fatalf("ConfigMap data changed: %+v", data)
			}
			seenCM = true
		}
		if doc["kind"] == "Deployment" {
			spec := doc["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
			main := spec["containers"].([]any)[0].(map[string]any)
			if main["command"].([]any)[1] != payload || main["args"].([]any)[0] != payload {
				t.Fatal("Helm expression executed in command/args")
			}
		}
		if doc["kind"] == "CronJob" {
			spec := doc["spec"].(map[string]any)["jobTemplate"].(map[string]any)["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
			c := spec["containers"].([]any)[1].(map[string]any)
			if c["env"].([]any)[0].(map[string]any)["value"] != payload {
				t.Fatal("CronJob sidecar environment lost or evaluated")
			}
			if c["ports"].([]any)[0].(map[string]any)["containerPort"] != 8080 {
				t.Fatal("CronJob sidecar port lost")
			}
			seenJob = true
		}
	}
	if !seenCM || !seenJob {
		t.Fatal("missing rendered resources")
	}
}

func TestGenerate_QuotesInputInValuesAndGitOps(t *testing.T) {
	dir := t.TempDir()
	payload := "tag\"\nsecurity: injected"
	proj := testProject()
	proj.Workloads[0].Container.Tag = payload
	if err := Generate(proj, Options{OutputDir: dir, Flux: true, RepoURL: "https://example.com/repo.git"}); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "values.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]any
	if err := goyaml.Unmarshal(content, &values); err != nil {
		t.Fatal(err)
	}
	tag := values["app"].(map[string]any)["image"].(map[string]any)["tag"]
	if tag != payload || values["security"] != nil {
		t.Fatalf("input escaped its scalar value: %+v", values)
	}
	if err := Generate(testProject(), Options{OutputDir: dir, ArgoCD: true, RepoURL: "https://example.com/repo.git", Namespace: "default\nspec: injected"}); err == nil {
		t.Fatal("namespace YAML injection accepted")
	}
}
