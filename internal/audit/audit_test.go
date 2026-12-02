package audit

import (
	"github.com/KADHIRAVANEG/helmify/internal/generator"
	"github.com/KADHIRAVANEG/helmify/internal/model"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun_UnhardenedManifests(t *testing.T) {
	dir := t.TempDir()
	dep := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  template:
    spec:
      containers:
        - name: web
          image: nginx:1.27
`
	if err := os.WriteFile(filepath.Join(dir, "dep.yaml"), []byte(dep), 0o644); err != nil {
		t.Fatal(err)
	}

	report, err := Run(dir)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if report.Passed != 0 || report.Failed != 7 {
		t.Errorf("expected 0 passed, 7 failed; got %d passed, %d failed", report.Passed, report.Failed)
	}
}

func TestRun_HardenedHelmChart(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm required for chart audit integration test")
	}
	dir := t.TempDir()
	proj := &model.Project{Name: "audit-test", Workloads: []model.Workload{{Kind: "Deployment", Name: "web", Replicas: 1, Container: model.Container{Name: "web", Image: "nginx", Tag: "1.27"}}}}
	if err := generator.Generate(proj, generator.Options{OutputDir: dir, Secure: true}); err != nil {
		t.Fatal(err)
	}
	report, err := Run(dir)
	if err != nil {
		t.Fatal(err)
	}
	if report.Failed != 0 || report.Passed != 7 {
		t.Fatalf("expected 7 passed: %+v", report)
	}
}

const hardenedPod = `apiVersion: v1
kind: Pod
metadata:
  name: test
  labels: {app: test}
spec:
  securityContext:
    runAsNonRoot: true
    seccompProfile: {type: RuntimeDefault}
  containers:
    - name: app
      image: nginx:1.27
      securityContext:
        allowPrivilegeEscalation: false
        readOnlyRootFilesystem: true
        capabilities: {drop: [ALL]}
      resources:
        requests: {cpu: 100m, memory: 128Mi}
        limits: {cpu: 500m, memory: 512Mi}
`
const isolationPolicy = `---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: isolate}
spec:
  podSelector: {matchLabels: {app: test}}
  policyTypes: [Ingress, Egress]
  ingress: []
  egress: []
`

func TestRun_AuditBypasses(t *testing.T) {
	cases := []struct{ name, manifests string }{
		{"privileged", strings.Replace(hardenedPod, "allowPrivilegeEscalation: false", "privileged: true\n        allowPrivilegeEscalation: false", 1) + isolationPolicy},
		{"root override", strings.Replace(hardenedPod, "allowPrivilegeEscalation: false", "runAsUser: 0\n        allowPrivilegeEscalation: false", 1) + isolationPolicy},
		{"capability added back", strings.Replace(hardenedPod, "drop: [ALL]", "drop: [ALL], add: [SYS_ADMIN]", 1) + isolationPolicy},
		{"empty resources", strings.Replace(hardenedPod, "requests: {cpu: 100m, memory: 128Mi}", "requests: {}", 1) + isolationPolicy},
		{"unmatched policy", hardenedPod + strings.Replace(isolationPolicy, "app: test", "app: other", 1)},
		{"allow all policy", hardenedPod + strings.Replace(isolationPolicy, "ingress: []", "ingress: [{}]", 1)},
		{"unhardened init container", hardenedPod + "  initContainers:\n    - name: init\n      image: busybox\n" + isolationPolicy},
		{"unhardened ephemeral container", hardenedPod + "  ephemeralContainers:\n    - name: debug\n      image: busybox\n" + isolationPolicy},
		{"host namespace", strings.Replace(hardenedPod, "spec:\n", "spec:\n  hostPID: true\n", 1) + isolationPolicy},
		{"unconfined override", strings.Replace(hardenedPod, "allowPrivilegeEscalation: false", "seccompProfile: {type: Unconfined}\n        allowPrivilegeEscalation: false", 1) + isolationPolicy},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "resources.yaml"), []byte(tc.manifests), 0o600); err != nil {
				t.Fatal(err)
			}
			report, err := Run(dir)
			if err != nil {
				t.Fatal(err)
			}
			if report.Failed == 0 {
				t.Fatal("unsafe workload incorrectly passed audit")
			}
		})
	}
}

func TestRun_FailsClosed(t *testing.T) {
	for _, input := range []string{
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: empty}\n",
		"# {{ ignored }}\nkind: [\n",
		"apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: incomplete}\n",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "input.yaml"), []byte(input), 0o600); err != nil {
			t.Fatal(err)
		}
		report, err := Run(dir)
		if err == nil && report.Failed == 0 {
			t.Fatalf("input bypassed audit: %s", input)
		}
	}
}

func TestRun_RendersEffectiveHelmValues(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm required")
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "templates"), 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"Chart.yaml":         "apiVersion: v2\nname: conditional\nversion: 0.1.0\n",
		"values.yaml":        "nonRoot: false\n",
		"templates/pod.yaml": strings.Replace(hardenedPod, "runAsNonRoot: true", "runAsNonRoot: {{ .Values.nonRoot }}", 1) + isolationPolicy,
	}
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	report, err := Run(dir)
	if err != nil {
		t.Fatal(err)
	}
	if report.Failed == 0 {
		t.Fatal("chart with nonRoot=false incorrectly passed")
	}
	if err := os.WriteFile(filepath.Join(dir, "templates/pod.yaml"), []byte("{{ invalid }}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(dir); err == nil {
		t.Fatal("invalid chart incorrectly passed")
	}
}

func TestRun_HardenedRawPod(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "input.yaml"), []byte(hardenedPod+isolationPolicy), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err := Run(dir)
	if err != nil {
		t.Fatal(err)
	}
	if report.Failed != 0 || report.Passed != 7 {
		t.Fatalf("hardened Pod failed: %+v", report)
	}
}
