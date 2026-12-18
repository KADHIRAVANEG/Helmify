package yaml

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

//nolint:gocyclo // Regression scenario checks related output invariants together.
func TestParse_WorkloadsAndResources(t *testing.T) {
	dir := t.TempDir()

	manifest := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  replicas: 3
  template:
    spec:
      containers:
        - name: web
          image: nginx:1.27
          command: ["/bin/sh", "-c"]
          args: ["nginx -g 'daemon off;'"]
          ports:
            - name: http
              containerPort: 80
          env:
            - name: PORT
              value: 8080
            - name: DB_PASS
              valueFrom:
                secretKeyRef:
                  name: db-secret
                  key: password
---
apiVersion: v1
kind: Secret
metadata:
  name: db-secret
data:
  password: c2VjcmV0
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: web-ing
spec:
  ingressClassName: nginx
  rules:
    - host: example.com
      http:
        paths:
          - path: /api
            pathType: Prefix
            backend:
              service:
                name: web-svc
                port:
                  number: 8080
---
apiVersion: batch/v1
kind: CronJob
metadata:
  name: nightly
spec:
  schedule: "0 3 * * *"
  jobTemplate:
    spec:
      template:
        spec:
          containers:
            - name: job
              image: busybox:1.36
`
	if err := os.WriteFile(filepath.Join(dir, "all.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	proj, err := Parse(dir, "testapp")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	if len(proj.Workloads) != 1 {
		t.Fatalf("expected 1 workload, got %d", len(proj.Workloads))
	}
	w := proj.Workloads[0]
	if w.Replicas != 3 || w.Container.Image != "nginx" || w.Container.Tag != "1.27" {
		t.Errorf("unexpected workload: %+v", w)
	}
	if len(w.Container.Command) != 2 || len(w.Container.Args) != 1 {
		t.Errorf("expected command and args to be parsed, got cmd=%v args=%v", w.Container.Command, w.Container.Args)
	}
	if len(w.Container.Env) != 2 || w.Container.Env[0].Value != "8080" || w.Container.Env[1].ValueFrom == nil {
		t.Errorf("expected numeric env value '8080' and valueFrom, got %+v", w.Container.Env)
	}

	if len(proj.Ingresses) != 1 {
		t.Fatalf("expected 1 ingress, got %d", len(proj.Ingresses))
	}
	ing := proj.Ingresses[0]
	if ing.Class != "nginx" || ing.ServiceName != "web-svc" || ing.Port != 8080 || ing.Path != "/api" {
		t.Errorf("unexpected ingress: %+v", ing)
	}

	if len(proj.CronJobs) != 1 || proj.CronJobs[0].Schedule != "0 3 * * *" {
		t.Errorf("unexpected cronjobs: %+v", proj.CronJobs)
	}
}

func TestParse_MalformedYAMLReturnsError(t *testing.T) {
	dir := t.TempDir()
	bad := "apiVersion: apps/v1\nkind: Deployment\n  badIndent: [unclosed"
	if err := os.WriteFile(filepath.Join(dir, "bad.yaml"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := Parse(dir, "testapp"); err == nil {
		t.Fatal("expected error for malformed YAML, got nil")
	}
}

func TestParseReportsDroppedFieldsAndRejectsInvalidNumbers(t *testing.T) {
	manifest := `apiVersion: apps/v1
kind: Deployment
metadata: {name: web, annotations: {example: value}}
spec:
  replicas: 1
  template:
    spec:
      serviceAccountName: existing
      securityContext: {runAsNonRoot: true}
      containers:
        - name: web
          image: nginx
          readinessProbe: {tcpSocket: {port: 80}}
          resources: {requests: {cpu: 1, memory: 128Mi}, limits: {cpu: 2, memory: 512Mi}}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web}
spec:
  tls: [{hosts: [example.com], secretName: tls-cert}]
  rules:
    - host: example.com
      http: {paths: [{path: /}, {path: /other}]}
    - host: other.example.com
`
	dir := t.TempDir()
	path := filepath.Join(dir, "input.yaml")
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	captured := filepath.Join(t.TempDir(), "warnings.txt")
	f, err := os.Create(captured)
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = f
	proj, parseErr := Parse(dir, "test")
	os.Stderr = saved
	if closeErr := f.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	raw, err := os.ReadFile(captured)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"metadata.annotations", "container.readinessProbe", "spec.tls", "spec.rules[1:]", "paths[1:]"} {
		if !strings.Contains(string(raw), field) {
			t.Errorf("missing conversion warning: %s", field)
		}
	}
	if proj.Workloads[0].Container.Resources.RequestsCPU != "1" {
		t.Fatal("numeric CPU dropped")
	}
	if proj.Workloads[0].PodExtras["serviceAccountName"] != "existing" {
		t.Fatal("service account lost")
	}
	for _, value := range []string{"-1", "4294967297", "1.5"} {
		if err := os.WriteFile(path, []byte(strings.Replace(manifest, "replicas: 1", "replicas: "+value, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(dir, "test"); err == nil {
			t.Fatalf("invalid replica count accepted: %s", value)
		}
	}
}
