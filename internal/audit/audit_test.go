package audit

import (
	"os"
	"path/filepath"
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
	dir := t.TempDir()
	tmplDir := filepath.Join(dir, "templates")
	if err := os.MkdirAll(tmplDir, 0o755); err != nil {
		t.Fatal(err)
	}

	dep := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ include "app.fullname" . }}-web
spec:
  template:
    spec:
      securityContext:
        runAsNonRoot: true
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: web
          image: "nginx:1.27"
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop:
                - ALL
          resources:
            requests:
              cpu: 100m
              memory: 128Mi
            limits:
              cpu: 500m
              memory: 512Mi
`
	np := `apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: default-deny
`
	if err := os.WriteFile(filepath.Join(tmplDir, "deployment.yaml"), []byte(dep), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmplDir, "networkpolicy.yaml"), []byte(np), 0o644); err != nil {
		t.Fatal(err)
	}

	report, err := Run(dir)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if report.Failed != 0 || report.Passed != 7 {
		t.Errorf("expected 7 passed, 0 failed; got %d passed, %d failed: %+v", report.Passed, report.Failed, report.Findings)
	}
}
