package generator

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KADHIRAVANEG/helmify/internal/testutil"

	"github.com/KADHIRAVANEG/helmify/internal/model"
	yamlparser "github.com/KADHIRAVANEG/helmify/internal/parser/yaml"
	"gopkg.in/yaml.v3"
)

func renderDocs(t *testing.T, dir string, flags ...string) []map[string]any {
	t.Helper()
	testutil.RequireHelm(t)
	args := append([]string{"template", "test", dir}, flags...)
	raw, err := exec.Command("helm", args...).Output()
	if err != nil {
		if failed, ok := err.(*exec.ExitError); ok {
			t.Fatalf("helm: %v\n%s", err, failed.Stderr)
		}
		t.Fatal(err)
	}

	var docs []map[string]any
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatal(err)
		}
		if len(doc) > 0 {
			docs = append(docs, doc)
		}
	}
	return docs
}

func TestRegenerationRemovesOnlyOwnedUnmodifiedFiles(t *testing.T) {
	dir := t.TempDir()
	proj := testProject()
	if err := Generate(proj, Options{OutputDir: dir, Secure: true, RBAC: true, Flux: true, RepoURL: "https://example.com/repo.git"}); err != nil {
		t.Fatal(err)
	}
	custom := filepath.Join(dir, "templates", "custom.txt")
	if err := os.WriteFile(custom, []byte("manual"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Generate(proj, Options{OutputDir: dir}); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"templates/networkpolicy-app.yaml", "templates/role.yaml", "templates/rolebinding.yaml", "templates/serviceaccount.yaml", "flux-helmrelease.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, file)); !os.IsNotExist(err) {
			t.Fatalf("obsolete file remains: %s", file)
		}
	}
	if data, err := os.ReadFile(custom); err != nil || string(data) != "manual" {
		t.Fatal("manual file touched")
	}
	values := filepath.Join(dir, "values.yaml")
	if err := os.WriteFile(values, []byte("manual values"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Generate(proj, Options{OutputDir: dir}); err == nil {
		t.Fatal("edited generated file overwritten")
	}
	if data, err := os.ReadFile(values); err != nil || string(data) != "manual values" {
		t.Fatal("manual edit lost")
	}
}

func TestPinnedDirectorySurvivesReplacement(t *testing.T) {
	dir := t.TempDir()
	chart := filepath.Join(dir, "chart")
	outside := filepath.Join(dir, "outside")
	if err := os.Mkdir(chart, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	base, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = base.Close() }()
	root, err := descend(base, "chart", false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := os.Rename(chart, filepath.Join(dir, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, chart); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := atomicWrite(root, "test.yaml", []byte("contained")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outside, "test.yaml")); !os.IsNotExist(err) {
		t.Fatal("write escaped pinned root")
	}
	if _, err := descend(base, "chart", false); err == nil {
		t.Fatal("replacement symlink accepted")
	}
}

//nolint:gocyclo // Regression scenario checks related output invariants together.
func TestDigestAndRBACValueCombinations(t *testing.T) {
	dir := t.TempDir()
	proj := testProject()
	image := "registry.example/app@sha256:" + strings.Repeat("a", 64)
	proj.Workloads[0].Container.Image, proj.Workloads[0].Container.Tag = model.SplitImage(image)
	if err := Generate(proj, Options{OutputDir: dir, Secure: true, RBAC: true}); err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{
		{"--set", "serviceAccount.name=custom"},
		{"--set", "serviceAccount.name=existing,serviceAccount.create=false"},
		{"--set", "serviceAccount.create=false"},
		{"--set", "rbac.create=false,serviceAccount.name=custom"},
	} {
		docs := renderDocs(t, dir, flags...)
		expected := "custom"
		joined := strings.Join(flags, " ")
		if strings.Contains(joined, "name=existing") {
			expected = "existing"
		} else if !strings.Contains(joined, "name=") {
			expected = "default"
		}
		for _, doc := range docs {
			switch doc["kind"] {
			case "Deployment":
				pod := doc["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
				if pod["serviceAccountName"] != expected || pod["automountServiceAccountToken"] != false {
					t.Fatalf("wrong service account settings: %+v", pod)
				}
				if pod["containers"].([]any)[0].(map[string]any)["image"] != image {
					t.Fatal("digest corrupted")
				}
			case "ServiceAccount":
				if doc["metadata"].(map[string]any)["name"] != expected {
					t.Fatal("custom account name ignored")
				}
			case "Role":
				if len(doc["rules"].([]any)) != 0 {
					t.Fatal("default Role has permissions")
				}
			case "RoleBinding":
				if doc["subjects"].([]any)[0].(map[string]any)["name"] != expected {
					t.Fatal("binding references wrong account")
				}
			}
		}
	}
}

func TestYAMLServiceSelectorsPortsAndStatefulStorage(t *testing.T) {
	input := t.TempDir()
	manifest := `apiVersion: apps/v1
kind: StatefulSet
metadata: {name: database}
spec:
  replicas: 0
  serviceName: database-headless
  selector: {matchLabels: {app: database}}
  volumeClaimTemplates:
    - metadata: {name: data}
      spec:
        accessModes: [ReadWriteOnce]
        resources: {requests: {storage: 1Gi}}
  template:
    metadata: {labels: {app: database}}
    spec:
      containers:
        - name: database
          image: postgres:16
          ports:
            - {name: db, containerPort: 5432, protocol: TCP}
          volumeMounts:
            - {name: data, mountPath: /var/lib/postgresql/data}
---
apiVersion: v1
kind: Service
metadata: {name: database-headless}
spec:
  clusterIP: None
  selector: {app: database}
  ports:
    - {name: db, port: 5432, targetPort: db}
    - {name: metrics, port: 9000, targetPort: 9000}
`
	if err := os.WriteFile(filepath.Join(input, "input.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	proj, err := yamlparser.Parse(input, "test")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := Generate(proj, Options{OutputDir: dir, Secure: true}); err != nil {
		t.Fatal(err)
	}
	docs := renderDocs(t, dir)
	for _, doc := range docs {
		switch doc["kind"] {
		case "StatefulSet":
			spec := doc["spec"].(map[string]any)
			if spec["replicas"] != 0 || spec["serviceName"] != "test-test-database-headless" {
				t.Fatalf("StatefulSet links changed: %+v", spec)
			}
			if len(spec["volumeClaimTemplates"].([]any)) != 1 {
				t.Fatal("PVC template lost")
			}
			pod := spec["template"].(map[string]any)["spec"].(map[string]any)
			if pod["containers"].([]any)[0].(map[string]any)["volumeMounts"].([]any)[0].(map[string]any)["name"] != "data" {
				t.Fatal("storage mount lost")
			}
		case "Service":
			spec := doc["spec"].(map[string]any)
			if spec["clusterIP"] != "None" || spec["selector"].(map[string]any)["app"] != "database" {
				t.Fatal("headless service/selector changed")
			}
			ports := spec["ports"].([]any)
			if len(ports) != 2 || ports[0].(map[string]any)["targetPort"] != "db" {
				t.Fatal("ports lost or named target changed")
			}
		}
	}
}

func TestRejectsOversizedRenderedNames(t *testing.T) {
	dir := t.TempDir()
	proj := testProject()
	proj.Workloads[0].Name = strings.Repeat("a", 55)
	if err := Generate(proj, Options{OutputDir: dir}); err != nil {
		t.Fatal(err)
	}
	testutil.RequireHelm(t)
	if out, err := exec.Command("helm", "template", "long-release", dir).CombinedOutput(); err == nil || !strings.Contains(string(out), "exceeds 63") {
		t.Fatalf("oversized generated name accepted: %v %s", err, out)
	}
}

func TestSecurePodContextReplacementAndReservedServiceLabels(t *testing.T) {
	dir := t.TempDir()
	proj := testProject()
	proj.Workloads[0].PodExtras = map[string]any{"securityContext": map[string]any{"runAsUser": 0}}
	proj.Workloads[0].PodLabels = map[string]string{"app.kubernetes.io/name": "legacy"}
	proj.Services = []model.Service{{Name: "different", Selector: map[string]string{"app.kubernetes.io/name": "legacy"}, Port: 80, TargetPort: 80, Protocol: "TCP"}}
	for i := 0; i < 2; i++ {
		if err := Generate(proj, Options{OutputDir: dir, Secure: true}); err != nil {
			t.Fatal(err)
		}
		docs := renderDocs(t, dir)
		for _, doc := range docs {
			if doc["kind"] == "Service" {
				selector := doc["spec"].(map[string]any)["selector"].(map[string]any)
				if selector["app.kubernetes.io/name"] != "app" {
					t.Fatalf("rewritten selector does not match workload: %+v", selector)
				}
			}
		}
	}
}

func TestOutputParentAliasPreservesBoundary(t *testing.T) {
	base := t.TempDir()
	realParent := filepath.Join(base, "real")
	if err := os.Mkdir(realParent, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(realParent, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	chart := filepath.Join(alias, "new", "chart")
	if err := Generate(testProject(), Options{OutputDir: chart}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(realParent, "new", "chart", "Chart.yaml")); err != nil {
		t.Fatal(err)
	}
	// A symlink at the actual output boundary remains forbidden.
	outputAlias := filepath.Join(alias, "output-alias")
	if err := os.Symlink(filepath.Join(realParent, "new", "chart"), outputAlias); err != nil {
		t.Fatal(err)
	}
	if err := Generate(testProject(), Options{OutputDir: outputAlias}); err == nil {
		t.Fatal("symlinked output directory accepted")
	}
}
