package generator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KADHIRAVANEG/helmify/internal/model"
)

func TestGenerate_CronJobOnlyDoesNotPanic(t *testing.T) {
	out := t.TempDir()
	proj := &model.Project{
		Name: "cron-only",
		CronJobs: []model.CronJob{
			{
				Name:     "nightly_job",
				Schedule: "0 2 * * *",
				Container: model.Container{
					Name:    "runner",
					Image:   "busybox",
					Tag:     "1.36",
					Command: []string{"/bin/sh", "-c"},
					Args:    []string{"echo hello"},
				},
			},
		},
	}

	if err := Generate(proj, Options{OutputDir: out, Secure: true, RBAC: true}); err != nil {
		t.Fatalf("Generate failed for cron-only project: %v", err)
	}

	cjBytes, err := os.ReadFile(filepath.Join(out, "templates", "cronjob-nightly-job.yaml"))
	if err != nil {
		t.Fatalf("reading generated cronjob template: %v", err)
	}
	cj := string(cjBytes)
	if !strings.Contains(cj, "command:") || !strings.Contains(cj, "args:") {
		t.Errorf("expected command and args in cronjob template, got:\n%s", cj)
	}
	if _, err := os.Stat(filepath.Join(out, "templates", "networkpolicy-nightly-job.yaml")); err != nil {
		t.Errorf("expected NetworkPolicy for CronJob when Secure=true: %v", err)
	}
}

//nolint:gocyclo // Regression scenario checks related output invariants together.
func TestGenerate_ServiceSelectorAndNetworkPolicy(t *testing.T) {
	out := t.TempDir()
	proj := &model.Project{
		Name: "My_App",
		Workloads: []model.Workload{
			{
				Kind:     "Deployment",
				Name:     "api_server",
				Replicas: 2,
				Container: model.Container{
					Name:    "api",
					Image:   "example/api",
					Tag:     "v1",
					Command: []string{"./api"},
					Args:    []string{"--serve"},
				},
			},
		},
		Services: []model.Service{
			{
				Name:       "api_server",
				Type:       "ClusterIP",
				Port:       80,
				TargetPort: 8080,
				Protocol:   "TCP",
			},
		},
		Ingresses: []model.Ingress{
			{
				Name:        "api-ing",
				Host:        "api.example.com",
				Path:        "/",
				Port:        80,
				ServiceName: "api-server",
				Class:       "nginx",
			},
		},
	}

	if err := Generate(proj, Options{
		OutputDir: out,
		Secure:    true,
		RBAC:      true,
		ArgoCD:    true,
		Flux:      true,
		RepoURL:   "https://github.com/example/my-app.git",
		Namespace: "prod",
	}); err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	argoBytes, err := os.ReadFile(filepath.Join(out, "argocd-application.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(argoBytes), "https://github.com/example/my-app.git") || !strings.Contains(string(argoBytes), `namespace: "prod"`) {
		t.Errorf("unexpected argocd manifest:\n%s", string(argoBytes))
	}

	svcBytes, err := os.ReadFile(filepath.Join(out, "templates", "service-api-server.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(svcBytes), "app.kubernetes.io/name: api-server") {
		t.Errorf("expected service selector to include app.kubernetes.io/name: api-server, got:\n%s", string(svcBytes))
	}

	npBytes, err := os.ReadFile(filepath.Join(out, "templates", "networkpolicy-api-server.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	np := string(npBytes)
	if !strings.Contains(np, "ingress: []") || !strings.Contains(np, "k8s-app: kube-dns") {
		t.Errorf("expected default-deny ingress and namespaceSelector DNS egress, got:\n%s", np)
	}

	ingBytes, err := os.ReadFile(filepath.Join(out, "templates", "ingress-api-ing.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	ing := string(ingBytes)
	if !strings.Contains(ing, `ingressClassName: "nginx"`) || !strings.Contains(ing, `"api-server"`) {
		t.Errorf("unexpected ingress template:\n%s", ing)
	}

	depBytes, err := os.ReadFile(filepath.Join(out, "templates", "deployment-api-server.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dep := string(depBytes)
	if !strings.Contains(dep, "mountPath: /tmp") || !strings.Contains(dep, "emptyDir:") {
		t.Errorf("expected /tmp emptyDir mount in secure deployment template, got:\n%s", dep)
	}
	if !strings.Contains(dep, ".Values.security.runAsUser") || !strings.Contains(dep, ".Values.security.fsGroup") {
		t.Errorf("expected configurable runAsUser/fsGroup in secure deployment template, got:\n%s", dep)
	}
}

func TestGenerate_EscapesSpecialCharsAndValueFrom(t *testing.T) {
	out := t.TempDir()
	proj := &model.Project{
		Name: "escape-test",
		Workloads: []model.Workload{
			{
				Kind:     "Deployment",
				Name:     "app",
				Replicas: 1,
				Container: model.Container{
					Name:  "app",
					Image: "nginx",
					Tag:   "1.27",
					Env: []model.EnvVar{
						{Name: "QUOTED", Value: "say \"hello\"\nnextline"},
						{Name: "DB_PASS", ValueFrom: map[string]any{
							"secretKeyRef": map[string]any{
								"name": "db-secret",
								"key":  "password",
							},
						}},
					},
				},
			},
		},
		ConfigMaps: []model.ConfigMap{
			{
				Name: "cfg",
				Data: map[string]string{
					"multi": "line1\nline2 \"quoted\"",
				},
			},
		},
	}

	if err := Generate(proj, Options{OutputDir: out, Secure: true}); err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	valsBytes, err := os.ReadFile(filepath.Join(out, "values.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	vals := string(valsBytes)
	if !strings.Contains(vals, `say \"hello\"\nnextline`) {
		t.Errorf("expected escaped env value in values.yaml, got:\n%s", vals)
	}
	if !strings.Contains(vals, "valueFrom:") || !strings.Contains(vals, "secretKeyRef:") {
		t.Errorf("expected valueFrom in values.yaml, got:\n%s", vals)
	}

	cmBytes, err := os.ReadFile(filepath.Join(out, "templates", "configmap-cfg.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cmBytes), `line1\nline2 \"quoted\"`) {
		t.Errorf("expected escaped configmap value, got:\n%s", string(cmBytes))
	}
}

func TestGenerate_MultiContainerSidecar(t *testing.T) {
	out := t.TempDir()
	proj := &model.Project{
		Name: "multi",
		Workloads: []model.Workload{
			{
				Kind:     "Deployment",
				Name:     "app",
				Replicas: 1,
				Container: model.Container{
					Name:  "main",
					Image: "nginx",
					Tag:   "1.27",
				},
				Sidecars: []model.Container{
					{
						Name:  "metrics-exporter",
						Image: "prom/nginx-exporter",
						Tag:   "latest",
					},
				},
			},
		},
	}

	if err := Generate(proj, Options{OutputDir: out, Secure: true}); err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	depBytes, err := os.ReadFile(filepath.Join(out, "templates", "deployment-app.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dep := string(depBytes)
	if !strings.Contains(dep, `- name: "metrics-exporter"`) || !strings.Contains(dep, "prom/nginx-exporter:latest") {
		t.Errorf("expected sidecar container in deployment template, got:\n%s", dep)
	}
}
